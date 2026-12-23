import { inject, Injectable } from '@angular/core';
import { FlagPage, FlagRule, FlagStatus, FraudFlag, FraudSettings, FraudSettingsVersion, Resolution } from './fraud-types';
import { StaffApi } from './staff-api';

const BASE = '/v1/admin/fraud';

/** The owner's fraud review calls. Signing in and refreshing stay in {@link StaffApi}. */
@Injectable({ providedIn: 'root' })
export class FraudApi {
  private readonly staff = inject(StaffApi);

  flags(filter: { status: FlagStatus | ''; rule: FlagRule | ''; cursor?: string }): Promise<FlagPage> {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(filter)) if (v) q.set(k, v);
    const query = q.toString();
    return this.staff.call<FlagPage>('GET', `${BASE}/flags${query ? `?${query}` : ''}`);
  }

  flag(uuid: string): Promise<FraudFlag> {
    return this.staff.call<FraudFlag>('GET', `${BASE}/flags/${encodeURIComponent(uuid)}`);
  }

  resolve(uuid: string, resolution: Resolution, note: string): Promise<FraudFlag> {
    return this.staff.call<FraudFlag>('POST', `${BASE}/flags/${encodeURIComponent(uuid)}/resolve`, { resolution, note });
  }

  settings(): Promise<FraudSettingsVersion> {
    return this.staff.call<FraudSettingsVersion>('GET', `${BASE}/settings`);
  }

  saveSettings(settings: FraudSettings, note: string): Promise<FraudSettingsVersion> {
    return this.staff.call<FraudSettingsVersion>('PUT', `${BASE}/settings`, { settings, note });
  }

  history(): Promise<FraudSettingsVersion[]> {
    return this.staff.call<{ items: FraudSettingsVersion[] }>('GET', `${BASE}/settings/history`).then((r) => r.items);
  }
}
