import { Component, inject, input, signal } from '@angular/core';
import { Router } from '@angular/router';
import { CustomerAuthService } from '../../auth/customer-auth.service';
import { CustomerLinksComponent } from '../../customer-extra/customer-links.component';
import { TranslatePipe } from '../../i18n/translate.pipe';
import { TenantContext, TenantService } from '../../tenant/tenant.service';
import { ConfigUnavailableError } from '../../tenant/api-config-source';
import { PageRendererComponent } from '../page-renderer.component';
import { isBrowser } from '../../core/shared';

/** A signed-in customer page. The page name comes from the route; its sections come from the tenant config. */
@Component({
  selector: 'app-customer-page',
  imports: [PageRendererComponent, TranslatePipe, CustomerLinksComponent],
  template: `
    @if (ctx(); as c) {
      @if (auth.signedIn()) {
        <app-customer-links />
        <app-page-renderer [config]="c.config" [page]="page()" />
      }
    } @else if (loaded()) {
      <p class="missing">{{ (unavailable() ? 'app.unavailable' : 'app.notFound') | t }}</p>
    }
  `,
  styles: `.missing { padding: 2rem; text-align: center; } app-customer-links { display: block; padding: 0.75rem 1rem; }`,
})
export class CustomerPageComponent {
  readonly page = input.required<string>();
  readonly ctx = signal<TenantContext | null>(null);
  readonly loaded = signal(false);
  readonly unavailable = signal(false);
  readonly auth = inject(CustomerAuthService);
  private readonly router = inject(Router);
  private readonly browser = isBrowser();

  constructor() {
    inject(TenantService)
      .load()
      .then((c) => {
        this.ctx.set(c);
        // Tokens live in the browser, so only the browser can decide the customer is signed out.
        if (this.browser && !this.auth.signedIn()) {
          void this.router.navigate(['/login'], { queryParams: { return: this.router.url } });
        }
      })
      .catch((error) => {
        this.unavailable.set(error instanceof ConfigUnavailableError);
        this.ctx.set(null);
      })
      .finally(() => this.loaded.set(true));
  }
}
