package flowtest_test

import (
	"errors"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
)

// The services refuse an impersonation too, so a caller that does not come through the guarded routes cannot make
// these either.
func TestServicesRefuseCredentialsUnderImpersonation(t *testing.T) {
	e := flowtest.New(t)
	ctx := db.WithOperator(e.Ctx(e.A), db.Operator{Kind: db.OperatorImpersonation, ID: 1})
	to := "https://erp.example.test/hook"

	_, _, keyErr := e.APIKeys.Create(ctx, apikeys.Actor{}, "erp", []string{"webhooks:read"})
	_, _, hookErr := e.Webhooks.Create(ctx, webhooks.Actor{}, webhooks.CreateInput{URL: to})
	_, updateErr := e.Webhooks.Update(ctx, webhooks.Actor{}, anyUUID, webhooks.UpdateInput{URL: &to})
	_, _, rotateErr := e.Webhooks.RotateSecret(ctx, webhooks.Actor{}, anyUUID)
	_, testErr := e.Webhooks.Test(ctx, webhooks.Actor{}, anyUUID)
	_, configErr := e.ProviderConfigs.Set(ctx, tenantconfig.Actor{}, "whatsapp", "whatsapp_cloud", tenantconfig.Creds{
		"phone_number_id": "1234567890", "access_token": "test-access-token-0001", "app_secret": "test-app-secret-0001"})
	_, exportErr := e.Backup.IssueLink(ctx, backup.Caller{}, e.A.UUID, anyUUID)
	_, invoiceErr := e.Invoice.NewLink(ctx, invoice.Actor{StaffID: 1}, invoice.DocInvoice, anyUUID, 0)

	for what, err := range map[string]error{"api key": keyErr, "webhook": hookErr, "webhook update": updateErr,
		"webhook secret": rotateErr, "webhook test": testErr, "provider credentials": configErr,
		"export link": exportErr, "invoice link": invoiceErr} {
		if !errors.Is(err, auth.ErrForbidden) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if n := e.Count(t, `SELECT (SELECT count(*) FROM api_keys) + (SELECT count(*) FROM webhook_endpoints) + (SELECT count(*) FROM provider_configs)`); n != 0 {
		t.Errorf("%d rows were made", n)
	}
}

// Staff changes refuse an impersonation by what it is, even when the id behind it is that of an active owner.
func TestStaffChangesRefuseAnImpersonatingPrincipal(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	e.Staff(t, e.A, "clerk@a.test", auth.RoleCounterStaff)
	ctx := e.Ctx(e.A)
	p, err := e.Auth.Authenticate(ctx, owner.Token)
	if err != nil {
		t.Fatal(err)
	}
	p.Impersonation = &auth.Impersonation{AdminID: p.StaffID}
	staff, err := e.Auth.ListStaff(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var clerk string
	for _, m := range staff {
		if m.Role == auth.RoleCounterStaff {
			clerk = m.UUID
		}
	}

	m := auth.Meta{IP: "10.9.0.3"}
	role := auth.RoleOwner
	_, addErr := e.Auth.AddStaff(ctx, p, "new@a.test", auth.RoleOwner, flowtest.Password, m)
	_, changeErr := e.Auth.ChangeStaff(ctx, p, clerk, auth.MemberChange{Role: &role}, m)
	resetErr := e.Auth.ResetStaffTOTP(ctx, p, clerk, m)
	for what, err := range map[string]error{"add": addErr, "change": changeErr, "reset two factor": resetErr} {
		if !errors.Is(err, auth.ErrForbidden) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM staff_users WHERE role = 'owner'`); n != 1 {
		t.Errorf("%d owners", n)
	}
}
