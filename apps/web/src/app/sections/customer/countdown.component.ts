import { Component, DestroyRef, inject, input, OnInit, output, signal, computed } from '@angular/core';
import { NOW } from '../../core/clock';
import { isBrowser } from '../../core/shared';
import { TranslatePipe } from '../../i18n/translate.pipe';

/**
 * Counts down from a duration the server decided. Screen readers hear a polite message at 30 s,
 * 10 s and at zero, not every second. Time is never used to compute a price.
 */
@Component({
  selector: 'app-countdown',
  imports: [TranslatePipe],
  template: `
    <p class="countdown" role="timer" aria-live="off" aria-atomic="true">
      {{ labelKey() | t }} <strong>{{ display() }}</strong>
    </p>
    <p class="sr-only" role="status" aria-live="polite">{{ announceKey() | t }}</p>
  `,
})
export class CountdownComponent implements OnInit {
  readonly durationMs = input.required<number>();
  readonly labelKey = input('countdown.label');
  readonly expired = output<void>();

  private readonly now = inject(NOW);
  private readonly destroyRef = inject(DestroyRef);
  private readonly browser = isBrowser();
  private start = 0;
  private fired = false;
  private readonly left = signal<number | null>(null);

  readonly remainingMs = computed(() => this.left() ?? this.durationMs());
  readonly display = computed(() => {
    const s = Math.ceil(this.remainingMs() / 1000);
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
  });
  readonly announceKey = computed(() => {
    const s = Math.ceil(this.remainingMs() / 1000);
    if (this.left() === null) return '';
    if (s <= 0) return 'countdown.expired';
    if (s <= 10) return 'countdown.tenLeft';
    if (s <= 30) return 'countdown.thirtyLeft';
    return '';
  });

  ngOnInit(): void {
    if (!this.browser) return;
    this.start = this.now();
    this.tick();
    const id = setInterval(() => this.tick(), 250);
    this.destroyRef.onDestroy(() => clearInterval(id));
  }

  private tick(): void {
    const left = Math.max(0, this.durationMs() - (this.now() - this.start));
    this.left.set(left);
    if (left === 0 && !this.fired) {
      this.fired = true;
      this.expired.emit();
    }
  }
}
