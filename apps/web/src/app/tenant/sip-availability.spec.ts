import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { sampleConfig, TenantConfig } from '@digigold/config-schema';
import { CustomerLinksComponent } from '../customer-extra/customer-links.component';
import { ApiClient } from '../api/api-client';
import { StaffApi } from '../staff/staff-api';
import { StaffNavComponent } from '../staff/staff-nav.component';
import { markedTranslation, settle } from '../../testing/dom';
import { apiSipEnabled } from './api-sip-availability';
import { SIP_ENABLED, sipOnly, withoutSips } from './sip-availability';

const answering = (body: unknown, status = 200) => vi.fn(async () => ({ status, body: JSON.stringify(body) }));

function setup(on: boolean) {
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      markedTranslation(),
      { provide: SIP_ENABLED, useValue: async () => on },
      { provide: StaffApi, useValue: {} },
      { provide: ApiClient, useValue: {} },
    ],
  });
}

describe('SIP availability', () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    [{ sip_enabled: false }, false],
    [{ sip_enabled: true }, true],
    [{}, true],
  ])('reads %j from the api, once', async (body, on) => {
    const transport = answering(body);
    const ask = apiSipEnabled(transport, () => 'shop.test');
    expect(await ask()).toBe(on);
    expect(await ask()).toBe(on);
    expect(transport).toHaveBeenCalledTimes(1);
    expect(transport).toHaveBeenCalledWith('shop.test');
  });

  it('asks again after no answer', async () => {
    const transport = answering({}, 503);
    const ask = apiSipEnabled(transport, () => 'shop.test');
    expect(await ask()).toBe(true);
    await ask();
    expect(transport).toHaveBeenCalledTimes(2);
  });

  it.each([true, false])('puts SIP links in the customer and staff menus only when on: %s', async (on) => {
    setup(on);
    for (const [component, href] of [[CustomerLinksComponent, '/sip'], [StaffNavComponent, '/admin/sips']] as const) {
      const el = await settle(TestBed.createComponent<unknown>(component));
      expect(el.querySelector(`a[href="${href}"]`) !== null, href).toBe(on);
      expect(el.querySelector('a'), 'the other links stay').not.toBeNull();
    }
  });

  it.each([true, false])('opens a SIP screen only when on: %s', async (on) => {
    setup(on);
    const result = await TestBed.runInInjectionContext(() => sipOnly('/vault')({} as never, {} as never));
    expect(on ? result : TestBed.inject(Router).serializeUrl(result as never)).toBe(on ? true : '/vault');
  });

  it('takes SIP links, call to action and sections out of the pages', () => {
    const config: TenantConfig = sampleConfig('Shop');
    config.pages['sip'] = { sections: [{ type: 'sip', variant: 'card', props: { titleKey: 'sip.title', metals: ['gold'] } }] };
    config.pages['home']!.sections.push({ type: 'hero', variant: 'banner', props: { titleKey: 'hero.title', cta: { labelKey: 'nav.sip', href: '/sip' } } } as never);
    const out = JSON.stringify(withoutSips(config));
    expect(out).not.toContain('"/sip"');
    expect(out).not.toContain('"type":"sip"');
    expect(out).toContain('"/buy"');
    expect(JSON.stringify(config), 'the input is not changed').toContain('"type":"sip"');
  });
});
