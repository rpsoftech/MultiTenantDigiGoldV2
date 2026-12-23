import { RenderMode, ServerRoute } from '@angular/ssr';
import { integrationServerRoutes } from './staff/integrations.routes';
import { shopServerRoutes } from './staff/shop.routes';

// Tenant comes from the request host, so pages are rendered per request, never prerendered.
export const serverRoutes: ServerRoute[] = [
  // The staff session lives in the browser, so there is nothing to render for these on the server.
  { path: 'admin/login', renderMode: RenderMode.Client },
  { path: 'admin/pricing', renderMode: RenderMode.Client },
  { path: 'admin/fraud', renderMode: RenderMode.Client },
  ...integrationServerRoutes,
  ...shopServerRoutes,
  { path: '**', renderMode: RenderMode.Server },
];
