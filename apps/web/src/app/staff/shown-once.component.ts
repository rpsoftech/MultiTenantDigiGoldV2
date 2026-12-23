import { Component, input, output } from '@angular/core';
import { TranslatePipe } from '../i18n/translate.pipe';

/** A new key or signing secret. The server never sends it again, so it stays until the owner says it is saved. */
@Component({
  selector: 'app-shown-once',
  imports: [TranslatePipe],
  template: `
    <div class="once" role="status">
      <h2>{{ titleKey() | t }}</h2>
      <p>{{ 'admin.shownOnce' | t }}</p>
      <p><code data-value>{{ value() }}</code></p>
      <button type="button" class="stored" (click)="stored.emit()">{{ 'admin.stored' | t }}</button>
    </div>
  `,
  styles: `
    .once { border: 2px solid var(--primary, #b8860b); border-radius: 4px; padding: 0 1rem 1rem; }
    code { overflow-wrap: anywhere; user-select: all; }
  `,
})
export class ShownOnceComponent {
  readonly titleKey = input.required<string>();
  readonly value = input.required<string>();
  readonly stored = output<void>();
}
