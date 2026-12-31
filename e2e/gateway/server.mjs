// A stand-in for the payment gateway, for the browser tests only. Inside the test stack it answers as
// api.razorpay.com: it opens orders and reports every payment named after one of them as captured in full.
import { randomBytes } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:https';

const orders = new Map();
// The api has to send the shop's own keys, as it would to the real gateway.
const AUTH = `Basic ${Buffer.from(`${process.env.GATEWAY_KEY_ID}:${process.env.GATEWAY_KEY_SECRET}`).toString('base64')}`;

function answer(res, status, body) {
  res.writeHead(status, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(body));
}

async function handle(req, res) {
  let text = '';
  for await (const chunk of req) text += chunk;
  if (req.headers.authorization !== AUTH) return answer(res, 401, { error: { description: 'wrong key' } });
  if (req.method === 'POST' && req.url === '/v1/orders') {
    const { amount, currency } = JSON.parse(text);
    if (!Number.isInteger(amount) || amount <= 0 || currency !== 'INR') return answer(res, 400, { error: { description: 'bad order' } });
    const id = `order_e2e${randomBytes(8).toString('hex')}`;
    orders.set(id, amount);
    return answer(res, 200, { id, amount });
  }
  const order = req.method === 'GET' && /^\/v1\/payments\/pay_(order_\w+)$/.exec(req.url)?.[1];
  if (orders.has(order)) {
    const payment = { id: `pay_${order}`, order_id: order, amount: orders.get(order), currency: 'INR', status: 'captured' };
    return answer(res, 200, { ...payment, created_at: Math.floor(Date.now() / 1000) });
  }
  return answer(res, 404, { error: { description: 'not found' } });
}

createServer({ key: readFileSync('/tmp/key.pem'), cert: readFileSync('/ca/cert.pem') }, (req, res) => {
  handle(req, res).catch(() => answer(res, 400, { error: { description: 'bad request' } }));
}).listen(443, () => writeFileSync('/tmp/ready', ''));
