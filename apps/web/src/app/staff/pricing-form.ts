/**
 * Between what the owner types (rupees, percent) and what the api stores (paise, basis points). Input parsing and
 * display only: integer and string work, no floating point, and no price is computed here.
 */
import { rupeesToPaise } from '../core/money';
import { PricingSettings, PricingValues } from './staff-types';

export interface PricingForm {
  mode: PricingValues['mode'];
  fixedRate: string;
  marginType: PricingValues['margin_type'];
  margin: string;
  gst: boolean;
  gstPercent: string;
  weekend: boolean;
}

/** "2.5" -> 250, "0" -> 0. Null when the text is not a plain number with at most two decimals. */
export function toHundredths(input: string): number | null {
  const m = /^(\d{1,9})(?:\.(\d{1,2}))?$/.exec(input.trim());
  return m ? Number(BigInt(m[1]! + (m[2] ?? '').padEnd(2, '0'))) : null;
}

/** 250 -> "2.5", 600000 -> "6000". */
export function fromHundredths(value: number): string {
  const s = String(value).padStart(3, '0');
  const whole = s.slice(0, -2);
  const rest = s.slice(-2).replace(/0+$/, '');
  return rest ? `${whole}.${rest}` : whole;
}

export function formFrom(s: PricingSettings | undefined): PricingForm {
  if (!s) return { mode: 'dynamic', fixedRate: '', marginType: 'none', margin: '', gst: true, gstPercent: '3', weekend: false };
  return {
    mode: s.mode,
    fixedRate: s.fixed_rate_paise_g ? fromHundredths(s.fixed_rate_paise_g) : '',
    marginType: s.margin_type,
    margin: s.margin_type === 'none' ? '' : fromHundredths(s.margin_value),
    gst: s.gst_enabled,
    gstPercent: fromHundredths(s.gst_bps),
    weekend: s.weekend_trading,
  };
}

/** The values to save, or the translation key of what is wrong. Fields that do not apply are sent empty. */
export function valuesFrom(f: PricingForm): PricingValues | string {
  const fixed = f.mode === 'fixed';
  const rate = fixed ? rupeesToPaise(f.fixedRate) : 0;
  if (rate === null) return 'error.invalidRate';
  const marginType = fixed ? 'none' : f.marginType;
  const margin = marginType === 'none' ? 0 : toHundredths(f.margin);
  const gst = f.gst ? toHundredths(f.gstPercent) : (toHundredths(f.gstPercent) ?? 0);
  if (margin === null || gst === null) return 'error.invalidNumber';
  return {
    mode: f.mode,
    fixed_rate_paise_g: rate,
    margin_type: marginType,
    margin_value: margin,
    gst_enabled: f.gst,
    gst_bps: gst,
    weekend_trading: !fixed && f.weekend,
  };
}
