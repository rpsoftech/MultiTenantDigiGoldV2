import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { VAULT_API, VaultApi } from './vault-api';

describe('vault routes', () => {
  let api: VaultApi;
  let http: HttpTestingController;
  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    api = TestBed.inject(VAULT_API);
    http = TestBed.inject(HttpTestingController);
  });
  afterEach(() => http.verify());

  const answer = async <T>(call: Promise<T>, method: string, url: string, body: object): Promise<T> => {
    const req = http.expectOne(url);
    expect(req.request.method).toBe(method);
    req.flush(body);
    return call;
  };

  it('reads the balance, passbook and plans', async () => {
    expect(await answer(api.balance(), 'GET', '/v1/wallet/balance', { gold_mg: 5, silver_mg: 0 })).toEqual({ gold_mg: 5, silver_mg: 0 });
    expect(await answer(api.passbook(), 'GET', '/v1/wallet/passbook', { entries: [] })).toEqual([]);
    expect(await answer(api.passbook('a b'), 'GET', '/v1/wallet/passbook?before=a%20b', { entries: [] })).toEqual([]);
    expect(await answer(api.sips(), 'GET', '/v1/sips', { sips: [] })).toEqual([]);
  });

  it('starts a plan under an idempotency key and changes one', async () => {
    const made = api.createSip({ metal: 'gold', amount_paise: 100, frequency: 'daily', run_time: '10:00' }, 'key-12345678');
    const req = http.expectOne('/v1/sips');
    expect(req.request.headers.get('Idempotency-Key')).toBe('key-12345678');
    expect(req.request.body).toEqual({ metal: 'gold', amount_paise: 100, frequency: 'daily', run_time: '10:00' });
    req.flush({ uuid: 's' });
    await made;
    await answer(api.pauseSip('s'), 'POST', '/v1/sips/s/pause', {});
    await answer(api.resumeSip('s'), 'POST', '/v1/sips/s/resume', {});
    await answer(api.cancelSip('s'), 'POST', '/v1/sips/s/cancel', {});
  });

  it('reads missing purchase routes as a shop that takes no online payment', async () => {
    const made = api.createPurchase({ metal: 'gold', amount_paise: 1, displayed_rate_paise_g: 1 }, 'key-12345678');
    http.expectOne('/v1/purchases').flush('Not Found', { status: 404, statusText: 'Not Found' });
    await expect(made).rejects.toMatchObject({ code: 'payment_not_configured' });
  });

  it('reads a lapsed purchase lock (410) as an expired price', async () => {
    const made = api.createPurchase({ metal: 'gold', amount_paise: 1, displayed_rate_paise_g: 1 }, 'key-12345678');
    http.expectOne('/v1/purchases').flush({ error: { code: 'lock_expired' } }, { status: 410, statusText: 'Gone' });
    await expect(made).rejects.toMatchObject({ status: 410, code: 'quote_expired' });
  });

  it('starts a purchase under an idempotency key, confirms it with the proof and reads it back', async () => {
    const body = { metal: 'gold' as const, amount_paise: 500000, displayed_rate_paise_g: 733333 };
    const made = api.createPurchase(body, 'key-12345678');
    const req = http.expectOne('/v1/purchases');
    expect(req.request.method).toBe('POST');
    expect(req.request.headers.get('Idempotency-Key')).toBe('key-12345678');
    expect(req.request.body).toEqual(body);
    req.flush({ uuid: 'p' });
    await made;
    const proof = { payment_id: 'pay_1', signature: 'sig' };
    const confirmed = api.confirmPurchase('p', proof);
    const confirm = http.expectOne('/v1/purchases/p/confirm');
    expect(confirm.request.body).toEqual(proof);
    confirm.flush({ uuid: 'p', state: 'paid' });
    expect(await confirmed).toMatchObject({ state: 'paid' });
    await answer(api.getPurchase('p'), 'GET', '/v1/purchases/p', {});
  });
});
