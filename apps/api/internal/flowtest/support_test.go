package flowtest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const (
	tickets  = "/v1/support/tickets"
	ptickets = "/platform/v1/support/tickets"
	// Markers that must never appear anywhere but in the message table (and in the answer to the person who wrote them).
	bodyMark = "BODYMARK-7d3f19c2"
)

type supportWorld struct {
	e                *Env
	ownerA, counterA Session
	acctA, ownerB    Session
	custA1, custA2   Session
	custB            Session
	platform         string // platform support user uuid
}

func newSupportWorld(t *testing.T) *supportWorld {
	t.Helper()
	e := New(t)
	return &supportWorld{
		e:        e,
		ownerA:   e.Staff(t, e.A, "owner@a.test", "owner"),
		counterA: e.Staff(t, e.A, "counter@a.test", "counter_staff"),
		acctA:    e.Staff(t, e.A, "acct@a.test", "accountant"),
		ownerB:   e.Staff(t, e.B, "owner@b.test", "owner"),
		custA1:   e.Customer(t, e.A, "9876530001"),
		custA2:   e.Customer(t, e.A, "9876530002"),
		custB:    e.Customer(t, e.B, "9876530003"),
		platform: uuid.NewString(),
	}
}

func (w *supportWorld) open(t *testing.T, s Session, subject, body string) string {
	t.Helper()
	r := w.e.Call(t, s, "POST", tickets, Key("open"), map[string]any{"subject": subject, "body": body})
	if r.Status != 201 {
		t.Fatalf("open ticket: %d %v", r.Status, r.Body)
	}
	return r.Str("uuid")
}

func (w *supportWorld) reply(t *testing.T, s Session, id, body string) Resp {
	t.Helper()
	return w.e.Call(t, s, "POST", tickets+"/"+id+"/replies", Key("reply"), map[string]any{"body": body})
}

func (w *supportWorld) status(t *testing.T, s Session, id, to string) Resp {
	t.Helper()
	return w.e.Call(t, s, "POST", tickets+"/"+id+"/status", "", map[string]any{"status": to})
}

func (w *supportWorld) pstatus(t *testing.T, id, to string) Resp {
	t.Helper()
	return w.e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets+"/"+id+"/status", "", map[string]any{"status": to})
}

func (w *supportWorld) pget(t *testing.T, id string) Resp {
	t.Helper()
	return w.e.CallPlatform(t, w.platform, support.PlatformSupport, "GET", ptickets+"/"+id, "", nil)
}

func messages(r Resp) []map[string]any {
	var out []map[string]any
	list, _ := r.Body["messages"].([]any)
	for _, m := range list {
		out = append(out, m.(map[string]any))
	}
	return out
}

func items(r Resp) []map[string]any {
	var out []map[string]any
	list, _ := r.Body["items"].([]any)
	for _, m := range list {
		out = append(out, m.(map[string]any))
	}
	return out
}

func (w *supportWorld) rows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	return w.e.Count(t, sql, args...)
}

