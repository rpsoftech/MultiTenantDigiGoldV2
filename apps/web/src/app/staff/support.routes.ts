import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The shop staff's support ticket screen. */
export const staffSupportRoutes: Routes = [
  { path: 'admin/support', loadComponent: () => import('./support-desk.component').then((m) => m.SupportDeskComponent) },
];

// The staff session lives in the browser, so there is nothing to render for this on the server.
export const staffSupportServerRoutes: ServerRoute[] = staffSupportRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
