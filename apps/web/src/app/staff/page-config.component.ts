import { DatePipe } from '@angular/common';
import { afterNextRender, Component, computed, ElementRef, inject, Injector, linkedSignal, signal } from '@angular/core';
import { TenantConfig } from '@digigold/config-schema';
import { ApiError } from '../api/api-error';
import { TranslatePipe, TranslationService } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PageConfigApi, PageConfigVersion } from './page-config-api';
import { checkConfigText } from './page-config-check';
import { canonical } from './page-config-draft';
import { PageConfigEditorComponent } from './page-config-editor.component';
import { PageConfigMediaApi } from './page-config-media-api';
import { PageConfigPreviewComponent } from './page-config-preview.component';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

const KEYS = { version_conflict: 'error.pageConfigChanged', not_found: 'error.alreadyGone' };
const pretty = (v: unknown) => JSON.stringify(v, null, 2);

/**
 * The shop's pages: edited section by section or as raw JSON, previewed, saved, and put back to an older version. Both
 * views change the same draft, which stays in the browser until it is saved.
 */
@Component({
  selector: 'app-page-config',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent, PageConfigEditorComponent, PageConfigPreviewComponent],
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
          @if (dirty()) {
            <strong class="unsaved">{{ 'pageconfig.unsaved' | t }}</strong>
          }
        </p>
        <div class="views" role="group" [attr.aria-label]="'pageconfig.view.label' | t">
          <button type="button" class="secondary view-visual" [attr.aria-pressed]="mode() === 'visual'" (click)="showVisual()">
            {{ 'pageconfig.view.visual' | t }}
          </button>
          <button type="button" class="secondary view-json" [attr.aria-pressed]="mode() === 'json'" (click)="mode.set('json')">
            {{ 'pageconfig.view.json' | t }}
          </button>
        </div>
        <label for="page-name">{{ 'pageconfig.pageName' | t }}</label>
        <select id="page-name" (change)="pageName.set($any($event.target).value)">
          @for (name of pages(); track name) {
            <option [value]="name" [selected]="name === currentPage()" data-value>{{ name }}</option>
          }
        </select>
        <div class="work">
          <div class="edit">
            @if (mode() === 'visual' && draft(); as config) {
              <app-page-config-editor [config]="config" [page]="currentPage()" [revision]="revision()" [errors]="errors()"
                (changed)="editConfig($event)" />
            } @else {
              <label for="config-text">{{ 'pageconfig.json' | t }}</label>
              <textarea id="config-text" rows="24" spellcheck="false" autocomplete="off" [value]="text()" (input)="edit($any($event.target).value)"></textarea>
            }
            <button type="button" class="check-json" (click)="check()">{{ 'pageconfig.check' | t }}</button>
            <button type="button" class="secondary save" [disabled]="page.busy()" (click)="save()">{{ 'pageconfig.save' | t }}</button>
            <button type="button" class="secondary reload" [disabled]="page.busy()" (click)="reload()">{{ 'pageconfig.reload' | t }}</button>
          </div>
          <app-page-config-preview class="preview" [config]="previewConfig()" [page]="currentPage()" [stale]="!checked().ok" />
        </div>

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
    main.cs { max-width: 80rem; }
    .unsaved { display: inline-block; margin-left: 0.75rem; }
    .views { display: flex; gap: 0.5rem; }
    .views button { margin: 0; }
    .views [aria-pressed='true'] { font-weight: 700; text-decoration: underline; }
    .work { display: grid; grid-template-columns: minmax(0, 1fr); gap: 1.5rem; margin-top: 1rem; }
    @media (min-width: 64rem) {
      .work { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
      .preview { position: sticky; top: 0; align-self: start; }
    }
    textarea { display: block; width: 100%; font-family: monospace; }
    pre { overflow: auto; max-height: 20rem; border: 1px solid #ddd; padding: 0.5rem; }
  `,
  host: { '(window:beforeunload)': 'beforeUnload($event)' },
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
  readonly mode = signal<'visual' | 'json'>('visual');
  /** Counts the times the draft was replaced from outside the visual editor. */
  readonly revision = signal(0);
  readonly pageName = signal('home');
  /** What is saved on the server, to tell whether the draft differs from it. */
  private readonly saved = signal('');

  /** The draft as a document, null while it is not JSON. */
  readonly draft = computed(() => {
    try {
      const value: unknown = JSON.parse(this.text());
      return value as TenantConfig | null;
    } catch {
      return null;
    }
  });
  readonly checked = computed(() => checkConfigText(this.text()));
  readonly dirty = computed(() => this.base() !== null && (this.draft() === null || canonical(this.draft()) !== this.saved()));
  /** The last draft without problems: the preview never draws a broken one. */
  readonly previewConfig = linkedSignal<ReturnType<typeof checkConfigText>, TenantConfig | null>({
    source: this.checked,
    computation: (r, previous) => (r.ok ? (r.config as TenantConfig) : (previous?.value ?? null)),
  });
  readonly pages = computed(() => Object.keys(this.previewConfig()?.pages ?? {}));
  readonly currentPage = computed(() => (this.pages().includes(this.pageName()) ? this.pageName() : 'home'));
  /** What the schema, and the server after a refused save, say is wrong, for the fields of the visual editor. */
  readonly errors = computed(() => {
    const local = this.checked();
    const shown = this.problems();
    const server = shown?.key === 'pageconfig.refused' ? shown.details.flatMap((d) => d.replace(/^invalid config: /, '').split('; ')) : [];
    return [...(local.ok ? [] : local.details), ...server];
  });

  private readonly host: ElementRef<HTMLElement> = inject(ElementRef);
  private readonly injector = inject(Injector);
  private readonly words = inject(TranslationService);
  private readonly api = inject(PageConfigApi);
  private readonly media = inject(PageConfigMediaApi);
  /** The version last asked to be viewed: an answer for any other one is out of date. */
  private wanted: number | null = null;
  readonly page = staffPage('/admin/page-config');

  constructor() {
    if (!this.page.open()) return;
    void this.page.attempt(() => this.load());
    void this.media.refresh();
  }

  edit(value: string): void {
    this.text.set(value);
    this.problems.set(null);
    this.notice.set(null);
    this.confirming.set(null);
  }

  editConfig(config: TenantConfig): void {
    this.edit(pretty(config));
  }

  /** Text the visual editor cannot read stays in the JSON view, as it was typed, with what is wrong with it. */
  showVisual(): void {
    if (this.mode() === 'visual') return;
    const r = this.checked();
    if (!r.ok) return this.problems.set(r);
    this.problems.set(null);
    this.revision.update((n) => n + 1);
    this.mode.set('visual');
  }

  /** Asked by the router before this screen is left. */
  canLeave(): boolean {
    return !this.dirty() || window.confirm(this.words.translate('pageconfig.leaveConfirm'));
  }

  /** The browser's own question, for closing the tab or loading another address. */
  beforeUnload(event: Event): void {
    if (this.dirty()) event.preventDefault();
  }

  /** Puts the problems of the text on screen, or says it is fine. */
  check(): void {
    this.notice.set(null);
    const r = checkConfigText(this.text());
    this.problems.set(r.ok ? null : r);
    if (r.ok) this.notice.set('pageconfig.ok');
    else this.reveal(r.details);
  }

  async save(): Promise<void> {
    const base = this.base();
    if (base === null || this.page.busy()) return;
    this.notice.set(null);
    const sent = this.text();
    const r = checkConfigText(sent);
    if (!r.ok) {
      this.problems.set(r);
      return this.reveal(r.details);
    }
    this.problems.set(null);
    await this.page.change(async () => {
      let saved: PageConfigVersion;
      try {
        saved = await this.api.save(base, r.config);
      } catch (e) {
        // The api checks again, and its words name what it did not accept.
        if (!(e instanceof ApiError) || e.code !== 'invalid_config') throw e;
        this.problems.set({ key: 'pageconfig.refused', details: [e.message] });
        return this.reveal([e.message.replace(/^invalid config: /, '')]);
      }
      // What was typed while the save was on its way stays, as unsaved changes on top of the new version.
      if (this.text() === sent) this.show(saved);
      else this.keep(saved);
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
    this.keep(v);
    this.text.set(pretty(v.config));
    this.revision.update((n) => n + 1);
    this.confirming.set(null);
    // A version the current schema does not take can only be mended as text.
    if (!this.checked().ok) this.mode.set('json');
  }

  /** `v` is what the server has now. */
  private keep(v: PageConfigVersion): void {
    this.base.set(v.version);
    this.saved.set(canonical(v.config));
  }

  /** Brings the first field a problem is about into view. */
  private reveal(details: string[]): void {
    if (this.mode() !== 'visual') return;
    const page = /^pages\.(.+?)\.(sections|hidden)/.exec(details[0] ?? '')?.[1];
    if (page) this.pageName.set(page);
    afterNextRender(() => this.host.nativeElement.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus(), {
      injector: this.injector,
    });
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
