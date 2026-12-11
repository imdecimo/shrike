package store_test

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func m2Seed(t *testing.T, pool *pgxpool.Pool) (eventID, teamID, targetID int64) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx,
		`INSERT INTO events (name, screen_token) VALUES ('m2-queries', 'tok') RETURNING id`).
		Scan(&eventID); err != nil {
		t.Fatalf("seed event: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO teams (event_id, name, invite_code) VALUES ($1, 'Blue', 'inv-blue') RETURNING id`,
		eventID).Scan(&teamID); err != nil {
		t.Fatalf("seed team: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port) VALUES ($1, 'web', 'nginx:latest', 80) RETURNING id`,
		eventID).Scan(&targetID); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	return eventID, teamID, targetID
}

func requirePgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error %s (constraint %q), got nil", code, constraint)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != code {
		t.Fatalf("SQLSTATE = %s, want %s: %v", pgErr.Code, code, err)
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		t.Fatalf("constraint = %q, want %q: %v", pgErr.ConstraintName, constraint, err)
	}
}

func TestM2GameboxStateMachine(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, teamID, targetID := m2Seed(t, pool)

	created, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox: %v", err)
	}
	if created.Status != "pending" || created.ContainerID.Valid || created.HostPort.Valid || created.LastError != "" {
		t.Fatalf("new gamebox = %+v, want pending with null container/port and empty last_error", created)
	}

	again, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox (second, upsert path): %v", err)
	}
	if again.ID != created.ID {
		t.Fatalf("CreateGamebox twice returned ids %d and %d, want the same row", created.ID, again.ID)
	}

	provisioned, err := q.BeginGameboxProvision(ctx, created.ID)
	if err != nil {
		t.Fatalf("BeginGameboxProvision from pending: %v", err)
	}
	if provisioned.Status != "creating" {
		t.Fatalf("status after provision = %q, want creating", provisioned.Status)
	}
	if _, err := q.BeginGameboxProvision(ctx, created.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("BeginGameboxProvision from creating = %v, want pgx.ErrNoRows", err)
	}

	if err := q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{ID: created.ID, ContainerID: "container-1", HostPort: 45555}); err != nil {
		t.Fatalf("SetGameboxRunning: %v", err)
	}
	running, err := q.GetGamebox(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetGamebox after running: %v", err)
	}
	if running.Status != "running" || running.ContainerID.String != "container-1" || running.HostPort.Int32 != 45555 {
		t.Fatalf("running gamebox = %+v, want running/container-1/45555", running)
	}
	withContainers, err := q.ListGameboxesWithContainersByEvent(ctx, eventID)
	if err != nil || len(withContainers) != 1 {
		t.Fatalf("ListGameboxesWithContainersByEvent = %d rows, %v; want 1", len(withContainers), err)
	}

	if _, err := q.BeginGameboxProvision(ctx, created.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("BeginGameboxProvision from running = %v, want pgx.ErrNoRows", err)
	}
	if err := q.SetGameboxStopped(ctx, db.SetGameboxStoppedParams{ID: created.ID, ContainerID: "container-1"}); err != nil {
		t.Fatalf("SetGameboxStopped: %v", err)
	}
	stopped, err := q.GetGamebox(ctx, created.ID)
	if err != nil || stopped.Status != "stopped" {
		t.Fatalf("stopped gamebox = %q, %v; want stopped", stopped.Status, err)
	}

	reset, err := q.BeginGameboxReset(ctx, created.ID)
	if err != nil {
		t.Fatalf("BeginGameboxReset from stopped: %v", err)
	}
	if reset.Status != "creating" {
		t.Fatalf("status after reset = %q, want creating", reset.Status)
	}
	if err := q.SetGameboxError(ctx, db.SetGameboxErrorParams{ID: created.ID, LastError: "boom"}); err != nil {
		t.Fatalf("SetGameboxError: %v", err)
	}
	failed, err := q.GetGamebox(ctx, created.ID)
	if err != nil || failed.Status != "error" || failed.LastError != "boom" {
		t.Fatalf("error gamebox = %q/%q, %v; want error/boom", failed.Status, failed.LastError, err)
	}
	if _, err := q.BeginGameboxProvision(ctx, created.ID); err != nil {
		t.Fatalf("BeginGameboxProvision from error: %v", err)
	}
}

