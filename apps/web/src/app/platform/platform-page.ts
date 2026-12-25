import { inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { isBrowser } from '../core/shared';
import { PlatformAuthService } from './platform-auth.service';

const KEYS: Record<string, string> = {
  forbidden: 'error.platformGodOnly',
  reverify_required: 'error.platformReverify',
  bad_body: 'error.platformBadValue',
  bad_request: 'error.platformBadValue',
  not_found: 'error.platformNotFound',
};

/**
 * What every platform screen does the same way: a signed out visitor goes to the platform sign in, one change runs at
 * a time, and a failure becomes a translation key. Call it from a field initialiser.
 */
export function platformPage() {
  const router = inject(Router);
  const auth = inject(PlatformAuthService);
  // Read now: `open` also runs from `ngOnInit`, outside the injection context.
  const browser = isBrowser();
  const busy = signal(false);
  const error = signal<string | null>(null);
  const toLogin = () => router.navigate(['/platform/login']);

  async function attempt(fn: () => Promise<void>, keys: Record<string, string> = {}): Promise<void> {
    error.set(null);
    try {
      await fn();
    } catch (e) {
      if (e instanceof ApiError && e.status === 401 && e.code === 'unauthorized') await toLogin();
      else if (e instanceof ApiError && e.code === 'password_change_required') await router.navigate(['/platform/password']);
      else error.set((e instanceof ApiError && (keys[e.code] ?? KEYS[e.code])) || errorKey(e));
    }
  }

  /** Like `attempt`, but does nothing while another change is on its way, so a double click sends one request. */
  async function change(fn: () => Promise<void>, keys: Record<string, string> = {}): Promise<void> {
    if (busy()) return;
    busy.set(true);
    try {
      await attempt(fn, keys);
    } finally {
      busy.set(false);
    }
  }

  /** True when the screen may load: in a browser, with a platform session. */
  function open(): boolean {
    if (!browser) return false;
    if (auth.signedIn()) return true;
    void toLogin();
    return false;
  }

  return { busy, error, attempt, change, open };
}
