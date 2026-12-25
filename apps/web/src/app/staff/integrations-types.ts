/** Shapes of the owner's integration routes in `api/openapi.yaml`. */
export type ProviderKind = 'payment' | 'whatsapp' | 'sms' | 'email' | 'erp' | 'vendor';

/** A stored slot. Credentials are write only: no answer carries them. */
export interface ProviderConfig {
  uuid: string;
  kind: ProviderKind;
  provider: string;
  status: 'active' | 'revoked';
  hint?: string;
  version: number;
  rotated_at: string;
  revoked_at?: string;
}

export interface ApiKey {
  uuid: string;
  name: string;
  prefix: string;
  scopes: string[];
  status: 'active' | 'revoked';
  created_at: string;
  revoked_at?: string;
  last_used_at?: string;
}

export interface ApiKeyList {
  items: ApiKey[];
  /** Every scope that can be granted. */
  scopes: string[];
}

export interface WebhookEndpoint {
  uuid: string;
  url: string;
  description: string;
  /** Empty means every subscribable type. */
  event_types: string[];
  status: 'active' | 'disabled';
  secret_hint: string;
  secret_version: number;
  rotated_at: string;
  created_at: string;
}

export interface WebhookEventType {
  type: string;
  subscribable: boolean;
}

export interface WebhookList {
  items: WebhookEndpoint[];
  event_types: WebhookEventType[];
}

export type DeliveryStatus = 'pending' | 'delivered' | 'failed';

export interface WebhookDelivery {
  uuid: string;
  endpoint_uuid: string;
  event_type: string;
  status: DeliveryStatus;
  attempts: number;
  resends: number;
  last_status_code?: number;
  last_error?: string;
  created_at: string;
}

export interface DeliveryAttempt {
  attempt: number;
  started_at: string;
  duration_ms: number;
  status_code?: number;
  error?: string;
}

export interface WebhookDeliveryDetail extends WebhookDelivery {
  attempt_log: DeliveryAttempt[];
}
