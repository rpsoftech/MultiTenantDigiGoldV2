import { DOCUMENT } from '@angular/common';
import { inject, Injectable, signal } from '@angular/core';
import { Tokens } from '../api/types';

const KEY = 'dg.customer.session';

/**
 * Holds the signed in customer's tokens for this tab. Customer accounts are per tenant and the tenant
 * comes from the domain, so the API call itself never names a tenant. Tokens live in session storage.
 */
@Injectable({ providedIn: 'root' })
export class CustomerAuthService {
  private readonly storage = inject(DOCUMENT).defaultView?.sessionStorage ?? null;
  private readonly state = signal<Tokens | null>(this.read());

  readonly signedIn = () => this.state() !== null;

  accessToken(): string | null {
    return this.state()?.access_token ?? null;
  }

  refreshToken(): string | null {
    return this.state()?.refresh_token ?? null;
  }

  set(tokens: Tokens): void {
    this.state.set(tokens);
    try {
      this.storage?.setItem(KEY, JSON.stringify(tokens));
    } catch {
      /* storage full or blocked: stay signed in for this page only */
    }
  }

  clear(): void {
    this.state.set(null);
    try {
      this.storage?.removeItem(KEY);
    } catch {
      /* nothing to do */
    }
  }

  private read(): Tokens | null {
    try {
      const raw = this.storage?.getItem(KEY);
      const t = raw ? (JSON.parse(raw) as Tokens) : null;
      return t?.subject?.type === 'customer' ? t : null;
    } catch {
      return null;
    }
  }
}
