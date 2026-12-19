import { RenderMode, ServerRoute } from '@angular/ssr';

// Tenant comes from the request host, so pages are rendered per request, never prerendered.
export const serverRoutes: ServerRoute[] = [{ path: '**', renderMode: RenderMode.Server }];
