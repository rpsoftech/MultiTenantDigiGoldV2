import { Preferences } from '@capacitor/preferences';
import { Api } from './api';
import { App } from './app';
import { bootstrap } from './bootstrap';
import { ConfigCache } from './cache';
import { fetchPageConfig } from './page-config';
import { render } from './render';
import './styles.css';

const root = document.getElementById('app')!;
const tenantId = __TENANT_UUID__;
const apiOrigin = __API_ORIGIN__;

if (!tenantId || !apiOrigin) {
  render(root, { kind: 'not_configured' });
} else {
  // Looked up at call time: the native layer replaces the global fetch.
  const nativeFetch: typeof fetch = (url, init) => globalThis.fetch(url, init);
  const app = new App(root, new Api({ apiOrigin, tenantId, fetch: nativeFetch, store: Preferences }));
  void bootstrap({

    cache: new ConfigCache(Preferences, tenantId),
    fetchConfig: () => fetchPageConfig({ apiOrigin, tenantId, fetch: nativeFetch }),
    show: (screen) => app.show(screen),
  });
}
