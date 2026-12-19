import { Component, inject, signal } from '@angular/core';
import { TranslatePipe } from './i18n/translate.pipe';
import { PageRendererComponent } from './sections/page-renderer.component';
import { TenantContext, TenantService } from './tenant/tenant.service';

@Component({
  selector: 'app-home',
  imports: [PageRendererComponent, TranslatePipe],
  template: `
    @if (ctx(); as c) {
      <app-page-renderer [config]="c.config" />
    } @else if (loaded()) {
      <p class="missing">{{ 'app.notFound' | t }}</p>
    }
  `,
  styles: `.missing { padding: 2rem; text-align: center; }`,
})
export class HomeComponent {
  readonly ctx = signal<TenantContext | null>(null);
  readonly loaded = signal(false);

  constructor() {
    inject(TenantService)
      .load()
      .then((c) => this.ctx.set(c))
      .catch(() => this.ctx.set(null))
      .finally(() => this.loaded.set(true));
  }
}
