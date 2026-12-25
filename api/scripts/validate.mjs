// Fails when api/openapi.yaml is not a valid OpenAPI 3 document.
import SwaggerParser from "@apidevtools/swagger-parser";
import { specPath } from "./paths.mjs";

export async function validate(path = specPath) {
  const api = await SwaggerParser.validate(path);
  const ids = new Set();
  for (const [p, item] of Object.entries(api.paths ?? {})) {
    for (const [m, op] of Object.entries(item)) {
      if (!["get", "put", "post", "delete", "patch", "head", "options"].includes(m)) continue;
      if (!op.operationId) throw new Error(`${m.toUpperCase()} ${p}: operationId is required`);
      if (ids.has(op.operationId)) throw new Error(`duplicate operationId ${op.operationId}`);
      ids.add(op.operationId);
    }
  }
  return api;
}

if (process.argv[1]?.endsWith("validate.mjs")) {
  validate().then(
    () => console.log("openapi.yaml is valid"),
    (e) => { console.error(`openapi.yaml is invalid: ${e.message}`); process.exitCode = 1; },
  );
}
