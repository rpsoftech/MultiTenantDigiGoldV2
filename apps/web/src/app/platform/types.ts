/** Shapes of the `/platform/v1` answers in `api/openapi.yaml`. */
export type PlatformRole = 'support' | 'god';

export interface PlatformSession {
  access_token: string;
  access_expires_at: string;
  role: PlatformRole;
  uuid: string;
  recovery_codes?: string[];
}

export interface PlatformMfaStep {
  mfa: { status: 'required' | 'enrollment_required'; token: string };
}

export interface PlatformMe {
  uuid: string;
  email: string;
  role: PlatformRole;
  reverified: boolean;
  /** Another user reset the password: nothing else works until it is changed. */
  password_change_required: boolean;
}

export interface AuditEntry {
  at: string;
  action: string;
  actor?: string;
  account?: string;
  shop?: { uuid: string; name: string };
  detail?: { reason?: string; method?: string; path?: string; role?: PlatformRole; active?: boolean };
}

export interface PlatformAccount {
  uuid: string;
  email: string;
  role: PlatformRole;
  active: boolean;
  two_factor: boolean;
  created_at: string;
}

export type TenantStatus = 'active' | 'suspended' | 'lapsed';
export type Plan = 'subscription' | 'per_transaction';

export interface TenantRecord {
  uuid: string;
  name: string;
  status: TenantStatus;
  plan: Plan;
  export_until?: string;
  platform_default: boolean;
  domains: string[];
  /** Only in answers about one tenant. */
  domain_records?: TenantDomain[];
  created_at: string;
}

export interface TenantDomain {
  domain: string;
  primary: boolean;
  /** Null until the domain is verified: until then it serves nothing. */
  verified_at: string | null;
}

export interface Onboarding {
  name: string;
  domain: string;
  owner_email: string;
  owner_password: string;
  plan: Plan;
}

export interface ImpersonationGrant {
  uuid: string;
  access_token: string;
  access_expires_at: string;
}

export interface PageVersion {
  version: number;
  live: boolean;
  published_at?: string;
  config?: unknown;
}

export interface TermsVersion {
  version: string;
  body_url: string;
  published_at: string;
}

export interface Page<T> {
  items: T[];
  next?: string;
}

export type TicketStatus = 'open' | 'pending' | 'resolved' | 'closed';

export interface PlatformTicket {
  uuid: string;
  tenant_uuid?: string;
  subject: string;
  status: TicketStatus;
  last_activity_at: string;
  messages?: { uuid: string; author_type: string; body: string; created_at: string }[];
}
