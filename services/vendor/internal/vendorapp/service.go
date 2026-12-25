package vendorapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Limits. They stop a bad feed or a bad client from producing nonsense.
const (
	MaxRatePaiseG   = 100_000_000 // 10 lakh rupees per gram, same bound as the rate service
	MaxQuantityMg   = 100_000_000 // 100 kg in one order
	MaxFutureSkew   = 5 * time.Second
	MaxSettleSpan   = 366 // days
	maxReferenceLen = 64
	mgPerGram       = 1000
)

// Errors the HTTP layer maps to status codes.
var (
	ErrBadMetal        = errors.New("vendor: unknown metal")
	ErrBadRate         = errors.New("vendor: rate out of range")
	ErrBadTime         = errors.New("vendor: time is in the future")
	ErrOlderRate       = errors.New("vendor: a newer rate is already published")
	ErrNoRate          = errors.New("vendor: no rate published for this metal")
	ErrStaleRate       = errors.New("vendor: the latest rate is too old")
	ErrBadQuantity     = errors.New("vendor: quantity out of range")
	ErrBadReference    = errors.New("vendor: reference too long")
	ErrBadIdemKey      = errors.New("vendor: idempotency key must be 8 to 128 printable characters")
	ErrIdemKeyReuse    = errors.New("vendor: idempotency key was used with a different request")
	ErrNotFound        = errors.New("vendor: not found")
	ErrBadPeriod       = errors.New("vendor: bad settlement period")
	ErrTenantNotActive = errors.New("vendor: tenant cannot place orders")
)

// Metal names.
const (
	Gold   = "gold"
	Silver = "silver"
)

func validMetal(m string) bool { return m == Gold || m == Silver }

