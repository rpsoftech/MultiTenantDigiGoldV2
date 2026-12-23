import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The owner's page config editor. */
export const pageConfigRoutes: Routes = [
  { path: 'admin/page-config', loadComponent: () => import('./page-config.component').then((m) => m.PageConfigComponent) },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const pageConfigServerRoutes: ServerRoute[] = pageConfigRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
