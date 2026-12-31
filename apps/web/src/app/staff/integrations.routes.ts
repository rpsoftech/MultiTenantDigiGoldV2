import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The owner's integration screens. */
export const integrationRoutes: Routes = [
  { path: 'admin/provider-configs', loadComponent: () => import('./provider-configs.component').then((m) => m.ProviderConfigsComponent) },
  { path: 'admin/webhooks', loadComponent: () => import('./webhooks.component').then((m) => m.WebhooksComponent) },
  { path: 'admin/api-keys', loadComponent: () => import('./api-keys.component').then((m) => m.ApiKeysComponent) },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const integrationServerRoutes: ServerRoute[] = integrationRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
