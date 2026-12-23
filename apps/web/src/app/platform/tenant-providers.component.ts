import { Component, inject, input, OnInit, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { ProviderConfig, ProviderKind } from '../staff/integrations-types';
import { credentialsFrom, ProviderField, PROVIDERS } from '../staff/provider-fields';
import { PlatformApi } from './platform-api';
import { PlatformNavComponent } from './platform-nav.component';
import { platformPage } from './platform-page';

const KEYS = { bad_request: 'error.invalidCredentialFields', not_found: 'error.alreadyGone' };
/** Kinds with at least one provider to choose. */
const KINDS = (Object.keys(PROVIDERS) as ProviderKind[]).filter((k) => Object.keys(PROVIDERS[k]).length);

/** A tenant's vendor and provider credentials (god users). Write only: nothing stored is ever shown. */
@Component({
  selector: 'app-platform-providers',
  imports: [RouterLink, TranslatePipe, ErrorBannerComponent, PlatformNavComponent],
  template: `
    <main class="cs">
      <app-platform-nav />
      <p><a [routerLink]="['/platform/tenants', tenant()]">{{ 'platform.back' | t }}</a></p>
      <h1>{{ 'platform.tenant.providers' | t }}</h1>
      <app-error-banner [messageKey]="page.error()" />
      @if (saved()) {
        <p role="status">{{ 'platform.saved' | t }}</p>
      }
      @if (configs(); as all) {
        <table class="cs-table">
          @for (c of all; track c.kind) {
            <tr [attr.data-row]="c.kind">
              <td>{{ 'providers.kind.' + c.kind | t }}</td>
              <td>{{ 'providers.name.' + c.provider | t }} <span data-value>{{ c.hint }}</span></td>
              <td>
                @if (c.status === 'active') {
                  <button type="button" class="revoke" [disabled]="page.busy()" (click)="revoke(c.kind)">{{ 'providers.revoke' | t }}</button>
                } @else {
                  {{ 'providers.revoked' | t }}
                }
              </td>
            </tr>
          }
        </table>
        <form (submit)="$event.preventDefault(); save()" novalidate>
          <label for="pv-kind">{{ 'platform.providers.kind' | t }}</label>
          <select id="pv-kind" (change)="chooseKind($any($event.target).value)">
            @for (k of kinds; track k) {
              <option [value]="k" [selected]="k === kind()">{{ 'providers.kind.' + k | t }}</option>
            }
          </select>
          <label for="pv-provider">{{ 'providers.provider' | t }}</label>
          <select id="pv-provider" (change)="chooseProvider($any($event.target).value)">
            @for (n of names(); track n) {
              <option [value]="n" [selected]="n === provider()">{{ 'providers.name.' + n | t }}</option>
            }
          </select>
          @for (f of fields(); track f.name) {
            <label [for]="'pv-' + f.name">{{ 'providers.field.' + f.name | t }}
              @if (f.optional) {
                <span>({{ 'providers.optional' | t }})</span>
              }
            </label>
            <input [id]="'pv-' + f.name" [type]="f.secret ? 'password' : 'text'" spellcheck="false"
              [attr.autocomplete]="f.secret ? 'new-password' : 'off'" [value]="values()[f.name] ?? ''"
              (input)="type(f.name, $any($event.target).value)" />
          }
          <button type="submit" [disabled]="page.busy()">{{ 'providers.save' | t }}</button>
        </form>
      }
    </main>
  `,
})
export class TenantProvidersComponent implements OnInit {
  readonly tenant = input.required<string>();
  readonly kinds = KINDS;
  readonly configs = signal<ProviderConfig[] | null>(null);
  readonly kind = signal<ProviderKind>('vendor');
  readonly provider = signal(Object.keys(PROVIDERS.vendor)[0]);
  readonly values = signal<Record<string, string>>({});
  readonly saved = signal(false);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);

  ngOnInit(): void {
    if (this.page.open()) void this.page.attempt(async () => this.configs.set(await this.api.providerConfigs(this.tenant())));
  }

  names(): string[] {
    return Object.keys(PROVIDERS[this.kind()]);
  }

  fields(): ProviderField[] {
    return PROVIDERS[this.kind()][this.provider()] ?? [];
  }

  chooseKind(kind: ProviderKind): void {
    this.kind.set(kind);
    this.chooseProvider(this.names()[0]);
  }

  /** Another provider starts empty: what was typed belongs to the first one. */
  chooseProvider(provider: string): void {
    this.provider.set(provider);
    this.values.set({});
    this.saved.set(false);
  }

  type(name: string, value: string): void {
    this.values.update((v) => ({ ...v, [name]: value }));
  }

  async save(): Promise<void> {
    const fields = this.fields();
    const credentials = credentialsFrom(fields, this.values());
    this.saved.set(false);
    if (!credentials) return this.page.error.set('error.requiredFields');
    await this.page.change(async () => {
      const sent = this.api.setProviderConfig(this.tenant(), this.kind(), this.provider(), credentials);
      // Secrets leave the form whether or not they were accepted.
      this.stored(await sent.finally(() => fields.filter((f) => f.secret).forEach((f) => this.type(f.name, ''))));
      this.values.set({});
      this.saved.set(true);
    }, KEYS);
  }

  async revoke(kind: ProviderKind): Promise<void> {
    this.saved.set(false);
    await this.page.change(async () => this.stored(await this.api.revokeProviderConfig(this.tenant(), kind)), KEYS);
  }

  private stored(c: ProviderConfig): void {
    this.configs.update((all) => [...(all ?? []).filter((x) => x.kind !== c.kind), c]);
  }
}
