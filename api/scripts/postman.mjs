// Turns the OpenAPI document into a Postman collection (v2.1). Output is deterministic: no random ids,
// no timestamps, so the committed file can be compared byte for byte in CI.
const SCHEMA = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json";
const METHODS = ["get", "put", "post", "delete", "options", "head", "patch"];

const statusText = {
  200: "OK", 201: "Created", 204: "No Content", 400: "Bad Request", 401: "Unauthorized",
  403: "Forbidden", 404: "Not Found", 409: "Conflict", 410: "Gone", 422: "Unprocessable Entity", 429: "Too Many Requests",
  500: "Internal Server Error", 503: "Service Unavailable",
};

function pathSegments(path) {
  return path
    .split("/")
    .filter(Boolean)
    .map((s) => s.replace(/^\{(.+)\}$/, ":$1"));
}

function queryParams(op) {
  return (op.parameters ?? [])
    .filter((p) => p.in === "query")
    .map((p) => ({
      key: p.name,
      value: p.schema?.example !== undefined ? String(p.schema.example) : "",
      description: p.description ?? "",
      disabled: !p.required,
    }));
}

function pathVariables(op) {
  return (op.parameters ?? [])
    .filter((p) => p.in === "path")
    .map((p) => ({ key: p.name, value: p.schema?.example !== undefined ? String(p.schema.example) : "", description: p.description ?? "" }));
}

function headerParams(op) {
  return (op.parameters ?? [])
    .filter((p) => p.in === "header")
    .map((p) => ({ key: p.name, value: p.schema?.example !== undefined ? String(p.schema.example) : "", description: p.description ?? "" }));
}

function description(op) {
  return [op.summary, op.description?.trim()].filter(Boolean).join("\n\n");
}

function responses(op, request) {
  const out = [];
  for (const [code, res] of Object.entries(op.responses ?? {})) {
    const json = res.content?.["application/json"];
    const item = {
      name: `${code} ${res.description ?? ""}`.trim(),
      originalRequest: request,
      status: statusText[code] ?? String(code),
      code: Number(code),
      header: json ? [{ key: "Content-Type", value: "application/json" }] : [],
      body: json && json.example !== undefined ? JSON.stringify(json.example, null, 2) : "",
      _postman_previewlanguage: json ? "json" : "text",
    };
    out.push(item);
  }
  return out;
}

function buildItem(path, method, op) {
  const query = queryParams(op);
  const variable = pathVariables(op);
  const raw = `{{baseUrl}}/${pathSegments(path).join("/")}` +
    (query.length ? `?${query.map((q) => `${q.key}=${q.value}`).join("&")}` : "");
  const request = {
    method: method.toUpperCase(),
    header: [{ key: "Accept", value: "application/json" }, ...headerParams(op)],
    url: {
      raw,
      host: ["{{baseUrl}}"],
      path: pathSegments(path),
      ...(query.length ? { query } : {}),
      ...(variable.length ? { variable } : {}),
    },
    description: description(op),
  };
  return { name: op.summary ?? `${method.toUpperCase()} ${path}`, request, response: responses(op, request) };
}

/** Build the collection object from a parsed OpenAPI document. */
export function buildCollection(spec) {
  const folders = new Map();
  for (const [path, item] of Object.entries(spec.paths ?? {})) {
    for (const method of METHODS) {
      const op = item[method];
      if (!op) continue;
      const tag = op.tags?.[0] ?? "Other";
      if (!folders.has(tag)) folders.set(tag, []);
      folders.get(tag).push(buildItem(path, method, op));
    }
  }
  const tagOrder = (spec.tags ?? []).map((t) => t.name);
  const names = [...folders.keys()].sort((a, b) => {
    const ia = tagOrder.indexOf(a), ib = tagOrder.indexOf(b);
    return (ia < 0 ? 1e6 : ia) - (ib < 0 ? 1e6 : ib) || a.localeCompare(b);
  });
  const tagDescription = Object.fromEntries((spec.tags ?? []).map((t) => [t.name, t.description ?? ""]));
  return {
    info: {
      name: spec.info.title,
      description: spec.info.description?.trim() ?? "",
      version: spec.info.version,
      schema: SCHEMA,
    },
    item: names.map((name) => ({ name, description: tagDescription[name] ?? "", item: folders.get(name) })),
    variable: [{ key: "baseUrl", value: spec.servers?.[0]?.url ?? "http://localhost:8080" }],
  };
}

/** Stable text form written to disk. */
export function serialize(collection) {
  return JSON.stringify(collection, null, 2) + "\n";
}
