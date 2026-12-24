/** What the gateway's checkout needs. Every value is the server's; the app adds none of its own. */
export interface CheckoutRequest {
  key: string;
  orderId: string;
  amountPaise: number;
  /** The checkout closes itself after this long, so a payment is not started after the price lock. */
  timeoutSeconds: number;
  /** Asked just before the window is shown: false when the customer has signed out or moved on meanwhile. */
  wanted: () => boolean;
}

export type CheckoutResult = { paid: true; paymentId: string; signature: string } | { paid: false };

/** The checkout of one payment gateway. It rejects when the checkout cannot be opened. */
export interface PaymentCheckout {
  open(request: CheckoutRequest): Promise<CheckoutResult>;
}

export const RAZORPAY_SCRIPT = 'https://checkout.razorpay.com/v1/checkout.js';
/** A script that neither loads nor fails is given up after this long. */
export const SCRIPT_TIMEOUT_MS = 15_000;

interface RazorpayResponse {
  razorpay_payment_id: string;
  razorpay_signature: string;
}
type RazorpayWindow = Window & { Razorpay?: new (options: Record<string, unknown>) => { open(): void } };

/**
 * The hosted checkout of the shop's own gateway account. Its script is loaded only when a customer pays. Card and bank
 * details are typed into the gateway's window and never pass through this app.
 */
export function razorpayCheckout(doc: Document): PaymentCheckout {
  let loading: Promise<void> | null = null;
  const load = (view: RazorpayWindow): Promise<void> => {
    if (view.Razorpay) return Promise.resolve();
    loading ??= new Promise<void>((resolve, reject) => {
      const script = doc.createElement('script');
      const fail = () => {
        clearTimeout(timer);
        loading = null; // the next attempt loads it again
        script.remove();
        reject(new Error('checkout script not loaded'));
      };
      const timer = setTimeout(fail, SCRIPT_TIMEOUT_MS);
      script.src = RAZORPAY_SCRIPT;
      script.onload = () => {
        if (!view.Razorpay) return fail();
        clearTimeout(timer);
        resolve();
      };
      script.onerror = fail;
      doc.head.appendChild(script);
    });
    return loading;
  };

  return {
    async open(request) {
      const view = doc.defaultView as RazorpayWindow | null;
      if (!view) throw new Error('checkout unavailable');
      await load(view);
      if (!request.wanted()) return { paid: false };
      const Checkout = view.Razorpay!;
      return new Promise((resolve) => {
        new Checkout({
          key: request.key,
          order_id: request.orderId,
          amount: request.amountPaise,
          currency: 'INR',
          name: doc.title,
          timeout: request.timeoutSeconds,
          handler: (r: RazorpayResponse) => resolve({ paid: true, paymentId: r.razorpay_payment_id, signature: r.razorpay_signature }),
          modal: { ondismiss: () => resolve({ paid: false }) },
        }).open();
      });
    },
  };
}

/** Checkouts by the provider name the server puts on a purchase. */
export const checkouts = (doc: Document): Record<string, PaymentCheckout> => ({ razorpay: razorpayCheckout(doc) });