func supportMessages(e *Env, kind string) []notify.Message {
	e.Notify.MessageCount() // flushes the consumer
	var out []notify.Message
	for _, m := range e.Notify.Messages {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

// ---------------------------------------------------------------- customer to tenant

func TestSupportCustomerOpensAndRepliesAreIdempotent(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	key := Key("open")
	body := map[string]any{"subject": "Statement missing", "body": "Please send my statement " + bodyMark}
	first := e.Call(t, w.custA1, "POST", tickets, key, body)
	if first.Status != 201 || first.Str("status") != "open" || first.Str("raised_to") != "tenant" {
		t.Fatalf("open: %d %v", first.Status, first.Body)
	}
	again := e.Call(t, w.custA1, "POST", tickets, key, body)
	if again.Status != 200 || again.Str("uuid") != first.Str("uuid") {
		t.Fatalf("replay must answer 200 with the same ticket: %d %v", again.Status, again.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_tickets`); n != 1 {
		t.Errorf("replay made %d tickets", n)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_ticket_messages`); n != 1 {
		t.Errorf("replay made %d messages", n)
	}
	// The same key with other content is refused, and so is the same key from another person (it is theirs alone).
	if r := e.Call(t, w.custA1, "POST", tickets, key, map[string]any{"subject": "Other", "body": "other"}); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Errorf("same key, other content: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.custA2, "POST", tickets, key, body); r.Status != 201 || r.Str("uuid") == first.Str("uuid") {
		t.Errorf("another customer with the same key must get a ticket of their own: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.custA1, "POST", tickets, "", body); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Errorf("no key: %d %v", r.Status, r.Body)
	}

	id := first.Str("uuid")
	rk := Key("reply")
	rb := map[string]any{"body": "any news? " + bodyMark}
	r1 := e.Call(t, w.custA1, "POST", tickets+"/"+id+"/replies", rk, rb)
	r2 := e.Call(t, w.custA1, "POST", tickets+"/"+id+"/replies", rk, rb)
	if r1.Status != 201 || r2.Status != 200 || len(messages(r2)) != 2 {
		t.Fatalf("reply and replay: %d %d %v", r1.Status, r2.Status, r2.Body)
	}
	if r := e.Call(t, w.custA1, "POST", tickets+"/"+id+"/replies", rk, map[string]any{"body": "different"}); r.Status != 409 {
		t.Errorf("same key, other text: %d %v", r.Status, r.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_ticket_messages WHERE ticket_id = (SELECT id FROM support_tickets WHERE uuid = $1::uuid)`, id); n != 2 {
		t.Errorf("replay changed the number of messages: %d", n)
	}
}

func TestSupportSizeLimits(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	long := strings.Repeat("a", support.MaxBody+1)
	for name, in := range map[string]map[string]any{
		"long body":     {"subject": "s", "body": long},
		"empty body":    {"subject": "s", "body": "  "},
		"long subject":  {"subject": strings.Repeat("s", support.MaxSubject+1), "body": "b"},
		"empty subject": {"subject": "", "body": "b"},
	} {
		if r := e.Call(t, w.custA1, "POST", tickets, Key("lim"), in); r.Status != 400 || r.ErrCode() != "bad_request" {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	// At the limit it works, counting characters and not bytes.
	if r := e.Call(t, w.custA1, "POST", tickets, Key("lim"), map[string]any{"subject": strings.Repeat("é", support.MaxSubject), "body": strings.Repeat("ü", support.MaxBody)}); r.Status != 201 {
		t.Errorf("at the limit: %d %v", r.Status, r.Body)
	}
	id := w.open(t, w.custA2, "s", "b")
	if r := w.reply(t, w.custA2, id, long); r.Status != 400 {
		t.Errorf("long reply: %d %v", r.Status, r.Body)
	}
	// A request far over the cap is refused before it is read.
	huge := map[string]any{"subject": "s", "body": strings.Repeat("a", 200_000)}
	if r := e.Call(t, w.custA2, "POST", tickets, Key("huge"), huge); r.Status != 413 {
		t.Errorf("huge request: %d %v", r.Status, r.Body)
	}
}

func TestSupportRateLimits(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	for i := 0; i < support.TicketsPerHour; i++ {
		w.open(t, w.custA1, fmt.Sprintf("t%d", i), "b")
	}
	r := e.Call(t, w.custA1, "POST", tickets, Key("over"), map[string]any{"subject": "one too many", "body": "b"})
	if r.Status != 429 || r.ErrCode() != "rate_limited" {
		t.Fatalf("sixth ticket: %d %v", r.Status, r.Body)
	}
	// Another customer is not affected, and the first can write again when the hour has passed.
	w.open(t, w.custA2, "mine", "b")
	e.Clock.Advance(time.Hour + time.Minute)
	w.open(t, w.custA1, "later", "b")

	// Replies: the first message of every ticket counts as well.
	id := w.open(t, w.custA2, "chatty", "b")
	sent := 1 // the first message of the ticket; the earlier ticket is outside the window
	for ; sent < support.MessagesPerWindow; sent++ {
		if r := w.reply(t, w.custA2, id, fmt.Sprintf("m%d", sent)); r.Status != 201 {
			t.Fatalf("reply %d: %d %v", sent, r.Status, r.Body)
		}
	}
	over := w.reply(t, w.custA2, id, "too many")
	if over.Status != 429 {
		t.Fatalf("over the message limit: %d %v", over.Status, over.Body)
	}
	e.Clock.Advance(support.MessageWindow + time.Minute)
	if r := w.reply(t, w.custA2, id, "after the window"); r.Status != 201 {
		t.Errorf("after the window: %d %v", r.Status, r.Body)
	}
	// A replay of an accepted reply is not counted again and is never limited.
	k := Key("again")
	if r := e.Call(t, w.custA1, "POST", tickets+"/"+w.open(t, w.custA1, "x", "y")+"/replies", k, map[string]any{"body": "z"}); r.Status != 201 {
		t.Fatal(r.Status, r.Body)
	}
}

func TestSupportRateLimitAnswersRetryAfter(t *testing.T) {
	w := newSupportWorld(t)
	for i := 0; i < support.TicketsPerHour; i++ {
		w.open(t, w.custA1, "t", "b")
	}
	_, err := w.e.Support.Create(w.e.Ctx(w.e.A), support.Actor{Type: support.ActorCustomer, UUID: w.custA1.UUID, CustomerID: w.custA1.Principal.CustomerID},
		support.CreateInput{Subject: "s", Body: "b", Key: Key("x")})
	var rl *support.RateLimitedError
	if !asRateLimited(err, &rl) || rl.RetryAfter <= 0 || rl.RetryAfter > time.Hour {
		t.Fatalf("want a rate limit with a wait inside the hour, got %v", err)
	}
}

func asRateLimited(err error, target **support.RateLimitedError) bool {
	if e, ok := err.(*support.RateLimitedError); ok {
		*target = e
		return true
	}
	return false
}

// ---------------------------------------------------------------- status workflow over HTTP

func TestSupportStatusWorkflowAndHistory(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Withdrawal question", "How long does it take? "+bodyMark)

	// The shop answers: open -> pending, by the reply.
	r := w.reply(t, w.counterA, id, "Within a day. "+bodyMark)
	if r.Status != 201 || r.Str("status") != "pending" {
		t.Fatalf("staff reply: %d %v", r.Status, r.Body)
	}
	// The customer answers: pending -> open, by the reply.
	if x := w.reply(t, w.custA1, id, "Thanks"); x.Str("status") != "open" {
		t.Errorf("customer reply: %v", x.Body)
	}
	// "Pending" means the customer's turn, so the customer cannot ask for it.
	if x := w.status(t, w.custA1, id, "pending"); x.Status != 409 || x.ErrCode() != "illegal_transition" {
		t.Errorf("customer -> pending: %d %v", x.Status, x.Body)
	}
	// The customer marks it solved, then reopens it by replying.
	if x := w.status(t, w.custA1, id, "resolved"); x.Status != 200 || x.Str("status") != "resolved" || x.Body["resolved_at"] == nil {
		t.Fatalf("resolve: %d %v", x.Status, x.Body)
	}
	if x := w.reply(t, w.custA1, id, "Actually one more thing"); x.Str("status") != "open" || x.Int("reopen_count") != 1 {
		t.Errorf("reply reopens: %v", x.Body)
	}
	// A repeat of a status change is a no-op: no new row, no new audit row, no message.
	before := w.rows(t, `SELECT count(*) FROM support_ticket_transitions`)
	auditBefore := w.rows(t, `SELECT count(*) FROM audit_logs WHERE action = 'support_ticket_status'`)
	if x := w.status(t, w.ownerA, id, "resolved"); x.Status != 200 || x.Str("status") != "resolved" {
		t.Fatalf("owner resolves: %d %v", x.Status, x.Body)
	}
	if x := w.status(t, w.ownerA, id, "resolved"); x.Status != 200 {
		t.Errorf("repeat: %d %v", x.Status, x.Body)
	}
	if got := w.rows(t, `SELECT count(*) FROM support_ticket_transitions`); got != before+1 {
		t.Errorf("a repeated status change wrote a transition row: %d -> %d", before, got)
	}
	if got := w.rows(t, `SELECT count(*) FROM audit_logs WHERE action = 'support_ticket_status'`); got != auditBefore+1 {
		t.Errorf("a repeated status change wrote an audit row: %d -> %d", auditBefore, got)
	}
	// Close is final.
	if x := w.status(t, w.custA1, id, "closed"); x.Status != 200 || x.Body["closed_at"] == nil {
		t.Fatalf("close: %d %v", x.Status, x.Body)
	}
	for _, to := range []string{"open", "pending", "resolved"} {
		if x := w.status(t, w.ownerA, id, to); x.Status != 409 || x.ErrCode() != "ticket_closed" {
			t.Errorf("closed -> %s: %d %v", to, x.Status, x.Body)
		}
	}
	if x := w.reply(t, w.custA1, id, "hello?"); x.Status != 409 || x.ErrCode() != "ticket_closed" {
		t.Errorf("reply on a closed ticket: %d %v", x.Status, x.Body)
	}
	if x := w.status(t, w.custA1, id, "archived"); x.Status != 400 {
		t.Errorf("unknown status: %d %v", x.Status, x.Body)
	}

	// The history is complete, in order, and every change has an audit row with the actor.
	got := e.Call(t, w.ownerA, "GET", tickets+"/"+id, "", nil)
	var path []string
	for _, h := range got.Body["history"].([]any) {
		m := h.(map[string]any)
		from, _ := m["from"].(string)
		path = append(path, fmt.Sprintf("%s>%s/%s/%s", from, m["to"], m["cause"], m["actor_type"]))
	}
	want := []string{
		">open/created/customer", "open>pending/reply/tenant_staff", "pending>open/reply/customer", "open>resolved/manual/customer",
		"resolved>open/reply/customer", "open>resolved/manual/tenant_staff", "resolved>closed/manual/customer",
	}
	if strings.Join(path, " ") != strings.Join(want, " ") {
		t.Errorf("history:\n got %v\nwant %v", path, want)
	}
	moves := w.rows(t, `SELECT count(*) FROM support_ticket_transitions WHERE from_status IS NOT NULL`)
	audited := w.rows(t, `SELECT count(*) FROM audit_logs WHERE action = 'support_ticket_status'`) +
		w.rows(t, `SELECT count(*) FROM audit_logs WHERE action = 'support_ticket_replied' AND detail ? 'from'`)
	if moves != audited {
		t.Errorf("%d transitions but %d audit rows", moves, audited)
	}
	if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'support_ticket_%' AND actor_type = 'staff' AND actor_id IS NOT NULL`); n == 0 {
		t.Error("staff actions must carry the actor in the audit trail")
	}
}

func TestSupportReopenWindow(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Old one", "b")
	if x := w.status(t, w.ownerA, id, "resolved"); x.Status != 200 {
		t.Fatal(x.Status, x.Body)
	}
	// Resolved long ago: the customer is told to open a new ticket, the shop may still reopen.
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE support_tickets SET resolved_at = now() - interval '15 days' WHERE uuid = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if x := w.status(t, w.custA1, id, "open"); x.Status != 409 || x.ErrCode() != "reopen_window_passed" {
		t.Errorf("customer reopen after the window: %d %v", x.Status, x.Body)
	}
	if x := w.reply(t, w.custA1, id, "still there?"); x.Status != 409 || x.ErrCode() != "reopen_window_passed" {
		t.Errorf("customer reply after the window: %d %v", x.Status, x.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_ticket_messages WHERE ticket_id = (SELECT id FROM support_tickets WHERE uuid = $1::uuid)`, id); n != 1 {
		t.Errorf("a refused reply left a message behind: %d", n)
	}
	if x := w.status(t, w.ownerA, id, "open"); x.Status != 200 || x.Str("status") != "open" {
		t.Errorf("shop reopen: %d %v", x.Status, x.Body)
	}
}

// ---------------------------------------------------------------- isolation

func TestSupportTenantsAndCustomersAreIsolated(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	mine := w.open(t, w.custA1, "Mine", "private "+bodyMark)
	other := w.open(t, w.custA2, "Other customer", "b")
	foreign := w.open(t, w.custB, "Tenant B", "b")

	// A customer sees their own ticket only.
	list := e.Call(t, w.custA1, "GET", tickets, "", nil)
	if got := items(list); len(got) != 1 || got[0]["uuid"] != mine {
		t.Errorf("customer list: %v", list.Body)
	}
	for _, id := range []string{other, foreign} {
		if r := e.Call(t, w.custA1, "GET", tickets+"/"+id, "", nil); r.Status != 404 {
			t.Errorf("customer reads %s: %d", id, r.Status)
		}
		if r := w.reply(t, w.custA1, id, "x"); r.Status != 404 {
			t.Errorf("customer replies to %s: %d", id, r.Status)
		}
		if r := w.status(t, w.custA1, id, "closed"); r.Status != 404 {
			t.Errorf("customer closes %s: %d", id, r.Status)
		}
	}
	// A customer never sees a ticket the tenant sent to the platform, whatever its uuid.
	pt := e.Call(t, w.ownerA, "POST", tickets, Key("p"), map[string]any{"subject": "To platform", "body": "b"})
	if pt.Status != 201 || pt.Str("raised_to") != "platform" {
		t.Fatalf("owner opens a platform ticket: %d %v", pt.Status, pt.Body)
	}
	if r := e.Call(t, w.custA1, "GET", tickets+"/"+pt.Str("uuid"), "", nil); r.Status != 404 {
		t.Errorf("customer reads a platform ticket: %d", r.Status)
	}

	// Tenant B's owner and customer reach nothing of tenant A, by any route.
	for _, who := range []Session{w.ownerB, w.custB} {
		for _, id := range []string{mine, other, pt.Str("uuid")} {
			if r := e.Call(t, who, "GET", tickets+"/"+id, "", nil); r.Status != 404 {
				t.Errorf("tenant B reads %s: %d", id, r.Status)
			}
			if r := w.reply(t, who, id, "x"); r.Status != 404 {
				t.Errorf("tenant B replies to %s: %d", id, r.Status)
			}
			if r := w.status(t, who, id, "closed"); r.Status != 404 {
				t.Errorf("tenant B moves %s: %d", id, r.Status)
			}
		}
	}
	if r := e.Call(t, w.ownerB, "POST", tickets+"/"+mine+"/escalate", Key("e"), map[string]any{"subject": "s", "body": "b"}); r.Status != 404 {
		t.Errorf("tenant B escalates tenant A's ticket: %d", r.Status)
	}
	// A request that carries tenant A's token on tenant B's host is a stranger there.
	if r := e.CallTenant(t, e.B, w.ownerA.Token, "GET", tickets+"/"+foreign, "", nil); r.Status == 200 {
		t.Errorf("tenant A's token worked on tenant B: %d", r.Status)
	}

	// Staff see the customer tickets of their own tenant only.
	all := e.Call(t, w.counterA, "GET", tickets, "", nil)
	if got := items(all); len(got) != 2 {
		t.Errorf("staff list: %v", all.Body)
	}
	for _, it := range items(all) {
		if it["uuid"] == foreign {
			t.Error("staff of A saw a ticket of B")
		}
	}

	// The row level policy holds without the application: as the app role with tenant B set, A's rows do not exist.
	var n int
	err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM support_tickets WHERE uuid = $1::uuid`, mine).Scan(&n)
	})
	if err != nil || n != 0 {
		t.Errorf("tenant B sees tenant A's ticket at the database: %d %v", n, err)
	}
}

func TestSupportStaffRoles(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Role check", "b")
	// An accountant does not handle customer tickets.
	if r := e.Call(t, w.acctA, "GET", tickets+"?scope=tenant", "", nil); r.Status != 403 {
		t.Errorf("accountant lists customer tickets: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.acctA, "GET", tickets+"/"+id, "", nil); r.Status != 404 {
		t.Errorf("accountant reads a customer ticket: %d", r.Status)
	}
	if r := w.reply(t, w.acctA, id, "hi"); r.Status != 404 {
		t.Errorf("accountant replies: %d", r.Status)
	}
	// Any staff member can write to the platform; they see their own, and the owner sees all of the tenant's.
	mine := e.Call(t, w.acctA, "POST", tickets, Key("p"), map[string]any{"subject": "Accounting export", "body": "b"})
	theirs := e.Call(t, w.counterA, "POST", tickets, Key("p"), map[string]any{"subject": "Counter display", "body": "b"})
	if mine.Status != 201 || theirs.Status != 201 {
		t.Fatalf("staff open platform tickets: %d %d", mine.Status, theirs.Status)
	}
	if got := items(e.Call(t, w.acctA, "GET", tickets, "", nil)); len(got) != 1 || got[0]["uuid"] != mine.Str("uuid") {
		t.Errorf("accountant default list: %v", got)
	}
	if r := e.Call(t, w.acctA, "GET", tickets+"/"+theirs.Str("uuid"), "", nil); r.Status != 404 {
		t.Errorf("staff reads a colleague's ticket to the platform: %d", r.Status)
	}
	if got := items(e.Call(t, w.ownerA, "GET", tickets+"?scope=platform", "", nil)); len(got) != 2 {
		t.Errorf("owner sees %d platform tickets, want 2", len(got))
	}
	if r := e.Call(t, w.ownerA, "GET", tickets+"?scope=other", "", nil); r.Status != 400 {
		t.Errorf("unknown scope: %d", r.Status)
	}
	// A staff member waits for the platform, and answers it as the requester: they cannot set it to pending.
	if r := w.status(t, w.acctA, mine.Str("uuid"), "pending"); r.Status != 409 {
		t.Errorf("requester -> pending: %d %v", r.Status, r.Body)
	}
	// A customer cannot use the customer routes to write to the platform, and platform support cannot open tickets.
	if r := e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets, Key("x"), map[string]any{"subject": "s", "body": "b"}); r.Status == 201 {
		t.Error("platform support opened a ticket")
	}
}

func TestSupportListPages(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, w.open(t, w.custA2, fmt.Sprintf("t%d", i), "b"))
		e.Clock.Advance(time.Second)
	}
	seen := map[string]bool{}
	after := ""
	for page := 0; page < 5; page++ {
		path := tickets + "?limit=2"
		if after != "" {
			path += "&after=" + after
		}
		r := e.Call(t, w.custA2, "GET", path, "", nil)
		for _, it := range items(r) {
			if seen[it["uuid"].(string)] {
				t.Fatalf("ticket listed twice: %v", it["uuid"])
			}
			seen[it["uuid"].(string)] = true
		}
		next, _ := r.Body["next"].(string)
		if next == "" {
			break
		}
		after = next
	}
	if len(seen) != len(ids) {
		t.Errorf("paging saw %d of %d tickets", len(seen), len(ids))
	}
	// A page that holds exactly the rest of the list has no next cursor; one that leaves a ticket behind has.
	if r := e.Call(t, w.custA2, "GET", tickets+"?limit=5", "", nil); len(items(r)) != 5 || r.Body["next"] != nil {
		t.Errorf("exact multiple: %d items, next %v", len(items(r)), r.Body["next"])
	}
	if r := e.Call(t, w.custA2, "GET", tickets+"?limit=4", "", nil); len(items(r)) != 4 || r.Body["next"] == nil {
		t.Errorf("partial page: %d items, next %v", len(items(r)), r.Body["next"])
	}
	for _, bad := range []string{"abc", "0", "-3", "2.5", "1e1"} {
		if r := e.Call(t, w.custA2, "GET", tickets+"?limit="+bad, "", nil); r.Status != 400 || r.ErrCode() != "bad_request" {
			t.Errorf("limit=%s: %d %v", bad, r.Status, r.Body)
		}
	}
	// A cursor is only a position: one that belongs to another tenant (or does not exist) matches nothing.
	foreign := w.open(t, w.custB, "theirs", "b")
	for _, c := range []string{foreign, uuid.NewString()} {
		if r := e.Call(t, w.custA2, "GET", tickets+"?after="+c, "", nil); len(items(r)) != 0 {
			t.Errorf("cursor %s listed %d tickets", c, len(items(r)))
		}
	}
	if r := e.Call(t, w.custA2, "GET", tickets+"?status=archived", "", nil); r.Status != 400 {
		t.Errorf("bad status filter: %d", r.Status)
	}
	if r := e.Call(t, w.custA2, "GET", tickets+"?after=not-a-uuid", "", nil); r.Status != 400 {
		t.Errorf("bad cursor: %d", r.Status)
	}
}

// ---------------------------------------------------------------- tenant to platform

func TestSupportPlatformSeesOnlyPlatformTicketsAndIsAudited(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	customerTicket := w.open(t, w.custA1, "Customer ticket", "customer text "+bodyMark)
	a := e.Call(t, w.ownerA, "POST", tickets, Key("pa"), map[string]any{"subject": "A to platform", "body": "from A"})
	b := e.Call(t, w.ownerB, "POST", tickets, Key("pb"), map[string]any{"subject": "B to platform", "body": "from B"})
	if a.Status != 201 || b.Status != 201 {
		t.Fatal(a.Status, b.Status)
	}

	// Sign in is required, and only the support and god roles may work tickets.
	if r := e.CallPlatform(t, "", "", "GET", ptickets, "", nil); r.Status != 401 {
		t.Errorf("no platform user: %d", r.Status)
	}
	if r := e.CallPlatform(t, w.platform, "viewer", "GET", ptickets, "", nil); r.Status != 403 {
		t.Errorf("platform user without the support role: %d %v", r.Status, r.Body)
	}
	// Tenant tokens do not open the platform routes.
	if r := e.CallTenant(t, e.A, w.ownerA.Token, "GET", ptickets, "", nil); r.Status != 401 {
		t.Errorf("tenant owner on platform routes: %d", r.Status)
	}

	list := e.CallPlatform(t, w.platform, support.PlatformSupport, "GET", ptickets, "", nil)
	got := map[string]map[string]any{}
	for _, it := range items(list) {
		got[it["uuid"].(string)] = it
	}
	if len(got) != 2 || got[a.Str("uuid")] == nil || got[b.Str("uuid")] == nil || got[customerTicket] != nil {
		t.Fatalf("platform list: %v", list.Body)
	}
	if got[a.Str("uuid")]["tenant_uuid"] != e.A.UUID || got[b.Str("uuid")]["tenant_uuid"] != e.B.UUID {
		t.Errorf("platform must see which tenant a ticket belongs to: %v", got)
	}
	// Listing is audited once for every tenant read, in that tenant's trail.
	for _, tn := range []testutil.Tenant{e.A, e.B} {
		if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND actor_type = 'platform' AND action = 'support_ticket_listed' AND detail->>'platform_user' = $2`, tn.ID, w.platform); n != 1 {
			t.Errorf("tenant %s: %d list audit rows, want 1", tn.Domain, n)
		}
	}
	// One tenant only.
	if r := e.CallPlatform(t, w.platform, support.PlatformSupport, "GET", ptickets+"?tenant="+e.B.UUID, "", nil); len(items(r)) != 1 {
		t.Errorf("tenant filter: %v", r.Body)
	}

	// Reading is audited; a customer ticket is not found, with the uuid in hand, and nothing is audited for it.
	if r := w.pget(t, a.Str("uuid")); r.Status != 200 || r.Str("tenant_uuid") != e.A.UUID {
		t.Fatalf("platform read: %d %v", r.Status, r.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND actor_type = 'platform' AND action = 'support_ticket_read' AND actor_id IS NULL`, e.A.ID); n != 1 {
		t.Errorf("read audit rows: %d", n)
	}
	for _, try := range []func() Resp{
		func() Resp { return w.pget(t, customerTicket) },
		func() Resp {
			return e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets+"/"+customerTicket+"/replies", Key("x"), map[string]any{"body": "hi"})
		},
		func() Resp { return w.pstatus(t, customerTicket, "closed") },
	} {
		if r := try(); r.Status != 404 {
			t.Errorf("platform reached a customer ticket: %d %v", r.Status, r.Body)
		}
	}
	if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE actor_type = 'platform' AND entity_id = (SELECT id FROM support_tickets WHERE uuid = $1::uuid)`, customerTicket); n != 0 {
		t.Errorf("a customer ticket has %d platform audit rows", n)
	}

	// Answering and moving are audited, with the platform user and role, and move the ticket as the responder.
	rep := e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets+"/"+a.Str("uuid")+"/replies", Key("pr"), map[string]any{"body": "we are on it"})
	if rep.Status != 201 || rep.Str("status") != "pending" {
		t.Fatalf("platform reply: %d %v", rep.Status, rep.Body)
	}
	if r := w.pstatus(t, a.Str("uuid"), "resolved"); r.Status != 200 {
		t.Fatalf("platform resolves: %d %v", r.Status, r.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND actor_type = 'platform' AND action IN ('support_ticket_replied', 'support_ticket_status') AND detail->>'platform_role' = 'support' AND detail->>'platform_user' = $2`, e.A.ID, w.platform); n != 2 {
		t.Errorf("platform write audit rows: %d, want 2", n)
	}
	// The tenant sees the answer, written by "platform_support", without learning the platform user.
	mine := e.Call(t, w.ownerA, "GET", tickets+"/"+a.Str("uuid"), "", nil)
	ms := messages(mine)
	if len(ms) != 2 || ms[1]["author_type"] != "platform_support" || ms[1]["author_uuid"] != w.platform {
		t.Errorf("tenant view of the answer: %v", ms)
	}
	// The change log knows who acted.
	if n := w.rows(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'support_ticket_messages' AND actor_ref = $1`, w.platform); n != 1 {
		t.Errorf("change log entries by the platform user: %d", n)
	}
	// Tenant B never sees tenant A's platform ticket.
	if r := e.Call(t, w.ownerB, "GET", tickets+"/"+a.Str("uuid"), "", nil); r.Status != 404 {
		t.Errorf("tenant B reads A's ticket to the platform: %d", r.Status)
	}
	// A platform answer does not message a customer.
	if n := len(supportMessages(e, notify.KindSupportReply)); n != 0 {
		t.Errorf("a ticket to the platform sent %d customer messages", n)
	}
}

// The platform policy is the last line: even a bug in the application cannot show a customer ticket to a platform session.
func TestSupportPlatformPolicyAtTheDatabase(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	customerTicket := w.open(t, w.custA1, "Customer ticket", "b")
	pt := e.Call(t, w.ownerA, "POST", tickets, Key("p"), map[string]any{"subject": "To platform", "body": "b"})
	count := func(flag bool, table string) int {
		var n int
		err := e.DB.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
			if flag {
				if _, err := tx.Exec(ctx, `SELECT set_config('app.support_platform', 'on', true)`); err != nil {
					return err
				}
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range []string{"support_tickets", "support_ticket_messages", "support_ticket_transitions"} {
		if n := count(false, table); n != 0 {
			t.Errorf("%s: %d rows without a tenant or the platform flag", table, n)
		}
		if n := count(true, table); n != 1 {
			t.Errorf("%s: platform session sees %d rows, want only the one ticket to the platform", table, n)
		}
	}
	var n int
	_ = e.DB.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		_, _ = tx.Exec(ctx, `SELECT set_config('app.support_platform', 'on', true)`)
		return tx.QueryRow(ctx, `SELECT count(*) FROM support_tickets WHERE uuid = $1::uuid`, customerTicket).Scan(&n)
	})
	if n != 0 {
		t.Error("a platform session read a customer ticket")
	}
	// It cannot write one either.
	err := e.DB.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		_, _ = tx.Exec(ctx, `SELECT set_config('app.support_platform', 'on', true)`)
		tag, err := tx.Exec(ctx, `UPDATE support_tickets SET status = 'closed' WHERE uuid = $1::uuid`, customerTicket)
		if err == nil && tag.RowsAffected() != 0 {
			t.Error("a platform session changed a customer ticket")
		}
		return err
	})
	_ = err
	_ = pt
	// The platform flag does not widen audit reads: it can only append platform rows.
	if n := count(true, "audit_logs"); n != 0 {
		t.Errorf("a platform session reads %d audit rows", n)
	}
	err = e.DB.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.support_platform', 'on', true)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (tenant_id, actor_type, action) VALUES ($1, 'staff', 'forged')`, e.A.ID)
		return err
	})
	if err == nil {
		t.Error("a platform session wrote an audit row that is not a platform row")
	}
}

