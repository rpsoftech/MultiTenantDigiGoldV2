import { DatePipe } from '@angular/common';
import { Component, inject, input, OnInit, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShownOnceComponent } from '../staff/shown-once.component';
import { PlatformApi } from './platform-api';
import { PlatformAuthService } from './platform-auth.service';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { ReverifyComponent } from './reverify.component';
import { Plan, TenantRecord, TenantStatus } from './types';

/** One tenant: status, plan, messaging default and impersonation of its owner. */
@Component({
  selector: 'app-platform-tenant',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent, PlatformNavComponent, ReverifyComponent, ShownOnceComponent],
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

        <h2>{{ 'platform.impersonate.title' | t }}</h2>
        <p>{{ 'platform.impersonate.help' | t }}</p>
        <app-reverify />
        @if (auth.grant(); as g) {
          <div class="grant">
            <p>{{ (g.tenant === r.uuid ? 'platform.impersonate.running' : 'platform.impersonate.runningOther') | t }}
              <time>{{ g.access_expires_at | date: 'HH:mm' : '+0530' }}</time></p>
            @if (!hidden()) {
              <app-shown-once titleKey="platform.impersonate.token" [value]="g.access_token" (stored)="hidden.set(true)" />
            }
            <button type="button" class="end" [disabled]="page.busy()" (click)="end()">{{ 'platform.impersonate.end' | t }}</button>
          </div>
        } @else {
          <form class="impersonate" (submit)="$event.preventDefault(); start()" novalidate>
            <label for="tn-reason">{{ 'platform.impersonate.reason' | t }}</label>
            <input id="tn-reason" maxlength="500" autocomplete="off" [value]="reason()" (input)="reason.set($any($event.target).value)" />
            <button type="submit" [disabled]="page.busy()">{{ 'platform.impersonate.start' | t }}</button>
          </form>
        }
      }
    </main>
  `,
})
export class TenantComponent implements OnInit {
  /** From the route. */
  readonly tenant = input.required<string>();
  readonly statuses: TenantStatus[] = ['active', 'suspended', 'lapsed'];
  readonly plans: Plan[] = ['subscription', 'per_transaction'];
  readonly record = signal<TenantRecord | null>(null);
  readonly status = signal<TenantStatus>('active');
  readonly exportUntil = signal('');
  readonly plan = signal<Plan>('subscription');
  readonly reason = signal('');
  readonly saved = signal(false);
  readonly hidden = signal(false);
  readonly page = platformPage();
  readonly auth = inject(PlatformAuthService);
  private readonly api = inject(PlatformApi);

  ngOnInit(): void {
    if (this.page.open()) void this.page.attempt(async () => this.show(await this.api.tenant(this.tenant())));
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

  async start(): Promise<void> {
    const reason = this.reason().trim();
    if (!reason) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      const g = await this.api.impersonate(this.tenant(), reason);
      this.hidden.set(false);
      this.auth.grant.set({ ...g, tenant: this.tenant() });
      this.reason.set('');
    });
  }

  async end(): Promise<void> {
    const g = this.auth.grant();
    if (!g) return;
    await this.page.change(async () => {
      await this.api.endImpersonation(g.uuid);
      this.auth.grant.set(null);
    });
  }

  private async apply(fn: () => Promise<TenantRecord>): Promise<void> {
    this.saved.set(false);
    await this.page.change(async () => {
      this.show(await fn());
      this.saved.set(true);
    });
  }

  private show(r: TenantRecord): void {
    this.record.set(r);
    this.status.set(r.status);
    this.plan.set(r.plan);
    this.exportUntil.set(r.export_until ?? '');
  }
}
