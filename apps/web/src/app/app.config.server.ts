import { mergeApplicationConfig, ApplicationConfig } from '@angular/core';
import { provideServerRendering, withRoutes } from '@angular/ssr';
import { appConfig } from './app.config';
import { serverRoutes } from './app.routes.server';
import { PAGE_CONFIG_TRANSPORT } from './tenant/api-config-source';
import { pageConfigTransport } from '../server/page-config-transport';

const serverConfig: ApplicationConfig = {
  providers: [
    provideServerRendering(withRoutes(serverRoutes)),
    // The server asks the api directly, naming the tenant by the request's host.
    { provide: PAGE_CONFIG_TRANSPORT, useFactory: () => pageConfigTransport(process.env['API_ORIGIN']) },
  ]
};

export const config = mergeApplicationConfig(appConfig, serverConfig);
