import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { parse } from "yaml";
import { staleFiles, expectedOutputs } from "./build.mjs";
import { validate } from "./validate.mjs";
import { specPath, collectionPath, apiDir } from "./paths.mjs";

const specText = readFileSync(specPath, "utf8").replace(/\r\n/g, "\n");

test("the spec is valid OpenAPI", async () => {
  await validate();
});

test("validation rejects a broken spec", async () => {
  const bad = join(apiDir, "scripts", "fixtures", "broken.yaml");
  await assert.rejects(() => validate(bad));
});

test("committed generated files are current", () => {
  assert.deepEqual(staleFiles(specText), []);
});

test("check flags a changed collection", () => {
  const files = new Map([...expectedOutputs(specText)]);
  files.set(collectionPath, files.get(collectionPath).replace("Operations", "Changed"));
  assert.deepEqual(staleFiles(specText, (p) => files.get(p)), [collectionPath]);
});

test("check flags a changed spec", () => {
  const files = new Map([...expectedOutputs(specText)]);
  const changed = specText.replace("version: 0.1.0", "version: 0.2.0");
  assert.equal(staleFiles(changed, (p) => files.get(p)).length, 2);
});

test("check flags a missing file", () => {
  assert.equal(staleFiles(specText, () => null).length, 2);
});

test("check command exits 0 when current", () => {
  const r = spawnSync(process.execPath, [join(apiDir, "scripts", "build.mjs"), "--check"], { encoding: "utf8" });
  assert.equal(r.status, 0, r.stderr);
});

