import { describe, expect, it } from 'vitest';
import { sampleConfig } from './fixtures';
import { assertValidConfig, ConfigValidationError, validateConfig } from './validate';

describe('validateConfig', () => {
  it('accepts a valid config', () => {
    expect(validateConfig(sampleConfig())).toEqual({ valid: true, errors: [] });
  });

  it('rejects non objects', () => {
    expect(validateConfig(null).valid).toBe(false);
    expect(validateConfig([]).valid).toBe(false);
  });

  it('rejects wrong schema version', () => {
    const c = { ...sampleConfig(), schemaVersion: 99 };
    expect(validateConfig(c).errors[0]).toContain('schemaVersion');
  });

  it('rejects bad theme color', () => {
    const c = sampleConfig();
    c.theme.primaryColor = 'red';
    expect(validateConfig(c).errors).toContain('theme.primaryColor must be a #rrggbb color');
  });

  it('requires home page', () => {
    const c = { ...sampleConfig(), pages: {} };
    expect(validateConfig(c).errors).toContain('pages.home is required');
  });

  it('rejects unknown section type and variant', () => {
    const c = sampleConfig() as any;
    c.pages.home.sections[0].variant = 'fancy';
    c.pages.home.sections.push({ type: 'carousel', variant: 'x', props: {} });
    const errors = validateConfig(c).errors;
    expect(errors.some((e) => e.includes('sections[0].variant'))).toBe(true);
    expect(errors.some((e) => e.includes('sections[3].type'))).toBe(true);
  });

  it.each(['toString', 'constructor', '__proto__', 'hasOwnProperty'])('reports %s as an unknown type or variant', (name) => {
    for (const variant of ['x', undefined]) {
      const c = sampleConfig() as any;
      c.pages.home.sections = [{ type: name, variant, props: {} }];
      expect(validateConfig(c).errors).toEqual(['pages.home.sections[0].type is unknown']);
    }
    const c = sampleConfig() as any;
    c.pages.home.sections[0].variant = name;
    expect(validateConfig(c).errors).toEqual(['pages.home.sections[0].variant must be one of classic, centered, minimal']);
  });

  it('requires props fields', () => {
    const c = sampleConfig() as any;
    c.pages.home.sections[0].props.brandName = '';
    c.pages.home.sections[1].props.titleKey = undefined;
    c.pages.home.sections[2].props.noteKey = undefined;
    expect(validateConfig(c).errors).toHaveLength(3);
  });

  it('blocks javascript links', () => {
    const c = sampleConfig() as any;
    c.pages.home.sections[0].props.links[0].href = 'javascript:alert(1)';
    expect(validateConfig(c).valid).toBe(false);
  });

  it('assertValidConfig throws with details', () => {
    expect(() => assertValidConfig({})).toThrow(ConfigValidationError);
  });

  it.each(['data:text/html,x', 'vbscript:x', 'JavaScript:alert(1)', '//evil.test/x', 'relative/path', 'ftp://x.test'])(
    'blocks href %s',
    (href) => {
      const c = sampleConfig() as any;
      c.pages.home.sections[0].props.links[0].href = href;
      expect(validateConfig(c).valid).toBe(false);
    },
  );

  it.each(['/', '/buy?x=1', '#top', 'https://a.test/x', 'http://a.test', 'mailto:a@b.test', 'tel:+911234567890'])(
    'allows href %s',
    (href) => {
      const c = sampleConfig() as any;
      c.pages.home.sections[0].props.links[0].href = href;
      expect(validateConfig(c).valid).toBe(true);
    },
  );

  it('validates cta href', () => {
    const c = sampleConfig() as any;
    c.pages.home.sections[1].props.cta.href = 'data:text/html,x';
    expect(validateConfig(c).valid).toBe(false);
  });

  it('validates logoUrl and imageUrl', () => {
    const c = sampleConfig() as any;
    c.pages.home.sections[0].props.logoUrl = '/logo.png';
    c.pages.home.sections[1].props.imageUrl = 'https://cdn.test/a.png';
    expect(validateConfig(c).valid).toBe(true);
    c.pages.home.sections[0].props.logoUrl = 'data:image/svg+xml,x';
    c.pages.home.sections[1].props.imageUrl = 'javascript:x';
    const errors = validateConfig(c).errors;
    expect(errors.some((e) => e.includes('logoUrl'))).toBe(true);
    expect(errors.some((e) => e.includes('imageUrl'))).toBe(true);
  });
});
