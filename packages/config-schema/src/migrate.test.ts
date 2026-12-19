import { describe, expect, it } from 'vitest';
import { sampleConfig } from './fixtures';
import { migrateConfig } from './migrate';

describe('migrateConfig', () => {
  it('returns current version config unchanged', () => {
    const c = sampleConfig();
    expect(migrateConfig(c as any)).toEqual(c);
  });

  it('rejects newer versions', () => {
    expect(() => migrateConfig({ schemaVersion: 2 })).toThrow(/newer/);
  });

  it('rejects versions with no migration path', () => {
    expect(() => migrateConfig({})).toThrow(/no migration/);
  });
});
