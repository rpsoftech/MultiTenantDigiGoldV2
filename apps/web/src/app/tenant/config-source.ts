import { InjectionToken } from '@angular/core';
import { ConfigSource } from '@digigold/config-schema';

/** Where the tenant's page config comes from. `providers.ts` chooses the source for a build. */
export const CONFIG_SOURCE = new InjectionToken<ConfigSource>('CONFIG_SOURCE');
