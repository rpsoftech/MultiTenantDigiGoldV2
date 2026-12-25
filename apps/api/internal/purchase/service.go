// Package purchase is the online purchase flow: a customer buys gold or silver and pays through the tenant's own
// payment gateway account. The server locks the price, opens a gateway order for exactly that amount, and credits the
// metal through the ledger once, when the gateway says the money is captured.
//
// Rules this package keeps:
//   - Prices come from the server (pricing.CreateQuote). The client's displayed rate is only checked against the
//     server's rate (the slippage limit); it never sets a price or a quantity.
//   - The locked quantity never changes. What the customer pays at the gateway decides nothing but whether the
//     payment matches the order.
//   - A tenant with no payment configuration cannot take online payments. There is no platform account to fall back to.
//   - A gateway is never called inside a database transaction.
//   - A captured payment is credited at most once, however often the webhook repeats and whether the webhook or the
//     customer's confirmation comes first: both run settle, which holds the order's row lock, looks the payment up
//     by the gateway's payment id, and posts to the ledger under a key built from that id.
//   - A captured payment that can never be credited is refunded in full (see Reason* below).
package purchase

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"math/bits"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/purchasedb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

//go:embed queries/*.sql
var queryFS embed.FS

// Purchase states a client sees. They are derived from the order and its payments.
const (
	StateAwaitingPayment = "awaiting_payment"
	StatePaid            = "paid"
	StateExpired         = "expired" // the price lock ran out and no money was captured
	StateRefundPending   = "refund_pending"
	StateRefunded        = "refunded"
	StateRefundFailed    = "refund_failed" // the gateway did not take the refund: staff must act
)

// Why a captured payment is refunded instead of credited. These words are stored, audited and shown to the customer.
const (
	// ReasonAmountMismatch: the gateway captured another amount than the order's. The server never credits metal for
	// an amount it did not price.
	ReasonAmountMismatch = "amount_mismatch"
	// ReasonCurrency: the gateway captured money in a currency other than INR. Paise would be read as another unit.
	ReasonCurrency = "currency_mismatch"
	// ReasonLockExpired: the customer paid after the price lock ran out. Crediting at the old rate would make the
	// tenant carry a rate risk it never agreed to, so the money goes back. The time compared is the gateway's own
	// time of the payment, so a payment made inside the lock but reported late (a slow webhook) is still credited.
	ReasonLockExpired = "price lock expired"
	// ReasonDuplicate: a second payment was captured for an order that is already paid.
	ReasonDuplicate = "duplicate payment"
)

// Errors returned by the service.
var (
	ErrNotFound        = errors.New("purchase: not found")
	ErrBadRequest      = errors.New("purchase: invalid request")
	ErrKeyConflict     = errors.New("purchase: idempotency key was used for a different request")
	ErrNotConfigured   = errors.New("purchase: this shop has not set up online payments")
	ErrProvider        = errors.New("purchase: the payment provider is not supported")
	ErrPriceMoved      = errors.New("purchase: the price moved; refresh and try again")
	ErrLockExpired     = errors.New("purchase: the price lock expired; start again")
	ErrGateway         = errors.New("purchase: the payment gateway is not answering; try again")
	ErrBadProof        = errors.New("purchase: the payment proof does not match")
	ErrWebhookRejected = errors.New("purchase: webhook rejected")
	// ErrUnknownOrder is a verified payment for an order this tenant has no purchase for.
	ErrUnknownOrder = errors.New("purchase: unknown order")
	// ErrPaymentMismatch is a payment id already recorded under another order.
	ErrPaymentMismatch = errors.New("purchase: payment belongs to another order")
	ErrForbidden       = auth.ErrForbidden
)

// Quoter locks prices. *pricing.Service implements it.
type Quoter interface {
	CreateQuote(ctx context.Context, req pricing.QuoteRequest) (pricing.Quote, error)
}

