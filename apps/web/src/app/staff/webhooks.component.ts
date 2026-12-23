import { Component, inject, signal, viewChild } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { IntegrationsApi } from './integrations-api';
import { WebhookEndpoint, WebhookList } from './integrations-types';
import { ShownOnceComponent } from './shown-once.component';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';
import { WebhookDeliveriesComponent } from './webhook-deliveries.component';

interface Form {
  /** The endpoint being changed, null while a new one is typed. */
  uuid: string | null;
  url: string;
  description: string;
  types: string[];
}

const EMPTY: Form = { uuid: null, url: '', description: '', types: [] };
const KEYS = {
  bad_request: 'error.invalidWebhook',
  not_found: 'error.alreadyGone',
  secrets_unavailable: 'error.secretsUnavailable',
};

/** Addresses of the shop's own systems that are told when something happens, and what was sent to them. */
@Component({
  selector: 'app-webhooks',
  imports: [TranslatePipe, ErrorBannerComponent, StaffNavComponent, ShownOnceComponent, WebhookDeliveriesComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'webhooks.title' | t }}</h1>
      <p>{{ 'webhooks.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (notice(); as n) {
        <p role="status" class="notice">{{ n | t }}</p>
      }
      @if (secret(); as s) {
        <app-shown-once titleKey="webhooks.secret" [value]="s" (stored)="secret.set(null)" />
      }
      @if (list(); as l) {
        <form (submit)="$event.preventDefault(); save()" novalidate>
          <h2>{{ (form().uuid ? 'webhooks.edit' : 'webhooks.add') | t }}</h2>
          <label for="hook-url">{{ 'webhooks.url' | t }}</label>
          <input id="hook-url" type="url" autocomplete="off" [value]="form().url"
            (input)="edit({ url: $any($event.target).value })" />
          <label for="hook-description">{{ 'webhooks.description' | t }}</label>
          <input id="hook-description" maxlength="200" autocomplete="off" [value]="form().description"
            (input)="edit({ description: $any($event.target).value })" />
          <fieldset>
            <legend>{{ 'webhooks.events' | t }}</legend>
            <p>{{ 'webhooks.eventsHelp' | t }}</p>
            @for (e of l.event_types; track e.type) {
              @if (e.subscribable) {
                <label class="check">
                  <input type="checkbox" [value]="e.type" [checked]="form().types.includes(e.type)" (change)="toggle(e.type)" />
                  {{ 'webhooks.event.' + e.type | t }}
                </label>
              }
            }
          </fieldset>
          <button type="submit" [disabled]="page.busy() || (!form().uuid && secret() !== null)">
            {{ (form().uuid ? 'webhooks.saveChanges' : 'webhooks.create') | t }}
          </button>
          @if (form().uuid) {
            <button type="button" class="secondary cancel" (click)="cancel()">{{ 'admin.cancel' | t }}</button>
          }
        </form>
        @if (!l.items.length) {
          <p>{{ 'webhooks.empty' | t }}</p>
        }
        @for (e of l.items; track e.uuid) {
          <section [attr.data-endpoint]="e.uuid">
            <h2 class="url" data-value>{{ e.url }}</h2>
            @if (e.description) {
              <p data-value>{{ e.description }}</p>
            }
            <p>{{ 'webhooks.status.' + e.status | t }} · {{ 'webhooks.secretEnds' | t }} <code data-value>{{ e.secret_hint }}</code></p>
            <ul>
              @for (t of e.event_types; track t) {
                <li>{{ 'webhooks.event.' + t | t }}</li>
              } @empty {
                <li>{{ 'webhooks.allEvents' | t }}</li>
              }
            </ul>
            @if (confirming()?.uuid === e.uuid) {
              <p>{{ 'webhooks.' + confirming()!.action + 'Help' | t }}</p>
              <button type="button" class="confirm-yes" [disabled]="page.busy()" (click)="confirmed(e)">
                {{ 'webhooks.' + confirming()!.action + 'Confirm' | t }}
              </button>
              <button type="button" class="secondary" (click)="confirming.set(null)">{{ 'admin.keep' | t }}</button>
            } @else {
              <button type="button" class="change" [disabled]="page.busy()" (click)="startEdit(e)">{{ 'webhooks.change' | t }}</button>
              <button type="button" class="secondary toggle" [disabled]="page.busy()" (click)="setStatus(e)">
                {{ (e.status === 'active' ? 'webhooks.disable' : 'webhooks.enable') | t }}
              </button>
              @if (e.status === 'active') {
                <button type="button" class="secondary test" [disabled]="page.busy()" (click)="test(e)">{{ 'webhooks.test' | t }}</button>
              }
              <button type="button" class="secondary rotate" [disabled]="page.busy() || secret() !== null"
                (click)="confirming.set({ uuid: e.uuid, action: 'rotate' })">{{ 'webhooks.rotate' | t }}</button>
              <button type="button" class="secondary remove" [disabled]="page.busy()"
                (click)="confirming.set({ uuid: e.uuid, action: 'remove' })">{{ 'webhooks.remove' | t }}</button>
            }
          </section>
        }
        <app-webhook-deliveries [endpoints]="l.items" />
      }
    </main>
  `,
  styles: `
    .check { font-weight: 400; } .check input { display: inline; width: auto; margin-right: 0.5rem; }
    .url { font-size: 1rem; overflow-wrap: anywhere; }
    section button { margin-right: 0.5rem; } section button.secondary { margin-left: 0; }
  `,
})
export class WebhooksComponent {
  readonly list = signal<WebhookList | null>(null);
  readonly form = signal<Form>(EMPTY);
  readonly secret = signal<string | null>(null);
  readonly notice = signal<string | null>(null);
  readonly confirming = signal<{ uuid: string; action: 'rotate' | 'remove' } | null>(null);
  private readonly deliveries = viewChild(WebhookDeliveriesComponent);
  private readonly api = inject(IntegrationsApi);
  readonly page = staffPage('/admin/webhooks');

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load());
  }

  edit(change: Partial<Form>): void {
    this.form.update((f) => ({ ...f, ...change }));
  }

  toggle(type: string): void {
    const types = this.form().types;
    this.edit({ types: types.includes(type) ? types.filter((t) => t !== type) : [...types, type] });
  }

  startEdit(e: WebhookEndpoint): void {
    this.notice.set(null);
    this.form.set({ uuid: e.uuid, url: e.url, description: e.description, types: [...e.event_types] });
  }

  cancel(): void {
    this.form.set(EMPTY);
    this.page.error.set(null);
  }

  async save(): Promise<void> {
    const f = this.form();
    // A shown secret is never replaced by the next one before the owner has put it away.
    if (this.page.busy() || (!f.uuid && this.secret() !== null)) return;
    this.notice.set(null);
    const body = { url: f.url.trim(), description: f.description.trim(), event_types: f.types };
    if (!body.url.startsWith('https://')) return this.page.error.set('error.invalidWebhook');
    await this.page.change(async () => {
      if (f.uuid) {
        await this.api.updateWebhook(f.uuid, body);
        this.notice.set('webhooks.saved');
      } else {
        this.secret.set((await this.api.createWebhook(body)).secret);
      }
      this.form.set(EMPTY);
      await this.load();
    }, KEYS);
  }

  async setStatus(e: WebhookEndpoint): Promise<void> {
    await this.act(async () => {
      await this.api.updateWebhook(e.uuid, { status: e.status === 'active' ? 'disabled' : 'active' });
      await this.load();
    });
  }

  async test(e: WebhookEndpoint): Promise<void> {
    await this.act(async () => {
      await this.api.testWebhook(e.uuid);
      this.notice.set('webhooks.testQueued');
      await this.deliveries()?.load();
    });
  }

  async confirmed(e: WebhookEndpoint): Promise<void> {
    const action = this.confirming()?.action;
    if (!action) return;
    await this.act(async () => {
      if (action === 'rotate') {
        this.secret.set((await this.api.rotateWebhookSecret(e.uuid)).secret);
      } else {
        await this.api.deleteWebhook(e.uuid);
        if (this.form().uuid === e.uuid) this.form.set(EMPTY);
      }
      this.confirming.set(null);
      await this.load();
    });
  }

  private async act(fn: () => Promise<void>): Promise<void> {
    if (this.page.busy()) return;
    this.notice.set(null);
    await this.page.change(fn, KEYS);
  }

  private async load(): Promise<void> {
    this.list.set(await this.api.webhooks());
  }
}
