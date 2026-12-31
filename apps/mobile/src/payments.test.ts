// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { fakeApi, memoryStore, TENANT } from './testing';

const purchase = (state: string) => ({
  state,
  metal: 'gold',
  quantity_mg: 1000,
  amount_paise: 600000,
  created_at: '2026-01-02T03:04:05Z',
});

async function open(routes: Parameters<typeof fakeApi>[0]) {
  const store = memoryStore();
  store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r' }));
  const server = fakeApi(routes);
  const root = document.createElement('main');
  const app = new App(root, new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store }));
  app.show({ kind: 'ready', config: sampleConfig('Demo Jewellers') });
  const find = (label: string) => [...root.querySelectorAll('button')].filter((b) => b.textContent === label);
  await vi.waitFor(() => expect(find('Payments')).toHaveLength(1));
  find('Payments')[0]!.click();
  return { root, server, find };
}

describe('the payments screen', () => {
  it('lists the purchases with their state, and the older page on request', async () => {
    const { root, find } = await open({
      'GET /v1/purchases': [[200, { items: [purchase('refund_failed')], next_cursor: 'c1' }]],
      'GET /v1/purchases?cursor=c1': [[200, { items: [purchase('awaiting_payment')] }]],
    });
    await vi.waitFor(() => expect(root.textContent).toContain('Refund failed. Please contact the shop.'));
    expect(root.textContent).toContain('₹6,000.00');
    find('Show older')[0]!.click();
    await vi.waitFor(() => expect(root.textContent).toContain('Waiting for payment'));
    expect(find('Show older')).toHaveLength(0);
  });

  it('says when nothing was paid online', async () => {
    const { root } = await open({ 'GET /v1/purchases': [[200, { items: [] }]] });
    await vi.waitFor(() => expect(root.textContent).toContain('You have not paid online yet.'));
  });
});