// Credentials resolves a tenant's provider credentials. *tenantconfig.Service implements it.
type Credentials interface {
	Resolve(ctx context.Context, kind tenantconfig.Kind) (tenantconfig.Resolved, error)
}

// Defaults.
const (
	// DefaultMaxSlippageBps is how far (in basis points) the customer's displayed rate may be from the server's.
	DefaultMaxSlippageBps int64 = 50
	// DefaultGatewayTimeout caps one gateway call.
	DefaultGatewayTimeout = 10 * time.Second
)

// Service runs online purchases. Every method needs the tenant in its context (db.WithTenantID).
type Service struct {
	DB       *db.Pool
	Quotes   Quoter
	Creds    Credentials
	Gateways *gateway.Registry
	// Notify queues customer messages for the event consumer.
	Notify *notifydelivery.Notifier
	Log    *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// MaxSlippageBps is the slippage limit. Zero means DefaultMaxSlippageBps.
	MaxSlippageBps int64
	// GatewayTimeout caps one gateway call. Zero means DefaultGatewayTimeout.
	GatewayTimeout time.Duration
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, quotes Quoter, creds Credentials, gws *gateway.Registry, notifier *notifydelivery.Notifier, log *slog.Logger) (*Service, error) {
	if pool == nil || quotes == nil || creds == nil || gws == nil || notifier == nil || log == nil {
		return nil, errors.New("purchase: pool, quoter, credentials, gateways, notifier and logger are required")
	}
	return &Service{DB: pool, Quotes: quotes, Creds: creds, Gateways: gws, Notify: notifier, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) slippage() int64 {
	if s.MaxSlippageBps > 0 {
		return s.MaxSlippageBps
	}
	return DefaultMaxSlippageBps
}

func (s *Service) gwCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	t := s.GatewayTimeout
	if t <= 0 {
		t = DefaultGatewayTimeout
	}
	return context.WithTimeout(ctx, t)
}

// CreateInput is what the customer supplies. Give exactly one of AmountPaise and QuantityMg.
type CreateInput struct {
	Metal       string
	AmountPaise int64
	QuantityMg  int64
	// DisplayedRatePaiseG is the final rate per gram the customer saw. It is required and only checked.
	DisplayedRatePaiseG int64
	Key                 string
}

func (in CreateInput) validate() error {
	switch {
	case in.Key == "":
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	case in.Metal != "gold" && in.Metal != "silver":
		return fmt.Errorf("%w: metal", ErrBadRequest)
	case (in.AmountPaise > 0) == (in.QuantityMg > 0) || in.AmountPaise < 0 || in.QuantityMg < 0:
		return fmt.Errorf("%w: give exactly one of amount_paise and quantity_mg", ErrBadRequest)
	case in.DisplayedRatePaiseG <= 0:
		return fmt.Errorf("%w: displayed_rate_paise_g", ErrBadRequest)
	}
	return nil
}

// PaymentInfo is one gateway payment of a purchase as the API shows it.
type PaymentInfo struct {
	UUID        string
	Status      string
	AmountPaise int64
	Reason      string
	// ProviderPaymentID is filled for staff only.
	ProviderPaymentID string
}

// Purchase is an online purchase as the API shows it.
type Purchase struct {
	UUID            string
	State           string
	Metal           string
	PriceMode       string
	AmountPaise     int64
	QuantityMg      int64
	RatePaiseG      int64
	LockExpiresAt   time.Time
	CreatedAt       time.Time
	Provider        string
	OrderID         string // the gateway order the checkout pays
	CheckoutKey     string // the public key the checkout needs
	TransactionUUID string
	PaidAt          *time.Time
	Payments        []PaymentInfo
	// Replayed is true when an earlier call with the same idempotency key already did the work.
	Replayed bool
}

