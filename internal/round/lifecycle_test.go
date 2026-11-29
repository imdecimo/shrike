package round

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func commitTx(t *testing.T, ctx context.Context, tx pgx.Tx) {
	t.Helper()
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestPauseAndResumeRound(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes' WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := PauseTx(ctx, tx, eventID); err != nil {
		t.Fatalf("PauseTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var paused pgtype.Timestamptz
	if err := env.pool.QueryRow(ctx, `SELECT paused_at FROM rounds WHERE id=$1`, roundRow.ID).Scan(&paused); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if !paused.Valid {
		t.Fatalf("paused_at not set")
	}
	tx, _ = env.pool.Begin(ctx)
	if err := ResumeTx(ctx, tx, eventID); err != nil {
		t.Fatalf("ResumeTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var pausedAfter pgtype.Timestamptz
	if err := env.pool.QueryRow(ctx, `SELECT paused_at FROM rounds WHERE id=$1`, roundRow.ID).Scan(&pausedAfter); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if pausedAfter.Valid {
		t.Fatalf("paused_at not cleared")
	}
	var settles int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND (payload->>'event_id')::bigint=$1`,
		eventID).Scan(&settles); err != nil {
		t.Fatalf("count settles: %v", err)
	}
	if settles == 0 {
		t.Fatalf("resume did not enqueue settle")
	}
}

func TestFinishWithoutRoundCancelsPendingJobs(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind:    JobKindRoundStart,
		Payload: []byte(`{"event_id":` + strconv.FormatInt(eventID, 10) + `,"seq":1}`),
		RunAt:   pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, MaxAttempts: 5,
	}); err != nil {
		t.Fatalf("enqueue start: %v", err)
	}
	if _, err := env.q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind:    JobKindRoundSettle,
		Payload: []byte(`{"event_id":` + strconv.FormatInt(eventID, 10) + `,"round_id":999}`),
		RunAt:   pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, MaxAttempts: 5,
	}); err != nil {
		t.Fatalf("enqueue settle: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := FinishTx(ctx, tx, eventID); err != nil {
		t.Fatalf("FinishTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var pending int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE status='pending' AND kind IN ('round.start','round.settle')
		 AND (payload->>'event_id')::bigint=$1`, eventID).Scan(&pending); err != nil {
		t.Fatalf("count pending round jobs: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending round jobs = %d, want 0", pending)
	}
}

func TestFinishTxEnqueuesImmediateSettle(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now(), ended_at=now()+interval '5 minutes', paused_at=now() WHERE id=$1`,
		roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	before := time.Now()
	tx, _ := env.pool.Begin(ctx)
	if err := FinishTx(ctx, tx, eventID); err != nil {
		t.Fatalf("FinishTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var runAt time.Time
	if err := env.pool.QueryRow(ctx,
		`SELECT run_at FROM jobs WHERE kind='round.settle' AND (payload->>'event_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		eventID).Scan(&runAt); err != nil {
		t.Fatalf("load settle job: %v", err)
	}
	if runAt.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("finish settle run_at = %v, want immediate", runAt)
	}
	var (
		endedAt  time.Time
		pausedAt pgtype.Timestamptz
	)
	if err := env.pool.QueryRow(ctx,
		`SELECT ended_at, paused_at FROM rounds WHERE id=$1`, roundRow.ID).Scan(&endedAt, &pausedAt); err != nil {
		t.Fatalf("load round: %v", err)
	}
	if endedAt.After(before.Add(5*time.Second)) || endedAt.Before(before.Add(-5*time.Second)) {
		t.Fatalf("finish ended_at = %v, want now", endedAt)
	}
	if pausedAt.Valid {
		t.Fatalf("finish did not clear paused_at")
	}
}

func TestResumeTxReArmsScheduledRound(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := ResumeTx(ctx, tx, eventID); err != nil {
		t.Fatalf("ResumeTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var starts int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='round.start' AND status='pending'
		 AND (payload->>'event_id')::bigint=$1 AND (payload->>'seq')::int=1`, eventID).Scan(&starts); err != nil {
		t.Fatalf("count start jobs: %v", err)
	}
	if starts != 1 {
		t.Fatalf("pending round.start jobs = %d, want 1", starts)
	}
}

func TestResumeTxCreatesNextRoundAfterSettled(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	round1, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='settled', ended_at=now() WHERE id=$1`, round1.ID); err != nil {
		t.Fatalf("settle round: %v", err)
	}
	tx, _ := env.pool.Begin(ctx)
	if err := ResumeTx(ctx, tx, eventID); err != nil {
		t.Fatalf("ResumeTx: %v", err)
	}
	commitTx(t, ctx, tx)
	var status string
	if err := env.pool.QueryRow(ctx,
		`SELECT status FROM rounds WHERE event_id=$1 AND seq=2`, eventID).Scan(&status); err != nil {
		t.Fatalf("load next round: %v", err)
	}
	if status != "scheduled" {
		t.Fatalf("next round status = %q, want scheduled", status)
	}
	var starts int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='round.start' AND status='pending'
		 AND (payload->>'event_id')::bigint=$1 AND (payload->>'seq')::int=2`, eventID).Scan(&starts); err != nil {
		t.Fatalf("count start jobs: %v", err)
	}
	if starts != 1 {
		t.Fatalf("pending round.start jobs = %d, want 1", starts)
	}
}
