import { KeyValueStore } from './cache';

/** A failed call. `status` 0 means no usable answer: it is not known whether the server acted. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
  ) {
    super(`api ${status} ${code}`);
    this.name = 'ApiError';
  }
}

/** The session is over and the customer has to sign in again. */
export class SignedOutError extends Error {
  constructor() {
    super('signed out');
    this.name = 'SignedOutError';
  }
}

interface Tokens {
  access: string;
  refresh: string;
  subject?: string;
}

export interface ApiOptions {
  apiOrigin: string;
  tenantId: string;
  fetch: typeof fetch;
  store: KeyValueStore;
  timeoutMs?: number;
}

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT';
  body?: unknown;
  /** The idempotency key, for a write that moves money or metal. */
  key?: string;
}

/**
 * The customer's calls to the api of this build's shop. The api finds the shop from the host it is called on, so
 * nothing is sent before that host has said it is the shop baked into the app.
 */
export class Api {
  private readonly storeKey: string;
  private shopChecked = false;
  private refreshing: Promise<void> | null = null;

  constructor(private readonly options: ApiOptions) {
    this.storeKey = `session:${options.tenantId}`;
  }

  /** The full address of a path on the shop's host, for a link the phone opens by itself. */
  url(path: string): string {
    return `${this.options.apiOrigin}${path}`;
  }

  async signedIn(): Promise<boolean> {
    return (await this.tokens()) !== null;
  }

  async requestCode(phone: string): Promise<void> {
    await this.checkShop();
    await this.send('/v1/auth/customer/otp/request', { method: 'POST', body: { phone } });
  }

  async verifyCode(phone: string, otp: string): Promise<void> {
    await this.checkShop();
    await this.keep(await this.send('/v1/auth/customer/otp/verify', { method: 'POST', body: { phone, otp } }));
  }

  /** Who is signed in, as the server said at sign in. Null when signed out. */
  async customer(): Promise<string | null> {
    return (await this.tokens())?.subject ?? null;
  }

  /** Forgets the session on the device even when the server cannot be told. */
  async signOut(): Promise<void> {
    const tokens = await this.tokens();
    await this.forget();
    if (!tokens) return;
    try {
      // The token is only ever sent to the shop's own host.
      await this.checkShop();
      await this.send('/v1/auth/logout', { method: 'POST' }, tokens.access);
    } catch (error) {
      console.error(error);
    }
  }

  /** A call made as the signed in customer. An expired access token is renewed once. */
  async authed(path: string, request: RequestOptions = {}): Promise<unknown> {
    await this.checkShop();
    const used = await this.tokens();
    if (!used) throw new SignedOutError();
    try {
      return await this.send(path, request, used.access);
    } catch (error) {
      if (!(error instanceof ApiError) || error.status !== 401) throw error;
    }
    await this.refresh(used);
    const fresh = await this.tokens();
    if (!fresh) throw new SignedOutError();
    try {
      return await this.send(path, request, fresh.access);
    } catch (error) {
      if (!(error instanceof ApiError) || error.status !== 401) throw error;
      await this.forget();
      throw new SignedOutError();
    }
  }

  /** A public read, with no sign in. */
  async open(path: string): Promise<unknown> {
    await this.checkShop();
    return this.send(path, {});
  }

  private async checkShop(): Promise<void> {
    if (this.shopChecked) return;
    const shop = (await this.send('/v1/tenant', {})) as { uuid?: unknown } | null;
    if (typeof shop?.uuid !== 'string' || shop.uuid.toLowerCase() !== this.options.tenantId.toLowerCase()) {
      throw new ApiError(0, 'wrong_shop');
    }
    this.shopChecked = true;
  }

  /** One refresh at a time: the server ends the session when an old refresh token is presented again. */
  private refresh(used: Tokens): Promise<void> {
    this.refreshing ??= (async () => {
      const current = await this.tokens();
      // Another call already renewed the session.
      if (!current || current.access !== used.access) return;
      try {
        const answer = await this.send('/v1/auth/refresh', { method: 'POST', body: { refresh_token: current.refresh } });
        // Signing out while this ran must not bring the session back.
        if ((await this.tokens()) !== null) await this.keep(answer);
      } catch (error) {
        // A renewed session that cannot be stored is over too: the old token must not be presented again.
        if (error instanceof ApiError && (error.status === 401 || error.code === 'storage_failed')) await this.forget();
        else throw error;
      }
    })().finally(() => (this.refreshing = null));
    return this.refreshing;
  }

  private async tokens(): Promise<Tokens | null> {
    try {
      const { value } = await this.options.store.get({ key: this.storeKey });
      const t = value ? (JSON.parse(value) as Partial<Tokens>) : null;
      if (!t || typeof t.access !== 'string' || typeof t.refresh !== 'string') return null;
      return { access: t.access, refresh: t.refresh, subject: typeof t.subject === 'string' ? t.subject : undefined };
    } catch {
      return null;
    }
  }

  private async keep(answer: unknown): Promise<void> {
    const a = answer as { access_token?: unknown; refresh_token?: unknown; subject?: { uuid?: unknown } } | null;
    if (typeof a?.access_token !== 'string' || typeof a.refresh_token !== 'string') throw new ApiError(0, 'bad_answer');
    const subject = typeof a.subject?.uuid === 'string' ? a.subject.uuid : undefined;
    const value = JSON.stringify({ access: a.access_token, refresh: a.refresh_token, subject });
    try {
      await this.options.store.set({ key: this.storeKey, value });
    } catch (error) {
      console.error(error instanceof Error ? error.message : error);
      throw new ApiError(0, 'storage_failed');
    }
  }

  private async forget(): Promise<void> {
    await this.options.store.remove({ key: this.storeKey }).catch((error) => console.error(error));
  }

  private async send(path: string, request: RequestOptions, access?: string): Promise<unknown> {
    const { apiOrigin, timeoutMs = 15_000 } = this.options;
    const headers: Record<string, string> = { accept: 'application/json' };
    if (access) headers['authorization'] = `Bearer ${access}`;
    if (request.key) headers['idempotency-key'] = request.key;
    if (request.body !== undefined) headers['content-type'] = 'application/json';
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    // The native request layer may ignore the signal, so the wait is bounded here too.
    const timeout = new Promise<never>((_, reject) => {
      timer = setTimeout(() => {
        reject(new Error('timed out'));
        abort.abort();
      }, timeoutMs);
    });
    let status: number;
    let body: unknown;
    try {
      const response = await Promise.race([
        this.options.fetch(`${apiOrigin}${path}`, {
          method: request.method ?? 'GET',
          headers,
          body: request.body === undefined ? undefined : JSON.stringify(request.body),
          signal: abort.signal,
        }),
        timeout,
      ]);
      status = response.status;
      body = status === 204 ? null : await Promise.race([response.json().catch(() => undefined), timeout]);
    } catch {
      throw new ApiError(0, 'no_answer');
    } finally {
      clearTimeout(timer);
    }
    if (status >= 200 && status < 300) {
      if (body === undefined) throw new ApiError(0, 'bad_answer');
      return body;
    }
    const code = (body as { error?: { code?: unknown } } | null | undefined)?.error?.code;
    throw new ApiError(status, typeof code === 'string' ? code : 'unknown');
  }
}
