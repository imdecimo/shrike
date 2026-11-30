package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM5BAlertsAndSubmissionIP(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token) VALUES ('m5b','screen-m5b') RETURNING id`,
	).Scan(&eventID); err != nil {
		t.Fatalf("event: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject, detail)
		 VALUES ($1,'shared_flag','flag:1:2','{"teams":3}'::jsonb)`, eventID); err != nil {
		t.Fatalf("alert insert: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject) VALUES ($1,'shared_flag','flag:1:2')`,
		eventID); err == nil {
		t.Fatalf("duplicate alert should violate UNIQUE")
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO anti_cheat_alerts (event_id, rule, subject) VALUES ($1,'bogus','x')`,
		eventID); err == nil {
		t.Fatalf("invalid rule should violate CHECK")
	}
	var hasIP bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema='public' AND table_name='flag_submissions' AND column_name='ip')`,
	).Scan(&hasIP); err != nil || !hasIP {
		t.Fatalf("flag_submissions.ip missing: %v", err)
	}
}
