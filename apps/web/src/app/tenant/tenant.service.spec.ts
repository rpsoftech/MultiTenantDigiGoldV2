import { REQUEST } from '@angular/core';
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

  it('prefers forwarded host', async () => {
    const source = new InMemoryConfigSource();
    source.addTenant('t-one', ['one.test'], sampleConfig('One'));
    TestBed.configureTestingModule({
      providers: [
        { provide: CONFIG_SOURCE, useValue: source },
        { provide: REQUEST, useValue: new Request('http://x/', { headers: { host: 'internal', 'x-forwarded-host': 'one.test' } }) },
      ],
    });
    expect((await TestBed.inject(TenantService).load())?.tenantId).toBe('t-one');
  });
});
