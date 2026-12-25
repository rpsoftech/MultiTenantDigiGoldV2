import { inject, Injectable, InjectionToken, PendingTasks, RESPONSE_INIT } from '@angular/core';
import { ConfigSource, ConfigVersion, migrateConfig, TenantConfig, validateConfig } from '@digigold/config-schema';
import { withoutSips } from './sip-availability';

export interface PageConfigAnswer {
  status: number;
  body: string;
}

/** Reads the api's page config route for a host. The server replaces it, see app.config.server.ts. */
export const PAGE_CONFIG_TRANSPORT = new InjectionToken<(host: string) => Promise<PageConfigAnswer>>(
  'PAGE_CONFIG_TRANSPORT',
  {
    providedIn: 'root',
    // The browser is already on the tenant's domain.
    factory: () => async () => {
      const res = await fetch('/v1/page-config', { headers: { accept: 'application/json' } });
      return { status: res.status, body: await res.text() };
    },
  },
);

/** The api could not say what this shop's pages are. Not the same as there being no shop. */
export class ConfigUnavailableError extends Error {
  constructor(reason: string) {
    super(`page config unavailable: ${reason}`);
    this.name = 'ConfigUnavailableError';
  }
}

interface Live {
  tenantId: string;
  version: ConfigVersion;
}

const LOOPBACK = /^(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/i;

/** The published config from the api. Drafts and versions are edited through the admin routes, not here. */
@Injectable()
export class ApiConfigSource implements ConfigSource {
  private readonly transport = inject(PAGE_CONFIG_TRANSPORT);
  private readonly tasks = inject(PendingTasks);
  private readonly response = inject(RESPONSE_INIT, { optional: true });
  private readonly loaded = new Map<string, ConfigVersion>();

  async resolveTenant(host: string): Promise<string | null> {
    // Keeps server rendering waiting for the answer.
    const done = this.tasks.add();
    try {
      const live = await this.fetch(host);
      if (!live) return null;
      this.loaded.set(live.tenantId, live.version);
      return live.tenantId;
    } catch (error) {
      // Tell caches and crawlers to come back. Loopback is the container health check, which must not fail with the api.
      if (this.response && !LOOPBACK.test(host)) this.response.status = 503;
      console.error(error instanceof Error ? error.message : error);
      throw error;
    } finally {
      done();
    }
  }

  async getPublished(tenantId: string): Promise<ConfigVersion | null> {
    return this.loaded.get(tenantId) ?? null;
  }

  getDraft = unsupported;
  saveDraft = unsupported;
  publish = unsupported;
  rollback = unsupported;
  listVersions = unsupported;

  private async fetch(host: string): Promise<Live | null> {
    let answer: PageConfigAnswer;
    try {
      answer = await this.transport(host);
    } catch (error) {
      throw new ConfigUnavailableError(error instanceof Error ? error.message : 'no answer');
    }
    // No tenant owns the domain, or the shop is suspended.
    if (answer.status === 404 || answer.status === 403) return null;
    if (answer.status !== 200) throw new ConfigUnavailableError(`status ${answer.status}`);
    return parse(answer.body);
  }
}

function parse(body: string): Live {
  let data: { tenant_id?: unknown; version?: unknown; published_at?: unknown; config?: unknown; sip_enabled?: unknown };
  let config: TenantConfig;
  try {
    data = JSON.parse(body);
    config = migrateConfig(data.config as Record<string, unknown>);
  } catch {
    throw new ConfigUnavailableError('unreadable answer');
  }
  if (typeof data.tenant_id !== 'string' || typeof data.version !== 'number' || !validateConfig(config).valid) {
    throw new ConfigUnavailableError('unexpected answer');
  }
  const createdAt = typeof data.published_at === 'string' ? data.published_at : '';
  if (data.sip_enabled === false) config = withoutSips(config);
  return { tenantId: data.tenant_id, version: { version: data.version, config, createdAt } };
}

function unsupported(): Promise<never> {
  return Promise.reject(new Error('not available from the api source'));
}
