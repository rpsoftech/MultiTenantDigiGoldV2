export interface BuildValues {
  tenantId: string;
  apiOrigin: string;
}

export function buildValues(env: Record<string, string | undefined>): BuildValues;
export function requireTenantValues(env: Record<string, string | undefined>): BuildValues;
