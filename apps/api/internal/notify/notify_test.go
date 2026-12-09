package notify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestRecorder(t *testing.T) {
	r := &Recorder{}
	ctx := context.Background()
	if _, ok := r.LastCode(); ok {
		t.Fatal("empty recorder has a code")
	}
	if err := r.SendOTP(ctx, "9876500001", PurposeWithdrawal, "123456"); err != nil {
		t.Fatal(err)
	}
	if c, ok := r.LastCode(); !ok || c.OTP != "123456" || c.Phone != "9876500001" || c.Purpose != PurposeWithdrawal {
		t.Fatalf("%+v", c)
	}
	if err := r.SendReceipt(ctx, "9876500001", Receipt{Reference: "x"}); err != nil || r.ReceiptCount() != 1 {
		t.Fatal("receipt not recorded")
	}
	boom := errors.New("down")
	r.FailOTP, r.FailReceipt = boom, boom
	if !errors.Is(r.SendOTP(ctx, "p", PurposeWithdrawal, "1"), boom) || !errors.Is(r.SendReceipt(ctx, "p", Receipt{}), boom) {
		t.Fatal("failures not returned")
	}
	if len(r.Codes) != 1 || r.ReceiptCount() != 1 {
		t.Fatal("failed sends were recorded")
	}
}

func TestLogSenderMasksThePhone(t *testing.T) {
	var sb strings.Builder
	s := LogSender{Log: slog.New(slog.NewTextHandler(&sb, nil))}
	if err := s.SendOTP(context.Background(), "9876543210", PurposeCounterCredit, "654321"); err != nil {
		t.Fatal(err)
	}
	if err := s.SendReceipt(context.Background(), "9876543210", Receipt{Kind: "withdrawal", Reference: "ref-1"}); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	if strings.Contains(out, "9876543210") || !strings.Contains(out, "3210") || !strings.Contains(out, "ref-1") {
		t.Fatalf("log: %s", out)
	}
	if mask("12") != "****" {
		t.Fatal("short phone not masked")
	}
	_ = io.Discard
}

func TestSIPReminderAndCancelTemplates(t *testing.T) {
	c, err := Render(KindSIPReminder, map[string]string{"shop": "Shop", "metal": "gold", "paid": Rupees(100000), "date": "07 Dec 2026, 10:00 AM IST"})
	if err != nil || c.Template != "sip_reminder" || len(c.Params) != 4 || !strings.Contains(c.Text, "Rs 1,000.00") {
		t.Fatalf("reminder: %+v %v", c, err)
	}
	c, err = Render(KindSIPCancelled, map[string]string{"shop": "Shop", "metal": "gold", "paid": Rupees(100000), "reason": "you cancelled it"})
	if err != nil || c.Template != "sip_cancelled" || !strings.Contains(c.Text, "you cancelled it") {
		t.Fatalf("cancelled: %+v %v", c, err)
	}
	if _, err := Render(KindSIPReminder, map[string]string{"shop": "Shop"}); err == nil {
		t.Fatal("a reminder without its parameters was rendered")
	}
	if TransactionBacked(KindSIPReminder) || TransactionBacked(KindSIPCancelled) || !TransactionBacked(KindSIPExecuted) {
		t.Fatal("transaction backed kinds")
	}
}
