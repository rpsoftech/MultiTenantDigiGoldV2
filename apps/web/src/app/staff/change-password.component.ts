import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { StaffApi } from './staff-api';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

/** The shortest password the server accepts. It checks again: this only saves a round trip. */
const MIN_LENGTH = 10;
const KEYS = {
  wrong_password: 'error.wrongPassword',
  weak_password: 'error.weakPassword',
  same_password: 'error.samePassword',
  forbidden: 'error.generic',
};

/** A signed in staff member, of any role, replaces their own password. */
@Component({
  selector: 'app-change-password',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'password.title' | t }}</h1>
      <p>{{ 'password.intro' | t }}</p>
      <form (submit)="$event.preventDefault(); save()" novalidate>
        <label for="pw-current">{{ 'password.current' | t }}</label>
        <input id="pw-current" type="password" autocomplete="current-password" [value]="current()"
          (input)="type(current, $any($event.target).value)" />
        <label for="pw-new">{{ 'password.new' | t }}</label>
        <input id="pw-new" type="password" autocomplete="new-password" [value]="next()"
          (input)="type(next, $any($event.target).value)" />
        <label for="pw-again">{{ 'password.again' | t }}</label>
        <input id="pw-again" type="password" autocomplete="new-password" [value]="again()"
          (input)="type(again, $any($event.target).value)" />
        <app-error-banner [messageKey]="page.error()" />
        @if (saved()) {
          <p role="status">{{ 'password.saved' | t }}</p>
        }
        <button type="submit" [disabled]="page.busy()">{{ 'password.save' | t }}</button>
      </form>
    </main>
  `,
})
export class ChangePasswordComponent {
  readonly current = signal('');
  readonly next = signal('');
  readonly again = signal('');
  readonly saved = signal(false);
  private readonly api = inject(StaffApi);
  readonly page = staffPage('/admin/password');

  constructor() {
    this.page.open();
  }

  type(field: { set(v: string): void }, value: string): void {
    field.set(value);
    this.saved.set(false);
  }

  async save(): Promise<void> {
    if (this.page.busy()) return;
    this.saved.set(false);
    const problem = this.check();
    this.page.error.set(problem);
    if (problem) return;
    await this.page.change(async () => {
      await this.api.changePassword(this.current(), this.next());
      this.current.set('');
      this.next.set('');
      this.again.set('');
      this.saved.set(true);
    }, KEYS);
  }

  private check(): string | null {
    if (!this.current() || !this.next() || !this.again()) return 'error.requiredFields';
    if (this.next().length < MIN_LENGTH) return 'error.weakPassword';
    if (this.next() !== this.again()) return 'error.passwordMismatch';
    return null;
  }
}
