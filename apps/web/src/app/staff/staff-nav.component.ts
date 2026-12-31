import { Component, computed, inject } from '@angular/core';
import { Router, RouterLink, RouterLinkActive } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { sipMenuSignal } from '../tenant/sip-availability';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

/** Links between the owner's screens, and signing out. */
@Component({
  selector: 'app-staff-nav',
  imports: [RouterLink, RouterLinkActive, TranslatePipe],
  template: `
    <nav class="staff-nav" [attr.aria-label]="'admin.nav' | t">
      @for (l of links(); track l.path) {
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
  private readonly sip = sipMenuSignal();
  private readonly all = [
    { path: '/admin/dashboard', key: 'menu.dashboard' },
    { path: '/admin/counter', key: 'menu.counter' },
    { path: '/admin/withdrawals', key: 'menu.withdrawals' },
    { path: '/admin/customers', key: 'menu.customers' },
    { path: '/admin/sips', key: 'menu.sips' },
    { path: '/admin/transactions', key: 'menu.transactions' },
    { path: '/admin/refunds', key: 'menu.refunds' },
    { path: '/admin/vendor-orders', key: 'menu.vendorOrders' },
    { path: '/admin/invoices', key: 'menu.invoices' },
    { path: '/admin/reconciliation', key: 'menu.reconciliation' },
    { path: '/admin/invoice-settings', key: 'menu.invoiceSettings' },
    { path: '/admin/fraud', key: 'menu.fraud' },
    { path: '/admin/support', key: 'menu.support' },
    { path: '/admin/pricing', key: 'menu.pricing' },
    { path: '/admin/page-config', key: 'menu.pageConfig' },
    { path: '/admin/provider-configs', key: 'menu.providers' },
    { path: '/admin/webhooks', key: 'menu.webhooks' },
    { path: '/admin/api-keys', key: 'menu.apiKeys' },
    { path: '/admin/staff', key: 'menu.staff' },
    { path: '/admin/exports', key: 'menu.exports' },
    { path: '/admin/password', key: 'menu.password' },
  ];
  private readonly role = inject(StaffAuthService).role;
  readonly links = computed(() => {
    // The customer list is for the owner and the accountant; counter staff find a customer at the counter.
    const reads = this.role() !== 'counter_staff';
    return this.all.filter((l) => (l.path !== '/admin/sips' || this.sip()) && (l.path !== '/admin/customers' || reads));
  });
  private readonly api = inject(StaffApi);
  private readonly router = inject(Router);

  async signOut(): Promise<void> {
    await this.api.logout();
    await this.router.navigateByUrl('/admin/login');
  }
}
