package support

import (
	"errors"
	"time"
)

// Ticket statuses, matching support_tickets.status.
const (
	StatusOpen     = "open"     // waiting for the responder
	StatusPending  = "pending"  // the responder answered and waits for the requester
	StatusResolved = "resolved" // solved; the requester may reopen it for ReopenWindow
	StatusClosed   = "closed"   // final: a new problem is a new ticket
)

// Statuses lists every status.
var Statuses = []string{StatusOpen, StatusPending, StatusResolved, StatusClosed}

// ReopenWindow is how long after a ticket was resolved its requester may reopen it, by status change or by replying.
// The responder may reopen at any time. A closed ticket is never reopened.
const ReopenWindow = 14 * 24 * time.Hour

// Side is which end of the conversation an actor is on.
type Side string

const (
	// Requester is the person who raised the ticket: the customer, or the tenant staff member who wrote to the platform.
	Requester Side = "requester"
	// Responder answers it: tenant staff for a customer ticket, platform support for a tenant ticket.
	Responder Side = "responder"
)

// Errors of the state machine.
var (
	// ErrIllegalTransition: the status change is not in the table below, or not allowed for this side.
	ErrIllegalTransition = errors.New("support: status change not allowed")
	// ErrClosed: the ticket is closed and takes no reply and no status change.
	ErrClosed = errors.New("support: ticket is closed")
	// ErrReopenWindow: the requester asked to reopen a ticket that was resolved too long ago.
	ErrReopenWindow = errors.New("support: reopen window has passed")
)

// moves is every legal status change and who may make it by asking for it. Replies move tickets as well (see
// replyMove) but only along these edges.
//
//	open     -> pending   responder only (it says "your turn")
//	open     -> resolved  both
//	open     -> closed    both
//	pending  -> open      both (the requester usually does it by replying)
//	pending  -> resolved  both
//	pending  -> closed    both
//	resolved -> open      both; the requester only within ReopenWindow
//	resolved -> closed    both
//	closed   -> nothing
var moves = map[string]map[string]struct{ requester, responder bool }{
	StatusOpen:     {StatusPending: {false, true}, StatusResolved: {true, true}, StatusClosed: {true, true}},
	StatusPending:  {StatusOpen: {true, true}, StatusResolved: {true, true}, StatusClosed: {true, true}},
	StatusResolved: {StatusOpen: {true, true}, StatusClosed: {true, true}},
	StatusClosed:   {},
}

// ValidStatus reports whether s is one of the four statuses.
func ValidStatus(s string) bool {
	_, ok := moves[s]
	return ok
}

// CheckMove says whether side may change a ticket from one status to another. resolvedAt is when the ticket was
// resolved (nil when it is not resolved) and is only read for a reopen by the requester.
func CheckMove(from, to string, side Side, resolvedAt *time.Time, now time.Time) error {
	if from == StatusClosed {
		return ErrClosed
	}
	rule, ok := moves[from][to]
	if !ok {
		return ErrIllegalTransition
	}
	if side == Requester && !rule.requester || side == Responder && !rule.responder || side != Requester && side != Responder {
		return ErrIllegalTransition
	}
	if from == StatusResolved && to == StatusOpen && side == Requester {
		if resolvedAt == nil || now.Sub(*resolvedAt) > ReopenWindow {
			return ErrReopenWindow
		}
	}
	return nil
}

// replyMove is the status a reply leaves the ticket in, and whether that is a change.
//
//	responder replies on open       -> pending  (your turn)
//	requester replies on pending    -> open     (my turn)
//	requester replies on resolved   -> open     (reopen, inside the window)
//	any other reply                 -> no change
//
// A closed ticket takes no reply.
func replyMove(from string, side Side, resolvedAt *time.Time, now time.Time) (to string, changed bool, err error) {
	switch {
	case from == StatusClosed:
		return from, false, ErrClosed
	case side == Responder && from == StatusOpen:
		to = StatusPending
	case side == Requester && (from == StatusPending || from == StatusResolved):
		to = StatusOpen
	default:
		return from, false, nil
	}
	if err := CheckMove(from, to, side, resolvedAt, now); err != nil {
		return from, false, err
	}
	return to, true, nil
}
