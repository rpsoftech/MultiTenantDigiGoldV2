import { InjectionToken } from '@angular/core';
import { ConfigSource, customerPages, InMemoryConfigSource, sampleConfig, TenantConfig } from '@digigold/config-schema';

export const CONFIG_SOURCE = new InjectionToken<ConfigSource>('CONFIG_SOURCE');

/**
 * Mock source used until the backend API exists.
 * One shared instance, so the server keeps state between requests.
 */
function withCustomerPages(brand: string): TenantConfig {
  const c = sampleConfig(brand);
  return { ...c, pages: { ...c.pages, ...customerPages(brand) } };
}

const demo = new InMemoryConfigSource();
demo.addTenant('11111111-1111-4111-8111-111111111111', ['localhost', 'shop-one.test'], withCustomerPages('Shop One'));
demo.addTenant('22222222-2222-4222-8222-222222222222', ['shop-two.test'], withCustomerPages('Shop Two'));

export const demoConfigSource: ConfigSource = demo;
