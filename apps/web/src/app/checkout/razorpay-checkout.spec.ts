import { DOCUMENT } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { CHECKOUTS } from './payment-checkout';
import { RAZORPAY_SCRIPT, RazorpayCheckout, SCRIPT_TIMEOUT_MS } from './razorpay-checkout';

const request = { key: 'rzp_test_key', orderId: 'order_1', amountPaise: 500000, timeoutSeconds: 120 };

/** A stand-in page: records the script tag and the options the gateway's constructor was given. */
function page(view = true) {
  const scripts: any[] = [];
  const win: { Razorpay?: unknown } = {};
  const opened: any[] = [];
  const doc = {
    title: 'A Shop',
    defaultView: view ? win : null,
    createElement: () => ({ remove: vi.fn() }),
    head: { appendChild: (s: unknown) => scripts.push(s) },
    querySelectorAll: () => [],
  };
  const ready = () => {
    win.Razorpay = function (options: unknown) {
      return { open: () => opened.push(options) };
    };
    scripts.at(-1).onload();
  };
  TestBed.configureTestingModule({ providers: [{ provide: DOCUMENT, useValue: doc }] });
  return { checkout: TestBed.inject(RazorpayCheckout), scripts, opened, ready };
}
const tick = () => new Promise((r) => setTimeout(r));

describe('RazorpayCheckout', () => {
  it('is the checkout of the provider named razorpay', () => {
    expect(TestBed.inject(CHECKOUTS)['razorpay']).toBe(TestBed.inject(RazorpayCheckout));
  });

  it('loads the script on first use and opens with the server order', async () => {
    const p = page();
    expect(p.scripts).toHaveLength(0);
    const result = p.checkout.open(request);
    expect(p.scripts[0].src).toBe(RAZORPAY_SCRIPT);
    p.ready();
    await tick();
    const options = p.opened[0];
    expect(options).toMatchObject({ key: 'rzp_test_key', order_id: 'order_1', amount: 500000, currency: 'INR', timeout: 120 });
    options.handler({ razorpay_payment_id: 'pay_1', razorpay_signature: 'sig' });
    expect(await result).toEqual({ paid: true, paymentId: 'pay_1', signature: 'sig' });
  });

  it('reports a closed window as not paid and loads the script once', async () => {
    const p = page();
    const first = p.checkout.open(request);
    p.ready();
    await tick();
    p.opened[0].modal.ondismiss();
    expect(await first).toEqual({ paid: false });
    void p.checkout.open(request);
    await tick();
    expect(p.scripts).toHaveLength(1);
    expect(p.opened).toHaveLength(2);
  });

  it('gives up on a script that never answers, and tries again next time', async () => {
    vi.useFakeTimers();
    try {
      const p = page();
      let failed = false;
      p.checkout.open(request).catch(() => (failed = true));
      await vi.advanceTimersByTimeAsync(SCRIPT_TIMEOUT_MS - 1);
      expect(failed).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(failed).toBe(true);
      void p.checkout.open(request);
      expect(p.scripts).toHaveLength(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it('has no checkout without a window', async () => {
    const p = page(false);
    await expect(p.checkout.open(request)).rejects.toThrow('checkout unavailable');
    expect(p.scripts).toHaveLength(0);
  });

  it('fails when the script cannot load, and tries again next time', async () => {
    const p = page();
    const first = p.checkout.open(request);
    p.scripts[0].onerror();
    await expect(first).rejects.toThrow();
    void p.checkout.open(request);
    expect(p.scripts).toHaveLength(2);
  });
});
