package backup

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRunLoopReportsOnlyCleanPasses(t *testing.T) {
	for name, dumpErr := range map[string]error{"clean": nil, "failed": errors.New("dump failed")} {
		t.Run(name, func(t *testing.T) {
			s, _, dump, _ := newService(t, time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC))
			dump.Err = dumpErr
			ctx, cancel := context.WithCancel(context.Background())
			// The loop makes one pass at once and returns, because ctx has ended by then.
			cancel()
			reported := 0
			s.AfterBackup = func(context.Context) { reported++ }
			s.RunLoop(ctx, time.Hour)
			want := 1
			if dumpErr != nil {
				want = 0
			}
			if reported != want {
				t.Fatalf("reported %d, want %d", reported, want)
			}
		})
	}
}