func (s *Service) view(p purchasedb.Purchase, pays []purchasedb.PurchasePayment) Purchase {
	out := Purchase{
		UUID: p.Uuid, Metal: string(p.Metal), PriceMode: string(p.PriceMode), AmountPaise: p.AmountPaise, QuantityMg: p.QuantityMg,
		RatePaiseG: p.RatePaiseG, LockExpiresAt: p.LockExpiresAt, CreatedAt: p.CreatedAt, Provider: p.Provider,
		PaidAt: p.PaidAt, Payments: []PaymentInfo{},
	}
	if p.ProviderOrderID != nil {
		out.OrderID = *p.ProviderOrderID
	}
	if p.CheckoutKey != nil {
		out.CheckoutKey = *p.CheckoutKey
	}
	if p.TransactionUuid != nil {
		out.TransactionUUID = *p.TransactionUuid
	}
	var pending, refunded, failedRefund bool
	for _, x := range pays {
		info := PaymentInfo{UUID: x.Uuid, Status: x.Status, AmountPaise: x.AmountPaise}
		if x.SettleReason != nil {
			info.Reason = *x.SettleReason
		}
		out.Payments = append(out.Payments, info)
		switch x.Status {
		case "refund_due":
			pending = true
		case "refunded":
			refunded = true
		case "refund_failed":
			failedRefund = true
		}
	}
	switch {
	case p.Status == "paid":
		out.State = StatePaid
	case failedRefund:
		out.State = StateRefundFailed
	case pending:
		out.State = StateRefundPending
	case refunded:
		out.State = StateRefunded
	case !s.now().Before(p.LockExpiresAt):
		out.State = StateExpired
	default:
		out.State = StateAwaitingPayment
	}
	return out
}

// gatewayFor resolves the tenant's payment configuration and the adapter for its provider. A tenant with no
// configuration gets ErrNotConfigured and never another account.
func (s *Service) gatewayFor(ctx context.Context) (gateway.Gateway, gateway.Creds, error) {
	r, err := s.Creds.Resolve(ctx, tenantconfig.KindPayment)
	if errors.Is(err, tenantconfig.ErrNotConfigured) {
		return nil, nil, ErrNotConfigured
	}
	if err != nil {
		return nil, nil, fmt.Errorf("purchase: resolve credentials: %w", err)
	}
	gw, ok := s.Gateways.Get(r.Provider)
	if !ok {
		return nil, nil, ErrProvider
	}
	return gw, gateway.Creds(r.Creds), nil
}

func toPurchaseErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Create opens a purchase: it prices the order on the server, locks the price, records the purchase and opens the
// gateway order for exactly the locked amount. Calling it again with the same idempotency key and the same input
// returns the first purchase; if the first call died before the gateway order existed, the order is opened now.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateInput, ip string) (Purchase, error) {
	if err := in.validate(); err != nil {
		return Purchase{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Purchase{}, db.ErrNoTenant
	}
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return Purchase{}, ErrForbidden
	}
	if prev, found, err := s.byKey(ctx, tenantID, in.Key); err != nil {
		return Purchase{}, err
	} else if found {
		return s.replay(ctx, prev, p, in)
	}

	// No configuration, no purchase: refuse before a price is locked.
	gw, creds, err := s.gatewayFor(ctx)
	if err != nil {
		return Purchase{}, err
	}
	q, err := s.Quotes.CreateQuote(ctx, pricing.QuoteRequest{
		CustomerUUID: p.SubjectUUID, Metal: pricing.Metal(in.Metal), AmountPaise: in.AmountPaise, QuantityMg: in.QuantityMg})
	if err != nil {
		return Purchase{}, err
	}
	if movedTooFar(in.DisplayedRatePaiseG, q.Breakdown.FinalRatePaiseG, s.slippage()) {
		return Purchase{}, ErrPriceMoved
	}

	now := s.now()
	var created purchasedb.Purchase
	var madeNew bool
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		quoteID, err := qs.GetQuoteID(ctx, purchasedb.GetQuoteIDParams{Uuid: q.UUID, CustomerID: p.CustomerID})
		if err != nil {
			return fmt.Errorf("purchase: load quote: %w", err)
		}
		row, err := qs.InsertPurchase(ctx, purchasedb.InsertPurchaseParams{
			TenantID: tenantID, CustomerID: p.CustomerID, Metal: in.Metal, PriceMode: string(q.Breakdown.Mode), QuoteID: quoteID,
			AmountPaise: q.AmountPaise, QuantityMg: q.QuantityMg, RequestAmountPaise: positive(in.AmountPaise), RequestQuantityMg: positive(in.QuantityMg),
			RatePaiseG: q.Breakdown.FinalRatePaiseG, LockExpiresAt: q.ExpiresAt,
			Provider: gw.Name(), IdempotencyKey: in.Key, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // lost a race with the same key: reloaded below
		}
		if err != nil {
			return fmt.Errorf("purchase: insert: %w", err)
		}
		created, madeNew = row, true
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: "purchase_created", Entity: "purchase", EntityID: row.ID, IP: ip,
			Detail: map[string]any{"metal": in.Metal, "amount_paise": q.AmountPaise, "quantity_mg": q.QuantityMg,
				"rate_paise_g": q.Breakdown.FinalRatePaiseG, "price_mode": string(q.Breakdown.Mode), "provider": gw.Name()}})
	})
	if err != nil {
		return Purchase{}, err
	}
	if !madeNew {
		prev, found, err := s.byKey(ctx, tenantID, in.Key)
		if err != nil {
			return Purchase{}, err
		}
		if !found {
			return Purchase{}, errors.New("purchase: purchase not stored")
		}
		return s.replay(ctx, prev, p, in)
	}
	return s.openOrder(ctx, created, gw, creds)
}

