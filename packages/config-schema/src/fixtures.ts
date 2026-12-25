import { Metal, PageConfig, SectionConfig, TenantConfig } from './types';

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

/** Customer pages every tenant gets by default: balance, passbook, buy, SIP and withdrawal. */
export function customerPages(brand = 'Demo Jewellers'): Record<string, PageConfig> {
  const header: SectionConfig = {
    type: 'header',
    variant: 'classic',
    props: {
      brandName: brand,
      links: [
        { labelKey: 'nav.home', href: '/' },
        { labelKey: 'nav.vault', href: '/vault' },
        { labelKey: 'nav.buy', href: '/buy' },
        { labelKey: 'nav.sip', href: '/sip' },
        { labelKey: 'nav.withdraw', href: '/withdraw' },
      ],
    },
  };
  const footer: SectionConfig = { type: 'footer', variant: 'simple', props: { noteKey: 'footer.note', links: [] } };
  const metals: Metal[] = ['gold', 'silver'];
  return {
    vault: {
      sections: [
        header,
        { type: 'balance', variant: 'card', props: { titleKey: 'balance.title' } },
        { type: 'passbook', variant: 'list', props: { titleKey: 'passbook.title' } },
        footer,
      ],
    },
    buy: { sections: [header, { type: 'buy', variant: 'stacked', props: { titleKey: 'buy.title', metals } }, footer] },
    sip: { sections: [header, { type: 'sip', variant: 'card', props: { titleKey: 'sip.title', metals } }, footer] },
    withdraw: {
      sections: [
        header,
        {
          type: 'withdrawal',
          variant: 'steps',
          props: { titleKey: 'withdrawal.title', metals, payoutTypes: ['cash', 'coin', 'ornament_rebate'] },
        },
        footer,
      ],
    },
  };
}
