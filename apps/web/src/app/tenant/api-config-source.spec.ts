import { REQUEST, RESPONSE_INIT } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { sampleConfig } from '@digigold/config-schema';
import { HomeComponent } from '../home.component';
import { ApiConfigSource, ConfigUnavailableError, PAGE_CONFIG_TRANSPORT, PageConfigAnswer } from './api-config-source';
import { CONFIG_SOURCE } from './config-source';
import { TenantService } from './tenant.service';

const ok = (body: unknown): PageConfigAnswer => ({ status: 200, body: JSON.stringify(body) });
const good = { tenant_id: 't-api', version: 4, published_at: '2026-01-01T00:00:00Z', config: sampleConfig('From Api') };

function setup(answer: () => Promise<PageConfigAnswer>, host = 'shop.test', response: ResponseInit = {}) {
  const hosts: string[] = [];
  TestBed.configureTestingModule({
    providers: [
      { provide: CONFIG_SOURCE, useClass: ApiConfigSource },
      {
        provide: PAGE_CONFIG_TRANSPORT,
        useValue: (h: string) => {
          hosts.push(h);
          return answer();
        },
      },
      { provide: REQUEST, useValue: new Request('http://x/', { headers: { host } }) },
      { provide: RESPONSE_INIT, useValue: response },
    ],
  });
  return { tenants: TestBed.inject(TenantService), hosts, response };
}

describe('ApiConfigSource', () => {
  beforeEach(() => vi.spyOn(console, 'error').mockImplementation(() => {}));
  afterEach(() => vi.restoreAllMocks());

  it("loads the tenant's published config for the request host with one call", async () => {
    const { tenants, hosts } = setup(async () => ok(good));
    const ctx = await tenants.load();
    expect(ctx).toEqual({ tenantId: 't-api', version: 4, config: good.config });
    expect(hosts).toEqual(['shop.test']);
  });

  it('serves the default of a new tenant, which has version 0', async () => {
    const { tenants } = setup(async () => ok({ ...good, version: 0, published_at: undefined }));
    expect((await tenants.load())?.version).toBe(0);
  });

  it.each([404, 403])('has no shop on %i', async (status) => {
    const { tenants, response } = setup(async () => ({ status, body: '' }));
    expect(await tenants.load()).toBeNull();
    expect(response.status).toBeUndefined();
  });

  it.each([
    ['a server error', async () => ({ status: 500, body: '' })],
    ['no answer', async () => Promise.reject(new Error('down'))],
    ['a body that is not json', async () => ({ status: 200, body: '<html>' })],
    ['no config', async () => ok({ tenant_id: 't', version: 1 })],
    ['a config that does not validate', async () => ok({ ...good, config: { schemaVersion: 1 } })],
    ['a newer schema', async () => ok({ ...good, config: { ...good.config, schemaVersion: 99 } })],
    ['no tenant id', async () => ok({ version: 1, config: good.config })],
  ])('is unavailable on %s, and the page answers 503', async (_name, answer) => {
    const { tenants, response } = setup(answer);
    await expect(tenants.load()).rejects.toBeInstanceOf(ConfigUnavailableError);
    expect(response.status).toBe(503);
  });

  it('keeps the health check on loopback at 200', async () => {
    const { tenants, response } = setup(async () => ({ status: 500, body: '' }), '127.0.0.1:4000');
    await expect(tenants.load()).rejects.toThrow();
    expect(response.status).toBeUndefined();
  });

  it('refuses drafts and publishing', async () => {
    setup(async () => ok(good));
    const source = TestBed.inject(CONFIG_SOURCE);
    await expect(source.publish('t-api')).rejects.toThrow('not available');
    await expect(source.getDraft('t-api')).rejects.toThrow('not available');
  });

  it('tells the visitor to try again when the api is down, not that the shop is gone', async () => {
    setup(async () => ({ status: 503, body: '' }));
    const f = TestBed.createComponent(HomeComponent);
    await f.whenStable();
    await new Promise((r) => setTimeout(r));
    f.detectChanges();
    expect(f.nativeElement.querySelector('.missing')?.textContent).toContain('We could not load this shop.');
  });
});
