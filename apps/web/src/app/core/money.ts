/**
 * Display helpers for money (paise) and metal (milligrams).
 * Values come from the server as integers or integer strings. Everything here is BigInt and
 * string work: no floating point, and nothing here computes a price, it only formats one.
 */
export type Integer = number | string;

function toBig(v: Integer): bigint {
  const s = String(v).trim();
  if (!/^-?\d+$/.test(s)) throw new RangeError('not an integer');
  return BigInt(s);
}

/** Indian digit grouping: 1234567 -> 12,34,567. */
function groupIndian(digits: string): string {
  if (digits.length <= 3) return digits;
  const tail = digits.slice(-3);
  const head = digits.slice(0, -3).replace(/\B(?=(\d{2})+(?!\d))/g, ',');
  return `${head},${tail}`;
}

/** 123456 paise -> "₹1,234.56". */
export function formatPaise(paise: Integer): string {
  const n = toBig(paise);
  const neg = n < 0n;
  const abs = (neg ? -n : n).toString().padStart(3, '0');
  return `${neg ? '-' : ''}₹${groupIndian(abs.slice(0, -2))}.${abs.slice(-2)}`;
}

/** 4000 mg -> "4.000 g". */
export function formatMg(mg: Integer): string {
  const n = toBig(mg);
  const neg = n < 0n;
  const abs = (neg ? -n : n).toString().padStart(4, '0');
  return `${neg ? '-' : ''}${abs.slice(0, -3)}.${abs.slice(-3)} g`;
}

/**
 * Turn what the customer typed ("5000" or "5000.5") into paise, as text. This is input parsing,
 * not pricing. Returns null when the text is not a plain amount with at most two decimals.
 */
export function rupeesToPaise(input: string): number | null {
  const m = /^(\d{1,9})(?:\.(\d{1,2}))?$/.exec(input.trim());
  if (!m) return null;
  const paise = BigInt(m[1]! + (m[2] ?? '').padEnd(2, '0'));
  return paise > 0n ? Number(paise) : null;
}

/** Grams typed by the customer ("4" or "4.25", up to three decimals) into milligrams. Input parsing only. */
export function gramsToMg(input: string): number | null {
  const m = /^(\d{1,7})(?:\.(\d{1,3}))?$/.exec(input.trim());
  if (!m) return null;
  const mg = BigInt(m[1]! + (m[2] ?? '').padEnd(3, '0'));
  return mg > 0n ? Number(mg) : null;
}
