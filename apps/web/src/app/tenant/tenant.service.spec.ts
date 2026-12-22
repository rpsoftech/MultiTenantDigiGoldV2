import { REQUEST, TransferState, makeStateKey } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { InMemoryConfigSource, sampleConfig } from '@digigold/config-schema';
import { CONFIG_SOURCE } from './config-source';
import { TenantService } from './tenant.service';

function setup(host: string | null) {
  const source = new InMemoryConfigSource();
  source.addTenant('t-one', ['one.test'], sampleConfig('One'));
  source.addTenant('t-two', ['two.test'], sampleConfig('Two'));
  const providers: any[] = [{ provide: CONFIG_SOURCE, useValue: source }];
  if (host !== null) providers.push({ provide: REQUEST, useValue: new Request('http://x/', { headers: { host } }) });
  TestBed.configureTestingModule({ providers });
  return TestBed.inject(TenantService);
}

describe('TenantService', () => {
  it('resolves tenant from request host', async () => {
    const ctx = await setup('two.test').load();
    expect(ctx?.tenantId).toBe('t-two');
    expect((ctx?.config.pages['home']?.sections[0] as any).props.brandName).toBe('Two');
  });

  it('ignores port', async () => {
    expect((await setup('one.test:4000').load())?.tenantId).toBe('t-one');
  });

  it('returns null for unknown domain', async () => {
    expect(await setup('evil.test').load()).toBeNull();
  });

  afterEach(() => {
    delete process.env['TRUST_PROXY'];
  });

  it('never prefers a forwarded host, even when the environment trusts a proxy', async () => {
    process.env['TRUST_PROXY'] = 'true';
    const source = new InMemoryConfigSource();
    source.addTenant('t-one', ['one.test'], sampleConfig('One'));
    TestBed.configureTestingModule({
      providers: [
        { provide: CONFIG_SOURCE, useValue: source },
        { provide: REQUEST, useValue: new Request('http://x/', { headers: { host: 'internal', 'x-forwarded-host': 'one.test' } }) },
      ],
    });
    const svc = TestBed.inject(TenantService);
    expect(svc.host()).toBe('internal');
    expect(await svc.load()).toBeNull();
  });

  it('ignores forwarded host when proxy is not trusted', async () => {
    const source = new InMemoryConfigSource();
    source.addTenant('t-one', ['one.test'], sampleConfig('One'));
    source.addTenant('t-two', ['two.test'], sampleConfig('Two'));
    TestBed.configureTestingModule({
      providers: [
        { provide: CONFIG_SOURCE, useValue: source },
        { provide: REQUEST, useValue: new Request('http://x/', { headers: { host: 'two.test', 'x-forwarded-host': 'one.test' } }) },
      ],
    });
    expect((await TestBed.inject(TenantService).load())?.tenantId).toBe('t-two');
  });

  it('hands server result to the browser through TransferState', async () => {
    const svc = setup('one.test');
    const transfer = TestBed.inject(TransferState);
    const key = makeStateKey<unknown>('tenant-context');
    await svc.load();
    expect((transfer.get(key, null) as any)?.tenantId).toBe('t-one');
  });

  it('browser uses transferred context once and then clears it', async () => {
    const source = new InMemoryConfigSource();
    TestBed.configureTestingModule({ providers: [{ provide: CONFIG_SOURCE, useValue: source }] });
    const transfer = TestBed.inject(TransferState);
    const key = makeStateKey<unknown>('tenant-context');
    const ctx = { tenantId: 'from-server', version: 3, config: sampleConfig('S') };
    transfer.set(key, ctx);
    const svc = TestBed.inject(TenantService);
    expect(await svc.load()).toEqual(ctx);
    expect(transfer.hasKey(key)).toBe(false);
  });

  it('browser falls back to document location host when there is no request', async () => {
    const source = new InMemoryConfigSource();
    source.addTenant('t-local', ['localhost'], sampleConfig('L'));
    TestBed.configureTestingModule({ providers: [{ provide: CONFIG_SOURCE, useValue: source }] });
    const svc = TestBed.inject(TenantService);
    expect(svc.host()).toBe(document.location.host);
    const doc = { location: { host: 'localhost:4200' }, getElementById: () => null };
    TestBed.resetTestingModule();
    TestBed.configureTestingModule({
      providers: [
        { provide: CONFIG_SOURCE, useValue: source },
        { provide: (await import('@angular/common')).DOCUMENT, useValue: doc },
      ],
    });
    const svc2 = TestBed.inject(TenantService);
    expect(svc2.host()).toBe('localhost:4200');
    expect(await svc2.tenantId()).toBe('t-local');
  });
});