test("every route registered by the server is in the spec", () => {
  const src = readFileSync(join(apiDir, "..", "apps", "api", "internal", "server", "server.go"), "utf8");
  const routes = new Set();
  for (const m of src.matchAll(/\b(?:app|v1)\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    const prefix = m[0].startsWith("v1") ? "/v1" : "";
    routes.add(`${m[1].toLowerCase()} ${prefix}${m[2]}`);
  }
  // Routes of the auth package are mounted on the /v1 group under /auth.
  const authSrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "auth", "handler.go"), "utf8");
  for (const m of authSrc.matchAll(/\b(?:g|authed)\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    routes.add(`${m[1].toLowerCase()} /v1/auth${m[2].replace(/:(\w+)/g, "{$1}")}`);
  }
  // The auth package also mounts the customer profile, on a group g under /profile.
  const profileSrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "auth", "profile.go"), "utf8");
  for (const m of profileSrc.matchAll(/\bg\.(Get|Post|Put|Patch|Delete)\("([^"]*)"/g)) {
    routes.add(`${m[1].toLowerCase()} /v1/profile${m[2]}`);
  }
  // Counter credits, withdrawals, KYC and provider credentials mount a group named g under their own prefix.
  for (const [file, prefix] of [["counter", "/v1/counter/credits"], ["withdrawal", "/v1/withdrawals"], ["kyc", "/v1/kyc"], ["tenantconfig", "/v1/admin/provider-configs"], ["purchase", "/v1/purchases"], ["recon", "/v1/admin/reconciliation"]]) {
    const src2 = readFileSync(join(apiDir, "..", "apps", "api", "internal", file, "http.go"), "utf8");
    for (const m of src2.matchAll(/\bg\.(Get|Post|Put|Patch|Delete)\("([^"]*)"/g)) {
      routes.add(`${m[1].toLowerCase()} ${prefix}${m[2].replace(/:(\w+)/g, "{$1}")}`);
    }
  }
  // Purchase mounts its payment webhook on the app itself, so the shop status check does not apply.
  const purchaseSrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "purchase", "http.go"), "utf8");
  for (const m of purchaseSrc.matchAll(/\bapp\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    routes.add(`${m[1].toLowerCase()} ${m[2].replace(/:(\w+)/g, "{$1}")}`);
  }
  // API keys and webhooks: owner routes on groups g and d under /v1, key routes on ig under /integration/v1.
  for (const [file, variable, prefix] of [
    ["apikeys", "g", "/v1/admin/api-keys"], ["apikeys", "ig", "/integration/v1"],
    ["webhooks", "g", "/v1/admin/webhooks"], ["webhooks", "d", "/v1/admin/webhook-deliveries"], ["webhooks", "ig", "/integration/v1"],
    ["support", "g", "/v1/support"], ["support", "pg", "/platform/v1/support"],
    ["fraud", "g", "/v1/admin/fraud"],
    ["vendorbuy", "g", "/v1/admin/vendor-orders"],
    ["purchase", "staff", "/v1/admin/purchases"],
    ["ledger", "g", "/v1/wallet"], ["sip", "g", "/v1/sips"],
    ["pageconfig", "g", "/v1/admin/page-config"], ["pageconfig", "r", "/v1"],
    ["media", "g", "/v1/admin/media"], ["media", "r", "/v1"],
    ["backup", "g", "/v1/admin/exports"], ["backup", "r", "/v1"],
    ["platform", "r", "/platform/v1"],
    ["pageconfig", "pt", "/platform/v1/tenants/{tenant}"], ["tenantconfig", "pt", "/platform/v1/tenants/{tenant}"],
    ["invoice", "inv", "/v1/invoices"], ["invoice", "st", "/v1/statements"], ["invoice", "prof", "/v1/admin/invoice-settings"], ["invoice", "adm", "/v1/admin/invoices"],
  ]) {
    const src3 = readFileSync(join(apiDir, "..", "apps", "api", "internal", file, "http.go"), "utf8");
    for (const m of src3.matchAll(new RegExp(`\\b${variable}\\.(Get|Post|Put|Patch|Delete)\\("([^"]*)"`, "g"))) {
      routes.add(`${m[1].toLowerCase()} ${prefix}${m[2].replace(/:(\w+)/g, "{$1}")}`);
    }
  }
  // Invoice also registers the shop details write and the public document download on the /v1 router, as r.
  const invoiceSrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "invoice", "http.go"), "utf8");
  for (const m of invoiceSrc.matchAll(/\br\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    routes.add(`${m[1].toLowerCase()} /v1${m[2].replace(/:(\w+)/g, "{$1}")}`);
  }
  // Pricing registers its routes on the /v1 router it is handed, as r.
  const pricingSrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "pricing", "http.go"), "utf8");
  for (const m of pricingSrc.matchAll(/\br\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    routes.add(`${m[1].toLowerCase()} /v1${m[2].replace(/:(\w+)/g, "{$1}")}`);
  }
  // The shop's admin routes: staff accounts on a group g, reports, the SIP monitor and the withdrawal queue on the /v1
  // router, as r.
  for (const [module, file, variable, prefix] of [
    ["auth", "staffadmin_http.go", "g", "/v1/admin/staff"], ["ledger", "report_http.go", "r", "/v1"],
    ["auth", "customersearch.go", "r", "/v1"],
    ["counter", "walkin_http.go", "g", "/v1/counter/customers"],
    ["sip", "http.go", "r", "/v1"], ["withdrawal", "http.go", "r", "/v1"],
    ["auth", "customerlist.go", "r", "/v1"], ["ledger", "shoplist.go", "r", "/v1"],
  ]) {
    const src4 = readFileSync(join(apiDir, "..", "apps", "api", "internal", module, file), "utf8");
    for (const m of src4.matchAll(new RegExp(`\\b${variable}\\.(Get|Post|Put|Patch|Delete)\\("([^"]*)"`, "g"))) {
      routes.add(`${m[1].toLowerCase()} ${prefix}${m[2].replace(/:(\w+)/g, "{$1}")}`);
    }
  }
  // Provider callbacks are mounted on the app itself, outside /v1.
  const notifySrc = readFileSync(join(apiDir, "..", "apps", "api", "internal", "notifydelivery", "status.go"), "utf8");
  for (const m of notifySrc.matchAll(/\bapp\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
    routes.add(`${m[1].toLowerCase()} ${m[2].replace(/:(\w+)/g, "{$1}")}`);
  }
  assert.ok(routes.size >= 5, "route scan found too few routes");
  const documented = new Set();
  for (const [p, item] of Object.entries(parse(specText).paths)) {
    for (const method of Object.keys(item)) documented.add(`${method} ${p}`);
  }
  for (const r of routes) assert.ok(documented.has(r), `route ${r} is not in api/openapi.yaml`);
  for (const d of documented) assert.ok(routes.has(d), `spec path ${d} has no route`);
});
