import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { customerPages, sampleConfig, SectionConfig, TenantConfig, validateConfig, VARIANTS } from '@digigold/config-schema';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { EN } from '../i18n/en';
import { PageConfigApi, PageConfigVersion } from './page-config-api';
import { canonical, toItems, toPage } from './page-config-draft';
import { fieldsOf, newSection, SECTION_TYPES } from './page-config-fields';
import { PageConfigComponent } from './page-config.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const version = (n: number, config: TenantConfig = sampleConfig('Live Shop')): PageConfigVersion => ({
  version: n, schema_version: 1, live: true, published_at: '2026-12-01T10:00:00Z', config,
});

async function setup(config?: TenantConfig) {
  sessionStorage.clear();
  const api = {
    live: vi.fn().mockResolvedValue(version(2, config)),
    versions: vi.fn().mockResolvedValue([version(2, config)]),
    version: vi.fn(),
    save: vi.fn().mockImplementation(async (base: number, c: TenantConfig) => version(base + 1, c)),
    restore: vi.fn(),
  };
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: PageConfigApi, useValue: api }, { provide: StaffApi, useValue: {} }, markedTranslation(seen)],
  });
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(PageConfigComponent);
  const el = await settle(f);
  const cards = () => [...el.querySelectorAll<HTMLElement>('li[data-type]')];
  const order = () => cards().map((c) => c.dataset['type']);
  const card = (type: string) => cards().find((c) => c.dataset['type'] === type)!;
  const press = async (target: string | Element) => {
    (typeof target === 'string' ? el.querySelector<HTMLElement>(target)! : (target as HTMLElement)).click();
    await settle(f);
  };
  const type = async (input: Element, value: string) => {
    (input as HTMLInputElement).value = value;
    input.dispatchEvent(new Event('input'));
    await settle(f);
  };
  const pick = async (select: Element, value: string) => {
    (select as HTMLSelectElement).value = value;
    select.dispatchEvent(new Event('change'));
    await settle(f);
  };
  const open = (t: string) => press(card(t).querySelector('.open')!);
  const sent = () => api.save.mock.calls.at(-1)![1] as TenantConfig;
  const home = () => sent().pages['home']!;
  const component = f.componentInstance;
  return { api, f, el, seen, cards, card, order, press, type, pick, open, sent, home, component };
}