// Service holds the vendor business rules.
type Service struct {
	Store      *Store
	Box        *SecretBox
	Now        func() time.Time
	RateMaxAge time.Duration // an order fills only against a rate this fresh
	Forwarder  RateForwarder // optional: pushes new rates to the rate service
	Jump       JumpLimits    // how far a rate may move from the last one without a confirmation
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// RateForwarder pushes a published rate to the platform rate service.
type RateForwarder interface {
	Forward(ctx context.Context, r Rate) error
}

// ---------------------------------------------------------------- rates

// Rate is a published vendor rate, in paise per gram.
type Rate struct {
	UUID        string    `json:"id"`
	Metal       string    `json:"metal"`
	RatePaiseG  int64     `json:"rate_paise_g"`
	AsOf        time.Time `json:"as_of"`
	PublishedBy string    `json:"published_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type rateRow struct {
	id int64
	Rate
}

func scanRate(row pgx.Row) (rateRow, error) {
	var r rateRow
	err := row.Scan(&r.id, &r.UUID, &r.Metal, &r.RatePaiseG, &r.AsOf, &r.PublishedBy, &r.CreatedAt)
	return r, err
}

// PublishRate stores a new rate. as_of defaults to now. A rate older than the latest one for the metal is
// refused, so history only moves forward, and so is one too far from the latest (*RateJumpError). The rate is
// forwarded to the rate service after it is stored; a forwarding failure is returned separately and never undoes
// the stored rate.
func (s *Service) PublishRate(ctx context.Context, actor, metal string, ratePaiseG int64, asOf *time.Time) (rate Rate, fwdErr error, err error) {
	return s.publishRate(ctx, actor, metal, ratePaiseG, asOf, false)
}

// PublishConfirmedRate is PublishRate for a person who has seen both rates and says the move is right. Every other
// check still applies. Only the operator panel calls it, never a feed.
func (s *Service) PublishConfirmedRate(ctx context.Context, actor, metal string, ratePaiseG int64, asOf *time.Time) (rate Rate, fwdErr error, err error) {
	return s.publishRate(ctx, actor, metal, ratePaiseG, asOf, true)
}

func (s *Service) publishRate(ctx context.Context, actor, metal string, ratePaiseG int64, asOf *time.Time, confirmed bool) (rate Rate, fwdErr error, err error) {
	if !validMetal(metal) {
		return Rate{}, nil, ErrBadMetal
	}
	if ratePaiseG <= 0 || ratePaiseG > MaxRatePaiseG {
		return Rate{}, nil, ErrBadRate
	}
	now := s.now()
	at := now
	if asOf != nil {
		at = *asOf
	}
	if at.After(now.Add(MaxFutureSkew)) {
		return Rate{}, nil, ErrBadTime
	}
	err = s.Store.inGlobal(ctx, func(tx pgx.Tx) error {
		// One publisher per metal at a time, so the checks against the last rate cannot race.
		if _, err := tx.Exec(ctx, sqlText("AdvisoryLock"), "vendor_rate:"+metal); err != nil {
			return err
		}
		detail := map[string]any{"metal": metal, "rate_paise_g": ratePaiseG, "as_of": at}
		if cur, err := scanRate(tx.QueryRow(ctx, sqlText("LatestRate"), metal)); err == nil {
			if at.Before(cur.AsOf) {
				return ErrOlderRate
			}
			// The last rate counts however old it is: after a long gap a person confirms a real move.
			if jump := s.Jump.check(metal, cur.RatePaiseG, ratePaiseG); jump != nil {
				if !confirmed {
					return jump
				}
				detail["confirmed_jump"], detail["last_rate_paise_g"], detail["limit_bp"] = true, jump.LastPaiseG, jump.LimitBP
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		r, err := scanRate(tx.QueryRow(ctx, sqlText("InsertRate"), metal, ratePaiseG, at, actor))
		if err != nil {
			return err
		}
		rate = r.Rate
		return s.audit(ctx, tx, actor, "rate.publish", nil, detail)
	})
	if err != nil {
		return Rate{}, nil, err
	}
	if s.Forwarder != nil {
		fwdErr = s.Forwarder.Forward(ctx, rate)
	}
	return rate, fwdErr, nil
}

// LatestRate returns the newest rate for a metal.
func (s *Service) LatestRate(ctx context.Context, metal string) (Rate, error) {
	if !validMetal(metal) {
		return Rate{}, ErrBadMetal
	}
	var out Rate
	err := s.Store.inGlobal(ctx, func(tx pgx.Tx) error {
		r, err := scanRate(tx.QueryRow(ctx, sqlText("LatestRate"), metal))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoRate
		}
		out = r.Rate
		return err
	})
	return out, err
}

// RateHistory lists rates for a metal, newest first, with as_of in [from, to).
func (s *Service) RateHistory(ctx context.Context, metal string, from, to time.Time, limit int) ([]Rate, error) {
	if !validMetal(metal) {
		return nil, ErrBadMetal
	}
	limit = clampLimit(limit)
	out := []Rate{}
	err := s.Store.inGlobal(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListRates"), metal, from, to, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRate(rows)
			if err != nil {
				return err
			}
			out = append(out, r.Rate)
		}
		return rows.Err()
	})
	return out, err
}

func clampLimit(n int) int {
	switch {
	case n <= 0:
		return 100
	case n > 1000:
		return 1000
	}
	return n
}

// ---------------------------------------------------------------- tenants (operator side)

// Tenant is what the operator panel shows about a tenant.
type Tenant struct {
	ID     int64  `json:"-"`
	UUID   string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Tenants lists every tenant.
func (s *Service) Tenants(ctx context.Context) ([]Tenant, error) {
	out := []Tenant{}
	err := s.Store.inOperator(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListTenants"))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Tenant
			if err := rows.Scan(&t.ID, &t.UUID, &t.Name, &t.Status); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// TenantByUUID finds one tenant by its public id.
func (s *Service) TenantByUUID(ctx context.Context, uuid string) (Tenant, error) {
	var t Tenant
	err := s.Store.inOperator(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, sqlText("GetTenantByUUID"), uuid).Scan(&t.ID, &t.UUID, &t.Name, &t.Status)
		if errors.Is(err, pgx.ErrNoRows) || isBadUUID(err) {
			return ErrNotFound
		}
		return err
	})
	return t, err
}

// ---------------------------------------------------------------- clients (credentials)

// Client is an API credential of a tenant. The secret is never part of it.
type Client struct {
	UUID      string     `json:"id"`
	KeyID     string     `json:"key_id"`
	Label     string     `json:"label"`
	Active    bool       `json:"active"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func scanClient(row pgx.Row) (Client, error) {
	var c Client
	err := row.Scan(&c.UUID, &c.KeyID, &c.Label, &c.Active, &c.CreatedAt, &c.RevokedAt)
	return c, err
}

// NewClient is a fresh credential. Secret is shown once, here, and cannot be read back.
type NewClient struct {
	Client
	Secret string `json:"secret"`
}

// CreateClient issues a credential for a tenant.
func (s *Service) CreateClient(ctx context.Context, actor string, tenantID int64, label string) (NewClient, error) {
	if len(label) > 100 {
		label = label[:100]
	}
	keyID, secret, err := newCredential()
	if err != nil {
		return NewClient{}, err
	}
	sealed, err := s.Box.Seal([]byte(secret), []byte(keyID))
	if err != nil {
		return NewClient{}, err
	}
	var out NewClient
	err = s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := scanClient(tx.QueryRow(ctx, sqlText("InsertClient"), tenantID, keyID, sealed, label))
		if err != nil {
			return err
		}
		out = NewClient{Client: c, Secret: secret}
		return s.audit(ctx, tx, actor, "client.create", &tenantID, map[string]any{"key_id": keyID})
	})
	return out, err
}

