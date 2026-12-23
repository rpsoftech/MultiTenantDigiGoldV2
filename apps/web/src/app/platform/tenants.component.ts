import { Component, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { Onboarding, Plan, TenantRecord } from './types';

const EMPTY: Onboarding = { name: '', domain: '', owner_email: '', owner_password: '', plan: 'subscription' };
const KEYS = {
  domain_taken: 'error.domainTaken',
  platform_account: 'error.platformEmail',
  weak_password: 'error.platformWeakPassword',
};

/** All tenants, and onboarding of a new one. */
@Component({
  selector: 'app-platform-tenants',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent, PlatformNavComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'platform.tenants.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (tenants(); as list) {
        <table class="cs-table">
          <tr>
            <th>{{ 'platform.tenants.name' | t }}</th>
            <th>{{ 'platform.tenants.domains' | t }}</th>
            <th>{{ 'platform.tenants.status' | t }}</th>
            <th>{{ 'platform.tenants.plan' | t }}</th>
          </tr>
          @for (x of list; track x.uuid) {
            <tr [attr.data-row]="x.uuid">
              <td><a [routerLink]="['/platform/tenants', x.uuid]" data-value>{{ x.name }}</a></td>
              <td data-value>{{ x.domains.join(', ') }}</td>
              <td>{{ 'platform.status.' + x.status | t }}</td>
              <td>{{ 'platform.plan.' + x.plan | t }}</td>
            </tr>
          }
        </table>
        @if (!list.length) {
          <p>{{ 'platform.empty' | t }}</p>
        }
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'platform.more' | t }}</button>
        }
      }

      <form class="onboard" (submit)="$event.preventDefault(); onboard()" novalidate>
        <h2>{{ 'platform.onboard.title' | t }}</h2>
        @for (f of fields; track f) {
          <label [for]="'on-' + f">{{ 'platform.onboard.' + f | t }}</label>
          <input [id]="'on-' + f" [type]="f === 'owner_password' ? 'password' : 'text'" spellcheck="false"
            [attr.autocomplete]="f === 'owner_password' ? 'new-password' : 'off'" [value]="form()[f]"
            (input)="set(f, $any($event.target).value)" />
        }
        <label for="on-plan">{{ 'platform.tenants.plan' | t }}</label>
        <select id="on-plan" (change)="set('plan', $any($event.target).value)">
          @for (p of plans; track p) {
            <option [value]="p" [selected]="form().plan === p">{{ 'platform.plan.' + p | t }}</option>
          }
        </select>
        @if (saved()) {
          <p role="status">{{ 'platform.onboard.saved' | t }}</p>
        }
        <button type="submit" [disabled]="page.busy()">{{ 'platform.onboard.submit' | t }}</button>
      </form>
    </main>
  `,
  styles: `main.cs { max-width: 48rem; } td, th { overflow-wrap: anywhere; } td button { margin-top: 0; padding: 0.4rem; }`,
})
export class TenantsComponent {
  readonly fields = ['name', 'domain', 'owner_email', 'owner_password'] as const;
  readonly plans: Plan[] = ['subscription', 'per_transaction'];
  readonly tenants = signal<TenantRecord[] | null>(null);
  readonly next = signal('');
  readonly form = signal<Onboarding>(EMPTY);
  readonly saved = signal(false);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load());
  }

  set(field: keyof Onboarding, value: string): void {
    this.form.update((f) => ({ ...f, [field]: value }));
    this.saved.set(false);
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.tenants(this.next());
      this.tenants.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next ?? '');
    });
  }

  async onboard(): Promise<void> {
    const f = this.form();
    const body = { ...f, name: f.name.trim(), domain: f.domain.trim(), owner_email: f.owner_email.trim() };
    if (this.fields.some((k) => !body[k])) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      await this.api.onboard(body).finally(() => this.set('owner_password', ''));
      this.form.set(EMPTY);
      this.saved.set(true);
      await this.load();
    }, KEYS);
  }

  private async load(): Promise<void> {
    const r = await this.api.tenants();
    this.tenants.set(r.items);
    this.next.set(r.next ?? '');
  }
}