// openOrder creates the gateway order of a stored purchase (outside any transaction) and records its id. A second
// writer that raced loses on the "first order id sticks" rule and the stored order is returned.
func (s *Service) openOrder(ctx context.Context, row purchasedb.Purchase, gw gateway.Gateway, creds gateway.Creds) (Purchase, error) {
	gctx, cancel := s.gwCtx(ctx)
	defer cancel()
	order, err := gw.CreateOrder(gctx, creds, gateway.OrderRequest{AmountPaise: row.AmountPaise, Receipt: row.Uuid})
	if err != nil {
		s.Log.WarnContext(ctx, "gateway order failed", "purchase", row.Uuid, "provider", gw.Name(), "error", err)
		return Purchase{}, ErrGateway
	}
	tenantID, _ := db.TenantID(ctx)
	var out Purchase
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		if _, err := qs.SetPurchaseOrder(ctx, purchasedb.SetPurchaseOrderParams{
			TenantID: tenantID, ID: row.ID, ProviderOrderID: &order.ID, CheckoutKey: &order.PublicKey, Now: s.now()}); err != nil {
			return fmt.Errorf("purchase: save order: %w", err)
		}
		cur, err := qs.GetPurchaseByUUID(ctx, purchasedb.GetPurchaseByUUIDParams{TenantID: tenantID, Uuid: row.Uuid})
		if err != nil {
			return err
		}
		pays, err := qs.ListPaymentsForPurchase(ctx, purchasedb.ListPaymentsForPurchaseParams{TenantID: tenantID, PurchaseID: cur.ID})
		if err != nil {
			return err
		}
		out = s.view(cur, pays)
		return nil
	})
	return out, err
}

func (s *Service) byKey(ctx context.Context, tenantID int64, key string) (purchasedb.Purchase, bool, error) {
	var row purchasedb.Purchase
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		row, err = purchasedb.New(tx).GetPurchaseByKey(ctx, purchasedb.GetPurchaseByKeyParams{TenantID: tenantID, IdempotencyKey: key})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return purchasedb.Purchase{}, false, nil
	}
	if err != nil {
		return purchasedb.Purchase{}, false, fmt.Errorf("purchase: load by key: %w", err)
	}
	return row, true, nil
}

