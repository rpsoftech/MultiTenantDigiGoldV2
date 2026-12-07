package db_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Roles belong to the cluster, but advisory locks belong to one database. Test packages each migrate their own
// database, so on a fresh cluster they all try to create digigold_app at once. Migrate must survive that.
//
// The strong version needs a cluster where the role does not exist yet, so it reads TEST_FRESH_CLUSTER_URL: a
// server nothing else has migrated. CI starts a dedicated one and sets REQUIRE_FRESH_CLUSTER=1.
func TestParallelFirstMigrationsOnFreshCluster(t *testing.T) {
	base := os.Getenv("TEST_FRESH_CLUSTER_URL")
	if base == "" {
		if os.Getenv("REQUIRE_FRESH_CLUSTER") != "" {
			t.Fatal("TEST_FRESH_CLUSTER_URL is not set")
		}
		t.Skip("TEST_FRESH_CLUSTER_URL is not set")
	}
	runParallelMigrations(t, base, 12, true)
}

// The same race on the shared test cluster. The role may already exist there, so this proves less, but it needs
// no extra server and still fails when two migrations collide.
func TestParallelMigrationsOnSharedCluster(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	runParallelMigrations(t, base, 12, false)
}

func runParallelMigrations(t *testing.T, base string, n int, wantFresh bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close) // registered first, so it runs after the drops below
	if wantFresh {
		var exists bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'digigold_app')").Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Fatal("digigold_app already exists: the fresh cluster is not fresh, so this run proves nothing")
		}
	}

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, n)
	for i := range names {
		names[i] = "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+names[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, name := range names {
			_, _ = admin.Exec(c, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
		}
	})

	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
		errs  = make([]error, n)
	)
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			du := *u
			du.Path = "/" + name
			p, err := db.Connect(ctx, du.String(), "")
			if err != nil {
				errs[i] = err
				return
			}
			defer p.Close()
			<-start // release every migration at the same moment
			done, err := db.Migrate(ctx, p, osDirFS(t))
			if err == nil && len(done) == 0 {
				err = errors.New("migrate applied nothing on an empty database")
			}
			errs[i] = err
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("migration %d: %v", i, err)
		}
	}
}
