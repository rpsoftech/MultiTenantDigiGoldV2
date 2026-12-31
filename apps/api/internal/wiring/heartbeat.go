package wiring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	workerBeatEvery = time.Minute
	beatTimeout     = 5 * time.Second
)

// newHeartbeat returns a function that calls target to show that job is alive, or nil when target is empty. The call
// is bounded by beatTimeout and a failure is only logged: a heartbeat never fails the job that sends it. The address
// is a secret and is never logged.
func newHeartbeat(target, job string, log *slog.Logger) func(context.Context) {
	if target == "" {
		return nil
	}
	client := &http.Client{Timeout: beatTimeout}
	return func(ctx context.Context) {
		err := func() error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				return errors.New("bad address")
			}
			resp, err := client.Do(req)
			if err != nil {
				// *url.Error repeats the address; keep its cause only.
				var ue *url.Error
				if errors.As(err, &ue) {
					return ue.Err
				}
				return errors.New("request failed")
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			if resp.StatusCode < 200 || resp.StatusCode > 299 {
				return fmt.Errorf("status %d", resp.StatusCode)
			}
			return nil
		}()
		if err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "heartbeat not sent", "job", job, "error", err)
		}
	}
}

// beatWhile calls beat at once and then every interval until ctx ends, each time only when healthy says so.
func beatWhile(ctx context.Context, every time.Duration, healthy func(context.Context) bool, beat func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for ctx.Err() == nil {
		if healthy(ctx) {
			beat(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