func TestM2GameboxRemovedIsTerminal(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, teamID, targetID := m2Seed(t, pool)

	created, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox: %v", err)
	}
	if err := q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{ID: created.ID, ContainerID: "container-1", HostPort: 45555}); err != nil {
		t.Fatalf("SetGameboxRunning: %v", err)
	}

	named, err := q.ListGameboxesWithNames(ctx, eventID)
	if err != nil || len(named) != 1 {
		t.Fatalf("ListGameboxesWithNames = %d rows, %v; want 1", len(named), err)
	}
	if named[0].TeamName != "Blue" || named[0].TargetName != "web" || named[0].InternalPort != 80 {
		t.Fatalf("ListGameboxesWithNames row = %+v, want Blue/web/80", named[0])
	}

	if err := q.SetGameboxRemoved(ctx, created.ID); err != nil {
		t.Fatalf("SetGameboxRemoved: %v", err)
	}
	removed, err := q.GetGamebox(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetGamebox after removed: %v", err)
	}
	if removed.Status != "removed" || removed.ContainerID.Valid || removed.HostPort.Valid {
		t.Fatalf("removed gamebox = %+v, want removed with cleared container/port", removed)
	}

	// removed 在 M2 中是终态：CreateGamebox 的 upsert 只更新 updated_at，不会重置状态。
	revived, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox after removed: %v", err)
	}
	if revived.ID != created.ID || revived.Status != "removed" {
		t.Fatalf("re-CreateGamebox = id %d status %q, want id %d status removed", revived.ID, revived.Status, created.ID)
	}
	if _, err := q.BeginGameboxReset(ctx, created.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("BeginGameboxReset from removed = %v, want pgx.ErrNoRows", err)
	}

	listed, err := q.ListGameboxesByEvent(ctx, eventID)
	if err != nil || len(listed) != 0 {
		t.Fatalf("ListGameboxesByEvent after removed = %d rows, %v; want 0", len(listed), err)
	}
	named, err = q.ListGameboxesWithNames(ctx, eventID)
	if err != nil || len(named) != 0 {
		t.Fatalf("ListGameboxesWithNames after removed = %d rows, %v; want 0", len(named), err)
	}
	active, err := q.CountActiveGameboxesByEvent(ctx, eventID)
	if err != nil || active != 0 {
		t.Fatalf("CountActiveGameboxesByEvent = %d, %v; want 0", active, err)
	}
}

func TestM2AllocatePort(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, teamID, targetID := m2Seed(t, pool)

	gb, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox: %v", err)
	}

	allocate := func(start, end int32, kind string) (int32, error) {
		return q.AllocatePort(ctx, db.AllocatePortParams{
			EventID:   eventID,
			GameboxID: pgtype.Int8{Int64: gb.ID, Valid: true},
			Kind:      kind,
			StartPort: start,
			EndPort:   end,
		})
	}

	p1, err := allocate(46000, 46010, "service")
	if err != nil {
		t.Fatalf("AllocatePort #1: %v", err)
	}
	// One allocation per (gamebox, kind); free the service slot by marking the
	// first port as the SSH port before allocating the second.
	if _, err := pool.Exec(ctx,
		`UPDATE port_allocations SET kind='ssh' WHERE port=$1`, p1); err != nil {
		t.Fatalf("mark ssh allocation: %v", err)
	}
	p2, err := allocate(46000, 46010, "service")
	if err != nil {
		t.Fatalf("AllocatePort #2: %v", err)
	}
	if p1 != 46000 || p2 != 46001 {
		t.Fatalf("ports = %d/%d, want 46000/46001 (lowest free first)", p1, p2)
	}

	allocs, err := q.GetPortAllocationForGamebox(ctx, gb.ID)
	if err != nil || len(allocs) != 2 {
		t.Fatalf("GetPortAllocationForGamebox = %d rows, %v; want 2", len(allocs), err)
	}
	// The query has no ORDER BY; sort so the assertions do not depend on the
	// physical row order.
	sort.Slice(allocs, func(i, j int) bool { return allocs[i].Port < allocs[j].Port })
	if allocs[0].Port != 46000 || allocs[1].Port != 46001 || allocs[0].EventID != eventID {
		t.Fatalf("allocations = %+v, want 46000/46001 for event %d", allocs, eventID)
	}
	if allocs[0].Kind != "ssh" || allocs[1].Kind != "service" {
		t.Fatalf("allocation kinds = %q/%q, want ssh/service", allocs[0].Kind, allocs[1].Kind)
	}
	total, err := q.CountPortAllocationsByEvent(ctx, eventID)
	if err != nil || total != 2 {
		t.Fatalf("CountPortAllocationsByEvent = %d, %v; want 2", total, err)
	}

	if err := q.DeletePortAllocationsForGamebox(ctx, gb.ID); err != nil {
		t.Fatalf("DeletePortAllocationsForGamebox: %v", err)
	}
	allocs, err = q.GetPortAllocationForGamebox(ctx, gb.ID)
	if err != nil || len(allocs) != 0 {
		t.Fatalf("GetPortAllocationForGamebox after delete = %d rows, %v; want 0", len(allocs), err)
	}
	total, err = q.CountPortAllocationsByEvent(ctx, eventID)
	if err != nil || total != 0 {
		t.Fatalf("CountPortAllocationsByEvent after delete = %d, %v; want 0", total, err)
	}

	reused, err := allocate(46000, 46010, "service")
	if err != nil || reused != 46000 {
		t.Fatalf("AllocatePort after delete = %d, %v; want 46000", reused, err)
	}
	if _, err := allocate(46000, 46000, "service"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("AllocatePort on exhausted range = %v, want pgx.ErrNoRows", err)
	}
}

