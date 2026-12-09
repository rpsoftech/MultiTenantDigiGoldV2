package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRenderFillsEveryPlaceholderAndOrdersWhatsAppParams(t *testing.T) {
	for _, kind := range Kinds() {
		tpl, _ := TemplateOf(kind)
		params := map[string]string{}
		for _, n := range tpl.Params {
			params[n] = "v-" + n
		}
		c, err := Render(kind, params)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if strings.ContainsAny(c.Text, "{}") || strings.ContainsAny(c.Subject, "{}") {
			t.Errorf("%s: placeholder left in %q / %q", kind, c.Subject, c.Text)
		}
		if c.Template != tpl.Name || len(c.Params) != len(tpl.Params) {
			t.Errorf("%s: %+v", kind, c)
		}
		for i, n := range tpl.Params {
			if c.Params[i] != "v-"+n {
				t.Errorf("%s: param %d is %q, want %q", kind, i, c.Params[i], "v-"+n)
			}
			if !strings.Contains(c.Text, "{"+n+"}") && !strings.Contains(tpl.Subject, "{"+n+"}") && !strings.Contains(tpl.Text, "{"+n+"}") {
				t.Errorf("%s: parameter %q is declared but the text never uses it", kind, n)
			}
		}
	}
}

func TestRenderRefusesAHoleAndUnknownKinds(t *testing.T) {
	if _, err := Render(KindSIPExecuted, map[string]string{"shop": "A"}); err == nil {
		t.Error("missing parameters accepted")
	}
	if _, err := Render("nope", nil); err == nil {
		t.Error("unknown kind accepted")
	}
}

