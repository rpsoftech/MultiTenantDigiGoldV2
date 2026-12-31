import { TestBed } from '@angular/core/testing';
import { FooterSection, HeaderSection, HeroSection, sampleConfig } from '@digigold/config-schema';
import { FooterSectionComponent } from './footer.component';
import { HeaderSectionComponent } from './header.component';
import { HeroSectionComponent } from './hero.component';
import { PageRendererComponent } from './page-renderer.component';

function header(variant: HeaderSection['variant']): HeaderSection {
  return { type: 'header', variant, props: { brandName: 'Acme', links: [{ labelKey: 'nav.home', href: '/' }] } };
}

describe('HeaderSectionComponent', () => {
  for (const variant of ['classic', 'centered', 'minimal'] as const) {
    it(`applies variant class ${variant}`, () => {
      const f = TestBed.createComponent(HeaderSectionComponent);
      f.componentRef.setInput('section', header(variant));
      f.detectChanges();
      expect(f.nativeElement.querySelector('header').classList).toContain(`v-${variant}`);
      expect(f.nativeElement.textContent).toContain('Acme');
    });
  }

  it('draws the logo in place of the shop name, which stays as its text', () => {
    const f = TestBed.createComponent(HeaderSectionComponent);
    const brand = () => f.nativeElement.querySelector('.brand') as HTMLElement;
    f.componentRef.setInput('section', header('classic'));
    f.detectChanges();
    expect(brand().textContent).toBe('Acme');
    expect(brand().querySelector('img')).toBeNull();
    f.componentRef.setInput('section', { ...header('classic'), props: { ...header('classic').props, logoUrl: '/v1/media/x' } });
    f.detectChanges();
    const img = brand().querySelector('img')!;
    expect(img.getAttribute('src')).toBe('/v1/media/x');
    expect(img.getAttribute('alt')).toBe('Acme');
    expect(brand().textContent).toBe('');
  });

  it('shows translated links except in minimal', () => {
    const f = TestBed.createComponent(HeaderSectionComponent);
    f.componentRef.setInput('section', header('classic'));
    f.detectChanges();
    expect(f.nativeElement.querySelector('nav').textContent).toContain('Home');
    f.componentRef.setInput('section', header('minimal'));
    f.detectChanges();
    expect(f.nativeElement.querySelector('nav')).toBeNull();
  });
});

describe('HeroSectionComponent', () => {
  const base: HeroSection = {
    type: 'hero',
    variant: 'banner',
    props: { titleKey: 'hero.title', subtitleKey: 'hero.subtitle', cta: { labelKey: 'hero.cta', href: '/buy' } },
  };

  it('renders translated title, subtitle and cta', () => {
    const f = TestBed.createComponent(HeroSectionComponent);
    f.componentRef.setInput('section', base);
    f.detectChanges();
    const el: HTMLElement = f.nativeElement;
    expect(el.querySelector('h1')?.textContent).toBe('Save in gold, a little every day');
    expect(el.querySelector('.cta')?.getAttribute('href')).toBe('/buy');
    expect(el.textContent).not.toContain('hero.title');
  });

  it('shows image only in split variant', () => {
    const f = TestBed.createComponent(HeroSectionComponent);
    const withImg = { ...base, props: { ...base.props, imageUrl: '/a.png' } };
    f.componentRef.setInput('section', { ...withImg, variant: 'split' });
    f.detectChanges();
    expect(f.nativeElement.querySelector('img')).not.toBeNull();
    f.componentRef.setInput('section', { ...withImg, variant: 'plain' });
    f.detectChanges();
    expect(f.nativeElement.querySelector('img')).toBeNull();
  });

  it('omits cta when absent', () => {
    const f = TestBed.createComponent(HeroSectionComponent);
    f.componentRef.setInput('section', { ...base, props: { titleKey: 'hero.title' } });
    f.detectChanges();
    expect(f.nativeElement.querySelector('.cta')).toBeNull();
  });
});

