// The stand-in payment gateway, seen from the tests: the shop's keys for it, and the checkout in the browser.
import { createHmac } from 'node:crypto';
import { call } from './api.mjs';
import { signInStaff } from './staff.mjs';

// Test values, the same as in gateway/compose.yml.
export const KEY_ID = 'rzp_test_e2e';
const KEY_SECRET = 'browser-test-gateway-secret';
const PATH = '/v1/admin/provider-configs/payment';

export async function connectGateway() {
  const { access_token: token } = await signInStaff();
  const credentials = { key_id: KEY_ID, key_secret: KEY_SECRET };
  await call('PUT', PATH, { token, body: { provider: 'razorpay', credentials } });
}

/** Other tests expect a shop that takes no online payment, so every test that connects one disconnects it. */
export async function disconnectGateway() {
  const { access_token: token } = await signInStaff();
  await call('DELETE', PATH, { token });
}

/**
 * Serves a stand-in for the gateway's checkout script. `decide` is given what the app opened the checkout with and
 * says what the customer does: 'pay', 'dismiss', or 'forge' (a proof the shop's secret never signed).
 */
export async function standInCheckout(page, decide) {
  await page.exposeFunction('standInCheckout', (options) => {
    const choice = decide(options);
    if (choice === 'dismiss') return null;
    const payment = `pay_${options.order_id}`;
    const signature = createHmac('sha256', choice === 'forge' ? 'not the secret' : KEY_SECRET)
      .update(`${options.order_id}|${payment}`)
      .digest('hex');
    return { razorpay_payment_id: payment, razorpay_signature: signature };
  });
  await page.route('https://checkout.razorpay.com/**', (route) =>
    route.fulfill({
      contentType: 'application/javascript',
      body: `window.Razorpay = class {
        constructor(options) { this.options = options; }
        open() {
          const { key, order_id, amount, currency } = this.options;
          window.standInCheckout({ key, order_id, amount, currency })
            .then((paid) => (paid ? this.options.handler(paid) : this.options.modal.ondismiss()));
        }
      };`,
    }),
  );
}
