import { Provider } from '@angular/core';
import { Routes } from '@angular/router';
import { mockCheckout, MockVaultApi } from '../api/mock-vault-api';
import { VAULT_API } from '../api/vault-api';
import { CHECKOUTS } from '../checkout/payment-checkout';
import { CONFIG_SOURCE } from './config-source';
import { demoConfigSource } from './config-source.mock';

/** Demo data in memory, standing in for the api. Never in a production build: see scripts/mock-guard.mjs. */
export const dataProviders: Provider[] = [
  { provide: CONFIG_SOURCE, useValue: demoConfigSource },
  { provide: VAULT_API, useClass: MockVaultApi },
  { provide: CHECKOUTS, useValue: { demo: mockCheckout } },
];

export const sourceRoutes: Routes = [
  {
    path: 'admin/preview',
    loadComponent: () => import('../admin/preview.component').then((m) => m.AdminPreviewComponent),
  },
];
