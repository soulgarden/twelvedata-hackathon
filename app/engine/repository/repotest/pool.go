// Package repotest provides isolated PostgreSQL schemas for integration tests.
package repotest

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	//go:embed create_schema.sql
	createSchemaSQL string

	//go:embed drop_schema.sql
	dropSchemaSQL string
)

// NewPool creates an empty schema for this test and drops it after all test
// connections close. Callers apply migrations on the returned pool.
func NewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	const (
		databaseURLEnv       = "TEST_DATABASE_URL"
		schemaPrefix         = "engine_test_"
		searchPathParam      = "search_path"
		applicationNameParam = "application_name"
	)
	url := os.Getenv(databaseURLEnv)
	if url == "" {
		t.Skipf("set %s to run PostgreSQL integration tests", databaseURLEnv)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("invalid %s", databaseURLEnv)
	}
	admin, err := pgx.ConnectConfig(t.Context(), cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatalf("cannot connect to %s", databaseURLEnv)
	}
	t.Cleanup(func() {
		if err := admin.Close(context.Background()); err != nil {
			t.Errorf("close schema connection: %v", err)
		}
	})

	name := schemaPrefix + strings.ToLower(rand.Text())
	schema := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(t.Context(), fmt.Sprintf(createSchemaSQL, schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, fmt.Sprintf(dropSchemaSQL, schema)); err != nil {
			t.Errorf("drop schema %s: %v", name, err)
		}
	})

	cfg.ConnConfig.RuntimeParams[searchPathParam] = name
	cfg.ConnConfig.RuntimeParams[applicationNameParam] = name
	cfg.MaxConns = max(cfg.MaxConns, 6) // concurrent writer, three waiters and observers
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal("cannot open test pool")
	}
	t.Cleanup(pool.Close)
	return pool
}
