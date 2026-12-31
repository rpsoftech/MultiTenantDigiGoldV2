package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks/webhooksdb"
)

// Fraud events. The fraud module saves them (docs/fraud.md); this module only carries them to the tenant's endpoints.
const (
	EventFraudRaised   = "fraud.flag.raised"
	EventFraudResolved = "fraud.flag.resolved"
)

// raisedData is what a tenant receives for fraud.flag.raised: public ids, the rule and its reason code, nothing about
// the customer's contact details, KYC or money.
type raisedData struct {
	FlagUUID     string    `json:"flag_uuid"`
	Rule         string    `json:"rule"`
	ReasonCode   string    `json:"reason"`
	RuleVersion  int       `json:"rule_version"`
	Severity     string    `json:"severity"`
	CustomerUUID string    `json:"customer_uuid,omitempty"`
	SubjectUUID  string    `json:"subject_uuid,omitempty"`
	Hold         bool      `json:"hold"`
	RaisedAt     time.Time `json:"raised_at"`
}

// resolvedData is what a tenant receives for fraud.flag.resolved.
type resolvedData struct {
	FlagUUID    string    `json:"flag_uuid"`
	Rule        string    `json:"rule"`
	ReasonCode  string    `json:"reason"`
	Resolution  string    `json:"resolution"`
	Hold        string    `json:"hold"`
	SubjectUUID string    `json:"subject_uuid,omitempty"`
	ResolvedAt  time.Time `json:"resolved_at"`
}

// fanOutFraud turns one fraud event into a delivery for every endpoint of the same tenant that takes the type. The
// delivery is unique per endpoint and event, so a second run queues nothing. The body is rebuilt from the fields of the
// contract, so a field added to the event later does not leave the platform by accident.
func (s *Service) fanOutFraud(eventType string) func(context.Context, events.Event) error {
	return func(ctx context.Context, ev events.Event) error {
		var data []byte
		var err error
		switch eventType {
		case EventFraudRaised:
			var p raisedData
			if err = json.Unmarshal(ev.Payload, &p); err == nil && p.FlagUUID != "" {
				data, err = json.Marshal(p)
			} else if err == nil {
				err = errors.New("no flag")
			}
		case EventFraudResolved:
			var p resolvedData
			if err = json.Unmarshal(ev.Payload, &p); err == nil && p.FlagUUID != "" {
				data, err = json.Marshal(p)
			} else if err == nil {
				err = errors.New("no flag")
			}
		default:
			err = errors.New("unknown fraud event type")
		}
		if err != nil {
			return events.Permanent(fmt.Errorf("webhooks: %s payload is not readable", eventType))
		}
		return s.queue(ctx, ev, eventType, data)
	}
}

// queue makes a delivery of one event for every endpoint of its tenant that takes the type. The delivery is unique per
// endpoint and event, so a second run queues nothing. No endpoint means nothing to do.
func (s *Service) queue(ctx context.Context, ev events.Event, eventType string, data []byte) error {
	var refs []events.Ref
	err := s.Pool.WithTenantTx(db.WithTenantID(ctx, ev.TenantID), func(ctx context.Context, tx pgx.Tx) error {
		eps, err := webhooksdb.New(tx).ListActiveEndpointsForType(ctx, webhooksdb.ListActiveEndpointsForTypeParams{TenantID: ev.TenantID, EventType: eventType})
		if err != nil {
			return err
		}
		for _, id := range eps {
			_, ref, err := s.enqueue(ctx, tx, ev.TenantID, id, ev.UUID, eventType, data)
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
