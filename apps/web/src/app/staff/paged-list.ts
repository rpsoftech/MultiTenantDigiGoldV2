import { signal } from '@angular/core';
import { Page } from './customers-types';
import { staffPage } from './staff-page';

/**
 * A list read a page at a time, with its own busy and error state. `more` keeps to the filter the shown rows were
 * read with, whatever a form says now. Call it from a field initialiser.
 */
export function pagedList<T, F>(path: string, fetch: (filter: F, cursor: string) => Promise<Page<T>>, keys: Record<string, string> = {}) {
  const page = staffPage(path);
  const items = signal<T[] | null>(null);
  const next = signal('');
  let shown: F;

  async function load(filter: F): Promise<void> {
    await page.change(async () => {
      const r = await fetch(filter, '');
      shown = filter;
      items.set(r.items);
      next.set(r.next_cursor ?? '');
    }, keys);
  }

  async function more(): Promise<void> {
    await page.change(async () => {
      const r = await fetch(shown, next());
      items.update((l) => [...(l ?? []), ...r.items]);
      next.set(r.next_cursor ?? '');
    }, keys);
  }

  return { page, items, next, load, more };
}
