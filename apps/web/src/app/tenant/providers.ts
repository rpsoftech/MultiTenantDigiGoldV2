import { DOCUMENT } from '@angular/common';
import { inject, Provider, REQUEST } from '@angular/core';
import { Routes } from '@angular/router';
import { CONFIG_SOURCE } from './config-source';
import { ApiConfigSource, PAGE_CONFIG_TRANSPORT } from './api-config-source';
import { apiSipEnabled } from './api-sip-availability';
import { SIP_ENABLED } from './sip-availability';

/**
 * What a build gets its data from: the api. The `development` and `demo` configurations in angular.json replace this
 * file with `providers.mock.ts`.
 */
export const dataProviders: Provider[] = [
  { provide: CONFIG_SOURCE, useClass: ApiConfigSource },
  {
    provide: SIP_ENABLED,
    useFactory: () => {
      const request = inject(REQUEST, { optional: true });
      const doc = inject(DOCUMENT);
      // The same host the tenant is found by, see TenantService.
      return apiSipEnabled(inject(PAGE_CONFIG_TRANSPORT), () => request?.headers.get('host') ?? doc.location?.host ?? '');
    },
  },
];

/** The draft preview needs a source that can save drafts. The api cannot yet, so the route is left out. */
export const sourceRoutes: Routes = [];
