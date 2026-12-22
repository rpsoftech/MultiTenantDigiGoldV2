// Runs the built server ("npm run test:ssr") and checks which Host headers it answers.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer, request } from 'node:http';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const entry = fileURLToPath(new URL('../dist/ssr-test/server/server.mjs', import.meta.url));

const pageConfigHosts = [];
const PAGE = {
  tenant_id: '33333333-3333-4333-8333-333333333333',
  version: 2,
  config: {
    schemaVersion: 1,
    theme: { primaryColor: '#000000', backgroundColor: '#ffffff', textColor: '#222222' },
    pages: {
      home: {
        sections: [{ type: 'header', variant: 'centered', props: { brandName: 'Saved Jewellers', links: [] } }],
      },
    },
  },
};

/** Stands in for the api: one custom domain belongs to a tenant, and two make it fail. */
const api = createServer((req, res) => {
  if (req.headers.host === 'slow.example.com') return; // never answers
  if (req.headers.host === 'reset.example.com') return void req.socket.destroy();
  if (req.url === '/v1/page-config') {
    pageConfigHosts.push(req.headers.host);
    if (req.headers.host === 'broken.gold.example') return void res.writeHead(500).end();
    if (req.headers.host !== 'shop.example.com') return void res.writeHead(404).end();
    return void res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(PAGE));
  }
  res.statusCode = req.url === '/v1/tenant' && req.headers.host === 'shop.example.com' ? 200 : 404;
  res.end();
});

let web;
let port;

function get(headers, path = '/') {
  return new Promise((resolve, reject) => {
    const req = request({ host: '127.0.0.1', port, path, headers }, (res) => {
      let body = '';
      res.on('data', (chunk) => (body += chunk));
      res.on('end', () => resolve({ status: res.statusCode, body }));
    });
    req.on('error', reject);
    req.end();
  });
}

const listen = (server) => new Promise((r) => server.listen(0, '127.0.0.1', () => r(server.address().port)));

before(async () => {
  const apiPort = await listen(api);
  const spare = createServer();
  port = await listen(spare);
  await new Promise((r) => spare.close(r));
  web = spawn(process.execPath, [entry], {
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      APP_ENV: 'production',
      PLATFORM_DOMAIN: 'gold.example',
      API_ORIGIN: `http://127.0.0.1:${apiPort}`,
      // Trusting a forwarded host through the environment must not widen the check.
      NG_TRUST_PROXY_HEADERS: 'x-forwarded-host',
    },
    stdio: ['ignore', 'pipe', 'inherit'],
  });
  await new Promise((resolve, reject) => {
    web.stdout.on('data', (d) => String(d).includes('listening') && resolve());
    web.on('exit', (code) => reject(new Error(`server exited with ${code}`)));
  });
});

after(() => {
  web?.kill();
  api.close();
});

test('renders for the platform, a tenant custom domain and the health check', async () => {
  for (const host of ['gold.example', 'one.gold.example', 'shop.example.com', `127.0.0.1:${port}`]) {
    const res = await get({ host });
    assert.equal(res.status, 200, `${host}: ${res.body.slice(0, 200)}`);
    assert.match(res.body, /ng-server-context="ssr"/, host);
  }
});

test('rejects hosts no tenant owns', async () => {
  for (const host of ['evil.example.com', 'shop-one.test', '169.254.169.254', 'shop.example.com/x']) {
    assert.equal((await get({ host })).status, 400, host);
  }
});

test('ignores a forwarded host', async () => {
  const res = await get({ host: 'evil.example.com', 'x-forwarded-host': 'gold.example' });
  assert.equal(res.status, 400);
});

test('rejects an absolute request target', async () => {
  assert.equal((await get({ host: 'gold.example' }, 'http://evil.example.com/')).status, 400);
});

test('rejects a request target that names another host', async () => {
  for (const path of ['//evil.example.com/', '/\\evil.example.com/']) {
    assert.equal((await get({ host: 'gold.example' }, path)).status, 400, path);
  }
});

test('answers 503 when the api drops the connection or does not answer in time', async () => {
  for (const host of ['reset.example.com', 'slow.example.com']) {
    assert.equal((await get({ host })).status, 503, host);
  }
  // The server is still up.
  assert.equal((await get({ host: 'gold.example' })).status, 200);
});

test("renders the tenant's saved page from the api, named by the request host", async () => {
  const res = await get({ host: 'shop.example.com' });
  assert.equal(res.status, 200);
  assert.match(res.body, /Saved Jewellers/);
  assert.match(res.body, /v-centered/);
  assert.doesNotMatch(res.body, /Shop One|digigold-mock-data/);
  assert.ok(pageConfigHosts.includes('shop.example.com'));
});

test('says a domain with no tenant is not available', async () => {
  const res = await get({ host: 'gold.example' });
  assert.equal(res.status, 200);
  assert.match(res.body, /This shop is not available\./);
});

test('answers 503 when the page config cannot be read', async () => {
  const res = await get({ host: 'broken.gold.example' });
  assert.equal(res.status, 503);
  assert.match(res.body, /We could not load this shop\./);
});
