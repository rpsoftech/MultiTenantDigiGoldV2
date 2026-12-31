const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const LOOPBACK = new Set(['localhost', '127.0.0.1', '[::1]']);

/**
 * The values baked into a build. Unset ones are empty, and such a build only says it is not set up, so that the
 * repository builds without a tenant. A value that is set but wrong always fails.
 */
export function buildValues(env) {
  const tenantId = (env.TENANT_UUID ?? '').trim().toLowerCase();
  if (tenantId && !UUID.test(tenantId)) throw new Error('TENANT_UUID is not a UUID');
  const raw = (env.API_ORIGIN ?? '').trim();
  if (!raw) return { tenantId, apiOrigin: '' };
  const url = new URL(raw);
  if (url.protocol !== 'https:' && !(url.protocol === 'http:' && LOOPBACK.has(url.hostname))) {
    throw new Error('API_ORIGIN must be https');
  }
  return { tenantId, apiOrigin: url.origin };
}

/** For a build that will be installed: everything that makes it one tenant's app must be given. */
export function requireTenantValues(env) {
  const missing = ['TENANT_UUID', 'API_ORIGIN', 'APP_ID', 'APP_NAME'].filter((name) => !env[name]?.trim());
  if (missing.length > 0) throw new Error(`set ${missing.join(', ')}`);
  return buildValues(env);
}
