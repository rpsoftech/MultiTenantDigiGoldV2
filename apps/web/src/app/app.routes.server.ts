import { RenderMode, ServerRoute } from '@angular/ssr';
import { platformServerRoutes } from './platform/platform.routes';
import { invoiceServerRoutes } from './staff/invoices.routes';
import { customerExtraServerRoutes } from './customer-extra/customer-extra.routes';
import { counterServerRoutes } from './staff/counter.routes';
import { integrationServerRoutes } from './staff/integrations.routes';
import { pageConfigServerRoutes } from './staff/page-config.routes';
import { staffSupportServerRoutes } from './staff/support.routes';
import { shopServerRoutes } from './staff/shop.routes';

// Tenant comes from the request host, so pages are rendered per request, never prerendered.
export const serverRoutes: ServerRoute[] = [
  // The staff session lives in the browser, so there is nothing to render for these on the server.
  { path: 'admin/acting', renderMode: RenderMode.Client },
  { path: 'admin/login', renderMode: RenderMode.Client },
  { path: 'admin/pricing', renderMode: RenderMode.Client },
  { path: 'admin/fraud', renderMode: RenderMode.Client },
  ...integrationServerRoutes,
  ...platformServerRoutes,
  ...pageConfigServerRoutes,
  ...invoiceServerRoutes,
  { path: 'admin/password', renderMode: RenderMode.Client },
  { path: 'admin/forgot', renderMode: RenderMode.Client },
  { path: 'admin/reset', renderMode: RenderMode.Client },
  ...staffSupportServerRoutes,
  ...customerExtraServerRoutes,
  ...shopServerRoutes,
  ...counterServerRoutes,
  { path: '**', renderMode: RenderMode.Server },
];
