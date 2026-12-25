import { LivePageConfig, parseLive } from './page-config';

/** The part of the Preferences plugin the cache needs. */
export interface KeyValueStore {
  get(options: { key: string }): Promise<{ value: string | null }>;
  set(options: { key: string; value: string }): Promise<void>;
  remove(options: { key: string }): Promise<void>;
}

/**
 * The last good page config on the device. A broken or unreadable entry counts as none, and a device that cannot
 * write still shows what the server sent.
 */
export class ConfigCache {
  private readonly key: string;

  constructor(
    private readonly store: KeyValueStore,
    private readonly tenantId: string,
  ) {
    this.key = `page-config:${tenantId}`;
  }

  async read(): Promise<LivePageConfig | null> {
    try {
      const { value } = await this.store.get({ key: this.key });
      return value ? parseLive(JSON.parse(value), this.tenantId) : null;
    } catch {
      return null;
    }
  }

  async write(live: LivePageConfig): Promise<void> {
    const value = JSON.stringify({ tenant_id: live.tenantId, version: live.version, config: live.config, sip_enabled: live.sipEnabled });
    await this.store.set({ key: this.key, value }).catch((error) => console.error(error));
  }

  async clear(): Promise<void> {
    await this.store.remove({ key: this.key }).catch((error) => console.error(error));
  }
}
