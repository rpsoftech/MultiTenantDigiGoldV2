import { afterNextRender, Component, computed, DestroyRef, effect, ElementRef, inject, input, signal, viewChild } from '@angular/core';
import { TenantConfig } from '@digigold/config-schema';
import { TranslatePipe } from '../i18n/translate.pipe';
import { PREVIEW_DRAFT, PREVIEW_READY } from './page-config-preview-messages';

const SIZES = { phone: { width: 360, height: 640 }, desktop: { width: 1280, height: 800 } };
type Size = keyof typeof SIZES;

/**
 * The draft as a visitor would see it, in a frame of its own: its styles and widths are those of a real window, and
 * none of them reach this page. The draft is handed to the frame inside the browser and never sent to the server.
 */
@Component({
  selector: 'app-page-config-preview',
  imports: [TranslatePipe],
  template: `
    <h2>{{ 'pageconfig.preview' | t }}</h2>
    <div class="sizes" role="group" [attr.aria-label]="'pageconfig.previewWidth' | t">
      @for (s of sizes; track s) {
        <button type="button" class="secondary" [attr.data-size]="s" [attr.aria-pressed]="size() === s" (click)="size.set(s)">
          {{ 'pageconfig.size.' + s | t }}
        </button>
      }
    </div>
    @if (stale()) {
      <p class="stale">{{ 'pageconfig.previewStale' | t }}</p>
    }
    <div class="stage" #stage [style.height.px]="frame().height * scale()">
      <iframe #view src="/admin/page-config/preview" sandbox="allow-scripts allow-same-origin" [title]="'pageconfig.previewTitle' | t"
        [style.width.px]="frame().width" [style.height.px]="frame().height" [style.transform]="'scale(' + scale() + ')'"></iframe>
    </div>
  `,
  styles: `
    :host { display: block; min-width: 0; }
    .sizes { display: flex; gap: 0.5rem; margin-bottom: 0.5rem; }
    .sizes button { margin: 0; }
    .sizes [aria-pressed='true'] { font-weight: 700; text-decoration: underline; }
    .stage { overflow: hidden; }
    iframe { border: 1px solid #888; box-sizing: border-box; transform-origin: top left; display: block; }
  `,
  host: { '(window:message)': 'receive($event)' },
})
export class PageConfigPreviewComponent {
  /** The last draft without problems, null until there is one. */
  readonly config = input.required<TenantConfig | null>();
  readonly page = input('home');
  /** The draft on screen has problems, so the preview is of an earlier one. */
  readonly stale = input(false);

  readonly sizes = Object.keys(SIZES) as Size[];
  readonly size = signal<Size>('phone');
  readonly frame = computed(() => SIZES[this.size()]);
  private readonly available = signal(0);
  /** A window wider than the room here is drawn smaller, so that its own width stays true. */
  readonly scale = computed(() => (this.available() ? Math.min(1, this.available() / this.frame().width) : 1));
  private readonly ready = signal(false);
  private readonly view = viewChild.required<ElementRef<HTMLIFrameElement>>('view');
  private readonly stage = viewChild.required<ElementRef<HTMLElement>>('stage');

  constructor() {
    effect(() => {
      const config = this.config();
      if (this.ready() && config) {
        this.view().nativeElement.contentWindow?.postMessage({ type: PREVIEW_DRAFT, config, page: this.page() }, location.origin);
      }
    });
    const destroyed = inject(DestroyRef);
    afterNextRender(() => {
      if (typeof ResizeObserver === 'undefined') return;
      const watch = new ResizeObserver(([entry]) => this.available.set(entry!.contentRect.width));
      watch.observe(this.stage().nativeElement);
      destroyed.onDestroy(() => watch.disconnect());
    });
  }

  /** The frame says when it can take a draft. Only the frame on this screen is listened to. */
  receive(e: MessageEvent): void {
    if (e.origin !== location.origin || e.source !== this.view().nativeElement.contentWindow) return;
    if (e.data?.type === PREVIEW_READY) this.ready.set(true);
  }
}
