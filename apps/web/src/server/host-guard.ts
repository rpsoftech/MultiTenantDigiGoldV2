import { request as httpRequest } from 'node:http';
import { request as httpsRequest } from 'node:https';

/**
 * Decides which request hosts the SSR server answers. Server-side requests are resolved against the request host, so
 * an unchecked Host header would let a caller choose where the server sends them. Tenants add custom domains while the
 * server runs, so the list cannot be fixed at build time: the api is asked, and the answer is cached briefly.
 */

/** True when a tenant owns the host, false when none does. Rejects when that cannot be decided. */
export type TenantLookup = (hostname: string) => Promise<boolean>;

export type HostVerdict = 'allowed' | 'unknown' | 'unavailable';

export interface HostGuardOptions {
  env: Record<string, string | undefined>;
  lookup?: TenantLookup;
  now?: () => number;
}

const KNOWN_TTL_MS = 60_000;
const UNKNOWN_TTL_MS = 10_000;
/** Bounds the memory a stream of made up Host headers can take. */
const MAX_ENTRIES = 10_000;
const LOOKUP_TIMEOUT_MS = 2_000;

const HOST_HEADER = /^(\[::1\]|[a-z0-9_-]+(?:\.[a-z0-9_-]+)*)(?::\d{1,5})?$/;

/** The lower case host name of a Host header without its port, or null when the value is not a plain host. */
export function parseHost(header: string | undefined): string | null {
  if (!header || header.length > 260) return null;
  return HOST_HEADER.exec(header.toLowerCase())?.[1] ?? null;
}

export class HostGuard {
  private readonly exact = new Set(['localhost', '127.0.0.1', '[::1]']);
  private readonly suffixes: string[] = [];
  private readonly lookup: TenantLookup | undefined;
  private readonly now: () => number;
  /** Expiry per host. Two maps, so that unknown hosts can never push known tenants out. */
  private readonly known = new Map<string, number>();
  private readonly unknown = new Map<string, number>();
  private readonly pending = new Map<string, Promise<HostVerdict>>();

  constructor({ env, lookup, now = Date.now }: HostGuardOptions) {
    this.lookup = lookup;
    this.now = now;
    const configured = env['PLATFORM_DOMAIN']?.trim();
    const platform = parseHost(configured);
    if (configured && !platform) {
      console.warn(`PLATFORM_DOMAIN "${configured}" is not a plain host name and is ignored`);
    }
    if (platform) {
      this.exact.add(platform);
      this.suffixes.push(`.${platform}`);
    }
    // Development domains, never on a server.
    if (env['APP_ENV'] !== 'staging' && env['APP_ENV'] !== 'production') this.suffixes.push('.test');
  }

  async check(hostHeader: string | undefined): Promise<HostVerdict> {
    const host = parseHost(hostHeader);
    if (!host) return 'unknown';
    if (this.exact.has(host) || this.suffixes.some((s) => host.endsWith(s))) return 'allowed';
    if (!this.lookup) return 'unknown';

    const time = this.now();
    if ((this.known.get(host) ?? 0) > time) return 'allowed';
    if ((this.unknown.get(host) ?? 0) > time) return 'unknown';

    let result = this.pending.get(host);
    if (!result) {
      result = this.resolve(host, this.lookup).finally(() => this.pending.delete(host));
      this.pending.set(host, result);
    }
    return result;
  }

  private async resolve(host: string, lookup: TenantLookup): Promise<HostVerdict> {
    try {
      const found = await lookup(host);
      this.known.delete(host);
      this.unknown.delete(host);
      if (found) remember(this.known, host, this.now() + KNOWN_TTL_MS);
      else remember(this.unknown, host, this.now() + UNKNOWN_TTL_MS);
      return found ? 'allowed' : 'unknown';
    } catch (error) {
      // A tenant that resolved before keeps being served while the api is unreachable.
      if (this.known.has(host)) return 'allowed';
      console.error('tenant lookup failed', error instanceof Error ? error.message : error);
      return 'unavailable';
    }
  }
}

function remember(map: Map<string, number>, host: string, expires: number): void {
  if (map.size >= MAX_ENTRIES) map.delete(map.keys().next().value!);
  map.set(host, expires);
}

/**
 * Asks the api's tenant route with the host as the Host header, the same way the api resolves a browser request.
 * A suspended or lapsed tenant still owns its domain.
 */
export function apiTenantLookup(apiOrigin: string): TenantLookup {
  const url = new URL('/v1/tenant', apiOrigin);
  const send = url.protocol === 'https:' ? httpsRequest : httpRequest;
  return (hostname) =>
    new Promise((resolve, reject) => {
      // fetch does not let a caller set Host.
      const req = send(url, { headers: { host: hostname }, signal: AbortSignal.timeout(LOOKUP_TIMEOUT_MS) }, (res) => {
        // The status is all that matters. A connection lost while the body drains must not go unhandled.
        res.on('error', () => {});
        res.resume();
        const status = res.statusCode ?? 0;
        if (status === 200 || status === 403) resolve(true);
        else if (status === 404) resolve(false);
        else reject(new Error(`tenant lookup answered ${status}`));
      });
      req.on('error', reject);
      req.end();
    });
}