func TestM2ClaimJobPrefersLowestRunAtAndSkipsLocked(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, _, _ := m2Seed(t, pool)

	payload := []byte(fmt.Sprintf(`{"event_id":%d}`, eventID))
	enqueue := func(runAt time.Time) db.Job {
		t.Helper()
		job, err := q.EnqueueJob(ctx, db.EnqueueJobParams{
			Kind:        "gamebox.provision",
			Payload:     payload,
			RunAt:       pgtype.Timestamptz{Time: runAt, Valid: true},
			MaxAttempts: 3,
		})
		if err != nil {
			t.Fatalf("EnqueueJob: %v", err)
		}
		return job
	}
	now := time.Now()
	jobA := enqueue(now.Add(-3 * time.Second))
	jobB := enqueue(now.Add(-2 * time.Second))
	jobC := enqueue(now.Add(-1 * time.Second))
	jobD := enqueue(now.Add(time.Hour))

	lockedBy := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	claimedA, err := q.WithTx(tx).ClaimJob(ctx, lockedBy("tx-1"))
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("ClaimJob in tx: %v", err)
	}
	if claimedA.ID != jobA.ID || claimedA.Status != "running" || claimedA.Attempts != 1 || claimedA.LockedBy.String != "tx-1" {
		_ = tx.Rollback(ctx)
		t.Fatalf("first claim = %+v, want job %d running/attempts 1/locked by tx-1", claimedA, jobA.ID)
	}

	claimedB, err := q.ClaimJob(ctx, lockedBy("worker-2"))
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("ClaimJob while row locked: %v", err)
	}
	if claimedB.ID != jobB.ID {
		_ = tx.Rollback(ctx)
		t.Fatalf("claim with SKIP LOCKED = job %d, want %d (skip the row locked by tx-1)", claimedB.ID, jobB.ID)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}

	claimedA2, err := q.ClaimJob(ctx, lockedBy("worker-1"))
	if err != nil {
		t.Fatalf("ClaimJob after rollback: %v", err)
	}
	if claimedA2.ID != jobA.ID || claimedA2.Attempts != 1 {
		t.Fatalf("claim after rollback = job %d attempts %d, want job %d attempts 1", claimedA2.ID, claimedA2.Attempts, jobA.ID)
	}

	if err := q.CompleteJob(ctx, jobA.ID); err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}
	done, err := q.GetJob(ctx, jobA.ID)
	if err != nil || done.Status != "done" || done.LockedBy.Valid || done.LockedAt.Valid || done.LastError != "" {
		t.Fatalf("completed job = %+v, %v; want done with cleared lock", done, err)
	}
	if err := q.CompleteJob(ctx, jobB.ID); err != nil {
		t.Fatalf("CompleteJob(jobB): %v", err)
	}

	canceled, err := q.CancelPendingJobsForEvent(ctx, eventID)
	if err != nil || canceled != 2 {
		t.Fatalf("CancelPendingJobsForEvent = %d, %v; want 2 (jobs C and D)", canceled, err)
	}
	for _, id := range []int64{jobC.ID, jobD.ID} {
		job, err := q.GetJob(ctx, id)
		if err != nil || job.Status != "canceled" {
			t.Fatalf("job %d status = %q, %v; want canceled", id, job.Status, err)
		}
	}
	if _, err := q.ClaimJob(ctx, lockedBy("worker-3")); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("ClaimJob with no pending due jobs = %v, want pgx.ErrNoRows", err)
	}
}

