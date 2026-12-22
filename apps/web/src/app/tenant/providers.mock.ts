import { Provider } from '@angular/core';
import { Routes } from '@angular/router';
import { MockVaultApi } from '../api/mock-vault-api';
import { VAULT_API } from '../api/vault-api';
import { CONFIG_SOURCE } from './config-source';
import { demoConfigSource } from './config-source.mock';

/** Demo data in memory, standing in for the api. Never in a production build: see scripts/mock-guard.mjs. */
export const dataProviders: Provider[] = [
  { provide: CONFIG_SOURCE, useValue: demoConfigSource },
  // Routes that are not in the API contract yet.
  { provide: VAULT_API, useClass: MockVaultApi },
];

export const sourceRoutes: Routes = [
  {
    path: 'admin/preview',
    loadComponent: () => import('../admin/preview.component').then((m) => m.AdminPreviewComponent),
  },
];
