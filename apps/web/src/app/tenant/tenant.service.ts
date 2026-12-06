import { DOCUMENT } from '@angular/common';
import { inject, Injectable, makeStateKey, REQUEST, TransferState } from '@angular/core';
import { ConfigVersion, TenantConfig } from '@digigold/config-schema';
import { CONFIG_SOURCE } from './config-source';

export interface TenantContext {
  tenantId: string;
  version: number;
  config: TenantConfig;
}

const CONTEXT_KEY = makeStateKey<TenantContext | null>('tenant-context');

/** Resolves the tenant from the request host and loads its published config. */
@Injectable({ providedIn: 'root' })
export class TenantService {
  private readonly source = inject(CONFIG_SOURCE);
  private readonly request = inject(REQUEST, { optional: true });
  private readonly doc = inject(DOCUMENT);
  private readonly transfer = inject(TransferState);

  /** The host of the current request: header on the server, location in the browser. */
  host(): string {
    const fromRequest = this.trustProxy()
      ? (this.request?.headers.get('x-forwarded-host') ?? this.request?.headers.get('host'))
      : this.request?.headers.get('host');
    return (fromRequest ?? this.doc.location?.host ?? '').split(',')[0]!.trim();
  }

  /** Forwarded host is only honoured when deploy config says a trusted proxy sets it. */
  private trustProxy(): boolean {
    return typeof process !== 'undefined' && process.env?.['TRUST_PROXY'] === 'true';
  }

  async tenantId(): Promise<string | null> {
    return this.source.resolveTenant(this.host());
  }

  /** Published context. The server result is handed to the browser so first paint matches. */
  async load(): Promise<TenantContext | null> {
    const cached = this.transfer.get(CONTEXT_KEY, null);
    if (cached) {
      this.transfer.remove(CONTEXT_KEY);
      return cached;
    }
    const tenantId = await this.tenantId();
    if (!tenantId) return null;
    const published: ConfigVersion | null = await this.source.getPublished(tenantId);
    if (!published) return null;
    const ctx: TenantContext = { tenantId, version: published.version, config: published.config };
    if (this.request) this.transfer.set(CONTEXT_KEY, ctx);
    return ctx;
  }
}
