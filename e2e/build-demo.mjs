// Builds the web app with its demo data for the tests, after checking that a build which was not told to hold demo
// data is refused. Needs "npm ci" at the repository root.
import { spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const web = fileURLToPath(new URL('../apps/web/', import.meta.url));
const output = 'dist/e2e-demo';

function build(allowMock) {
  const args = ['scripts/build.mjs', '--configuration=demo', `--output-path=${output}`];
  const env = { ...process.env, ALLOW_MOCK_BUILD: allowMock ? 'true' : '' };
  return spawnSync(process.execPath, args, { cwd: web, env, encoding: 'utf8' });
}

// The web app imports the built config schema.
const schema = spawnSync('npm run build -w @digigold/config-schema', {
  cwd: fileURLToPath(new URL('..', import.meta.url)),
  shell: true,
  stdio: 'inherit',
});
if (schema.status !== 0) process.exit(1);

const refused = build(false);
if (refused.status === 0 || !refused.stderr.includes('contains demo data') || existsSync(join(web, output))) {
  console.error(refused.stdout, refused.stderr, '\nA production build with demo data was not refused.');
  process.exit(1);
}
console.log('ok   a build with demo data is refused and its output removed');

const demo = build(true);
if (demo.status !== 0) {
  console.error(demo.stdout, demo.stderr);
  process.exit(1);
}
console.log('ok   demo build for the tests');
