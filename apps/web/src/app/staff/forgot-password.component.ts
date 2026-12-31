import { Component, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { errorKey } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { StaffApi } from './staff-api';

/** Asks for a reset link. What it shows never says whether the account exists. */
@Component({
  selector: 'app-forgot-password',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent],
  template: `
    <main class="cs">
      <h1>{{ 'forgot.title' | t }}</h1>
      @if (sent()) {
        <p role="status">{{ 'forgot.sent' | t }}</p>
      } @else {
        <p>{{ 'forgot.intro' | t }}</p>
        <form (submit)="$event.preventDefault(); send()" novalidate>
          <label for="fp-email">{{ 'staff.email' | t }}</label>
          <input id="fp-email" type="email" autocomplete="username" [value]="email()"
            (input)="email.set($any($event.target).value)" />
          <app-error-banner [messageKey]="error()" />
          <button type="submit" [disabled]="busy()">{{ 'forgot.send' | t }}</button>
        </form>
      }
      <p><a routerLink="/admin/login">{{ 'reset.signIn' | t }}</a></p>
    </main>
  `,
})
export class ForgotPasswordComponent {
  readonly email = signal('');
  readonly sent = signal(false);
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  private readonly api = inject(StaffApi);

  async send(): Promise<void> {
    if (this.busy()) return;
    const email = this.email().trim();
    this.error.set(email ? null : 'error.emailRequired');
    if (!email) return;
    this.busy.set(true);
    try {
      await this.api.requestPasswordReset(email);
      this.sent.set(true);
    } catch (e) {
      this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }
}
