import { describe, expect, it } from 'vitest';
import { customerPages, sampleConfig, validateConfig, VARIANTS } from './index';

const withCustomer = () => ({ ...sampleConfig(), pages: { ...sampleConfig().pages, ...customerPages('Acme') } }) as any;

describe('customer section types', () => {
  it('the default customer pages are valid', () => {
    expect(validateConfig(withCustomer())).toEqual({ valid: true, errors: [] });
  });

  it.each(['balance', 'passbook', 'buy', 'sip', 'withdrawal'] as const)('%s has design variants and accepts each', (type) => {
    expect(VARIANTS[type].length).toBeGreaterThan(1);
    for (const v of VARIANTS[type]) {
      const c = withCustomer();
      for (const p of Object.values<any>(c.pages)) for (const s of p.sections) if (s.type === type) s.variant = v;
      expect(validateConfig(c).valid).toBe(true);
    }
  });

  it('rejects an unknown variant', () => {
    const c = withCustomer();
    c.pages.buy.sections[1].variant = 'wide';
    expect(validateConfig(c).errors.join()).toContain('variant');
  });

  it('needs a title key', () => {
    const c = withCustomer();
    delete c.pages.vault.sections[1].props.titleKey;
    expect(validateConfig(c).errors.join()).toContain('titleKey');
  });

  it('buy, sip and withdrawal need a valid metal list; withdrawal needs payout types', () => {
    for (const [page, idx] of [['buy', 1], ['sip', 1], ['withdraw', 1]] as const) {
      const c = withCustomer();
      c.pages[page].sections[idx].props.metals = ['platinum'];
      expect(validateConfig(c).errors.join()).toContain('metals');
      c.pages[page].sections[idx].props.metals = [];
      expect(validateConfig(c).valid).toBe(false);
    }
    const c = withCustomer();
    c.pages.withdraw.sections[1].props.payoutTypes = ['wire'];
    expect(validateConfig(c).errors.join()).toContain('payoutTypes');
  });
});
