package round

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
)

func checkerScript(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatalf("write checker: %v", err)
	}
}

func TestHandleCheckJobRecordsResult(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	checkerScript(t, env.engine.checkerDir, "check.sh", "#!/bin/sh\ntest -n \"$AWD_FLAG\"\necho ok\nexit 0\n")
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
		t.Fatalf("Start: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var status string
	var attempt int32
	if err := env.pool.QueryRow(ctx,
		`SELECT status, attempt FROM check_results WHERE round_id=$1 AND gamebox_id=$2 ORDER BY id DESC LIMIT 1`,
		roundRow.ID, gameboxID).Scan(&status, &attempt); err != nil {
		t.Fatalf("load check: %v", err)
	}
	if status != "ok" || attempt != 1 {
		t.Fatalf("check = %s/%d", status, attempt)
	}
}

func TestHandleCheckJobRetries(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	counter := filepath.Join(env.engine.checkerDir, "counter")
	checkerScript(t, env.engine.checkerDir, "check.sh",
		"#!/bin/sh\nif [ -f \""+counter+"\" ]; then exit 0; fi\ntouch \""+counter+"\"\nexit 2\n")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`UPDATE events SET rules='{"checker_grace_seconds":0}'::jsonb WHERE id=$1`, eventID); err != nil {
		t.Fatalf("set rules: %v", err)
	}
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var rows int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1 AND gamebox_id=$2`,
		roundRow.ID, gameboxID).Scan(&rows); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if rows < 2 {
		t.Fatalf("check rows = %d, want retry rows", rows)
	}
	var last string
	if err := env.pool.QueryRow(ctx,
		`SELECT status FROM check_results WHERE round_id=$1 AND gamebox_id=$2 ORDER BY id DESC LIMIT 1`,
		roundRow.ID, gameboxID).Scan(&last); err != nil {
		t.Fatalf("last check: %v", err)
	}
	if last != "ok" {
		t.Fatalf("last status = %q, want ok after retry", last)
	}
}

func TestHandleCheckJobIgnoresStaleRoundFlag(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	checkerScript(t, env.engine.checkerDir, "check.sh", "#!/bin/sh\nexit 0\n")
	ctx := context.Background()
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	var gameboxID int64
	if err := env.pool.QueryRow(ctx, `SELECT id FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE gameboxes SET current_flag_round=1 WHERE id=$1`, gameboxID); err != nil {
		t.Fatalf("set flag round: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 2,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	// CreateRound leaves the round scheduled; mark it running so the stale flag
	// round, not the round status, is what makes the job a no-op.
	if _, err := env.pool.Exec(ctx,
		`UPDATE rounds SET status='running', started_at=now() WHERE id=$1`, roundRow.ID); err != nil {
		t.Fatalf("start round: %v", err)
	}
	payload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, payload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var rows int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM check_results WHERE round_id=$1`, roundRow.ID).Scan(&rows); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if rows != 0 {
		t.Fatalf("stale round wrote %d check rows", rows)
	}
}

func TestHandleCheckJobRedactsFlag(t *testing.T) {
	env, eventID := seedRoundEvent(t, "running", "file")
	checkerScript(t, env.engine.checkerDir, "check.sh",
		"#!/bin/sh\necho \"$AWD_FLAG\"\necho \"$AWD_FLAG\" >&2\nexit 2\n")
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`UPDATE events SET rules='{"checker_retries":0}'::jsonb WHERE id=$1`, eventID); err != nil {
		t.Fatalf("set rules: %v", err)
	}
	if _, err := env.engine.gameboxes.Provision(ctx, eventID); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	roundRow, _ := env.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: eventID, Seq: 1,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	payload, _ := json.Marshal(StartPayload{EventID: eventID, Seq: 1})
	if err := env.engine.HandleStartJob(ctx, payload); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var gameboxID int64
	var ciphertext []byte
	if err := env.pool.QueryRow(ctx,
		`SELECT id, current_flag_ciphertext FROM gameboxes WHERE event_id=$1`, eventID).Scan(&gameboxID, &ciphertext); err != nil {
		t.Fatalf("load gamebox: %v", err)
	}
	plain, err := env.engine.keyring.Generator("flag").Decrypt(ciphertext)
	if err != nil || plain == "" {
		t.Fatalf("decrypt flag = %q, %v", plain, err)
	}
	checkPayload, _ := json.Marshal(CheckPayload{EventID: eventID, RoundID: roundRow.ID, GameboxID: gameboxID})
	if err := env.engine.HandleCheckJob(ctx, checkPayload); err != nil {
		t.Fatalf("HandleCheckJob: %v", err)
	}
	var message string
	if err := env.pool.QueryRow(ctx,
		`SELECT message FROM check_results WHERE round_id=$1 AND gamebox_id=$2 ORDER BY id DESC LIMIT 1`,
		roundRow.ID, gameboxID).Scan(&message); err != nil {
		t.Fatalf("load check: %v", err)
	}
	if strings.Contains(message, plain) {
		t.Fatalf("check message leaked the flag: %q", message)
	}
	if !strings.Contains(message, "[REDACTED]") {
		t.Fatalf("check message = %q, want [REDACTED]", message)
	}
}
