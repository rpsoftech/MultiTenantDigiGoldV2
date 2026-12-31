import { formatMg, formatPaise, gramsToMg, rupeesToPaise } from './money';

describe('money', () => {
  it('formats paise with Indian grouping', () => {
    expect(formatPaise(0)).toBe('₹0.00');
    expect(formatPaise(5)).toBe('₹0.05');
    expect(formatPaise(123456)).toBe('₹1,234.56');
    expect(formatPaise('12345678900')).toBe('₹12,34,56,789.00');
    expect(formatPaise(-250)).toBe('-₹2.50');
  });

  it('is exact above the float safe range', () => {
    expect(formatPaise('9007199254740993')).toBe('₹9,00,71,99,25,47,409.93');
  });

  it('formats milligrams as grams', () => {
    expect(formatMg(4000)).toBe('4.000 g');
    expect(formatMg(7)).toBe('0.007 g');
    expect(formatMg('1234567')).toBe('1234.567 g');
  });

  it('rejects non-integers instead of guessing', () => {
    expect(() => formatPaise('12.5')).toThrow();
    expect(() => formatMg('abc')).toThrow();
  });

  it('parses typed rupees and grams without floats', () => {
    expect(rupeesToPaise('5000')).toBe(500000);
    expect(rupeesToPaise('5000.5')).toBe(500050);
    expect(rupeesToPaise('0.1')).toBe(10);
    expect(rupeesToPaise('1.005')).toBeNull();
    expect(rupeesToPaise('-3')).toBeNull();
    expect(rupeesToPaise('0')).toBeNull();
    expect(rupeesToPaise('abc')).toBeNull();
    expect(gramsToMg('2.5')).toBe(2500);
    expect(gramsToMg('0.001')).toBe(1);
    expect(gramsToMg('1.0005')).toBeNull();
  });
});
