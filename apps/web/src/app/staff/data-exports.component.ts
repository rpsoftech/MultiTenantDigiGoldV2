import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { newKey } from '../core/shared';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ShopApi } from './shop-api';
import { ShopExport } from './shop-types';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = {
  exports_off: 'shop.error.exportsOff',
  too_many_pending: 'shop.error.tooManyPending',
  not_ready: 'shop.error.notReady',
  links_off: 'shop.error.linksOff',
  not_found: 'error.alreadyGone',
};

// A server with no export store has no export routes: they answer with the bare 404 of an unknown path.
const bare404 = (e: unknown): never => {
  throw e instanceof ApiError && e.status === 404 && e.code === 'http_error' ? new ApiError(404, 'exports_off') : e;
};

/** Zip copies of the shop's data: ask for one, wait for the worker, then fetch it with a short lived link. */
@Component({
  selector: 'app-data-exports',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'shopexport.title' | t }}</h1>
      <p>{{ 'shopexport.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      <button type="button" class="request" [disabled]="page.busy()" (click)="request()">{{ 'shopexport.request' | t }}</button>
      <button type="button" class="secondary refresh" [disabled]="page.busy()" (click)="load()">{{ 'shop.refresh' | t }}</button>
      @if (items(); as list) {
        @if (!list.length) {
          <p>{{ 'shopexport.empty' | t }}</p>
        }
        @for (x of list; track x.uuid) {
          <section [attr.data-export]="x.uuid">
            <h2>{{ x.date }}</h2>
            <p>{{ 'shopexport.kind.' + x.kind | t }} · {{ 'shopexport.status.' + x.status | t }}
              @if (x.failure_code) {
                · <code data-value>{{ x.failure_code }}</code>
              }
            </p>
            <p>{{ 'shopexport.created' | t }} <time>{{ x.created_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            <p>{{ 'shopexport.expires' | t }} <time>{{ x.expires_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            @if (x.size_bytes !== undefined) {
              <p>{{ 'shopexport.bytes' | t }} {{ x.size_bytes }}</p>
            }
            @if (x.status === 'pending') {
              <button type="button" class="check-one" [disabled]="page.busy()" (click)="check(x)">{{ 'shopexport.check' | t }}</button>
            }
            @if (x.status === 'completed') {
              @if (links()[x.uuid]; as url) {
                <p><a [href]="url" download>{{ 'shopexport.download' | t }}</a></p>
              }
              <button type="button" class="link" [disabled]="page.busy()" (click)="link(x)">{{ 'shopexport.link' | t }}</button>
            }
          </section>
        }
      }
    </main>
  `,
})
export class DataExportsComponent {
  readonly items = signal<ShopExport[] | null>(null);
  readonly links = signal<Record<string, string>>({});
  /** Kept until a request is answered, so trying again after a lost answer makes no second export. */
  private key: string | null = null;
  private readonly api = inject(ShopApi);
  readonly page = staffPage('/admin/exports');

  constructor() {
    if (this.page.open()) void this.load();
  }

  async load(): Promise<void> {
    await this.page.change(async () => this.items.set(await this.api.exports().catch(bare404)), KEYS);
  }

  async request(): Promise<void> {
    await this.page.change(async () => {
      this.key ??= newKey();
      const made = await this.api.requestExport(this.key).catch(bare404);
      this.key = null;
      this.items.update((l) => [made, ...(l ?? []).filter((x) => x.uuid !== made.uuid)]);
    }, KEYS);
  }

  async check(x: ShopExport): Promise<void> {
    await this.page.change(async () => {
      const now = await this.api.export(x.uuid).catch(bare404);
      this.items.update((l) => l && l.map((i) => (i.uuid === now.uuid ? now : i)));
    }, KEYS);
  }

  async link(x: ShopExport): Promise<void> {
    await this.page.change(async () => {
      const url = await this.api.exportLink(x.uuid).catch(bare404);
      this.links.update((l) => ({ ...l, [x.uuid]: url }));
    }, KEYS);
  }
}
