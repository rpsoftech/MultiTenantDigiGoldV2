import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { buildPlan, MARKER, mockFiles } from './mock-guard.mjs';

const web = fileURLToPath(new URL('..', import.meta.url));

test('finds demo data in built scripts only', () => {
  const dir = mkdtempSync(join(tmpdir(), 'guard-'));
  try {
    mkdirSync(join(dir, 'server'));
    writeFileSync(join(dir, 'server', 'a.mjs'), `const x="${MARKER}"`);
    writeFileSync(join(dir, 'b.js'), 'const y=1');
    writeFileSync(join(dir, 'notes.txt'), MARKER);
    assert.deepEqual(mockFiles(dir), [join(dir, 'server', 'a.mjs')]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('only a development build or an explicit override may hold demo data', () => {
  assert.equal(buildPlan([], {}).mockAllowed, false);
  assert.equal(buildPlan(['--configuration=production,demo'], {}).mockAllowed, false);
  assert.equal(buildPlan(['-c', 'demo'], { ALLOW_MOCK_BUILD: '1' }).mockAllowed, false);
  assert.equal(buildPlan(['--configuration', 'development'], {}).mockAllowed, true);
  assert.equal(buildPlan(['--configuration=production,demo'], { ALLOW_MOCK_BUILD: 'true' }).mockAllowed, true);
  assert.equal(buildPlan(['--output-path', 'x'], {}).outputPath, 'x');
  assert.equal(buildPlan(['--output-path=y'], {}).outputPath, 'y');
  assert.equal(buildPlan([], {}).outputPath, 'dist/web');
});

// Real builds: this is what proves the marker survives the production optimiser.
function build(configuration, env) {
  return spawnSync(
    process.execPath,
    ['scripts/build.mjs', `--configuration=${configuration}`, '--output-path=dist/guard-test'],
    { cwd: web, encoding: 'utf8', env: { ...process.env, ALLOW_MOCK_BUILD: '', ...env } },
  );
}

test('a production build with the mock source fails, unless overridden', () => {
  const refused = build('production,demo');
  assert.equal(refused.status, 1, refused.stderr);
  assert.match(refused.stderr, /contains demo data/);
  assert.equal(existsSync(join(web, 'dist/guard-test')), false);

  const allowed = build('production,demo', { ALLOW_MOCK_BUILD: 'true' });
  assert.equal(allowed.status, 0, allowed.stderr);
  rmSync(join(web, 'dist/guard-test'), { recursive: true, force: true });
});

test('a normal production build holds no demo data', () => {
  const res = build('production');
  assert.equal(res.status, 0, res.stderr);
  assert.deepEqual(mockFiles(join(web, 'dist/guard-test')), []);
  rmSync(join(web, 'dist/guard-test'), { recursive: true, force: true });
});
