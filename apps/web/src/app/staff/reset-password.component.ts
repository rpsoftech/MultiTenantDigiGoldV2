import { Component, inject, signal } from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { isBrowser } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

/** The shortest password the server accepts. */
const MIN_LENGTH = 10;

/** Where the emailed link lands. The token is after the `#`, which browsers never send to a server. */
@Component({
  selector: 'app-reset-password',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent],
  template: `
    <main class="cs">
      <h1>{{ 'reset.title' | t }}</h1>
      @if (done()) {
        <p role="status">{{ 'reset.done' | t }}</p>
        <p><a routerLink="/admin/login">{{ 'reset.signIn' | t }}</a></p>
      } @else {
        @if (token) {
          <form (submit)="$event.preventDefault(); save()" novalidate>
            <label for="rp-new">{{ 'password.new' | t }}</label>
            <input id="rp-new" type="password" autocomplete="new-password" [value]="next()"
              (input)="next.set($any($event.target).value)" />
            <label for="rp-again">{{ 'password.again' | t }}</label>
            <input id="rp-again" type="password" autocomplete="new-password" [value]="again()"
              (input)="again.set($any($event.target).value)" />
            <app-error-banner [messageKey]="error()" />
            <button type="submit" [disabled]="busy()">{{ 'reset.save' | t }}</button>
          </form>
        } @else {
          <app-error-banner messageKey="error.invalidReset" />
        }
        <p><a routerLink="/admin/forgot">{{ 'reset.again' | t }}</a></p>
      }
    </main>
  `,
})
export class ResetPasswordComponent {
  readonly next = signal('');
  readonly again = signal('');
  readonly done = signal(false);
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  readonly token = new URLSearchParams(inject(ActivatedRoute).snapshot.fragment ?? '').get('token') ?? '';
  private readonly api = inject(StaffApi);
  private readonly auth = inject(StaffAuthService);
  private readonly router = inject(Router);

  constructor() {
    // Read once, then taken out of the address bar and the history.
    if (isBrowser() && this.token) history.replaceState(history.state, '', this.router.url.split('#')[0]);
  }

  async save(): Promise<void> {
    if (this.busy()) return;
    const problem =
      !this.next() || !this.again() ? 'error.requiredFields'
      : this.next().length < MIN_LENGTH ? 'error.weakPassword'
      : this.next() !== this.again() ? 'error.passwordMismatch'
      : null;
    this.error.set(problem);
    if (problem) return;
    this.busy.set(true);
    try {
      await this.api.resetPassword(this.token, this.next());
      // Whatever session this tab holds may be the one that was just ended.
      this.auth.clear();
      this.done.set(true);
    } catch (e) {
      const codes: Record<string, string> = { invalid_reset: 'error.invalidReset', weak_password: 'error.weakPassword' };
      this.error.set((e instanceof ApiError && codes[e.code]) || errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }
}
