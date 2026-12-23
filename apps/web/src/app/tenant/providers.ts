import { Provider } from '@angular/core';
import { Routes } from '@angular/router';
import { CONFIG_SOURCE } from './config-source';
import { ApiConfigSource } from './api-config-source';

/**
 * What a build gets its data from: the api. The `development` and `demo` configurations in angular.json replace this
 * file with `providers.mock.ts`.
 */
export const dataProviders: Provider[] = [{ provide: CONFIG_SOURCE, useClass: ApiConfigSource }];

/** The draft preview needs a source that can save drafts. The api cannot yet, so the route is left out. */
export const sourceRoutes: Routes = [];
