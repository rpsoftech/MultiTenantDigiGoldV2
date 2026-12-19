import { isPlatformBrowser } from '@angular/common';
import { inject, PLATFORM_ID } from '@angular/core';

export const isBrowser = (): boolean => isPlatformBrowser(inject(PLATFORM_ID));

/** One key per attempt. A retry of the same attempt reuses it, so the server never repeats the write. */
export function newKey(): string {
  return globalThis.crypto.randomUUID();
}
