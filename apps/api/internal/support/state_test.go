package support

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// legal is the whole table of the state machine, written out so a change to state.go has to change it too.
// Every pair not listed is illegal. The fields say whether the requester and the responder may ask for the move.
var legal = map[[2]string][2]bool{
	{StatusOpen, StatusPending}:     {false, true},
	{StatusOpen, StatusResolved}:    {true, true},
	{StatusOpen, StatusClosed}:      {true, true},
	{StatusPending, StatusOpen}:     {true, true},
	{StatusPending, StatusResolved}: {true, true},
	{StatusPending, StatusClosed}:   {true, true},
	{StatusResolved, StatusOpen}:    {true, true},
	{StatusResolved, StatusClosed}:  {true, true},
}

func TestEveryTransitionForBothSides(t *testing.T) {
	recent := t0.Add(-time.Hour) // resolved an hour ago: inside the reopen window
	for _, from := range Statuses {
		for _, to := range Statuses {
			rule, isLegal := legal[[2]string{from, to}]
			for i, side := range []Side{Requester, Responder} {
				err := CheckMove(from, to, side, &recent, t0)
				name := from + "->" + to + " as " + string(side)
				switch {
				case from == StatusClosed:
					if !errors.Is(err, ErrClosed) {
						t.Errorf("%s: closed is final, got %v", name, err)
					}
				case !isLegal || !rule[i]:
					if !errors.Is(err, ErrIllegalTransition) {
						t.Errorf("%s: want ErrIllegalTransition, got %v", name, err)
					}
				default:
					if err != nil {
						t.Errorf("%s: want allowed, got %v", name, err)
					}
				}
			}
		}
	}
}

func TestUnknownSideAndStatusAreRefused(t *testing.T) {
	if err := CheckMove(StatusOpen, StatusResolved, Side("stranger"), nil, t0); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("unknown side: %v", err)
	}
	if err := CheckMove(StatusOpen, "archived", Requester, nil, t0); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("unknown target: %v", err)
	}
	if err := CheckMove("archived", StatusOpen, Responder, nil, t0); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("unknown source: %v", err)
	}
	if ValidStatus("archived") || !ValidStatus(StatusPending) {
		t.Error("ValidStatus")
	}
}

func TestReopenWindow(t *testing.T) {
	inside := t0.Add(-ReopenWindow + time.Minute)
	outside := t0.Add(-ReopenWindow - time.Minute)
	if err := CheckMove(StatusResolved, StatusOpen, Requester, &inside, t0); err != nil {
		t.Errorf("requester inside the window: %v", err)
	}
	if err := CheckMove(StatusResolved, StatusOpen, Requester, &outside, t0); !errors.Is(err, ErrReopenWindow) {
		t.Errorf("requester outside the window: %v", err)
	}
	if err := CheckMove(StatusResolved, StatusOpen, Requester, nil, t0); !errors.Is(err, ErrReopenWindow) {
		t.Errorf("requester without a resolved time must be refused: %v", err)
	}
	if err := CheckMove(StatusResolved, StatusOpen, Responder, &outside, t0); err != nil {
		t.Errorf("the responder may reopen at any time: %v", err)
	}
	// Closing a resolved ticket is not a reopen: it has no window.
	if err := CheckMove(StatusResolved, StatusClosed, Requester, &outside, t0); err != nil {
		t.Errorf("close after the window: %v", err)
	}
}

