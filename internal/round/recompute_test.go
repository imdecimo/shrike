package round

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

type recomputeFixture struct {
	env       startEnv
	eventID   int64
	teamID    int64
	gameboxID int64
	first     db.Round
	second    db.Round
}

type snapshotValues struct {
	attack     int32
	defense    int32
	adjustment int32
	total      int32
	cumulative int32
	rank       int32
}

// seedRecomputeFixture builds two settled rounds with stale snapshots for one
// approved team. The later round has a healthy check result, so recompute has
// points to derive for it while the first round only carries an adjustment.
func seedRecomputeFixture(t *testing.T, status string) recomputeFixture {
	t.Helper()
	env, eventID := seedRoundEvent(t, status, "file")
	ctx := context.Background()

	var teamID, targetID int64
	if err := env.pool.QueryRow(ctx,
		`SELECT id FROM teams WHERE event_id=$1`, eventID).Scan(&teamID); err != nil {
		t.Fatalf("load team: %v", err)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT id FROM targets WHERE event_id=$1`, eventID).Scan(&targetID); err != nil {
		t.Fatalf("load target: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx,
		`INSERT INTO gameboxes (event_id,team_id,target_id,status) VALUES ($1,$2,$3,'running') RETURNING id`,
		eventID, teamID, targetID).Scan(&gameboxID); err != nil {
		t.Fatalf("insert gamebox: %v", err)
	}

	now := pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	first, err := env.q.CreateRound(ctx, db.CreateRoundParams{EventID: eventID, Seq: 1, PlannedStartAt: now})
	if err != nil {
		t.Fatalf("CreateRound 1: %v", err)
	}
	second, err := env.q.CreateRound(ctx, db.CreateRoundParams{EventID: eventID, Seq: 2, PlannedStartAt: now})
	if err != nil {
		t.Fatalf("CreateRound 2: %v", err)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if _, err := env.pool.Exec(ctx,
			`UPDATE rounds SET status='settled', started_at=now(), ended_at=now() WHERE id=$1`, id); err != nil {
			t.Fatalf("settle round: %v", err)
		}
	}
	for _, pair := range []struct {
		roundID    int64
		cumulative int32
	}{{first.ID, 10}, {second.ID, 20}} {
		if _, err := env.pool.Exec(ctx,
			`INSERT INTO score_snapshots (round_id,team_id,attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank,last_score_at)
			 VALUES ($1,$2,0,10,0,10,$3,1,now())`, pair.roundID, teamID, pair.cumulative); err != nil {
			t.Fatalf("insert snapshot: %v", err)
		}
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO check_results (round_id,gamebox_id,status,message,latency_ms,attempt)
		 VALUES ($1,$2,'ok','ok',5,1)`, second.ID, gameboxID); err != nil {
		t.Fatalf("insert check: %v", err)
	}
	return recomputeFixture{
		env: env, eventID: eventID, teamID: teamID, gameboxID: gameboxID,
		first: first, second: second,
	}
}

func loadSnapshot(t *testing.T, f recomputeFixture, roundID int64) snapshotValues {
	t.Helper()
	var got snapshotValues
	if err := f.env.pool.QueryRow(context.Background(),
		`SELECT attack_points,defense_points,adjustment_points,round_total,cumulative_total,rank
		 FROM score_snapshots WHERE round_id=$1 AND team_id=$2`, roundID, f.teamID).
		Scan(&got.attack, &got.defense, &got.adjustment, &got.total, &got.cumulative, &got.rank); err != nil {
		t.Fatalf("load snapshot %d: %v", roundID, err)
	}
	return got
}

func TestRecomputeCascadesCumulative(t *testing.T) {
	f := seedRecomputeFixture(t, "finished")
	ctx := context.Background()
	if _, err := f.env.pool.Exec(ctx,
		`INSERT INTO score_adjustments (event_id,team_id,round_id,points,reason) VALUES ($1,$2,$3,5,'bonus')`,
		f.eventID, f.teamID, f.first.ID); err != nil {
		t.Fatalf("insert adjustment: %v", err)
	}

	report, err := f.env.engine.RecomputeFrom(ctx, f.eventID, 1)
	if err != nil {
		t.Fatalf("RecomputeFrom: %v", err)
	}
	if report.Rounds != 2 {
		t.Fatalf("report = %+v, want 2 rounds", report)
	}
	first := loadSnapshot(t, f, f.first.ID)
	if want := (snapshotValues{adjustment: 5, total: 5, cumulative: 5, rank: 1}); first != want {
		t.Fatalf("round 1 snapshot = %+v, want %+v", first, want)
	}
	second := loadSnapshot(t, f, f.second.ID)
	if want := (snapshotValues{defense: 30, total: 30, cumulative: 35, rank: 1}); second != want {
		t.Fatalf("round 2 snapshot = %+v, want %+v", second, want)
	}

	// Re-running must replace the same two snapshots, never append new ones.
	if _, err := f.env.engine.RecomputeFrom(ctx, f.eventID, 1); err != nil {
		t.Fatalf("second RecomputeFrom: %v", err)
	}
	var snapshots int
	if err := f.env.pool.QueryRow(ctx,
		`SELECT count(*) FROM score_snapshots s JOIN rounds r ON r.id=s.round_id WHERE r.event_id=$1`,
		f.eventID).Scan(&snapshots); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if snapshots != 2 {
		t.Fatalf("snapshots = %d, want 2", snapshots)
	}
	if got := loadSnapshot(t, f, f.second.ID); got.cumulative != 35 {
		t.Fatalf("cumulative after rerun = %d, want 35", got.cumulative)
	}
}

func TestRecomputeFromLaterSeqKeepsEarlierSnapshots(t *testing.T) {
	f := seedRecomputeFixture(t, "finished")
	ctx := context.Background()
	if _, err := f.env.engine.RecomputeFrom(ctx, f.eventID, 2); err != nil {
		t.Fatalf("RecomputeFrom: %v", err)
	}
	if got := loadSnapshot(t, f, f.first.ID); got.cumulative != 10 {
		t.Fatalf("round 1 was rewritten: %+v", got)
	}
	second := loadSnapshot(t, f, f.second.ID)
	if want := (snapshotValues{defense: 30, total: 30, cumulative: 40, rank: 1}); second != want {
		t.Fatalf("round 2 snapshot = %+v, want %+v", second, want)
	}
}

func TestRecomputeRejectsRunningEvent(t *testing.T) {
	f := seedRecomputeFixture(t, "running")
	if _, err := f.env.engine.RecomputeFrom(context.Background(), f.eventID, 1); !errors.Is(err, ErrRecomputeState) {
		t.Fatalf("recompute on running event = %v, want ErrRecomputeState", err)
	}
}

func TestRecomputeRequiresSettledRounds(t *testing.T) {
	env, eventID := seedRoundEvent(t, "finished", "file")
	if _, err := env.q.CreateRound(context.Background(), db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := env.engine.RecomputeFrom(context.Background(), eventID, 1); !errors.Is(err, ErrNothingToRecompute) {
		t.Fatalf("recompute without settled rounds = %v, want ErrNothingToRecompute", err)
	}
}
