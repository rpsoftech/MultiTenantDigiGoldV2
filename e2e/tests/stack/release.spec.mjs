import { MARKER } from '../../../apps/web/scripts/mock-guard.mjs';
import { compose } from '../../lib/compose.mjs';
import { expect, test } from '../../lib/fixtures.mjs';

test('the web image that was built for release holds no demo data', () => {
  const found = compose([
    'exec', '-T', 'web', 'sh', '-c', `find /app/dist -name '*js' | wc -l; grep -rl '${MARKER}' /app/dist || true`,
  ]).trim().split('\n');
  expect(Number(found[0]), 'scripts looked at').toBeGreaterThan(0);
  expect(found.slice(1), 'files with demo data').toEqual([]);
});
