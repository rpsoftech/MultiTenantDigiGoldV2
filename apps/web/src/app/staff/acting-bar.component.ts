import { Component, computed, inject, signal } from '@angular/core';
import { ApiError, errorKey } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ActingSession } from './acting.service';
import { StaffApi } from './staff-api';

/** On every screen of a page that acts for a shop: which shop, how long is left, and the way out. */
@Component({
  selector: 'app-acting-bar',
  imports: [TranslatePipe, ErrorBannerComponent],
  template: `
    @if (acting.phase() === 'acting') {
      <aside class="acting" [attr.aria-label]="'acting.banner' | t">
        <p>
          <strong>{{ 'acting.as' | t }}</strong> <span data-value class="shop">{{ acting.shop() }}</span> ·
          {{ 'acting.timeLeft' | t }} <time>{{ clock() }}</time>
        </p>
        <app-error-banner [messageKey]="error()" />
        <button type="button" class="end-acting" [disabled]="busy()" (click)="end()">{{ 'acting.end' | t }}</button>
      </aside>
    } @else if (acting.phase() === 'over') {
      <main class="cs">
        <h1>{{ 'acting.overTitle' | t }}</h1>
        <p role="alert">{{ (acting.over() === 'expired' ? 'acting.expired' : 'acting.ended') | t }}</p>
        <p>{{ 'acting.closeTab' | t }}</p>
      </main>
    }
  `,
  styles: `
    .acting { position: sticky; top: 0; z-index: 10; display: flex; flex-wrap: wrap; align-items: center; gap: 0.25rem 1rem;
      padding: 0.5rem 1rem; background: #fff3cd; color: #1f1f1f; border-bottom: 3px solid #8a5a00; }
    .acting p { margin: 0; overflow-wrap: anywhere; }
    .acting button { margin: 0 0 0 auto; padding: 0.4rem 1rem; font: inherit; cursor: pointer; }
  `,
})
export class ActingBarComponent {
  readonly acting = inject(ActingSession);
  readonly busy = signal(false);
  readonly error = signal<string | null>(null);
  readonly clock = computed(() => {
    const s = this.acting.secondsLeft();
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
  });
  private readonly api = inject(StaffApi);

  /** The server ends the session first. If it cannot be asked, the banner stays, so it can be tried again. */
  async end(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set(null);
    try {
      await this.api.call('POST', '/v1/auth/logout', {});
      this.acting.stop();
    } catch (e) {
      // A 401 means it was over already, and the call has stopped the page.
      if (!(e instanceof ApiError) || e.status !== 401) this.error.set(errorKey(e));
    } finally {
      this.busy.set(false);
    }
  }
}
