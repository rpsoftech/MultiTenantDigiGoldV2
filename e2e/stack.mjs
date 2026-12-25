// Starts and stops the compose stack the browser tests run against, with a fresh database and throwaway secrets.
//   node stack.mjs up     build, migrate, create the test shop and its prices, start
//   node stack.mjs down   remove the containers and their data
import { randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { compose, ENV_FILE, OWNER_EMAIL, OWNER_PASSWORD, RATE_PAISE_G, SHOP_HOST, SHOP_NAME, STATE_DIR } from './lib/compose.mjs';

const SERVICES = ['postgres', 'redis', 'api', 'worker', 'web', 'caddy', 'gateway'];

function writeEnv() {
  if (existsSync(ENV_FILE)) return;
  const password = randomBytes(24).toString('hex');
  const values = {
    APP_ENV: 'local',
    IMAGE_TAG: 'e2e',
    POSTGRES_PASSWORD: password,
    DATABASE_URL: `postgres://digigold:${password}@postgres:5432/digigold?sslmode=disable`,
    REDIS_URL: 'redis://redis:6379',
    AUTH_SECRET: randomBytes(32).toString('hex'),
    OTP_SENDER: 'log',
    // Lets a customer start a savings plan. No money moves.
    SIP_PROVIDER: 'fake',
    // Verifies every PAN. Without a provider the server has no KYC routes.
    KYC_PROVIDER: 'fake',
    // Uploaded pictures stay in the api container: the stack is thrown away with them.
    MEDIA_STORE: 'local',
    MEDIA_DIR: '/tmp/media',
    PLATFORM_DOMAIN: 'localhost',
    TRUSTED_PROXIES: '10.0.0.0/8,172.16.0.0/12,192.168.0.0/16',
    // Not started here, but the compose files refuse to load without them.
    RATES_INGEST_TOKEN: randomBytes(24).toString('hex'),
    VENDOR_SECRET_KEY: randomBytes(32).toString('base64'),
    // The owner's provider credentials and webhook signing secrets are sealed with this. Staff keep password only sign in.
    SECRETS_KEYS: `e2e:${randomBytes(32).toString('base64')}`,
    STAFF_TOTP_ROLES: 'none',
  };
  mkdirSync(STATE_DIR, { recursive: true });
  writeFileSync(ENV_FILE, Object.entries(values).map(([k, v]) => `${k}=${v}\n`).join(''), { mode: 0o600 });
}

// A fixed price needs no vendor rate and no open market, so the tests give the same result at any hour.
const PRICES = `
BEGIN;
SELECT set_config('app.tenant_id', t.id::text, true) FROM tenants t JOIN tenant_domains d ON d.tenant_id = t.id
 WHERE d.domain = '${SHOP_HOST}';
INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g, gst_enabled, gst_bps)
SELECT current_setting('app.tenant_id')::bigint, m::metal_t, 'fixed', ${RATE_PAISE_G}, true, 300
  FROM unnest(ARRAY['gold', 'silver']) AS m
ON CONFLICT (tenant_id, metal) DO NOTHING;
COMMIT;
`;

function up() {
  writeEnv();
  compose(['build', 'api', 'web'], { stdio: 'inherit' });
  compose(['up', '-d', '--wait', 'postgres', 'redis'], { stdio: 'inherit' });
  compose(['run', '--rm', 'migrate'], { stdio: 'inherit' });
  compose(['run', '--rm', '-T', 'api', 'create-tenant', '--name', SHOP_NAME, '--domain', SHOP_HOST, '--owner-email', OWNER_EMAIL], {
    input: `${OWNER_PASSWORD}\n`,
    stdio: ['pipe', 'inherit', 'inherit'],
  });
  compose(['exec', '-T', 'postgres', 'psql', '-v', 'ON_ERROR_STOP=1', '-q', '-U', 'digigold', '-d', 'digigold'], {
    input: PRICES,
    stdio: ['pipe', 'ignore', 'inherit'],
  });
  compose(['up', '-d', '--wait', '--wait-timeout', '180', ...SERVICES], { stdio: 'inherit' });
}

const command = process.argv[2];
if (command === 'up') up();
else if (command === 'down') {
  writeEnv();
  compose(['down', '-v', '--remove-orphans'], { stdio: 'inherit' });
} else {
  console.error('usage: node stack.mjs up|down');
  process.exit(2);
}