describe('page editor, visual view', () => {
  it('is the first view and lists the sections of the home page', async () => {
    const { el, order, open, seen } = await setup();
    expect(el.querySelector('textarea')).toBeNull();
    expect(order()).toEqual(['header', 'hero', 'footer']);
    await open('header');
    await open('hero');
    const copy = el.cloneNode(true) as HTMLElement;
    copy.querySelectorAll('[data-value], app-staff-nav').forEach((n) => n.remove());
    expectAllTranslated(copy, seen);
  });

  it('reorders with the buttons, says so, and sends nothing before the save', async () => {
    const { api, el, card, order, press, home, component } = await setup();
    expect(component.dirty()).toBe(false);
    await press(card('header').querySelector('.down')!);
    expect(order()).toEqual(['hero', 'header', 'footer']);
    expect(el.querySelector('.spoken')?.textContent).toContain('pageconfig.spoken.moved');
    expect(el.querySelector('.unsaved')).not.toBeNull();
    expect(document.activeElement).toBe(card('header').querySelector('.down'));
    await press(card('header').querySelector('.down')!);
    // Last now, where "down" is disabled.
    expect(document.activeElement).toBe(card('header').querySelector('.up'));
    await press(card('header').querySelector('.up')!);
    expect(api.save).not.toHaveBeenCalled();
    await press('.save');
    expect(home().sections.map((s) => s.type)).toEqual(['hero', 'header', 'footer']);
    expect(component.dirty()).toBe(false);
    expect(order()).toEqual(['hero', 'header', 'footer']);
  });

  it('reorders by dragging the handle', async () => {
    const { f, card, cards, order } = await setup();
    cards().forEach((c, i) => (c.getBoundingClientRect = () => ({ top: 100 + i * 100, height: 100 }) as DOMRect));
    const handle = card('footer').querySelector('.handle')!;
    const send = async (type: string, clientY: number) => {
      handle.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, clientY, button: 0 }));
      await settle(f);
    };
    await send('pointerdown', 350);
    await send('pointermove', 120);
    expect(card('header').classList).toContain('drop-before');
    expect(order()).toEqual(['header', 'hero', 'footer']);
    await send('pointerup', 120);
    expect(order()).toEqual(['footer', 'header', 'hero']);
  });

  it('leaves the order alone when a drag is called off', async () => {
    const { f, card, cards, order } = await setup();
    cards().forEach((c, i) => (c.getBoundingClientRect = () => ({ top: 100 + i * 100, height: 100 }) as DOMRect));
    const handle = card('footer').querySelector('.handle')!;
    for (const [type, clientY] of [['pointerdown', 350], ['pointermove', 120]] as const) {
      handle.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, clientY, button: 0 }));
    }
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    handle.dispatchEvent(new MouseEvent('pointerup', { bubbles: true }));
    await settle(f);
    expect(order()).toEqual(['header', 'hero', 'footer']);
  });

  it('keeps a hidden section apart from the shown ones, and puts it back in its place', async () => {
    const { card, order, press, home, component } = await setup();
    await press(card('hero').querySelector('.hide')!);
    expect(order()).toEqual(['header', 'hero', 'footer']);
    expect(card('hero').classList).toContain('is-hidden');
    await press('.save');
    expect(home().sections.map((s) => s.type)).toEqual(['header', 'footer']);
    expect(home().hidden).toEqual([{ at: 1, section: sampleConfig().pages['home']!.sections[1] }]);
    await press(card('hero').querySelector('.hide')!);
    expect(component.dirty()).toBe(true);
    await press('.save');
    expect(home()).toEqual(sampleConfig('Live Shop').pages['home']);
  });

  it.each(SECTION_TYPES)('adds a %s section that is valid as it is, and removes it again', async (kind) => {
    const { el, pick, press, order, cards, component } = await setup();
    await pick(el.querySelector('#add-type')!, kind);
    await press('.add');
    expect(order()).toEqual(['header', 'hero', 'footer', kind]);
    expect(validateConfig(component.draft()).errors).toEqual([]);
    await press(cards()[3]!.querySelector('.remove')!);
    expect(order()).toEqual(['header', 'hero', 'footer']);
    expect(component.dirty()).toBe(false);
  });

  it('edits the variant, the texts and the links of a section', async () => {
    const { card, open, pick, type, press, home } = await setup();
    await open('hero');
    const hero = () => card('hero');
    await pick(hero().querySelector('.variant')!, 'plain');
    await type(hero().querySelector('[data-field="titleKey"]')!, 'Our own words');
    await type(hero().querySelector('[data-field="subtitleKey"]')!, '');
    await type(hero().querySelector('[data-field="cta"] .href')!, '/sip');
    await open('header');
    await press(card('header').querySelector('.add-link')!);
    const row = card('header').querySelectorAll('.link')[1]!;
    await type(row.querySelector('.label-key')!, 'Visit us');
    await type(row.querySelector('.href')!, 'tel:+910000000000');
    await press(card('header').querySelector('.remove-link')!);
    await press('.save');
    expect(home().sections[1]).toEqual({
      type: 'hero', variant: 'plain', props: { titleKey: 'Our own words', cta: { labelKey: 'hero.cta', href: '/sip' } },
    });
    expect((home().sections[0] as Extract<SectionConfig, { type: 'header' }>).props.links).toEqual([
      { labelKey: 'Visit us', href: 'tel:+910000000000' },
    ]);
  });

  it('chooses metals and ways to redeem, and shows a problem with none at that field', async () => {
    const config = sampleConfig('Live Shop');
    config.pages['withdraw'] = customerPages()['withdraw']!;
    const { api, el, card, open, pick, press } = await setup(config);
    await pick(el.querySelector('#page-name')!, 'withdraw');
    await open('withdrawal');
    const boxes = () => [...card('withdrawal').querySelectorAll<HTMLInputElement>('[data-field="metals"] input')];
    for (const box of boxes()) await press(box);
    expect(card('withdrawal').querySelector('[data-field="metals"] .err')?.textContent).toContain('must be a non-empty list');
    await press('.save');
    expect(api.save).not.toHaveBeenCalled();
  });

  it('shows what is wrong at the right field, on the right page, and keeps the preview of the last good draft', async () => {
    const config = sampleConfig('Live Shop');
    config.pages['buy'] = customerPages()['buy']!;
    const { api, el, card, open, pick, type, press, component } = await setup(config);
    await pick(el.querySelector('#page-name')!, 'buy');
    await open('buy');
    await type(card('buy').querySelector('[data-field="titleKey"]')!, '');
    await pick(el.querySelector('#page-name')!, 'home');
    await press('.save');
    expect(api.save).not.toHaveBeenCalled();
    expect(component.pageName()).toBe('buy');
    const field = card('buy').querySelector('[data-field="titleKey"]')!;
    expect(field.getAttribute('aria-invalid')).toBe('true');
    expect(card('buy').querySelector(`#${field.getAttribute('aria-describedby')}`)?.textContent).toContain('is required');
    expect(document.activeElement).toBe(field);
    expect(component.previewConfig()).toEqual(config);
  });

  it("puts the server's refusal at its field", async () => {
    const { api, card, press } = await setup();
    api.save.mockRejectedValue(new ApiError(400, 'invalid_config', 'invalid config: pages.home.sections[0].props.cta[0].href is not allowed'));
    await press(card('header').querySelector('.down')!);
    await press('.save');
    const field = card('hero').querySelector('[data-field="cta"] .href')!;
    expect(field.getAttribute('aria-invalid')).toBe('true');
    expect(card('hero').querySelector('[data-field="cta"] .err')?.textContent).toContain('is not allowed');
  });

  it('keeps the edits when someone else saved first', async () => {
    const { api, el, card, order, press, component } = await setup();
    api.save.mockRejectedValue(new ApiError(409, 'version_conflict'));
    await press(card('header').querySelector('.down')!);
    await press('.save');
    expect(el.textContent).toContain('error.pageConfigChanged');
    expect(order()).toEqual(['hero', 'header', 'footer']);
    expect(component.dirty()).toBe(true);
  });

  it('keeps what was changed while a save was on its way', async () => {
    const { api, f, card, order, press, component } = await setup();
    let done!: () => void;
    api.save.mockImplementationOnce((base: number, c: TenantConfig) => new Promise((r) => (done = () => r(version(base + 1, c)))));
    await press(card('header').querySelector('.down')!);
    await press('.save');
    await press(card('footer').querySelector('.up')!);
    done();
    await settle(f);
    expect(order()).toEqual(['hero', 'footer', 'header']);
    expect(component.dirty()).toBe(true);
    await press('.save');
    expect(api.save).toHaveBeenLastCalledWith(3, component.draft());
  });

  it('edits the same draft in both views, and will not leave JSON it cannot read', async () => {
    const { f, el, card, order, press, component } = await setup();
    await press(card('header').querySelector('.down')!);
    await press('.view-json');
    const box = () => el.querySelector('textarea')!;
    expect(JSON.parse(box().value).pages.home.sections[0].type).toBe('hero');
    for (const text of ['{ half typed', '{"schemaVersion":1}']) {
      component.edit(text);
      await settle(f);
      await press('.view-visual');
      expect(box().value).toBe(text);
      expect(el.querySelector('.problems')).not.toBeNull();
    }
    component.edit(JSON.stringify(sampleConfig('From text')));
    await settle(f);
    await press('.view-visual');
    expect(order()).toEqual(['header', 'hero', 'footer']);
  });

  it('asks before unsaved changes are left', async () => {
    const { card, press, component } = await setup();
    const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
    const unload = () => {
      const e = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(e);
      return e.defaultPrevented;
    };
    expect(component.canLeave()).toBe(true);
    expect(unload()).toBe(false);
    expect(ask).not.toHaveBeenCalled();
    await press(card('header').querySelector('.down')!);
    expect(component.canLeave()).toBe(false);
    expect(unload()).toBe(true);
    ask.mockReturnValue(true);
    expect(component.canLeave()).toBe(true);
    ask.mockRestore();
  });
});

