import { DatePipe } from '@angular/common';
import { Component, inject, input, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { IntegrationsApi } from './integrations-api';
import { DeliveryStatus, WebhookDelivery, WebhookDeliveryDetail, WebhookEndpoint } from './integrations-types';
import { staffPage } from './staff-page';

const KEYS = { not_resendable: 'error.notResendable', not_found: 'error.alreadyGone' };

/** The latest deliveries, newest first, with the tries of one and sending it again. */
@Component({
  selector: 'app-webhook-deliveries',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent],
  template: `
    <h2>{{ 'deliveries.title' | t }}</h2>
    <label for="dl-endpoint">{{ 'deliveries.endpoint' | t }}</label>
    <select id="dl-endpoint" (change)="filter($any($event.target).value, status())">
      <option value="" [selected]="!endpoint()">{{ 'deliveries.all' | t }}</option>
      @for (e of endpoints(); track e.uuid) {
        <option data-value [value]="e.uuid" [selected]="e.uuid === endpoint()">{{ e.url }}</option>
      }
    </select>
    <label for="dl-status">{{ 'deliveries.status' | t }}</label>
    <select id="dl-status" (change)="filter(endpoint(), $any($event.target).value)">
      <option value="" [selected]="!status()">{{ 'deliveries.all' | t }}</option>
      @for (s of statuses; track s) {
        <option [value]="s" [selected]="s === status()">{{ 'deliveries.status.' + s | t }}</option>
      }
    </select>
    <button type="button" class="refresh" (click)="load()">{{ 'deliveries.refresh' | t }}</button>
    <app-error-banner [messageKey]="page.error()" />
    @if (items(); as all) {
      @if (!all.length) {
        <p>{{ 'deliveries.empty' | t }}</p>
      }
      @for (d of all; track d.uuid) {
        <article [attr.data-delivery]="d.uuid">
          <h3>{{ 'webhooks.event.' + d.event_type | t }}</h3>
          <p>
            {{ 'deliveries.status.' + d.status | t }} · <time>{{ d.created_at | date: 'd MMM y, HH:mm:ss' : '+0530' }}</time> ·
            {{ 'deliveries.attempts' | t }} {{ d.attempts }}
            @if (d.last_status_code) {
              · {{ 'deliveries.answer' | t }} {{ d.last_status_code }}
            }
            @if (d.last_error) {
              · {{ 'deliveries.error.' + d.last_error | t }}
            }
          </p>
          <button type="button" class="details" [attr.aria-expanded]="detail()?.uuid === d.uuid" (click)="toggle(d)">
            {{ 'deliveries.tries' | t }}
          </button>
          @if (d.status !== 'pending') {
            <button type="button" class="secondary resend" [disabled]="page.busy()" (click)="resend(d)">
              {{ 'deliveries.resend' | t }}
            </button>
          }
          @if (detail(); as x) {
            @if (x.uuid === d.uuid) {
              <ol>
                @for (a of x.attempt_log; track $index) {
                  <li>
                    <time>{{ a.started_at | date: 'd MMM y, HH:mm:ss' : '+0530' }}</time> · {{ a.duration_ms }}
                    {{ 'deliveries.ms' | t }}
                    @if (a.status_code) {
                      · {{ 'deliveries.answer' | t }} {{ a.status_code }}
                    }
                    @if (a.error) {
                      · {{ 'deliveries.error.' + a.error | t }}
                    }
                  </li>
                } @empty {
                  <li>{{ 'deliveries.noTries' | t }}</li>
                }
              </ol>
            }
          }
        </article>
      }
    }
  `,
  styles: `article button { margin-right: 0.5rem; } article button.secondary { margin-left: 0; } h3 { margin-bottom: 0; }`,
})
export class WebhookDeliveriesComponent {
  readonly endpoints = input<WebhookEndpoint[]>([]);
  readonly statuses: DeliveryStatus[] = ['pending', 'delivered', 'failed'];
  readonly endpoint = signal('');
  readonly status = signal<DeliveryStatus | ''>('');
  readonly items = signal<WebhookDelivery[] | null>(null);
  readonly detail = signal<WebhookDeliveryDetail | null>(null);
  private readonly api = inject(IntegrationsApi);
  readonly page = staffPage('/admin/webhooks');
  private latest = 0;
  private opened = 0;

  constructor() {
    if (this.page.open()) void this.load();
  }

  filter(endpoint: string, status: DeliveryStatus | ''): void {
    this.endpoint.set(endpoint);
    this.status.set(status);
    void this.load();
  }

  load(): Promise<void> {
    const asked = ++this.latest;
    return this.page.attempt(async () => {
      const items = await this.api.deliveries(this.endpoint(), this.status());
      // A slow answer for an earlier filter must not replace the one asked for last.
      if (asked === this.latest) this.items.set(items);
    });
  }

  async toggle(d: WebhookDelivery): Promise<void> {
    // Every click counts, closing too: an answer asked for before it is no longer wanted.
    const asked = ++this.opened;
    if (this.detail()?.uuid === d.uuid) return this.detail.set(null);
    await this.page.attempt(async () => {
      const detail = await this.api.delivery(d.uuid);
      if (asked === this.opened) this.detail.set(detail);
    }, KEYS);
  }

  async resend(d: WebhookDelivery): Promise<void> {
    await this.page.change(async () => {
      await this.api.resendDelivery(d.uuid);
      this.opened++;
      this.detail.set(null);
      await this.load();
    }, KEYS);
  }
}
