import { assertValidConfig } from './validate';
import { ConfigVersion, TenantConfig } from './types';

/** Where tenant configs live. The real backend will implement this later. */
export interface ConfigSource {
  /** Resolve a tenant id from a request host name, or null when unknown. */
  resolveTenant(host: string): Promise<string | null>;
  /** The live config that the public site renders. */
  getPublished(tenantId: string): Promise<ConfigVersion | null>;
  /** The working draft used by the admin preview. Falls back to the published config. */
  getDraft(tenantId: string): Promise<TenantConfig | null>;
  /** Save a draft. It never changes what the public sees. */
  saveDraft(tenantId: string, config: TenantConfig): Promise<void>;
  /** Make the current draft public as a new version. */
  publish(tenantId: string): Promise<ConfigVersion>;
  /** Make an older version public again by publishing a copy of it as a new version. */
  rollback(tenantId: string, version: number): Promise<ConfigVersion>;
  listVersions(tenantId: string): Promise<ConfigVersion[]>;
}

interface TenantState {
  versions: ConfigVersion[];
  draft: TenantConfig | null;
}

const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

/** In-memory source for local work and tests. Versions are append-only. */
export class InMemoryConfigSource implements ConfigSource {
  private readonly tenants = new Map<string, TenantState>();
  private readonly hosts = new Map<string, string>();

  constructor(private readonly now: () => Date = () => new Date()) {}

  addTenant(tenantId: string, hosts: string[], initial: TenantConfig): void {
    assertValidConfig(initial);
    for (const h of hosts) this.hosts.set(h.toLowerCase(), tenantId);
    this.tenants.set(tenantId, { versions: [], draft: null });
    this.append(tenantId, initial);
  }

  async resolveTenant(host: string): Promise<string | null> {
    const bare = host.toLowerCase().replace(/:\d+$/, '');
    return this.hosts.get(bare) ?? this.hosts.get(host.toLowerCase()) ?? null;
  }

  async getPublished(tenantId: string): Promise<ConfigVersion | null> {
    const s = this.tenants.get(tenantId);
    const last = s?.versions[s.versions.length - 1];
    return last ? clone(last) : null;
  }

  async getDraft(tenantId: string): Promise<TenantConfig | null> {
    const s = this.tenants.get(tenantId);
    if (!s) return null;
    const last = s.versions[s.versions.length - 1];
    const d = s.draft ?? last?.config ?? null;
    return d ? clone(d) : null;
  }

  async saveDraft(tenantId: string, config: TenantConfig): Promise<void> {
    assertValidConfig(config);
    this.state(tenantId).draft = clone(config);
  }

  async publish(tenantId: string): Promise<ConfigVersion> {
    const s = this.state(tenantId);
    if (!s.draft) throw new Error('nothing to publish: no draft saved');
    const v = this.append(tenantId, s.draft);
    s.draft = null;
    return clone(v);
  }

  async rollback(tenantId: string, version: number): Promise<ConfigVersion> {
    const s = this.state(tenantId);
    const target = s.versions.find((v) => v.version === version);
    if (!target) throw new Error(`version ${version} not found`);
    s.draft = null;
    return clone(this.append(tenantId, target.config));
  }

  async listVersions(tenantId: string): Promise<ConfigVersion[]> {
    return clone(this.state(tenantId).versions);
  }

  private state(tenantId: string): TenantState {
    const s = this.tenants.get(tenantId);
    if (!s) throw new Error(`unknown tenant ${tenantId}`);
    return s;
  }

  private append(tenantId: string, config: TenantConfig): ConfigVersion {
    const s = this.state(tenantId);
    const v: ConfigVersion = {
      version: s.versions.length + 1,
      config: clone(config),
      createdAt: this.now().toISOString(),
    };
    s.versions.push(v);
    return v;
  }
}
