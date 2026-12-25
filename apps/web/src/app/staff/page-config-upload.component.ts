import { Component, inject, input, output, signal } from '@angular/core';
import { ApiError, errorKey } from '../api/api-error';
import { TranslatePipe } from '../i18n/translate.pipe';
import { PageConfigMediaApi } from './page-config-media-api';

const KEYS: Record<string, string> = {
  image_too_large: 'pageconfig.upload.tooLarge',
  not_an_image: 'pageconfig.upload.notImage',
  image_dimensions: 'pageconfig.upload.dimensions',
  media_limit: 'pageconfig.upload.full',
  rate_limited: 'pageconfig.upload.tooMany',
  upload_off: 'pageconfig.upload.off',
};

/** Uploads one picture for a field that takes a link, and hands the link to the field. The draft is not saved. */
@Component({
  selector: 'app-page-config-upload',
  imports: [TranslatePipe],
  template: `
    <label [for]="inputId()">{{ label() | t }}</label>
    <input type="file" [id]="inputId()" class="upload" accept="image/png,image/jpeg,image/webp" [disabled]="part() !== null"
      [attr.aria-describedby]="inputId() + '-note'" (change)="pick($any($event.target))" />
    <p class="hint">{{ 'pageconfig.upload.help' | t }}</p>
    @if (part(); as done) {
      <progress [value]="done" max="1" [attr.aria-label]="'pageconfig.upload.sending' | t"></progress>
    }
    <div [id]="inputId() + '-note'">
      @if (error(); as key) {
        <p class="err" role="alert">{{ key | t }}</p>
      }
      <p class="done" aria-live="polite">{{ sent() ? ('pageconfig.upload.done' | t) : '' }}</p>
    </div>
  `,
  styles: `
    :host { display: block; margin-top: 0.5rem; }
    input, progress { display: block; max-width: 100%; }
    .hint, .done, .err { margin: 0.25rem 0 0; font-size: 0.875rem; }
    .hint { color: #555; }
    .err { color: #b00020; }
  `,
})
export class PageConfigUploadComponent {
  readonly inputId = input.required<string>();
  /** Translation key of the label. */
  readonly label = input.required<string>();
  readonly uploaded = output<string>();

  /** How much has been sent, from 0 to 1, or null when nothing is on its way. */
  readonly part = signal<number | null>(null);
  readonly error = signal<string | null>(null);
  readonly sent = signal(false);
  private readonly api = inject(PageConfigMediaApi);

  async pick(field: HTMLInputElement): Promise<void> {
    const file = field.files?.[0];
    // Emptied, so that choosing the same file again is a change too.
    field.value = '';
    if (!file || this.part() !== null) return;
    this.sent.set(false);
    this.error.set(null);
    if (file.size > this.api.maxBytes()) return this.error.set('pageconfig.upload.tooLarge');
    // Above 0, so the bar shows before the first report.
    this.part.set(0.01);
    try {
      const url = await this.api.upload(file, (done) => this.part.set(Math.max(done, 0.01)));
      this.sent.set(true);
      this.uploaded.emit(url);
    } catch (e) {
      // A proxy or the server's body limit answers 413 without the code.
      this.error.set(e instanceof ApiError && e.status === 413 ? 'pageconfig.upload.tooLarge' : (e instanceof ApiError && KEYS[e.code]) || errorKey(e));
    } finally {
      this.part.set(null);
    }
  }
}
