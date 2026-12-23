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
    const made = api.createSip({ metal: 'gold', amount_paise: 100 }, 'key-12345678');
    const req = http.expectOne('/v1/sips');
    expect(req.request.headers.get('Idempotency-Key')).toBe('key-12345678');
    expect(req.request.body).toEqual({ metal: 'gold', amount_paise: 100 });
    req.flush({ uuid: 's' });
    await made;
    await answer(api.pauseSip('s'), 'POST', '/v1/sips/s/pause', {});
    await answer(api.resumeSip('s'), 'POST', '/v1/sips/s/resume', {});
    await answer(api.cancelSip('s'), 'POST', '/v1/sips/s/cancel', {});
  });

  it('does not pretend to take an online payment', async () => {
    await expect(api.purchase(undefined as never, 'k')).rejects.toMatchObject({ code: 'route_missing' });
  });
});
