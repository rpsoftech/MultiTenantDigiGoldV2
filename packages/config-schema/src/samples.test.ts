import { readdirSync, readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { validateConfig } from './validate';

const dir = new URL('../../../docs/page-config-samples/', import.meta.url);
const files = readdirSync(dir).filter((f) => f.endsWith('.json'));

describe('page config samples', () => {
  it('has samples to check', () => {
    expect(files.length).toBeGreaterThan(0);
  });

  it.each(files)('%s is a valid config', (file) => {
    expect(validateConfig(JSON.parse(readFileSync(new URL(file, dir), 'utf8'))).errors).toEqual([]);
  });
});
