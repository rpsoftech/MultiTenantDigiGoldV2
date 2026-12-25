package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks/webhooksdb"
)

// Codes kept in the delivery log in place of error text. They say what kind of failure it was and nothing else: an
// error message or a response body can quote anything.
const (
	errTimeout          = "timeout"
	errConnect          = "connect"
	errBlockedAddress   = "blocked_address"
	errBlockedURL       = "blocked_url"
	errEndpointInactive = "endpoint_inactive"
	errHTTPStatus       = "http_status"
	errNetwork          = "network"
	errRetriesExhausted = "retries_exhausted"
	errSecret           = "secret_unavailable"
)

// DefaultSendPolicy: 8 tries, 30 s doubling up to an hour (about three hours in all).
func defaultSendPolicy() events.Policy {
	return events.Policy{MaxAttempts: 8, Backoff: events.ExpBackoff(30*time.Second, time.Hour)}
}

// Register subscribes the two handlers to the consumer:
//
//   - event.failed: fans the notice out to the tenant's endpoints. It replaces the consumer's default handler, which
//     only logs the notice.
//   - webhook.send: sends one delivery. Its policy is the retry policy of deliveries.
//
// webhook.send is not tenant visible, so when a delivery is locked the platform gets the usual event.failed notice
// (tenant_visible false) and the tenant gets none: a failing webhook never produces a webhook about itself.
func (s *Service) Register(c *events.Consumer) {
	c.Handle(EventFailed, events.Handler{Run: s.fanOutFailed,
		Policy: events.Policy{MaxAttempts: 5, Backoff: events.ExpBackoff(2*time.Second, time.Minute)}})
	fraudPolicy := events.Policy{MaxAttempts: 5, Backoff: events.ExpBackoff(2*time.Second, time.Minute)}
	c.Handle(EventFraudRaised, events.Handler{Run: s.fanOutFraud(EventFraudRaised), Policy: fraudPolicy})
	c.Handle(EventFraudResolved, events.Handler{Run: s.fanOutFraud(EventFraudResolved), Policy: fraudPolicy})
	for eventType, contract := range businessContracts {
		c.Handle(eventType, events.Handler{Run: s.fanOutBusiness(eventType, contract), Policy: fraudPolicy})
	}
	pol := s.SendPolicy
	if pol.MaxAttempts <= 0 && pol.Backoff == nil {
		pol = defaultSendPolicy()
	}
	pol.TenantVisible = false
	c.Handle(SendEventType, events.Handler{Run: s.send, Failed: s.deadLetter, Policy: pol})
}

