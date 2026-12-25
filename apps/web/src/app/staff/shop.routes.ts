import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';
import { sipOnly } from '../tenant/sip-availability';

/** The owner's screens for running the shop. */
export const shopRoutes: Routes = [
  { path: 'admin/dashboard', loadComponent: () => import('./dashboard.component').then((m) => m.DashboardComponent) },
  { path: 'admin/sips', canActivate: [sipOnly('/admin/dashboard')], loadComponent: () => import('./shop-sips.component').then((m) => m.ShopSipsComponent) },
  { path: 'admin/customers', loadComponent: () => import('./customers.component').then((m) => m.CustomersComponent) },
  { path: 'admin/customers/:uuid', loadComponent: () => import('./customer.component').then((m) => m.CustomerComponent) },
  { path: 'admin/transactions', loadComponent: () => import('./transactions.component').then((m) => m.TransactionsComponent) },
  { path: 'admin/refunds', loadComponent: () => import('./failed-refunds.component').then((m) => m.FailedRefundsComponent) },
  { path: 'admin/vendor-orders', loadComponent: () => import('./vendor-orders.component').then((m) => m.VendorOrdersComponent) },
  { path: 'admin/staff', loadComponent: () => import('./team.component').then((m) => m.TeamComponent) },
  { path: 'admin/exports', loadComponent: () => import('./data-exports.component').then((m) => m.DataExportsComponent) },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const shopServerRoutes: ServerRoute[] = shopRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
