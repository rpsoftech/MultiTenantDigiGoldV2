import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { IntegrationsApi } from './integrations-api';
import { ApiKey, ApiKeyList } from './integrations-types';
import { ShownOnceComponent } from './shown-once.component';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { bad_request: 'error.invalidApiKey', not_found: 'error.alreadyGone' };

/** Keys the shop's own systems sign their calls with. A key is visible once, when it is made. */
@Component({
  selector: 'app-api-keys',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent, ShownOnceComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'apikeys.title' | t }}</h1>
      <p>{{ 'apikeys.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (made(); as key) {
        <app-shown-once titleKey="apikeys.made" [value]="key" (stored)="made.set(null)" />
      }
      @if (list(); as l) {
        <form (submit)="$event.preventDefault(); create()" novalidate>
          <label for="key-name">{{ 'apikeys.name' | t }}</label>
          <input id="key-name" maxlength="80" autocomplete="off" [value]="name()" (input)="name.set($any($event.target).value)" />
          <fieldset>
            <legend>{{ 'apikeys.scopes' | t }}</legend>
            @for (s of l.scopes; track s) {
              <label class="check">
                <input type="checkbox" [value]="s" [checked]="scopes().includes(s)" (change)="toggle(s)" />
                {{ 'apikeys.scope.' + s | t }}
              </label>
            }
          </fieldset>
          <button type="submit" [disabled]="page.busy() || made() !== null">{{ 'apikeys.create' | t }}</button>
        </form>
        @if (!l.items.length) {
          <p>{{ 'apikeys.empty' | t }}</p>
        }
        @for (k of l.items; track k.uuid) {
          <section [attr.data-key]="k.uuid">
            <h2 data-value>{{ k.name }}</h2>
            <p><code data-value>dgk_{{ k.prefix }}_…</code> · {{ 'apikeys.status.' + k.status | t }}</p>
            <ul>
              @for (s of k.scopes; track s) {
                <li>{{ 'apikeys.scope.' + s | t }}</li>
              }
            </ul>
            <p>{{ 'apikeys.createdAt' | t }} <time>{{ k.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            @if (k.last_used_at) {
              <p>{{ 'apikeys.lastUsed' | t }} <time>{{ k.last_used_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            } @else {
              <p>{{ 'apikeys.neverUsed' | t }}</p>
            }
            @if (k.status === 'active') {
              @if (confirming() === k.uuid) {
                <p>{{ 'apikeys.revokeHelp' | t }}</p>
                <button type="button" class="revoke-yes" [disabled]="page.busy()" (click)="revoke(k)">
                  {{ 'apikeys.confirmRevoke' | t }}
                </button>
                <button type="button" class="secondary" (click)="confirming.set(null)">{{ 'admin.keep' | t }}</button>
              } @else {
                <button type="button" class="revoke" [disabled]="page.busy()" (click)="confirming.set(k.uuid)">
                  {{ 'apikeys.revoke' | t }}
                </button>
              }
            }
          </section>
        }
      }
    </main>
  `,
  styles: `.check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class ApiKeysComponent {
  readonly list = signal<ApiKeyList | null>(null);
  readonly name = signal('');
  readonly scopes = signal<string[]>([]);
  readonly made = signal<string | null>(null);
  readonly confirming = signal<string | null>(null);
  private readonly api = inject(IntegrationsApi);
  readonly page = staffPage('/admin/api-keys');

  constructor() {
    if (this.page.open()) void this.page.attempt(async () => this.list.set(await this.api.apiKeys()));
  }

  toggle(scope: string): void {
    this.scopes.update((all) => (all.includes(scope) ? all.filter((s) => s !== scope) : [...all, scope]));
  }

  async create(): Promise<void> {
    // A shown key is never replaced by the next one before the owner has put it away.
    if (this.page.busy() || this.made() !== null) return;
    const name = this.name().trim();
    if (!name || !this.scopes().length) return this.page.error.set('error.apiKeyIncomplete');
    await this.page.change(async () => {
      const { key, ...stored } = await this.api.createApiKey(name, this.scopes());
      this.made.set(key);
      this.name.set('');
      this.scopes.set([]);
      this.list.update((l) => l && { ...l, items: [stored, ...l.items] });
    }, KEYS);
  }

  async revoke(k: ApiKey): Promise<void> {
    await this.page.change(async () => {
      const stored = await this.api.revokeApiKey(k.uuid);
      this.list.update((l) => l && { ...l, items: l.items.map((i) => (i.uuid === stored.uuid ? stored : i)) });
      this.confirming.set(null);
    }, KEYS);
  }
}
