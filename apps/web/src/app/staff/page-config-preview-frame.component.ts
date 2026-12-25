import { Component, signal } from '@angular/core';
import { TenantConfig, validateConfig } from '@digigold/config-schema';
import { ApiClient } from '../api/api-client';
import { VAULT_API } from '../api/vault-api';
import { CHECKOUTS } from '../checkout/payment-checkout';
import { CustomerExtraApi } from '../customer-extra/customer-extra-api';
import { PageRendererComponent } from '../sections/page-renderer.component';
import { PREVIEW_DRAFT, PREVIEW_READY } from './page-config-preview-messages';

const never = () => Promise.reject(new Error('not available in a preview'));

/**
 * What the customer sections get instead of the api in a preview: an empty wallet, and no way to do anything. A preview
 * is opened by shop staff, so no customer call may leave it.
 */
const PREVIEW_PROVIDERS = [
  {
    provide: VAULT_API,
    useValue: {
      balance: async () => ({ gold_mg: 0, silver_mg: 0 }),
      passbook: async () => [],
      sips: async () => [],
      createPurchase: never,
      getPurchase: never,
      confirmPurchase: never,
      createSip: never,
      pauseSip: never,
      resumeSip: never,
      cancelSip: never,
    },
  },
  { provide: ApiClient, useValue: { rates: async () => [], createQuote: never, createWithdrawal: never } },
  { provide: CustomerExtraApi, useValue: { issueInvoice: never } },
  { provide: CHECKOUTS, useValue: {} },
];

/**
 * The inside of the editor's preview frame: the real renderer, drawing the draft the editor hands it. The page is
 * inert, so its links, forms and buttons do nothing.
 */
@Component({
  selector: 'app-page-config-preview-frame',
  imports: [PageRendererComponent],
  providers: PREVIEW_PROVIDERS,
  template: `
    @if (draft(); as d) {
      <div inert>
        <app-page-renderer [config]="d.config" [page]="d.page" />
      </div>
    }
  `,
  host: { '(window:message)': 'receive($event)' },
})
export class PageConfigPreviewFrameComponent {
  readonly draft = signal<{ config: TenantConfig; page: string } | null>(null);

  constructor() {
    // Opened by itself, not inside the editor, there is nobody to ask and nothing to show.
    if (window.parent !== window) window.parent.postMessage({ type: PREVIEW_READY }, location.origin);
  }

  receive(e: MessageEvent): void {
    if (e.origin !== location.origin || e.source !== window.parent) return;
    const { type, config, page } = e.data ?? {};
    if (type !== PREVIEW_DRAFT || !validateConfig(config).valid || typeof page !== 'string') return;
    this.draft.set({ config: config as TenantConfig, page });
  }
}
