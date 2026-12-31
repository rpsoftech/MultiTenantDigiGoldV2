import { Component, computed, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive } from '@angular/router';
import { ApiClient } from '../api/api-client';
import { TranslatePipe } from '../i18n/translate.pipe';
import { sipMenuSignal } from '../tenant/sip-availability';

/** Links between the customer's screens, and signing out. */
@Component({
  selector: 'app-customer-links',
  imports: [RouterLink, RouterLinkActive, TranslatePipe],
  template: `
    <nav [attr.aria-label]="'custnav.label' | t">
      @for (l of links(); track l.path) {
        <a [routerLink]="l.path" routerLinkActive="current" ariaCurrentWhenActive="page">{{ l.key | t }}</a>
      }
      <button type="button" class="signout" (click)="signOut()">{{ 'nav.signOut' | t }}</button>
    </nav>
  `,
  styles: `
    nav { display: flex; flex-wrap: wrap; align-items: center; gap: 1rem; }
    .current { font-weight: 700; }
    button { margin: 0 0 0 auto; padding: 0.4rem 0.8rem; font: inherit; cursor: pointer; }
  `,
})
export class CustomerLinksComponent {
  private readonly sip = sipMenuSignal();
  private readonly all = [
    { path: '/vault', key: 'nav.vault' },
    { path: '/buy', key: 'nav.buy' },
    { path: '/sip', key: 'nav.sip' },
    { path: '/withdraw', key: 'nav.withdraw' },
    { path: '/purchases', key: 'purchases.title' },
    { path: '/profile', key: 'profile.title' },
    { path: '/kyc', key: 'kyc.title' },
    { path: '/invoices', key: 'invoices.title' },
    { path: '/support', key: 'support.title' },
  ];
  readonly links = computed(() => this.all.filter((l) => l.path !== '/sip' || this.sip()));
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);

  async signOut(): Promise<void> {
    await this.api.logout();
    await this.router.navigateByUrl('/login');
  }
}
