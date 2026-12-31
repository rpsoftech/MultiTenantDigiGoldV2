import { Component, inject, signal } from '@angular/core';
import { DomSanitizer, SafeUrl } from '@angular/platform-browser';
import { Router } from '@angular/router';
import { ApiError, errorKey } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { Enrollment } from '../staff/staff-types';
import { PlatformApi } from './platform-api';

type Step = 'password' | 'code' | 'setup' | 'recovery';

/** Platform sign in: password, then the authenticator code. A first sign in sets the second step up. */
@Component({
  selector: 'app-platform-login',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    <main class="cs">
      <h1>{{ 'platform.signInTitle' | t }}</h1>
      @switch (step()) {
        @case ('password') {
          <form (submit)="$event.preventDefault(); signIn()" novalidate>
            <label for="pf-email">{{ 'staff.email' | t }}</label>
            <input id="pf-email" type="email" autocomplete="username" [value]="email()"
              (input)="email.set($any($event.target).value)" />
            <label for="pf-password">{{ 'staff.password' | t }}</label>
            <input id="pf-password" type="password" autocomplete="current-password" [value]="password()"
              (input)="password.set($any($event.target).value)" />
            <app-error-banner [messageKey]="error()" />
            <button type="submit" [disabled]="busy()">{{ 'staff.signIn' | t }}</button>
          </form>
        }
        @case ('code') {
          <form (submit)="$event.preventDefault(); verify()" novalidate>
            <label for="pf-code">{{ (recovery() ? 'staff.recoveryCode' : 'staff.code') | t }}</label>
            <input id="pf-code" autocomplete="one-time-code" [value]="code()" (input)="code.set($any($event.target).value)" />
            <app-error-banner [messageKey]="error()" />
            <button type="submit" [disabled]="busy()">{{ 'staff.signIn' | t }}</button>
            <button type="button" class="secondary swap" [disabled]="busy()" (click)="swapCode()">
              {{ (recovery() ? 'staff.useApp' : 'staff.useRecovery') | t }}
            </button>
          </form>
        }
        @case ('setup') {
          <h2>{{ 'staff.setupTitle' | t }}</h2>
          <p>{{ 'staff.setupHelp' | t }}</p>
          @if (enrollment(); as e) {
            <p><a [href]="appLink()">{{ 'staff.openApp' | t }}</a></p>
            <p>{{ 'staff.secretKey' | t }}: <code data-value>{{ e.secret }}</code></p>
          }
          <form (submit)="$event.preventDefault(); confirm()" novalidate>
            <label for="pf-code">{{ 'staff.code' | t }}</label>
            <input id="pf-code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" [value]="code()"
              (input)="code.set($any($event.target).value)" />
            <app-error-banner [messageKey]="error()" />
            <button type="submit" [disabled]="busy() || !enrollment()">{{ 'staff.signIn' | t }}</button>
            <button type="button" class="secondary again" [disabled]="busy()" (click)="startAgain()">{{ 'staff.startAgain' | t }}</button>
          </form>
        }
        @case ('recovery') {
          <h2>{{ 'staff.recoveryTitle' | t }}</h2>
          <p>{{ 'staff.recoveryHelp' | t }}</p>
          <ul>
            @for (c of recoveryCodes(); track c) {
              <li><code data-value>{{ c }}</code></li>
            }
          </ul>
          <button type="button" class="done" (click)="done()">{{ 'staff.recoverySaved' | t }}</button>
        }
      }
    </main>
  `,
})
export class PlatformLoginComponent {
  readonly step = signal<Step>('password');
  readonly email = signal('');
  readonly password = signal('');
  readonly code = signal('');
  readonly recovery = signal(false);
  readonly enrollment = signal<Enrollment | null>(null);
  readonly appLink = signal<SafeUrl>('');
  readonly recoveryCodes = signal<string[]>([]);
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  private mfaToken = '';
  private readonly api = inject(PlatformApi);
  private readonly router = inject(Router);
  private readonly sanitizer = inject(DomSanitizer);

  async signIn(): Promise<void> {
    await this.run(async () => {
      const { mfa } = await this.api.login(this.email().trim(), this.password()).finally(() => this.password.set(''));
      this.mfaToken = mfa.token;
      this.code.set('');
      if (mfa.status === 'required') return this.step.set('code');
      const e = await this.api.setupSecondStep(this.mfaToken);
      this.enrollment.set(e);
      // Angular drops unknown URL schemes. This one is an authenticator link, and only that is let through.
      this.appLink.set(e.otpauth_uri.startsWith('otpauth://') ? this.sanitizer.bypassSecurityTrustUrl(e.otpauth_uri) : '');
      this.step.set('setup');
    });
  }

  async verify(): Promise<void> {
    await this.run(async () => {
      await this.api.verifyCode(this.mfaToken, this.code().trim(), this.recovery()).finally(() => this.code.set(''));
      await this.done();
    });
  }

  async confirm(): Promise<void> {
    await this.run(async () => {
      const codes = await this.api.confirmSecondStep(this.mfaToken, this.code().trim()).finally(() => this.code.set(''));
      this.recoveryCodes.set(codes);
      this.enrollment.set(null);
      this.appLink.set('');
      this.step.set('recovery');
    });
  }

  swapCode(): void {
    this.recovery.set(!this.recovery());
    this.code.set('');
    this.error.set(null);
  }

  startAgain(): void {
    this.mfaToken = '';
    this.code.set('');
    this.recovery.set(false);
    this.enrollment.set(null);
    this.appLink.set('');
    this.error.set(null);
    this.step.set('password');
  }

  async done(): Promise<void> {
    this.recoveryCodes.set([]);
    await this.router.navigate(['/platform']);
  }

  private async run(fn: () => Promise<void>): Promise<void> {
    if (this.busy()) return;
    this.error.set(null);
    this.busy.set(true);
    try {
      await fn();
    } catch (e) {
      // The second step token is spent or expired: only the password gets a new one.
      if (e instanceof ApiError && e.code === 'unauthorized') {
        this.startAgain();
        this.error.set('error.signInAgain');
      } else {
        this.error.set(errorKey(e));
      }
    } finally {
      this.busy.set(false);
    }
  }
}
