// A production build never ships demo data. The mock modules carry a marker that survives minification, so the guard
// reads what was actually built rather than what the build was asked for.
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

export const MARKER = 'digigold-mock-data';

/** The built scripts under dir that contain demo data. */
export function mockFiles(dir) {
  return readdirSync(dir, { recursive: true, withFileTypes: true })
    .filter((e) => e.isFile() && /\.m?js$/.test(e.name))
    .map((e) => join(e.parentPath, e.name))
    .filter((file) => readFileSync(file, 'utf8').includes(MARKER));
}

function option(args, long, short) {
  for (let i = 0; i < args.length; i++) {
    if (args[i] === long || args[i] === short) return args[i + 1];
    if (args[i].startsWith(`${long}=`)) return args[i].slice(long.length + 1);
  }
  return undefined;
}

/** Where `ng build` puts its output, and whether the build may hold demo data. */
export function buildPlan(args, env) {
  const configurations = (option(args, '--configuration', '-c') ?? 'production').split(',');
  return {
    outputPath: option(args, '--output-path') ?? 'dist/web',
    mockAllowed: configurations.includes('development') || env.ALLOW_MOCK_BUILD === 'true',
  };
}
