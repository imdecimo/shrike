package store_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/awd-arena/internal/store"
	"github.com/decimo/awd-arena/internal/store/storetest"
)

func TestMigrateCreatesCoreTables(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{"users", "sessions", "audit_logs", "settings"} {
		var exists bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)`, table).Scan(&exists)
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s not created", table)
		}
	}
}

// TestMigrationSeedsPublicSignup uses a throwaway database so the assertion is
// not satisfied by storetest's TRUNCATE + re-seed of the shared database.
func TestMigrationSeedsPublicSignup(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	base, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	dbName := fmt.Sprintf("arena_migrate_%d", time.Now().UnixNano())
	ident := pgx.Identifier{dbName}.Sanitize()

	admin, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open base db: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		admin.Close()
		t.Fatalf("create database %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+ident+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database %s: %v", dbName, err)
		}
		admin.Close()
	})

	childURL := *base
	childURL.Path = "/" + dbName
	childDSN := childURL.String()

	if err := store.Migrate(childDSN); err != nil {
		t.Fatalf("migrate fresh database: %v", err)
	}

	pool, err := store.Open(ctx, childDSN)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(pool.Close)

	var enabled string
	if err := pool.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='allow_public_signup'`).Scan(&enabled); err != nil {
		t.Fatalf("seeded setting: %v", err)
	}
	if enabled != "true" {
		t.Fatalf("allow_public_signup = %s, want true", enabled)
	}
}
