import { CURRENT_SCHEMA_VERSION, TenantConfig, VARIANTS } from './types';

export interface ValidationResult {
  valid: boolean;
  errors: string[];
}

const COLOR = /^#[0-9a-fA-F]{6}$/;

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function checkLinks(links: unknown, path: string, errors: string[]): void {
  if (!Array.isArray(links)) {
    errors.push(`${path} must be an array`);
    return;
  }
  links.forEach((l, i) => {
    if (!isObject(l) || typeof l['labelKey'] !== 'string' || typeof l['href'] !== 'string') {
      errors.push(`${path}[${i}] needs labelKey and href`);
    } else if (/^\s*javascript:/i.test(l['href'])) {
      errors.push(`${path}[${i}].href is not allowed`);
    }
  });
}

function checkSection(s: unknown, path: string, errors: string[]): void {
  if (!isObject(s)) {
    errors.push(`${path} must be an object`);
    return;
  }
  const type = s['type'];
  if (typeof type !== 'string' || !(type in VARIANTS)) {
    errors.push(`${path}.type is unknown`);
    return;
  }
  const allowed = VARIANTS[type as keyof typeof VARIANTS];
  if (typeof s['variant'] !== 'string' || !allowed.includes(s['variant'])) {
    errors.push(`${path}.variant must be one of ${allowed.join(', ')}`);
  }
  const props = s['props'];
  if (!isObject(props)) {
    errors.push(`${path}.props must be an object`);
    return;
  }
  if (type === 'header') {
    if (typeof props['brandName'] !== 'string' || !props['brandName']) {
      errors.push(`${path}.props.brandName is required`);
    }
    checkLinks(props['links'], `${path}.props.links`, errors);
  } else if (type === 'hero') {
    if (typeof props['titleKey'] !== 'string' || !props['titleKey']) {
      errors.push(`${path}.props.titleKey is required`);
    }
    if (props['cta'] !== undefined) checkLinks([props['cta']], `${path}.props.cta`, errors);
  } else if (type === 'footer') {
    if (typeof props['noteKey'] !== 'string' || !props['noteKey']) {
      errors.push(`${path}.props.noteKey is required`);
    }
    checkLinks(props['links'], `${path}.props.links`, errors);
  }
}

/** Validate an unknown value against the current tenant config schema. */
export function validateConfig(input: unknown): ValidationResult {
  const errors: string[] = [];
  if (!isObject(input)) return { valid: false, errors: ['config must be an object'] };
  if (input['schemaVersion'] !== CURRENT_SCHEMA_VERSION) {
    errors.push(`schemaVersion must be ${CURRENT_SCHEMA_VERSION}`);
  }
  const theme = input['theme'];
  if (!isObject(theme)) {
    errors.push('theme must be an object');
  } else {
    for (const k of ['primaryColor', 'backgroundColor', 'textColor']) {
      const v = theme[k];
      if (typeof v !== 'string' || !COLOR.test(v)) errors.push(`theme.${k} must be a #rrggbb color`);
    }
  }
  const pages = input['pages'];
  if (!isObject(pages)) {
    errors.push('pages must be an object');
  } else {
    if (!('home' in pages)) errors.push('pages.home is required');
    for (const [name, page] of Object.entries(pages)) {
      if (!isObject(page) || !Array.isArray(page['sections'])) {
        errors.push(`pages.${name}.sections must be an array`);
        continue;
      }
      page['sections'].forEach((s, i) => checkSection(s, `pages.${name}.sections[${i}]`, errors));
    }
  }
  return { valid: errors.length === 0, errors };
}

export class ConfigValidationError extends Error {
  constructor(public readonly errors: string[]) {
    super(`Invalid config: ${errors.join('; ')}`);
    this.name = 'ConfigValidationError';
  }
}

/** Throws when the config is invalid, otherwise narrows the type. */
export function assertValidConfig(input: unknown): asserts input is TenantConfig {
  const r = validateConfig(input);
  if (!r.valid) throw new ConfigValidationError(r.errors);
}
