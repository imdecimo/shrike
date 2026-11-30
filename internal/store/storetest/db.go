package storetest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store"
)

func NewDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	truncate(t, pool)
	t.Cleanup(func() {
		truncate(t, pool)
		pool.Close()
	})
	return pool
}

func truncate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`TRUNCATE anti_cheat_alerts, bulletins, score_adjustments, score_snapshots, flag_submissions, check_results, rounds,
		         jobs, port_allocations, gameboxes, event_staff, team_members, targets, teams, events,
		         sessions, audit_logs, users, settings RESTART IDENTITY CASCADE;
		 INSERT INTO settings (key, value) VALUES ('allow_public_signup', 'true'::jsonb);`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}
