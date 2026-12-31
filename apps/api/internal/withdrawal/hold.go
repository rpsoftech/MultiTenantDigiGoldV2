package withdrawal

// What a fraud hold does to a request (docs/fraud.md, "Holds"). A held request does not run out of its own time: it
// gets ReviewLimit instead, its metal reserved all along. The fraud module tells this one what a person decided.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal/withdrawaldb"
)

// ReviewLimit is how long a held request waits for a decision before it is closed.
const ReviewLimit = 7 * 24 * time.Hour

func open(status string) bool { return status == StatusRequested || status == StatusAccepted }

// holdForReview gives a request that was just held the review limit in place of its own, and takes its code out of the
// answer: the release issues a new one, so this one could never be used.
func (s *Service) holdForReview(ctx context.Context, tx pgx.Tx, now time.Time, id int64, w *Withdrawal) error {
	held, err := s.Risk.OnHold(ctx, tx, w.UUID)
	if err != nil || !held {
		return err
	}
	w.OnHold, w.ExpiresAt, w.OTP = true, now.Add(ReviewLimit), ""
	if err := withdrawaldb.New(tx).SetWithdrawalExpiry(ctx, withdrawaldb.SetWithdrawalExpiryParams{ID: id, ExpiresAt: w.ExpiresAt}); err != nil {
		return fmt.Errorf("withdrawal: hold for review: %w", err)
	}
	return nil
}

// markHeld sets OnHold on the requests that are still open and under review.
func (s *Service) markHeld(ctx context.Context, tx pgx.Tx, now time.Time, ws ...*Withdrawal) error {
	if s.Risk == nil {
		return nil
	}
	var ids []string
	for _, w := range ws {
		if open(w.Status) && now.Before(w.ExpiresAt) {
			ids = append(ids, w.UUID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	held, err := s.Risk.HeldAmong(ctx, tx, ids)
	if err != nil {
		return err
	}
	for _, w := range ws {
		w.OnHold = held[w.UUID]
	}
	return nil
}

// expire closes a request whose time ran out. unreviewed means it ran out while it waited for a fraud decision: the
// customer is told, and the message to publish after the commit is added to notices.
func (s *Service) expire(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, w Withdrawal, by audit.Entry, unreviewed bool, notices *[]events.Ref) error {
	if _, err := tx.Exec(ctx, queries.Q("SetWithdrawalStatus"), w.id, StatusExpired); err != nil {
		return fmt.Errorf("withdrawal: set status: %w", err)
	}
	by.Action, by.Entity, by.EntityID = "withdrawal_expired", "withdrawal_request", w.id
	if err := audit.Append(ctx, tx, tenantID, now, by); err != nil {
		return err
	}
	if !unreviewed {
		return nil
	}
	return s.tell(ctx, tx, tenantID, notify.KindWithdrawalReviewClosed, w, notices)
}

// expireFound is expire for a member of staff who came across the request.
func (s *Service) expireFound(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, p auth.Principal, w Withdrawal, ip string, notices *[]events.Ref) error {
	var unreviewed bool
	if s.Risk != nil {
		var err error
		if unreviewed, err = s.Risk.Undecided(ctx, tx, w.UUID); err != nil {
			return err
		}
	}
	return s.expire(ctx, tx, tenantID, now, w, audit.Entry{ActorType: "staff", ActorID: p.StaffID, IP: ip}, unreviewed, notices)
}

func (s *Service) tell(ctx context.Context, tx pgx.Tx, tenantID int64, kind string, w Withdrawal, notices *[]events.Ref) error {
	ref, err := s.Notify.Enqueue(ctx, tx, tenantID, notifydelivery.Request{Kind: kind, CustomerUUID: w.CustomerUUID,
		Params: map[string]string{"metal": w.Metal, "quantity": notify.Grams(w.QuantityMg)}})
	if err != nil {
		return err
	}
	*notices = append(*notices, ref)
	return nil
}

func (s *Service) publishNotices(ctx context.Context, notices []events.Ref) {
	if len(notices) > 0 {
		s.Notify.Publish(ctx, notices...)
	}
}

// lock reads the request and locks its row. found is false for one that is not there or already closed.
func lock(ctx context.Context, tx pgx.Tx, requestUUID string) (w Withdrawal, found bool, err error) {
	w, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawalForUpdate"), requestUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, false, nil
	}
	if err != nil {
		return w, false, fmt.Errorf("withdrawal: load: %w", err)
	}
	return w, open(w.Status), nil
}

// PrepareRelease gets the release of a held request ready before the decision's transaction: the new code is made and
// held here, because nothing outside the database is touched inside it. apply runs in that transaction after the flag
// is dismissed; finish runs after it, always, and says whether it committed.
//
// apply does nothing while another flag still holds the request. Otherwise the request gets a new code (the first one
// its customer sees), a fresh time limit and its attempts back, and any code before it stops working. A request whose
// review limit has passed is closed.
func (s *Service) PrepareRelease(ctx context.Context, requestUUID string) (apply func(context.Context, pgx.Tx) error, finish func(context.Context, bool), err error) {
	apply, finish = func(context.Context, pgx.Tx) error { return nil }, func(context.Context, bool) {}
	var w Withdrawal
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		w, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawal"), requestUUID))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !open(w.Status)) {
		return apply, finish, nil // nothing to release: a closed request never opens again
	}
	if err != nil {
		return nil, nil, fmt.Errorf("withdrawal: prepare release: %w", err)
	}
	otp, err := auth.NewOTP()
	if err != nil {
		return nil, nil, err
	}
	// A challenge of its own, like every code that is sent.
	challenge := otpdelivery.NewID()
	if err := s.OTP.Hold(ctx, otpdelivery.Challenge{ID: challenge, Phone: w.phone, Code: otp, Purpose: notify.PurposeWithdrawal}, s.ttl()); err != nil {
		return nil, nil, err // without a held code the customer would never get one: the decision is not taken
	}
	var (
		codeRef  events.Ref
		released bool
		notices  []events.Ref
	)
	apply = func(ctx context.Context, tx pgx.Tx) error {
		released, notices = false, nil // a retried transaction starts again
		tenantID, ok := db.TenantID(ctx)
		if !ok {
			return db.ErrNoTenant
		}
		// The row lock puts decisions on one request behind each other, so the hold read below sees every decision that
		// was committed before.
		w, found, err := lock(ctx, tx, requestUUID)
		if err != nil || !found {
			return err
		}
		if err := s.checkHold(ctx, tx, w); errors.Is(err, ErrOnHold) {
			return nil
		} else if err != nil {
			return err
		}
		now := s.now()
		if !now.Before(w.ExpiresAt) {
			return s.expire(ctx, tx, tenantID, now, w, audit.Entry{ActorType: "system"}, true, &notices)
		}
		if err := withdrawaldb.New(tx).ReissueWithdrawalCode(ctx, withdrawaldb.ReissueWithdrawalCodeParams{ID: w.id,
			OtpHash: auth.HashOTP(s.Secret, tenantID, scope(w.UUID), otp), ExpiresAt: now.Add(s.ttl())}); err != nil {
			return fmt.Errorf("withdrawal: release: %w", err)
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: "withdrawal_released", Entity: "withdrawal_request", EntityID: w.id,
		}); err != nil {
			return err
		}
		if codeRef, err = s.OTP.Enqueue(ctx, tx, tenantID, notify.PurposeWithdrawal, challenge); err != nil {
			return err
		}
		released = true
		return s.tell(ctx, tx, tenantID, notify.KindWithdrawalReleased, w, &notices)
	}
	finish = func(ctx context.Context, committed bool) {
		if !committed || !released {
			s.OTP.Drop(ctx, challenge)
		}
		if !committed {
			return
		}
		if released {
			s.OTP.Publish(context.WithoutCancel(ctx), codeRef)
		}
		s.publishNotices(ctx, notices)
	}
	return apply, finish, nil
}

