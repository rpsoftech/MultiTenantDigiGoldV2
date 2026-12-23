import { describe, expect, it } from 'vitest';
import { grams, parseGrams, parseRupees, rupees, when } from './format';
import { Intent } from './intent';

describe('amounts', () => {
  it('show paise as rupees with Indian grouping', () => {
    expect(rupees(12345678)).toBe('₹1,23,456.78');
    expect(rupees(-5)).toBe('-₹0.05');
  });

  it('show milligrams as grams', () => {
    expect(grams(1005)).toBe('1.005 g');
    expect(grams(-40)).toBe('-0.040 g');
  });

  it('read typed values as whole paise and milligrams', () => {
    // 1.13 * 100 is 112.99999999999999 as a fraction.
    expect(parseRupees('1.13')).toBe(113);
    expect(parseRupees(' 500 ')).toBe(50000);
    expect(parseGrams('0.5')).toBe(500);
    expect(parseGrams('2.005')).toBe(2005);
  });

  it.each(['', '0', '0.000', '-1', '1,000', '1.0001', 'abc', '1e3', '1234567890'])('refuse "%s"', (text) => {
    expect(parseGrams(text)).toBeNull();
  });

  it('show a time in India', () => {
    expect(when('2026-03-31T20:00:00Z')).toContain('1 Apr 2026');
    expect(when('nonsense')).toBe('');
  });
});

describe('idempotency keys', () => {
  it('stay the same for the same values until there is a definite answer', () => {
    let n = 0;
    const intent = new Intent(() => `key-${++n}`);
    expect(intent.keyFor({ a: 1 })).toBe('key-1');
    expect(intent.keyFor({ a: 1 })).toBe('key-1');
    expect(intent.keyFor({ a: 2 })).toBe('key-2');
    intent.done();
    expect(intent.keyFor({ a: 2 })).toBe('key-3');
  });
});
