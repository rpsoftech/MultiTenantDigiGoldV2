import { describe, expect, it, vi } from 'vitest';
import { bootstrap, Screen } from './bootstrap';
import { ConfigCache } from './cache';
import { Answer, FetchError, parseLive } from './page-config';
import { RETRY_DELAYS_MS } from './retry';
import { body, memoryStore, OTHER_TENANT, TENANT } from './testing';

const ok = (version = 1, brand?: string): Answer => ({
  kind: 'ok',
  live: parseLive(body(TENANT, version, brand), TENANT)!,
});
const down = () => Promise.reject(new FetchError('down', true));

function setup(fetchConfig: () => Promise<Answer>, store = memoryStore()) {
  const screens: Screen[] = [];
  const waits: number[] = [];
  const options = {
    cache: new ConfigCache(store, TENANT),
    fetchConfig: vi.fn(fetchConfig),
    show: (s: Screen) => void screens.push(s),
    wait: async (ms: number) => void waits.push(ms),
  };
  return { options, screens, waits, store };
}

const kinds = (screens: Screen[]) => screens.map((s) => s.kind);
const brands = (screens: Screen[]) =>
  screens.flatMap((s) => (s.kind === 'ready' ? [JSON.stringify(s.config).match(/"brandName":"([^"]+)"/)![1]] : []));

async function cached(brand: string) {
  const store = memoryStore();
  await new ConfigCache(store, TENANT).write(parseLive(body(TENANT, 1, brand), TENANT)!);
  return store;
}

describe('bootstrap', () => {
  it('fetches and keeps the config on first start', async () => {
    const { options, screens } = setup(async () => ok());
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['loading', 'ready']);
    await expect(options.cache.read()).resolves.toMatchObject({ version: 1 });
  });

  it('retries with backoff until the server answers', async () => {
    let calls = 0;
    const { options, screens, waits } = setup(() => (++calls < 3 ? down() : Promise.resolve(ok())));
    await bootstrap(options);
    expect(waits).toEqual(RETRY_DELAYS_MS.slice(0, 2));
    expect(kinds(screens)).toEqual(['loading', 'ready']);
  });

  it('offers another try after the last attempt, and that try works', async () => {
    let up = false;
    const { options, screens, waits } = setup(() => (up ? Promise.resolve(ok()) : down()));
    await bootstrap(options);
    expect(options.fetchConfig).toHaveBeenCalledTimes(RETRY_DELAYS_MS.length + 1);
    expect(waits).toEqual(RETRY_DELAYS_MS);

    up = true;
    const last = screens.at(-1)!;
    expect(last.kind).toBe('offline');
    if (last.kind === 'offline') last.retry();
    await vi.waitFor(() => expect(screens.at(-1)!.kind).toBe('ready'));
  });

  it('does not repeat a request that cannot succeed', async () => {
    const { options, screens } = setup(() => Promise.reject(new FetchError('status 400', false)));
    await bootstrap(options);
    expect(options.fetchConfig).toHaveBeenCalledTimes(1);
    expect(kinds(screens)).toEqual(['loading', 'offline']);
  });

  it('shows the cache first, then the newer pages', async () => {
    const { options, screens } = setup(async () => ok(2, 'New Name'), await cached('Old Name'));
    await bootstrap(options);
    expect(brands(screens)).toEqual(['Old Name', 'New Name']);
    await expect(options.cache.read()).resolves.toMatchObject({ version: 2 });
  });

  it('does not redraw unchanged pages', async () => {
    const { options, screens } = setup(async () => ok(1, 'Same'), await cached('Same'));
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['ready']);
  });

  it('keeps the cached pages while the server is down', async () => {
    const { options, screens } = setup(down, await cached('Old Name'));
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['ready']);
    await expect(options.cache.read()).resolves.not.toBeNull();
  });

  it.each(['not_found', 'suspended'] as const)('removes the cached pages when the shop is %s', async (reason) => {
    const { options, screens } = setup(async () => ({ kind: 'gone', reason }), await cached('Old Name'));
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['ready', reason]);
    await expect(options.cache.read()).resolves.toBeNull();
  });

  it.each([
    ['damaged', '{'],
    ["another tenant's", JSON.stringify(body(OTHER_TENANT))],
  ])('ignores a %s cache entry', async (_, value) => {
    const store = memoryStore();
    store.data.set(`page-config:${TENANT}`, value);
    const { options, screens } = setup(async () => ok(), store);
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['loading', 'ready']);
  });

  it('still shows the pages when the device cannot store them', async () => {
    const store = { ...memoryStore(), set: () => Promise.reject(new Error('full')) };
    const { options, screens } = setup(async () => ok(), store);
    vi.spyOn(console, 'error').mockImplementationOnce(() => {});
    await bootstrap(options);
    expect(kinds(screens)).toEqual(['loading', 'ready']);
  });
});