// Block runs in the transaction that confirmed a flag. The request stays blocked, and its metal is reserved only as
// long as it would have been without the hold: until its own time limit, or no longer at all when that has passed.
// The caller publishes the returned events after the commit.
func (s *Service) Block(ctx context.Context, tx pgx.Tx, requestUUID string) (notices []events.Ref, err error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	w, found, err := lock(ctx, tx, requestUUID)
	if err != nil || !found {
		return nil, err
	}
	now := s.now()
	end := w.CreatedAt.Add(s.ttl())
	switch {
	case !now.Before(w.ExpiresAt): // the review limit passed before anyone decided
		err = s.expire(ctx, tx, tenantID, now, w, audit.Entry{ActorType: "system"}, true, &notices)
	case !now.Before(end):
		err = s.expire(ctx, tx, tenantID, now, w, audit.Entry{ActorType: "system"}, false, &notices)
	case w.ExpiresAt.After(end):
		err = withdrawaldb.New(tx).SetWithdrawalExpiry(ctx, withdrawaldb.SetWithdrawalExpiryParams{ID: w.id, ExpiresAt: end})
	}
	return notices, err
}

// CloseUnreviewed closes those of the requests whose review limit has passed and tells their customers. The requests
// given are the ones still waiting for a decision. The caller publishes the returned events after the commit.
func (s *Service) CloseUnreviewed(ctx context.Context, tx pgx.Tx, requestUUIDs []string) (notices []events.Ref, err error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	now := s.now()
	overdue, err := withdrawaldb.New(tx).LockOverdueWithdrawals(ctx, withdrawaldb.LockOverdueWithdrawalsParams{Uuids: requestUUIDs, Now: now})
	if err != nil {
		return nil, fmt.Errorf("withdrawal: overdue requests: %w", err)
	}
	for _, id := range overdue {
		w, err := scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawal"), id))
		if err != nil {
			return nil, fmt.Errorf("withdrawal: load: %w", err)
		}
		if err := s.expire(ctx, tx, tenantID, now, w, audit.Entry{ActorType: "system"}, true, &notices); err != nil {
			return nil, err
		}
	}
	return notices, nil
}