describe('page editor, draft and fields', () => {
  it('lists hidden sections in their places and writes the page back as it was', () => {
    const [header, hero, footer] = sampleConfig().pages['home']!.sections as [SectionConfig, SectionConfig, SectionConfig];
    const page = { sections: [hero], hidden: [{ at: 2, section: footer }, { at: 0, section: header }] };
    const items = toItems(page);
    expect(items.map((i) => [i.section.type, i.hidden])).toEqual([['header', true], ['hero', false], ['footer', true]]);
    expect(toPage(page, items)).toEqual({ sections: [hero], hidden: [{ at: 0, section: header }, { at: 2, section: footer }] });
    expect(toPage({ sections: [] }, toItems({ sections: [hero] }))).not.toHaveProperty('hidden');
    expect(canonical({ a: 1, b: [{ c: 2, d: 3 }] })).toBe(canonical({ b: [{ d: 3, c: 2 }], a: 1 }));
  });

  it('has words for every section, variant and field, and a field for every property of a new section', () => {
    for (const type of SECTION_TYPES) {
      const names = fieldsOf(type).map((f) => f.name);
      const keys = [`pageconfig.type.${type}`, ...VARIANTS[type].map((v) => `pageconfig.variant.${v}`), ...names.map((n) => `pageconfig.field.${n}`)];
      for (const key of keys) expect(EN, key).toHaveProperty([key]);
      const section = newSection(type, 'Shop');
      for (const name of Object.keys(section.props)) expect(names, type).toContain(name);
      const required = fieldsOf(type).filter((f) => !f.optional).map((f) => f.name);
      for (const name of required) expect(section.props, type).toHaveProperty(name);
    }
  });
});
