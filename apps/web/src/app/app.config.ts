import { provideHttpClient, withFetch } from '@angular/common/http';
import { ApplicationConfig, isDevMode, provideBrowserGlobalErrorListeners } from '@angular/core';
import { provideClientHydration } from '@angular/platform-browser';
import { provideRouter, withComponentInputBinding } from '@angular/router';
import { routes } from './app.routes';
import { MockVaultApi } from './api/mock-vault-api';
import { VAULT_API } from './api/vault-api';
import { CONFIG_SOURCE, demoConfigSource } from './tenant/config-source';

export const appConfig: ApplicationConfig = {
  providers: [
    provideBrowserGlobalErrorListeners(),
    provideRouter(routes, withComponentInputBinding()),
    provideHttpClient(withFetch()),
    provideClientHydration(),
    { provide: CONFIG_SOURCE, useValue: demoConfigSource },
    // Routes that are not in the API contract yet. The stand-in exists only in a development build.
    ...(isDevMode() ? [{ provide: VAULT_API, useClass: MockVaultApi }] : []),
  ],
};