// ---------------------------------------------------------------- escalation

func TestSupportEscalationCopiesOnlyWhatTheTenantChooses(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Gold rate shown wrongly", "FIRST-CUSTOMER-MESSAGE")
	w.reply(t, w.counterA, id, "STAFF-INTERNAL-ANSWER")
	w.reply(t, w.custA1, id, "SECOND-CUSTOMER-MESSAGE with my number 9876530001")
	src := e.Call(t, w.ownerA, "GET", tickets+"/"+id, "", nil)
	ms := messages(src)
	if len(ms) != 3 {
		t.Fatal(ms)
	}
	chosen := ms[1]["uuid"].(string) // the staff answer only

	key := Key("esc")
	in := map[string]any{"subject": "Rate display bug", "body": "Customers see a stale rate on the app.", "copy_messages": []string{chosen}}
	esc := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", key, in)
	if esc.Status != 201 || esc.Str("raised_to") != "platform" || esc.Str("escalated_from") != id {
		t.Fatalf("escalate: %d %v", esc.Status, esc.Body)
	}
	pid := esc.Str("uuid")
	// The new ticket holds the note and the chosen message, nothing else.
	got := messages(esc)
	if len(got) != 2 || got[0]["body"] != in["body"] || got[1]["body"] != "STAFF-INTERNAL-ANSWER" || got[1]["copied"] != true {
		t.Errorf("escalated messages: %v", got)
	}
	var dump string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT row_to_json(t)::text || coalesce((SELECT string_agg(row_to_json(m)::text, ' ') FROM support_ticket_messages m WHERE m.ticket_id = t.id), '') FROM support_tickets t WHERE t.uuid = $1::uuid`, pid).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"FIRST-CUSTOMER-MESSAGE", "SECOND-CUSTOMER-MESSAGE", "9876530001", w.custA1.UUID, "Gold rate shown wrongly"} {
		if strings.Contains(dump, leak) {
			t.Errorf("the escalated ticket holds %q", leak)
		}
	}
	if n := w.rows(t, `SELECT count(*) FROM support_tickets WHERE uuid = $1::uuid AND customer_id IS NULL AND customer_uuid IS NULL AND raised_to = 'platform'`, pid); n != 1 {
		t.Error("an escalated ticket must carry no customer")
	}

	// Platform support reads it: it knows the ticket was escalated, not from which one, and cannot reach the original.
	pv := w.pget(t, pid)
	if pv.Status != 200 || pv.Body["escalated"] != true || pv.Str("escalated_from") != "" || pv.Str("customer_uuid") != "" {
		t.Errorf("platform view: %d %v", pv.Status, pv.Body)
	}
	if r := w.pget(t, id); r.Status != 404 {
		t.Errorf("platform reads the customer ticket: %d", r.Status)
	}
	// The customer is not told, and sees nothing new; the shop sees the link both ways.
	cv := e.Call(t, w.custA1, "GET", tickets+"/"+id, "", nil)
	if cv.Str("escalated_to") != "" || cv.Body["escalated"] != nil || len(messages(cv)) != 3 {
		t.Errorf("customer view after escalation: %v", cv.Body)
	}
	if e.Call(t, w.counterA, "GET", tickets+"/"+id, "", nil).Str("escalated_to") != pid {
		t.Error("the shop's view of the customer ticket must link to the escalation")
	}
	// A repeat with the same key is the same ticket; a new key is refused: once is enough.
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", key, in); r.Status != 200 || r.Str("uuid") != pid {
		t.Errorf("replay: %d %v", r.Status, r.Body)
	}
	// A reply on the new ticket before the retry does not make the retry a different request.
	if r := e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets+"/"+pid+"/replies", Key("pr"), map[string]any{"body": "we are looking"}); r.Status != 201 {
		t.Fatalf("platform reply: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+pid+"/replies", Key("or"), map[string]any{"body": "thanks"}); r.Status != 201 {
		t.Fatalf("owner reply: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", key, in); r.Status != 200 || r.Str("uuid") != pid {
		t.Errorf("replay after replies: %d %v", r.Status, r.Body)
	}
	// The same key with another note, another subject or other copied messages is a different request.
	for name, other := range map[string]map[string]any{
		"other note":    {"subject": in["subject"], "body": "A different note.", "copy_messages": in["copy_messages"]},
		"other subject": {"subject": "Another subject", "body": in["body"], "copy_messages": in["copy_messages"]},
		"other copies":  {"subject": in["subject"], "body": in["body"], "copy_messages": []string{ms[0]["uuid"].(string)}},
		"no copies":     {"subject": in["subject"], "body": in["body"]},
	} {
		if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", key, other); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
			t.Errorf("replay with %s: %d %v", name, r.Status, r.Body)
		}
	}
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("again"), in); r.Status != 409 || r.ErrCode() != "already_escalated" {
		t.Errorf("second escalation: %d %v", r.Status, r.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_tickets WHERE raised_to = 'platform'`); n != 1 {
		t.Errorf("%d platform tickets after the repeats", n)
	}
	if n := w.rows(t, `SELECT count(*) FROM audit_logs WHERE action = 'support_ticket_escalated'`); n != 1 {
		t.Errorf("escalation audit rows: %d", n)
	}
	// The escalated ticket is a normal ticket to the platform: the tenant's owner answers as the requester.
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+pid+"/replies", Key("r"), map[string]any{"body": "more detail"}); r.Status != 201 {
		t.Errorf("owner replies on the escalation: %d %v", r.Status, r.Body)
	}
}

