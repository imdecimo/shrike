package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM4BulletinsAndScreenIndex(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name='bulletins')`).
		Scan(&exists); err != nil || !exists {
		t.Fatalf("bulletins table missing: %v", err)
	}
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token) VALUES ('m4','screen-4') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	var severity string
	var published bool
	if err := pool.QueryRow(ctx,
		`INSERT INTO bulletins (event_id,title,body,severity)
		 VALUES ($1,'公告','内容','info') RETURNING severity, published_at IS NOT NULL`,
		eventID).Scan(&severity, &published); err != nil {
		t.Fatalf("insert bulletin: %v", err)
	}
	if severity != "info" || published {
		t.Fatalf("bulletins defaults = %s/%v", severity, published)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO bulletins (event_id,title,body,severity) VALUES ($1,'x','y','bogus')`,
		eventID); err == nil {
		t.Fatalf("invalid severity should violate CHECK")
	}
	var idx bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='events_screen_token_idx')`).
		Scan(&idx); err != nil || !idx {
		t.Fatalf("events_screen_token_idx missing: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO events (name,screen_token) VALUES ('m4-dup','screen-4')`); err == nil {
		t.Fatalf("duplicate screen_token should violate unique index")
	}
}
