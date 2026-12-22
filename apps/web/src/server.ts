import {
  AngularNodeAppEngine,
  createNodeRequestHandler,
  isMainModule,
  writeResponseToNodeResponse,
} from '@angular/ssr/node';
import express from 'express';
import { join } from 'node:path';
import { apiTenantLookup, HostGuard } from './server/host-guard';

const browserDistFolder = join(import.meta.dirname, '../browser');

const app = express();
// The host guard below is the host check, so the engine accepts whatever passes it. No forwarded header is trusted,
// whatever the environment says: the guard only looks at Host.
const angularApp = new AngularNodeAppEngine({ allowedHosts: ['*'], trustProxyHeaders: [] });

const apiOrigin = process.env['API_ORIGIN'];
const hostGuard = new HostGuard({
  env: process.env,
  lookup: apiOrigin ? apiTenantLookup(apiOrigin) : undefined,
});

/**
 * Reject unknown hosts before anything else is served.
 */
app.use((req, res, next) => {
  // Only a path may follow the host. An absolute target, or one URL parsing reads as protocol-relative ("//" or
  // "/\\"), names another host.
  if (!/^\/(?![/\\])/.test(req.url)) {
    res.status(400).type('text/plain').send('Bad request');
    return;
  }
  hostGuard
    .check(req.headers.host)
    .then((verdict) => {
      if (verdict === 'allowed') next();
      else if (verdict === 'unavailable') res.status(503).type('text/plain').send('Try again shortly');
      else res.status(400).type('text/plain').send('Unknown host');
    })
    .catch(next);
});

/**
 * Example Express Rest API endpoints can be defined here.
 * Uncomment and define endpoints as necessary.
 *
 * Example:
 * ```ts
 * app.get('/api/{*splat}', (req, res) => {
 *   // Handle API request
 * });
 * ```
 */

/**
 * Serve static files from /browser
 */
app.use(
  express.static(browserDistFolder, {
    maxAge: '1y',
    index: false,
    redirect: false,
  }),
);

/**
 * Handle all other requests by rendering the Angular application.
 */
app.use((req, res, next) => {
  angularApp
    .handle(req)
    .then((response) =>
      response ? writeResponseToNodeResponse(response, res) : next(),
    )
    .catch(next);
});

/**
 * Start the server if this module is the main entry point, or it is ran via PM2.
 * The server listens on the port defined by the `PORT` environment variable, or defaults to 4000.
 */
if (isMainModule(import.meta.url) || process.env['pm_id']) {
  const port = process.env['PORT'] || 4000;
  app.listen(port, (error) => {
    if (error) {
      throw error;
    }

    console.log(`Node Express server listening on http://localhost:${port}`);
  });
}

/**
 * Request handler used by the Angular CLI (for dev-server and during build) or Firebase Cloud Functions.
 */
export const reqHandler = createNodeRequestHandler(app);
