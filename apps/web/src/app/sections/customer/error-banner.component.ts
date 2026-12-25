import { Component, input } from '@angular/core';
import { TranslatePipe } from '../../i18n/translate.pipe';

/** An error the customer can act on. Announced at once to screen readers. */
@Component({
  selector: 'app-error-banner',
  imports: [TranslatePipe],
  template: `@if (messageKey()) {<p class="cs-error" role="alert">{{ messageKey() | t }}</p>}`,
})
export class ErrorBannerComponent {
  readonly messageKey = input<string | null>(null);
}
