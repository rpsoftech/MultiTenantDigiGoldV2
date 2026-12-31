package webhooks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks/webhooksdb"
)

// Event types of the webhook catalogue. docs/webhooks.md describes the payloads.
const (
	// EventFailed is the notice that an event of the tenant used up its retries (events.FailedEventType). Only tenant
	// visible failures are sent, and only to the tenant they belong to.
	EventFailed = events.FailedEventType
	// EventTest is sent to one endpoint on request, to check the receiver. It cannot be subscribed to.
	EventTest = "webhook.test"
	// SendEventType is the internal event that carries one delivery to the worker. It is never sent to a tenant.
	SendEventType = "webhook.send"
)

// CatalogueEntry describes one type a tenant can receive.
type CatalogueEntry struct {
	Type         string
	Description  string
	Subscribable bool
}

// Catalogue lists the types a tenant can receive.
var Catalogue = []CatalogueEntry{
	{EventFailed, "An event of the tenant (payment, SIP, KYC, notification) used up its retries and is locked.", true},
	{EventFraudRaised, "A fraud check raised a flag: velocity, duplicate account or an unusual withdrawal request. May hold the request.", true},
	{EventFraudResolved, "The owner resolved a fraud flag (dismissed or confirmed).", true},
	{EventPurchaseCompleted, "An online purchase was paid and credited.", true},
	{EventPurchaseRefunded, "A captured online payment was refunded.", true},
	{EventCounterCreditCompleted, "A counter credit was confirmed and credited.", true},
	{EventSIPExecuted, "A SIP instalment was debited and credited.", true},
	{EventSIPFailed, "A due SIP instalment did not execute and will not be tried again.", true},
	{EventWithdrawalCompleted, "Metal was withdrawn at the counter.", true},
	{EventKYCVerified, "A customer passed KYC.", true},
	{EventTest, "A sample sent by the owner to check an endpoint.", false},
}

var (
	// ErrNotFound is an endpoint or delivery that does not exist for this tenant.
	ErrNotFound = errors.New("webhooks: not found")
	// ErrBadInput is a field that is not acceptable; the message says which and never repeats a secret.
	ErrBadInput = errors.New("webhooks: bad input")
	// ErrNotResendable is a delivery that is still being tried, or whose endpoint is not active.
	ErrNotResendable = errors.New("webhooks: delivery cannot be re-sent now")
	// ErrNoKeys is returned when the platform has no master key: endpoints cannot be created without one.
	ErrNoKeys = errors.New("webhooks: signing secrets cannot be stored, no master key is configured")
)

const maxEndpoints = 20

// Publisher announces saved events after their transaction committed. events.Bus is one.
type Publisher interface {
	Publish(ctx context.Context, refs ...events.Ref) error
}

// TenantLookup finds a tenant by its internal id. tenancy.PGStore is one.
type TenantLookup interface {
	ByID(ctx context.Context, id int64) (tenancy.Tenant, error)
}

// Service owns the endpoints, their secrets and the delivery log, and sends deliveries.
type Service struct {
	Pool    *db.Pool
	Keys    *secretbox.Keyring
	Tenants TenantLookup
	// Bus publishes the delivery events after commit. A failure is logged: the recovery job republishes them.
	Bus Publisher
	// Client sends the requests. Nil means NewClient(10s): public addresses only, no redirects.
	Client *http.Client
	// CheckURL validates an endpoint address. Nil means CheckURL. Tests relax it for local receivers.
	CheckURL func(string) error
	// SendPolicy is the retry policy of a delivery. The zero value means 8 tries, 30 s doubling up to 1 h.
	SendPolicy events.Policy
	Log        *slog.Logger
	Now        func() time.Time
}

// Actor is who changes an endpoint, for the audit row.
type Actor struct {
	StaffID int64
	IP      string
	// APIKey is the uuid of the key that made the call, when it is not a staff member.
	APIKey string
}

func (a Actor) entry(action, entity string, entityID int64, detail map[string]any) audit.Entry {
	e := audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP, Action: action, Entity: entity, EntityID: entityID, Detail: detail}
	if a.APIKey != "" {
		e.ActorType = "api_key"
		detail["api_key"] = a.APIKey
	}
	return e
}