// ListClients lists a tenant's credentials.
func (s *Service) ListClients(ctx context.Context, tenantID int64) ([]Client, error) {
	out := []Client{}
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListClients"), tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanClient(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// RevokeClient disables a credential. Revoking twice is harmless.
func (s *Service) RevokeClient(ctx context.Context, actor string, tenantID int64, clientUUID string) (Client, error) {
	var out Client
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := scanClient(tx.QueryRow(ctx, sqlText("RevokeClient"), tenantID, clientUUID))
		if errors.Is(err, pgx.ErrNoRows) || isBadUUID(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = c
		return s.audit(ctx, tx, actor, "client.revoke", &tenantID, map[string]any{"key_id": c.KeyID})
	})
	return out, err
}

// Principal is who a verified request belongs to.
type Principal struct {
	ClientID int64
	TenantID int64
	Status   string
}

// Authenticate resolves and verifies a signed request. Every failure that could reveal whether a key exists
// returns ErrUnauthorized, so a caller cannot probe for valid key ids.
func (s *Service) Authenticate(ctx context.Context, keyID string, verify func(secret string) bool) (Principal, error) {
	var p Principal
	var sealed []byte
	var active bool
	err := s.Store.run(ctx, scope{lookupKey: keyID}, func(tx pgx.Tx) error {
		var u string
		err := tx.QueryRow(ctx, sqlText("GetClientByKey"), keyID).Scan(&p.ClientID, &u, &p.TenantID, &sealed, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		return err
	})
	if err != nil {
		return Principal{}, err
	}
	secret, err := s.Box.Open(sealed, []byte(keyID))
	if err != nil || !active || !verify(string(secret)) {
		return Principal{}, ErrUnauthorized
	}
	err = s.Store.inTenant(ctx, p.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, sqlText("GetTenantStatus"), p.TenantID).Scan(&p.Status)
	})
	if err != nil {
		return Principal{}, err
	}
	if p.Status == "suspended" {
		return Principal{}, ErrTenantNotActive
	}
	return p, nil
}

// ErrUnauthorized is the one answer for any failed signature check.
var ErrUnauthorized = errors.New("vendor: unauthorized")

// ---------------------------------------------------------------- orders

// OrderRequest is a purchase request from a tenant.
type OrderRequest struct {
	Metal      string `json:"metal"`
	QuantityMg int64  `json:"quantity_mg"`
	Reference  string `json:"reference,omitempty"`
}

// Order is a filled purchase. The vendor fills at the latest published rate, immediately.
type Order struct {
	UUID         string    `json:"order_id"`
	Status       string    `json:"status"`
	Metal        string    `json:"metal"`
	QuantityMg   int64     `json:"quantity_mg"`
	RatePaiseG   int64     `json:"rate_paise_g"`
	RateAsOf     time.Time `json:"rate_as_of"`
	AmountPaise  int64     `json:"amount_paise"`
	Reference    string    `json:"reference,omitempty"`
	SettlementID *string   `json:"settlement_id"`
	CreatedAt    time.Time `json:"created_at"`
}