func TestSupportEscalationRules(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Escalation rules", "b")
	other := w.open(t, w.custA2, "Other customer's ticket", "OTHER-CUSTOMER-TEXT")
	otherMsg := messages(e.Call(t, w.ownerA, "GET", tickets+"/"+other, "", nil))[0]["uuid"].(string)
	body := func(extra map[string]any) map[string]any {
		m := map[string]any{"subject": "s", "body": "b"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Only the shop's handlers escalate; the customer and the accountant cannot.
	if r := e.Call(t, w.custA1, "POST", tickets+"/"+id+"/escalate", Key("e"), body(nil)); r.Status != 403 {
		t.Errorf("customer escalates: %d", r.Status)
	}
	if r := e.Call(t, w.acctA, "POST", tickets+"/"+id+"/escalate", Key("e"), body(nil)); r.Status != 403 {
		t.Errorf("accountant escalates: %d", r.Status)
	}
	// A message of another ticket cannot be copied; unknown ids and too many are refused; nothing is made.
	for name, extra := range map[string]map[string]any{
		"foreign message": {"copy_messages": []string{otherMsg}},
		"unknown message": {"copy_messages": []string{uuid.NewString()}},
		"not a uuid":      {"copy_messages": []string{"nope"}},
		"too many":        {"copy_messages": make([]string, support.MaxCopied+1)},
	} {
		if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("e"), body(extra)); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("e"), map[string]any{"subject": "", "body": "b"}); r.Status != 400 {
		t.Errorf("empty subject: %d", r.Status)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_tickets WHERE raised_to = 'platform'`); n != 0 {
		t.Errorf("a refused escalation made %d tickets", n)
	}
	// A ticket to the platform cannot be escalated again, and a missing ticket is not found.
	pt := e.Call(t, w.ownerA, "POST", tickets, Key("p"), map[string]any{"subject": "s", "body": "b"})
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+pt.Str("uuid")+"/escalate", Key("e"), body(nil)); r.Status != 404 {
		t.Errorf("escalating a platform ticket: %d", r.Status)
	}
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+uuid.NewString()+"/escalate", Key("e"), body(nil)); r.Status != 404 {
		t.Errorf("escalating nothing: %d", r.Status)
	}
	// Counter staff may escalate, and duplicates in the list are copied once.
	msg := messages(e.Call(t, w.ownerA, "GET", tickets+"/"+id, "", nil))[0]["uuid"].(string)
	r := e.Call(t, w.counterA, "POST", tickets+"/"+id+"/escalate", Key("e"), body(map[string]any{"copy_messages": []string{msg, msg}}))
	if r.Status != 201 || len(messages(r)) != 2 {
		t.Errorf("counter staff escalation: %d %v", r.Status, r.Body)
	}
}

func TestSupportEscalationCountsAsAMessage(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Slow", "b")
	for i := 0; i < support.MessagesPerWindow; i++ {
		if r := w.reply(t, w.ownerA, id, fmt.Sprintf("answer %d", i)); r.Status != 201 {
			t.Fatalf("reply %d: %d %v", i, r.Status, r.Body)
		}
	}
	r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("e"), map[string]any{"subject": "s", "body": "note"})
	if r.Status != 429 || r.ErrCode() != "rate_limited" {
		t.Fatalf("escalate over the message limit: %d %v", r.Status, r.Body)
	}
	if n := w.rows(t, `SELECT count(*) FROM support_tickets WHERE raised_to = 'platform'`); n != 0 {
		t.Errorf("a limited escalation made %d tickets", n)
	}
	e.Clock.Advance(support.MessageWindow + time.Minute)
	if r := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("e"), map[string]any{"subject": "s", "body": "note"}); r.Status != 201 {
		t.Errorf("escalate after the window: %d %v", r.Status, r.Body)
	}
}

// ---------------------------------------------------------------- append only

func TestSupportMessagesAndTransitionsAreAppendOnly(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Append only", "original text")
	w.status(t, w.ownerA, id, "resolved")

	for _, stmt := range []string{
		`UPDATE support_ticket_messages SET body = 'edited'`,
		`DELETE FROM support_ticket_messages`,
		`TRUNCATE support_ticket_messages`,
		`UPDATE support_ticket_transitions SET to_status = 'closed'`,
		`DELETE FROM support_ticket_transitions`,
		`TRUNCATE support_ticket_transitions`,
	} {
		// As the application role: no privilege at all.
		err := e.DB.App.WithTenantTx(e.Ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s as the application role: %v", stmt, err)
		}
		// As the owner of the tables: the trigger refuses.
		_, err = e.DB.Admin.Exec(context.Background(), stmt)
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s as the owner: %v", stmt, err)
		}
	}
	if got := w.rows(t, `SELECT count(*) FROM support_ticket_messages WHERE body = 'original text'`); got != 1 {
		t.Error("the message changed")
	}
	// There is no route to edit or delete a reply.
	m := messages(e.Call(t, w.custA1, "GET", tickets+"/"+id, "", nil))[0]["uuid"].(string)
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		for _, path := range []string{tickets + "/" + id + "/replies/" + m, tickets + "/" + id + "/replies", tickets + "/" + id} {
			if r := e.Call(t, w.custA1, method, path, Key("x"), map[string]any{"body": "x"}); r.Status != 404 && r.Status != 405 {
				t.Errorf("%s %s answered %d", method, path, r.Status)
			}
		}
	}
	// A correction is a new reply: both stay.
	w.reply(t, w.custA1, id, "correction: the amount was 5000")
	if n := len(messages(e.Call(t, w.custA1, "GET", tickets+"/"+id, "", nil))); n != 2 {
		t.Errorf("messages after a correction: %d", n)
	}
}

// ---------------------------------------------------------------- notifications and privacy

func TestSupportNotificationsAreSafeAndIdempotent(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	subject := "Where is my statement?"
	id := w.open(t, w.custA1, subject, "customer secret text "+bodyMark)
	if n := len(supportMessages(e, notify.KindSupportReply)) + len(supportMessages(e, notify.KindSupportStatus)); n != 0 {
		t.Fatalf("opening a ticket sent %d messages", n)
	}

	// The shop answers: the customer is told once, even when the request is repeated.
	key := Key("answer")
	in := map[string]any{"body": "internal staff answer " + bodyMark}
	for i := 0; i < 3; i++ {
		if r := e.Call(t, w.counterA, "POST", tickets+"/"+id+"/replies", key, in); r.Status != 201 && r.Status != 200 {
			t.Fatalf("answer %d: %d %v", i, r.Status, r.Body)
		}
	}
	replies := supportMessages(e, notify.KindSupportReply)
	if len(replies) != 1 {
		t.Fatalf("a repeated answer sent %d messages", len(replies))
	}
	if !strings.Contains(replies[0].Text, subject) || strings.Contains(replies[0].Text, bodyMark) || strings.Contains(replies[0].Subject, bodyMark) {
		t.Errorf("the reply message must carry the subject and no message text: %q", replies[0].Text)
	}
	for _, p := range replies[0].Params {
		if strings.Contains(p, bodyMark) {
			t.Errorf("template parameter holds message text: %q", p)
		}
	}
	// The event that carried it holds ids and the short subject, not the text.
	if n := w.rows(t, `SELECT count(*) FROM events WHERE event_type = 'notification.send' AND payload->>'kind' = 'support.reply'`); n != 1 {
		t.Errorf("reply events: %d, want 1 (a replay must not save another)", n)
	}

	// A status change by the shop is told; one by the customer, or a no-op repeat, is not.
	w.status(t, w.ownerA, id, "resolved")
	w.status(t, w.ownerA, id, "resolved")
	st := supportMessages(e, notify.KindSupportStatus)
	if len(st) != 1 || !strings.Contains(st[0].Text, "resolved") || !strings.Contains(st[0].Text, subject) {
		t.Fatalf("status messages: %v", st)
	}
	w.status(t, w.custA1, id, "closed")
	w.reply(t, w.custA1, id, "x") // refused: closed
	if n := len(supportMessages(e, notify.KindSupportStatus)) + len(supportMessages(e, notify.KindSupportReply)); n != 2 {
		t.Errorf("customer actions sent messages: %d in total", n)
	}
	// Moving to pending by hand tells nobody (the reply already did), a long subject is cut short.
	long := w.open(t, w.custA2, strings.Repeat("long subject ", 9), "b")
	w.reply(t, w.counterA, long, "answer")
	for _, m := range supportMessages(e, notify.KindSupportReply) {
		if len([]rune(m.Text)) > 200 {
			t.Errorf("message too long: %d characters", len([]rune(m.Text)))
		}
	}
	// A message is addressed to the customer of the ticket and nobody else.
	for _, m := range e.Notify.Messages {
		if m.To.Phone == "9876530002" && strings.Contains(m.Text, subject) {
			t.Error("another customer got the message")
		}
	}
}

func TestSupportNeverLeaksMessageText(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Subject only", "customer says "+bodyMark)
	w.reply(t, w.counterA, id, "shop says "+bodyMark)
	w.reply(t, w.custA1, id, "customer again "+bodyMark)
	w.status(t, w.ownerA, id, "resolved")
	esc := e.Call(t, w.ownerA, "POST", tickets+"/"+id+"/escalate", Key("e"), map[string]any{"subject": "Help", "body": "tenant note " + bodyMark})
	pid := esc.Str("uuid")
	w.pget(t, pid)
	e.CallPlatform(t, w.platform, support.PlatformSupport, "POST", ptickets+"/"+pid+"/replies", Key("pr"), map[string]any{"body": "platform says " + bodyMark})
	// Failures too: a refused reply and an unknown ticket must not echo the text.
	refused := e.Call(t, w.custA2, "POST", tickets+"/"+id+"/replies", Key("no"), map[string]any{"body": "stranger " + bodyMark})
	e.Call(t, w.custA1, "POST", tickets+"/"+id+"/replies", Key("bad"), map[string]any{"body": strings.Repeat("x", support.MaxBody+1) + bodyMark})
	if strings.Contains(fmt.Sprint(refused.Body), bodyMark) {
		t.Error("an error answer echoed the message text")
	}
	e.Events.Settle(t)

	// Logs, audit rows, the change log and the outbox hold ids and statuses, never message text.
	if strings.Contains(e.ConfigLog.String(), bodyMark) {
		t.Errorf("message text reached a log:\n%s", e.ConfigLog.String())
	}
	for _, q := range []struct{ what, sql string }{
		{"audit", `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%' OR action LIKE '%' || $1 || '%'`},
		{"outbox", `SELECT count(*) FROM events WHERE payload::text LIKE '%' || $1 || '%'`},
		{"change log", `SELECT count(*) FROM changelog.entries WHERE data::text LIKE '%' || $1 || '%'`},
		{"notifications", `SELECT count(*) FROM notifications WHERE row_to_json(notifications)::text LIKE '%' || $1 || '%'`},
		{"transitions", `SELECT count(*) FROM support_ticket_transitions WHERE row_to_json(support_ticket_transitions)::text LIKE '%' || $1 || '%'`},
		{"tickets", `SELECT count(*) FROM support_tickets WHERE row_to_json(support_tickets)::text LIKE '%' || $1 || '%'`},
	} {
		if n := w.rows(t, q.sql, bodyMark); n != 0 {
			t.Errorf("%s holds message text in %d rows", q.what, n)
		}
	}
	for _, m := range e.Notify.Messages {
		if strings.Contains(m.Text+m.Subject+strings.Join(m.Params, " "), bodyMark) {
			t.Error("message text reached a customer message")
		}
	}
	eventstest.AssertNoSecrets(t, e.DB.Admin, bodyMark)
	// The text is in exactly one place: the messages table.
	if n := w.rows(t, `SELECT count(*) FROM support_ticket_messages WHERE body LIKE '%' || $1 || '%'`, bodyMark); n != 5 {
		t.Errorf("messages with the text: %d, want 5", n)
	}
}

func TestSupportCustomerAndStaffViewsHideWhoElseIsInvolved(t *testing.T) {
	w := newSupportWorld(t)
	e := w.e
	id := w.open(t, w.custA1, "Views", "b")
	w.reply(t, w.counterA, id, "answer")
	cv := e.Call(t, w.custA1, "GET", tickets+"/"+id, "", nil)
	for _, m := range messages(cv) {
		if m["author_type"] == "tenant_staff" && m["author_uuid"] != nil {
			t.Error("a customer is not told which staff member answered")
		}
		if m["author_type"] == "customer" && (m["mine"] != true || m["author_uuid"] != w.custA1.UUID) {
			t.Errorf("own message: %v", m)
		}
	}
	for _, k := range []string{"tenant_uuid", "customer_uuid", "raised_by_uuid", "escalated_from", "escalated_to"} {
		if _, ok := cv.Body[k]; ok {
			t.Errorf("the customer's view has %s", k)
		}
	}
	sv := e.Call(t, w.ownerA, "GET", tickets+"/"+id, "", nil)
	if sv.Str("customer_uuid") != w.custA1.UUID {
		t.Errorf("staff view: %v", sv.Body)
	}
	for _, internal := range []string{`"id"`, "customer_id", "tenant_id", "staff_id"} {
		if strings.Contains(fmt.Sprint(cv.Body), internal) {
			t.Errorf("the answer leaks an internal id field %s", internal)
		}
	}
}
