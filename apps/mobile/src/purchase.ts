import { Api, ApiError } from './api';
import { PaymentCheckout } from './checkout';

export interface Quote {
  uuid: string;
  metal: string;
  final_rate_paise_g: number;
  gst_paise_g: number;
  amount_paise: number;
  quantity_mg: number;
  created_at: string;
  expires_at: string;
  expired: boolean;
}

export interface Purchase {
  uuid: string;
  state: 'awaiting_payment' | 'paid' | 'expired' | 'refund_pending' | 'refunded' | 'refund_failed';
  metal: string;
  amount_paise: number;
  quantity_mg: number;
  rate_paise_g: number;
  lock_expires_at: string;
  created_at: string;
  provider: string;
  order_id?: string;
  checkout_key?: string;
}

interface Proof {
  payment_id: string;
  signature: string;
}

/** One price the customer asked for, and whatever was bought with it. */
export interface Attempt {
  quote: Quote;
  /** The idempotency key of the purchase made from this quote. A retry reuses it. */
  key: string;
  /** When the lock runs out on this device's clock. The lock's length is the server's. */
  deadline: number;
  /** When the purchase was first asked for: a retry gets the lock that call made. */
  startedAt: number | null;
  purchase: Purchase | null;
  /** The checkout reported a payment that the server has not yet settled. */
  proof: Proof | null;
  /** The checkout was opened: money may have left, even when the app was not told. */
  opened: boolean;
  /** The last status check found nothing new. */
  unchanged: boolean;
  notPaid: boolean;
  /** This price cannot be paid: the shop takes no online payment, or the price moved. */
  blocked: boolean;
  /** The server refused the checkout's proof: sending it again cannot help. */
  rejected: boolean;
  lapsed: boolean;
  balanceMg: number | null;
}

/**
 * An online purchase. The server prices everything: a quote is asked for, a purchase made from it (the server locks its
 * own price again), the server's gateway order is handed to the checkout, and only the server says whether a payment
 * counted. Nothing here multiplies, rounds or sums a price. It outlives the screen that shows it, so that leaving the
 * screen never starts a second purchase for the same price.
 */
export class PurchaseFlow {
  attempt: Attempt | null = null;
  busy = false;
  /** The gateway's window is open, over whatever screen is showing. */
  paying = false;
  /** What went wrong last, for the screen to explain. */
  error: unknown = null;
  private owner: string | null = null;
  /** Raised by `reset`: an answer that arrives for an earlier customer or price is dropped. */
  private turn = 0;
  private listener: () => void = () => undefined;

  constructor(
    private readonly api: Api,
    private readonly checkouts: Record<string, PaymentCheckout>,
    private readonly now: () => number = Date.now,
  ) {}

  /** The screen now showing. There is only ever one. */
  watch(listener: () => void): void {
    this.listener = listener;
  }

  /** Forgets a purchase that another customer started on this device. */
  ownedBy(customer: string | null): void {
    // An id learned late (the session did not name one before) is the same customer, whose payment must be kept.
    if (this.owner !== null && this.owner !== customer) this.reset();
    this.owner = customer;
  }

  reset(): void {
    this.turn++;
    this.attempt = null;
    this.busy = false;
    this.paying = false;
    this.error = null;
    this.listener();
  }

  /** Where the money ended up, once the server knows. A lapsed, unpaid order shows as an expired price instead. */
  get settled(): Exclude<Purchase['state'], 'awaiting_payment' | 'expired'> | null {
    const state = this.attempt?.purchase?.state;
    return state && state !== 'awaiting_payment' && state !== 'expired' ? state : null;
  }

  /** Milliseconds left of the server's lock. */
  get left(): number {
    const a = this.attempt;
    if (!a || a.lapsed) return 0;
    return Math.max(0, a.deadline - this.now());
  }

  async quote(metal: string, amountPaise: number): Promise<void> {
    await this.run(async (current) => {
      // Timed from before the call, so that the countdown never outlasts the server's lock.
      const asked = this.now();
      const quote = (await this.api.authed('/v1/quotes', { method: 'POST', body: { metal, amount_paise: amountPaise } })) as Quote;
      if (!current()) return;
      const length = Date.parse(quote.expires_at) - Date.parse(quote.created_at);
      if (!Number.isFinite(length)) throw new ApiError(0, 'bad_answer');
      this.attempt = {
        quote,
        key: crypto.randomUUID(),
        deadline: asked + length,
        startedAt: null,
        purchase: null,
        proof: null,
        opened: false,
        unchanged: false,
        notPaid: false,
        blocked: false,
        rejected: false,
        lapsed: quote.expired,
        balanceMg: null,
      };
    });
  }

