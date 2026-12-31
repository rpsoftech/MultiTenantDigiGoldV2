import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { AuditEntry } from './types';

/** Actions of the platform itself. What was done while acting as a shop can be anything else: its code is shown. */
const ACTIONS = new Set([
  'platform_admin_created', 'platform_admin_updated', 'platform_totp_enabled', 'platform_password_changed',
  'platform_password_reset', 'impersonation_start', 'impersonation_request', 'impersonation_end',
]);

/** Changes of platform accounts and what was done while acting as a shop, newest first (god users). Read only. */
@Component({
  selector: 'app-platform-audit',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, PlatformNavComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'platform.audit.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (entries(); as list) {
        @if (!list.length) {
          <p>{{ 'platform.empty' | t }}</p>
        }
        <ol class="trail">
          @for (e of list; track $index) {
            <li [attr.data-action]="e.action">
              <time>{{ e.at | date: 'dd MMM y, HH:mm:ss' : '+0530' }}</time>
              <strong>
                @if (known(e.action)) {
                  {{ 'platform.audit.action.' + e.action | t }}
                } @else {
                  <code data-value>{{ e.action }}</code>
                }
              </strong>
              @if (e.actor) {
                <div class="actor">{{ 'platform.audit.actor' | t }} <span data-value>{{ e.actor }}</span></div>
              }
              @if (e.account) {
                <div class="account">{{ 'platform.audit.account' | t }} <span data-value>{{ e.account }}</span></div>
              }
              @if (e.shop) {
                <div class="shop">{{ 'platform.audit.shop' | t }} <span data-value>{{ e.shop.name }}</span></div>
              }
              @if (e.detail?.reason; as reason) {
                <div class="reason">{{ 'platform.impersonate.reason' | t }}: <span data-value>{{ reason }}</span></div>
              }
              @if (e.detail?.method) {
                <div class="request"><code data-value>{{ e.detail?.method }} {{ e.detail?.path }}</code></div>
              }
              @if (e.detail?.role; as role) {
                <div>{{ 'platform.admins.role' | t }}: {{ 'platform.role.' + role | t }}</div>
              }
              @if (e.detail?.active !== undefined) {
                <div>{{ (e.detail?.active ? 'platform.audit.activated' : 'platform.audit.deactivated') | t }}</div>
              }
            </li>
          }
        </ol>
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'platform.more' | t }}</button>
        }
      }
    </main>
  `,
  styles: `
    main.cs { max-width: 48rem; }
    .trail { padding: 0; list-style: none; overflow-wrap: anywhere; }
    .trail li { padding: 0.6rem 0; border-bottom: 1px solid #ddd; }
    .trail strong { display: block; }
  `,
})
export class PlatformAuditComponent {
  readonly entries = signal<AuditEntry[] | null>(null);
  readonly next = signal('');
  readonly page = platformPage();
  readonly known = (action: string) => ACTIONS.has(action);
  private readonly api = inject(PlatformApi);

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load(''));
  }

  async more(): Promise<void> {
    await this.page.change(() => this.load(this.next()));
  }

  private async load(after: string): Promise<void> {
    const r = await this.api.audit(after);
    this.entries.update((l) => (after ? [...(l ?? []), ...r.items] : r.items));
    this.next.set(r.next ?? '');
  }
}
