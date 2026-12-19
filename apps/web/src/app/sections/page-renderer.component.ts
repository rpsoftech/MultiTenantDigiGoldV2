import { Component, computed, input } from '@angular/core';
import { TenantConfig } from '@digigold/config-schema';
import { FooterSectionComponent } from './footer.component';
import { HeaderSectionComponent } from './header.component';
import { HeroSectionComponent } from './hero.component';
import { BalanceSectionComponent } from './customer/balance.component';
import { BuySectionComponent } from './customer/buy.component';
import { PassbookSectionComponent } from './customer/passbook.component';
import { SipSectionComponent } from './customer/sip.component';
import { WithdrawalSectionComponent } from './customer/withdrawal.component';

/** Renders one page of a tenant config by dispatching each section to its component. */
@Component({
  selector: 'app-page-renderer',
  imports: [
    HeaderSectionComponent,
    HeroSectionComponent,
    FooterSectionComponent,
    BalanceSectionComponent,
    PassbookSectionComponent,
    BuySectionComponent,
    SipSectionComponent,
    WithdrawalSectionComponent,
  ],
  template: `
    <div class="page" [style.--primary]="config().theme.primaryColor" [style.--bg]="config().theme.backgroundColor" [style.--text]="config().theme.textColor">
      @for (s of sections(); track $index) {
        @switch (s.type) {
          @case ('header') { <app-header-section [section]="s" /> }
          @case ('hero') { <app-hero-section [section]="s" /> }
          @case ('footer') { <app-footer-section [section]="s" /> }
          @case ('balance') { <app-balance-section [section]="s" /> }
          @case ('passbook') { <app-passbook-section [section]="s" /> }
          @case ('buy') { <app-buy-section [section]="s" /> }
          @case ('sip') { <app-sip-section [section]="s" /> }
          @case ('withdrawal') { <app-withdrawal-section [section]="s" /> }
        }
      }
    </div>
  `,
  styles: `
    .page { background: var(--bg); color: var(--text); min-height: 100vh; }
  `,
})
export class PageRendererComponent {
  readonly config = input.required<TenantConfig>();
  readonly page = input('home');
  readonly sections = computed(() => this.config().pages[this.page()]?.sections ?? []);
}
