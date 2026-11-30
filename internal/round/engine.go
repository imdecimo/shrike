package round

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/anticheat"
	"github.com/decimo/shrike/internal/checker"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/flag"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

type Config struct {
	Pool                      *pgxpool.Pool
	Logger                    *slog.Logger
	Gameboxes                 *gamebox.Service
	Keyring                   *flag.Keyring
	CheckerDir                string
	PublicHost                string
	CheckTimeout              time.Duration
	SettleTimeout             time.Duration
	CheckGlobalConcurrency    int
	CheckPerTargetConcurrency int
	Publisher                 *realtime.Publisher
	Alerts                    *anticheat.Service
}

type Engine struct {
	pool          *pgxpool.Pool
	q             *db.Queries
	log           *slog.Logger
	gameboxes     *gamebox.Service
	keyring       *flag.Keyring
	checkerDir    string
	publicHost    string
	checkTimeout  time.Duration
	settleTimeout time.Duration
	limiter       *checker.Limiter
	pub           *realtime.Publisher
	alerts        *anticheat.Service
}

func New(cfg Config) *Engine {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.CheckTimeout <= 0 {
		cfg.CheckTimeout = 10 * time.Second
	}
	if cfg.SettleTimeout <= 0 {
		cfg.SettleTimeout = 60 * time.Second
	}
	return &Engine{
		pool: cfg.Pool, q: db.New(cfg.Pool), log: cfg.Logger,
		gameboxes: cfg.Gameboxes, keyring: cfg.Keyring,
		checkerDir: cfg.CheckerDir, publicHost: cfg.PublicHost,
		checkTimeout: cfg.CheckTimeout, settleTimeout: cfg.SettleTimeout,
		limiter: checker.NewLimiter(cfg.CheckGlobalConcurrency, cfg.CheckPerTargetConcurrency),
		pub:     cfg.Publisher, alerts: cfg.Alerts,
	}
}

func (e *Engine) HandleStartJob(ctx context.Context, payload json.RawMessage) error {
	var p StartPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 || p.Seq <= 0 {
		return errors.New("round.start: 缺少 event_id/seq")
	}
	unlock, err := e.gameboxes.AcquireEventLock(ctx, p.EventID)
	if err != nil {
		return err
	}
	defer unlock()

	ev, err := e.q.GetEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	// Create the round before any status gate: if the event is paused while this
	// job is in flight, a scheduled round is left behind for ResumeTx to re-arm
	// instead of stranding the event with no round at all.
	roundRow, err := e.q.CreateRound(ctx, db.CreateRoundParams{
		EventID: p.EventID, Seq: p.Seq,
		PlannedStartAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		return err
	}
	if roundRow.Status == "settled" || roundRow.Status == "aborted" {
		return nil
	}
	if ev.Status != string(event.StatusRunning) {
		return nil
	}
	// Only the first round provisions. Later rounds must not resurrect boxes a
	// referee deliberately left error/stopped; a reset is the explicit repair.
	if p.Seq == 1 {
		report, err := e.gameboxes.ProvisionLocked(ctx, p.EventID)
		if err != nil {
			if report.Created+report.Skipped == 0 {
				return err
			}
			e.log.Warn("round start continuing with failed gameboxes",
				"event_id", p.EventID, "seq", p.Seq,
				"created", report.Created, "skipped", report.Skipped, "failed", report.Failed, "error", err)
		}
	}
	// Re-check the status while holding the event row share lock. A pause that
	// committed after the read above either waits for this transaction or wins
	// the lock first; in both cases StartRound only runs while the event is
	// still running.
	started := false
	if err := e.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		status, err := q.GetEventStatusForShare(ctx, p.EventID)
		if err != nil {
			return err
		}
		if status != string(event.StatusRunning) {
			return nil
		}
		rows, err := q.StartRound(ctx, db.StartRoundParams{
			ID: roundRow.ID, DurationSeconds: ev.RoundDurationSeconds,
		})
		if err != nil {
			return err
		}
		started = rows > 0
		return nil
	}); err != nil {
		return err
	}
	if !started {
		return nil
	}
	roundRow, err = e.q.GetRound(ctx, roundRow.ID)
	if err != nil {
		return err
	}
	if roundRow.Status != "running" {
		return nil
	}
	details, err := e.gameboxes.DetailsForEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if err := e.rotateAndInject(ctx, ev, roundRow, details); err != nil {
		e.log.Warn("flag rotation completed with failures", "event_id", p.EventID, "round_id", roundRow.ID, "error", err)
	}
	// Rotation can mark gameboxes status=error; re-read so checks only go to
	// boxes that are still running.
	details, err = e.gameboxes.DetailsForEvent(ctx, p.EventID)
	if err != nil {
		return err
	}
	if err := e.enqueueChecks(ctx, roundRow, details); err != nil {
		return err
	}
	if roundRow.EndedAt.Valid {
		pending, err := e.q.CountPendingRoundJobs(ctx, db.CountPendingRoundJobsParams{
			Kind: JobKindRoundSettle, EventID: p.EventID, RoundID: roundRow.ID,
		})
		if err != nil {
			return err
		}
		if pending == 0 {
			if _, err := EnqueueSettle(ctx, e.q, p.EventID, roundRow.ID, roundRow.EndedAt.Time); err != nil {
				return err
			}
		}
	}
	e.audit(ctx, p.EventID, roundRow.ID, "round.started", map[string]any{"seq": roundRow.Seq, "gameboxes": len(details)})
	e.publishRound(ctx, p.EventID)
	return nil
}