describe('FooterSectionComponent', () => {
  it('renders note and links with variant class', () => {
    const f = TestBed.createComponent(FooterSectionComponent);
    const s: FooterSection = {
      type: 'footer',
      variant: 'simple',
      props: { noteKey: 'footer.note', links: [{ labelKey: 'footer.terms', href: '/terms' }] },
    };
    f.componentRef.setInput('section', s);
    f.detectChanges();
    expect(f.nativeElement.querySelector('footer').classList).toContain('v-simple');
    expect(f.nativeElement.textContent).toContain('Prices follow the live market rate.');
    expect(f.nativeElement.textContent).toContain('Terms');
  });
});

describe('PageRendererComponent', () => {
  it('renders every section in order and applies theme', () => {
    const f = TestBed.createComponent(PageRendererComponent);
    f.componentRef.setInput('config', sampleConfig('Order Shop'));
    f.detectChanges();
    const el: HTMLElement = f.nativeElement;
    const tags = Array.from(el.querySelectorAll('app-header-section, app-hero-section, app-footer-section')).map((e) => e.tagName.toLowerCase());
    expect(tags).toEqual(['app-header-section', 'app-hero-section', 'app-footer-section']);
    expect((el.querySelector('.page') as HTMLElement).style.getPropertyValue('--primary')).toBe('#b8860b');
  });

  it('renders nothing for an unknown page', () => {
    const f = TestBed.createComponent(PageRendererComponent);
    f.componentRef.setInput('config', sampleConfig());
    f.componentRef.setInput('page', 'missing');
    f.detectChanges();
    expect(f.nativeElement.querySelectorAll('app-header-section').length).toBe(0);
  });
});

describe('links with the same href', () => {
  it('header renders both', () => {
    const f = TestBed.createComponent(HeaderSectionComponent);
    const h = header('classic');
    h.props.links = [
      { labelKey: 'nav.home', href: '/' },
      { labelKey: 'nav.buy', href: '/' },
    ];
    f.componentRef.setInput('section', h);
    f.detectChanges();
    expect(f.nativeElement.querySelectorAll('nav a').length).toBe(2);
  });

  it('footer renders both', () => {
    const f = TestBed.createComponent(FooterSectionComponent);
    f.componentRef.setInput('section', {
      type: 'footer',
      variant: 'columns',
      props: { noteKey: 'footer.note', links: [{ labelKey: 'footer.terms', href: '/x' }, { labelKey: 'footer.privacy', href: '/x' }] },
    });
    f.detectChanges();
    expect(f.nativeElement.querySelectorAll('nav a').length).toBe(2);
  });
});

describe('PageRendererComponent customer sections', () => {
  it('renders each customer section type from config, with its variant', async () => {
    const { customerPages } = await import('@digigold/config-schema');
    const { VAULT_API } = await import('../api/vault-api');
    const { ApiClient } = await import('../api/api-client');
    const vault = { balance: async () => ({ gold_mg: 1, silver_mg: 2 }), passbook: async () => [], sips: async () => [] };
    const api = { rates: async () => [{ metal: 'gold', available: true, final_rate_paise_g: 100 }] };
    TestBed.configureTestingModule({
      providers: [{ provide: VAULT_API, useValue: vault }, { provide: ApiClient, useValue: api }],
    });
    const cfg = { ...sampleConfig('Acme'), pages: customerPages('Acme') };
    for (const [page, selector, cls] of [
      ['vault', 'app-balance-section section', 'v-card'],
      ['vault', 'app-passbook-section section', 'v-list'],
      ['buy', 'app-buy-section section', 'v-stacked'],
      ['sip', 'app-sip-section section', 'v-card'],
      ['withdraw', 'app-withdrawal-section section', 'v-steps'],
    ] as const) {
      const f = TestBed.createComponent(PageRendererComponent);
      f.componentRef.setInput('config', cfg);
      f.componentRef.setInput('page', page);
      f.detectChanges();
      await f.whenStable();
      expect(f.nativeElement.querySelector(selector)?.classList, `${page} ${selector}`).toContain(cls);
    }
  });
});
