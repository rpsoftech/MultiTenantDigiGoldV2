import { Injectable, signal } from '@angular/core';

export type ActingPhase = 'none' | 'acting' | 'over';

/**
 * A platform user acting as this shop in this page. The token is kept in a private field only: never in web storage,
 * a cookie or the address, so a reload or a closed tab ends it here. Once it was used, this page never goes back to a
 * stored staff sign in.
 */
@Injectable({ providedIn: 'root' })
export class ActingSession {
  private value: string | null = null;
  private deadline = 0;
  private timer?: ReturnType<typeof setInterval>;
  private readonly state = signal<ActingPhase>('none');
  private readonly left = signal(0);
  private readonly name = signal('');
  private readonly cause = signal<'ended' | 'expired'>('ended');

  readonly phase = this.state.asReadonly();
  readonly secondsLeft = this.left.asReadonly();
  readonly shop = this.name.asReadonly();
  /** Why it is over. */
  readonly over = this.cause.asReadonly();
  readonly engaged = () => this.state() !== 'none';

  begin(token: string, shop: string, seconds: number): void {
    if (this.engaged()) return;
    this.value = token;
    this.deadline = Date.now() + seconds * 1000;
    this.name.set(shop);
    this.state.set('acting');
    this.tick();
    if (this.state() === 'acting') this.timer = setInterval(() => this.tick(), 1000);
  }

  /** Nothing past the time limit, even before the timer has noticed. */
  token(): string | null {
    return this.state() === 'acting' && Date.now() < this.deadline ? this.value : null;
  }

  stop(): void {
    if (this.state() !== 'acting') return;
    clearInterval(this.timer);
    this.cause.set(Date.now() >= this.deadline ? 'expired' : 'ended');
    this.value = null;
    this.left.set(0);
    this.state.set('over');
  }

  private tick(): void {
    const left = Math.ceil((this.deadline - Date.now()) / 1000);
    if (left <= 0) this.stop();
    else this.left.set(left);
  }
}
