import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { InvoicesApi } from './invoices-api';
import { InvoiceSettings } from './invoices-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const EMPTY: InvoiceSettings = { legal_name: '', gstin: '', state_code: '', address: '', invoice_prefix: '' };

/** The seller's details printed on every invoice. The server checks them. */
@Component({
  selector: 'app-invoice-settings',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'invoiceSettings.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (form(); as f) {
        @if (unset()) {
          <p class="unset">{{ 'invoiceSettings.notSet' | t }}</p>
        }
        <form (submit)="$event.preventDefault(); save()" novalidate>
          @for (field of fields; track field) {
            <label [for]="'inv-' + field">{{ 'invoiceSettings.field.' + field | t }}</label>
            <input [id]="'inv-' + field" autocomplete="off" [value]="f[field]" (input)="edit(field, $any($event.target).value)" />
          }
          @if (saved()) {
            <p role="status">{{ 'invoiceSettings.saved' | t }}</p>
          }
          <button type="submit" [disabled]="page.busy()">{{ 'invoiceSettings.save' | t }}</button>
        </form>
      }
    </main>
  `,
})
export class InvoiceSettingsComponent {
  readonly fields = ['legal_name', 'gstin', 'state_code', 'address', 'invoice_prefix'] as const;
  readonly form = signal<InvoiceSettings | null>(null);
  readonly unset = signal(false);
  readonly saved = signal(false);
  private readonly api = inject(InvoicesApi);
  readonly page = staffPage('/admin/invoice-settings');

  constructor() {
    if (this.page.open()) void this.load();
  }

  edit(field: (typeof this.fields)[number], value: string): void {
    this.form.update((f) => f && { ...f, [field]: value });
    this.saved.set(false);
  }

  async save(): Promise<void> {
    const f = this.form();
    if (!f) return;
    await this.page.change(async () => {
      this.saved.set(false);
      const body = Object.fromEntries(this.fields.map((k) => [k, f[k].trim()])) as unknown as InvoiceSettings;
      this.form.set(await this.api.saveSettings(body));
      this.unset.set(false);
      this.saved.set(true);
    }, { bad_request: 'invoiceSettings.error.refused' });
  }

  private load(): Promise<void> {
    return this.page.attempt(async () => {
      try {
        this.form.set(await this.api.settings());
      } catch (e) {
        // A shop that never saved has no details to read.
        if (!(e instanceof ApiError && e.status === 404)) throw e;
        this.form.set(EMPTY);
        this.unset.set(true);
      }
    });
  }
}
