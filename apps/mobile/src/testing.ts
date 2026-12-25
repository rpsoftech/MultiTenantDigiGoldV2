import { sampleConfig } from '@digigold/config-schema';

export const TENANT = '0f8b6c52-3a1e-4d9b-8a57-2c4f1e9d7b10';
export const OTHER_TENANT = 'b1d4a7e0-9c23-4f68-a5e1-7d30c6b9f284';

export function body(tenantId = TENANT, version = 1, brand = 'Demo Jewellers') {
  return { tenant_id: tenantId, version, config: sampleConfig(brand) };
}

export function memoryStore() {
  const data = new Map<string, string>();
  return {
    data,
    get: async ({ key }: { key: string }) => ({ value: data.get(key) ?? null }),
    set: async ({ key, value }: { key: string; value: string }) => void data.set(key, value),
    remove: async ({ key }: { key: string }) => void data.delete(key),
  };
}

export function reply(status: number, json: unknown): Response {
  return new Response(typeof json === 'string' ? json : JSON.stringify(json), { status });
}

export interface Call {
  method: string;
  path: string;
  headers: Record<string, string>;
  body: unknown;
}

/**
 * A stand in for the api. A route is `METHOD /path` and answers with a status and body, or with null for a call that
 * gets no answer. Each route's answers are used in turn and the last one repeats.
 */
export function fakeApi(routes: Record<string, ([number, unknown] | null)[]>) {
  const calls: Call[] = [];
  const all: Record<string, ([number, unknown] | null)[]> = { 'GET /v1/tenant': [[200, { uuid: TENANT }]], ...routes };
  const used: Record<string, number> = {};
  /** Set by a test to keep the answer to a path back until it lets go. */
  const gate: { hold?: (path: string) => Promise<void> | undefined } = {};
  const fetch = (async (url: string, init: RequestInit = {}) => {
    const path = url.replace('https://shop.test', '');
    const method = init.method ?? 'GET';
    calls.push({ method, path, headers: init.headers as Record<string, string>, body: init.body ? JSON.parse(String(init.body)) : undefined });
    await gate.hold?.(path);
    const name = `${method} ${path}`;
    const answers = all[name];
    if (!answers) return reply(404, { error: { code: 'not_found' } });
    const turn = (used[name] = (used[name] ?? -1) + 1);
    const answer = answers[Math.min(turn, answers.length - 1)];
    if (!answer) throw new Error('network down');
    return answer[0] === 204 ? new Response(null, { status: 204 }) : reply(answer[0], answer[1]);
  }) as typeof globalThis.fetch;
  const sent = (method: string, path: string) => calls.filter((c) => c.method === method && c.path === path);
  return Object.assign(gate, { fetch, calls, sent });
}
