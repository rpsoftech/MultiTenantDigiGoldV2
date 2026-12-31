import { DatePipe } from '@angular/common';
import { Component, inject, input, OnInit, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';
import { PageVersion } from './types';

const KEYS = { version_conflict: 'error.platformVersionConflict' };
const pretty = (v: unknown) => JSON.stringify(v, null, 2);

/** A tenant's pages as raw JSON, for support users: save, look at old versions and restore one. */
@Component({
  selector: 'app-platform-appearance',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent, PlatformNavComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <p><a [routerLink]="['/platform/tenants', tenant()]">{{ 'platform.back' | t }}</a></p>
      <h1>{{ 'platform.tenant.appearance' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (detail(); as d) {
        <p class="cs-error" role="alert" data-value>{{ d }}</p>
      }
      @if (saved()) {
        <p role="status">{{ 'platform.saved' | t }}</p>
      }
      @if (base() !== null) {
        <label for="ap-json">{{ 'platform.appearance.json' | t }} <span data-value>{{ base() }}</span></label>
        <textarea id="ap-json" rows="24" spellcheck="false" [value]="text()" (input)="edit($any($event.target).value)"></textarea>
        <button type="button" class="save" [disabled]="page.busy()" (click)="save()">{{ 'platform.appearance.save' | t }}</button>
        <button type="button" class="secondary reload" [disabled]="page.busy()" (click)="reload()">{{ 'platform.appearance.reload' | t }}</button>

        <h2>{{ 'platform.appearance.versions' | t }}</h2>
        @for (v of versions(); track v.version) {
          <section [attr.data-version]="v.version">
            <h3 data-value>{{ v.version }}</h3>
            @if (v.live) {
              <p>{{ 'platform.appearance.live' | t }}</p>
            }
            @if (v.published_at) {
              <p><time>{{ v.published_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            }
            <button type="button" class="view" (click)="view(v.version)">{{ 'platform.appearance.view' | t }}</button>
            @if (!v.live) {
              <button type="button" class="secondary restore" [disabled]="page.busy()" (click)="restore(v.version)">
                {{ 'platform.appearance.restore' | t }}
              </button>
            }
            @if (viewed()?.version === v.version) {
              <pre data-value>{{ viewed()?.text }}</pre>
            }
          </section>
        }
      }
    </main>
  `,
  styles: `
    main.cs { max-width: 48rem; }
    textarea { display: block; width: 100%; font-family: monospace; }
    pre { overflow: auto; max-height: 20rem; }
  `,
})
export class TenantAppearanceComponent implements OnInit {
  readonly tenant = input.required<string>();
  /** The live version the text came from, null until loaded. */
  readonly base = signal<number | null>(null);
  readonly text = signal('');
  readonly versions = signal<PageVersion[]>([]);
  readonly viewed = signal<{ version: number; text: string } | null>(null);
  /** The server's own words about a config it did not accept. */
  readonly detail = signal<string | null>(null);
  readonly saved = signal(false);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);
  private asked = 0;

  ngOnInit(): void {
    if (this.page.open()) void this.page.attempt(() => this.load());
  }

  edit(value: string): void {
    this.text.set(value);
    this.detail.set(null);
    this.saved.set(false);
  }

  async reload(): Promise<void> {
    this.detail.set(null);
    this.saved.set(false);
    await this.page.change(() => this.load());
  }

  async save(): Promise<void> {
    const base = this.base();
    if (base === null) return;
    let config: unknown;
    try {
      config = JSON.parse(this.text());
    } catch {
      return this.page.error.set('error.platformNotJson');
    }
    this.detail.set(null);
    this.saved.set(false);
    await this.page.change(async () => {
      try {
        this.show(await this.api.savePageConfig(this.tenant(), base, config));
      } catch (e) {
        if (!(e instanceof ApiError) || e.code !== 'invalid_config') throw e;
        return this.detail.set(e.message);
      }
      this.saved.set(true);
      this.versions.set(await this.api.pageVersions(this.tenant()));
    }, KEYS);
  }

  async view(version: number): Promise<void> {
    const mine = ++this.asked;
    await this.page.attempt(async () => {
      const v = await this.api.pageVersion(this.tenant(), version);
      // Only the version chosen last is shown.
      if (mine !== this.asked) return;
      this.viewed.set({ version, text: pretty(v.config) });
    });
  }

  async restore(version: number): Promise<void> {
    const base = this.base();
    if (base === null) return;
    this.detail.set(null);
    this.saved.set(false);
    await this.page.change(async () => {
      this.show(await this.api.restorePageVersion(this.tenant(), version, base));
      this.saved.set(true);
      this.versions.set(await this.api.pageVersions(this.tenant()));
    }, KEYS);
  }

  private show(v: PageVersion): void {
    this.base.set(v.version);
    this.text.set(pretty(v.config));
  }

  private async load(): Promise<void> {
    const [live, versions] = await Promise.all([this.api.pageConfig(this.tenant()), this.api.pageVersions(this.tenant())]);
    this.show(live);
    this.versions.set(versions);
  }
}