  /** Start the purchase (once per quote) and open the shop's checkout for it. */
  async pay(): Promise<void> {
    const a = this.attempt;
    if (!a || this.left <= 0 || a.blocked || a.proof || this.settled) return;
    await this.run(async (current) => {
      a.notPaid = false;
      a.unchanged = false;
      // After a first try the server is asked again: the order may have been paid meanwhile, from another app.
      const p = a.purchase ? (a.opened ? await this.read(a.purchase.uuid) : a.purchase) : await this.start(a);
      if (!current()) return;
      if (p.state !== 'awaiting_payment') return this.show(a, p);
      const checkout = this.checkouts[p.provider];
      if (!checkout || !p.order_id || !p.checkout_key) {
        a.blocked = true;
        throw new ApiError(0, 'payment_provider_unavailable');
      }
      // Whole seconds left of the server's lock. This is time, never money.
      const seconds = Math.floor(this.left / 1000);
      if (seconds <= 0) {
        a.lapsed = true;
        return;
      }
      let result;
      const openedBefore = a.opened;
      try {
        a.opened = true;
        this.paying = true;
        result = await checkout.open({ key: p.checkout_key, orderId: p.order_id, amountPaise: p.amount_paise, timeoutSeconds: seconds, wanted: current });
      } catch {
        a.opened = openedBefore;
        throw new ApiError(0, 'checkout_failed');
      } finally {
        if (current()) this.paying = false;
      }
      if (!current()) return;
      if (!result.paid) {
        a.notPaid = true;
        // A payment approved in another app can arrive although the window was closed.
        return this.show(a, await this.read(p.uuid));
      }
      a.proof = { payment_id: result.paymentId, signature: result.signature };
      this.listener();
      await this.show(a, await this.confirm(p.uuid, a.proof));
    });
  }

  /** Ask again about a payment that may have been made. Safe to repeat: the server credits it once. */
  async check(): Promise<void> {
    const a = this.attempt;
    const p = a?.purchase;
    if (!a || !p) return;
    // A refused proof is not sent again; the gateway's own notice to the server may still have settled it.
    await this.run(async () => {
      a.unchanged = false;
      await this.show(a, await (a.proof && !a.rejected ? this.confirm(p.uuid, a.proof) : this.read(p.uuid)));
      a.unchanged = a.purchase?.state === 'awaiting_payment' || a.purchase?.state === 'expired';
    });
  }

  /** One call at a time. A failure is kept for the screen, unless the customer has moved on. */
  private async run(work: (current: () => boolean) => Promise<void>): Promise<void> {
    if (this.busy) return;
    const turn = this.turn;
    const current = () => turn === this.turn;
    this.busy = true;
    this.error = null;
    this.listener();
    try {
      await work(current);
    } catch (error) {
      if (!current()) return;
      this.fail(error);
      throw error;
    } finally {
      if (current()) {
        this.busy = false;
        this.listener();
      }
    }
  }

  private async start(a: Attempt): Promise<Purchase> {
    const q = a.quote;
    a.startedAt ??= this.now();
    let p: Purchase;
    try {
      p = (await this.api.authed('/v1/purchases', {
        method: 'POST',
        body: { metal: q.metal, amount_paise: q.amount_paise, displayed_rate_paise_g: q.final_rate_paise_g },
        key: a.key,
      })) as Purchase;
    } catch (error) {
      // A server that holds no shop credentials at all leaves the purchase routes out.
      if (error instanceof ApiError && error.status === 404) throw new ApiError(404, 'payment_not_configured');
      throw error;
    }
    const length = Date.parse(p.lock_expires_at) - Date.parse(p.created_at);
    if (!Number.isFinite(length)) throw new ApiError(0, 'bad_answer');
    // The server locks the price again for the purchase, and that lock is the one that counts from here.
    a.deadline = a.startedAt + length;
    a.purchase = p;
    return p;
  }

  private read(uuid: string): Promise<Purchase> {
    return this.api.authed(`/v1/purchases/${encodeURIComponent(uuid)}`) as Promise<Purchase>;
  }

  private confirm(uuid: string, proof: Proof): Promise<Purchase> {
    return this.api.authed(`/v1/purchases/${encodeURIComponent(uuid)}/confirm`, { method: 'POST', body: proof }) as Promise<Purchase>;
  }

  private async show(a: Attempt, p: Purchase): Promise<void> {
    // An answer for a price that `reset` dropped: nothing to record, and no balance to ask for.
    if (this.attempt !== a) return;
    a.purchase = p;
    if (p.state === 'expired') a.lapsed = true;
    if (p.state !== 'paid') return;
    try {
      const balance = (await this.api.authed('/v1/wallet/balance')) as { gold_mg?: unknown; silver_mg?: unknown };
      const mg = p.metal === 'gold' ? balance.gold_mg : balance.silver_mg;
      if (typeof mg === 'number') a.balanceMg = mg;
    } catch (error) {
      console.error(error); // paid either way; the balance has its own screen
    }
  }

  private fail(error: unknown): void {
    this.error = error;
    const a = this.attempt;
    if (!a || !(error instanceof ApiError)) return;
    // Both the quote and the purchase's lock answer 410 when they have run out.
    if (error.status === 410 || error.code === 'quote_expired') a.lapsed = true;
    if (error.code === 'bad_payment_proof') a.rejected = true;
    if (['payment_not_configured', 'payment_provider_unavailable', 'price_moved'].includes(error.code)) a.blocked = true;
  }
}
