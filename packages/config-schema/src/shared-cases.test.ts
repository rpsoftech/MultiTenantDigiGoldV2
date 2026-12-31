/// <reference types="node" />
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { validateConfig } from './validate';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');

/** The api validates saved configs with the same rules and runs the same cases. */
describe('rules shared with the api', () => {
  const cases = JSON.parse(read('../testdata/cases.json')) as { name: string; valid: boolean; config: unknown }[];

  it.each(cases)('$name', ({ valid, config }) => {
    expect(validateConfig(config).valid).toBe(valid);
  });

  it('accepts the default the api serves to a new tenant', () => {
    const raw = read('../../../apps/api/internal/pageconfig/default.json').replaceAll('{{brandName}}', 'New Shop');
    const config = JSON.parse(raw);
    expect(validateConfig(config)).toEqual({ valid: true, errors: [] });
    expect(Object.keys(config.pages)).toEqual(['home', 'vault', 'buy', 'sip', 'withdraw']);
  });
});
