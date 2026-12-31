import { DatePipe } from '@angular/common';
import { Component, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { ApiError } from '../api/api-error';
import { ErrorBannerComponent } from '../sections/customer/error-banner.component';
import { PlatformApi } from './platform-api';
import { PlatformAuthService } from './platform-auth.service';
import { platformPage } from './platform-page';

/** Links between the platform screens, sign out, and the running impersonation on every screen. */
@Component({
  selector: 'app-platform-nav',
  imports: [DatePipe, RouterLink, TranslatePipe, ErrorBannerComponent],
  template: `
    <nav>
      <a routerLink="/platform">{{ 'platform.nav.tenants' | t }}</a> ·
      <a routerLink="/platform/tickets">{{ 'platform.nav.tickets' | t }}</a> ·
      <a routerLink="/platform/admins">{{ 'platform.nav.admins' | t }}</a>
      @if (auth.role() === 'god') {
        · <a routerLink="/platform/terms">{{ 'platform.nav.terms' | t }}</a>
        · <a routerLink="/platform/audit">{{ 'platform.nav.audit' | t }}</a>
      }
      · <a routerLink="/platform/password">{{ 'password.title' | t }}</a>
      @if (auth.role(); as role) {
        <p>{{ 'platform.signedInAs' | t }} {{ 'platform.role.' + role | t }}</p>
        <button type="button" class="secondary logout" (click)="logout()">{{ 'platform.signOut' | t }}</button>
      }
    </nav>
    @if (auth.grant(); as g) {
      <div class="grant" role="status">
        <p>{{ 'platform.impersonate.running' | t }} <time>{{ g.access_expires_at | date: 'HH:mm' : '+0530' }}</time></p>
        <p><a [routerLink]="['/platform/tenants', g.tenant]">{{ 'platform.impersonate.tenant' | t }}</a></p>
        <app-error-banner [messageKey]="page.error()" />
        <button type="button" class="end" [disabled]="page.busy()" (click)="end()">{{ 'platform.impersonate.end' | t }}</button>
      </div>
    }
  `,
})
export class PlatformNavComponent {
  readonly auth = inject(PlatformAuthService);
  readonly page = platformPage();
  private readonly api = inject(PlatformApi);
  private readonly router = inject(Router);

  async end(): Promise<void> {
    const g = this.auth.grant();
    if (!g) return;
    await this.page.change(async () => {
      try {
        await this.api.endImpersonation(g.uuid);
      } catch (e) {
        // Already over on the server: nothing left to end.
        if (!(e instanceof ApiError) || e.code !== 'not_found') throw e;
      }
      this.auth.setGrant(null);
    });
  }

  async logout(): Promise<void> {
    await this.api.logout();
    await this.router.navigate(['/platform/login']);
  }
}