// AmountPaise is quantity (mg) times rate (paise per gram) divided by 1000, rounded half up. Integer only.
func AmountPaise(quantityMg, ratePaiseG int64) int64 {
	return (quantityMg*ratePaiseG + mgPerGram/2) / mgPerGram
}

// requestHash is the fingerprint of what the client asked for, independent of JSON formatting.
func requestHash(r OrderRequest) []byte {
	b, _ := json.Marshal([]any{r.Metal, r.QuantityMg, r.Reference})
	sum := sha256.Sum256(b)
	return sum[:]
}

func validIdemKey(k string) bool {
	if len(k) < 8 || len(k) > 128 {
		return false
	}
	for _, c := range k {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// PlaceOrder fills an order. The idempotency key is required: the same key with the same request returns the
// stored order and replayed is true, the same key with a different request is ErrIdemKeyReuse. The first call
// and every replay see the same answer even if rates moved in between.
func (s *Service) PlaceOrder(ctx context.Context, p Principal, idemKey string, req OrderRequest) (o Order, replayed bool, err error) {
	if !validIdemKey(idemKey) {
		return Order{}, false, ErrBadIdemKey
	}
	req.Reference = strings.TrimSpace(req.Reference)
	switch {
	case !validMetal(req.Metal):
		return Order{}, false, ErrBadMetal
	case req.QuantityMg <= 0 || req.QuantityMg > MaxQuantityMg:
		return Order{}, false, ErrBadQuantity
	case len(req.Reference) > maxReferenceLen:
		return Order{}, false, ErrBadReference
	}
	if p.Status != "active" {
		return Order{}, false, ErrTenantNotActive // lapsed tenants are read only
	}
	hash := requestHash(req)
	err = s.Store.inTenant(ctx, p.TenantID, func(tx pgx.Tx) error {
		if got, found, err := s.existingOrder(ctx, tx, p.TenantID, idemKey, hash); err != nil {
			return err
		} else if found {
			o, replayed = got, true
			return nil
		}
		cur, err := scanRate(tx.QueryRow(ctx, sqlText("LatestRate"), req.Metal))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoRate
		}
		if err != nil {
			return err
		}
		if s.RateMaxAge > 0 && s.now().Sub(cur.AsOf) > s.RateMaxAge {
			return ErrStaleRate
		}
		amount := AmountPaise(req.QuantityMg, cur.RatePaiseG)
		var uuid string
		var created time.Time
		err = tx.QueryRow(ctx, sqlText("InsertPurchase"), p.TenantID, p.ClientID, idemKey, hash, nullIfEmpty(req.Reference),
			req.Metal, req.QuantityMg, cur.id, cur.RatePaiseG, amount).Scan(&uuid, &created)
		if errors.Is(err, pgx.ErrNoRows) {
			// A concurrent request with the same key won the insert. Answer with its order.
			got, found, e := s.existingOrder(ctx, tx, p.TenantID, idemKey, hash)
			if e != nil {
				return e
			}
			if !found {
				return fmt.Errorf("vendor: order vanished after conflict")
			}
			o, replayed = got, true
			return nil
		}
		if err != nil {
			return err
		}
		o = Order{UUID: uuid, Status: "filled", Metal: req.Metal, QuantityMg: req.QuantityMg, RatePaiseG: cur.RatePaiseG,
			RateAsOf: cur.AsOf, AmountPaise: amount, Reference: req.Reference, CreatedAt: created}
		return nil
	})
	if err != nil {
		return Order{}, false, err
	}
	return o, replayed, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Service) existingOrder(ctx context.Context, tx pgx.Tx, tenantID int64, key string, hash []byte) (Order, bool, error) {
	var o Order
	var stored []byte
	var ref *string
	err := tx.QueryRow(ctx, sqlText("GetPurchaseByKey"), tenantID, key).
		Scan(&o.UUID, &stored, &ref, &o.Metal, &o.QuantityMg, &o.RatePaiseG, &o.RateAsOf, &o.AmountPaise, &o.CreatedAt, &o.SettlementID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, false, nil
	}
	if err != nil {
		return Order{}, false, err
	}
	if !bytes.Equal(stored, hash) {
		return Order{}, false, ErrIdemKeyReuse
	}
	o.Status = "filled"
	if ref != nil {
		o.Reference = *ref
	}
	return o, true, nil
}

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	var ref *string
	err := row.Scan(&o.UUID, &ref, &o.Metal, &o.QuantityMg, &o.RatePaiseG, &o.RateAsOf, &o.AmountPaise, &o.CreatedAt, &o.SettlementID)
	o.Status = "filled"
	if ref != nil {
		o.Reference = *ref
	}
	return o, err
}

