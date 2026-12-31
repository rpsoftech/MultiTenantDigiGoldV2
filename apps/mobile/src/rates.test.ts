// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { fakeApi, memoryStore, TENANT } from './testing';

const price = (paise: number): [number, unknown] => [200, { rates: [{ metal: 'gold', available: true, final_rate_paise_g: paise }] }];

let visibility = 'visible';
function show(state: 'visible' | 'hidden') {
  visibility = state;
  document.dispatchEvent(new Event('visibilitychange'));
}

const wait = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const tap = async (root: HTMLElement, label: string) => {
  [...root.querySelectorAll('button')].find((b) => b.textContent === label)!.click();
  await wait(0);
};

async function start(answers: ([number, unknown] | null)[], store = memoryStore(), routes: Parameters<typeof fakeApi>[0] = {}) {
  const server = fakeApi({ 'GET /v1/rates': answers, ...routes });
  const root = document.createElement('main');
  document.body.replaceChildren(root);
  const app = new App(root, new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store }), {});
  app.show({ kind: 'ready', config: sampleConfig('Demo Jewellers') });
  await wait(0);
  await tap(root, 'Buy');
  const asked = () => server.sent('GET', '/v1/rates').length;
  return { root, server, asked };
}

const text = (root: HTMLElement) => root.textContent ?? '';

describe('moving prices', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(console, 'error').mockImplementation(() => undefined);
    visibility = 'visible';
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility });
  });
  afterEach(async () => {
    document.body.replaceChildren();
    await vi.advanceTimersByTimeAsync(20_000);
    vi.useRealTimers();
    Reflect.deleteProperty(document, 'visibilityState');
  });

  it('asks again every 10 seconds, and only while the buy screen is open', async () => {
    const { root, asked } = await start([price(650000), price(660000)]);
    expect(text(root)).toContain('₹6,500.00');
    await wait(9_999);
    expect(asked()).toBe(1);
    await wait(1);
    expect(text(root)).toContain('₹6,600.00');
    await tap(root, 'Home');
    await wait(60_000);
    expect(asked()).toBe(2);
  });

  it('stops in the background and asks at once on return', async () => {
    const { asked } = await start([price(650000)]);
    show('hidden');
    await wait(60_000);
    expect(asked()).toBe(1);
    show('visible');
    await wait(0);
    expect(asked()).toBe(2);
    await wait(10_000);
    expect(asked()).toBe(3);
  });

  it('plans no further request when it goes to the background with one under way', async () => {
    const { server, asked } = await start([price(650000)]);
    let release = () => undefined as void;
    server.hold = () => new Promise((resolve) => (release = resolve));
    await wait(10_000);
    show('hidden');
    server.hold = undefined;
    release();
    await wait(60_000);
    expect(asked()).toBe(2);
  });

  it('never has two requests under way', async () => {
    const { root, server, asked } = await start([price(650000)]);
    let release = () => undefined as void;
    server.hold = () => new Promise((resolve) => (release = resolve));
    await wait(10_000);
    expect(asked()).toBe(2);
    show('hidden');
    show('visible');
    await tap(root, 'Home');
    await tap(root, 'Buy');
    await wait(5_000);
    expect(asked()).toBe(2);
    server.hold = undefined;
    release();
    await wait(0);
    expect(text(root)).toContain('₹6,500.00');
  });

  it('marks the price as old after a lost connection, then recovers', async () => {
    const { root } = await start([price(650000), null, price(660000)]);
    await wait(10_000);
    expect(text(root)).toContain('₹6,500.00');
    expect(text(root)).toContain('These prices are old');
    expect(root.querySelector('.old')).not.toBeNull();
    await wait(10_000);
    expect(text(root)).toContain('₹6,600.00');
    expect(text(root)).not.toContain('These prices are old');
    expect(root.querySelector('.old')).toBeNull();
  });

  it('keeps asking when the first load fails', async () => {
    const { root } = await start([null, price(650000)]);
    expect(text(root)).toContain('No answer from the shop');
    await wait(10_000);
    expect(text(root)).toContain('₹6,500.00');
    expect(text(root)).not.toContain('No answer from the shop');
  });

  it.each([
    ['market_closed', 'Gold: Market closed'],
    ['stale_rate', 'Gold: Prices are paused'],
  ])('shows %s instead of the last price', async (reason, shown) => {
    const { root } = await start([price(650000), [200, { rates: [{ metal: 'gold', available: false, reason }] }]]);
    await wait(10_000);
    expect(text(root)).toContain(shown);
    expect(text(root)).not.toContain('₹6,500.00');
  });

  it('leaves a locked price as it was', async () => {
    const store = memoryStore();
    store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r' }));
    const quote = { uuid: 'q', metal: 'gold', final_rate_paise_g: 650000, gst_paise_g: 100, amount_paise: 500000, quantity_mg: 769,
      created_at: '2026-01-01T10:00:00Z', expires_at: '2026-01-01T10:02:30Z', expired: false };
    const { root } = await start([price(650000), price(660000)], store, { 'POST /v1/quotes': [[201, quote]] });
    root.querySelector<HTMLInputElement>('[name="amount"]')!.value = '5000';
    root.querySelector('form')!.requestSubmit();
    await wait(10_000);
    expect(text(root)).toContain('Gold: ₹6,600.00');
    expect(text(root)).toContain('Rate per gram: ₹6,500.00');
  });
});
