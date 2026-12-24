import { DOCUMENT } from '@angular/common';
import { inject, Injectable, signal } from '@angular/core';
import { ImpersonationGrant, PlatformSession } from './types';

const KEY = 'dg.platform.session';

type Grant = ImpersonationGrant & { tenant: string };

/** The longest wait a timer takes. A longer one overflows and fires at once. */
const MAX_DELAY = 0x7fffffff;

/** The platform user's session for this tab, kept apart from staff and customer sign in. It is never refreshed. */
@Injectable({ providedIn: 'root' })
export class PlatformAuthService {
  private readonly storage = inject(DOCUMENT).defaultView?.sessionStorage ?? null;
  private readonly state = signal<PlatformSession | null>(this.read());

  private readonly running = signal<Grant | null>(null);
  private expiry?: ReturnType<typeof setTimeout>;

  /** The running impersonation. Its token is held in memory only, so a reload or its expiry forgets it. */
  readonly grant = this.running.asReadonly();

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

  setGrant(g: Grant | null): void {
    clearTimeout(this.expiry);
    const left = g ? Date.parse(g.access_expires_at) - Date.now() : 0;
    this.running.set(left > 0 ? g : null);
    if (g && left > 0) this.expireAt(Date.parse(g.access_expires_at));
  }

  /** Waits in steps until `end`, then forgets the grant. */
  private expireAt(end: number): void {
    const left = end - Date.now();
    if (left <= 0) return this.running.set(null);
    this.expiry = setTimeout(() => this.expireAt(end), Math.min(left, MAX_DELAY));
  }

  clear(): void {
    this.state.set(null);
    this.setGrant(null);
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