// GetOrder returns one order of the tenant.
func (s *Service) GetOrder(ctx context.Context, tenantID int64, orderUUID string) (Order, error) {
	var o Order
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, err = scanOrder(tx.QueryRow(ctx, sqlText("GetPurchase"), tenantID, orderUUID))
		if errors.Is(err, pgx.ErrNoRows) || isBadUUID(err) {
			return ErrNotFound
		}
		return err
	})
	return o, err
}

// ListOrders returns the tenant's newest orders.
func (s *Service) ListOrders(ctx context.Context, tenantID int64, limit int) ([]Order, error) {
	out := []Order{}
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListPurchases"), tenantID, clampLimit(limit))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				return err
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, err
}

// ---------------------------------------------------------------- settlements

// SettlementLine is one metal of a statement.
type SettlementLine struct {
	Metal       string `json:"metal"`
	OrderCount  int    `json:"order_count"`
	QuantityMg  int64  `json:"quantity_mg"`
	AmountPaise int64  `json:"amount_paise"`
}

// Settlement is a per tenant statement for [period_start, period_end), India dates.
type Settlement struct {
	UUID             string           `json:"id"`
	PeriodStart      string           `json:"period_start"`
	PeriodEnd        string           `json:"period_end"`
	OrderCount       int              `json:"order_count"`
	TotalAmountPaise int64            `json:"total_amount_paise"`
	GeneratedAt      time.Time        `json:"generated_at"`
	Lines            []SettlementLine `json:"lines"`
}

var ist = time.FixedZone("IST", 5*3600+1800)

const dateLayout = "2006-01-02"

type settlementRow struct {
	id         int64
	start, end time.Time
	Settlement
}

func scanSettlement(row pgx.Row) (settlementRow, error) {
	var r settlementRow
	err := row.Scan(&r.id, &r.UUID, &r.start, &r.end, &r.OrderCount, &r.TotalAmountPaise, &r.GeneratedAt)
	r.PeriodStart, r.PeriodEnd = r.start.Format(dateLayout), r.end.Format(dateLayout)
	r.Lines = []SettlementLine{} // JSON [] and never null, also where lines are not loaded
	return r, err
}

