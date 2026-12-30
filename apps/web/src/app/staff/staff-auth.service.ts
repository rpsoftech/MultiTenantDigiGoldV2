import { DOCUMENT } from '@angular/common';
import { inject, Injectable, signal } from '@angular/core';
import { ActingSession } from './acting.service';
import { StaffTokens } from './staff-types';

const KEY = 'dg.staff.session';

/**
 * The signed in staff member's tokens for this tab, kept apart from any customer sign in. While this page acts for a
 * shop it answers with that session instead, and leaves the stored one alone.
 */
@Injectable({ providedIn: 'root' })
export class StaffAuthService {
  private readonly storage = inject(DOCUMENT).defaultView?.sessionStorage ?? null;
  private readonly state = signal<StaffTokens | null>(this.read());
  private readonly acting = inject(ActingSession);

  readonly signedIn = () => this.accessToken() !== null;
  /** For what a screen shows only: the server decides what a role may do. */
  readonly role = () => (this.acting.engaged() ? 'owner' : this.state()?.subject.role);

  accessToken(): string | null {
    return this.acting.engaged() ? this.acting.token() : (this.state()?.access_token ?? null);
  }

  refreshToken(): string | null {
    return this.acting.engaged() ? null : (this.state()?.refresh_token ?? null);
  }

  /** Stores the tokens only: recovery codes that come with a first sign in are never kept. */
  set(t: StaffTokens): void {
    if (this.acting.engaged()) return;
    const tokens: StaffTokens = { access_token: t.access_token, refresh_token: t.refresh_token, subject: t.subject };
    this.state.set(tokens);
    try {
      this.storage?.setItem(KEY, JSON.stringify(tokens));
    } catch {
      /* storage full or blocked: stay signed in for this page only */
    }
  }

  clear(): void {
    if (this.acting.engaged()) return this.acting.stop();
    this.state.set(null);
    try {
      this.storage?.removeItem(KEY);
    } catch {
      /* nothing to do */
    }
  }

  private read(): StaffTokens | null {
    try {
      const raw = this.storage?.getItem(KEY);
      const t = raw ? (JSON.parse(raw) as StaffTokens) : null;
      return t?.subject?.type === 'staff' ? t : null;
    } catch {
      return null;
    }
  }
}
