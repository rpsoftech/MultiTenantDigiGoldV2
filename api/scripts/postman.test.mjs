import test from "node:test";
import assert from "node:assert/strict";
import { buildCollection, serialize } from "./postman.mjs";

const spec = {
  openapi: "3.0.3",
  info: { title: "T", version: "1.2.3", description: "  desc  " },
  servers: [{ url: "http://x.test" }],
  tags: [{ name: "B", description: "second" }, { name: "A" }],
  paths: {
    "/a/{id}": {
      post: {
        tags: ["A"], summary: "Make", description: "long",
        parameters: [
          { name: "id", in: "path", required: true, schema: { type: "string", example: "7" } },
          { name: "q", in: "query", schema: { type: "string", example: "hi" } },
          { name: "need", in: "query", required: true, schema: { type: "string" } },
          { name: "X-Key", in: "header", schema: { type: "string" } },
        ],
        responses: {
          "201": { description: "made", content: { "application/json": { example: { ok: true } } } },
          "404": { description: "gone" },
        },
      },
    },
    "/b": { get: { tags: ["B"], summary: "List", responses: { "200": { description: "ok" } } } },
    "/c": { get: { summary: "Untagged", responses: { "200": { description: "ok" } } } },
  },
};

test("folders follow tag order and untagged go last", () => {
  const c = buildCollection(spec);
  assert.deepEqual(c.item.map((f) => f.name), ["B", "A", "Other"]);
  assert.equal(c.item[0].description, "second");
});

test("info and base url variable come from the spec", () => {
  const c = buildCollection(spec);
  assert.equal(c.info.name, "T");
  assert.equal(c.info.description, "desc");
  assert.match(c.info.schema, /v2\.1\.0/);
  assert.deepEqual(c.variable, [{ key: "baseUrl", value: "http://x.test" }]);
});

test("request carries method, path variables, query and headers", () => {
  const req = buildCollection(spec).item[1].item[0].request;
  assert.equal(req.method, "POST");
  assert.deepEqual(req.url.path, ["a", ":id"]);
  assert.equal(req.url.raw, "{{baseUrl}}/a/:id?q=hi&need=");
  assert.deepEqual(req.url.query.map((q) => [q.key, q.disabled]), [["q", true], ["need", false]]);
  assert.deepEqual(req.url.variable, [{ key: "id", value: "7", description: "" }]);
  assert.ok(req.header.some((h) => h.key === "X-Key"));
  assert.equal(req.description, "Make\n\nlong");
});

test("responses keep examples and status codes", () => {
  const res = buildCollection(spec).item[1].item[0].response;
  assert.equal(res[0].code, 201);
  assert.equal(res[0].status, "Created");
  assert.equal(JSON.parse(res[0].body).ok, true);
  assert.equal(res[1].body, "");
});

test("output is deterministic", () => {
  assert.equal(serialize(buildCollection(spec)), serialize(buildCollection(structuredClone(spec))));
  assert.ok(serialize(buildCollection(spec)).endsWith("}\n"));
});
