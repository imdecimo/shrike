package store_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM2TablesAndDefaults(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()

	for _, table := range []string{"gameboxes", "port_allocations", "jobs"} {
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

	var eventID, teamID, targetID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('m2', 'tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id, name, invite_code) VALUES ($1, 'Blue', 'inv-blue') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1, 'web', 'nginx:latest', 80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}

	var status string
	var hostPort pgtype.Int4
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3) RETURNING status, host_port`,
		eventID, teamID, targetID).Scan(&status, &hostPort); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}
	if status != "pending" || hostPort.Valid {
		t.Fatalf("gamebox defaults = %q/%v, want pending/null", status, hostPort)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id) VALUES ($1,$2,$3)`,
		eventID, teamID, targetID); err == nil {
		t.Fatalf("duplicate gamebox should violate unique(event_id,team_id,target_id)")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id, gamebox_id) VALUES (45555, $1, NULL)`, eventID); err != nil {
		t.Fatalf("insert port allocation: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id, gamebox_id) VALUES (45555, $1, NULL)`, eventID); err == nil {
		t.Fatalf("duplicate port should violate primary key")
	}

	var jobStatus string
	var attempts int32
	if err := pool.QueryRow(ctx,
		`INSERT INTO jobs (kind, payload) VALUES ('test', '{}'::jsonb) RETURNING status, attempts`).
		Scan(&jobStatus, &attempts); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if jobStatus != "pending" || attempts != 0 {
		t.Fatalf("job defaults = %q/%d, want pending/0", jobStatus, attempts)
	}
}