// fanOutFailed turns one event.failed notice into a delivery for every endpoint of the same tenant that takes it.
// Platform only failures and failures of the webhook machinery itself are dropped here. The delivery is unique per
// endpoint and notice, so running twice queues once.
func (s *Service) fanOutFailed(ctx context.Context, ev events.Event) error {
	var p events.FailedPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil || p.EventID == "" {
		return events.Permanent(errors.New("webhooks: event.failed payload is not readable"))
	}
	if !p.TenantVisible || strings.HasPrefix(p.EventType, "webhook.") {
		return nil
	}
	// The notice names the tenant by its public uuid. It must be the tenant the event belongs to, so a notice can
	// never be routed to another tenant's endpoints.
	t, err := s.Tenants.ByID(ctx, ev.TenantID)
	if err != nil {
		return fmt.Errorf("webhooks: tenant of the notice: %w", err)
	}
	if t.UUID != p.TenantID {
		return events.Permanent(errors.New("webhooks: event.failed names another tenant than the one it belongs to"))
	}
	// Only the fields of the contract go out, whatever the notice grows later.
	data, err := json.Marshal(events.FailedPayload{EventID: p.EventID, EventType: p.EventType, TenantID: p.TenantID, Reason: p.Reason,
		Attempts: p.Attempts, FirstFailedAt: p.FirstFailedAt, FailedAt: p.FailedAt, TenantVisible: true})
	if err != nil {
		return err
	}
	var refs []events.Ref
	err = s.Pool.WithTenantTx(db.WithTenantID(ctx, ev.TenantID), func(ctx context.Context, tx pgx.Tx) error {
		eps, err := webhooksdb.New(tx).ListActiveEndpointsForType(ctx, webhooksdb.ListActiveEndpointsForTypeParams{TenantID: ev.TenantID, EventType: EventFailed})
		if err != nil {
			return err
		}
		for _, id := range eps {
			_, ref, err := s.enqueue(ctx, tx, ev.TenantID, id, ev.UUID, EventFailed, data)
			if err != nil {
				return err
			}
			if ref != nil {
				refs = append(refs, *ref)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("webhooks: queue deliveries: %w", err)
	}
	s.publish(ctx, refs...)
	return nil
}

type sendJob struct {
	DeliveryID string `json:"delivery_id"`
}

// envelope is the body of a delivery.
type envelope struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	CreatedAt string          `json:"created_at"`
	TenantID  string          `json:"tenant_id"`
	Data      json.RawMessage `json:"data"`
}

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return defaultClient
}

var defaultClient = NewClient(10 * time.Second)

// send runs one try of one delivery. A try that gets no 2xx answer is returned as an error, so the event machinery
// retries it by the policy. A delivery that was already delivered (a repeat of the event) is a no-op.
func (s *Service) send(ctx context.Context, ev events.Event) error {
	var job sendJob
	if err := json.Unmarshal(ev.Payload, &job); err != nil || job.DeliveryID == "" {
		return events.Permanent(errors.New("webhooks: webhook.send payload is not readable"))
	}
	tenantID := ev.TenantID
	var row webhooksdb.GetDeliveryForSendRow
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		row, err = webhooksdb.New(tx).GetDeliveryForSend(ctx, webhooksdb.GetDeliveryForSendParams{TenantID: tenantID, Uuid: job.DeliveryID})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return events.Permanent(errors.New("webhooks: delivery does not exist"))
	}
	if err != nil {
		return fmt.Errorf("webhooks: load delivery: %w", err)
	}
	if row.Status != "pending" {
		return nil // already delivered or locked: a repeat of the event
	}
	if row.EndpointStatus != "active" {
		return s.finish(ctx, tenantID, job.DeliveryID, errEndpointInactive)
	}
	if err := s.checkURL(row.Url); err != nil {
		return s.finish(ctx, tenantID, job.DeliveryID, errBlockedURL)
	}
	secret, err := s.openSecret(ctx, tenantID, row)
	if err != nil {
		s.log().ErrorContext(ctx, "webhook signing secret cannot be opened", "tenant", tenantID, "endpoint", row.EndpointUuid, "error", errSecret)
		return s.finish(ctx, tenantID, job.DeliveryID, errSecret)
	}
	t, err := s.Tenants.ByID(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("webhooks: tenant: %w", err)
	}
	body, err := json.Marshal(envelope{ID: row.EventUuid, Type: row.EventType, CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339),
		TenantID: t.UUID, Data: row.Payload})
	if err != nil {
		return events.Permanent(err)
	}

	started := s.now()
	status, errCode := s.post(ctx, row.Url, secret, row.EventUuid, job.DeliveryID, row.EventType, started, body)
	ok := errCode == ""
	took := int32(min(s.now().Sub(started).Milliseconds(), 1<<30))

	var code *int32
	if status > 0 {
		c := int32(status)
		code = &c
	}
	var errPtr *string
	if !ok {
		errPtr = &errCode
	}
	err = s.Pool.WithTenantTx(context.WithoutCancel(ctx), func(ctx context.Context, tx pgx.Tx) error {
		q := webhooksdb.New(tx)
		// The try number comes from the row itself, counted in the same statement: another worker may have settled
		// a try since this one read the row.
		attemptNo, err := q.FinishAttempt(ctx, webhooksdb.FinishAttemptParams{TenantID: tenantID, ID: row.ID, Ok: ok,
			StatusCode: code, Error: errPtr, Now: &started})
		if err != nil {
			return err
		}
		return q.RecordAttempt(ctx, webhooksdb.RecordAttemptParams{TenantID: tenantID, DeliveryID: row.ID, AttemptNo: attemptNo,
			StartedAt: started, DurationMs: took, StatusCode: code, Error: errPtr})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // another worker settled the delivery meanwhile
	}
	if err != nil {
		return fmt.Errorf("webhooks: record attempt: %w", err)
	}
	if ok {
		return nil
	}
	if status > 0 {
		return fmt.Errorf("webhooks: endpoint answered %d", status)
	}
	return fmt.Errorf("webhooks: delivery failed (%s)", errCode)
}