// Endpoint is the public view of an endpoint: never the secret.
type Endpoint struct {
	UUID          string
	URL           string
	Description   string
	EventTypes    []string
	Status        string // active, disabled
	SecretHint    string // masked end of the secret
	SecretVersion int32
	RotatedAt     time.Time
	CreatedAt     time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) checkURL(u string) error {
	if s.CheckURL != nil {
		return s.CheckURL(u)
	}
	return CheckURL(u)
}

func (s *Service) publish(ctx context.Context, refs ...events.Ref) {
	if s.Bus == nil || len(refs) == 0 {
		return
	}
	// A failure is logged by the bus and costs nothing: the events are committed and the recovery job republishes them.
	_ = s.Bus.Publish(ctx, refs...)
}

func aad(tenantID int64, endpointUUID string) []byte {
	return []byte(fmt.Sprintf("webhook_endpoint|%d|%s", tenantID, endpointUUID))
}

func newSecret() (Secret, string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("webhooks: random: %w", err)
	}
	v := "whsec_" + hex.EncodeToString(b)
	return Secret(v), "****" + v[len(v)-4:], nil
}

func toEndpoint(uuid, url, desc string, types []string, status, hint string, version int32, rotated, created time.Time) Endpoint {
	return Endpoint{UUID: uuid, URL: url, Description: desc, EventTypes: types, Status: status, SecretHint: hint,
		SecretVersion: version, RotatedAt: rotated, CreatedAt: created}
}

func subscribable(types []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range types {
		ok := false
		for _, c := range Catalogue {
			ok = ok || (c.Type == t && c.Subscribable)
		}
		if !ok {
			return nil, fmt.Errorf("%w: unknown event type %q", ErrBadInput, t)
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

func cleanDescription(d string) (string, error) {
	d = strings.TrimSpace(d)
	if utf8.RuneCountInString(d) > 200 {
		return "", fmt.Errorf("%w: description is longer than 200 characters", ErrBadInput)
	}
	return d, nil
}

// CreateInput is a new endpoint. An empty EventTypes subscribes to every type that can be subscribed to.
type CreateInput struct {
	URL         string
	Description string
	EventTypes  []string
}

// Create registers an endpoint for the current tenant. The signing secret is in the return value and nowhere else:
// it is stored sealed, never logged, audited or returned again.
func (s *Service) Create(ctx context.Context, a Actor, in CreateInput) (Endpoint, Secret, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Endpoint{}, "", err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Endpoint{}, "", db.ErrNoTenant
	}
	if s.Keys == nil {
		return Endpoint{}, "", ErrNoKeys
	}
	if err := s.checkURL(in.URL); err != nil {
		return Endpoint{}, "", fmt.Errorf("%w: url %s", ErrBadInput, err)
	}
	desc, err := cleanDescription(in.Description)
	if err != nil {
		return Endpoint{}, "", err
	}
	types, err := subscribable(in.EventTypes)
	if err != nil {
		return Endpoint{}, "", err
	}
	secret, hint, err := newSecret()
	if err != nil {
		return Endpoint{}, "", err
	}
	id := uuid.Must(uuid.NewV7()).String()
	sealed, err := s.Keys.Seal([]byte(secret.Reveal()), aad(tenantID, id))
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("webhooks: seal: %w", err)
	}
	var createdBy *int64
	if a.StaffID > 0 {
		createdBy = &a.StaffID
	}
	now := s.now()
	var out Endpoint
	err = s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := webhooksdb.New(tx)
		list, err := q.ListEndpoints(ctx, tenantID)
		if err != nil {
			return err
		}
		if len(list) >= maxEndpoints {
			return fmt.Errorf("%w: at most %d endpoints", ErrBadInput, maxEndpoints)
		}
		r, err := q.InsertEndpoint(ctx, webhooksdb.InsertEndpointParams{Uuid: id, TenantID: tenantID, Url: in.URL, Description: desc,
			EventTypes: types, KeyID: &sealed.KeyID, WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext,
			SigningHint: hint, Now: now, CreatedBy: createdBy})
		if err != nil {
			return err
		}
		out = toEndpoint(r.Uuid, r.Url, r.Description, r.EventTypes, r.Status, r.SigningHint, r.SigningVersion, r.RotatedAt, r.CreatedAt)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "webhook_endpoint.create", Entity: "webhook_endpoint", EntityID: r.ID,
			Detail: map[string]any{"url": in.URL, "event_types": types, "key_id": sealed.KeyID}})
	})
	if errors.Is(err, ErrBadInput) {
		return Endpoint{}, "", err
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("webhooks: create: %w", err)
	}
	return out, secret, nil
}

