/**
 * Between what the owner types (rupees, grams, whole counts) and what the api stores (paise, milligrams, counts).
 * Integer and string work only, no floating point. The ranges are the ones the server enforces.
 */
import { FraudSettings } from './fraud-types';

type Group = keyof FraudSettings;

export interface LimitField {
  group: Group;
  key: string;
  /** Digits after the point in what is typed: 0 for counts, 2 for rupees, 3 for grams. */
  decimals: 0 | 2 | 3;
  min: number;
  max: number;
}

export interface SwitchField {
  group: Group;
  key: string;
}

const limit = (group: Group, key: string, max: number, decimals: LimitField['decimals'] = 0): LimitField => ({
  group, key, decimals, min: 1, max,
});

export const GROUPS: { group: Group; switches: SwitchField[]; limits: LimitField[] }[] = [
  {
    group: 'velocity',
    switches: [{ group: 'velocity', key: 'enabled' }, { group: 'velocity', key: 'hold_withdrawals' }],
    limits: [
      limit('velocity', 'window_minutes', 1440),
      limit('velocity', 'max_transactions', 10_000),
      limit('velocity', 'max_daily_buy_paise', 1_000_000_000_000, 2),
      limit('velocity', 'max_daily_withdrawal_requests', 1000),
    ],
  },
  {
    group: 'withdrawal',
    switches: [{ group: 'withdrawal', key: 'enabled' }, { group: 'withdrawal', key: 'hold' }],
    limits: [
      limit('withdrawal', 'gold_large_mg', 10_000_000_000, 3),
      limit('withdrawal', 'silver_large_mg', 10_000_000_000, 3),
      limit('withdrawal', 'recent_buy_hours', 720),
      limit('withdrawal', 'recent_buy_percent', 100),
    ],
  },
  {
    group: 'duplicates',
    switches: [{ group: 'duplicates', key: 'enabled' }],
    limits: [limit('duplicates', 'lookback_hours', 8760)],
  },
];

export const fieldId = (f: SwitchField): string => `${f.group}.${f.key}`;

/** What the form holds, by `group.key`: text for a limit, a boolean for a switch. */
export type LimitsForm = Record<string, string | boolean>;

/** 250 with 2 decimals -> "2.5". */
export function formatScaled(value: number, decimals: number): string {
  if (!decimals) return String(value);
  const s = String(value).padStart(decimals + 1, '0');
  const rest = s.slice(-decimals).replace(/0+$/, '');
  return rest ? `${s.slice(0, -decimals)}.${rest}` : s.slice(0, -decimals);
}

/** "2.5" with 2 decimals -> 250. Null when it is not a plain number with at most that many decimals. */
export function parseScaled(input: string, decimals: number): number | null {
  const m = /^(\d{1,13})(?:\.(\d+))?$/.exec(input.trim());
  if (!m || (m[2]?.length ?? 0) > decimals) return null;
  return Number(BigInt(m[1]! + (m[2] ?? '').padEnd(decimals, '0')));
}

const groupOf = (s: FraudSettings, g: Group) => s[g] as unknown as Record<string, number | boolean>;

export function limitsForm(s: FraudSettings): LimitsForm {
  const form: LimitsForm = {};
  for (const g of GROUPS) {
    for (const f of g.switches) form[fieldId(f)] = groupOf(s, f.group)[f.key] as boolean;
    for (const f of g.limits) form[fieldId(f)] = formatScaled(groupOf(s, f.group)[f.key] as number, f.decimals);
  }
  return form;
}

/** The limits to save, or the first field that cannot be saved. */
export function limitsFrom(form: LimitsForm): { settings: FraudSettings } | { invalid: LimitField } {
  const out: Record<string, Record<string, number | boolean>> = {};
  for (const g of GROUPS) {
    const values: Record<string, number | boolean> = (out[g.group] = {});
    for (const f of g.switches) values[f.key] = form[fieldId(f)] === true;
    for (const f of g.limits) {
      const n = parseScaled(String(form[fieldId(f)]), f.decimals);
      if (n === null || n < f.min || n > f.max) return { invalid: f };
      values[f.key] = n;
    }
  }
  return { settings: out as unknown as FraudSettings };
}
