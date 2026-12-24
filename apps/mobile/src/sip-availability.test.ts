// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { bootstrap, Screen } from './bootstrap';
import { ConfigCache } from './cache';
import { parseLive } from './page-config';
import { fakeApi, memoryStore, TENANT } from './testing';

const config = sampleConfig('Demo Jewellers');
const answer = (sip_enabled?: boolean) => ({ tenant_id: TENANT, version: 1, config, sip_enabled });

const tabs = (root: HTMLElement) => [...root.querySelectorAll('nav button')].map((b) => b.textContent);

function app() {
  const root = document.createElement('main');
  const server = fakeApi({});
  return { root, app: new App(root, new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store: memoryStore() })) };
}

describe('savings plans that are not offered', () => {
  it.each([
    [false, false],
    [true, true],
    [undefined, true],
  ])('has the SIP tab when the server says %s: %s', async (sent, shown) => {
    const t = app();
    const live = parseLive(answer(sent), TENANT)!;
    t.app.show({ kind: 'ready', config: live.config, sipEnabled: live.sipEnabled });
    await vi.waitFor(() => expect(tabs(t.root)).toContain('Buy'));
    expect(tabs(t.root).includes('SIP')).toBe(shown);
  });

  it('leaves the SIP screen when the server switches it off', async () => {
    const t = app();
    t.app.show({ kind: 'ready', config });
    await vi.waitFor(() => expect(tabs(t.root)).toContain('SIP'));
    [...t.root.querySelectorAll<HTMLButtonElement>('nav button')].find((b) => b.textContent === 'SIP')!.click();
    await vi.waitFor(() => expect(t.root.querySelector('form')).not.toBeNull());
    t.app.show({ kind: 'ready', config, sipEnabled: false });
    await vi.waitFor(() => expect(tabs(t.root)).not.toContain('SIP'));
    expect(t.root.querySelector('form')).toBeNull();
  });

  it('keeps the answer on the device, and draws again when only it changes', async () => {
    const cache = new ConfigCache(memoryStore(), TENANT);
    await cache.write(parseLive(answer(false), TENANT)!);
    expect((await cache.read())!.sipEnabled).toBe(false);
    const shown: Screen[] = [];
    await bootstrap({ cache, show: (s) => shown.push(s), fetchConfig: async () => ({ kind: 'ok', live: parseLive(answer(true), TENANT)! }) });
    expect(shown.map((s) => s.kind === 'ready' && s.sipEnabled !== false)).toEqual([false, true]);
  });
});
