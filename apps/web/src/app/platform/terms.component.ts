import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { ReverifyComponent } from './reverify.component';
import { TermsVersion } from './types';

const KEYS = { terms_exists: 'error.platformTermsExists' };

/** The terms customers accept before KYC (god users). A published version is final, so publishing asks twice. */
@Component({
  selector: 'app-platform-terms',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, PlatformNavComponent, ReverifyComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'platform.terms.title' | t }}</h1>
      <p>{{ 'platform.terms.help' | t }}</p>
      <app-reverify />
      <app-error-banner [messageKey]="page.error()" />
      @if (terms(); as list) {
        @if (list.length) {
          <table class="cs-table">
            <tr>
              <th>{{ 'platform.terms.version' | t }}</th>
              <th>{{ 'platform.terms.url' | t }}</th>
              <th>{{ 'platform.terms.published' | t }}</th>
            </tr>
            @for (x of list; track x.version; let first = $first) {
              <tr [attr.data-row]="x.version">
                <td>
                  <span data-value>{{ x.version }}</span>
                  @if (first) {
                    <strong>{{ 'platform.terms.current' | t }}</strong>
                  }
                </td>
                <td><a [href]="x.body_url" target="_blank" rel="noopener noreferrer" data-value>{{ x.body_url }}</a></td>
                <td data-value>{{ x.published_at | date: 'd MMM y, HH:mm' : '+0530' }}</td>
              </tr>
            }
          </table>
        } @else {
          <p>{{ 'platform.terms.none' | t }}</p>
        }
        <form class="new-terms" (submit)="$event.preventDefault(); review()" novalidate>
          <h2>{{ 'platform.terms.publish' | t }}</h2>
          <label for="tm-version">{{ 'platform.terms.version' | t }}</label>
          <input id="tm-version" autocomplete="off" spellcheck="false" maxlength="50" [value]="version()"
            (input)="edit(version, $any($event.target).value)" />
          <label for="tm-url">{{ 'platform.terms.url' | t }}</label>
          <input id="tm-url" type="url" autocomplete="off" spellcheck="false" maxlength="500" [value]="url()"
            (input)="edit(url, $any($event.target).value)" />
          @if (saved()) {
            <p role="status">{{ 'platform.saved' | t }}</p>
          }
          @if (confirming()) {
            <div class="confirm" role="group" aria-labelledby="tm-confirm">
              <p id="tm-confirm">{{ 'platform.terms.confirm' | t }}</p>
              <p data-value>{{ version().trim() }} — {{ url().trim() }}</p>
              <button type="button" class="yes" [disabled]="page.busy()" (click)="publish()">{{ 'platform.terms.confirmYes' | t }}</button>
              <button type="button" class="secondary no" [disabled]="page.busy()" (click)="confirming.set(false)">
                {{ 'platform.terms.confirmNo' | t }}
              </button>
            </div>
          } @else {
            <button type="submit">{{ 'platform.terms.publish' | t }}</button>
          }
        </form>
      }
    </main>
  `,
  styles: `main.cs { max-width: 48rem; } td, th, .confirm p { overflow-wrap: anywhere; }`,
})
export class TermsComponent {
  readonly terms = signal<TermsVersion[] | null>(null);
  readonly version = signal('');
  readonly url = signal('');
  readonly confirming = signal(false);
  readonly saved = signal(false);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load());
  }

  /** A changed value has to be confirmed again. */
  edit(field: typeof this.version, value: string): void {
    field.set(value);
    this.confirming.set(false);
    this.saved.set(false);
  }

  review(): void {
    this.saved.set(false);
    if (!this.version().trim() || !this.url().trim()) return this.page.error.set('error.requiredFields');
    this.page.error.set(null);
    this.confirming.set(true);
  }

  async publish(): Promise<void> {
    await this.page.change(async () => {
      await this.api.publishTerms(this.version().trim(), this.url().trim()).finally(() => this.confirming.set(false));
      this.version.set('');
      this.url.set('');
      this.saved.set(true);
      await this.load();
    }, KEYS);
  }

  private async load(): Promise<void> {
    this.terms.set((await this.api.terms()).items);
  }
}
