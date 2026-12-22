import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { apiTenantLookup, HostGuard, parseHost } from './host-guard';

function guard(env: Record<string, string> = {}, known = ['shop.example.com']) {
  const calls: string[] = [];
  const state = { time: 0, down: false, known: new Set(known) };
  const g = new HostGuard({
    env: { APP_ENV: 'production', PLATFORM_DOMAIN: 'gold.example', ...env },
    now: () => state.time,
    lookup: async (host) => {
      calls.push(host);
      if (state.down) throw new Error('down');
      return state.known.has(host);
    },
  });
  return { g, calls, state };
}

describe('parseHost', () => {
  it('lower cases and drops the port', () => {
    expect(parseHost('Shop.Example.com:443')).toBe('shop.example.com');
    expect(parseHost('[::1]:4000')).toBe('[::1]');
  });

  it('refuses anything that is not a plain host', () => {
    for (const bad of [undefined, '', 'a.com/path', 'user@a.com', 'a.com?x=1', 'a.com#f', 'a..com', '.a.com', 'a.com.', 'a.com:x', 'a.com, b.com', 'a b', 'a'.repeat(300)]) {
      expect(parseHost(bad)).toBeNull();
    }
  });
});

describe('HostGuard', () => {
  it('allows loopback, the platform domain and its subdomains without asking the api', async () => {
    const { g, calls } = guard();
    for (const host of ['localhost:4000', '127.0.0.1:4000', '[::1]', 'gold.example', 'one.gold.example']) {
      expect(await g.check(host)).toBe('allowed');
    }
    expect(calls).toEqual([]);
  });

  it('does not take a lookalike for a subdomain', async () => {
    const { g } = guard();
    expect(await g.check('evilgold.example')).toBe('unknown');
    expect(await g.check('gold.example.evil.com')).toBe('unknown');
  });

  it('asks the api about other hosts and rejects the unknown', async () => {
    const { g } = guard();
    expect(await g.check('shop.example.com')).toBe('allowed');
    expect(await g.check('evil.example.com')).toBe('unknown');
    expect(await g.check('169.254.169.254')).toBe('unknown');
  });

  it('never asks about a malformed host', async () => {
    const { g, calls } = guard();
    expect(await g.check('shop.example.com/admin')).toBe('unknown');
    expect(calls).toEqual([]);
  });

  it('allows .test only away from the servers', async () => {
    expect(await guard({ APP_ENV: 'local' }).g.check('shop-one.test')).toBe('allowed');
    expect(await guard({ APP_ENV: 'staging' }).g.check('shop-one.test')).toBe('unknown');
    expect(await guard().g.check('shop-one.test')).toBe('unknown');
  });

  it('rejects other hosts when there is no api to ask', async () => {
    const g = new HostGuard({ env: {} });
    expect(await g.check('shop.example.com')).toBe('unknown');
  });

  it('warns about a platform domain that is not a host name', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      guard({ PLATFORM_DOMAIN: 'gold.example' });
      guard({ PLATFORM_DOMAIN: '  ' });
      expect(warn).not.toHaveBeenCalled();
      const { g } = guard({ PLATFORM_DOMAIN: 'https://gold.example' });
      expect(warn).toHaveBeenCalledWith(expect.stringContaining('https://gold.example'));
      expect(await g.check('gold.example')).toBe('unknown');
    } finally {
      warn.mockRestore();
    }
  });

  it('keeps a yes for a minute and a no for ten seconds', async () => {
    const { g, calls, state } = guard();
    await g.check('shop.example.com');
    await g.check('new.example.com');
    state.time = 9_999;
    await g.check('shop.example.com');
    expect(await g.check('new.example.com')).toBe('unknown');
    expect(calls.length).toBe(2);

    state.known.add('new.example.com');
    state.time = 10_000;
    expect(await g.check('new.example.com')).toBe('allowed');

    state.known.delete('shop.example.com');
    state.time = 60_000;
    expect(await g.check('shop.example.com')).toBe('unknown');
  });

  it('serves a known tenant while the api is down, and no one new', async () => {
    const { g, state } = guard();
    await g.check('shop.example.com');
    state.down = true;
    state.time = 120_000;
    expect(await g.check('shop.example.com')).toBe('allowed');
    expect(await g.check('other.example.com')).toBe('unavailable');
    state.down = false;
    state.known.add('other.example.com');
    expect(await g.check('other.example.com')).toBe('allowed');
  });

  it('makes one lookup for requests that arrive together', async () => {
    const { g, calls } = guard();
    await Promise.all([g.check('shop.example.com'), g.check('shop.example.com:443')]);
    expect(calls).toEqual(['shop.example.com']);
  });

  it('does not let made up hosts push out a known tenant', async () => {
    const { g, calls } = guard();
    await g.check('shop.example.com');
    for (let i = 0; i <= 10_000; i++) await g.check(`h${i}.invalid`);
    await g.check('shop.example.com');
    expect(calls.filter((h) => h === 'shop.example.com').length).toBe(1);
    await g.check('h0.invalid');
    expect(calls.filter((h) => h === 'h0.invalid').length).toBe(2);
  });
});

describe('apiTenantLookup', () => {
  it('answers from the status when the connection is lost during the body', async () => {
    const api = createServer((_req, res) => {
      res.writeHead(200, { 'content-length': '100' });
      res.write('x');
      setTimeout(() => res.socket!.resetAndDestroy(), 20);
    });
    await new Promise<void>((r) => api.listen(0, '127.0.0.1', r));
    try {
      const lookup = apiTenantLookup(`http://127.0.0.1:${(api.address() as AddressInfo).port}`);
      expect(await lookup('ok.example')).toBe(true);
      // An unhandled error after the reset would fail the run.
      await new Promise((r) => setTimeout(r, 100));
    } finally {
      api.close();
    }
  });

  it('sends the host to the tenant route and reads the status', async () => {
    const seen: string[] = [];
    const api = createServer((req, res) => {
      seen.push(`${req.url} ${req.headers.host}`);
      res.statusCode = { 'ok.example': 200, 'suspended.example': 403, 'none.example': 404 }[req.headers.host!] ?? 503;
      res.end();
    });
    await new Promise<void>((r) => api.listen(0, '127.0.0.1', r));
    const lookup = apiTenantLookup(`http://127.0.0.1:${(api.address() as AddressInfo).port}`);
    try {
      expect(await lookup('ok.example')).toBe(true);
      expect(await lookup('suspended.example')).toBe(true);
      expect(await lookup('none.example')).toBe(false);
      await expect(lookup('broken.example')).rejects.toThrow('503');
      expect(seen[0]).toBe('/v1/tenant ok.example');
    } finally {
      api.close();
    }
  });
});
