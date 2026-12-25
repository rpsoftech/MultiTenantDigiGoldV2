// Generates the files derived from api/openapi.yaml.
//   node scripts/build.mjs           write them
//   node scripts/build.mjs --check   exit 1 when any of them is out of date
import { readFileSync, writeFileSync, mkdirSync, existsSync } from "node:fs";
import { dirname } from "node:path";
import { parse } from "yaml";
import { buildCollection, serialize } from "./postman.mjs";
import { specPath, collectionPath, embeddedSpecPath } from "./paths.mjs";

const norm = (s) => s.replace(/\r\n/g, "\n");

/** Expected content of every generated file, keyed by path. */
export function expectedOutputs(specText) {
  const spec = parse(specText);
  return new Map([
    [collectionPath, serialize(buildCollection(spec))],
    [embeddedSpecPath, norm(specText)],
  ]);
}

/** Paths of generated files whose content differs from what the spec produces. */
export function staleFiles(specText, read = (p) => (existsSync(p) ? norm(readFileSync(p, "utf8")) : null)) {
  return [...expectedOutputs(specText)].filter(([p, want]) => read(p) !== want).map(([p]) => p);
}

function main(argv) {
  const specText = norm(readFileSync(specPath, "utf8"));
  if (argv.includes("--check")) {
    const stale = staleFiles(specText);
    if (stale.length) {
      console.error("Generated files are out of date. Run `npm run build` in api/ and commit the result:");
      for (const p of stale) console.error(`  ${p}`);
      return 1;
    }
    console.log("generated files are current");
    return 0;
  }
  for (const [p, content] of expectedOutputs(specText)) {
    mkdirSync(dirname(p), { recursive: true });
    writeFileSync(p, content);
    console.log(`wrote ${p}`);
  }
  return 0;
}

if (process.argv[1]?.endsWith("build.mjs")) {
  process.exitCode = main(process.argv.slice(2));
}
