import { InjectionToken } from '@angular/core';

/** Monotonic milliseconds. Replaced in tests. */
export const NOW = new InjectionToken<() => number>('NOW', {
  providedIn: 'root',
  factory: () => () => (typeof performance !== 'undefined' ? performance.now() : 0),
});
