import { migrateConfig, TenantConfig, validateConfig } from '@digigold/config-schema';

/** The tenant's live page config, as the api sends it and as the app keeps it. */
export interface LivePageConfig {
  tenantId: string;
  version: number;
  config: TenantConfig;
  /** False when the platform takes no savings plans: the app then hides them. */
  sipEnabled?: boolean;
}

/** The api's answer for a tenant: its pages, or why there is no shop to show. */
export type Answer = { kind: 'ok'; live: LivePageConfig } | { kind: 'gone'; reason: 'not_found' | 'suspended' };

export class FetchError extends Error {
  constructor(
    message: string,
    /** False when asking again cannot help. */
    readonly retryable: boolean,
  ) {
    super(message);
    this.name = 'FetchError';
  }
}

/**
 * Reads `{ tenant_id, version, config }` for this tenant. Anything else, including another tenant's pages, is null.
 */
export function parseLive(data: unknown, tenantId: string): LivePageConfig | null {
  if (typeof data !== 'object' || data === null) return null;
  const d = data as Record<string, unknown>;
  if (typeof d['tenant_id'] !== 'string' || d['tenant_id'].toLowerCase() !== tenantId.toLowerCase()) return null;
  const version = d['version'];
  if (typeof version !== 'number' || !Number.isInteger(version) || version < 0) return null;
  if (typeof d['config'] !== 'object' || d['config'] === null) return null;
  try {
    const config = migrateConfig(d['config'] as Record<string, unknown>);
    if (!validateConfig(config).valid) return null;
    return { tenantId, version, config, ...(d['sip_enabled'] === false && { sipEnabled: false }) };
  } catch {
    return null;
  }
}

export interface FetchOptions {
  apiOrigin: string;
  tenantId: string;
  fetch: typeof fetch;
  timeoutMs?: number;
}

/** One request to `GET /v1/tenants/{tenant_id}/page-config`. */
export async function fetchPageConfig(options: FetchOptions): Promise<Answer> {
  const { apiOrigin, tenantId, timeoutMs = 8_000 } = options;
  const url = `${apiOrigin}/v1/tenants/${encodeURIComponent(tenantId)}/page-config`;

  let status: number;
  let body: unknown;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const abort = new AbortController();
  // Aborting frees the connection. The native request layer may ignore the signal, so the wait is bounded here too.
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      reject(new Error('timed out'));
      abort.abort();
    }, timeoutMs);
  });
  try {
    const response = await Promise.race([options.fetch(url, { headers: { accept: 'application/json' }, signal: abort.signal }), timeout]);
    status = response.status;
    body = await Promise.race([response.json().catch(() => null), timeout]);
  } catch (error) {
    throw new FetchError(error instanceof Error ? error.message : 'no answer', true);
  } finally {
    clearTimeout(timer);
  }

  if (status === 200) {
    const live = parseLive(body, tenantId);
    if (!live) throw new FetchError('unexpected answer', true);
    return { kind: 'ok', live };
  }
  // Only the api's own codes end the shop. A bare 404 or 403 from something in between must not clear the cache.
  const code = (body as { error?: { code?: unknown } } | null)?.error?.code;
  if (status === 404 && code === 'tenant_not_found') return { kind: 'gone', reason: 'not_found' };
  if (status === 403 && code === 'tenant_suspended') return { kind: 'gone', reason: 'suspended' };
  throw new FetchError(`status ${status}`, status >= 500 || status === 408 || status === 429);
}
