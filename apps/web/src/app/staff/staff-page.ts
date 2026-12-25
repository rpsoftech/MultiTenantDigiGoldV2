import { inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { isBrowser } from '../core/shared';
import { StaffAuthService } from './staff-auth.service';

/**
 * What every owner screen does the same way: a signed out visitor goes to the staff sign in, one change runs at a
 * time, and a failure becomes a translation key. Call it from a field initialiser.
 */
export function staffPage(path: string) {
  const router = inject(Router);
  const auth = inject(StaffAuthService);
  const busy = signal(false);
  const error = signal<string | null>(null);
  const toLogin = () => router.navigate(['/admin/login'], { queryParams: { return: path } });

  /** Runs `fn`, showing what went wrong. `keys` names the codes that mean something special on this screen. */
  async function attempt(fn: () => Promise<void>, keys: Record<string, string> = {}): Promise<void> {
    error.set(null);
    try {
      await fn();
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) await toLogin();
      else error.set((e instanceof ApiError && keys[e.code]) || errorKey(e));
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

  /** True when the screen may load: in a browser, with a staff session. */
  function open(): boolean {
    if (!isBrowser()) return false;
    if (auth.signedIn()) return true;
    void toLogin();
    return false;
  }

  return { busy, error, attempt, change, open };
}
