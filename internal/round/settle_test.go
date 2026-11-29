package round

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func seedRunningRound(t *testing.T, env startEnv, eventID int64) (db.Round, int64, int64) {
	t.Helper()
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID, teamID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT id, team_id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID, &teamID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	return roundRow, gameboxID, teamID
}

func TestHandleSettleJobWritesSnapshot(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, teamID := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
		 VALUES ($1,$2,'ok','ok',10,1)`, roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var attack, defense, cumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT attack_points, defense_points, cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID).Scan(&attack, &defense, &cumulative); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if attack != 0 || defense != 30 || cumulative != 30 {
		t.Fatalf("snapshot = %d/%d/%d, want 0/30/30", attack, defense, cumulative)
	}
	var status string
	if err := env.pool.QueryRow(ctx, `SELECT status FROM rounds WHERE id=$1`, roundRow.ID).Scan(&status); err != nil {
		t.Fatalf("load status: %v", err)
	}
	if status != "settled" {
		t.Fatalf("round status = %q", status)
	}
	var next int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM rounds WHERE event_id=$1 AND seq=2`, eventID).Scan(&next); err != nil {
		t.Fatalf("count next round: %v", err)
	}
	if next != 1 {
		t.Fatalf("next round rows = %d", next)
	}
}

func TestHandleSettleJobIsIdempotent(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, _ := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`, roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("first settle: %v", err)
	}
	var before int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM score_snapshots WHERE round_id=$1`, roundRow.ID).Scan(&before); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("second settle: %v", err)
	}
	var after int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM score_snapshots WHERE round_id=$1`, roundRow.ID).Scan(&after); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if before != after {
		t.Fatalf("snapshots changed on second settle: %d -> %d", before, after)
	}
}

func TestHandleSettleJobMarksMissingCheckError(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, teamID := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var defense int
	if err := env.pool.QueryRow(ctx,
		`SELECT defense_points FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID).Scan(&defense); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if defense != 0 {
		t.Fatalf("missing check defense = %d, want 0", defense)
	}
	var down int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2 AND status='error'`,
		roundRow.ID, gameboxID).Scan(&down); err != nil {
		t.Fatalf("count down results: %v", err)
	}
	if down == 0 {
		t.Fatalf("missing check did not write a down result")
	}
}