func TestM2JobRetryRequeueAndFail(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, _, _ := m2Seed(t, pool)

	job, err := q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind:        "gamebox.provision",
		Payload:     []byte(fmt.Sprintf(`{"event_id":%d}`, eventID)),
		RunAt:       pgtype.Timestamptz{Time: time.Now(), Valid: true},
		MaxAttempts: 3,
	})
	if err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	if job.Status != "pending" || job.Attempts != 0 || job.MaxAttempts != 3 {
		t.Fatalf("enqueued job = %+v, want pending/0/3", job)
	}
	lockedBy := pgtype.Text{String: "worker-1", Valid: true}
	if claimed, err := q.ClaimJob(ctx, lockedBy); err != nil || claimed.ID != job.ID || claimed.Attempts != 1 {
		t.Fatalf("ClaimJob = %+v, %v; want job %d attempts 1", claimed, err, job.ID)
	}

	if err := q.RetryJob(ctx, db.RetryJobParams{ID: job.ID, LastError: "flaky", DelaySeconds: 0}); err != nil {
		t.Fatalf("RetryJob: %v", err)
	}
	retried, err := q.GetJob(ctx, job.ID)
	if err != nil || retried.Status != "pending" || retried.LastError != "flaky" || retried.LockedBy.Valid || retried.LockedAt.Valid {
		t.Fatalf("retried job = %+v, %v; want pending/flaky with cleared lock", retried, err)
	}
	if claimed, err := q.ClaimJob(ctx, lockedBy); err != nil || claimed.ID != job.ID || claimed.Attempts != 2 {
		t.Fatalf("ClaimJob after retry = %+v, %v; want job %d attempts 2", claimed, err, job.ID)
	}

	if _, err := pool.Exec(ctx,
		`UPDATE jobs SET locked_at = now() - interval '5 minutes' WHERE id=$1`, job.ID); err != nil {
		t.Fatalf("age job lock: %v", err)
	}
	requeued, err := q.RequeueStaleJobs(ctx, 60)
	if err != nil || requeued != 1 {
		t.Fatalf("RequeueStaleJobs = %d, %v; want 1", requeued, err)
	}
	stale, err := q.GetJob(ctx, job.ID)
	if err != nil || stale.Status != "pending" || stale.Attempts != 2 || stale.LockedBy.Valid || stale.LockedAt.Valid {
		t.Fatalf("requeued job = %+v, %v; want pending/attempts 2 with cleared lock", stale, err)
	}
	if claimed, err := q.ClaimJob(ctx, lockedBy); err != nil || claimed.ID != job.ID || claimed.Attempts != 3 {
		t.Fatalf("ClaimJob after requeue = %+v, %v; want job %d attempts 3", claimed, err, job.ID)
	}

	if err := q.FailJob(ctx, db.FailJobParams{ID: job.ID, LastError: "gave up"}); err != nil {
		t.Fatalf("FailJob: %v", err)
	}
	failed, err := q.GetJob(ctx, job.ID)
	if err != nil || failed.Status != "failed" || failed.LastError != "gave up" || failed.Attempts != 3 || failed.LockedBy.Valid || failed.LockedAt.Valid {
		t.Fatalf("failed job = %+v, %v; want failed/gave up/attempts 3 with cleared lock", failed, err)
	}
	if err := q.TouchJob(ctx, job.ID); err != nil {
		t.Fatalf("TouchJob: %v", err)
	}
	touched, err := q.GetJob(ctx, job.ID)
	if err != nil || touched.LockedAt.Valid {
		t.Fatalf("TouchJob on failed job set locked_at = %v, %v; want unchanged (NULL)", touched.LockedAt, err)
	}
}