func TestRenderFlattensWhitespaceBecauseWhatsAppRefusesNewlines(t *testing.T) {
	c, err := Render(KindSIPFailed, map[string]string{"shop": "A\nB", "metal": "gold", "paid": "x", "date": "y", "reason": "line1\n\tline2   end"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Params {
		if strings.ContainsAny(p, "\n\t\r") || strings.Contains(p, "  ") {
			t.Errorf("param %q", p)
		}
	}
	if c.Params[4] != "line1 line2 end" {
		t.Errorf("reason %q", c.Params[4])
	}
}

func TestEveryKindThatIsTransactionBackedIsKnown(t *testing.T) {
	for _, k := range []string{KindReceiptCounterCredit, KindReceiptWithdrawal, KindPurchaseCompleted, KindSIPExecuted} {
		if !TransactionBacked(k) || !KnownKind(k) {
			t.Errorf("%s", k)
		}
	}
	if TransactionBacked(KindSIPFailed) || TransactionBacked(KindOTPLogin) {
		t.Error("sip.failed and otp are not about a transaction")
	}
}

func TestMoneyAndMetalFormatsUseIntegersOnly(t *testing.T) {
	for in, want := range map[int64]string{0: "Rs 0.00", 5: "Rs 0.05", 100: "Rs 1.00", 123456: "Rs 1,234.56", 12345678: "Rs 1,23,456.78",
		1_000_000_000: "Rs 1,00,00,000.00", -250: "Rs -2.50"} {
		if got := Rupees(in); got != want {
			t.Errorf("Rupees(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int64]string{0: "0.000 g", 5: "0.005 g", 1500: "1.500 g", -4000: "4.000 g", 1234567: "1234.567 g"} {
		if got := Grams(in); got != want {
			t.Errorf("Grams(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestWhenIsIST(t *testing.T) {
	got := When(time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)) // 01:30 the next day in India
	if got != "08 Dec 2026, 1:30 AM IST" {
		t.Errorf("%q", got)
	}
}

func TestReceiptParamsShowAbsoluteAmounts(t *testing.T) {
	p := ReceiptParams(Receipt{Kind: "withdrawal", Metal: "gold", QuantityMg: -4000, PaidPaise: 2_400_000, BalanceMg: 6000, Reference: "r1",
		IssuedAt: time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC)}, "Shop A")
	if p["quantity"] != "4.000 g" || p["paid"] != "Rs 24,000.00" || p["balance"] != "6.000 g" || p["shop"] != "Shop A" || p["reference"] != "r1" {
		t.Errorf("%v", p)
	}
}

type named struct {
	name string
	ch   Channel
}

func (n named) Name() string                                  { return n.name }
func (n named) Channel() Channel                              { return n.ch }
func (n named) Send(context.Context, Message) (string, error) { return "id", nil }

func TestRegistryKeyedByNameAndChannel(t *testing.T) {
	r := NewRegistry(named{"a", ChannelWhatsApp}, named{"b", ChannelEmail})
	if p, err := r.For("a", ChannelWhatsApp); err != nil || p.Name() != "a" {
		t.Fatalf("%v %v", p, err)
	}
	if _, err := r.For("a", ChannelEmail); err == nil {
		t.Error("a whatsapp provider was accepted for email")
	}
	if _, err := r.Get("zzz"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("%v", err)
	}
	if got := strings.Join(r.Names(), ","); got != "a,b" {
		t.Errorf("names %s", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("a duplicate name did not panic")
		}
	}()
	r.Register(named{"a", ChannelEmail})
}

func TestProviderSenderRendersTheOTPTemplate(t *testing.T) {
	rec := &Recorder{}
	if err := (ProviderSender{Provider: rec}).SendOTP(context.Background(), "9876500001", PurposeWithdrawal, "482913"); err != nil {
		t.Fatal(err)
	}
	if len(rec.Messages) != 1 {
		t.Fatalf("messages %d", len(rec.Messages))
	}
	m := rec.Messages[0]
	if m.Kind != KindOTPWithdrawal || m.Template != "otp_withdrawal" || len(m.Params) != 1 || m.Params[0] != "482913" || !strings.Contains(m.Text, "482913") || m.To.Phone != "9876500001" {
		t.Errorf("%+v", m)
	}
	err := (ProviderSender{Provider: rec}).SendOTP(context.Background(), "9876500001", Purpose("nope"), "1")
	if !errors.Is(err, ErrPermanent) || !errors.Is(err, ErrUnknownPurpose) {
		t.Errorf("unknown purpose: %v", err)
	}
	rec.FailSend = errors.New("down")
	if err := (ProviderSender{Provider: rec}).SendOTP(context.Background(), "9876500001", PurposeLogin, "1"); err == nil {
		t.Error("provider error swallowed")
	}
}

func TestMasks(t *testing.T) {
	if MaskPhone("9876543210") != "******3210" || MaskPhone("12") != "****" {
		t.Error("phone")
	}
	if MaskEmail("Asha@Example.com") != "A***@Example.com" || MaskEmail("nope") != "****" || MaskEmail("@x.com") != "****" {
		t.Error("email")
	}
}

func TestRecorderIsAProviderAndKeepsReceiptsApart(t *testing.T) {
	var _ Provider = (*Recorder)(nil)
	rec := &Recorder{}
	rc := Receipt{Kind: "withdrawal", Reference: "r"}
	if _, err := rec.Send(context.Background(), Message{ID: "1", Receipt: &rc}); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Send(context.Background(), Message{ID: "2", Kind: KindSIPFailed}); err != nil {
		t.Fatal(err)
	}
	if rec.ReceiptCount() != 1 || rec.MessageCount() != 1 {
		t.Fatalf("receipts %d messages %d", rec.ReceiptCount(), rec.MessageCount())
	}
	rec.FailReceipt = errors.New("x")
	if _, err := rec.Send(context.Background(), Message{Receipt: &rc}); err == nil {
		t.Error("FailReceipt ignored")
	}
}

func TestPermanentWrapsAndUnwraps(t *testing.T) {
	base := errors.New("bad number")
	err := Permanent(base)
	if !errors.Is(err, ErrPermanent) || !errors.Is(err, base) || Permanent(nil) != nil {
		t.Errorf("%v", err)
	}
}

type scripted struct {
	name  string
	err   error
	calls int
}

func (s *scripted) Name() string     { return s.name }
func (s *scripted) Channel() Channel { return ChannelWhatsApp }
func (s *scripted) Send(context.Context, Message) (string, error) {
	s.calls++
	if s.err != nil {
		return "", s.err
	}
	return s.name + "-id", nil
}

func TestSendWithFailoverMovesOnOnlyWhenTheProviderIsUnavailable(t *testing.T) {
	down := fmt.Errorf("%w: logged out", ErrProviderUnavailable)
	cases := []struct {
		name     string
		first    error
		wantUsed string
		wantErr  func(error) bool
		secondN  int
	}{
		{"unavailable then fallback", down, "b", func(e error) bool { return e == nil }, 1},
		{"success stays", nil, "a", func(e error) bool { return e == nil }, 0},
		{"permanent stays", Permanent(errors.New("bad number")), "a", func(e error) bool { return errors.Is(e, ErrPermanent) }, 0},
		{"plain error stays", errors.New("timeout"), "a", func(e error) bool { return e != nil && !errors.Is(e, ErrProviderUnavailable) }, 0},
	}
	for _, c := range cases {
		a, b := &scripted{name: "a", err: c.first}, &scripted{name: "b"}
		used, id, err := SendWithFailover(context.Background(), []Provider{a, b}, Message{})
		if used.Name() != c.wantUsed || !c.wantErr(err) || b.calls != c.secondN {
			t.Errorf("%s: used %s id %q err %v second calls %d", c.name, used.Name(), id, err, b.calls)
		}
	}
	// Every provider down: the last answer is returned and still unavailable, so the message is retried later.
	a, b := &scripted{name: "a", err: down}, &scripted{name: "b", err: down}
	used, _, err := SendWithFailover(context.Background(), []Provider{a, b}, Message{})
	if used.Name() != "b" || !errors.Is(err, ErrProviderUnavailable) || errors.Is(err, ErrPermanent) {
		t.Errorf("all down: %s %v", used.Name(), err)
	}
	if _, _, err := SendWithFailover(context.Background(), nil, Message{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Errorf("no providers: %v", err)
	}
}

func TestProviderSenderFailsOverForOTP(t *testing.T) {
	a := &scripted{name: "a", err: fmt.Errorf("%w: logged out", ErrProviderUnavailable)}
	b := &scripted{name: "b"}
	if err := (ProviderSender{Provider: a, Fallbacks: []Provider{b}}).SendOTP(context.Background(), "9876500001", PurposeLogin, "1"); err != nil {
		t.Fatal(err)
	}
	if a.calls != 1 || b.calls != 1 {
		t.Errorf("calls %d %d", a.calls, b.calls)
	}
}
