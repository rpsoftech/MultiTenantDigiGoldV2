import { ProviderKind } from './integrations-types';

/**
 * The providers and fields the server accepts (`apps/api/internal/tenantconfig/schema.go`). It refuses anything else,
 * so a new provider is added in both places.
 */
export interface ProviderField {
  name: string;
  optional?: boolean;
  /** Typed hidden. */
  secret?: boolean;
}

export const PROVIDERS: Record<ProviderKind, Record<string, ProviderField[]>> = {
  payment: {
    razorpay: [{ name: 'key_id' }, { name: 'key_secret', secret: true }, { name: 'webhook_secret', secret: true, optional: true }],
  },
  whatsapp: {
    whatsapp_cloud: [{ name: 'phone_number_id' }, { name: 'access_token', secret: true }, { name: 'app_secret', secret: true }],
    whatsapp_gateway: [{ name: 'base_url' }, { name: 'token', secret: true }],
  },
  sms: {},
  email: {
    smtp: [
      { name: 'host' }, { name: 'from' }, { name: 'port', optional: true }, { name: 'username', optional: true },
      { name: 'password', secret: true, optional: true },
    ],
  },
  erp: { jwelly: [{ name: 'base_url' }, { name: 'api_key', secret: true }] },
  vendor: { vendor_platform: [{ name: 'key_id' }, { name: 'secret', secret: true }] },
};

/** What is sent: filled fields of this provider only. Null when a required one is blank. */
export function credentialsFrom(fields: ProviderField[], typed: Record<string, string>): Record<string, string> | null {
  const out: Record<string, string> = {};
  for (const f of fields) {
    const v = typed[f.name] ?? '';
    if (v.trim()) out[f.name] = v.trim();
    else if (!f.optional) return null;
  }
  return out;
}
