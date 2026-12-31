import { Component, inject, signal } from '@angular/core';
import { ConfigVersion, TenantConfig, VARIANTS } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';
import { PageRendererComponent } from '../sections/page-renderer.component';
import { CONFIG_SOURCE } from '../tenant/config-source';
import { TenantService } from '../tenant/tenant.service';

type Editable = 'header' | 'hero' | 'footer';

/**
 * Admin editor: shows the draft live, never touches what visitors see until publish.
 * Auth is added with the backend. Until then this route only runs against the mock source.
 */
@Component({
  selector: 'app-admin-preview',
  imports: [PageRendererComponent, TranslatePipe],
  template: `
    @if (notFound()) {
      <p class="missing" role="alert">{{ 'app.notFound' | t }}</p>
    }
    <div class="bar">
      <strong>{{ 'admin.title' | t }}</strong>
      @for (s of editable; track s) {
        <label>
          {{ 'admin.' + s | t }}
          <select [disabled]="!ready()" [value]="variantOf(s)" (change)="setVariant(s, $any($event.target).value)">
            @for (v of variants[s]; track v) {
              <option [value]="v">{{ v }}</option>
            }
          </select>
        </label>
      }
      <button type="button" class="save" [disabled]="!ready()" (click)="saveDraft()">{{ 'admin.saveDraft' | t }}</button>
      <button type="button" class="publish" [disabled]="!ready()" (click)="publish()">{{ 'admin.publish' | t }}</button>
      @if (message()) {
        <span class="msg" role="status">{{ message() | t }}</span>
      }
    </div>
    <p class="banner">{{ 'admin.draftBanner' | t }}</p>
    @if (draft(); as d) {
      <app-page-renderer [config]="d" />
    }
    <section class="versions">
      <h2>{{ 'admin.versions' | t }}</h2>
      <ul>
        @for (v of versions(); track v.version) {
          <li>
            {{ 'admin.version' | t }} {{ v.version }}
            @if (v.version === liveVersion()) {
              <em>{{ 'admin.live' | t }}</em>
            } @else {
              <button type="button" class="rollback" [disabled]="!ready()" (click)="rollback(v.version)">{{ 'admin.rollback' | t }}</button>
            }
          </li>
        }
      </ul>
    </section>
  `,
  styles: `
    .bar { display: flex; flex-wrap: wrap; gap: 1rem; align-items: center; padding: 0.75rem 1rem; background: #222; color: #fff; }
    .banner { margin: 0; padding: 0.5rem 1rem; background: #fff3cd; }
    .versions { padding: 1rem; }
    .missing { padding: 2rem; text-align: center; }
  `,
})
export class AdminPreviewComponent {
  private readonly source = inject(CONFIG_SOURCE);
  private readonly tenant = inject(TenantService);

  readonly editable: Editable[] = ['header', 'hero', 'footer'];
  readonly variants = VARIANTS;
  readonly draft = signal<TenantConfig | null>(null);
  readonly versions = signal<ConfigVersion[]>([]);
  readonly liveVersion = signal(0);
  readonly message = signal('');
  readonly notFound = signal(false);
  readonly ready = signal(false);
  private tenantId: string | null = null;

  constructor() {
    this.init();
  }

  private async init(): Promise<void> {
    try {
      this.tenantId = await this.tenant.tenantId();
      if (!this.tenantId) {
        this.notFound.set(true);
        return;
      }
      await this.refresh();
      this.ready.set(this.draft() !== null);
    } catch {
      this.notFound.set(true);
      this.message.set('admin.error');
    }
  }

  private async refresh(): Promise<void> {
    if (!this.tenantId) return;
    this.draft.set(await this.source.getDraft(this.tenantId));
    const all = await this.source.listVersions(this.tenantId);
    this.versions.set(all);
    this.liveVersion.set(all.length ? all[all.length - 1]!.version : 0);
  }

  variantOf(type: Editable): string {
    return this.draft()?.pages['home']?.sections.find((s) => s.type === type)?.variant ?? '';
  }

  /** Change a variant in the in-page draft only. Nothing is stored until saved. */
  setVariant(type: Editable, variant: string): void {
    const d = this.draft();
    if (!d) return;
    const next = JSON.parse(JSON.stringify(d)) as TenantConfig;
    for (const s of next.pages['home']?.sections ?? []) {
      if (s.type === type) (s as { variant: string }).variant = variant;
    }
    this.draft.set(next);
  }

  async saveDraft(): Promise<void> {
    await this.run(async (id, d) => this.source.saveDraft(id, d), 'admin.saved');
  }

  async publish(): Promise<void> {
    await this.run(async (id, d) => {
      await this.source.saveDraft(id, d);
      await this.source.publish(id);
    }, 'admin.published');
  }

  async rollback(version: number): Promise<void> {
    await this.run(async (id) => void (await this.source.rollback(id, version)), 'admin.rolledBack');
  }

  private async run(action: (id: string, draft: TenantConfig) => Promise<void>, ok: string): Promise<void> {
    const id = this.tenantId;
    const draft = this.draft();
    if (!id || !draft) {
      this.message.set('admin.error');
      return;
    }
    try {
      await action(id, draft);
      await this.refresh();
      this.message.set(ok);
    } catch {
      this.message.set('admin.error');
    }
  }
}
