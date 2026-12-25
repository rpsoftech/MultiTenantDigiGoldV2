/** Shapes of the staff routes in `api/openapi.yaml`. Money is integer paise, percentages are basis points. */
import type { Metal } from '@digigold/config-schema';

export type { Metal };

export interface StaffTokens {
  access_token: string;
  refresh_token: string;
  subject: { type: 'staff' | 'customer'; uuid: string; role?: string };
  /** Sent once, when the second step is first set up. */
  recovery_codes?: string[];
}

export interface MfaStep {
  mfa: { status: 'required' | 'enrollment_required'; token: string };
}

export interface Enrollment {
  secret: string;
  otpauth_uri: string;
}

export interface PricingValues {
  mode: 'dynamic' | 'fixed';
  fixed_rate_paise_g: number;
  margin_type: 'none' | 'fixed_amount' | 'percent';
  margin_value: number;
  gst_enabled: boolean;
  gst_bps: number;
  weekend_trading: boolean;
}

export interface PricingSettings extends PricingValues {
  metal: Metal;
  updated_at: string;
}
