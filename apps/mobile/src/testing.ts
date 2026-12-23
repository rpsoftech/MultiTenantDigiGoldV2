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
