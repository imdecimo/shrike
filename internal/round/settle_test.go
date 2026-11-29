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

func TestHandleSettleJobScoresValidSubmission(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Red','inv-m3-red','approved')`,
		eventID); err != nil {
		t.Fatalf("insert second team: %v", err)
	}
	roundRow, _, _ := seedRunningRound(t, env, eventID)

	rows, err := env.pool.Query(ctx,
		`SELECT t.name, t.id, g.id FROM gameboxes g JOIN teams t ON t.id=g.team_id
		 WHERE g.event_id=$1 ORDER BY t.name`, eventID)
	if err != nil {
		t.Fatalf("load gameboxes: %v", err)
	}
	teamID := map[string]int64{}
	gameboxID := map[string]int64{}
	for rows.Next() {
		var name string
		var team, box int64
		if err := rows.Scan(&name, &team, &box); err != nil {
			t.Fatalf("scan gamebox: %v", err)
		}
		teamID[name] = team
		gameboxID[name] = box
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("load gameboxes: %v", err)
	}
	if len(teamID) != 2 {
		t.Fatalf("teams = %+v", teamID)
	}
	for _, box := range gameboxID {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
			roundRow.ID, box); err != nil {
			t.Fatalf("insert check: %v", err)
		}
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO flag_submissions (event_id,round_id,submitter_team_id,victim_gamebox_id,flag_hash,is_valid)
		 VALUES ($1,$2,$3,$4,$5,true)`,
		eventID, roundRow.ID, teamID["Red"], gameboxID["Blue"], []byte("hash")); err != nil {
		t.Fatalf("insert submission: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var attack, defense, cumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT attack_points, defense_points, cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID["Red"]).Scan(&attack, &defense, &cumulative); err != nil {
		t.Fatalf("load red snapshot: %v", err)
	}
	if attack != 50 || defense != 30 || cumulative != 80 {
		t.Fatalf("red snapshot = %d/%d/%d, want 50/30/80", attack, defense, cumulative)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT attack_points, cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID["Blue"]).Scan(&attack, &cumulative); err != nil {
		t.Fatalf("load blue snapshot: %v", err)
	}
	if attack != 0 || cumulative != 30 {
		t.Fatalf("blue snapshot = %d attack / %d cumulative, want 0/30", attack, cumulative)
	}
	var points int
	if err := env.pool.QueryRow(ctx,
		`SELECT points FROM flag_submissions WHERE round_id=$1`, roundRow.ID).Scan(&points); err != nil {
		t.Fatalf("load submission points: %v", err)
	}
	if points != 50 {
		t.Fatalf("submission points = %d, want 50", points)
	}
}

func TestHandleSettleJobHonoursZeroTargetDefense(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`UPDATE targets SET defense_points=0 WHERE event_id=$1`, eventID); err != nil {
		t.Fatalf("zero target defense: %v", err)
	}
	roundRow, gameboxID, teamID := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
		roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET ended_at=now()-interval '1 second' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("end round: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
		t.Fatalf("HandleSettleJob: %v", err)
	}
	var defense, cumulative int
	if err := env.pool.QueryRow(ctx,
		`SELECT defense_points, cumulative_total FROM score_snapshots WHERE round_id=$1 AND team_id=$2`,
		roundRow.ID, teamID).Scan(&defense, &cumulative); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if defense != 0 || cumulative != 0 {
		t.Fatalf("explicit zero target defense = %d/%d, want 0/0", defense, cumulative)
	}
}

func TestHandleSettleJobReplaySchedulesMissingNextRound(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, gameboxID, _ := seedRunningRound(t, env, eventID)
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status) VALUES ($1,$2,'ok')`,
		roundRow.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	// At-least-once delivery: the round is settled but the next round was never chained.
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='settled' WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("mark settled: %v", err)
	}
	payload, _ := json.Marshal(SettlePayload{EventID: eventID, RoundID: roundRow.ID})
	for i := 0; i < 2; i++ {
		if err := env.engine.HandleSettleJob(ctx, payload); err != nil {
			t.Fatalf("settle %d: %v", i+1, err)
		}
	}
	var nextID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT id FROM rounds WHERE event_id=$1 AND seq=2`, eventID).Scan(&nextID); err != nil {
		t.Fatalf("next round missing: %v", err)
	}
	var starts int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='round.start' AND status='pending'
		 AND (payload->>'event_id')::bigint=$1 AND (payload->>'seq')::int=2`, eventID).Scan(&starts); err != nil {
		t.Fatalf("count start jobs: %v", err)
	}
	if starts != 1 {
		t.Fatalf("pending start jobs = %d, want 1", starts)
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
