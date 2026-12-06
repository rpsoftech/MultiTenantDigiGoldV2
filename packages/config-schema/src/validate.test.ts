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
});
