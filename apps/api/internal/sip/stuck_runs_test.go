package sip_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

// A debit that keeps failing must not keep the others waiting, however small the batch is.
func TestStuckRunDoesNotBlockOthers(t *testing.T) {
	w := newWorld(t)
	w.svc.BatchSize = 1
	stuck, other := w.customer(w.tn, "9876500001"), w.customer(w.tn, "9876500002")
	w.create(stuck, "ka", rupees1000, daily("10:00"))
	sip2 := w.create(other, "kb", rupees1000, daily("10:01"))
	first, stuckCalls := "", 0
	w.fake.Script = func(r sip.ChargeRequest, _ int) (sip.ChargeResult, error) {
		if first == "" {
			first = r.Key
		}
		if r.Key == first {
			stuckCalls++
			return sip.ChargeResult{}, errors.New("provider unreachable for this mandate")
		}
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 2))
	for i := 0; i < 12; i++ {
		w.tick()
	}
	if got := w.balance(other.ID); got <= 0 {
		t.Errorf("the other customer was never debited: runs %+v", w.runs(sip2.UUID))
	}
	// Twelve passes in the same minute: a wait between tries means far fewer calls.
	if stuckCalls >= 12 {
		t.Errorf("the stuck run was tried %d times without a wait", stuckCalls)
	}
}

// The wait grows with every error in a row and stops at a quarter of an hour.
func TestStuckRunWaitsLongerEachTime(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	w.create(c, "k", rupees1000, daily("10:00"))
	calls := 0
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		calls++
		return sip.ChargeResult{}, errors.New("provider unreachable")
	}
	start := ist(2026, 12, 7, 10, 0)
	var tried []int // minutes after the debit time
	for m := 0; m <= 60; m++ {
		w.at(start.Add(time.Duration(m) * time.Minute))
		before := calls
		w.tick()
		if calls > before {
			tried = append(tried, m)
		}
	}
	want := []int{0, 1, 2, 3, 4, 6, 10, 18, 33, 48}
	if len(tried) != len(want) {
		t.Fatalf("tried at minutes %v, want %v", tried, want)
	}
	for i, m := range want {
		if tried[i] != m {
			t.Fatalf("tried at minutes %v, want %v", tried, want)
		}
	}
}

// One shop with more stuck runs than a pass takes does not push another shop out of the pass.
func TestShopsTakeTurns(t *testing.T) {
	w := newWorld(t)
	w.svc.BatchSize = 2
	b := w.d.SeedTenant(t, "Shop B", "b.test", "active")
	w.seedPricing(b, "dynamic")
	for _, phone := range []string{"9876500001", "9876500002", "9876500003"} {
		w.create(w.customer(w.tn, phone), "k"+phone, rupees1000, daily("10:00"))
	}
	cb := w.customer(b, "9876500004")
	if _, err := w.svc.Create(db.WithTenantID(context.Background(), b.ID), cb.Principal, sip.CreateInput{
		Metal: "gold", AmountPaise: rupees1000, Schedule: daily("10:01"), Provider: "fake", MandateRef: "mandate_b", Key: "kb"}, "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	w.fake.Script = func(r sip.ChargeRequest, _ int) (sip.ChargeResult, error) {
		if r.MandateRef != "mandate_b" {
			return sip.ChargeResult{}, errors.New("provider unreachable for this mandate")
		}
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 2))
	w.tick()
	if w.balance(cb.ID) <= 0 {
		t.Error("the second shop waited behind the first shop's stuck debits")
	}
}
