import { Preferences } from '@capacitor/preferences';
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
  void bootstrap({
    cache: new ConfigCache(Preferences, tenantId),
    // Looked up at call time: the native layer replaces the global fetch.
    fetchConfig: () => fetchPageConfig({ apiOrigin, tenantId, fetch: (url, init) => globalThis.fetch(url, init) }),
    show: (screen) => render(root, screen),
  });
}
