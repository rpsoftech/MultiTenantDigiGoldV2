import { Component, inject, signal } from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';
import { ApiClient } from '../api/api-client';
import { errorKey } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';

@Component({
  selector: 'app-login',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    <main class="cs">
      <h1>{{ 'login.title' | t }}</h1>
      @if (!sent()) {
        <form (submit)="$event.preventDefault(); sendCode()" novalidate>
          <label for="lg-phone">{{ 'login.phone' | t }}</label>
          <input id="lg-phone" type="tel" inputmode="numeric" autocomplete="tel-national" [value]="phone()"
            (input)="phone.set($any($event.target).value)" />
          <app-error-banner [messageKey]="error()" />
          <button type="submit" [disabled]="busy()">{{ 'login.sendCode' | t }}</button>
        </form>
      } @else {
        <p role="status">{{ 'login.codeSent' | t }}</p>
        <form (submit)="$event.preventDefault(); verify()" novalidate>
          <label for="lg-otp">{{ 'login.code' | t }}</label>
          <input id="lg-otp" inputmode="numeric" autocomplete="one-time-code" maxlength="6" [value]="otp()"
            (input)="otp.set($any($event.target).value)" />
          <app-error-banner [messageKey]="error()" />
          <button type="submit" [disabled]="busy()">{{ 'login.verify' | t }}</button>
        </form>
      }
    </main>
  `,
})
export class LoginComponent {
  readonly phone = signal('');
  readonly otp = signal('');
  readonly sent = signal(false);
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);

  async sendCode(): Promise<void> {
    await this.run(async () => {
      await this.api.requestOtp(this.phone());
      this.sent.set(true);
    });
  }

  async verify(): Promise<void> {
    await this.run(async () => {
      await this.api.verifyOtp(this.phone(), this.otp());
      const back = this.route.snapshot.queryParamMap.get('return');
      // Only site paths: never follow a return target that leaves this site.
      await this.router.navigateByUrl(back && /^\/[^/\\]/.test(back) ? back : '/vault');
    });
  }

  private async run(fn: () => Promise<void>): Promise<void> {
    if (this.busy()) return;
    this.error.set(null);
    this.busy.set(true);
    try {
      await fn();
    } catch (e) {
      this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }
}
