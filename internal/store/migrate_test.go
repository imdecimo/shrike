package store_test

import (
	"context"
	"testing"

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
	var enabled string
	if err := pool.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='allow_public_signup'`).Scan(&enabled); err != nil {
		t.Fatalf("default setting: %v", err)
	}
	if enabled != "true" {
		t.Fatalf("allow_public_signup = %s, want true", enabled)
	}
}
