/**
 * The idempotency key of one write the customer asked for. Sending the same values again keeps the key, so a retry
 * after a lost answer never makes a second request. A definite answer ends it.
 */
export class Intent {
  private current: { values: string; key: string } | null = null;

  constructor(private readonly newKey: () => string = () => crypto.randomUUID()) {}

  keyFor(values: unknown): string {
    const text = JSON.stringify(values);
    if (this.current?.values !== text) this.current = { values: text, key: this.newKey() };
    return this.current.key;
  }

  done(): void {
    this.current = null;
  }
}
