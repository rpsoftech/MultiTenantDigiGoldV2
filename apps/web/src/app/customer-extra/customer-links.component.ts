import { Component } from '@angular/core';
import { RouterLink, RouterLinkActive } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';

/** Links between these customer screens and the vault. */
@Component({
  selector: 'app-customer-links',
  imports: [RouterLink, RouterLinkActive, TranslatePipe],
  template: `
    <nav [attr.aria-label]="'custnav.label' | t">
      @for (l of links; track l.path) {
        <a [routerLink]="l.path" routerLinkActive="current" ariaCurrentWhenActive="page">{{ l.key | t }}</a>
      }
    </nav>
  `,
  styles: `nav { display: flex; flex-wrap: wrap; gap: 1rem; } .current { font-weight: 700; }`,
})
export class CustomerLinksComponent {
  readonly links = [
    { path: '/vault', key: 'nav.vault' },
    { path: '/kyc', key: 'kyc.title' },
    { path: '/invoices', key: 'invoices.title' },
    { path: '/support', key: 'support.title' },
  ];
}
