package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func testWorker(t *testing.T, handlers map[string]Handler) (*Worker, *db.Queries) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	w := New(Config{
		Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ID: "test-worker", PollInterval: time.Millisecond, Concurrency: 1,
		Handlers: handlers,
	})
	return w, q
}

func enqueue(t *testing.T, q *db.Queries, kind string, maxAttempts int32) db.Job {
	t.Helper()
	job, err := q.EnqueueJob(context.Background(), db.EnqueueJobParams{
		Kind: kind, Payload: []byte(`{"event_id":1}`),
		RunAt:       pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		MaxAttempts: maxAttempts,
	})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return job
}

func TestWorkerCompletesJob(t *testing.T) {
	var calls int32
	w, q := testWorker(t, map[string]Handler{
		"ok": func(context.Context, json.RawMessage) error {
			atomic.AddInt32(&calls, 1)
			return nil
		},
	})
	job := enqueue(t, q, "ok", 3)
	processed, err := w.ProcessOne(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessOne = %v, %v", processed, err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
	got, err := q.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if got.Status != "done" || got.Attempts != 1 {
		t.Fatalf("job = %s/%d, want done/1", got.Status, got.Attempts)
	}
}

func TestWorkerRetriesThenFails(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{
		"fail": func(context.Context, json.RawMessage) error { return errors.New("boom") },
	})
	job := enqueue(t, q, "fail", 2)

	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("first ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "pending" || got.Attempts != 1 || got.LastError != "boom" {
		t.Fatalf("after first failure = %s/%d/%q", got.Status, got.Attempts, got.LastError)
	}
	if _, err := w.cfg.Pool.Exec(context.Background(),
		`UPDATE jobs SET run_at=now() - interval '1 second' WHERE id=$1`, job.ID); err != nil {
		t.Fatalf("make runnable: %v", err)
	}
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("second ProcessOne: %v", err)
	}
	got, _ = q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.Attempts != 2 {
		t.Fatalf("after second failure = %s/%d, want failed/2", got.Status, got.Attempts)
	}
}

func TestWorkerRecoversPanic(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{
		"panic": func(context.Context, json.RawMessage) error { panic("kaboom") },
	})
	job := enqueue(t, q, "panic", 1)
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.LastError == "" {
		t.Fatalf("panic job = %s/%q, want failed with error", got.Status, got.LastError)
	}
}

func TestWorkerRequeuesStaleJobs(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{"ok": func(context.Context, json.RawMessage) error { return nil }})
	job := enqueue(t, q, "ok", 3)
	if _, err := w.cfg.Pool.Exec(context.Background(),
		`UPDATE jobs SET status='running', locked_by='dead', locked_at=now() - interval '10 minutes' WHERE id=$1`,
		job.ID); err != nil {
		t.Fatalf("mark stale: %v", err)
	}
	if err := w.RequeueOrphaned(context.Background()); err != nil {
		t.Fatalf("RequeueOrphaned: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "pending" || got.LockedBy.Valid {
		t.Fatalf("stale job = %+v, want pending with no lock", got)
	}
}

// A crash leaves a fresh locked_at because the heartbeat stopped only when the
// process died. Startup must still requeue it.
func TestWorkerRequeuesFreshRunningJob(t *testing.T) {
	w, q := testWorker(t, map[string]Handler{"ok": func(context.Context, json.RawMessage) error { return nil }})
	job := enqueue(t, q, "ok", 3)
	if _, err := w.cfg.Pool.Exec(context.Background(),
		`UPDATE jobs SET status='running', locked_by='dead', locked_at=now() WHERE id=$1`,
		job.ID); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if err := w.RequeueOrphaned(context.Background()); err != nil {
		t.Fatalf("RequeueOrphaned: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "pending" || got.LockedBy.Valid || got.LockedAt.Valid {
		t.Fatalf("running job = %+v, want pending with no lock", got)
	}
}

func TestWorkerProcessOneReturnsFalseWhenIdle(t *testing.T) {
	w, _ := testWorker(t, nil)
	processed, err := w.ProcessOne(context.Background())
	if err != nil || processed {
		t.Fatalf("ProcessOne = %v, %v, want false/nil", processed, err)
	}
}

func TestWorkerUnknownKindFails(t *testing.T) {
	w, q := testWorker(t, nil)
	job := enqueue(t, q, "missing", 1)
	if _, err := w.ProcessOne(context.Background()); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	got, _ := q.GetJob(context.Background(), job.ID)
	if got.Status != "failed" || got.LastError == "" {
		t.Fatalf("unknown kind job = %s/%q", got.Status, got.LastError)
	}
}

func TestWorkerShutdownRequeuesWithoutBackoff(t *testing.T) {
	started := make(chan struct{})
	w, q := testWorker(t, map[string]Handler{
		"slow": func(ctx context.Context, _ json.RawMessage) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	job := enqueue(t, q, "slow", 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		processed bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		processed, err := w.ProcessOne(ctx)
		done <- result{processed: processed, err: err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start")
	}
	cancel()

	var got result
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ProcessOne did not return after shutdown")
	}
	if !got.processed || got.err != nil {
		t.Fatalf("ProcessOne = %v, %v, want true/nil", got.processed, got.err)
	}

	row, err := q.GetJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if row.Status != "pending" {
		t.Fatalf("status = %q, want pending", row.Status)
	}
	if row.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", row.Attempts)
	}
	// A shutdown requeue applies no backoff; the 1s tolerance only absorbs
	// clock skew between this process and the database.
	if !row.RunAt.Valid || row.RunAt.Time.After(time.Now().Add(time.Second)) {
		t.Fatalf("run_at = %v, want now (no backoff)", row.RunAt)
	}
	if !strings.Contains(row.LastError, "worker stopped") {
		t.Fatalf("last_error = %q, want shutdown marker", row.LastError)
	}
}

func TestWorkerClaimsOnlyConfiguredKinds(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	var calls int32
	w := New(Config{
		Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ID: "kind-worker", PollInterval: time.Millisecond, Concurrency: 1,
		Kinds: []string{"mine"},
		Handlers: map[string]Handler{
			"mine": func(context.Context, json.RawMessage) error {
				atomic.AddInt32(&calls, 1)
				return nil
			},
		},
	})
	other := enqueue(t, q, "other", 3)
	mine := enqueue(t, q, "mine", 3)
	processed, err := w.ProcessOne(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessOne = %v, %v", processed, err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
	gotMine, _ := q.GetJob(context.Background(), mine.ID)
	gotOther, _ := q.GetJob(context.Background(), other.ID)
	if gotMine.Status != "done" {
		t.Fatalf("mine job = %s, want done", gotMine.Status)
	}
	if gotOther.Status != "pending" {
		t.Fatalf("other job = %s, want pending (a different worker owns that kind)", gotOther.Status)
	}
}
