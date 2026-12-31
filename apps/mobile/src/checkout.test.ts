// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { checkouts, RAZORPAY_SCRIPT, SCRIPT_TIMEOUT_MS } from './checkout';

const request = { key: 'rzp_test_key', orderId: 'order_1', amountPaise: 500000, timeoutSeconds: 120, wanted: () => true };

/** The script tag is recorded instead of fetched: nothing here reaches the gateway. */
function page() {
  const scripts: HTMLScriptElement[] = [];
  const opened: Record<string, any>[] = [];
  vi.spyOn(document.head, 'appendChild').mockImplementation((node) => (scripts.push(node as HTMLScriptElement), node));
  const ready = () => {
    (window as any).Razorpay = function (options: Record<string, unknown>) {
      return { open: () => opened.push(options) };
    };
    scripts.at(-1)!.onload!(new Event('load'));
  };
  return { checkout: checkouts(document)['razorpay']!, scripts, opened, ready };
}
const tick = () => new Promise((resolve) => setTimeout(resolve));

describe('gateway checkout', () => {
  afterEach(() => {
    delete (window as any).Razorpay;
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it('loads the script on first use and opens with the server order', async () => {
    const p = page();
    expect(p.scripts).toHaveLength(0);
    const result = p.checkout.open(request);
    expect(p.scripts[0]!.src).toBe(RAZORPAY_SCRIPT);
    p.ready();
    await tick();
    const options = p.opened[0]!;
    expect(options).toMatchObject({ key: 'rzp_test_key', order_id: 'order_1', amount: 500000, currency: 'INR', timeout: 120 });
    options['handler']({ razorpay_payment_id: 'pay_1', razorpay_signature: 'sig' });
    expect(await result).toEqual({ paid: true, paymentId: 'pay_1', signature: 'sig' });
  });

  it('reports a closed window as not paid and loads the script once', async () => {
    const p = page();
    const first = p.checkout.open(request);
    p.ready();
    await tick();
    p.opened[0]!['modal'].ondismiss();
    expect(await first).toEqual({ paid: false });
    void p.checkout.open(request);
    await tick();
    expect(p.scripts).toHaveLength(1);
    expect(p.opened).toHaveLength(2);
  });

  it('loads one script for two calls made before it arrives', () => {
    const p = page();
    void p.checkout.open(request);
    void p.checkout.open(request);
    expect(p.scripts).toHaveLength(1);
  });

  it('shows no window when it is no longer wanted by the time the script arrives', async () => {
    const p = page();
    let wanted = true;
    const result = p.checkout.open({ ...request, wanted: () => wanted });
    wanted = false;
    p.ready();
    expect(await result).toEqual({ paid: false });
    expect(p.opened).toHaveLength(0);
  });

  it('fails when the script cannot load, and tries again next time', async () => {
    const p = page();
    const first = p.checkout.open(request);
    p.scripts[0]!.onerror!(new Event('error'));
    await expect(first).rejects.toThrow('checkout script not loaded');
    void p.checkout.open(request);
    expect(p.scripts).toHaveLength(2);
  });

  it('gives up on a script that never answers', async () => {
    vi.useFakeTimers();
    const p = page();
    let failed = false;
    p.checkout.open(request).catch(() => (failed = true));
    await vi.advanceTimersByTimeAsync(SCRIPT_TIMEOUT_MS - 1);
    expect(failed).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(failed).toBe(true);
  });
});