func (e *Engine) rotateAndInject(ctx context.Context, ev db.Event, roundRow db.Round, details []gamebox.GameboxDetail) error {
	gen := e.keyring.Generator(ev.FlagFormat)
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	for _, detail := range details {
		if detail.Gamebox.Status != "running" {
			continue
		}
		detail := detail
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := e.rotateOne(ctx, gen, roundRow, detail); err != nil {
				mu.Lock()
				failures = append(failures, err)
				mu.Unlock()
				e.gameboxes.MarkError(ctx, detail.Gamebox.ID, err)
				e.log.Warn("flag injection failed", "gamebox_id", detail.Gamebox.ID, "error", err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(failures...)
}

func (e *Engine) rotateOne(ctx context.Context, gen *flag.Generator, roundRow db.Round, detail gamebox.GameboxDetail) error {
	gb := detail.Gamebox
	plain := ""
	if gb.CurrentFlagRound.Valid && gb.CurrentFlagRound.Int64 == int64(roundRow.Seq) && len(gb.CurrentFlagCiphertext) > 0 {
		decrypted, err := gen.Decrypt(gb.CurrentFlagCiphertext)
		if err != nil {
			return err
		}
		plain = decrypted
	} else {
		generated, hash, ciphertext, err := gen.Generate()
		if err != nil {
			return err
		}
		if err := e.q.UpdateGameboxFlag(ctx, db.UpdateGameboxFlagParams{
			ID: gb.ID, CurrentFlagCiphertext: ciphertext, CurrentFlagHash: hash,
			CurrentFlagRound: pgtype.Int8{Int64: int64(roundRow.Seq), Valid: true},
		}); err != nil {
			return err
		}
		plain = generated
	}

	switch detail.Target.FlagDelivery {
	case "file":
		if !detail.Target.FlagFilePath.Valid {
			return errors.New("文件型 Flag 缺少 flag_file_path")
		}
		return e.gameboxes.WriteFile(ctx, gb.ID, detail.Target.FlagFilePath.String, []byte(plain+"\n"))
	case "checker":
		chk, err := checker.ForTarget(detail.Target, e.checkerDir)
		if err != nil {
			return err
		}
		if !gb.HostPort.Valid {
			return errors.New("实例没有宿主端口")
		}
		if err := chk.Put(ctx, checker.Input{
			Host: e.publicHost, Port: int(gb.HostPort.Int32),
			TeamID: detail.Team.ID, TeamName: detail.Team.Name,
			TargetName: detail.Target.Name, Round: int(roundRow.Seq),
			Flag: plain, Timeout: e.checkTimeout,
		}); err != nil {
			// The error may quote checker output containing the flag; redact it
			// before it reaches last_error, logs or audit rows.
			msg := err.Error()
			if plain != "" {
				msg = strings.ReplaceAll(msg, plain, "[REDACTED]")
			}
			return fmt.Errorf("%s", msg)
		}
		return nil
	case "none":
		return nil
	default:
		return fmt.Errorf("未知 Flag 交付方式 %q", detail.Target.FlagDelivery)
	}
}

func (e *Engine) enqueueChecks(ctx context.Context, roundRow db.Round, details []gamebox.GameboxDetail) error {
	for _, detail := range details {
		if detail.Gamebox.Status != "running" {
			continue
		}
		count, err := e.q.CountCheckResultsByRoundGamebox(ctx, db.CountCheckResultsByRoundGameboxParams{
			RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID,
		})
		if err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		pending, err := e.q.CountPendingCheckJobs(ctx, db.CountPendingCheckJobsParams{
			RoundID: roundRow.ID, GameboxID: detail.Gamebox.ID,
		})
		if err != nil {
			return err
		}
		if pending > 0 {
			continue
		}
		if _, err := EnqueueCheck(ctx, e.q, roundRow.EventID, roundRow.ID, detail.Gamebox.ID); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) audit(ctx context.Context, eventID, roundID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	if err := e.q.InsertEventAuditLog(ctx, db.InsertEventAuditLogParams{
		EventID:    pgtype.Int8{Int64: eventID, Valid: true},
		Action:     action,
		TargetType: pgtype.Text{String: "round", Valid: true},
		TargetID:   pgtype.Text{String: fmt.Sprintf("%d", roundID), Valid: true},
		Detail:     raw,
	}); err != nil {
		e.log.Error("round audit insert failed", "event_id", eventID, "round_id", roundID, "error", err)
	}
}

func roundTimePtr(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

// publishRound sends the current round state. A settle or pause can race the
// read, so the caller re-reads instead of trusting an older row.
func (e *Engine) publishRound(ctx context.Context, eventID int64) {
	if e.pub == nil {
		return
	}
	ev, err := e.q.GetEvent(ctx, eventID)
	if err != nil {
		return
	}
	var info *realtime.RoundInfo
	row, err := e.q.GetLatestRound(ctx, eventID)
	if err == nil && (row.Status == "running" || row.Status == "settling") {
		info = &realtime.RoundInfo{
			ID: row.ID, Seq: row.Seq, Status: row.Status,
			StartedAt: roundTimePtr(row.StartedAt), EndedAt: roundTimePtr(row.EndedAt),
			PausedAt: roundTimePtr(row.PausedAt),
		}
	}
	e.pub.Publish(eventID, "round", realtime.Round{EventStatus: ev.Status, Round: info})
}
