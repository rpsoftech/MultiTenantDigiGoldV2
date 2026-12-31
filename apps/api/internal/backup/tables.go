package backup

import "regexp"

// ExportTable is one table in a tenant export. The export reads it through row-level security in the tenant's own
// transaction, so it only ever returns that tenant's rows; Deny lists columns that are removed before anything is
// written (credentials and one time code hashes).
type ExportTable struct {
	Name string
	Deny []string
}

// ExportTables is the allow-list of tables in a tenant export, in file order. A tenant table that is in neither this
// list nor ExportExcluded fails TestEveryTenantTableIsExportedOrExcluded, so a new migration has to decide.
//
// KYC: customers and kyc_verifications hold the masked PAN (XXXXXX123A) and the last four digits of the Aadhaar
// number only, by their own CHECK constraints. The platform never stores the full numbers, so none can be exported.
var ExportTables = []ExportTable{
	{Name: "tenant_domains"},
	{Name: "pricing_settings"},
	{Name: "staff_users", Deny: []string{"password_hash"}},
	{Name: "customers"},
	{Name: "customer_consents"},
	{Name: "kyc_verifications"},
	{Name: "wallets"},
	{Name: "rate_quotes"},
	{Name: "transactions"},
	{Name: "payments"},
	{Name: "ledger_entries"},
	{Name: "sips"},
	{Name: "sip_runs"},
	{Name: "withdrawal_requests", Deny: []string{"otp_hash"}},
	{Name: "counter_credit_requests", Deny: []string{"otp_hash"}},
	{Name: "purchases"},
	{Name: "purchase_payments"},
	{Name: "fraud_settings"},
	{Name: "fraud_flags"},
	{Name: "fraud_decisions"},
	{Name: "recon_reports"},
	{Name: "recon_findings"},
	{Name: "support_tickets"},
	{Name: "support_ticket_messages"},
	{Name: "support_ticket_transitions"},
	{Name: "invoice_profiles"},
	{Name: "invoices"},
	{Name: "statements"},
	{Name: "statement_lines"},
	{Name: "audit_logs"},
	{Name: "tenant_exports"},
	// The list of uploaded pictures. The picture files themselves are in the media store, not in the export.
	{Name: "media_files"},
}

// ExportExcluded names the tenant tables that are never exported, each with the reason. They hold credentials,
// session and one time code material, delivery plumbing or other internals; none is the tenant's business data.
var ExportExcluded = map[string]string{
	"auth_sessions":             "login sessions: token hashes",
	"impersonation_sessions":    "platform sessions: token hashes. What was done in them is in audit_logs",
	"otp_challenges":            "one time code hashes",
	"auth_rate_events":          "login throttling counters",
	"staff_totp":                "authenticator secrets",
	"staff_recovery_codes":      "recovery code hashes",
	"staff_mfa_challenges":      "second factor challenges",
	"staff_password_resets":     "password reset requests: token hashes",
	"api_keys":                  "API key hashes",
	"api_key_usage":             "API key usage counters",
	"provider_configs":          "sealed provider credentials",
	"webhook_endpoints":         "signing secrets",
	"webhook_deliveries":        "delivery plumbing",
	"webhook_delivery_attempts": "delivery plumbing",
	"invoice_counters":          "number sequences only, derived data",
	"events":                    "the event outbox",
	"notifications":             "message delivery queue",
	"counter_credit_otps":       "one time code hashes",
	"config_versions":           "tenant configuration owned by the render engine, exported with it later",
	"reconciliation_runs":       "replaced by recon_reports",
	"vendor_orders":             "vendor platform data, not the tenant's",
	"vendor_audit":              "vendor platform data, not the tenant's",
	"vendor_clients":            "vendor platform data, not the tenant's",
	"vendor_purchases":          "vendor platform data, not the tenant's",
	"vendor_settlements":        "vendor platform data, not the tenant's",
	"vendor_settlement_lines":   "vendor platform data, not the tenant's",
}

// sensitiveColumn catches a credential-looking column that someone adds later and forgets to deny. The export drops
// it and TestExportDropsSensitiveColumns keeps the list honest.
var sensitiveColumn = regexp.MustCompile(`(?i)(secret|password|passwd|token|_hash$|^hash$|signature|wrapped|ciphertext|private_key|otp_code)`)

// LooksSensitive reports whether a column name looks like a credential.
func LooksSensitive(column string) bool { return sensitiveColumn.MatchString(column) }