// List returns the endpoints of the current tenant, newest first.
func (s *Service) List(ctx context.Context) ([]Endpoint, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := []Endpoint{}
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := webhooksdb.New(tx).ListEndpoints(ctx, tenantID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, toEndpoint(r.Uuid, r.Url, r.Description, r.EventTypes, r.Status, r.SigningHint, r.SigningVersion, r.RotatedAt, r.CreatedAt))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("webhooks: list: %w", err)
	}
	return out, nil
}

// UpdateInput holds the fields to change. A nil field stays as it is.
type UpdateInput struct {
	URL         *string
	Description *string
	EventTypes  *[]string
	// Status is "active" or "disabled".
	Status *string
}

// Update changes an endpoint of the current tenant. The secret is not touched: use RotateSecret.
func (s *Service) Update(ctx context.Context, a Actor, endpointUUID string, in UpdateInput) (Endpoint, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Endpoint{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Endpoint{}, db.ErrNoTenant
	}
	p := webhooksdb.UpdateEndpointParams{TenantID: tenantID, Uuid: endpointUUID, Now: s.now()}
	if in.URL != nil {
		if err := s.checkURL(*in.URL); err != nil {
			return Endpoint{}, fmt.Errorf("%w: url %s", ErrBadInput, err)
		}
		p.Url = in.URL
	}
	if in.Description != nil {
		d, err := cleanDescription(*in.Description)
		if err != nil {
			return Endpoint{}, err
		}
		p.Description = &d
	}
	if in.EventTypes != nil {
		types, err := subscribable(*in.EventTypes)
		if err != nil {
			return Endpoint{}, err
		}
		p.EventTypes = types
	}
	if in.Status != nil {
		if *in.Status != "active" && *in.Status != "disabled" {
			return Endpoint{}, fmt.Errorf("%w: status must be active or disabled", ErrBadInput)
		}
		p.Status = in.Status
	}
	var out Endpoint
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := webhooksdb.New(tx).UpdateEndpoint(ctx, p)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = toEndpoint(r.Uuid, r.Url, r.Description, r.EventTypes, r.Status, r.SigningHint, r.SigningVersion, r.RotatedAt, r.CreatedAt)
		return audit.Append(ctx, tx, tenantID, p.Now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "webhook_endpoint.update", Entity: "webhook_endpoint", EntityID: r.ID,
			Detail: map[string]any{"url": r.Url, "event_types": r.EventTypes, "status": r.Status}})
	})
	if errors.Is(err, ErrNotFound) {
		return Endpoint{}, err
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("webhooks: update: %w", err)
	}
	return out, nil
}

// RotateSecret replaces the signing secret of an endpoint and returns the new one once. The old secret stops being
// used at once: the next delivery, retries included, is signed with the new one.
func (s *Service) RotateSecret(ctx context.Context, a Actor, endpointUUID string) (Endpoint, Secret, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Endpoint{}, "", err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Endpoint{}, "", db.ErrNoTenant
	}
	if s.Keys == nil {
		return Endpoint{}, "", ErrNoKeys
	}
	secret, hint, err := newSecret()
	if err != nil {
		return Endpoint{}, "", err
	}
	sealed, err := s.Keys.Seal([]byte(secret.Reveal()), aad(tenantID, endpointUUID))
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("webhooks: seal: %w", err)
	}
	now := s.now()
	var out Endpoint
	err = s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := webhooksdb.New(tx).RotateEndpointSecret(ctx, webhooksdb.RotateEndpointSecretParams{
			TenantID: tenantID, Uuid: endpointUUID, KeyID: &sealed.KeyID, WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext,
			SigningHint: hint, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = toEndpoint(r.Uuid, r.Url, r.Description, r.EventTypes, r.Status, r.SigningHint, r.SigningVersion, r.RotatedAt, r.CreatedAt)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "webhook_endpoint.rotate_secret", Entity: "webhook_endpoint", EntityID: r.ID,
			Detail: map[string]any{"secret_version": r.SigningVersion, "key_id": sealed.KeyID}})
	})
	if errors.Is(err, ErrNotFound) {
		return Endpoint{}, "", err
	}
	if err != nil {
		return Endpoint{}, "", fmt.Errorf("webhooks: rotate: %w", err)
	}
	return out, secret, nil
}

