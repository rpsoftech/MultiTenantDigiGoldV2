import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { CustomerExtraApi } from './customer-extra-api';
import { CustomerLinksComponent } from './customer-links.component';
import { customerScreen } from './customer-screen';
import { CustomerProfile } from './types';

const KEYS = { bad_request: 'error.invalidProfile', bad_body: 'error.invalidProfile', name_locked: 'error.nameLocked' };

const FIELDS: { name: keyof CustomerProfile; type: string; max: number; autocomplete: string }[] = [
  { name: 'first_name', type: 'text', max: 100, autocomplete: 'given-name' },
  { name: 'last_name', type: 'text', max: 100, autocomplete: 'family-name' },
  { name: 'address', type: 'text', max: 500, autocomplete: 'street-address' },
  { name: 'email', type: 'email', max: 254, autocomplete: 'email' },
];

/** The customer's name, address and email. Invoices issued from then on name the buyer with them. */
@Component({
  selector: 'app-profile',
  imports: [TranslatePipe, ErrorBannerComponent, CustomerLinksComponent],
  template: `
    <main class="cs">
      <app-customer-links />
      <h1>{{ 'profile.title' | t }}</h1>
      <p>{{ 'profile.why' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (profile(); as p) {
        <form (submit)="$event.preventDefault(); save()" novalidate>
          @for (f of fields; track f.name) {
            <label [for]="'profile-' + f.name">{{ 'profile.' + f.name | t }}</label>
            <input [id]="'profile-' + f.name" [name]="f.name" [type]="f.type" [maxLength]="f.max" [autocomplete]="f.autocomplete"
              [value]="p[f.name]" (input)="set(f.name, $any($event.target).value)" />
          }
          <button type="submit" [disabled]="page.busy()">{{ 'profile.save' | t }}</button>
        </form>
        @if (saved()) {
          <p role="status">{{ 'profile.saved' | t }}</p>
        }
      }
    </main>
  `,
})
export class ProfileComponent {
  readonly fields = FIELDS;
  /** Null until the server answered, so an empty form can never overwrite what is stored. */
  readonly profile = signal<CustomerProfile | null>(null);
  readonly saved = signal(false);
  readonly page = customerScreen('/profile');
  private readonly api = inject(CustomerExtraApi);

  constructor() {
    if (this.page.open()) void this.page.attempt(async () => this.profile.set(await this.api.profile()), KEYS);
  }

  set(name: keyof CustomerProfile, value: string): void {
    this.saved.set(false);
    this.profile.update((p) => p && { ...p, [name]: value });
  }

  async save(): Promise<void> {
    const profile = this.profile();
    if (!profile) return;
    this.saved.set(false);
    if (!profile.first_name.trim()) return this.page.error.set('error.nameNeeded');
    await this.page.change(async () => {
      try {
        this.profile.set(await this.api.saveProfile(profile));
        this.saved.set(true);
      } catch (e) {
        // The verified names are put back, so that the next save carries the other changes.
        if (e instanceof ApiError && e.code === 'name_locked') {
          try {
            const { first_name, last_name } = await this.api.profile();
            this.profile.set({ ...profile, first_name, last_name });
          } catch {
            /* the customer is still told why the save was refused */
          }
        }
        throw e;
      }
    }, KEYS);
  }
}
