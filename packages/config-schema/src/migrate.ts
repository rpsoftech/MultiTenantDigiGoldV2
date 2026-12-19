import { CURRENT_SCHEMA_VERSION, TenantConfig } from './types';

/** Migration steps keyed by the version they upgrade from. */
const steps: Record<number, (c: Record<string, unknown>) => Record<string, unknown>> = {};

/** Upgrade an older stored config to the current schema version. */
export function migrateConfig(input: Record<string, unknown>): TenantConfig {
  let current = { ...input };
  let v = typeof current['schemaVersion'] === 'number' ? current['schemaVersion'] : 0;
  if (v > CURRENT_SCHEMA_VERSION) {
    throw new Error(`config schemaVersion ${v} is newer than supported ${CURRENT_SCHEMA_VERSION}`);
  }
  while (v < CURRENT_SCHEMA_VERSION) {
    const step = steps[v];
    if (!step) throw new Error(`no migration from schemaVersion ${v}`);
    current = { ...step(current), schemaVersion: v + 1 };
    v += 1;
  }
  return current as unknown as TenantConfig;
}