// Delete removes an endpoint of the current tenant: the sealed secret is wiped, deliveries still waiting for it fail,
// and the delivery log is kept.
func (s *Service) Delete(ctx context.Context, a Actor, endpointUUID string) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	now := s.now()
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := webhooksdb.New(tx).DeleteEndpoint(ctx, webhooksdb.DeleteEndpointParams{TenantID: tenantID, Uuid: endpointUUID, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "webhook_endpoint.delete", Entity: "webhook_endpoint", EntityID: r.ID, Detail: map[string]any{"url": r.Url}})
	})
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("webhooks: delete: %w", err)
	}
	return nil
}

// Test queues a sample delivery (webhook.test) to one endpoint, whatever it is subscribed to. It returns the
// delivery's uuid.
func (s *Service) Test(ctx context.Context, a Actor, endpointUUID string) (string, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return "", err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	var (
		ref    *events.Ref
		result string
	)
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ep, err := webhooksdb.New(tx).GetEndpoint(ctx, webhooksdb.GetEndpointParams{TenantID: tenantID, Uuid: endpointUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if ep.Status != "active" {
			return fmt.Errorf("%w: the endpoint is disabled", ErrBadInput)
		}
		payload := []byte(`{"message":"This is a test delivery."}`)
		result, ref, err = s.enqueue(ctx, tx, tenantID, ep.ID, uuid.Must(uuid.NewV7()).String(), EventTest, payload)
		if err != nil {
			return err
		}
		return audit.Append(ctx, tx, tenantID, s.now(), a.entry("webhook_endpoint.test", "webhook_endpoint", ep.ID,
			map[string]any{"delivery": result}))
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrBadInput) {
			return "", err
		}
		return "", fmt.Errorf("webhooks: test: %w", err)
	}
	if ref != nil {
		s.publish(ctx, *ref)
	}
	return result, nil
}

// enqueue writes one delivery and the event that carries it, in the caller's transaction. It returns the delivery
// uuid and the event to publish after the commit. A pair (endpoint, source event) that already has a delivery
// returns ("", nil, nil): the work is already queued, which is what makes the callers idempotent.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, tenantID, endpointID int64, eventUUID, eventType string, payload []byte) (string, *events.Ref, error) {
	id, err := webhooksdb.New(tx).InsertDelivery(ctx, webhooksdb.InsertDeliveryParams{
		TenantID: tenantID, EndpointID: endpointID, EventUuid: eventUUID, EventType: eventType, Payload: payload, Now: s.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	ref, err := events.SaveV(ctx, tx, tenantID, SendEventType, 1, map[string]string{"delivery_id": id})
	if err != nil {
		return "", nil, err
	}
	return id, &ref, nil
}

// Delivery is one row of the delivery log.
type Delivery struct {
	UUID           string
	EndpointUUID   string
	EventUUID      string
	EventType      string
	Status         string // pending, delivered, failed
	Attempts       int32
	Resends        int32
	LastStatusCode *int32
	LastError      string
	CreatedAt      time.Time
	LastAttemptAt  *time.Time
	DeliveredAt    *time.Time
}

// Attempt is one try of a delivery.
type Attempt struct {
	No         int32
	StartedAt  time.Time
	DurationMS int32
	StatusCode *int32
	Error      string
}

// DeliveryFilter narrows ListDeliveries.
type DeliveryFilter struct {
	EndpointUUID string
	Status       string
	Limit        int
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ListDeliveries returns the delivery log of the current tenant, newest first (100 by default, 500 at most).
func (s *Service) ListDeliveries(ctx context.Context, f DeliveryFilter) ([]Delivery, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	f.Limit = min(f.Limit, 500)
	p := webhooksdb.ListDeliveriesParams{TenantID: tenantID, MaxRows: int32(f.Limit)}
	if f.EndpointUUID != "" {
		p.EndpointUuid = &f.EndpointUUID
	}
	if f.Status != "" {
		if f.Status != "pending" && f.Status != "delivered" && f.Status != "failed" {
			return nil, fmt.Errorf("%w: unknown status", ErrBadInput)
		}
		p.Status = &f.Status
	}
	out := []Delivery{}
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := webhooksdb.New(tx).ListDeliveries(ctx, p)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, Delivery{UUID: r.Uuid, EndpointUUID: r.EndpointUuid, EventUUID: r.EventUuid, EventType: r.EventType,
				Status: r.Status, Attempts: r.Attempts, Resends: r.ResendCount, LastStatusCode: r.LastStatusCode,
				LastError: str(r.LastError), CreatedAt: r.CreatedAt, LastAttemptAt: r.LastAttemptAt, DeliveredAt: r.DeliveredAt})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("webhooks: list deliveries: %w", err)
	}
	return out, nil
}