// replay answers a retry of Create. A key reused for another request, or another customer's key, is refused.
func (s *Service) replay(ctx context.Context, row purchasedb.Purchase, p auth.Principal, in CreateInput) (Purchase, error) {
	if row.CustomerID != p.CustomerID || string(row.Metal) != in.Metal ||
		!sameRequest(in.AmountPaise, row.RequestAmountPaise) || !sameRequest(in.QuantityMg, row.RequestQuantityMg) {
		return Purchase{}, ErrKeyConflict
	}
	if row.ProviderOrderID == nil && row.Status == "created" {
		// The first call died before the order existed. Finish it, if the price is still locked.
		if !s.now().Before(row.LockExpiresAt) {
			return Purchase{}, ErrLockExpired
		}
		gw, creds, err := s.gatewayFor(ctx)
		if err != nil {
			return Purchase{}, err
		}
		if gw.Name() != row.Provider {
			return Purchase{}, ErrProvider
		}
		out, err := s.openOrder(ctx, row, gw, creds)
		out.Replayed = true
		return out, err
	}
	out, err := s.load(ctx, row.Uuid)
	out.Replayed = true
	return out, err
}

func (s *Service) load(ctx context.Context, purchaseUUID string) (Purchase, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Purchase{}, db.ErrNoTenant
	}
	var out Purchase
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		row, err := qs.GetPurchaseByUUID(ctx, purchasedb.GetPurchaseByUUIDParams{TenantID: tenantID, Uuid: purchaseUUID})
		if err != nil {
			return err
		}
		pays, err := qs.ListPaymentsForPurchase(ctx, purchasedb.ListPaymentsForPurchaseParams{TenantID: tenantID, PurchaseID: row.ID})
		if err != nil {
			return err
		}
		out = s.view(row, pays)
		return nil
	})
	if err != nil {
		return Purchase{}, toPurchaseErr(err)
	}
	return out, nil
}

// Get returns one of the signed in customer's purchases. Another customer's purchase is "not found".
func (s *Service) Get(ctx context.Context, p auth.Principal, purchaseUUID string) (Purchase, error) {
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return Purchase{}, ErrForbidden
	}
	if !txhttp.ValidUUID(purchaseUUID) {
		return Purchase{}, ErrNotFound
	}
	if err := s.owns(ctx, p, purchaseUUID); err != nil {
		return Purchase{}, err
	}
	return s.load(ctx, purchaseUUID)
}

func (s *Service) owns(ctx context.Context, p auth.Principal, purchaseUUID string) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	var owner int64
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := purchasedb.New(tx).GetPurchaseByUUID(ctx, purchasedb.GetPurchaseByUUIDParams{TenantID: tenantID, Uuid: purchaseUUID})
		owner = row.CustomerID
		return err
	})
	if err != nil {
		return toPurchaseErr(err)
	}
	if owner != p.CustomerID {
		return ErrNotFound
	}
	return nil
}

// Proof is what the customer's checkout returns after paying.
type Proof struct {
	PaymentID string
	Signature string
}