func (s *Service) lines(ctx context.Context, tx pgx.Tx, tenantID, id int64) ([]SettlementLine, error) {
	rows, err := tx.Query(ctx, sqlText("ListSettlementLines"), tenantID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SettlementLine{}
	for rows.Next() {
		var l SettlementLine
		if err := rows.Scan(&l.Metal, &l.OrderCount, &l.QuantityMg, &l.AmountPaise); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ParsePeriod validates a statement period: whole India days, start before end, ending before today so every
// order of the period is already committed, and no longer than a year.
func (s *Service) ParsePeriod(start, end string) (time.Time, time.Time, error) {
	a, err1 := time.Parse(dateLayout, start)
	b, err2 := time.Parse(dateLayout, end)
	if err1 != nil || err2 != nil || !a.Before(b) {
		return time.Time{}, time.Time{}, ErrBadPeriod
	}
	today := s.now().In(ist).Format(dateLayout)
	todayT, _ := time.Parse(dateLayout, today)
	if b.After(todayT) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: the period must end by today", ErrBadPeriod)
	}
	if b.Sub(a) > MaxSettleSpan*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: longer than %d days", ErrBadPeriod, MaxSettleSpan)
	}
	return a, b, nil
}

// GenerateSettlement closes a period for a tenant. Orders in the period that no statement has claimed are
// claimed by this one. Asking again for the same period returns the same statement (created false). Because
// orders are claimed, no order is ever counted on two statements, even when periods overlap.
func (s *Service) GenerateSettlement(ctx context.Context, actor string, tenantID int64, start, end string) (st Settlement, created bool, err error) {
	a, b, err := s.ParsePeriod(start, end)
	if err != nil {
		return Settlement{}, false, err
	}
	err = s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, sqlText("AdvisoryLock"), fmt.Sprintf("vendor_settle:%d", tenantID)); err != nil {
			return err
		}
		if r, err := scanSettlement(tx.QueryRow(ctx, sqlText("GetSettlementByPeriod"), tenantID, a, b)); err == nil {
			st = r.Settlement
			st.Lines, err = s.lines(ctx, tx, tenantID, r.id)
			return err
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		r, err := scanSettlement(tx.QueryRow(ctx, sqlText("InsertSettlement"), tenantID, a, b))
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, sqlText("ClaimPurchases"), tenantID, r.id, a, b)
		if err != nil {
			return err
		}
		if int(tag.RowsAffected()) != r.OrderCount {
			return fmt.Errorf("vendor: settlement claimed %d orders, expected %d", tag.RowsAffected(), r.OrderCount)
		}
		if _, err := tx.Exec(ctx, sqlText("InsertSettlementLines"), tenantID, r.id); err != nil {
			return err
		}
		st = r.Settlement
		if st.Lines, err = s.lines(ctx, tx, tenantID, r.id); err != nil {
			return err
		}
		created = true
		return s.audit(ctx, tx, actor, "settlement.generate", &tenantID, map[string]any{"period_start": start, "period_end": end, "orders": r.OrderCount})
	})
	if err != nil {
		return Settlement{}, false, err
	}
	return st, created, nil
}

// ListSettlements returns a tenant's statements, newest period first, without lines.
func (s *Service) ListSettlements(ctx context.Context, tenantID int64, limit int) ([]Settlement, error) {
	out := []Settlement{}
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListSettlements"), tenantID, clampLimit(limit))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanSettlement(rows)
			if err != nil {
				return err
			}
			out = append(out, r.Settlement)
		}
		return rows.Err()
	})
	return out, err
}

// ListSettlementsWithLines returns a tenant's newest statements with their lines, using two queries in one
// transaction however many statements there are.
func (s *Service) ListSettlementsWithLines(ctx context.Context, tenantID int64, limit int) ([]Settlement, error) {
	out := []Settlement{}
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlText("ListSettlements"), tenantID, clampLimit(limit))
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			r, err := scanSettlement(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, r.Settlement)
			ids = append(ids, r.id)
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(ids) == 0 {
			return err
		}
		index := make(map[int64]int, len(ids))
		for i, id := range ids {
			index[id] = i
		}
		lrows, err := tx.Query(ctx, sqlText("ListSettlementLinesByIDs"), tenantID, ids)
		if err != nil {
			return err
		}
		defer lrows.Close()
		for lrows.Next() {
			var sid int64
			var l SettlementLine
			if err := lrows.Scan(&sid, &l.Metal, &l.OrderCount, &l.QuantityMg, &l.AmountPaise); err != nil {
				return err
			}
			out[index[sid]].Lines = append(out[index[sid]].Lines, l)
		}
		return lrows.Err()
	})
	return out, err
}

// GetSettlement returns one statement with its lines.
func (s *Service) GetSettlement(ctx context.Context, tenantID int64, id string) (Settlement, error) {
	var out Settlement
	err := s.Store.inTenant(ctx, tenantID, func(tx pgx.Tx) error {
		r, err := scanSettlement(tx.QueryRow(ctx, sqlText("GetSettlement"), tenantID, id))
		if errors.Is(err, pgx.ErrNoRows) || isBadUUID(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = r.Settlement
		out.Lines, err = s.lines(ctx, tx, tenantID, r.id)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------- audit

func (s *Service) audit(ctx context.Context, tx pgx.Tx, actor, action string, tenantID *int64, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, sqlText("InsertAudit"), actor, action, tenantID, b)
	return err
}
