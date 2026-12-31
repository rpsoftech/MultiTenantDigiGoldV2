import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShownOnceComponent } from '../staff/shown-once.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { ReverifyComponent } from './reverify.component';
import { PlatformAccount, PlatformMe, PlatformRole } from './types';

const KEYS = {
  email_taken: 'error.platformEmailTaken',
  shop_account: 'error.platformShopEmail',
  weak_password: 'error.platformWeakPassword',
  own_account: 'error.platformOwnAccount',
};

/** Who is signed in, and the platform accounts (god users). */
@Component({
  selector: 'app-platform-admins',
  imports: [TranslatePipe, ErrorBannerComponent, PlatformNavComponent, ReverifyComponent, ShownOnceComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <h1>{{ 'platform.admins.title' | t }}</h1>
      @if (me(); as m) {
        <p class="me"><span data-value>{{ m.email }}</span> — {{ 'platform.role.' + m.role | t }}</p>
      }
      <app-reverify />
      <app-error-banner [messageKey]="page.error()" />
      @if (temporary(); as t) {
        <p>{{ 'platform.admins.temporaryFor' | t }} <span data-value>{{ t.email }}</span></p>
        <app-shown-once titleKey="platform.admins.temporary" [value]="t.password" (stored)="temporary.set(null)" />
      }
      @if (accounts(); as list) {
        <table class="cs-table">
          @for (a of list; track a.uuid) {
            <tr [attr.data-row]="a.uuid">
              <td data-value>{{ a.email }}</td>
              <td>{{ 'platform.role.' + a.role | t }}</td>
              <td>{{ (a.two_factor ? 'platform.admins.twoFactor' : 'platform.admins.noTwoFactor') | t }}</td>
              <td>
                <button type="button" class="toggle" [disabled]="page.busy()" (click)="toggle(a)">
                  {{ (a.active ? 'platform.admins.deactivate' : 'platform.admins.activate') | t }}
                </button>
                @if (a.uuid !== me()?.uuid) {
                  @if (resetting() === a.uuid) {
                    <p>{{ 'platform.admins.resetHelp' | t }}</p>
                    <button type="button" class="confirm-reset" [disabled]="page.busy()" (click)="reset(a)">
                      {{ 'platform.admins.confirmReset' | t }}
                    </button>
                  } @else {
                    <button type="button" class="reset" [disabled]="page.busy()" (click)="resetting.set(a.uuid)">
                      {{ 'platform.admins.reset' | t }}
                    </button>
                  }
                }
              </td>
            </tr>
          }
        </table>
        @if (next()) {
          <button type="button" class="more" [disabled]="page.busy()" (click)="more()">{{ 'platform.more' | t }}</button>
        }
        <form class="new-admin" (submit)="$event.preventDefault(); create()" novalidate>
          <h2>{{ 'platform.admins.create' | t }}</h2>
          <label for="ad-email">{{ 'staff.email' | t }}</label>
          <input id="ad-email" type="email" autocomplete="off" [value]="email()" (input)="email.set($any($event.target).value)" />
          <label for="ad-password">{{ 'staff.password' | t }}</label>
          <input id="ad-password" type="password" autocomplete="new-password" [value]="password()"
            (input)="password.set($any($event.target).value)" />
          <label for="ad-role">{{ 'platform.admins.role' | t }}</label>
          <select id="ad-role" (change)="role.set($any($event.target).value)">
            @for (r of roles; track r) {
              <option [value]="r" [selected]="role() === r">{{ 'platform.role.' + r | t }}</option>
            }
          </select>
          <button type="submit" [disabled]="page.busy()">{{ 'platform.admins.create' | t }}</button>
        </form>
      }
    </main>
  `,
  styles: `main.cs { max-width: 48rem; } td, th { overflow-wrap: anywhere; } td button { margin-top: 0; padding: 0.4rem; }`,
})
export class AdminsComponent {
  readonly roles: PlatformRole[] = ['support', 'god'];
  readonly me = signal<PlatformMe | null>(null);
  readonly accounts = signal<PlatformAccount[] | null>(null);
  readonly next = signal('');
  readonly email = signal('');
  readonly password = signal('');
  readonly role = signal<PlatformRole>('support');
  /** The account whose password reset waits for a second click. */
  readonly resetting = signal<string | null>(null);
  /** Held until the user says it is saved, then gone: the server never sends it again. */
  readonly temporary = signal<{ email: string; password: string } | null>(null);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  constructor() {
    if (this.page.open()) void this.start();
  }

  /** A support user sees who they are, and the refusal of the list. */
  private async start(): Promise<void> {
    await this.page.attempt(async () => {
      this.me.set(await this.api.me());
      await this.load();
    });
  }

  async more(): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.admins(this.next());
      this.accounts.update((l) => [...(l ?? []), ...r.items]);
      this.next.set(r.next ?? '');
    });
  }

  async create(): Promise<void> {
    const email = this.email().trim();
    const password = this.password();
    if (!email || !password) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      await this.api.createAdmin(email, this.role(), password).finally(() => this.password.set(''));
      this.email.set('');
      await this.load();
    }, KEYS);
  }

  async toggle(a: PlatformAccount): Promise<void> {
    await this.page.change(async () => {
      await this.api.setAdminActive(a.uuid, !a.active);
      await this.load();
    }, KEYS);
  }

  async reset(a: PlatformAccount): Promise<void> {
    await this.page.change(async () => {
      const r = await this.api.resetPassword(a.uuid);
      this.temporary.set({ email: a.email, password: r.temporary_password });
      this.resetting.set(null);
    }, KEYS);
  }

  private async load(): Promise<void> {
    const r = await this.api.admins();
    this.accounts.set(r.items);
    this.next.set(r.next ?? '');
  }
}
