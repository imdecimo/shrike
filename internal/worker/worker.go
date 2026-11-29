package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
)

// Handler runs one claimed job. A nil error marks the job done; any other
// error is recorded on the job row and retried until max_attempts is reached.
type Handler func(ctx context.Context, payload json.RawMessage) error

type Config struct {
	Pool         *pgxpool.Pool
	Logger       *slog.Logger
	ID           string
	PollInterval time.Duration
	Lease        time.Duration
	Concurrency  int
	// Kinds restricts this worker to the listed job kinds. Empty means all
	// kinds. Two workers can then share one queue without claiming each
	// other's jobs.
	Kinds []string
	// SkipRequeueOrphaned lets a caller run RequeueOrphaned once while
	// starting several workers against the same pool.
	SkipRequeueOrphaned bool
	Handlers            map[string]Handler
}

type Worker struct {
	cfg Config
	q   *db.Queries
}

func New(cfg Config) *Worker {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.Lease <= 0 {
		cfg.Lease = time.Minute
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	if cfg.ID == "" {
		host, _ := os.Hostname()
		cfg.ID = fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())
	}
	return &Worker{cfg: cfg, q: db.New(cfg.Pool)}
}

// Run requeues jobs orphaned by a previous process and then polls the queue
// until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	if !w.cfg.SkipRequeueOrphaned {
		if err := w.RequeueOrphaned(ctx); err != nil {
			w.cfg.Logger.Warn("requeue orphaned jobs failed", "error", err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < w.cfg.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx)
		}()
	}
	<-ctx.Done()
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		processed, err := w.ProcessOne(ctx)
		if err != nil {
			w.cfg.Logger.Warn("job processing failed", "error", err)
		}
		if processed && err == nil {
			continue
		}
		timer := time.NewTimer(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// ProcessOne claims at most one job and runs it. It returns false when the
// queue is empty. A returned error is a queue/storage error, not a handler
// error: handler failures are recorded on the job row.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	var (
		job db.Job
		err error
	)
	if len(w.cfg.Kinds) > 0 {
		job, err = w.q.ClaimJobOfKinds(ctx, db.ClaimJobOfKindsParams{
			LockedBy: pgtype.Text{String: w.cfg.ID, Valid: true},
			Kinds:    w.cfg.Kinds,
		})
	} else {
		job, err = w.q.ClaimJob(ctx, pgtype.Text{String: w.cfg.ID, Valid: true})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
	defer stopHeartbeat()
	go w.heartbeat(heartbeatCtx, job.ID)

	handler, ok := w.cfg.Handlers[job.Kind]
	var runErr error
	if !ok {
		runErr = fmt.Errorf("未知任务类型 %q", job.Kind)
	} else {
		runErr = safeRun(handler, ctx, job.Payload)
	}
	stopHeartbeat()

	// Finalizing must not depend on the request context: a shutdown that
	// cancels ctx after the handler finished would otherwise strand the row in
	// running. Every finalize call gets a fresh bounded context.
	finalize, cancelFinalize := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFinalize()

	if runErr == nil {
		return true, w.q.CompleteJob(finalize, job.ID)
	}
	if ctx.Err() != nil {
		// Shutdown cancelled the handler: put the job back at the front of the
		// queue so a restart picks it up immediately instead of waiting out a
		// backoff delay.
		requeueErr := w.q.RetryJob(finalize, db.RetryJobParams{ID: job.ID, LastError: "worker stopped", DelaySeconds: 0})
		if requeueErr != nil {
			w.cfg.Logger.Warn("shutdown requeue failed", "job", job.ID, "error", requeueErr)
		}
		return true, requeueErr
	}
	if job.Attempts >= job.MaxAttempts {
		return true, w.q.FailJob(finalize, db.FailJobParams{ID: job.ID, LastError: runErr.Error()})
	}
	return true, w.q.RetryJob(finalize, db.RetryJobParams{
		ID: job.ID, LastError: runErr.Error(), DelaySeconds: backoffSeconds(job.Attempts),
	})
}

// RequeueOrphaned puts every running job back in the queue. The deployment runs
// exactly one worker process, so any running job at startup belongs to a
// process that crashed, was OOMed or exited without finalizing — a fresh
// locked_at heartbeat does not make it live. With more than one worker this
// would steal jobs from its peers and must be restricted to the stale rows.
func (w *Worker) RequeueOrphaned(ctx context.Context) error {
	_, err := w.q.RequeueRunningJobs(ctx)
	return err
}

func (w *Worker) heartbeat(ctx context.Context, jobID int64) {
	ticker := time.NewTicker(w.cfg.Lease / 2)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			touchCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = w.q.TouchJob(touchCtx, jobID)
			cancel()
		}
	}
}

func safeRun(handler Handler, ctx context.Context, payload json.RawMessage) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return handler(ctx, payload)
}

func backoffSeconds(attempts int32) int32 {
	if attempts > 6 {
		return 60
	}
	return 1 << attempts
}