// Confirm is the customer's side of a payment. It checks the checkout's proof, asks the gateway what the payment
// really is (outside any transaction), and settles it. It races the webhook on purpose and the two are safe together.
// A payment the gateway still calls pending changes nothing: the purchase is returned as it is.
func (s *Service) Confirm(ctx context.Context, p auth.Principal, purchaseUUID string, proof Proof, ip string) (Purchase, error) {
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return Purchase{}, ErrForbidden
	}
	if !txhttp.ValidUUID(purchaseUUID) || proof.PaymentID == "" || proof.Signature == "" {
		return Purchase{}, ErrBadRequest
	}
	if err := s.owns(ctx, p, purchaseUUID); err != nil {
		return Purchase{}, err
	}
	cur, err := s.load(ctx, purchaseUUID)
	if err != nil {
		return Purchase{}, err
	}
	if cur.OrderID == "" {
		return Purchase{}, ErrBadProof
	}
	gw, creds, err := s.gatewayFor(ctx)
	if err != nil {
		return Purchase{}, err
	}
	if gw.Name() != cur.Provider {
		return Purchase{}, ErrProvider
	}
	if err := gw.VerifyPayment(creds, gateway.PaymentProof{OrderID: cur.OrderID, PaymentID: proof.PaymentID, Signature: proof.Signature}); err != nil {
		return Purchase{}, ErrBadProof
	}
	gctx, cancel := s.gwCtx(ctx)
	pay, err := gw.FetchPayment(gctx, creds, proof.PaymentID)
	cancel()
	if err != nil {
		s.Log.WarnContext(ctx, "gateway payment lookup failed", "purchase", purchaseUUID, "provider", gw.Name(), "error", err)
		return Purchase{}, ErrGateway
	}
	if pay.OrderID != cur.OrderID {
		return Purchase{}, ErrBadProof
	}
	switch pay.State {
	case gateway.PaymentCaptured:
		if _, err := s.settle(ctx, gw.Name(), pay, ip, "confirm"); err != nil {
			return Purchase{}, err
		}
	case gateway.PaymentFailed:
		if err := s.recordFailed(ctx, gw.Name(), pay, ip); err != nil {
			return Purchase{}, err
		}
	}
	return s.load(ctx, purchaseUUID)
}

// Outcome is what settling a captured payment did.
type Outcome string

const (
	OutcomeCredited  Outcome = "credited"
	OutcomeRefundDue Outcome = "refund_due"
	// OutcomeReplayed: this payment was settled before and nothing was written now.
	OutcomeReplayed Outcome = "replayed"
)

