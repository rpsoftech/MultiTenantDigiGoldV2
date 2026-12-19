import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const here = __dirname;
const sources = (dir: string) =>
  readdirSync(dir)
    .filter((f) => f.endsWith('.ts') && !f.endsWith('.spec.ts'))
    .map((f) => ({ f, text: readFileSync(join(dir, f), 'utf8') }));

/**
 * The server is the only source of a price. Customer screens and the API client only format what the
 * server sends, so they may not use floating point or arithmetic on amounts, rates or quantities.
 */
describe('the client never derives a price', () => {
  const files = [...sources(here), ...sources(join(here, '../../api')), ...sources(join(here, '../../core')).filter((s) => s.f === 'money.ts')];

  it('finds the sources it is meant to guard', () => {
    expect(files.map((s) => s.f)).toEqual(expect.arrayContaining(['buy.component.ts', 'money.ts', 'api-client.ts']));
  });

  for (const pat of [/parseFloat/, /toFixed/, /Math\.(round|floor|ceil|trunc)\(.*(paise|_g|mg|amount|rate)/i, /Number\.parse/]) {
    it(`no ${pat}`, () => {
      const hits = files.filter((s) => pat.test(s.text.replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, ''))).map((s) => s.f);
      expect(hits).toEqual([]);
    });
  }

  it('no arithmetic on money or metal fields', () => {
    const arithmetic = /(paise|_g|_mg|amount|quantity|rate|margin|gst)\w*\s*[*+/-]\s*\w|\w\s*[*+/]\s*(paise|_g|_mg|amount|quantity|rate|margin|gst)/i;
    const hits: string[] = [];
    for (const s of files) {
      const code = s.text.replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, '').replace(/'[^']*'|`[^`]*`/g, "''");
      code.split('\n').forEach((line, i) => {
        if (s.f !== 'money.ts' && arithmetic.test(line) && !/[<>=]=?\s*$/.test(line)) hits.push(`${s.f}:${i + 1}: ${line.trim()}`);
      });
    }
    expect(hits).toEqual([]);
  });

  it('templates only print server fields through the money formatters', () => {
    const tpl = sources(here).filter((s) => /template:/.test(s.text));
    const bad: string[] = [];
    for (const s of tpl) {
      for (const m of s.text.matchAll(/\{\{([^}]*)\}\}/g)) {
        if (/_paise|_mg|_g\b/.test(m[1]!) && !/money\(|mg\(|formatPaise|formatMg/.test(m[1]!)) bad.push(`${s.f}: ${m[1]}`);
        if (/[*]/.test(m[1]!)) bad.push(`${s.f}: ${m[1]}`);
      }
    }
    expect(bad).toEqual([]);
  });
});
