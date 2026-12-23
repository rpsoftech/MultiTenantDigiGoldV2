import { DOCUMENT } from '@angular/common';
import { inject, Injectable, signal } from '@angular/core';
import { ImpersonationGrant, PlatformSession } from './types';

const KEY = 'dg.platform.session';

/** The platform user's session for this tab, kept apart from staff and customer sign in. It is never refreshed. */
@Injectable({ providedIn: 'root' })
export class PlatformAuthService {
  private readonly storage = inject(DOCUMENT).defaultView?.sessionStorage ?? null;
  private readonly state = signal<PlatformSession | null>(this.read());

  /** The running impersonation. Its token is held in memory only, so a reload forgets it. */
  readonly grant = signal<(ImpersonationGrant & { tenant: string }) | null>(null);

  readonly signedIn = () => this.state() !== null;
  readonly role = () => this.state()?.role ?? null;

  token(): string | null {
    return this.state()?.access_token ?? null;
  }

  /** Stores the session only: recovery codes that come with a first sign in are never kept. */
  set(s: PlatformSession): void {
    const kept: PlatformSession = { access_token: s.access_token, access_expires_at: s.access_expires_at, role: s.role, uuid: s.uuid };
    this.state.set(kept);
    try {
      this.storage?.setItem(KEY, JSON.stringify(kept));
    } catch {
      /* storage full or blocked: stay signed in for this page only */
    }
  }

  clear(): void {
    this.state.set(null);
    this.grant.set(null);
    try {
      this.storage?.removeItem(KEY);
    } catch {
      /* nothing to do */
    }
  }

  private read(): PlatformSession | null {
    try {
      const raw = this.storage?.getItem(KEY);
      return raw ? (JSON.parse(raw) as PlatformSession) : null;
    } catch {
      return null;
    }
  }
}
