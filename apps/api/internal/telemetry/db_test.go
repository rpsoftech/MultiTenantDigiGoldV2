package telemetry_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func TestDatabaseSpansHoldNoSQLTextArgumentsOrErrorText(t *testing.T) {
	tdb := testutil.NewDB(t)
	c := otlptest.Start(t)
	ctx := context.Background()
	pool, err := db.Connect(ctx, tdb.URL, "", db.WithTracer(c.Telemetry.DBTracer()))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	raw := pool.Raw()

	var s string
	if err := raw.QueryRow(ctx, "SELECT 'polled-literal'").Scan(&s); err != nil { // no parent: no span
		t.Fatal(err)
	}
	pctx, parent := c.Telemetry.Tracer().Start(ctx, "parent")
	if err := raw.QueryRow(pctx, "-- name: FindThing :one\nSELECT $1::text || 'inline-literal'", "+919876543210").Scan(&s); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(pctx, "SELECT $1::int", "not-a-number-ABCDE1234F"); err == nil {
		t.Fatal("want an error")
	}
	if _, err := raw.Exec(pctx, "SELECT CAST('quoted-in-error' AS int)"); err == nil {
		t.Fatal("want an error")
	}
	if err := raw.QueryRow(pctx, "SELECT 1 WHERE false").Scan(new(int)); err != pgx.ErrNoRows {
		t.Fatal(err)
	}
	if err := raw.QueryRow(pctx, "VALUES ('unknown-verb-literal'::text)").Scan(&s); err != nil {
		t.Fatal(err)
	}
	parent.End()
	c.Telemetry.Shutdown()

	names := map[string]int{}
	var codes []string
	errored := 0
	for _, sp := range c.Spans() {
		names[sp.Name]++
		if sp.Status.GetCode() != 0 {
			errored++
		}
		for _, a := range sp.Attributes {
			if a.Key == "db.response.status_code" {
				codes = append(codes, a.Value.GetStringValue())
			}
		}
	}
	if names["db FindThing"] != 1 || names["db select"] < 2 {
		t.Errorf("span names: %v", names)
	}
	if len(c.Spans()) != 6 || names["db statement"] != 1 { // the parent and the five statements under it
		t.Errorf("spans: %v", names)
	}
	if len(codes) == 0 || codes[0] != "22P02" || errored == 0 {
		t.Errorf("want the SQLSTATE of the failures, got %v (%d failed spans)", codes, errored)
	}
	for _, bad := range []string{"polled-literal", "inline-literal", "9876543210", "ABCDE1234F", "quoted-in-error", "unknown-verb-literal"} {
		if strings.Contains(c.Raw(), bad) {
			t.Errorf("%q reached the collector", bad)
		}
	}
}
