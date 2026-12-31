import { inject, InjectionToken } from '@angular/core';
import { RazorpayCheckout } from './razorpay-checkout';

/** What the gateway's checkout needs. Every value is the server's; the browser adds none of its own. */
export interface CheckoutRequest {
  key: string;
  orderId: string;
  amountPaise: number;
  /** The checkout closes itself after this long, so a payment is not started after the price lock. */
  timeoutSeconds: number;
}

export type CheckoutResult = { paid: true; paymentId: string; signature: string } | { paid: false };

/** The checkout of one payment gateway. It rejects when the checkout cannot be opened. */
export interface PaymentCheckout {
  open(req: CheckoutRequest): Promise<CheckoutResult>;
}

/** Checkouts by the provider name the server puts on a purchase. */
export const CHECKOUTS = new InjectionToken<Record<string, PaymentCheckout>>('CHECKOUTS', {
  providedIn: 'root',
  factory: () => ({ razorpay: inject(RazorpayCheckout) }),
});
