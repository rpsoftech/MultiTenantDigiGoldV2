import { beforeEach, describe, expect, it, vi } from 'vitest';
import { Api } from './api';
import { SecureItems, secureStore } from './secure-store';
import { fakeApi, memoryStore, TENANT } from './testing';

const KEY = `session:${TENANT}`;
const session = (access: string) => JSON.stringify({ access, refresh: `${access}-refresh` });

function keychain() {
  const data = new Map<string, string>();
  const items: SecureItems = {
    getItem: async (key) => data.get(key) ?? null,
    setItem: async (key, value) => void data.set(key, value),
    removeItem: async (key) => void data.delete(key),
  };
  return Object.assign(items, { data });
}

/** A phone whose app still holds the session an older version left in plain storage. */
function upgraded() {
  const plain = memoryStore();
  plain.data.set(KEY, session('old'));
  return { plain, secure: keychain() };
}

const tokens = (data: Map<string, string>) => [...data.values()].filter((v) => v.includes('refresh'));

describe('the session in secure storage', () => {
  beforeEach(() => void vi.spyOn(console, 'error').mockImplementation(() => undefined));

  it('moves the old token once and leaves none in plain storage', async () => {
    const { plain, secure } = upgraded();
    const store = secureStore(secure, plain);
    await expect(store.get({ key: KEY })).resolves.toEqual({ value: session('old') });
    expect(tokens(plain.data)).toEqual([]);
    expect(secure.data.get(KEY)).toBe(session('old'));

    await store.set({ key: KEY, value: session('new') });
    await expect(secureStore(secure, plain).get({ key: KEY })).resolves.toEqual({ value: session('new') });
    expect(tokens(plain.data)).toEqual([]);
  });

  it.each([
    ['before the token is copied', 'secure.setItem'],
    ['before the move is noted', 'plain.set'],
    ['before the plain token is deleted', 'plain.remove'],
  ])('finishes a move that the app was closed %s', async (_, step) => {
    const { plain, secure } = upgraded();
    const [store, method] = step.split('.') as ['secure' | 'plain', string];
    const target = (store === 'secure' ? secure : plain) as unknown as Record<string, (...args: unknown[]) => Promise<void>>;
    const real = target[method]!;
    // The app dies here: the call never returns.
    const reached = new Promise<void>((resolve) => {
      target[method] = () => {
        resolve();
        return new Promise<void>(() => undefined);
      };
    });
    void secureStore(secure, plain).get({ key: KEY });
    await reached;

    target[method] = real;
    await expect(secureStore(secure, plain).get({ key: KEY })).resolves.toEqual({ value: session('old') });
    expect(tokens(plain.data)).toEqual([]);
  });

  it('does not put an older plain token over a newer secure one', async () => {
    const { plain, secure } = upgraded();
    const remove = plain.remove;
    plain.remove = async () => {
      throw new Error('disk');
    };
    await expect(secureStore(secure, plain).get({ key: KEY })).rejects.toThrow('disk');
    secure.data.set(KEY, session('renewed'));
    plain.remove = remove;
    await expect(secureStore(secure, plain).get({ key: KEY })).resolves.toEqual({ value: session('renewed') });
    expect(tokens(plain.data)).toEqual([]);
  });

  it('drops what outlived an uninstall', async () => {
    const secure = keychain();
    secure.data.set(KEY, session('before'));
    await expect(secureStore(secure, memoryStore()).get({ key: KEY })).resolves.toEqual({ value: null });
  });

  it('asks for a new sign in when secure storage fails, and never writes plain storage', async () => {
    const { plain, secure } = upgraded();
    const broken = async (): Promise<never> => {
      throw new Error('keystore unavailable');
    };
    secure.getItem = secure.setItem = secure.removeItem = broken;
    const server = fakeApi({ 'POST /v1/auth/customer/otp/verify': [[200, { access_token: 'a', refresh_token: 'a-refresh' }]] });
    const api = new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store: secureStore(secure, plain) });
    await expect(api.signedIn()).resolves.toBe(false);
    await expect(api.verifyCode('9000000001', '123456')).rejects.toMatchObject({ code: 'storage_failed' });
    expect(tokens(plain.data)).toEqual([]);
  });

  it('ends the session when a renewed token cannot be stored', async () => {
    const plain = memoryStore();
    const secure = keychain();
    const server = fakeApi({
      'GET /v1/wallet/balance': [[401, {}]],
      'POST /v1/auth/refresh': [[200, { access_token: 'b', refresh_token: 'b-refresh' }]],
    });
    const store = secureStore(secure, plain);
    await store.set({ key: KEY, value: session('a') });
    secure.setItem = async () => {
      throw new Error('full');
    };
    const api = new Api({ apiOrigin: 'https://shop.test', tenantId: TENANT, fetch: server.fetch, store });
    await expect(api.authed('/v1/wallet/balance')).rejects.toThrow('signed out');
    expect(secure.data.size).toBe(0);
    expect(tokens(plain.data)).toEqual([]);
  });
});
