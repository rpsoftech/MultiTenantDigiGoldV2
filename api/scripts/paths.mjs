import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
export const apiDir = join(here, "..");
export const specPath = join(apiDir, "openapi.yaml");
export const collectionPath = join(apiDir, "postman", "collection.json");
// The server embeds a copy of the spec to serve its docs. go:embed cannot reach outside the Go module.
export const embeddedSpecPath = join(apiDir, "..", "apps", "api", "internal", "apidocs", "openapi.yaml");
