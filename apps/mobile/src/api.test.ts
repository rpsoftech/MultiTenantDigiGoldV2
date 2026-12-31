import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api, ApiError, SignedOutError } from './api';
import { fakeApi, memoryStore, OTHER_TENANT, TENANT } from './testing';

const SESSION = `session:${TENANT}`;
const tokens = (n: number) => ({ access_token: `access-${n}`, refresh_token: `refresh-${n}` });
const expired: [number, unknown] = [401, { error: { code: 'unauthorized' } }];

function api(server: ReturnType<typeof fakeApi>, store = memoryStore()) {
  return { api: new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store }), store };
}

function signedIn() {
  const store = memoryStore();
  store.data.set(SESSION, JSON.stringify({ access: 'access-1', refresh: 'refresh-1' }));
  return store;
}

describe('api', () => {
  beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

  it('sends nothing to a host that is another shop', async () => {
    const server = fakeApi({ 'GET /v1/tenant': [[200, { uuid: OTHER_TENANT }]] });
    const { api: subject, store } = api(server, signedIn());
    await expect(subject.requestCode('9000000001')).rejects.toMatchObject({ code: 'wrong_shop' });
    await expect(subject.authed('/v1/wallet/balance')).rejects.toMatchObject({ code: 'wrong_shop' });
    await expect(subject.open('/v1/rates')).rejects.toMatchObject({ code: 'wrong_shop' });
    expect(server.calls.map((c) => c.path)).toEqual(['/v1/tenant', '/v1/tenant', '/v1/tenant']);
    expect(server.calls.every((c) => !c.headers['authorization'])).toBe(true);
    expect(store.data.has(SESSION)).toBe(true);
  });

  it('keeps the session from a sign in and uses it', async () => {
    const server = fakeApi({
      'POST /v1/auth/customer/otp/verify': [[200, tokens(1)]],
      'GET /v1/wallet/balance': [[200, { gold_mg: 1 }]],
    });
    const { api: subject } = api(server);
    await subject.verifyCode('9000000001', '123456');
    await expect(subject.authed('/v1/wallet/balance')).resolves.toEqual({ gold_mg: 1 });
    expect(server.sent('GET', '/v1/wallet/balance')[0]!.headers['authorization']).toBe('Bearer access-1');
  });

  it('renews an expired token once, however many calls found it expired', async () => {
    const server = fakeApi({
      'GET /v1/sips': [expired, expired, [200, { sips: [] }]],
      'POST /v1/auth/refresh': [[200, tokens(2)]],
    });
    const { api: subject, store } = api(server, signedIn());
    await Promise.all([subject.authed('/v1/sips'), subject.authed('/v1/sips')]);
    expect(server.sent('POST', '/v1/auth/refresh')).toHaveLength(1);
    expect(server.sent('POST', '/v1/auth/refresh')[0]!.body).toEqual({ refresh_token: 'refresh-1' });
    expect(server.sent('GET', '/v1/sips').at(-1)!.headers['authorization']).toBe('Bearer access-2');
    expect(store.data.get(SESSION)).toContain('refresh-2');
  });

  it('retries the write with the same key after renewing', async () => {
    const server = fakeApi({
      'POST /v1/sips': [expired, [201, {}]],
      'POST /v1/auth/refresh': [[200, tokens(2)]],
    });
    await api(server, signedIn()).api.authed('/v1/sips', { method: 'POST', body: { a: 1 }, key: 'k1' });
    expect(server.sent('POST', '/v1/sips').map((c) => c.headers['idempotency-key'])).toEqual(['k1', 'k1']);
  });

  it('forgets a session the server no longer renews', async () => {
    const server = fakeApi({ 'GET /v1/sips': [expired], 'POST /v1/auth/refresh': [expired] });
    const { api: subject, store } = api(server, signedIn());
    await expect(subject.authed('/v1/sips')).rejects.toBeInstanceOf(SignedOutError);
    expect(store.data.has(SESSION)).toBe(false);
  });

  it('keeps the session when renewing got no answer', async () => {
    const server = fakeApi({ 'GET /v1/sips': [expired], 'POST /v1/auth/refresh': [null] });
    const { api: subject, store } = api(server, signedIn());
    await expect(subject.authed('/v1/sips')).rejects.toMatchObject({ status: 0 });
    expect(store.data.has(SESSION)).toBe(true);
  });

  it('signs out on the device even when the server cannot be told', async () => {
    const server = fakeApi({ 'POST /v1/auth/logout': [null] });
    const { api: subject, store } = api(server, signedIn());
    await subject.signOut();
    expect(store.data.has(SESSION)).toBe(false);
    expect(server.sent('POST', '/v1/auth/logout')[0]!.headers['authorization']).toBe('Bearer access-1');
    await expect(subject.authed('/v1/sips')).rejects.toBeInstanceOf(SignedOutError);
  });

  it('never sends the token to another shop when signing out', async () => {
    const server = fakeApi({ 'GET /v1/tenant': [[200, { uuid: OTHER_TENANT }]] });
    const { api: subject, store } = api(server, signedIn());
    await subject.signOut();
    expect(store.data.has(SESSION)).toBe(false);
    expect(server.calls.map((c) => c.path)).toEqual(['/v1/tenant']);
    expect(server.calls[0]!.headers['authorization']).toBeUndefined();
  });

  it('reports the code of a refusal', async () => {
    const server = fakeApi({ 'GET /v1/rates': [[429, { error: { code: 'rate_limited' } }]] });
    await expect(api(server).api.open('/v1/rates')).rejects.toEqual(new ApiError(429, 'rate_limited'));
  });

  it('gives up on a server that never answers', async () => {
    const never = (() => new Promise(() => undefined)) as unknown as typeof fetch;
    const subject = new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: never, store: memoryStore(), timeoutMs: 5 });
    await expect(subject.open('/v1/rates')).rejects.toMatchObject({ status: 0, code: 'no_answer' });
  });
});
