package round

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

type startEnv struct {
	pool   *pgxpool.Pool
	q      *db.Queries
	engine *Engine
	fake   *gamebox.Fake
	event  db.Event
}

func newStartEnv(t *testing.T, pool *pgxpool.Pool, eventID int64) startEnv {
	t.Helper()
	q := db.New(pool)
	fake := gamebox.NewFake()
	svc := gamebox.NewService(gamebox.ServiceConfig{
		Pool: pool, Runtime: fake, Ports: gamebox.PortPool{Start: 19400, End: 19420},
		Concurrency: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	keyring, err := flag.NewKeyring([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	engine := New(Config{
		Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Gameboxes: svc, Keyring: keyring, CheckerDir: t.TempDir(),
		PublicHost: "127.0.0.1", SettleTimeout: time.Second,
	})
	ev, err := q.GetEvent(context.Background(), eventID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	return startEnv{pool: pool, q: q, engine: engine, fake: fake, event: ev}
}

func seedRoundEvent(t *testing.T, status string, flagDelivery string) (startEnv, int64) {
	t.Helper()
	pool := storetest.NewDB(t)
	ctx := context.Background()
	var eventID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name,screen_token,status,round_duration_seconds)
		 VALUES ('m3','tok',$1,300) RETURNING id`, status).Scan(&eventID); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	flagPath := ""
	if flagDelivery == "file" {
		flagPath = "/flag"
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,flag_delivery,flag_file_path,checker_type,checker_path)
		 VALUES ($1,'web','nginx:latest',80,$2,$3,'script','check.sh')`,
		eventID, flagDelivery, flagPath); err != nil {
		t.Fatalf("insert target: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO teams (event_id,name,invite_code,status) VALUES ($1,'Blue','inv-m3','approved')`,
		eventID); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	env := newStartEnv(t, pool, eventID)
	return env, eventID
}

func TestHandleStartJobStartsRoundAndRotatesFlags(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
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
		t.Fatalf("HandleStartJob: %v", err)
	}
	got, err := env.q.GetRound(ctx, roundRow.ID)
	if err != nil || got.Status != "running" {
		t.Fatalf("round = %+v, %v", got, err)
	}
	var flagRound pgtype.Int8
	var cipher []byte
	var hash []byte
	if err := env.pool.QueryRow(ctx,
		`SELECT current_flag_round, current_flag_ciphertext, current_flag_hash FROM gameboxes WHERE event_id=$1`,
		eventID).Scan(&flagRound, &cipher, &hash); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if !flagRound.Valid || flagRound.Int64 != 1 || len(cipher) == 0 || len(hash) != 32 {
		t.Fatalf("flag fields = %+v/%d/%d", flagRound, len(cipher), len(hash))
	}
	var checks, settles int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE kind='checker.check'), count(*) FILTER (WHERE kind='round.settle')
		 FROM jobs WHERE (payload->>'event_id')::bigint=$1`, eventID).Scan(&checks, &settles); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if checks != 1 || settles != 1 {
		t.Fatalf("jobs = %d checks / %d settles", checks, settles)
	}
}

func TestHandleStartJobIsIdempotentForFlags(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("first start: %v", err)
	}
	var before []byte
	if err := env.pool.QueryRow(ctx, `SELECT current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&before); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("second start: %v", err)
	}
	var after []byte
	if err := env.pool.QueryRow(ctx, `SELECT current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&after); err != nil {
		t.Fatalf("load flag: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("second start rotated the same round's flag")
	}
	var checks, settles int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE kind='checker.check'), count(*) FILTER (WHERE kind='round.settle')
		 FROM jobs WHERE status='pending' AND (payload->>'round_id')::bigint=$1`, roundRow.ID).Scan(&checks, &settles); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if checks != 1 || settles != 1 {
		t.Fatalf("after two starts: %d checks / %d settles, want 1/1", checks, settles)
	}
}

func TestHandleStartJobSkipsChecksForBoxesThatFailFlagInjection(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO targets (event_id,name,image,internal_port,flag_delivery,checker_type,checker_path)
		 VALUES ($1,'broken','nginx:latest',81,'file','script','check.sh')`, eventID); err != nil {
		t.Fatalf("insert broken target: %v", err)
	}
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if _, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("HandleStartJob: %v", err)
	}
	var checks int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE kind='checker.check' AND (payload->>'event_id')::bigint=$1`,
		eventID).Scan(&checks); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if checks != 1 {
		t.Fatalf("checks = %d, want 1: a box that failed flag injection must not be checked", checks)
	}
	var status string
	if err := env.pool.QueryRow(ctx,
		`SELECT g.status FROM gameboxes g JOIN targets t ON t.id=g.target_id WHERE t.name='broken'`,
	).Scan(&status); err != nil {
		t.Fatalf("load broken gamebox: %v", err)
	}
	if status != "error" {
		t.Fatalf("broken gamebox status = %q, want error", status)
	}
}

