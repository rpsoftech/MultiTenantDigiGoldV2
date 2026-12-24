import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The customer's KYC, invoice and support screens. */
export const customerExtraRoutes: Routes = [
  { path: 'kyc', loadComponent: () => import('./kyc.component').then((m) => m.KycComponent) },
  { path: 'purchases', loadComponent: () => import('./purchases.component').then((m) => m.PurchasesComponent) },
  { path: 'profile', loadComponent: () => import('./profile.component').then((m) => m.ProfileComponent) },
  { path: 'invoices', loadComponent: () => import('./invoices.component').then((m) => m.InvoicesComponent) },
  { path: 'support', loadComponent: () => import('./support.component').then((m) => m.SupportComponent) },
];

// The customer session lives in the browser, so there is nothing to render for these on the server.
export const customerExtraServerRoutes: ServerRoute[] = customerExtraRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
