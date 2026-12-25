import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The owner's invoice and reconciliation screens. */
export const invoiceRoutes: Routes = [
  { path: 'admin/invoice-settings', loadComponent: () => import('./invoice-settings.component').then((m) => m.InvoiceSettingsComponent) },
  { path: 'admin/invoices', loadComponent: () => import('./invoices.component').then((m) => m.InvoicesComponent) },
  { path: 'admin/reconciliation', loadComponent: () => import('./reconciliation.component').then((m) => m.ReconciliationComponent) },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const invoiceServerRoutes: ServerRoute[] = invoiceRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
