// Package archtest enforces the module boundaries of the API: a module may not import another module's sqlc
// package or touch another module's tables. It has no runtime code; the rules are in the tests and are described in
// docs/architecture.md. This file holds what the tests check against.
package archtest

// Modules are the packages under internal/ that own code and data. A subpackage belongs to its parent module
// (internal/notify/smtpmail is part of notify). Everything else under internal/ is shared infrastructure that any
// module may use: config, db, httpx, txhttp, sqlq, paging, server, telemetry, wiring and the test helpers.
var Modules = []string{
	"apikeys", "audit", "auth", "backup", "changelog", "counter", "events", "fraud", "invoice", "kyc", "ledger", "media", "notify", "notifydelivery",
	"otpdelivery", "otpgate", "pageconfig", "platform", "pricing", "purchase", "recon", "sip", "support", "tenancy", "tenantconfig", "vendorbuy", "webhooks",
	"withdrawal",
}

// TableOwner says which module owns every table. A table that is not listed here fails the test, so a new
// migration has to name its owner. "future" marks tables that no code in this module touches yet; "vendor" belongs
// to the vendor platform (services/vendor) and the API must never touch it.
var TableOwner = map[string]string{
	"tenants": "tenancy", "tenant_domains": "tenancy",

	"config_versions": "pageconfig",

	"media_files": "media",

	"customers": "auth", "staff_users": "auth", "auth_sessions": "auth", "auth_rate_events": "auth",
	"otp_challenges": "auth", "staff_totp": "auth", "staff_recovery_codes": "auth", "staff_mfa_challenges": "auth",
	"staff_password_resets": "auth",
	"platform_sessions":     "auth", "platform_totp": "auth", "platform_recovery_codes": "auth",
	"platform_mfa_challenges": "auth", "platform_rate_events": "auth", "impersonation_sessions": "auth",

	"audit_logs": "audit",

	"wallets": "ledger", "ledger_entries": "ledger", "transactions": "ledger", "payments": "ledger",

	"pricing_settings": "pricing", "rate_quotes": "pricing",

	"counter_credit_requests": "counter", "counter_credit_otps": "counter",
	"withdrawal_requests": "withdrawal",

	"sips": "sip", "sip_runs": "sip",

	"kyc_verifications": "kyc", "customer_consents": "kyc", "terms_versions": "kyc",

	"provider_configs": "tenantconfig",

	"purchases": "purchase", "purchase_payments": "purchase",
	"recon_reports": "recon", "recon_findings": "recon",
	"invoice_profiles": "invoice", "invoice_counters": "invoice", "invoices": "invoice", "statements": "invoice", "statement_lines": "invoice",
	"api_keys": "apikeys", "api_key_usage": "apikeys",

	"tenant_exports": "backup",

	"events": "events",

	// The change log lives in its own schema; its tables are named with the schema.
	"changelog.tracked_tables": "changelog", "changelog.row_versions": "changelog", "changelog.entries": "changelog",
	"changelog.entries_default": "changelog", "changelog.watermark": "changelog", "changelog.shipments": "changelog",
	"changelog.tenant_keys": "changelog",

	"notifications": "notifydelivery",

	"fraud_flags": "fraud", "fraud_settings": "fraud", "fraud_decisions": "fraud",
	"reconciliation_runs": "future",

	"support_tickets": "support", "support_ticket_messages": "support", "support_ticket_transitions": "support",

	"webhook_endpoints": "webhooks", "webhook_deliveries": "webhooks", "webhook_delivery_attempts": "webhooks",

	// vendor_orders is the API's record of what it asked the vendor for; the other vendor_* tables are the vendor's.
	"vendor_orders": "vendorbuy",

	"vendor_audit": "vendor", "vendor_clients": "vendor", "vendor_purchases": "vendor",
	"vendor_rates": "vendor", "vendor_settlement_lines": "vendor", "vendor_settlements": "vendor",
}

// PeriodicJobs maps every file that starts a periodic job (a ticker or a timer) to the jobs it runs. The worker runs
// them all and the API runs none: the test fails when a file starts a ticker that is not listed here, or when
// docs/architecture.md does not list a job with the binary that runs it.
var PeriodicJobs = map[string][]string{
	"events/consumer.go":      {"events.consume", "events.recover"},
	"sip/scheduler.go":        {"sip.scheduler"},
	"backup/backup.go":        {"backup.run"},
	"backup/exportjob.go":     {"export.run"},
	"recon/job.go":            {"recon.daily"},
	"changelog/partitions.go": {"changelog.partitions"},
	"changelog/ship.go":       {"changelog.ship"},
	"fraud/service.go":        {"fraud.scan"},
	"vendorbuy/job.go":        {"vendor.orders"},
	"wiring/heartbeat.go":     {"worker.heartbeat"},
}

// ImportException allows module From to import the sqlc package of module To.
type ImportException struct{ From, To, Why string }

// TableException allows module From to read or write a table that module Owner owns.
type TableException struct{ From, Table, Why string }

