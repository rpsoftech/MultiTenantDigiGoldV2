import { inject, Injectable } from '@angular/core';
import { TenantConfig } from '@digigold/config-schema';
import { StaffApi } from './staff-api';

export interface PageConfigVersion {
  /** 0 is the default of a shop that saved nothing. */
  version: number;
  schema_version: number;
  published_at?: string;
  live: boolean;
  config?: TenantConfig;
}

/** The owner's saved versions of the shop's pages. The session is that of `StaffApi`. */
@Injectable({ providedIn: 'root' })
export class PageConfigApi {
  private readonly staff = inject(StaffApi);

  /** The public read: it also answers for a shop that has saved nothing. */
  live(): Promise<PageConfigVersion> {
    return this.staff.call('GET', '/v1/page-config');
  }

  versions(): Promise<PageConfigVersion[]> {
    return this.staff.call<{ items: PageConfigVersion[] }>('GET', '/v1/admin/page-config/versions').then((r) => r.items);
  }

  version(version: number): Promise<PageConfigVersion> {
    return this.staff.call('GET', `/v1/admin/page-config/versions/${version}`);
  }

  /** `base` is the live version the change was made from. */
  save(base: number, config: unknown): Promise<PageConfigVersion> {
    return this.staff.call('PUT', '/v1/admin/page-config', { base_version: base, config });
  }

  restore(base: number, version: number): Promise<PageConfigVersion> {
    return this.staff.call('POST', `/v1/admin/page-config/versions/${version}/restore`, { base_version: base });
  }
}
