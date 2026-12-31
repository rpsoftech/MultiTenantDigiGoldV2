import { PageConfig, SectionConfig } from '@digigold/config-schema';

/** A section as the visual editor lists it: shown and hidden ones in one order. */
export interface Item {
  /** Only for the screen, so that a card keeps its place in the page while it moves. */
  id: number;
  hidden: boolean;
  section: SectionConfig;
}

let lastId = 0;
export const newItem = (section: SectionConfig, hidden = false): Item => ({ id: ++lastId, hidden, section });

export function toItems(page: PageConfig | undefined): Item[] {
  const items = (page?.sections ?? []).map((s) => newItem(s));
  for (const h of [...(page?.hidden ?? [])].sort((a, b) => a.at - b.at)) {
    items.splice(Math.min(h.at, items.length), 0, newItem(h.section, true));
  }
  return items;
}

/** The page with these sections. A page without hidden ones has no `hidden` list at all. */
export function toPage(page: PageConfig | undefined, items: Item[]): PageConfig {
  const { hidden: _dropped, ...rest } = page ?? { sections: [] };
  const hidden = items.flatMap((it, at) => (it.hidden ? [{ at, section: it.section }] : []));
  return { ...rest, sections: items.filter((it) => !it.hidden).map((it) => it.section), ...(hidden.length ? { hidden } : {}) };
}

export function move<T>(list: T[], from: number, to: number): T[] {
  const out = [...list];
  out.splice(to, 0, ...out.splice(from, 1));
  return out;
}

/** Where the validator's messages find each item of `toPage(..., items)`. */
export function itemPaths(page: string, items: Item[]): string[] {
  let shown = 0;
  let hidden = 0;
  return items.map((it) => (it.hidden ? `pages.${page}.hidden[${hidden++}].section` : `pages.${page}.sections[${shown++}]`));
}

/** A validator message starts with the path it is about. A hero's button is checked as a list of one link. */
const pathOf = (error: string) => error.split(' ')[0]!.replace('.cta[0]', '.cta');

/** What is wrong at exactly this path, without the path. */
export function problemsAt(errors: string[], path: string): string[] {
  return errors.filter((e) => pathOf(e) === path).map((e) => e.slice(e.indexOf(' ') + 1));
}

export const hasProblems = (errors: string[], path: string): boolean =>
  errors.some((e) => {
    const p = pathOf(e);
    return p === path || p.startsWith(`${path}.`) || p.startsWith(`${path}[`);
  });

/** The same text for the same document, whatever order its keys are in. */
export function canonical(value: unknown): string {
  return JSON.stringify(value, (_key, v: unknown) =>
    v && typeof v === 'object' && !Array.isArray(v)
      ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => (a < b ? -1 : 1)))
      : v,
  );
}
