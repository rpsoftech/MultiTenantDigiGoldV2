import { Routes } from '@angular/router';
import { RenderMode, ServerRoute } from '@angular/ssr';

/** The owner's page config editor, and the inside of its preview frame. */
export const pageConfigRoutes: Routes = [
  {
    path: 'admin/page-config',
    loadComponent: () => import('./page-config.component').then((m) => m.PageConfigComponent),
    canDeactivate: [(screen: { canLeave(): boolean }) => screen.canLeave()],
  },
  {
    path: 'admin/page-config/preview',
    loadComponent: () => import('./page-config-preview-frame.component').then((m) => m.PageConfigPreviewFrameComponent),
  },
];

// The staff session lives in the browser, so there is nothing to render for these on the server.
export const pageConfigServerRoutes: ServerRoute[] = pageConfigRoutes.map((r) => ({ path: r.path!, renderMode: RenderMode.Client }));
