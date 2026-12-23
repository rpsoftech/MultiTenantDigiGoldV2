import { Component, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { StaffApi } from './staff-api';

/** Links between the owner's screens, and signing out. */
@Component({
  selector: 'app-staff-nav',
  imports: [RouterLink, RouterLinkActive, TranslatePipe],
  template: `
    <nav class="staff-nav" [attr.aria-label]="'admin.nav' | t">
      @for (l of links; track l.path) {
        <a [routerLink]="l.path" routerLinkActive="current" ariaCurrentWhenActive="page">{{ l.key | t }}</a>
      }
      <button type="button" class="signout" (click)="signOut()">{{ 'staff.signOut' | t }}</button>
    </nav>
  `,
  styles: `
    .staff-nav { display: flex; flex-wrap: wrap; align-items: center; gap: 1rem; }
    .staff-nav a { padding: 0.25rem 0; }
    .staff-nav .current { font-weight: 700; }
    .staff-nav button { margin: 0 0 0 auto; }
  `,
})
export class StaffNavComponent {
  readonly links = [
    { path: '/admin/pricing', key: 'pricing.title' },
    { path: '/admin/provider-configs', key: 'providers.title' },
    { path: '/admin/webhooks', key: 'webhooks.title' },
    { path: '/admin/api-keys', key: 'apikeys.title' },
    { path: '/admin/password', key: 'password.title' },
  ];
  private readonly api = inject(StaffApi);
  private readonly router = inject(Router);

  async signOut(): Promise<void> {
    await this.api.logout();
    await this.router.navigateByUrl('/admin/login');
  }
}
