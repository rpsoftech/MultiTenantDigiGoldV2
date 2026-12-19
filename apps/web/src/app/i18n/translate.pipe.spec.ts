import { TranslatePipe, TranslationService } from './translate.pipe';
import { EN } from './en';

describe('TranslatePipe', () => {
  const pipe = new TranslatePipe(new TranslationService());

  it('translates a known key', () => {
    expect(pipe.transform('nav.home')).toBe('Home');
  });

  it('shows the key when missing', () => {
    expect(pipe.transform('no.such.key')).toBe('no.such.key');
  });

  it('returns empty for empty input', () => {
    expect(pipe.transform(undefined)).toBe('');
    expect(pipe.transform('')).toBe('');
  });

  it('has no empty strings', () => {
    for (const v of Object.values(EN)) expect(v.trim()).not.toBe('');
  });
});
