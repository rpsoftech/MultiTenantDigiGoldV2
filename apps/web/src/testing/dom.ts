import { ComponentFixture } from '@angular/core/testing';
import { EN } from '../app/i18n/en';
import { TranslationService } from '../app/i18n/translate.pipe';

/** Marks every translated string, so a test can tell it from a raw literal. */
export const markedTranslation = (seen: Set<string> = new Set()) => ({
  provide: TranslationService,
  useValue: {
    translate: (key: string) => {
      seen.add(key);
      return `⟦${key}⟧`;
    },
  },
});

export async function settle<T>(f: ComponentFixture<T>): Promise<HTMLElement> {
  f.detectChanges();
  await f.whenStable();
  // Let chained promises (mocked API calls, finally blocks) finish before the next render.
  for (let i = 0; i < 20; i++) await Promise.resolve();
  f.detectChanges();
  return f.nativeElement as HTMLElement;
}

const MARK = /⟦[^⟧]*⟧/g;

/**
 * Every visible word must have come through the translate pipe: after removing the marked strings,
 * the text holds no words (numbers, money and the unit "g" are fine). Labels in attributes too.
 * Times are formatted dates and are skipped.
 */
export function expectAllTranslated(root: HTMLElement, seen: Set<string>): void {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const raw: string[] = [];
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    if ((n.parentElement as HTMLElement).closest('time')) continue;
    const rest = (n.textContent ?? '').replace(MARK, '');
    if (/[A-Za-z]{2,}/.test(rest)) raw.push(rest.trim());
  }
  expect(raw, 'raw text not from the translate pipe').toEqual([]);
  for (const el of Array.from(root.querySelectorAll('[aria-label],[placeholder],[title],[alt]'))) {
    for (const a of ['aria-label', 'placeholder', 'title', 'alt']) {
      const v = el.getAttribute(a);
      if (v) expect(v, `${a} on <${el.tagName.toLowerCase()}>`).toMatch(MARK);
    }
  }
  const missing = [...seen].filter((k) => !(k in EN));
  expect(missing, 'keys missing from en.ts').toEqual([]);
}
