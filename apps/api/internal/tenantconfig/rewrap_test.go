package tenantconfig

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig/tenantconfigdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// A lazy rewrap that read a slot before a concurrent Set must not write its stale data key over the new one.
func TestStaleRewrapDoesNotOverwriteAConcurrentSet(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "Shop", "shop.test", "active")
	ctx := db.WithTenantID(context.Background(), tn.ID)
	k1, k2 := []byte("k1-master-key-for-tests-32bytes!"), []byte("k2-master-key-for-tests-32bytes!")
	oldRing, _ := secretbox.NewKeyring(map[string][]byte{"k1": k1}, "k1")
	newRing, _ := secretbox.NewKeyring(map[string][]byte{"k1": k1, "k2": k2}, "k2")
	oldSvc := &Service{Pool: d.App, Keys: oldRing}
	newSvc := &Service{Pool: d.App, Keys: newRing}

	creds := func(token string) Creds { return Creds{"base_url": "https://gw.example.com", "token": token} }
	if _, err := oldSvc.Set(ctx, Actor{}, KindWhatsApp, "whatsapp_gateway", creds("first-token-value")); err != nil {
		t.Fatal(err)
	}
	// The rewrapping process reads the slot ...
	var stale tenantconfigdb.GetProviderConfigRow
	if err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stale, err = tenantconfigdb.New(tx).GetProviderConfig(ctx, tenantconfigdb.GetProviderConfigParams{TenantID: tn.ID, Kind: string(KindWhatsApp)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// ... a rotation lands under the same old key id (a process that still seals under k1) ...
	if _, err := oldSvc.Set(ctx, Actor{}, KindWhatsApp, "whatsapp_gateway", creds("second-token-value")); err != nil {
		t.Fatal(err)
	}
	// ... and then the stale rewrap runs.
	newSvc.rewrap(ctx, tn.ID, KindWhatsApp, stale, secretbox.Sealed{KeyID: *stale.KeyID, WrappedDEK: stale.WrappedDek, Ciphertext: stale.Ciphertext})

	r, err := newSvc.Resolve(ctx, KindWhatsApp)
	if err != nil || r.Creds["token"] != "second-token-value" {
		t.Fatalf("after a stale rewrap: %v, %v (the newer credentials were damaged)", r.Creds["token"] == "", err)
	}
}
