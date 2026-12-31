import { requireTenantValues } from './build-env.mjs';

try {
  requireTenantValues(process.env);
} catch (error) {
  console.error(`tenant build: ${error.message}`);
  process.exit(1);
}
