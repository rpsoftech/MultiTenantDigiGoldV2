import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { platformPage } from './platform-page';

/** The authenticator code again, needed for impersonation and for changes to platform accounts. */
@Component({
  selector: 'app-reverify',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent],
  template: `
    <form class="reverify" (submit)="$event.preventDefault(); verify()" novalidate>
      <h3>{{ 'platform.reverify.title' | t }}</h3>
      <p>{{ 'platform.reverify.help' | t }}</p>
      <label for="rv-code">{{ 'staff.code' | t }}</label>
      <input id="rv-code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" [value]="code()"
        (input)="code.set($any($event.target).value)" />
      <app-error-banner [messageKey]="page.error()" />
      @if (until(); as u) {
        <p role="status">{{ 'platform.reverify.until' | t }} <time>{{ u | date: 'HH:mm' : '+0530' }}</time></p>
      }
      <button type="submit" [disabled]="page.busy()">{{ 'platform.reverify.submit' | t }}</button>
    </form>
  `,
})
export class ReverifyComponent {
  readonly code = signal('');
  readonly until = signal<string | null>(null);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  async verify(): Promise<void> {
    const code = this.code().trim();
    if (!code) return this.page.error.set('error.requiredFields');
    this.until.set(null);
    await this.page.change(async () => {
      this.until.set((await this.api.reverify(code)).reverified_until);
    });
    this.code.set('');
  }
}
