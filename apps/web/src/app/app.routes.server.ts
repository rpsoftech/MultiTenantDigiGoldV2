import { RenderMode, ServerRoute } from '@angular/ssr';
import { invoiceServerRoutes } from './staff/invoices.routes';
import { integrationServerRoutes } from './staff/integrations.routes';

// Tenant comes from the request host, so pages are rendered per request, never prerendered.
export const serverRoutes: ServerRoute[] = [
  // The staff session lives in the browser, so there is nothing to render for these on the server.
  { path: 'admin/login', renderMode: RenderMode.Client },
  { path: 'admin/pricing', renderMode: RenderMode.Client },
  { path: 'admin/fraud', renderMode: RenderMode.Client },
  ...integrationServerRoutes,
  ...invoiceServerRoutes,
  { path: 'admin/password', renderMode: RenderMode.Client },
  { path: 'admin/forgot', renderMode: RenderMode.Client },
  { path: 'admin/reset', renderMode: RenderMode.Client },
  { path: '**', renderMode: RenderMode.Server },
];