func TestHandleStartJobLeavesRoundScheduledWhenPaused(t *testing.T) {
	env, eventID := seedRoundEvent(t, "paused", "file")
	ctx := context.Background()
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("HandleStartJob: %v", err)
	}
	var status string
	if err := env.pool.QueryRow(ctx,
		`SELECT status FROM rounds WHERE event_id=$1 AND seq=1`, eventID).Scan(&status); err != nil {
		t.Fatalf("load round: %v", err)
	}
	if status != "scheduled" {
		t.Fatalf("round status = %q, want scheduled", status)
	}
	var jobs, boxes int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM jobs WHERE (payload->>'event_id')::bigint=$1
		 AND kind IN ('round.start','round.settle','checker.check','gamebox.provision')`,
		eventID).Scan(&jobs); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobs != 0 {
		t.Fatalf("paused start enqueued %d jobs, want 0", jobs)
	}
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM gameboxes WHERE event_id=$1`, eventID).Scan(&boxes); err != nil {
		t.Fatalf("count gameboxes: %v", err)
	}
	if boxes != 0 {
		t.Fatalf("paused start provisioned %d gameboxes, want 0", boxes)
	}
}

func TestHandleStartJobDoesNotRecreateErrorBoxOnLaterRound(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	round1, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateRound 1: %v", err)
	}
	start1, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, start1); err != nil {
		t.Fatalf("Start round 1: %v", err)
	}
	var boxID int64
	var containerID pgtype.Text
	if err := env.pool.QueryRow(ctx,
		`SELECT id, container_id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&boxID, &containerID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	if !containerID.Valid {
		t.Fatalf("provisioned gamebox has no container id")
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE gameboxes SET status='error' WHERE id=$1`, boxID); err != nil {
		t.Fatalf("mark error: %v", err)
	}
	if err := env.fake.RemoveContainer(containerID.String); err != nil {
		t.Fatalf("remove fake container: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='settled', ended_at=now() WHERE id=$1`, round1.ID); err != nil {
		t.Fatalf("settle round 1: %v", err)
	}
	createCalls := env.fake.CreateCalls()

	if _, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 2,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateRound 2: %v", err)
	}
	start2, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 2})
	if err := env.engine.HandleStartJob(ctx, start2); err != nil {
		t.Fatalf("Start round 2: %v", err)
	}
	if got := env.fake.CreateCalls(); got != createCalls {
		t.Fatalf("round 2 created %d containers, want 0 (calls %d -> %d)", got-createCalls, createCalls, got)
	}
	var status string
	if err := env.pool.QueryRow(ctx, `SELECT status FROM gameboxes WHERE id=$1`, boxID).Scan(&status); err != nil {
		t.Fatalf("load gamebox status: %v", err)
	}
	if status != "error" {
		t.Fatalf("gamebox status = %q, want error after later round", status)
	}
}

func TestHandleStartJobRedactsFlagFromPutError(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "checker")
	checkerScript(t, env.engine.checkerDir, "check.sh",
		"#!/bin/sh\nif [ \"$1\" = \"put\" ]; then\n  echo \"$AWD_FLAG\" >&2\n  echo \"$AWD_FLAG\"\n  exit 2\nfi\nexit 0\n")
	ctx := context.Background()
	if _, err := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	}); err != nil {
		t.Fatalf("CreateRound: %v", err)
	}
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("HandleStartJob: %v", err)
	}
	var lastError string
	var ciphertext []byte
	if err := env.pool.QueryRow(ctx,
		`SELECT last_error, current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&lastError, &ciphertext); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	plain, err := env.engine.keyring.Generator("flag").Decrypt(ciphertext)
	if err != nil || plain == "" {
		t.Fatalf("decrypt flag = %q, %v", plain, err)
	}
	if strings.Contains(lastError, plain) {
		t.Fatalf("last_error leaked the flag: %q", lastError)
	}
	if !strings.Contains(lastError, "[REDACTED]") {
		t.Fatalf("last_error = %q, want [REDACTED]", lastError)
	}
}
