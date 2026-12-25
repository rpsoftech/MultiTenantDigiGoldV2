import { DatePipe } from '@angular/common';
import { Component, ElementRef, inject, signal, viewChild } from '@angular/core';
import { ApiError } from '../api/api-error';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomerExtraApi } from './customer-extra-api';
import { CustomerLinksComponent } from './customer-links.component';
import { customerScreen } from './customer-screen';
import { KycStatus, KycTerms } from './types';

const KEYS = {
  bad_request: 'error.invalidPan',
  already_verified: 'error.alreadyVerified',
  in_progress: 'error.kycInProgress',
  idempotency_key_reused: 'error.kycSubmitAgain',
  no_terms: 'error.noTerms',
  profile_incomplete: 'error.nameBeforeKyc',
  too_many_attempts: 'error.kycTooMany',
  unavailable: 'error.kycUnavailable',
};

// The server has no KYC routes until a provider is configured: they answer with a bare 404.
const bare404 = (e: unknown): never => {
  throw e instanceof ApiError && e.status === 404 && e.code === 'http_error' ? new ApiError(404, 'unavailable') : e;
};

/**
 * KYC by PAN. The full PAN lives only in the input until it is sent: the box is emptied before the request leaves,
 * and only the server's masked value is ever shown.
 */
@Component({
  selector: 'app-kyc',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, CustomerLinksComponent],
  template: `
    <main class="cs">
      <app-customer-links />
      <h1>{{ 'kyc.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (status(); as s) {
        <p class="tier">{{ 'kyc.tier.' + s.tier | t }}</p>
        @if (s.pan_masked) {
          <p>{{ 'kyc.pan' | t }}: <code data-value>{{ s.pan_masked }}</code></p>
        }
        @if (s.aadhaar_last4) {
          <p>{{ 'kyc.aadhaarLast4' | t }}: <code data-value>{{ s.aadhaar_last4 }}</code></p>
        }
        @if (s.latest; as a) {
          <p class="latest">
            {{ 'kyc.latest' | t }}: {{ 'kyc.status.' + a.status | t }} · <code data-value>{{ a.pan_masked }}</code> ·
            <time>{{ a.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
            @if (a.failure_code) {
              · <code data-value>{{ a.failure_code }}</code>
            }
          </p>
          @if (s.tier !== 'full' && a.failure_code === 'name_mismatch') {
            <p class="mismatch" role="status">{{ 'kyc.nameMismatch' | t }}</p>
          }
          <button type="button" class="check" [disabled]="page.busy()" (click)="check(a.uuid)">{{ 'kyc.check' | t }}</button>
        }
        @if (s.tier !== 'full') {
          @if (terms(); as tm) {
            <form (submit)="$event.preventDefault(); submit()" novalidate autocomplete="off">
              <label for="kyc-pan">{{ 'kyc.pan' | t }}</label>
              <input #panBox id="kyc-pan" maxlength="10" autocomplete="off" autocapitalize="characters" spellcheck="false"
                [value]="pan()" (input)="pan.set($any($event.target).value)" />
              <p><a [href]="tm.body_url" target="_blank" rel="noopener">{{ 'kyc.terms' | t }}</a> <span data-value>{{ tm.version }}</span></p>
              <label class="check-row">
                <input type="checkbox" id="kyc-consent" [checked]="consent()" (change)="consent.set($any($event.target).checked)" />
                {{ 'kyc.consent' | t }}
              </label>
              <button type="submit" [disabled]="page.busy()">{{ 'kyc.verify' | t }}</button>
            </form>
          }
        }
      }
    </main>
  `,
  styles: `.check-row input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class KycComponent {
  readonly status = signal<KycStatus | null>(null);
  readonly terms = signal<KycTerms | null>(null);
  readonly pan = signal('');
  readonly consent = signal(false);
  private readonly panBox = viewChild<ElementRef<HTMLInputElement>>('panBox');
  readonly page = customerScreen('/kyc');
  private readonly api = inject(CustomerExtraApi);
  private key = newKey();

  constructor() {
    if (this.page.open()) void this.load();
  }

  private async load(): Promise<void> {
    await this.page.attempt(async () => {
      this.status.set(await this.api.kyc().catch(bare404));
      if (this.status()!.tier !== 'full') this.terms.set(await this.api.kycTerms().catch(bare404));
    }, KEYS);
  }

  async submit(): Promise<void> {
    const terms = this.terms();
    if (this.page.busy() || !terms) return;
    const pan = this.pan().trim().toUpperCase();
    if (!/^[A-Z]{5}[0-9]{4}[A-Z]$/.test(pan)) return this.page.error.set('error.invalidPan');
    if (!this.consent()) return this.page.error.set('error.consentNeeded');
    this.pan.set('');
    // The box is wiped by hand too: the screen may not have been redrawn since the last key press.
    const box = this.panBox();
    if (box) box.nativeElement.value = '';
    const ok = await this.page.change(async () => {
      try {
        await this.api.verifyKyc(pan, terms.version, this.key).catch(bare404);
        this.key = newKey();
      } catch (e) {
        // With no answer the attempt may still exist, so the next try keeps the key. An answer ends it.
        if (e instanceof ApiError && e.status > 0 && e.status < 500) this.key = newKey();
        throw e;
      }
    }, KEYS);
    const failed = this.page.error();
    await this.load();
    if (!ok) this.page.error.set(failed);
  }

  async check(uuid: string): Promise<void> {
    await this.page.change(async () => {
      const latest = await this.api.kycAttempt(uuid).catch(bare404);
      const status = await this.api.kyc().catch(bare404);
      // A newer attempt may have been made since: the older one never replaces it.
      this.status.set(status.latest?.uuid === latest.uuid ? { ...status, latest } : status);
    }, KEYS);
  }
}
