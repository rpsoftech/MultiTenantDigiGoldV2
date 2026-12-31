package auth

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Contact is how another module names a customer in a report to the shop.
type Contact struct {
	UUID  string
	Name  string // empty until the customer gave one
	Phone string
}

// CustomerContacts looks up customers of the transaction's tenant by internal id. Unknown ids are left out.
func CustomerContacts(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]Contact, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	rows, err := authdb.New(tx).CustomerContacts(ctx, authdb.CustomerContactsParams{TenantID: tenantID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("auth: customer contacts: %w", err)
	}
	out := make(map[int64]Contact, len(rows))
	for _, r := range rows {
		out[r.ID] = Contact{UUID: r.Uuid, Name: r.Name, Phone: r.Phone}
	}
	return out, nil
}
