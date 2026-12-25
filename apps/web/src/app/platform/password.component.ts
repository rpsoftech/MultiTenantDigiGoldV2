import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { ReverifyComponent } from './reverify.component';

/** The shortest password the server accepts. It checks again: this only saves a round trip. */
const MIN_LENGTH = 10;
const KEYS = {
  wrong_password: 'error.wrongPassword',
  weak_password: 'error.weakPassword',
  same_password: 'error.samePassword',
};

/** A platform user replaces their own password. After a reset it is the only thing they can do. */
@Component({
  selector: 'app-platform-password',
  imports: [TranslatePipe, ErrorBannerComponent, PlatformNavComponent, ReverifyComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'password.title' | t }}</h1>
      @if (forced()) {
        <p class="forced" role="alert">{{ 'platform.password.forced' | t }}</p>
      }
      <p>{{ 'platform.password.intro' | t }}</p>
      <app-reverify />
      <form class="new-password" (submit)="$event.preventDefault(); save()" novalidate>
        <label for="pp-current">{{ 'password.current' | t }}</label>
        <input id="pp-current" type="password" autocomplete="current-password" [value]="current()"
          (input)="type(current, $any($event.target).value)" />
        <label for="pp-new">{{ 'password.new' | t }}</label>
        <input id="pp-new" type="password" autocomplete="new-password" [value]="next()"
          (input)="type(next, $any($event.target).value)" />
        <label for="pp-again">{{ 'password.again' | t }}</label>
        <input id="pp-again" type="password" autocomplete="new-password" [value]="again()"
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
export class PlatformPasswordComponent {
  readonly current = signal('');
  readonly next = signal('');
  readonly again = signal('');
  readonly saved = signal(false);
  readonly forced = signal(false);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  constructor() {
    if (this.page.open()) {
      void this.page.attempt(async () => this.forced.set((await this.api.me()).password_change_required));
    }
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
      this.forced.set(false);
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
