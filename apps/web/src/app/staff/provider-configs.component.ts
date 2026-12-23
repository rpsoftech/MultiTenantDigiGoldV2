import { DatePipe } from '@angular/common';
import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { IntegrationsApi } from './integrations-api';
import { ProviderConfig, ProviderKind } from './integrations-types';
import { credentialsFrom, ProviderField, PROVIDERS } from './provider-fields';
import { StaffNavComponent } from './staff-nav.component';
import { staffPage } from './staff-page';

interface Draft {
  provider: string;
  /** What the owner is typing now. Never filled from the server, emptied once it is stored. */
  values: Record<string, string>;
}

const KINDS: ProviderKind[] = ['payment', 'whatsapp', 'sms', 'email', 'erp', 'vendor'];
const KEYS = { bad_request: 'error.invalidCredentialFields', not_found: 'error.alreadyGone' };

/** The shop's own accounts at its payment, messaging, ERP and vendor providers. Write only. */
@Component({
  selector: 'app-provider-configs',
  imports: [DatePipe, TranslatePipe, ErrorBannerComponent, StaffNavComponent],
  template: `
    <main class="cs">
      <app-staff-nav />
      <h1>{{ 'providers.title' | t }}</h1>
      <p>{{ 'providers.intro' | t }}</p>
      <app-error-banner [messageKey]="page.error()" />
      @if (configs(); as all) {
        @for (kind of kinds; track kind) {
          <section [attr.data-kind]="kind">
            <h2>{{ 'providers.kind.' + kind | t }}</h2>
            @if (slot(kind); as s) {
              <p class="state">
                @if (s.status === 'active') {
                  {{ 'providers.name.' + s.provider | t }} <span data-value>{{ s.hint }}</span> —
                  {{ 'providers.changed' | t }} <time>{{ s.rotated_at | date: 'd MMM y, HH:mm' : '+0530' }}</time>
                } @else {
                  {{ 'providers.revoked' | t }}
                }
              </p>
            } @else {
              <p class="state">{{ 'providers.notSet' | t }}</p>
            }
            @if (names(kind).length) {
              <form (submit)="$event.preventDefault(); save(kind)" novalidate>
                <label [for]="kind + '-provider'">{{ 'providers.provider' | t }}</label>
                <select [id]="kind + '-provider'" (change)="choose(kind, $any($event.target).value)">
                  @for (n of names(kind); track n) {
                    <option [value]="n" [selected]="n === draft(kind).provider">{{ 'providers.name.' + n | t }}</option>
                  }
                </select>
                @for (f of fields(kind); track f.name) {
                  <label [for]="kind + '-' + f.name">
                    {{ 'providers.field.' + f.name | t }}
                    @if (f.optional) {
                      <span>({{ 'providers.optional' | t }})</span>
                    }
                  </label>
                  <input [id]="kind + '-' + f.name" [type]="f.secret ? 'password' : 'text'" spellcheck="false"
                    [attr.autocomplete]="f.secret ? 'new-password' : 'off'" [value]="draft(kind).values[f.name] ?? ''"
                    (input)="type(kind, f.name, $any($event.target).value)" />
                }
                <app-error-banner [messageKey]="problem()?.kind === kind ? problem()!.key : null" />
                @if (saved() === kind) {
                  <p role="status">{{ 'providers.saved' | t }}</p>
                }
                <button type="submit" [disabled]="page.busy()">
                  {{ (slot(kind)?.status === 'active' ? 'providers.replace' : 'providers.save') | t }}
                </button>
              </form>
            } @else {
              <p>{{ 'providers.none' | t }}</p>
            }
            @if (slot(kind)?.status === 'active') {
              @if (confirming() === kind) {
                <p>{{ 'providers.revokeHelp' | t }}</p>
                <button type="button" class="revoke-yes" [disabled]="page.busy()" (click)="revoke(kind)">
                  {{ 'providers.confirmRevoke' | t }}
                </button>
                <button type="button" class="secondary" (click)="confirming.set(null)">{{ 'admin.keep' | t }}</button>
              } @else {
                <button type="button" class="revoke" [disabled]="page.busy()" (click)="confirming.set(kind)">
                  {{ 'providers.revoke' | t }}
                </button>
              }
            }
          </section>
        }
      }
    </main>
  `,
})
export class ProviderConfigsComponent {
  readonly kinds = KINDS;
  readonly configs = signal<ProviderConfig[] | null>(null);
  readonly saved = signal<ProviderKind | null>(null);
  readonly confirming = signal<ProviderKind | null>(null);
  readonly problem = signal<{ kind: ProviderKind; key: string } | null>(null);
  private readonly drafts = signal<Partial<Record<ProviderKind, Draft>>>({});
  private readonly api = inject(IntegrationsApi);
  readonly page = staffPage('/admin/provider-configs');

  constructor() {
    if (this.page.open()) void this.load();
  }

  slot(kind: ProviderKind): ProviderConfig | undefined {
    return this.configs()?.find((c) => c.kind === kind);
  }

  names(kind: ProviderKind): string[] {
    return Object.keys(PROVIDERS[kind]);
  }

  draft(kind: ProviderKind): Draft {
    const stored = this.slot(kind)?.provider;
    const names = this.names(kind);
    return this.drafts()[kind] ?? { provider: stored && names.includes(stored) ? stored : (names[0] ?? ''), values: {} };
  }

  fields(kind: ProviderKind): ProviderField[] {
    return PROVIDERS[kind][this.draft(kind).provider] ?? [];
  }

  /** Another provider starts empty: what was typed belongs to the first one. */
  choose(kind: ProviderKind, provider: string): void {
    this.put(kind, { provider, values: {} });
  }

  type(kind: ProviderKind, name: string, value: string): void {
    const d = this.draft(kind);
    this.put(kind, { ...d, values: { ...d.values, [name]: value } });
  }

  async save(kind: ProviderKind): Promise<void> {
    if (this.page.busy()) return;
    const d = this.draft(kind);
    const credentials = credentialsFrom(this.fields(kind), d.values);
    this.saved.set(null);
    this.problem.set(credentials ? null : { kind, key: 'error.requiredFields' });
    if (!credentials) return;
    await this.page.change(async () => {
      const s = await this.api.setProviderConfig(kind, d.provider, credentials);
      this.put(kind, { provider: d.provider, values: {} });
      this.stored(s);
      this.saved.set(kind);
    }, KEYS);
    this.blame(kind);
  }

  async revoke(kind: ProviderKind): Promise<void> {
    if (this.page.busy()) return;
    this.saved.set(null);
    this.problem.set(null);
    await this.page.change(async () => {
      this.stored(await this.api.revokeProviderConfig(kind));
      this.confirming.set(null);
    }, KEYS);
    this.blame(kind);
  }

  /** Shows a failed change next to the kind it was made on, not at the top of a long page. */
  private blame(kind: ProviderKind): void {
    const key = this.page.error();
    if (!key) return;
    this.problem.set({ kind, key });
    this.page.error.set(null);
  }

  private stored(s: ProviderConfig): void {
    this.configs.update((all) => [...(all ?? []).filter((c) => c.kind !== s.kind), s]);
  }

  private put(kind: ProviderKind, draft: Draft): void {
    this.drafts.update((all) => ({ ...all, [kind]: draft }));
  }

  private load(): Promise<void> {
    return this.page.attempt(async () => this.configs.set(await this.api.providerConfigs()));
  }
}
