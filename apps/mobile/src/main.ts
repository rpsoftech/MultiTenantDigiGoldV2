import { KeychainAccess, SecureStorage } from '@aparajita/capacitor-secure-storage';
import { App as Phone } from '@capacitor/app';
import { Capacitor } from '@capacitor/core';
import { Preferences } from '@capacitor/preferences';
import { Api } from './api';
import { App } from './app';
import { handleBack } from './back';
import { bootstrap } from './bootstrap';
import { ConfigCache } from './cache';
import { fetchPageConfig } from './page-config';
import { render } from './render';
import { memoryStore, SecureItems, secureStore } from './secure-store';
import './styles.css';

const root = document.getElementById('app')!;
const tenantId = __TENANT_UUID__;
const apiOrigin = __API_ORIGIN__;

const keychain: SecureItems = {
  getItem: (key) => SecureStorage.getItem(key),
  setItem: async (key, value) => {
    // Never carried to another device with a backup.
    await SecureStorage.setDefaultKeychainAccess(KeychainAccess.whenUnlockedThisDeviceOnly);
    await SecureStorage.setItem(key, value);
  },
  removeItem: (key) => SecureStorage.removeItem(key),
};

if (!tenantId || !apiOrigin) {
  render(root, { kind: 'not_configured' });
} else {
  // Looked up at call time: the native layer replaces the global fetch.
  const nativeFetch: typeof fetch = (url, init) => globalThis.fetch(url, init);
  // The web build only serves tests, so its sign in lasts as long as the page.
  const store = Capacitor.isNativePlatform() ? secureStore(keychain, Preferences) : memoryStore();
  const app = new App(root, new Api({ apiOrigin, tenantId, fetch: nativeFetch, store }));
  if (Capacitor.isNativePlatform()) handleBack(Phone, app);
  void bootstrap({
    cache: new ConfigCache(Preferences, tenantId),
    fetchConfig: () => fetchPageConfig({ apiOrigin, tenantId, fetch: nativeFetch }),
    show: (screen) => app.show(screen),
  });
}