// post makes the request. It returns the HTTP status (0 when there was no answer) and "" on success or an error code.
func (s *Service) post(ctx context.Context, url string, secret Secret, eventID, deliveryID, eventType string, at time.Time, body []byte) (int, string) {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, errBlockedURL
	}
	ts := at.Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "DigiGold-Webhooks/1")
	req.Header.Set(HeaderID, eventID)
	req.Header.Set(HeaderDelivery, deliveryID)
	req.Header.Set(HeaderEvent, eventType)
	req.Header.Set(HeaderTimestamp, fmt.Sprint(ts))
	req.Header.Set(HeaderSignature, Sign(secret.Reveal(), ts, body))
	resp, err := s.client().Do(req)
	if err != nil {
		return 0, classify(err)
	}
	defer resp.Body.Close()
	// The body is read only so the connection can be reused, and thrown away: it is never stored or logged.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, ""
	}
	return resp.StatusCode, errHTTPStatus
}

func classify(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return errBlockedAddress
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return errTimeout
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return errConnect
	}
	return errNetwork
}

// finish locks a delivery that no retry can help and ends the event successfully: the outcome is in the delivery log,
// not an alert.
func (s *Service) finish(ctx context.Context, tenantID int64, deliveryUUID, code string) error {
	err := s.Pool.WithTenantTx(context.WithoutCancel(ctx), func(ctx context.Context, tx pgx.Tx) error {
		_, err := webhooksdb.New(tx).FailDelivery(ctx, webhooksdb.FailDeliveryParams{TenantID: tenantID, Uuid: deliveryUUID, Error: &code})
		return err
	})
	if err != nil {
		return fmt.Errorf("webhooks: lock delivery: %w", err)
	}
	return nil
}

// deadLetter is the Failed hook of webhook.send: the retries are used up, so the delivery is locked as failed. It
// stays in the log for the owner, who can re-send it.
func (s *Service) deadLetter(ctx context.Context, ev events.Event, _ error) error {
	var job sendJob
	if err := json.Unmarshal(ev.Payload, &job); err != nil || job.DeliveryID == "" {
		return nil
	}
	return s.finish(ctx, ev.TenantID, job.DeliveryID, errRetriesExhausted)
}

// openSecret opens the sealed signing secret of the endpoint of a delivery, and moves its data key to the active
// master key when it still names an older one (best effort).
func (s *Service) openSecret(ctx context.Context, tenantID int64, row webhooksdb.GetDeliveryForSendRow) (Secret, error) {
	if s.Keys == nil || row.KeyID == nil {
		return "", errors.New("no sealed secret")
	}
	sealed := secretbox.Sealed{KeyID: *row.KeyID, WrappedDEK: row.WrappedDek, Ciphertext: row.Ciphertext}
	aadBytes := aad(tenantID, row.EndpointUuid)
	plain, err := s.Keys.Open(sealed, aadBytes)
	if err != nil {
		return "", err
	}
	if sealed.KeyID != s.Keys.ActiveID() {
		s.rewrap(ctx, tenantID, row, sealed, aadBytes)
	}
	return Secret(plain), nil
}

func (s *Service) rewrap(ctx context.Context, tenantID int64, row webhooksdb.GetDeliveryForSendRow, old secretbox.Sealed, aadBytes []byte) {
	next, err := s.Keys.Rewrap(old, aadBytes)
	if err == nil {
		err = s.Pool.WithTenantTx(context.WithoutCancel(ctx), func(ctx context.Context, tx pgx.Tx) error {
			_, err := webhooksdb.New(tx).SetEndpointWrappedKey(ctx, webhooksdb.SetEndpointWrappedKeyParams{ID: row.EndpointID, TenantID: tenantID,
				KeyID: &next.KeyID, WrappedDek: next.WrappedDEK, OldKeyID: row.KeyID, SigningVersion: row.SigningVersion})
			return err
		})
	}
	if err != nil {
		s.log().WarnContext(ctx, "webhook secret rewrap failed", "tenant", tenantID, "endpoint", row.EndpointUuid)
	}
}
