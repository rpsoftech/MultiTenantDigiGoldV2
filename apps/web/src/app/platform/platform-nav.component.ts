import { Component, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { TranslatePipe } from '../i18n/translate.pipe';
import { PlatformApi } from './platform-api';
import { PlatformAuthService } from './platform-auth.service';

/** Links between the platform screens, and sign out. */
@Component({
  selector: 'app-platform-nav',
  imports: [RouterLink, TranslatePipe],
  template: `
    <nav>
      <a routerLink="/platform">{{ 'platform.nav.tenants' | t }}</a> ·
      <a routerLink="/platform/tickets">{{ 'platform.nav.tickets' | t }}</a> ·
      <a routerLink="/platform/admins">{{ 'platform.nav.admins' | t }}</a>
      @if (auth.role(); as role) {
        <p>{{ 'platform.signedInAs' | t }} {{ 'platform.role.' + role | t }}</p>
        <button type="button" class="secondary logout" (click)="logout()">{{ 'platform.signOut' | t }}</button>
      }
    </nav>
  `,
})
export class PlatformNavComponent {
  readonly auth = inject(PlatformAuthService);
  private readonly api = inject(PlatformApi);
  private readonly router = inject(Router);

  async logout(): Promise<void> {
    await this.api.logout();
    await this.router.navigate(['/platform/login']);
  }
}
