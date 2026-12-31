package sendlimit_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
)

func newLimiter(t *testing.T, max int) (*sendlimit.Limiter, *time.Time) {
	t.Helper()
	url, _ := eventstest.RedisURL(t)
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	rc := redis.NewClient(opts)
	t.Cleanup(func() { _ = rc.Close() })
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	return &sendlimit.Limiter{Client: rc, Prefix: t.Name() + time.Now().String() + ":", Window: time.Hour, Max: max,
		PerKind: map[string]int{notify.KindOTPLogin: max}, Now: func() time.Time { return now }}, &now
}

func take(t *testing.T, l *sendlimit.Limiter, tenant int64, kind string, ch notify.Channel, id string) sendlimit.Decision {
	t.Helper()
	d, err := l.Take(context.Background(), tenant, kind, ch, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOverTheLimitIsRefusedAndAlertedOnce(t *testing.T) {
	l, _ := newLimiter(t, 2)
	wa := notify.ChannelWhatsApp
	for _, id := range []string{"a", "b"} {
		if d := take(t, l, 1, notify.KindSIPReminder, wa, id); !d.Send || d.Alert {
			t.Fatalf("%s: %+v", id, d)
		}
	}
	if d := take(t, l, 1, notify.KindSIPReminder, wa, "c"); d.Send || !d.Alert || d.Max != 2 {
		t.Fatalf("first over: %+v", d)
	}
	if d := take(t, l, 1, notify.KindSIPReminder, wa, "d"); d.Send || d.Alert {
		t.Fatalf("second over: %+v", d)
	}
	// A repeated try of a counted message is not counted again.
	if d := take(t, l, 1, notify.KindSIPReminder, wa, "a"); !d.Send || d.Alert {
		t.Fatalf("retry: %+v", d)
	}
}

func TestEachTenantKindAndChannelHasItsOwnCount(t *testing.T) {
	l, _ := newLimiter(t, 1)
	take(t, l, 1, notify.KindSIPReminder, notify.ChannelWhatsApp, "a")
	for name, d := range map[string]sendlimit.Decision{
		"tenant":  take(t, l, 2, notify.KindSIPReminder, notify.ChannelWhatsApp, "b"),
		"kind":    take(t, l, 1, notify.KindSIPFailed, notify.ChannelWhatsApp, "c"),
		"channel": take(t, l, 1, notify.KindSIPReminder, notify.ChannelEmail, "d"),
	} {
		if !d.Send {
			t.Errorf("another %s was refused", name)
		}
	}
}

func TestTheWindowRolls(t *testing.T) {
	l, now := newLimiter(t, 1)
	take(t, l, 1, notify.KindOTPLogin, notify.ChannelWhatsApp, "a")
	*now = now.Add(59 * time.Minute)
	if d := take(t, l, 1, notify.KindOTPLogin, notify.ChannelWhatsApp, "b"); d.Send {
		t.Fatal("sent inside the window")
	}
	*now = now.Add(2 * time.Minute)
	if d := take(t, l, 1, notify.KindOTPLogin, notify.ChannelWhatsApp, "c"); !d.Send {
		t.Fatal("refused after the window passed")
	}
}

func TestEssentialMessagesGoOutOverTheLimit(t *testing.T) {
	l, _ := newLimiter(t, 1)
	for _, kind := range []string{notify.KindOTPCounterCredit, notify.KindOTPWithdrawal, notify.KindReceiptCounterCredit,
		notify.KindReceiptWithdrawal, notify.KindPurchaseCompleted, notify.KindPurchaseRefunded, notify.KindSIPExecuted} {
		take(t, l, 1, kind, notify.ChannelWhatsApp, "a")
		if d := take(t, l, 1, kind, notify.ChannelWhatsApp, "b"); !d.Send || !d.Alert {
			t.Errorf("%s: %+v", kind, d)
		}
	}
	for _, kind := range []string{notify.KindOTPLogin, notify.KindSIPReminder, notify.KindSIPFailed, notify.KindSIPCancelled,
		notify.KindKYCVerified, notify.KindKYCRejected, notify.KindSupportReply, notify.KindSupportStatus} {
		if sendlimit.Essential(kind) {
			t.Errorf("%s is essential", kind)
		}
	}
}

func TestLoginCodesHaveALowerDefault(t *testing.T) {
	l, _ := newLimiter(t, 1)
	l.Max, l.PerKind = 0, nil
	if d := take(t, l, 1, notify.KindOTPLogin, notify.ChannelWhatsApp, "a"); d.Max != sendlimit.DefaultLoginMax {
		t.Fatalf("login max %d", d.Max)
	}
	if d := take(t, l, 1, notify.KindSIPReminder, notify.ChannelWhatsApp, "a"); d.Max != sendlimit.DefaultMax {
		t.Fatalf("max %d", d.Max)
	}
}

func TestMessagesAreSentWhenTheCountCannotBeRead(t *testing.T) {
	rc := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = rc.Close() })
	d, err := (&sendlimit.Limiter{Client: rc}).Take(context.Background(), 1, notify.KindSIPReminder, notify.ChannelWhatsApp, "a")
	if err == nil || !d.Send || d.Alert {
		t.Fatalf("%+v %v", d, err)
	}
	var none *sendlimit.Limiter
	if d, err := none.Take(context.Background(), 1, notify.KindOTPLogin, notify.ChannelWhatsApp, "a"); err != nil || !d.Send {
		t.Fatalf("nil limiter: %+v %v", d, err)
	}
}

func TestMessagesWithoutAnIDAreEachCounted(t *testing.T) {
	l, _ := newLimiter(t, 2)
	for i, want := range []bool{true, true, false} {
		if d := take(t, l, 1, notify.KindSIPReminder, notify.ChannelWhatsApp, ""); d.Send != want {
			t.Fatalf("message %d: %+v", i+1, d)
		}
	}
}

func TestTheLimitHoldsForMessagesAtTheSameTime(t *testing.T) {
	const max, total = 20, 100
	l, _ := newLimiter(t, max)
	var (
		wg            sync.WaitGroup
		mu            sync.Mutex
		sent, alerted int
		start         = make(chan struct{})
	)
	for i := range total {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			d, err := l.Take(context.Background(), 1, notify.KindSIPReminder, notify.ChannelWhatsApp, strconv.Itoa(i))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			if d.Send {
				sent++
			}
			if d.Alert {
				alerted++
			}
		}()
	}
	close(start)
	wg.Wait()
	if sent != max || alerted != 1 {
		t.Fatalf("%d sent and %d alerts for a limit of %d", sent, alerted, max)
	}
}

func TestAGivenBackAlertIsRaisedByTheRetry(t *testing.T) {
	// A refused message and an essential one that was sent over the limit.
	for _, kind := range []string{notify.KindSIPReminder, notify.KindSIPExecuted} {
		l, _ := newLimiter(t, 1)
		wa := notify.ChannelWhatsApp
		take(t, l, 1, kind, wa, "a")
		first := take(t, l, 1, kind, wa, "b")
		if !first.Alert {
			t.Fatalf("%s: %+v", kind, first)
		}
		if err := l.Rearm(context.Background(), 1, kind, wa); err != nil {
			t.Fatal(err)
		}
		if d := take(t, l, 1, kind, wa, "b"); d != first {
			t.Fatalf("%s retry: %+v, first %+v", kind, d, first)
		}
	}
}
