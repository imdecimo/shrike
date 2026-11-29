package store_test

import (
	"context"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func TestM3TablesAndConstraints(t *testing.T) {
	pool := storetest.NewDB(t)
	ctx := context.Background()
	for _, table := range []string{
		"rounds", "check_results", "flag_submissions", "score_snapshots", "score_adjustments",
	} {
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
		`INSERT INTO events (name, screen_token) VALUES ('m3','tok') RETURNING id`).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-m3','approved') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port) VALUES ($1,'web','nginx:latest',80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	var gameboxID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}

	var roundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,1,'scheduled') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq) VALUES ($1,1)`, eventID); err == nil {
		t.Fatalf("duplicate round seq should violate unique(event_id,seq)")
	}

	var activeIndex bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname='public' AND indexname='rounds_active_unique')`).
		Scan(&activeIndex); err != nil {
		t.Fatalf("query rounds_active_unique: %v", err)
	}
	if !activeIndex {
		t.Fatalf("rounds_active_unique missing")
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,2,'running')`, eventID); err != nil {
		t.Fatalf("insert running round: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,3,'settling')`, eventID); err == nil {
		t.Fatalf("second running/settling round should violate rounds_active_unique")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
		 VALUES ($1,$2,'ok','ok',12,1)`, roundID, gameboxID); err != nil {
		t.Fatalf("insert check result: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'bogus')`,
		roundID, gameboxID); err == nil {
		t.Fatalf("invalid check status should violate CHECK")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,decode('00','hex'),true,50)`,
		eventID, roundID, teamID, gameboxID); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid,points)
		 VALUES ($1,$2,$3,$4,decode('11','hex'),true,50)`,
		eventID, roundID, teamID, gameboxID); err == nil {
		t.Fatalf("duplicate valid submission should violate partial unique index")
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
		 VALUES ($1,$2,50,30,0,80,80,1,now())`, roundID, teamID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	var status string
	if err := pool.QueryRow(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,-10,'penalty') RETURNING reason`,
		eventID, teamID, roundID).Scan(&status); err != nil {
		t.Fatalf("insert adjustment: %v", err)
	}

	var abortedRoundID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO rounds (event_id,seq,status) VALUES ($1,4,'aborted') RETURNING id`,
		eventID).Scan(&abortedRoundID); err != nil {
		t.Fatalf("insert aborted round: %v", err)
	}
	affected, err := db.New(pool).SetRoundSettled(ctx, abortedRoundID)
	if err != nil {
		t.Fatalf("SetRoundSettled on aborted round: %v", err)
	}
	if affected != 0 {
		t.Fatalf("SetRoundSettled on aborted round affected %d rows, want 0", affected)
	}
}
