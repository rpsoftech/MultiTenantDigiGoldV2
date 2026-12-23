// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { App } from './app';
import { fakeApi, memoryStore, TENANT } from './testing';

const entry = (kind: string, transaction_uuid?: string) => ({
  kind,
  metal: 'gold',
  quantity_mg: 100,
  amount_paise: 65000,
  created_at: '2026-01-02T03:04:05Z',
  transaction_uuid,
});

const made = {
  number: 'SHA/2526/000001',
  total_paise: 103000,
  tax: { taxable_paise: 100000, cgst_paise: 1500, sgst_paise: 1500, igst_paise: 0 },
};

async function open(answers: ([number, unknown] | null)[]) {
  const store = memoryStore();
  store.data.set(`session:${TENANT}`, JSON.stringify({ access: 'a', refresh: 'r' }));
  const server = fakeApi({
    'GET /v1/wallet/passbook': [[200, { entries: [entry('buy_counter', 't1'), entry('withdrawal')] }]],
    'POST /v1/invoices': answers,
  });
  const root = document.createElement('main');
  const app = new App(root, new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store }));
  app.show({ kind: 'ready', config: sampleConfig('Demo Jewellers') });
  const find = (label: string) => [...root.querySelectorAll('button')].filter((b) => b.textContent === label);
  await vi.waitFor(() => expect(find('History')).toHaveLength(1));
  find('History')[0]!.click();
  await vi.waitFor(() => expect(root.querySelectorAll('li')).toHaveLength(2));
  return { root, server, find };
}

describe('invoice from the history', () => {
  beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

  it('is offered on purchases only and shows what the server made', async () => {
    const { root, server, find } = await open([[201, made]]);
    expect(find('Get invoice')).toHaveLength(1);
    find('Get invoice')[0]!.click();
    await vi.waitFor(() => expect(root.textContent).toContain('Invoice SHA/2526/000001'));
    expect(root.textContent).toContain('Total: ₹1,030.00');
    expect(root.textContent).toContain('CGST: ₹15.00');
    expect(find('Get invoice')).toHaveLength(0);
    expect(server.sent('POST', '/v1/invoices').map((c) => c.body)).toEqual([{ transaction_uuid: 't1' }]);
  });

  it('asks once for two taps, and again after a failure', async () => {
    const { root, server, find } = await open([null, [200, made]]);
    const ask = find('Get invoice')[0]!;
    ask.click();
    ask.click();
    await vi.waitFor(() => expect(root.textContent).toContain('No answer from the shop.'));
    expect(server.sent('POST', '/v1/invoices')).toHaveLength(1);
    expect(ask.disabled).toBe(false);
    ask.click();
    await vi.waitFor(() => expect(root.textContent).toContain('Invoice SHA/2526/000001'));
    expect(root.textContent).not.toContain('No answer from the shop.');
  });

  it('says why the shop cannot make one', async () => {
    const { root, find } = await open([[422, { error: { code: 'not_invoiceable' } }]]);
    find('Get invoice')[0]!.click();
    await vi.waitFor(() => expect(root.textContent).toContain('No invoice can be made for this entry.'));
  });
});
