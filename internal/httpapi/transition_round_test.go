package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestTransitionRoundLifecycle(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	var startJobs int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.start' AND (payload->>'event_id')::bigint=$1`, eventID).Scan(&startJobs); err != nil {
		t.Fatalf("count round.start: %v", err)
	}
	if startJobs != 1 {
		t.Fatalf("round.start jobs = %d, want 1", startJobs)
	}

	var roundID int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'running',now(),now()+interval '5 minutes') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO jobs (kind,payload,run_at) VALUES ('round.settle',jsonb_build_object('event_id',$1::bigint,'round_id',$2::bigint),now()+interval '5 minutes')`,
		eventID, roundID); err != nil {
		t.Fatalf("insert settle job: %v", err)
	}
	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "pause"}); rec.Code != http.StatusOK {
		t.Fatalf("pause status = %d body = %s", rec.Code, rec.Body.String())
	}
	var paused pgtype.Timestamptz
	if err := e.pool.QueryRow(context.Background(), `SELECT paused_at FROM rounds WHERE id=$1`, roundID).Scan(&paused); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if !paused.Valid {
		t.Fatalf("pause did not set paused_at")
	}
	var canceled int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND status='canceled' AND (payload->>'round_id')::bigint=$1`,
		roundID).Scan(&canceled); err != nil {
		t.Fatalf("count canceled settle: %v", err)
	}
	if canceled != 1 {
		t.Fatalf("canceled settle jobs = %d, want 1", canceled)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "resume"}); rec.Code != http.StatusOK {
		t.Fatalf("resume status = %d body = %s", rec.Code, rec.Body.String())
	}
	var pausedAfter pgtype.Timestamptz
	if err := e.pool.QueryRow(context.Background(), `SELECT paused_at FROM rounds WHERE id=$1`, roundID).Scan(&pausedAfter); err != nil {
		t.Fatalf("load paused: %v", err)
	}
	if pausedAfter.Valid {
		t.Fatalf("resume did not clear paused_at")
	}
	var pendingSettle int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE kind='round.settle' AND status='pending' AND (payload->>'round_id')::bigint=$1`,
		roundID).Scan(&pendingSettle); err != nil {
		t.Fatalf("count pending settle: %v", err)
	}
	if pendingSettle != 1 {
		t.Fatalf("pending settle jobs = %d, want 1", pendingSettle)
	}

	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "finish"}); rec.Code != http.StatusOK {
		t.Fatalf("finish status = %d body = %s", rec.Code, rec.Body.String())
	}
	var runAt time.Time
	if err := e.pool.QueryRow(context.Background(),
		`SELECT run_at FROM jobs WHERE kind='round.settle' AND status='pending' AND (payload->>'round_id')::bigint=$1 ORDER BY id DESC LIMIT 1`,
		roundID).Scan(&runAt); err != nil {
		t.Fatalf("load finish settle: %v", err)
	}
	if runAt.After(time.Now().Add(5 * time.Second)) {
		t.Fatalf("finish settle run_at = %v, want immediate", runAt)
	}
}

func TestPauseRejectsWhileSettling(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	path := eventPath(eventID)
	if rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "start"}); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body = %s", rec.Code, rec.Body.String())
	}
	var roundID int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'settling',now(),now()+interval '5 minutes') RETURNING id`,
		eventID).Scan(&roundID); err != nil {
		t.Fatalf("insert settling round: %v", err)
	}
	rec := postJSONCSRF(t, e.h, path+"/transition", token, csrf, map[string]any{"action": "pause"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("pause while settling status = %d body = %s", rec.Code, rec.Body.String())
	}
	var eventStatus string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM events WHERE id=$1`, eventID).Scan(&eventStatus); err != nil {
		t.Fatalf("load event status: %v", err)
	}
	if eventStatus != "running" {
		t.Fatalf("event status = %q, want running", eventStatus)
	}
	var roundStatus string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM rounds WHERE id=$1`, roundID).Scan(&roundStatus); err != nil {
		t.Fatalf("load round status: %v", err)
	}
	if roundStatus != "settling" {
		t.Fatalf("round status = %q, want settling", roundStatus)
	}
}

func TestArchiveRejectsActiveRound(t *testing.T) {
	e := newGameboxTestEnv(t)
	eventID, token, csrf := seedReadyEvent(t, e, 1)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE events SET status='finished' WHERE id=$1`, eventID); err != nil {
		t.Fatalf("finish event: %v", err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO rounds (event_id,seq,status,started_at,ended_at) VALUES ($1,1,'running',now(),now()+interval '5 minutes')`,
		eventID); err != nil {
		t.Fatalf("insert round: %v", err)
	}
	rec := postJSONCSRF(t, e.h, eventPath(eventID)+"/transition", token, csrf, map[string]any{"action": "archive"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("archive active round status = %d body = %s", rec.Code, rec.Body.String())
	}
}
