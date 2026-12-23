import { validateConfig } from '@digigold/config-schema';

/** The api refuses a larger document. */
export const MAX_CONFIG_BYTES = 64 * 1024;

export type Checked =
  | { ok: true; config: unknown }
  /** `key` says what kind of problem it is, `details` are the parser's or the schema's own words. */
  | { ok: false; key: string; details: string[] };

/** Reads pasted text as a config and applies the rules the api applies. */
export function checkConfigText(text: string): Checked {
  let config: unknown;
  try {
    config = JSON.parse(text);
  } catch (e) {
    return { ok: false, key: 'pageconfig.notJson', details: [(e as Error).message] };
  }
  let errors: string[];
  try {
    errors = validateConfig(config).errors;
  } catch (e) {
    errors = [(e as Error).message];
  }
  if (!errors.length && new TextEncoder().encode(JSON.stringify(config)).length > MAX_CONFIG_BYTES) {
    errors = [`config is larger than ${MAX_CONFIG_BYTES} bytes`];
  }
  return errors.length ? { ok: false, key: 'pageconfig.invalid', details: errors } : { ok: true, config };
}
