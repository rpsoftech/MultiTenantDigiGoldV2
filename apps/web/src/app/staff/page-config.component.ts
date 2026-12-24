import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { ApiError } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PageConfigApi, PageConfigVersion } from './page-config-api';
import { checkConfigText } from './page-config-check';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { version_conflict: 'error.pageConfigChanged', not_found: 'error.alreadyGone' };
const pretty = (v: unknown) => JSON.stringify(v, null, 2);

/** The shop's pages as raw JSON: edit or paste, check, save, and go back to an older version. */
@Component({
  selector: 'app-page-config',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'pageconfig.title' | t }}</h1>
      <p>{{ 'pageconfig.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (problems(); as p) {
        <div class="cs-error problems" role="alert">
          <p>{{ p.key | t }}</p>
          <ul>
            @for (d of p.details; track $index) {
              <li data-value>{{ d }}</li>
            }
          </ul>
        </div>
      }
      @if (notice(); as n) {
        <p class="notice" role="status">{{ n | t }}</p>
      }
      @if (base() !== null) {
        <p>
          {{ 'pageconfig.editing' | t }}
          @if (base() === 0) {
            <span>{{ 'pageconfig.default' | t }}</span>
          } @else {
            <span data-value>{{ base() }}</span>
          }
        </p>
        <label for="config-text">{{ 'pageconfig.json' | t }}</label>
        <textarea id="config-text" rows="24" spellcheck="false" autocomplete="off" [value]="text()" (input)="edit($any($event.target).value)"></textarea>
        <button type="button" class="check-json" (click)="check()">{{ 'pageconfig.check' | t }}</button>
        <button type="button" class="secondary save" [disabled]="page.busy()" (click)="save()">{{ 'pageconfig.save' | t }}</button>
        <button type="button" class="secondary reload" [disabled]="page.busy()" (click)="reload()">{{ 'pageconfig.reload' | t }}</button>

        <h2>{{ 'pageconfig.versions' | t }}</h2>
        @if (!versions().length) {
          <p>{{ 'pageconfig.noVersions' | t }}</p>
        }
        @for (v of versions(); track v.version) {
          <section [attr.data-version]="v.version">
            <h3>{{ 'admin.version' | t }} <span data-value>{{ v.version }}</span> @if (v.live) {· {{ 'admin.live' | t }}}</h3>
            @if (v.published_at) {
              <p><time>{{ v.published_at | date: 'd MMM y, HH:mm' : '+0530' }}</time></p>
            }
            <button type="button" class="view" (click)="view(v.version)">
              {{ (viewed()?.version === v.version ? 'pageconfig.hide' : 'pageconfig.view') | t }}
            </button>
            @if (!v.live) {
              @if (confirming() === v.version) {
                <p>{{ 'pageconfig.restoreHelp' | t }}</p>
                <button type="button" class="restore-yes" [disabled]="page.busy()" (click)="restore(v.version)">
                  {{ 'pageconfig.confirmRestore' | t }}
                </button>
                <button type="button" class="secondary" (click)="confirming.set(null)">{{ 'common.cancel' | t }}</button>
              } @else {
                <button type="button" class="secondary restore" [disabled]="page.busy()" (click)="confirming.set(v.version)">
                  {{ 'pageconfig.restore' | t }}
                </button>
              }
            }
            @if (viewed()?.version === v.version) {
              <pre data-value tabindex="0">{{ viewed()?.text }}</pre>
            }
          </section>
        }
      } @else if (!page.error()) {
        <p>{{ 'common.loading' | t }}</p>
      }
    </main>
  `,
  styles: `
    main.cs { max-width: 48rem; }
    textarea { display: block; width: 100%; font-family: monospace; }
    pre { overflow: auto; max-height: 20rem; border: 1px solid #ddd; padding: 0.5rem; }
  `,
})
export class PageConfigComponent {
  /** The live version the text came from, null until loaded. */
  readonly base = signal<number | null>(null);
  readonly text = signal('');
  readonly versions = signal<PageConfigVersion[]>([]);
  readonly problems = signal<{ key: string; details: string[] } | null>(null);
  readonly notice = signal<string | null>(null);
  readonly viewed = signal<{ version: number; text: string } | null>(null);
  readonly confirming = signal<number | null>(null);
  private readonly api = inject(PageConfigApi);
  /** The version last asked to be viewed: an answer for any other one is out of date. */
  private wanted: number | null = null;
  readonly page = staffPage('/admin/page-config');

  constructor() {
    if (this.page.open()) void this.page.attempt(() => this.load());
  }

  edit(value: string): void {
    this.text.set(value);
    this.problems.set(null);
    this.notice.set(null);
    this.confirming.set(null);
  }

  /** Puts the problems of the text on screen, or says it is fine. */
  check(): void {
    this.notice.set(null);
    const r = checkConfigText(this.text());
    this.problems.set(r.ok ? null : r);
    if (r.ok) this.notice.set('pageconfig.ok');
  }

  async save(): Promise<void> {
    const base = this.base();
    if (base === null || this.page.busy()) return;
    this.notice.set(null);
    const r = checkConfigText(this.text());
    if (!r.ok) return this.problems.set(r);
    this.problems.set(null);
    await this.page.change(async () => {
      let saved: PageConfigVersion;
      try {
        saved = await this.api.save(base, r.config);
      } catch (e) {
        // The api checks again, and its words name what it did not accept.
        if (!(e instanceof ApiError) || e.code !== 'invalid_config') throw e;
        return this.problems.set({ key: 'pageconfig.refused', details: [e.message] });
      }
      this.show(saved);
      this.notice.set('pageconfig.saved');
      await this.refreshVersions();
    }, KEYS);
  }

  /** Drops the edits and reads what is live now. */
  async reload(): Promise<void> {
    await this.page.change(async () => {
      this.problems.set(null);
      this.notice.set(null);
      await this.load();
    }, KEYS);
  }

  async view(version: number): Promise<void> {
    if (this.wanted === version) {
      this.wanted = null;
      return this.viewed.set(null);
    }
    this.wanted = version;
    await this.page.attempt(async () => {
      try {
        const v = await this.api.version(version);
        if (this.wanted === version) this.viewed.set({ version, text: pretty(v.config) });
      } catch (e) {
        if (this.wanted !== version) return;
        this.wanted = this.viewed()?.version ?? null;
        throw e;
      }
    }, KEYS);
  }

  async restore(version: number): Promise<void> {
    const base = this.base();
    if (base === null) return;
    await this.page.change(async () => {
      const saved = await this.api.restore(base, version);
      this.problems.set(null);
      this.show(saved);
      this.notice.set('pageconfig.restored');
      await this.refreshVersions();
    }, KEYS);
  }

  private show(v: PageConfigVersion): void {
    this.base.set(v.version);
    this.text.set(pretty(v.config));
    this.confirming.set(null);
  }

  /** After a change that worked: a list that cannot be read again is a note, not a failed change. */
  private async refreshVersions(): Promise<void> {
    try {
      this.versions.set(await this.api.versions());
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) throw e;
      this.notice.set('pageconfig.listStale');
    }
  }

  private async load(): Promise<void> {
    const [live, versions] = await Promise.all([this.api.live(), this.api.versions()]);
    this.show(live);
    this.versions.set(versions);
  }
}
