import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { Role, StaffChange, StaffMember } from './shop-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = {
  invalid_email: 'shop.error.invalidEmail',
  invalid_role: 'shop.error.invalidStaff',
  bad_request: 'shop.error.invalidStaff',
  weak_password: 'shop.error.weakPassword',
  email_taken: 'shop.error.emailTaken',
  cannot_change_self: 'shop.error.ownAccount',
  not_enrolled: 'shop.error.notEnrolled',
  not_found: 'error.alreadyGone',
};

/** The shop's staff accounts. The server refuses a change to the caller's own account. */
@Component({
  selector: 'app-team',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'team.title' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (done(); as key) {
        <p class="done" role="status">{{ key | t }}</p>
      }
      <form class="add" (submit)="$event.preventDefault(); add()" novalidate>
        <h2>{{ 'team.add' | t }}</h2>
        <label for="new-email">{{ 'team.email' | t }}</label>
        <input id="new-email" type="email" autocomplete="off" [value]="email()" (input)="email.set($any($event.target).value)" />
        <label for="new-role">{{ 'team.role' | t }}</label>
        <select id="new-role" (change)="role.set($any($event.target).value)">
          @for (r of roles; track r) {
            <option [value]="r" [selected]="r === role()">{{ 'team.role.' + r | t }}</option>
          }
        </select>
        <label for="new-password">{{ 'team.password' | t }}</label>
        <input id="new-password" type="password" autocomplete="new-password" [value]="password()"
          (input)="password.set($any($event.target).value)" />
        <button type="submit" [disabled]="page.busy()">{{ 'team.create' | t }}</button>
      </form>
      @for (s of staff(); track s.uuid) {
        <section [attr.data-staff]="s.uuid">
          <h2 data-value>{{ s.email }}</h2>
          <p>{{ 'team.role.' + s.role | t }} · {{ (s.active ? 'team.active' : 'team.inactive') | t }} ·
            {{ (s.two_factor ? 'team.twoFactorOn' : 'team.twoFactorOff') | t }}</p>
          <p>{{ 'team.added' | t }} <time>{{ s.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
          <form class="change" (submit)="$event.preventDefault(); save(s)" novalidate>
            <label [for]="s.uuid + '-role'">{{ 'team.role' | t }}</label>
            <select [id]="s.uuid + '-role'" #newRole>
              @for (r of roles; track r) {
                <option [value]="r" [selected]="r === s.role">{{ 'team.role.' + r | t }}</option>
              }
            </select>
            <label class="check">
              <input type="checkbox" [id]="s.uuid + '-active'" #newActive [checked]="s.active" />
              {{ 'team.active' | t }}
            </label>
            <label [for]="s.uuid + '-password'">{{ 'team.newPassword' | t }}</label>
            <input type="password" autocomplete="new-password" [id]="s.uuid + '-password'" #newPassword />
            <button type="submit" [disabled]="page.busy()"
              (click)="edit(newRole.value, newActive.checked, newPassword)">{{ 'team.save' | t }}</button>
          </form>
          @if (confirming() === s.uuid) {
            <p>{{ 'team.resetHelp' | t }}</p>
            <button type="button" class="reset-yes" [disabled]="page.busy()" (click)="reset(s)">{{ 'team.confirmReset' | t }}</button>
            <button type="button" class="secondary" (click)="confirming.set(null)">{{ 'common.cancel' | t }}</button>
          } @else if (s.two_factor) {
            <button type="button" class="reset" [disabled]="page.busy()" (click)="confirming.set(s.uuid)">{{ 'team.reset' | t }}</button>
          }
        </section>
      }
    </main>
  `,
  styles: `.check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }`,
})
export class TeamComponent {
  readonly roles: Role[] = ['counter_staff', 'accountant', 'owner'];
  readonly staff = signal<StaffMember[]>([]);
  readonly email = signal('');
  readonly role = signal<Role>('counter_staff');
  readonly password = signal('');
  readonly confirming = signal<string | null>(null);
  readonly done = signal<string | null>(null);
  /** What the row being saved says now; read on the click, which comes before the submit. */
  private draft: { role: Role; active: boolean; password: HTMLInputElement } | null = null;
  private readonly api = inject(ShopApi);
  readonly page = staffPage('/admin/staff');

  constructor() {
    if (this.page.open()) void this.page.attempt(async () => this.staff.set(await this.api.staff()));
  }

  edit(role: string, active: boolean, password: HTMLInputElement): void {
    this.draft = { role: role as Role, active, password };
  }

  async add(): Promise<void> {
    this.done.set(null);
    const s = { email: this.email().trim(), role: this.role(), password: this.password() };
    if (!s.email || !s.password) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      const made = await this.api.addStaff(s);
      this.staff.update((all) => [...all, made]);
      this.email.set('');
      this.password.set('');
      this.done.set('team.created');
    }, KEYS);
  }

  /** Sends only what differs: any real change signs that account out everywhere. */
  async save(s: StaffMember): Promise<void> {
    const d = this.draft;
    if (!d) return;
    this.done.set(null);
    const change: StaffChange = {};
    if (d.role !== s.role) change.role = d.role;
    if (d.active !== s.active) change.active = d.active;
    if (d.password.value) change.password = d.password.value;
    if (!Object.keys(change).length) return this.page.error.set('shop.error.nothingChanged');
    await this.page.change(async () => {
      this.replace(await this.api.changeStaff(s.uuid, change));
      d.password.value = '';
      this.done.set('team.saved');
    }, KEYS);
  }

  async reset(s: StaffMember): Promise<void> {
    this.done.set(null);
    await this.page.change(async () => {
      await this.api.resetTwoFactor(s.uuid);
      this.replace({ ...s, two_factor: false });
      this.confirming.set(null);
      this.done.set('team.resetDone');
    }, KEYS);
  }

  private replace(s: StaffMember): void {
    this.staff.update((all) => all.map((x) => (x.uuid === s.uuid ? s : x)));
  }
}
