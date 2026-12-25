import { DOCUMENT } from '@angular/common';
import { Component, computed, effect, inject, input, OnDestroy, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShownOnceComponent } from '../staff/shown-once.component';
import { PlatformApi } from './platform-api';
import { PlatformAuthService } from './platform-auth.service';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { ReverifyComponent } from './reverify.component';
import { openShopPanel } from './shop-panel';
import { Plan, TenantRecord, TenantStatus } from './types';

const DOMAIN_ERRORS: Record<string, string> = {
  domain_taken: 'error.domainTaken',
  platform_domain: 'error.platformDomain',
  domain_not_pointing: 'error.domainNotPointing',
  domain_not_verified: 'error.domainNotVerified',
  last_domain: 'error.lastDomain',
  primary_domain: 'error.primaryDomain',
  dns_unavailable: 'error.dnsUnavailable',
  verification_unavailable: 'error.verificationUnavailable',
};

/** One tenant: status, plan, messaging default, name, domains and impersonation of its owner. */
@Component({
  selector: 'app-platform-tenant',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent, PlatformNavComponent, ReverifyComponent, ShownOnceComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <app-error-banner [messageKey]="page.error()" />
      @if (record(); as r) {
        <h1 data-value>{{ r.name }}</h1>
        <p data-value>{{ r.uuid }} · {{ r.domains.join(', ') }}</p>
        <p class="state">
          {{ 'platform.status.' + r.status | t }} · {{ 'platform.plan.' + r.plan | t }}
          @if (r.export_until) {
            · {{ 'platform.tenant.exportUntil' | t }} <span data-value>{{ r.export_until }}</span>
          }
        </p>
        <p>
          <a [routerLink]="['/platform/tenants', r.uuid, 'appearance']">{{ 'platform.tenant.appearance' | t }}</a> ·
          <a [routerLink]="['/platform/tenants', r.uuid, 'providers']">{{ 'platform.tenant.providers' | t }}</a> ·
          <a routerLink="/platform/tickets" [queryParams]="{ tenant: r.uuid }">{{ 'platform.tenant.tickets' | t }}</a>
        </p>
        @if (saved()) {
          <p role="status">{{ 'platform.saved' | t }}</p>
        }

        <form class="status" (submit)="$event.preventDefault(); saveStatus()" novalidate>
          <label for="tn-status">{{ 'platform.tenants.status' | t }}</label>
          <select id="tn-status" (change)="status.set($any($event.target).value)">
            @for (s of statuses; track s) {
              <option [value]="s" [selected]="status() === s">{{ 'platform.status.' + s | t }}</option>
            }
          </select>
          @if (status() === 'lapsed') {
            <label for="tn-until">{{ 'platform.tenant.exportUntil' | t }}</label>
            <input id="tn-until" type="date" [value]="exportUntil()" (input)="exportUntil.set($any($event.target).value)" />
          }
          <button type="submit" [disabled]="page.busy()">{{ 'platform.tenant.setStatus' | t }}</button>
        </form>

        <form class="plan" (submit)="$event.preventDefault(); savePlan()" novalidate>
          <label for="tn-plan">{{ 'platform.tenants.plan' | t }}</label>
          <select id="tn-plan" (change)="plan.set($any($event.target).value)">
            @for (p of plans; track p) {
              <option [value]="p" [selected]="plan() === p">{{ 'platform.plan.' + p | t }}</option>
            }
          </select>
          <button type="submit" [disabled]="page.busy()">{{ 'platform.tenant.setPlan' | t }}</button>
        </form>

        <p>{{ (r.platform_default ? 'platform.tenant.isDefault' : 'platform.tenant.notDefault') | t }}</p>
        <button type="button" class="default" [disabled]="page.busy()" (click)="toggleDefault()">
          {{ (r.platform_default ? 'platform.tenant.unsetDefault' : 'platform.tenant.setDefault') | t }}
        </button>

        @if (auth.role() === 'god') {
          <app-reverify />

          <h2>{{ 'platform.domains.title' | t }}</h2>
          <p>{{ 'platform.domains.help' | t }}</p>
          <form class="rename" (submit)="$event.preventDefault(); rename()" novalidate>
            <label for="tn-name">{{ 'platform.onboard.name' | t }}</label>
            <input id="tn-name" maxlength="100" autocomplete="off" [value]="name()" (input)="name.set($any($event.target).value)" />
            <button type="submit" [disabled]="page.busy()">{{ 'platform.domains.rename' | t }}</button>
          </form>
          <ul class="domains">
            @for (d of r.domain_records ?? []; track d.domain) {
              <li [attr.data-domain]="d.domain">
                <span data-value [id]="'tn-domain-' + $index">{{ d.domain }}</span> ·
                {{ (d.verified_at ? 'platform.domains.verified' : 'platform.domains.unverified') | t }}
                @if (d.primary) {
                  · {{ 'platform.domains.primary' | t }}
                }
                <div>
                  @if (!d.verified_at) {
                    <button type="button" class="verify" [disabled]="page.busy()" [attr.aria-describedby]="'tn-domain-' + $index"
                      (click)="verify(d.domain)">{{ 'platform.domains.verify' | t }}</button>
                  }
                  @if (d.verified_at && !d.primary) {
                    <button type="button" class="make-primary" [disabled]="page.busy()" [attr.aria-describedby]="'tn-domain-' + $index"
                      (click)="makePrimary(d.domain)">{{ 'platform.domains.makePrimary' | t }}</button>
                  }
                  @if (!d.primary) {
                    @if (removing() === d.domain) {
                      <p>{{ 'platform.domains.removeHelp' | t }}</p>
                      <button type="button" class="confirm-remove" [disabled]="page.busy()" [attr.aria-describedby]="'tn-domain-' + $index"
                        (click)="remove(d.domain)">{{ 'platform.domains.confirmRemove' | t }}</button>
                    } @else {
                      <button type="button" class="remove" [disabled]="page.busy()" [attr.aria-describedby]="'tn-domain-' + $index"
                        (click)="removing.set(d.domain)">{{ 'platform.domains.remove' | t }}</button>
                    }
                  }
                </div>
              </li>
            }
          </ul>
          <form class="add-domain" (submit)="$event.preventDefault(); addDomain()" novalidate>
            <label for="tn-new-domain">{{ 'platform.domains.new' | t }}</label>
            <input id="tn-new-domain" maxlength="253" autocomplete="off" autocapitalize="off" spellcheck="false" [value]="newDomain()"
              (input)="newDomain.set($any($event.target).value)" />
            <button type="submit" [disabled]="page.busy()">{{ 'platform.domains.add' | t }}</button>
          </form>

          <h2>{{ 'platform.impersonate.title' | t }}</h2>
          <p>{{ 'platform.impersonate.help' | t }}</p>
          @if (auth.grant(); as g) {
            @if (g.tenant === r.uuid) {
              @if (panelDomain()) {
                <p>{{ 'platform.impersonate.panelHelp' | t }}</p>
                <button type="button" class="open-panel" (click)="openPanel()">{{ 'platform.impersonate.openPanel' | t }}</button>
              } @else {
                <p>{{ 'platform.impersonate.noPanel' | t }}</p>
              }
              @if (!hidden()) {
                <app-shown-once titleKey="platform.impersonate.token" [value]="g.access_token" (stored)="hidden.set(true)" />
              }
            }
          } @else {
            <form class="impersonate" (submit)="$event.preventDefault(); start()" novalidate>
              <label for="tn-reason">{{ 'platform.impersonate.reason' | t }}</label>
              <input id="tn-reason" maxlength="500" autocomplete="off" [value]="reason()" (input)="reason.set($any($event.target).value)" />
              <button type="submit" [disabled]="page.busy()">{{ 'platform.impersonate.start' | t }}</button>
            </form>
          }
        }
      }
    </main>
  `,
  styles: '.domains li { overflow-wrap: anywhere; }',
})
export class TenantComponent implements OnDestroy {
  /** From the route. */
  readonly tenant = input.required<string>();
  readonly statuses: TenantStatus[] = ['active', 'suspended', 'lapsed'];
  readonly plans: Plan[] = ['subscription', 'per_transaction'];
  readonly record = signal<TenantRecord | null>(null);
  readonly status = signal<TenantStatus>('active');
  readonly exportUntil = signal('');
  readonly plan = signal<Plan>('subscription');
  readonly name = signal('');
  readonly newDomain = signal('');
  /** The domain whose removal waits for a second click. */
  readonly removing = signal<string | null>(null);
  readonly reason = signal('');
  readonly saved = signal(false);
  readonly hidden = signal(false);
  readonly page = platformPage();
  readonly auth = inject(PlatformAuthService);
  private readonly api = inject(PlatformApi);
  private readonly window = inject(DOCUMENT).defaultView;
  /** The shop's screens open on its primary, verified domain only. */
  readonly panelDomain = computed(() => this.record()?.domain_records?.find((d) => d.primary && d.verified_at)?.domain ?? null);
  /** Stops waiting for the window that was opened last: each gets the token once. */
  private stopWaiting: (() => void) | null = null;

  constructor() {
    // The router keeps this component when only the tenant in the address changes.
    effect(() => {
      const tenant = this.tenant();
      untracked(() => void this.open(tenant));
    });
  }

  ngOnDestroy(): void {
    this.stopWaiting?.();
  }

  openPanel(): void {
    const domain = this.panelDomain();
    if (!domain || !this.window) return;
    const tenant = this.tenant();
    this.page.error.set(null);
    this.stopWaiting?.();
    this.stopWaiting = openShopPanel(this.window, domain, () => {
      const g = this.auth.grant();
      return g?.tenant === tenant ? g.access_token : null;
    });
    if (!this.stopWaiting) this.page.error.set('error.popupBlocked');
  }

  private async open(tenant: string): Promise<void> {
    this.stopWaiting?.();
    this.record.set(null);
    this.reason.set('');
    this.newDomain.set('');
    this.removing.set(null);
    this.saved.set(false);
    this.hidden.set(false);
    if (!this.page.open()) return;
    await this.page.attempt(async () => {
      const r = await this.api.tenant(tenant);
      if (tenant === this.tenant()) this.show(r);
    });
  }

  async saveStatus(): Promise<void> {
    if (this.status() === 'lapsed' && !this.exportUntil()) return this.page.error.set('error.requiredFields');
    await this.apply(() => this.api.setStatus(this.tenant(), this.status(), this.exportUntil()));
  }

  async savePlan(): Promise<void> {
    await this.apply(() => this.api.setPlan(this.tenant(), this.plan()));
  }

  async toggleDefault(): Promise<void> {
    await this.apply(() => this.api.setPlatformDefault(this.tenant(), !this.record()!.platform_default));
  }

  async rename(): Promise<void> {
    const name = this.name().trim();
    if (!name) return this.page.error.set('error.requiredFields');
    await this.apply(() => this.api.rename(this.tenant(), name));
  }

  async addDomain(): Promise<void> {
    const domain = this.newDomain().trim();
    if (!domain) return this.page.error.set('error.requiredFields');
    await this.apply(() => this.api.addDomain(this.tenant(), domain));
    if (this.saved()) this.newDomain.set('');
  }

  async verify(domain: string): Promise<void> {
    await this.apply(() => this.api.verifyDomain(this.tenant(), domain));
  }

  async makePrimary(domain: string): Promise<void> {
    await this.apply(() => this.api.setPrimaryDomain(this.tenant(), domain));
  }

  async remove(domain: string): Promise<void> {
    this.removing.set(null);
    await this.apply(() => this.api.removeDomain(this.tenant(), domain));
  }

  async start(): Promise<void> {
    const reason = this.reason().trim();
    if (!reason) return this.page.error.set('error.requiredFields');
    const tenant = this.tenant();
    await this.page.change(async () => {
      const g = await this.api.impersonate(tenant, reason);
      this.hidden.set(false);
      this.auth.setGrant({ ...g, tenant });
      this.reason.set('');
    });
  }

  private async apply(fn: () => Promise<TenantRecord>): Promise<void> {
    this.saved.set(false);
    const tenant = this.tenant();
    await this.page.change(async () => {
      const r = await fn();
      if (tenant !== this.tenant()) return;
      this.show(r);
      this.saved.set(true);
    }, DOMAIN_ERRORS);
  }

  private show(r: TenantRecord): void {
    this.record.set(r);
    this.status.set(r.status);
    this.plan.set(r.plan);
    this.name.set(r.name);
    this.exportUntil.set(r.export_until ?? '');
  }
}
