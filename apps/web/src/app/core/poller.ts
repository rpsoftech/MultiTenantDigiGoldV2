export const POLL_MS = 10_000;
export const POLL_MAX_MS = 60_000;

/**
 * Runs a task again and again while the page is visible: the next run is timed from the end of the last one, so two never
 * overlap. It waits longer after each failure, stops while the tab is hidden and runs at once when it is shown again.
 * Browser only.
 */
export class Poller {
  private timer: ReturnType<typeof setTimeout> | undefined;
  private running = false;
  private again = false;
  private stopped = false;
  private failures = 0;
  private readonly onVisibility = () => {
    if (this.doc.hidden) clearTimeout(this.timer);
    else void this.run();
  };

  constructor(
    private readonly task: () => Promise<void>,
    private readonly doc: Document,
  ) {
    doc.addEventListener('visibilitychange', this.onVisibility);
  }

  /** Run now. While a run is in flight, one more follows it instead of a second one beside it. */
  async run(): Promise<void> {
    if (this.stopped) return;
    clearTimeout(this.timer);
    if (this.running) {
      this.again = true;
      return;
    }
    this.running = true;
    try {
      await this.task();
      this.failures = 0;
    } catch {
      this.failures++;
    }
    this.running = false;
    if (this.stopped || this.doc.hidden) return;
    const wait = this.again ? 0 : Math.min(POLL_MS * 2 ** this.failures, POLL_MAX_MS);
    this.again = false;
    this.timer = setTimeout(() => void this.run(), wait);
  }

  stop(): void {
    this.stopped = true;
    clearTimeout(this.timer);
    this.doc.removeEventListener('visibilitychange', this.onVisibility);
  }
}
