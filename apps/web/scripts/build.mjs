// "ng build" with the mock data guard.
import { spawnSync } from 'node:child_process';
import { rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { buildPlan, mockFiles } from './mock-guard.mjs';

process.chdir(fileURLToPath(new URL('..', import.meta.url)));
const args = process.argv.slice(2);
const require = createRequire(import.meta.url);
const ng = join(dirname(require.resolve('@angular/cli/package.json')), 'bin', 'ng.js');

const built = spawnSync(process.execPath, [ng, 'build', ...args], { stdio: 'inherit' });
if (built.status !== 0) process.exit(built.status ?? 1);

const { outputPath, mockAllowed } = buildPlan(args, process.env);
const found = mockFiles(outputPath);
if (found.length > 0 && !mockAllowed) {
  // Removed, so that nothing can ship it by ignoring the exit code.
  rmSync(outputPath, { recursive: true, force: true });
  console.error(
    `\nThis production build contains demo data (${found.length} files). ` +
      'Set ALLOW_MOCK_BUILD=true only for a staging demo.',
  );
  process.exit(1);
}
if (found.length > 0) console.warn('\nThis build contains demo data. Never put it in front of customers.');
