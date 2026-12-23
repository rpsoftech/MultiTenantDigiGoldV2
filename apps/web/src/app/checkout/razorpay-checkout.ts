import { DOCUMENT, inject, Injectable } from '@angular/core';
import type { CheckoutRequest, CheckoutResult, PaymentCheckout } from './payment-checkout';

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
@Injectable({ providedIn: 'root' })
export class RazorpayCheckout implements PaymentCheckout {
  private readonly document = inject(DOCUMENT);
  private loading: Promise<void> | null = null;

  async open(req: CheckoutRequest): Promise<CheckoutResult> {
    const view = this.document.defaultView as RazorpayWindow | null;
    if (!view) throw new Error('checkout unavailable'); // no window: rendering on the server
    await this.load(view);
    const Checkout = view.Razorpay!;
    return new Promise((resolve) => {
      new Checkout({
        key: req.key,
        order_id: req.orderId,
        amount: req.amountPaise,
        currency: 'INR',
        name: this.document.title,
        timeout: req.timeoutSeconds,
        handler: (r: RazorpayResponse) => resolve({ paid: true, paymentId: r.razorpay_payment_id, signature: r.razorpay_signature }),
        modal: { ondismiss: () => resolve({ paid: false }) },
      }).open();
    });
  }

  private load(view: RazorpayWindow): Promise<void> {
    if (view.Razorpay) return Promise.resolve();
    this.loading ??= new Promise<void>((resolve, reject) => {
      const script = this.document.createElement('script');
      const fail = () => {
        clearTimeout(timer);
        this.loading = null; // the next attempt loads it again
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
      this.document.head.appendChild(script);
    });
    return this.loading;
  }
}
