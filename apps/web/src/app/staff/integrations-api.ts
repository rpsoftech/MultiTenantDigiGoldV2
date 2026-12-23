import { inject, Injectable } from '@angular/core';
import {
  ApiKey, ApiKeyList, DeliveryStatus, ProviderConfig, ProviderKind, WebhookDelivery, WebhookDeliveryDetail,
  WebhookEndpoint, WebhookList,
} from './integrations-types';
import { StaffApi } from './staff-api';

/** The owner's provider credentials, API keys and webhooks. The session is that of `StaffApi`. */
@Injectable({ providedIn: 'root' })
export class IntegrationsApi {
  private readonly staff = inject(StaffApi);

  providerConfigs(): Promise<ProviderConfig[]> {
    return this.staff.call<{ items: ProviderConfig[] }>('GET', '/v1/admin/provider-configs').then((r) => r.items);
  }

  /** Sets the credentials of a kind, or rotates them. */
  setProviderConfig(kind: ProviderKind, provider: string, credentials: Record<string, string>): Promise<ProviderConfig> {
    return this.staff.call('PUT', `/v1/admin/provider-configs/${kind}`, { provider, credentials });
  }

  revokeProviderConfig(kind: ProviderKind): Promise<ProviderConfig> {
    return this.staff.call('DELETE', `/v1/admin/provider-configs/${kind}`);
  }

  apiKeys(): Promise<ApiKeyList> {
    return this.staff.call('GET', '/v1/admin/api-keys');
  }

  /** `key` in the answer is the only time the full key exists outside the caller's system. */
  createApiKey(name: string, scopes: string[]): Promise<ApiKey & { key: string }> {
    return this.staff.call('POST', '/v1/admin/api-keys', { name, scopes });
  }

  revokeApiKey(uuid: string): Promise<ApiKey> {
    return this.staff.call('DELETE', `/v1/admin/api-keys/${uuid}`);
  }

  webhooks(): Promise<WebhookList> {
    return this.staff.call('GET', '/v1/admin/webhooks');
  }

  createWebhook(body: { url: string; description: string; event_types: string[] }): Promise<WebhookEndpoint & { secret: string }> {
    return this.staff.call('POST', '/v1/admin/webhooks', body);
  }

  updateWebhook(
    uuid: string,
    change: Partial<Pick<WebhookEndpoint, 'url' | 'description' | 'event_types' | 'status'>>,
  ): Promise<WebhookEndpoint> {
    return this.staff.call('PATCH', `/v1/admin/webhooks/${uuid}`, change);
  }

  deleteWebhook(uuid: string): Promise<void> {
    return this.staff.call('DELETE', `/v1/admin/webhooks/${uuid}`);
  }

  rotateWebhookSecret(uuid: string): Promise<WebhookEndpoint & { secret: string }> {
    return this.staff.call('POST', `/v1/admin/webhooks/${uuid}/rotate-secret`);
  }

  testWebhook(uuid: string): Promise<{ delivery_uuid: string }> {
    return this.staff.call('POST', `/v1/admin/webhooks/${uuid}/test`);
  }

  deliveries(endpoint: string, status: DeliveryStatus | ''): Promise<WebhookDelivery[]> {
    const q = new URLSearchParams();
    if (endpoint) q.set('endpoint', endpoint);
    if (status) q.set('status', status);
    const query = q.size ? `?${q}` : '';
    return this.staff.call<{ items: WebhookDelivery[] }>('GET', `/v1/admin/webhook-deliveries${query}`).then((r) => r.items);
  }

  delivery(uuid: string): Promise<WebhookDeliveryDetail> {
    return this.staff.call('GET', `/v1/admin/webhook-deliveries/${uuid}`);
  }

  resendDelivery(uuid: string): Promise<void> {
    return this.staff.call('POST', `/v1/admin/webhook-deliveries/${uuid}/resend`);
  }
}
