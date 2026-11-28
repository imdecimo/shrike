package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM1TablesAndDefaults(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{"events", "event_staff", "teams", "team_members", "targets"} {
		var exists bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name=$1)`,
			table).Scan(&exists); err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s missing", table)
		}
	}
	var status string
	var duration int
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('e', 'tok') RETURNING status, round_duration_seconds`).
		Scan(&status, &duration); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if status != "draft" || duration != 300 {
		t.Fatalf("defaults = %s/%d, want draft/300", status, duration)
	}
	var hasEventID bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='audit_logs' AND column_name='event_id')`).
		Scan(&hasEventID); err != nil || !hasEventID {
		t.Fatalf("audit_logs.event_id missing: %v", err)
	}
}