func TestM2ListApprovedTeamsAndEnabledTargets(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, _, _ := m2Seed(t, pool)

	if _, err := pool.Exec(ctx,
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1, 'Red', 'inv-red', 'approved')`,
		eventID); err != nil {
		t.Fatalf("seed approved team: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO targets (event_id, name, image, internal_port, enabled, order_index) VALUES ($1, 'api', 'api:latest', 8080, false, 1)`,
		eventID); err != nil {
		t.Fatalf("seed disabled target: %v", err)
	}

	teams, err := q.ListApprovedTeamsByEvent(ctx, eventID)
	if err != nil || len(teams) != 1 {
		t.Fatalf("ListApprovedTeamsByEvent = %d teams, %v; want 1", len(teams), err)
	}
	if teams[0].Name != "Red" {
		t.Fatalf("approved team = %q, want Red (pending Blue excluded)", teams[0].Name)
	}

	targets, err := q.ListEnabledTargetsByEvent(ctx, eventID)
	if err != nil || len(targets) != 1 {
		t.Fatalf("ListEnabledTargetsByEvent = %d targets, %v; want 1", len(targets), err)
	}
	if targets[0].Name != "web" {
		t.Fatalf("enabled target = %q, want web (disabled api excluded)", targets[0].Name)
	}
}

func TestM2DefaultsAndChecks(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	ctx := context.Background()
	eventID, teamID, targetID := m2Seed(t, pool)

	var jobStatus, jobLastError string
	var jobAttempts, jobMaxAttempts int32
	if err := pool.QueryRow(ctx,
		`INSERT INTO jobs (kind) VALUES ('test') RETURNING status, attempts, max_attempts, last_error`).
		Scan(&jobStatus, &jobAttempts, &jobMaxAttempts, &jobLastError); err != nil {
		t.Fatalf("insert job with defaults: %v", err)
	}
	if jobStatus != "pending" || jobAttempts != 0 || jobMaxAttempts != 3 || jobLastError != "" {
		t.Fatalf("job defaults = %q/%d/%d/%q, want pending/0/3/\"\"", jobStatus, jobAttempts, jobMaxAttempts, jobLastError)
	}
	_, err := pool.Exec(ctx, `INSERT INTO jobs (kind, status) VALUES ('test', 'bogus')`)
	requirePgError(t, err, "23514", "jobs_status_check")

	var indexDef string
	if err := pool.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND indexname='jobs_claim_idx'`).
		Scan(&indexDef); err != nil {
		t.Fatalf("jobs_claim_idx missing: %v", err)
	}
	if !strings.Contains(indexDef, "WHERE") || !strings.Contains(indexDef, "'pending'") {
		t.Fatalf("jobs_claim_idx = %q, want partial index on status='pending'", indexDef)
	}

	_, err = pool.Exec(ctx,
		`INSERT INTO gameboxes (event_id, team_id, target_id, status) VALUES ($1,$2,$3,'bogus')`,
		eventID, teamID, targetID)
	requirePgError(t, err, "23514", "gameboxes_status_check")

	gb, err := q.CreateGamebox(ctx, db.CreateGameboxParams{EventID: eventID, TeamID: teamID, TargetID: targetID})
	if err != nil {
		t.Fatalf("CreateGamebox: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE gameboxes SET host_port=70000 WHERE id=$1`, gb.ID)
	requirePgError(t, err, "23514", "gameboxes_host_port_check")
	_, err = pool.Exec(ctx, `UPDATE gameboxes SET host_port=0 WHERE id=$1`, gb.ID)
	requirePgError(t, err, "23514", "gameboxes_host_port_check")

	_, err = pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id) VALUES (0, $1)`, eventID)
	requirePgError(t, err, "23514", "port_allocations_port_check")
	_, err = pool.Exec(ctx,
		`INSERT INTO port_allocations (port, event_id) VALUES (70000, $1)`, eventID)
	requirePgError(t, err, "23514", "port_allocations_port_check")
}
