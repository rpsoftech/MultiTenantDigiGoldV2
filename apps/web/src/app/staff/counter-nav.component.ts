import { Component, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { StaffApi } from './staff-api';

/** Links between the counter desk screens, and signing out. */
@Component({
  selector: 'app-counter-nav',
  imports: [RouterLink, RouterLinkActive, TranslatePipe],
  template: `
    <nav [attr.aria-label]="'counter.nav' | t">
      <a routerLink="/admin/counter" routerLinkActive="current" ariaCurrentWhenActive="page">{{ 'counter.title' | t }}</a>
      <a routerLink="/admin/withdrawals" routerLinkActive="current" ariaCurrentWhenActive="page">{{ 'counter.queueTitle' | t }}</a>
      <button type="button" class="signout" (click)="signOut()">{{ 'staff.signOut' | t }}</button>
    </nav>
  `,
  styles: `
    nav { display: flex; flex-wrap: wrap; align-items: center; gap: 1rem; }
    .current { font-weight: 700; }
    button { margin: 0 0 0 auto; }
  `,
})
export class CounterNavComponent {
  private readonly api = inject(StaffApi);
  private readonly router = inject(Router);

  async signOut(): Promise<void> {
    await this.api.logout();
    await this.router.navigateByUrl('/admin/login');
  }
}
