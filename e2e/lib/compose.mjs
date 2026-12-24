// The compose project of the browser tests: the repository's local stack under its own project name.
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

export const ROOT = fileURLToPath(new URL('../..', import.meta.url));
export const STATE_DIR = fileURLToPath(new URL('../.state/', import.meta.url));
export const ENV_FILE = `${STATE_DIR}env`;

export const SHOP_NAME = 'Browser Test Shop';
// Chromium resolves *.localhost to this machine and treats it as a secure context.
export const SHOP_HOST = 'shop.localhost';
export const SHOP_URL = `http://${SHOP_HOST}`;
export const RATE_PAISE_G = 720000;
export const OWNER_EMAIL = 'owner@example.test';
// Test value for a database that exists only while the tests run.
export const OWNER_PASSWORD = 'browser-test-owner-password';

/** @param {string[]} args @param {import('node:child_process').ExecFileSyncOptions} [options] */
export function compose(args, options = {}) {
  return String(
    execFileSync(
      'docker',
      [
        'compose', '-p', 'digigold-e2e', '--project-directory', 'deploy/compose', '--env-file', ENV_FILE,
        '-f', 'deploy/compose/compose.yml', '-f', 'deploy/compose/compose.local.yml',
        // The stand-in payment gateway.
        '-f', 'e2e/gateway/compose.yml', ...args,
      ],
      { cwd: ROOT, encoding: 'utf8', maxBuffer: 32 * 1024 * 1024, ...options },
    ) ?? '',
  );
}
