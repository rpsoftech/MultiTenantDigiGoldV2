import { fileURLToPath } from 'node:url';
import { defineConfig } from 'vite';
import { buildValues } from './scripts/build-env.mjs';

export default defineConfig(() => {
  const { tenantId, apiOrigin } = buildValues(process.env);
  return {
    // Both values are fixed in the bundle: one build serves exactly one tenant.
    define: { __TENANT_UUID__: JSON.stringify(tenantId), __API_ORIGIN__: JSON.stringify(apiOrigin) },
    resolve: {
      alias: {
        '@digigold/config-schema': fileURLToPath(
          new URL('../../packages/config-schema/src/index.ts', import.meta.url),
        ),
      },
    },
  };
});