// settle decides what a captured payment is worth and records it, in one transaction under the order's row lock.
// Credited: the ledger gets one entry under a key built from the gateway's payment id. Refund due: no metal, and an
// event asks the worker to return the money. A repeat of a settled payment writes nothing.
func (s *Service) settle(ctx context.Context, provider string, pay gateway.Payment, ip, via string) (Outcome, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	if pay.ID == "" || pay.OrderID == "" || pay.AmountPaise <= 0 {
		return "", fmt.Errorf("%w: incomplete payment", ErrBadRequest)
	}
	now := s.now()
	paidAt := pay.PaidAt
	if paidAt.IsZero() {
		paidAt = now
	}
	var (
		outcome Outcome
		refs    []events.Ref
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		pur, err := qs.GetPurchaseByOrderForUpdate(ctx, purchasedb.GetPurchaseByOrderForUpdateParams{
			TenantID: tenantID, Provider: provider, ProviderOrderID: &pay.OrderID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownOrder
		}
		if err != nil {
			return fmt.Errorf("purchase: lock order: %w", err)
		}
		prev, err := qs.GetPaymentByProviderID(ctx, purchasedb.GetPaymentByProviderIDParams{
			TenantID: tenantID, Provider: provider, ProviderPaymentID: pay.ID})
		hasPrev := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("purchase: load payment: %w", err)
		}
		if hasPrev && prev.PurchaseID != pur.ID {
			return ErrPaymentMismatch
		}
		if hasPrev && prev.Status != "failed" {
			outcome = OutcomeReplayed
			return nil
		}

		reason := ""
		switch {
		case pay.Currency != "INR":
			reason = ReasonCurrency
		case pay.AmountPaise != pur.AmountPaise:
			reason = ReasonAmountMismatch
		case pur.Status == "paid":
			reason = ReasonDuplicate
		case !paidAt.Before(pur.LockExpiresAt):
			reason = ReasonLockExpired
		}

		var row purchasedb.PurchasePayment
		var txnID *int64
		if reason == "" {
			posted, err := ledger.Post(ctx, tx, ledger.Posting{
				CustomerID: pur.CustomerID, Metal: string(pur.Metal), Type: ledger.TypeBuyOnline, PaymentMode: "online",
				QuoteID: pur.QuoteID, QuantityMg: pur.QuantityMg, ValuePaise: pur.AmountPaise, PaidPaise: pur.AmountPaise,
				RatePaiseG: pur.RatePaiseG, IP: ip, IdempotencyKey: ledgerKey(provider, pay.ID), Now: now,
				Note: fmt.Sprintf("Online purchase %s paid through %s", pur.Uuid, provider),
			})
			if err != nil {
				return err
			}
			txnID = &posted.TransactionID
			if err := qs.MarkPurchasePaid(ctx, purchasedb.MarkPurchasePaidParams{
				TenantID: tenantID, ID: pur.ID, TransactionID: &posted.TransactionID, TransactionUuid: posted.TransactionUUID, Now: &now}); err != nil {
				return fmt.Errorf("purchase: mark paid: %w", err)
			}
			if row, err = s.savePayment(ctx, qs, tenantID, pur.ID, prev, hasPrev, provider, pay, "credited", "", txnID, paidAt, now); err != nil {
				return err
			}
			ref, err := s.Notify.Enqueue(ctx, tx, tenantID, notifydelivery.Request{Kind: notify.KindPurchaseCompleted, Reference: posted.TransactionUUID})
			if err != nil {
				return err
			}
			refs = append(refs, ref)
			cust, err := qs.GetCustomerUUID(ctx, pur.CustomerID)
			if err != nil {
				return err
			}
			if ref, err = events.Save(ctx, tx, tenantID, EventCompleted, CompletedPayload{TransactionUUID: posted.TransactionUUID,
				PurchaseUUID: pur.Uuid, CustomerUUID: cust, Metal: string(pur.Metal), QuantityMg: pur.QuantityMg,
				AmountPaise: pur.AmountPaise, CompletedAt: now}); err != nil {
				return err
			}
			refs = append(refs, ref)
			outcome = OutcomeCredited
			return audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: "system", Action: "purchase_credited", Entity: "purchase", EntityID: pur.ID, IP: ip,
				Detail: map[string]any{"payment": row.Uuid, "provider": provider, "via": via, "transaction": posted.TransactionUUID,
					"quantity_mg": pur.QuantityMg, "amount_paise": pur.AmountPaise, "price_mode": string(pur.PriceMode)}})
		}

		if row, err = s.savePayment(ctx, qs, tenantID, pur.ID, prev, hasPrev, provider, pay, "refund_due", reason, nil, paidAt, now); err != nil {
			return err
		}
		ref, err := events.Save(ctx, tx, tenantID, EventRefundRequested, RefundRequested{PaymentUUID: row.Uuid, Reason: reason})
		if err != nil {
			return err
		}
		refs = append(refs, ref)
		outcome = OutcomeRefundDue
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: "purchase_refund_due", Entity: "purchase", EntityID: pur.ID, IP: ip,
			Detail: map[string]any{"payment": row.Uuid, "provider": provider, "via": via, "reason": reason,
				"captured_paise": pay.AmountPaise, "order_paise": pur.AmountPaise}})
	})
	if err != nil {
		return "", err
	}
	s.publish(ctx, refs)
	return outcome, nil
}

func ledgerKey(provider, paymentID string) string {
	return "online_purchase:" + provider + ":" + paymentID
}

// savePayment writes the payment row: a first sight inserts, a payment seen as failed before is settled in place.
func (s *Service) savePayment(ctx context.Context, qs *purchasedb.Queries, tenantID, purchaseID int64, prev purchasedb.PurchasePayment, hasPrev bool,
	provider string, pay gateway.Payment, status, reason string, txnID *int64, paidAt, now time.Time) (purchasedb.PurchasePayment, error) {
	var why *string
	if reason != "" {
		why = &reason
	}
	if hasPrev {
		row, err := qs.SettleFailedPayment(ctx, purchasedb.SettleFailedPaymentParams{
			TenantID: tenantID, ID: prev.ID, AmountPaise: pay.AmountPaise, Status: status, SettleReason: why, TransactionID: txnID,
			GatewayPaidAt: &paidAt, Now: now})
		if err != nil {
			return purchasedb.PurchasePayment{}, fmt.Errorf("purchase: settle payment: %w", err)
		}
		return row, nil
	}
	row, err := qs.InsertPayment(ctx, purchasedb.InsertPaymentParams{
		TenantID: tenantID, PurchaseID: purchaseID, Provider: provider, ProviderPaymentID: pay.ID, AmountPaise: pay.AmountPaise,
		Status: status, SettleReason: why, TransactionID: txnID, GatewayPaidAt: &paidAt, Now: now})
	if err != nil {
		return purchasedb.PurchasePayment{}, fmt.Errorf("purchase: insert payment: %w", err)
	}
	return row, nil
}

