import { TenantConfig } from './types';

export function sampleConfig(brand = 'Demo Jewellers'): TenantConfig {
  return {
    schemaVersion: 1,
    theme: { primaryColor: '#b8860b', backgroundColor: '#ffffff', textColor: '#222222' },
    pages: {
      home: {
        sections: [
          {
            type: 'header',
            variant: 'classic',
            props: { brandName: brand, links: [{ labelKey: 'nav.home', href: '/' }] },
          },
          {
            type: 'hero',
            variant: 'banner',
            props: { titleKey: 'hero.title', subtitleKey: 'hero.subtitle', cta: { labelKey: 'hero.cta', href: '/buy' } },
          },
          {
            type: 'footer',
            variant: 'columns',
            props: { noteKey: 'footer.note', links: [{ labelKey: 'footer.terms', href: '/terms' }] },
          },
        ],
      },
    },
  };
}
