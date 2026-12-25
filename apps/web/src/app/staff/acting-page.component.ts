import { DOCUMENT } from '@angular/common';
import { HttpClient, HttpHeaders } from '@angular/common/http';
import { Component, inject, OnDestroy, signal } from '@angular/core';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { API_BASE_URL } from '../api/api-client';
import { isBrowser } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ACTING_READY, ACTING_TOKEN } from './acting-messages';
import { ActingSession } from './acting.service';

/** How long the platform screen has to hand the token over. */
export const WAIT_MS = 15_000;

interface Me {
  subject: { impersonated?: boolean };
  expires_in_seconds?: number;
}

/**
 * Where the platform screen opens a shop. It asks the server which domain the platform is, tells the window that
 * opened it that it is ready, and accepts one token: from that window, at that origin only.
 */
@Component({
  selector: 'app-acting-page',
  imports: [TranslatePipe],
  template: `
    <main class="cs">
      <h1>{{ 'acting.title' | t }}</h1>
      <p role="status">{{ status() | t }}</p>
    </main>
  `,
})
export class ActingPageComponent implements OnDestroy {
  readonly status = signal('acting.opening');
  private readonly window = inject(DOCUMENT).defaultView;
  private readonly http = inject(HttpClient);
  private readonly base = inject(API_BASE_URL);
  private readonly acting = inject(ActingSession);
  private readonly router = inject(Router);
  private listener: ((e: MessageEvent) => void) | null = null;
  private timer?: ReturnType<typeof setTimeout>;
  private gone = false;

  constructor() {
    if (isBrowser() && this.window) void this.receive(this.window);
  }

  ngOnDestroy(): void {
    this.gone = true;
    this.stopListening();
  }

  private async receive(window: Window): Promise<void> {
    const opener = window.opener as Window | null;
    if (!opener) return this.status.set('acting.noOpener');
    let domain: string;
    try {
      domain = (await this.get<{ platform_domain: string }>('/platform/v1/shop-panel')).platform_domain;
    } catch {
      return this.status.set('error.network');
    }
    if (this.gone) return;
    const origin = platformOrigin(window.location, domain);
    if (!origin) return this.status.set('acting.notConfigured');

    this.listener = (e) => {
      if (e.origin !== origin || e.source !== opener) return;
      const data = e.data as { type?: unknown; token?: unknown } | null;
      if (data?.type !== ACTING_TOKEN || typeof data.token !== 'string' || !data.token.startsWith('dgi_')) return;
      // One delivery only, and nothing more to do with the window it came from.
      this.stopListening();
      window.opener = null;
      void this.start(data.token);
    };
    window.addEventListener('message', this.listener);
    this.timer = setTimeout(() => {
      this.stopListening();
      this.status.set('acting.noToken');
    }, WAIT_MS);
    opener.postMessage({ type: ACTING_READY }, origin);
  }

  private async start(token: string): Promise<void> {
    try {
      const headers = new HttpHeaders({ Authorization: `Bearer ${token}` });
      const me = await this.get<Me>('/v1/auth/me', headers);
      if (!me.subject.impersonated || !me.expires_in_seconds) return this.status.set('acting.failed');
      const shop = await this.get<{ name: string }>('/v1/tenant', headers);
      this.acting.begin(token, shop.name, me.expires_in_seconds);
      await this.router.navigateByUrl('/admin/dashboard', { replaceUrl: true });
    } catch {
      this.status.set('acting.failed');
    }
  }

  private get<T>(path: string, headers?: HttpHeaders): Promise<T> {
    return firstValueFrom(this.http.get<T>(this.base + path, { headers }));
  }

  private stopListening(): void {
    clearTimeout(this.timer);
    if (this.listener) this.window?.removeEventListener('message', this.listener);
    this.listener = null;
  }
}

/** The platform's origin, as seen from a shop: its domain with the scheme and port of this page. Null when unknown. */
export function platformOrigin(here: { protocol: string; port: string }, domain: string): string | null {
  if (!/^[a-z0-9.-]+$/i.test(domain)) return null;
  const url = new URL(`${here.protocol}//${domain}`);
  url.port = here.port;
  return url.origin;
}
