import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The platform (super admin) screens. */
export const platformRoutes: Routes = [
  { path: 'platform/login', loadComponent: () => import('./platform-login.component').then((m) => m.PlatformLoginComponent) },
  { path: 'platform', pathMatch: 'full', loadComponent: () => import('./tenants.component').then((m) => m.TenantsComponent) },
  { path: 'platform/admins', loadComponent: () => import('./admins.component').then((m) => m.AdminsComponent) },
  { path: 'platform/password', loadComponent: () => import('./password.component').then((m) => m.PlatformPasswordComponent) },
  { path: 'platform/audit', loadComponent: () => import('./audit.component').then((m) => m.PlatformAuditComponent) },
  { path: 'platform/terms', loadComponent: () => import('./terms.component').then((m) => m.TermsComponent) },
  { path: 'platform/tickets', loadComponent: () => import('./tickets.component').then((m) => m.TicketsComponent) },
  { path: 'platform/tenants/:tenant', loadComponent: () => import('./tenant.component').then((m) => m.TenantComponent) },
  {
    path: 'platform/tenants/:tenant/appearance',
    loadComponent: () => import('./tenant-appearance.component').then((m) => m.TenantAppearanceComponent),
  },
  {
    path: 'platform/tenants/:tenant/providers',
    loadComponent: () => import('./tenant-providers.component').then((m) => m.TenantProvidersComponent),
  },
];

// The platform session lives in the browser, so there is nothing to render for these on the server.
export const platformServerRoutes: ServerRoute[] = platformRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
