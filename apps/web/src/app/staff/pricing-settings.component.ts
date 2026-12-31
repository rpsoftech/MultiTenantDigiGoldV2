import { Component, inject, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { isBrowser } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { formFrom, PricingForm, valuesFrom } from './pricing-form';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';
import { Metal, PricingSettings } from './staff-types';
import { StaffNavComponent } from './staff-nav.component';

interface Card {
  metal: Metal;
  /** `updated_at` of what is stored, null when nothing is. */
  base: string | null;
  form: PricingForm;
  error: string | null;
  saved: boolean;
}

const METALS: Metal[] = ['gold', 'silver'];

const card = (metal: Metal, s: PricingSettings | undefined): Card => ({
  metal, base: s?.updated_at ?? null, form: formFrom(s), error: null, saved: false,
});

/** The shop owner's pricing, one form per metal. The server checks and audits every save. */
@Component({
  selector: 'app-pricing-settings',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'pricing.title' | t }}</h1>
      <app-error-banner [messageKey]="error()" />
      @for (c of cards(); track c.metal) {
        <section [attr.data-metal]="c.metal">
          <h2>{{ 'metal.' + c.metal | t }}</h2>
          @if (c.base === null) {
            <p class="unset">{{ 'pricing.notSet' | t }}</p>
          }
          <form (submit)="$event.preventDefault(); save(c.metal)" novalidate>
            <label [for]="c.metal + '-mode'">{{ 'pricing.mode' | t }}</label>
            <select [id]="c.metal + '-mode'" (change)="edit(c.metal, { mode: $any($event.target).value })">
              @for (m of modes; track m) {
                <option [value]="m" [selected]="m === c.form.mode">{{ 'pricing.mode.' + m | t }}</option>
              }
            </select>
            @if (c.form.mode === 'fixed') {
              <label [for]="c.metal + '-rate'">{{ 'pricing.fixedRate' | t }}</label>
              <input [id]="c.metal + '-rate'" inputmode="decimal" [value]="c.form.fixedRate"
                (input)="edit(c.metal, { fixedRate: $any($event.target).value })" />
            } @else {
              <label [for]="c.metal + '-margin-type'">{{ 'pricing.marginType' | t }}</label>
              <select [id]="c.metal + '-margin-type'" (change)="edit(c.metal, { marginType: $any($event.target).value })">
                @for (m of marginTypes; track m) {
                  <option [value]="m" [selected]="m === c.form.marginType">{{ 'pricing.margin.' + m | t }}</option>
                }
              </select>
              @if (c.form.marginType !== 'none') {
                <label [for]="c.metal + '-margin'">
                  {{ (c.form.marginType === 'percent' ? 'pricing.marginPercent' : 'pricing.marginRupees') | t }}
                </label>
                <input [id]="c.metal + '-margin'" inputmode="decimal" [value]="c.form.margin"
                  (input)="edit(c.metal, { margin: $any($event.target).value })" />
              }
              <label class="check">
                <input type="checkbox" [id]="c.metal + '-weekend'" [checked]="c.form.weekend"
                  (change)="edit(c.metal, { weekend: $any($event.target).checked })" />
                {{ 'pricing.weekend' | t }}
              </label>
            }
            <label class="check">
              <input type="checkbox" [id]="c.metal + '-gst'" [checked]="c.form.gst"
                (change)="edit(c.metal, { gst: $any($event.target).checked })" />
              {{ 'pricing.gst' | t }}
            </label>
            @if (c.form.gst) {
              <label [for]="c.metal + '-gst-percent'">{{ 'pricing.gstPercent' | t }}</label>
              <input [id]="c.metal + '-gst-percent'" inputmode="decimal" [value]="c.form.gstPercent"
                (input)="edit(c.metal, { gstPercent: $any($event.target).value })" />
            }
            <app-error-banner [messageKey]="c.error" />
            @if (c.saved) {
              <p role="status">{{ 'pricing.saved' | t }}</p>
            }
            <button type="submit" [disabled]="busy()">{{ 'pricing.save' | t }}</button>
          </form>
        </section>
      }
      @if (signedIn()) {
        <p><a routerLink="/admin/password">{{ 'password.title' | t }}</a></p>
        <p><button type="button" class="signout" (click)="signOut()">{{ 'staff.signOut' | t }}</button></p>
      }
    </main>
  `,
  styles: `.check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class PricingSettingsComponent {
  readonly modes = ['dynamic', 'fixed'] as const;
  readonly marginTypes = ['none', 'fixed_amount', 'percent'] as const;
  readonly cards = signal<Card[]>([]);
  readonly error = signal<string | null>(null);
  readonly busy = signal(false);
  private readonly auth = inject(StaffAuthService);
  private readonly api = inject(StaffApi);
  private readonly router = inject(Router);
  readonly signedIn = this.auth.signedIn;

  constructor() {
    if (!isBrowser()) return;
    if (!this.auth.signedIn()) void this.toLogin();
    else void this.load();
  }

  edit(metal: Metal, change: Partial<PricingForm>): void {
    this.patch(metal, (c) => ({ ...c, form: { ...c.form, ...change }, saved: false }));
  }

  async save(metal: Metal): Promise<void> {
    const c = this.cards().find((x) => x.metal === metal);
    if (!c || this.busy()) return;
    const values = valuesFrom(c.form);
    if (typeof values === 'string') return this.patch(metal, (x) => ({ ...x, error: values, saved: false }));
    this.busy.set(true);
    this.patch(metal, (x) => ({ ...x, error: null, saved: false }));
    try {
      const s = await this.api.savePricing(metal, c.base, values);
      this.patch(metal, () => ({ ...card(metal, s), saved: true }));
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) await this.toLogin();
      else if (e instanceof ApiError && e.code === 'settings_changed') await this.reload(metal);
      else this.patch(metal, (x) => ({ ...x, error: errorKey(e) }));
    } finally {
      this.busy.set(false);
    }
  }

  async signOut(): Promise<void> {
    await this.api.logout();
    await this.router.navigateByUrl('/admin/login');
  }

  private async load(): Promise<void> {
    try {
      const items = await this.api.pricing();
      this.cards.set(METALS.map((m) => card(m, items.find((i) => i.metal === m))));
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) await this.toLogin();
      else this.error.set(errorKey(e));
    }
  }

  /** Someone else saved first: show what is stored now, so the next save starts from it. */
  private async reload(metal: Metal): Promise<void> {
    try {
      const items = await this.api.pricing();
      this.patch(metal, () => ({ ...card(metal, items.find((i) => i.metal === metal)), error: 'error.settingsChanged' }));
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) await this.toLogin();
      else this.patch(metal, (x) => ({ ...x, error: errorKey(e) }));
    }
  }

  private patch(metal: Metal, change: (c: Card) => Card): void {
    this.cards.update((all) => all.map((c) => (c.metal === metal ? change(c) : c)));
  }

  private async toLogin(): Promise<void> {
    await this.router.navigate(['/admin/login'], { queryParams: { return: '/admin/pricing' } });
  }
}
