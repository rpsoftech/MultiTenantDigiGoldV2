import { inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { CustomerAuthService } from '../auth/customer-auth.service';
import { isBrowser } from '../core/shared';

/**
 * What these customer screens do the same way: a signed out visitor goes to sign in, one change runs at a time and a
 * failure becomes a translation key. Call it from a field initialiser.
 */
export function customerScreen(path: string) {
  const router = inject(Router);
  const auth = inject(CustomerAuthService);
  const browser = isBrowser();
  const busy = signal(false);
  const error = signal<string | null>(null);
  const toLogin = () => router.navigate(['/login'], { queryParams: { return: path } });

  /** Runs `fn` and says whether it worked. `keys` names the codes that mean something special on this screen. */
  async function attempt(fn: () => Promise<void>, keys: Record<string, string> = {}): Promise<boolean> {
    error.set(null);
    try {
      await fn();
      return true;
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) await toLogin();
      else error.set((e instanceof ApiError && keys[e.code]) || errorKey(e));
      return false;
    }
  }

  /** Like `attempt`, but ignored while another change is on its way, so a double click sends one request. */
  async function change(fn: () => Promise<void>, keys: Record<string, string> = {}): Promise<boolean> {
    if (busy()) return false;
    busy.set(true);
    try {
      return await attempt(fn, keys);
    } finally {
      busy.set(false);
    }
  }

  /** True when the screen may load: in a browser, with a customer session. */
  function open(): boolean {
    if (!browser) return false;
    if (auth.signedIn()) return true;
    void toLogin();
    return false;
  }

  return { busy, error, attempt, change, open };
}