func TestReplyMoves(t *testing.T) {
	recent, old := t0.Add(-time.Hour), t0.Add(-ReopenWindow-time.Hour)
	cases := []struct {
		name     string
		from     string
		side     Side
		resolved *time.Time
		to       string
		changed  bool
		err      error
	}{
		{"responder answers an open ticket", StatusOpen, Responder, nil, StatusPending, true, nil},
		{"requester follows up on an open ticket", StatusOpen, Requester, nil, StatusOpen, false, nil},
		{"responder adds to a pending ticket", StatusPending, Responder, nil, StatusPending, false, nil},
		{"requester answers a pending ticket", StatusPending, Requester, nil, StatusOpen, true, nil},
		{"requester replies on a resolved ticket inside the window", StatusResolved, Requester, &recent, StatusOpen, true, nil},
		{"requester replies on a resolved ticket outside the window", StatusResolved, Requester, &old, StatusResolved, false, ErrReopenWindow},
		{"responder replies on a resolved ticket", StatusResolved, Responder, &old, StatusResolved, false, nil},
		{"requester replies on a closed ticket", StatusClosed, Requester, nil, StatusClosed, false, ErrClosed},
		{"responder replies on a closed ticket", StatusClosed, Responder, nil, StatusClosed, false, ErrClosed},
	}
	for _, c := range cases {
		to, changed, err := replyMove(c.from, c.side, c.resolved, t0)
		if to != c.to || changed != c.changed || !errors.Is(err, c.err) && !(err == nil && c.err == nil) {
			t.Errorf("%s: got (%s, %v, %v), want (%s, %v, %v)", c.name, to, changed, err, c.to, c.changed, c.err)
		}
	}
}

func TestEveryReplyMoveIsALegalTransition(t *testing.T) {
	// A reply never moves a ticket along an edge a status change could not: the two tables cannot drift apart.
	recent := t0.Add(-time.Hour)
	for _, from := range Statuses {
		for _, side := range []Side{Requester, Responder} {
			to, changed, err := replyMove(from, side, &recent, t0)
			if err != nil || !changed {
				continue
			}
			if e := CheckMove(from, to, side, &recent, t0); e != nil {
				t.Errorf("reply moves %s -> %s as %s, which CheckMove refuses: %v", from, to, side, e)
			}
		}
	}
}

func TestCleaning(t *testing.T) {
	if s, err := cleanSubject("  Where is   my\tstatement\n"); err != nil || s != "Where is my statement" {
		t.Errorf("subject: %q %v", s, err)
	}
	if _, err := cleanSubject("   "); !errors.Is(err, ErrBadRequest) {
		t.Errorf("blank subject: %v", err)
	}
	if _, err := cleanSubject(strings.Repeat("a", MaxSubject+1)); !errors.Is(err, ErrBadRequest) {
		t.Errorf("long subject: %v", err)
	}
	if _, err := cleanSubject(strings.Repeat("é", MaxSubject)); err != nil {
		t.Errorf("limits count characters, not bytes: %v", err)
	}
	if b, err := cleanBody("line one\r\nline two\x00\x07"); err != nil || b != "line one\nline two" {
		t.Errorf("body: %q %v", b, err)
	}
	if _, err := cleanBody(strings.Repeat("x", MaxBody+1)); !errors.Is(err, ErrBadRequest) {
		t.Errorf("long body: %v", err)
	}
	if _, err := cleanBody(strings.Repeat("x", MaxBody)); err != nil {
		t.Errorf("body at the limit: %v", err)
	}
	if got := shortSubject(strings.Repeat("ab ", 40)); len([]rune(got)) > notifySubject || strings.Contains(got, "\n") {
		t.Errorf("short subject: %q", got)
	}
	if shortSubject("Hello") != "Hello" {
		t.Error("a short subject is left alone")
	}
}

func TestActorRules(t *testing.T) {
	if (Actor{Type: ActorPlatformSupport, UUID: "u", Role: "viewer"}).valid() {
		t.Error("a platform user without the support role must not be valid")
	}
	if !(Actor{Type: ActorPlatformSupport, UUID: "u", Role: PlatformGod}).valid() || !(Actor{Type: ActorPlatformSupport, UUID: "u", Role: PlatformSupport}).valid() {
		t.Error("support and god may work tickets")
	}
	if (Actor{Type: ActorCustomer, UUID: "u"}).valid() || (Actor{Type: ActorTenantStaff, UUID: "u"}).valid() || (Actor{}).valid() {
		t.Error("an actor without an internal id is not valid")
	}
	if (Actor{Type: ActorTenantStaff, UUID: "u", StaffID: 1, Role: "accountant"}).handlesCustomerTickets() {
		t.Error("an accountant does not handle customer tickets")
	}
	if a, b := (Actor{UUID: "u1"}).scoped("k"), (Actor{UUID: "u2"}).scoped("k"); a == b {
		t.Error("two people must not share a stored key")
	}
}