// GetDelivery returns one delivery with its tries (newest first).
func (s *Service) GetDelivery(ctx context.Context, deliveryUUID string) (Delivery, []Attempt, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Delivery{}, nil, db.ErrNoTenant
	}
	var (
		d        Delivery
		attempts []Attempt
	)
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := webhooksdb.New(tx)
		r, err := q.GetDeliveryByUUID(ctx, webhooksdb.GetDeliveryByUUIDParams{TenantID: tenantID, Uuid: deliveryUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d = Delivery{UUID: r.Uuid, EndpointUUID: r.EndpointUuid, EventUUID: r.EventUuid, EventType: r.EventType, Status: r.Status,
			Attempts: r.Attempts, Resends: r.ResendCount, LastStatusCode: r.LastStatusCode, LastError: str(r.LastError),
			CreatedAt: r.CreatedAt, LastAttemptAt: r.LastAttemptAt, DeliveredAt: r.DeliveredAt}
		rows, err := q.ListDeliveryAttempts(ctx, webhooksdb.ListDeliveryAttemptsParams{TenantID: tenantID, Uuid: deliveryUUID})
		if err != nil {
			return err
		}
		for _, a := range rows {
			attempts = append(attempts, Attempt{No: a.AttemptNo, StartedAt: a.StartedAt, DurationMS: a.DurationMs, StatusCode: a.StatusCode, Error: str(a.Error)})
		}
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return Delivery{}, nil, err
	}
	if err != nil {
		return Delivery{}, nil, fmt.Errorf("webhooks: get delivery: %w", err)
	}
	return d, attempts, nil
}

// Resend puts a delivered or failed delivery back to work for a fresh set of tries. The event id stays the same, so a
// receiver that already handled it can drop the repeat. ErrNotResendable for one that is still being tried or whose
// endpoint is not active.
func (s *Service) Resend(ctx context.Context, a Actor, deliveryUUID string) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	var ref events.Ref
	now := s.now()
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := webhooksdb.New(tx)
		if _, err := q.GetDeliveryByUUID(ctx, webhooksdb.GetDeliveryByUUIDParams{TenantID: tenantID, Uuid: deliveryUUID}); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		d, err := q.ResendDelivery(ctx, webhooksdb.ResendDeliveryParams{TenantID: tenantID, Uuid: deliveryUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotResendable
		}
		if err != nil {
			return err
		}
		ref, err = events.SaveV(ctx, tx, tenantID, SendEventType, 1, map[string]string{"delivery_id": d.Uuid})
		if err != nil {
			return err
		}
		return audit.Append(ctx, tx, tenantID, now, a.entry("webhook_delivery.resend", "webhook_delivery", d.ID, map[string]any{"delivery": d.Uuid}))
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotResendable) {
		return err
	}
	if err != nil {
		return fmt.Errorf("webhooks: resend: %w", err)
	}
	s.publish(ctx, ref)
	return nil
}
