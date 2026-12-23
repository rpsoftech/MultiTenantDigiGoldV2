package wiring

import (
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

func TestReconJobNeedsTheCredentialService(t *testing.T) {
	job, err := newReconJob(nil, nil, quietLog)
	if err != nil || job != nil {
		t.Fatalf("a worker without per-tenant credentials must not run the job: %v %v", job, err)
	}
	job, err = newReconJob(nil, &tenantconfig.Service{}, quietLog)
	if err != nil || job == nil {
		t.Fatalf("%v %v", job, err)
	}
	// The vendor side compares our vendor orders, and the job holds every source.
	if v, ok := job.Vendor.(recon.OrderCheck); !ok || v.Sales == nil || v.Quotes == nil || v.Orders == nil || job.Payments == nil || job.Ledger == nil || job.Gateways == nil {
		t.Fatalf("%+v", job)
	}
	if _, ok := job.Gateways.Get("razorpay"); !ok {
		t.Fatal("razorpay is not registered for reconciliation")
	}
}

func TestWorkerListsTheReconJobWhenItHasOne(t *testing.T) {
	w := &Worker{Recon: &recon.Service{}}
	if got := strings.Join(w.Jobs(), ","); got != "events.consume,events.recover,recon.daily" {
		t.Fatalf("jobs %s", got)
	}
	if got := strings.Join((&Worker{}).Jobs(), ","); strings.Contains(got, "recon") {
		t.Fatalf("jobs %s", got)
	}
}
