import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The counter desk screens. Single segment paths: staff sign in only returns to those. */
export const counterRoutes: Routes = [
  { path: 'admin/counter', loadComponent: () => import('./counter-credit.component').then((m) => m.CounterCreditComponent) },
  { path: 'admin/withdrawals', loadComponent: () => import('./counter-queue.component').then((m) => m.CounterQueueComponent) },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const counterServerRoutes: ServerRoute[] = counterRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
