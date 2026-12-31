import { describe, expect, it, vi } from 'vitest';
import { fetchPageConfig, FetchError, parseLive } from './page-config';
import { body, OTHER_TENANT, reply, TENANT } from './testing';

const run = (response: Response | Error, timeoutMs?: number) => {
  const fetch = vi.fn(async () => {
    if (response instanceof Error) throw response;
    return response;
  });
  return { fetch, answer: fetchPageConfig({ apiOrigin: 'https://api.test', tenantId: TENANT, fetch, timeoutMs }) };
};

describe('fetchPageConfig', () => {
  it('asks for the baked in tenant by UUID', async () => {
    const { fetch, answer } = run(reply(200, body()));
    await expect(answer).resolves.toMatchObject({ kind: 'ok', live: { tenantId: TENANT, version: 1 } });
    expect(fetch).toHaveBeenCalledWith(`https://api.test/v1/tenants/${TENANT}/page-config`, expect.anything());
  });

  it("refuses another tenant's pages", async () => {
    await expect(run(reply(200, body(OTHER_TENANT))).answer).rejects.toThrow('unexpected answer');
  });

  it.each([
    ['not JSON', 'oops'],
    ['an invalid config', { tenant_id: TENANT, version: 1, config: { schemaVersion: 1 } }],
    ['a newer schema', { ...body(), config: { ...body().config, schemaVersion: 99 } }],
  ])('refuses %s', async (_, json) => {
    await expect(run(reply(200, json)).answer).rejects.toMatchObject({ retryable: true });
  });

  it.each([
    [404, 'tenant_not_found', 'not_found'],
    [403, 'tenant_suspended', 'suspended'],
  ])('reads %i %s as no shop', async (status, code, reason) => {
    await expect(run(reply(status, { error: { code } })).answer).resolves.toEqual({ kind: 'gone', reason });
  });

  it.each([
    [404, false],
    [403, false],
    [400, false],
    [429, true],
    [500, true],
    [503, true],
  ])('treats a bare %i as a failure, retryable %s', async (status, retryable) => {
    await expect(run(reply(status, 'nope')).answer).rejects.toMatchObject({ retryable });
  });

  it('can retry when there is no network', async () => {
    await expect(run(new TypeError('offline')).answer).rejects.toEqual(new FetchError('offline', true));
  });

  it('gives up on a request that never answers, and aborts it', async () => {
    let signal: AbortSignal | null | undefined;
    const fetch = (_: unknown, init?: RequestInit) => {
      signal = init?.signal;
      return new Promise<Response>(() => {});
    };
    const answer = fetchPageConfig({ apiOrigin: 'https://api.test', tenantId: TENANT, fetch, timeoutMs: 5 });
    await expect(answer).rejects.toThrow('timed out');
    expect(signal?.aborted).toBe(true);
  });

  it('leaves an answered request alone', async () => {
    const { fetch, answer } = run(reply(200, body()), 5);
    await answer;
    await new Promise((resolve) => setTimeout(resolve, 10));
    const [, init] = fetch.mock.calls[0] as unknown as [string, RequestInit];
    expect(init.signal!.aborted).toBe(false);
  });
});

describe('parseLive', () => {
  it('compares tenant ids without regard to case', () => {
    expect(parseLive(body(TENANT), TENANT.toUpperCase())).not.toBeNull();
  });

  it.each([NaN, Infinity, -1, 1.5])('refuses version %s', (version) => {
    expect(parseLive(body(TENANT, version), TENANT)).toBeNull();
  });
});