// recordFailed notes a failed attempt. It changes no balance and leaves the order open for another attempt. A
// payment that is already settled (a late "failed" after "captured") is left alone.
func (s *Service) recordFailed(ctx context.Context, provider string, pay gateway.Payment, ip string) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	if pay.ID == "" || pay.OrderID == "" {
		return fmt.Errorf("%w: incomplete payment", ErrBadRequest)
	}
	now := s.now()
	return s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		pur, err := qs.GetPurchaseByOrderForUpdate(ctx, purchasedb.GetPurchaseByOrderForUpdateParams{
			TenantID: tenantID, Provider: provider, ProviderOrderID: &pay.OrderID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownOrder
		}
		if err != nil {
			return fmt.Errorf("purchase: lock order: %w", err)
		}
		if _, err := qs.GetPaymentByProviderID(ctx, purchasedb.GetPaymentByProviderIDParams{
			TenantID: tenantID, Provider: provider, ProviderPaymentID: pay.ID}); err == nil {
			return nil // seen before, in whatever state: a failure never overrides it
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("purchase: load payment: %w", err)
		}
		reason := pay.FailureReason
		if len(reason) > 200 {
			reason = reason[:200]
		}
		row, err := qs.InsertPayment(ctx, purchasedb.InsertPaymentParams{
			TenantID: tenantID, PurchaseID: pur.ID, Provider: provider, ProviderPaymentID: pay.ID, AmountPaise: pay.AmountPaise,
			Status: "failed", SettleReason: nil, Now: now})
		if err != nil {
			return fmt.Errorf("purchase: insert payment: %w", err)
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: "purchase_payment_failed", Entity: "purchase", EntityID: pur.ID, IP: ip,
			Detail: map[string]any{"payment": row.Uuid, "provider": provider, "reason": reason}})
	})
}

func (s *Service) publish(ctx context.Context, refs []events.Ref) {
	if len(refs) > 0 {
		s.Notify.Publish(ctx, refs...)
	}
}

// movedTooFar reports whether the displayed rate differs from the server's by more than limit basis points. The
// displayed rate is untrusted, so the products are compared at 128 bits and cannot wrap.
func movedTooFar(displayed, server, limitBps int64) bool {
	if displayed < 0 || server <= 0 || limitBps < 0 {
		return true
	}
	diff := uint64(displayed) - uint64(server)
	if displayed < server {
		diff = uint64(server) - uint64(displayed)
	}
	// diff/server > limit/10000, in integers.
	lhsHi, lhsLo := bits.Mul64(diff, 10_000)
	rhsHi, rhsLo := bits.Mul64(uint64(limitBps), uint64(server))
	return lhsHi > rhsHi || (lhsHi == rhsHi && lhsLo > rhsLo)
}

// positive gives a pointer to v when it was asked for, else nil.
func positive(v int64) *int64 {
	if v > 0 {
		return &v
	}
	return nil
}

// sameRequest reports whether a retry asks for the same thing as the stored request: the same value in the same
// field, or nothing in a field the first call did not use.
func sameRequest(asked int64, stored *int64) bool {
	if asked <= 0 {
		return stored == nil
	}
	return stored != nil && *stored == asked
}
