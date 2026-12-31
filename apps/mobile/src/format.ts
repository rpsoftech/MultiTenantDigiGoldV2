/** Money is paise and metal is milligrams, always whole numbers. Nothing here goes through a fraction. */

export function rupees(paise: number): string {
  const abs = Math.abs(paise);
  const fraction = String(abs % 100).padStart(2, '0');
  return `${paise < 0 ? '-' : ''}₹${Math.trunc(abs / 100).toLocaleString('en-IN')}.${fraction}`;
}

export function grams(mg: number): string {
  const abs = Math.abs(mg);
  const fraction = String(abs % 1000).padStart(3, '0');
  return `${mg < 0 ? '-' : ''}${Math.trunc(abs / 1000).toLocaleString('en-IN')}.${fraction} g`;
}

/** A positive amount typed with at most `places` decimals, as a whole number of the small unit. Otherwise null. */
function parse(text: string, places: number): number | null {
  const match = new RegExp(`^(\\d{1,9})(?:\\.(\\d{0,${places}}))?$`).exec(text.trim());
  if (!match) return null;
  const value = Number(match[1]) * 10 ** places + Number((match[2] ?? '').padEnd(places, '0'));
  return value > 0 ? value : null;
}

export const parseRupees = (text: string): number | null => parse(text, 2);
export const parseGrams = (text: string): number | null => parse(text, 3);

const WHEN = new Intl.DateTimeFormat('en-IN', { timeZone: 'Asia/Kolkata', dateStyle: 'medium', timeStyle: 'short' });

/** A server timestamp in India time. */
export function when(iso: string): string {
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) ? '' : WHEN.format(date);
}