// ImportExceptions lists the cross-module sqlc imports that exist today. Every entry is debt: remove it by
// calling the owner through a small interface (see docs/architecture.md, "Exceptions"). The test also fails when an
// entry is no longer needed, so the list can only shrink.
var ImportExceptions = []ImportException{}

// TableExceptions lists the cross-module table access that exists today. Same rules as ImportExceptions.
var TableExceptions = []TableException{
	{From: "events", Table: "tenants", Why: "reads the public tenant uuid for the event.failed notice; becomes tenancy lookup"},
	{From: "auth", Table: "audit_logs", Why: "writes its own audit rows and lists the platform's; becomes audit.Record and audit.PlatformTrail"},
	{From: "notifydelivery", Table: "audit_logs", Why: "writes audit rows; becomes audit.Record"},
	{From: "otpdelivery", Table: "audit_logs", Why: "writes audit rows; becomes audit.Record"},
	{From: "counter", Table: "customers", Why: "reads and locks the customer; becomes auth.Customers.Lookup / Lock"},
	{From: "kyc", Table: "customers", Why: "marks the customer verified; becomes auth.Customers.MarkVerified"},
	{From: "notifydelivery", Table: "customers", Why: "reads contact details; becomes auth.Customers.Contact"},
	{From: "pricing", Table: "customers", Why: "reads the customer for quotes; becomes auth.Customers.Lookup"},
	{From: "sip", Table: "customers", Why: "reads the customer for debits; becomes auth.Customers.Lookup"},
	{From: "withdrawal", Table: "customers", Why: "reads and locks the customer; becomes auth.Customers.Lookup / Lock"},
	{From: "counter", Table: "rate_quotes", Why: "reads the locked quote; becomes pricing.Quotes.Get"},
	{From: "sip", Table: "rate_quotes", Why: "reads the locked quote; becomes pricing.Quotes.Get"},
	{From: "counter", Table: "transactions", Why: "reads its transaction; becomes ledger.Transactions.Get"},
	{From: "notifydelivery", Table: "transactions", Why: "reads the transaction for receipts; becomes ledger.Transactions.Get"},
	{From: "withdrawal", Table: "transactions", Why: "reads its transaction; becomes ledger.Transactions.Get"},
	{From: "notifydelivery", Table: "ledger_entries", Why: "reads entries for receipts; becomes ledger.Transactions.Receipt"},
	{From: "sip", Table: "payments", Why: "records the debit; becomes ledger.Payments.Record"},
	{From: "purchase", Table: "customers", Why: "reads the customer id and uuid; becomes auth.Customers.Lookup"},
	{From: "purchase", Table: "rate_quotes", Why: "reads the locked quote id; becomes pricing.Quotes.Get"},
	{From: "withdrawal", Table: "wallets", Why: "reads the balance; becomes ledger.Wallets.Balance"},
	{From: "notifydelivery", Table: "tenants", Why: "reads the tenant name for messages; becomes tenancy.Lookup"},
	{From: "support", Table: "tenants", Why: "copies the tenant's public uuid onto a new ticket, so platform support can name the tenant without reading tenants; becomes tenancy.Lookup"},
	{From: "recon", Table: "tenants", Why: "the worker lists the active tenants to reconcile; becomes tenancy.ListActive"},
	{From: "backup", Table: "tenants", Why: "the worker lists the active tenants to export; becomes tenancy.ListActive"},
	{From: "otpdelivery", Table: "otp_challenges", Why: "deletes the login challenge when delivery fails for good; becomes auth.OTP.Discard"},
	{From: "fraud", Table: "customers", Why: "reads the public uuid and compares identifiers inside one tenant for the duplicate scan; becomes auth.Customers.Lookup"},
	{From: "fraud", Table: "transactions", Why: "counts and sums a customer's money movements for velocity; becomes ledger.Transactions.Activity"},
	{From: "fraud", Table: "wallets", Why: "tells which metal a movement belongs to; becomes ledger.Transactions.Activity"},
	{From: "fraud", Table: "withdrawal_requests", Why: "counts a customer's redemption requests; becomes withdrawal.Requests.Count"},
	{From: "fraud", Table: "tenants", Why: "lists the active tenants for the scan job; becomes tenancy.ActiveIDs"},
	{From: "invoice", Table: "customers", Why: "reads the buyer's name and address for the invoice; becomes auth.Customers.Lookup"},
	{From: "invoice", Table: "transactions", Why: "reads the sale an invoice is made from and the ledger movements of a statement; becomes ledger.Transactions.Get"},
	{From: "invoice", Table: "wallets", Why: "tells which metal a sale and a movement belong to; becomes ledger.Transactions.Get"},
	{From: "invoice", Table: "ledger_entries", Why: "sums balances and lists movements for statements, and tells a reversed sale; becomes ledger.Transactions.Statement"},
	{From: "invoice", Table: "rate_quotes", Why: "reads the GST rate the sale was priced with; becomes pricing.Quotes.Get"},
	{From: "otpdelivery", Table: "counter_credit_requests", Why: "cancels the counter credit when delivery fails for good; becomes counter.Cancel"},
}
