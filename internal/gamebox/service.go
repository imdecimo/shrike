package gamebox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

var (
	ErrEventState     = errors.New("gamebox: 当前赛事状态不允许该操作")
	ErrBusy           = errors.New("gamebox: 实例正在创建或重置")
	ErrGameboxesExist = errors.New("gamebox: 仍有未回收的实例")
)

const (
	JobKindProvision = "gamebox.provision"
	JobKindStop      = "gamebox.stop"
	JobKindTeardown  = "gamebox.teardown"
)

type ProvisionPayload struct {
	EventID int64 `json:"event_id"`
}

type TeardownPayload struct {
	EventID int64 `json:"event_id"`
	Remove  bool  `json:"remove"`
}

type ServiceConfig struct {
	Pool        *pgxpool.Pool
	Logger      *slog.Logger
	Runtime     Runtime
	Ports       PortPool
	Concurrency int
}

type Service struct {
	pool        *pgxpool.Pool
	q           *db.Queries
	rt          Runtime
	ports       PortPool
	log         *slog.Logger
	concurrency int
	locks       sync.Map
}

func NewService(cfg ServiceConfig) *Service {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	return &Service{
		pool: cfg.Pool, q: db.New(cfg.Pool), rt: cfg.Runtime,
		ports: cfg.Ports, log: cfg.Logger, concurrency: cfg.Concurrency,
	}
}

type GameboxView struct {
	ID           int64     `json:"id"`
	EventID      int64     `json:"event_id"`
	TeamID       int64     `json:"team_id"`
	TeamName     string    `json:"team_name"`
	TargetID     int64     `json:"target_id"`
	TargetName   string    `json:"target_name"`
	InternalPort int32     `json:"internal_port"`
	ContainerID  string    `json:"container_id,omitempty"`
	HostPort     *int32    `json:"host_port,omitempty"`
	Status       string    `json:"status"`
	LastError    string    `json:"last_error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type GameboxError struct {
	GameboxID int64  `json:"gamebox_id"`
	Team      string `json:"team"`
	Target    string `json:"target"`
	Error     string `json:"error"`
}

type ProvisionReport struct {
	Teams   int            `json:"teams"`
	Targets int            `json:"targets"`
	Created int            `json:"created"`
	Skipped int            `json:"skipped"`
	Failed  int            `json:"failed"`
	Errors  []GameboxError `json:"errors,omitempty"`
}

func CanProvision(status event.Status) bool {
	switch status {
	case event.StatusReady, event.StatusRunning, event.StatusPaused:
		return true
	}
	return false
}

func CanReset(status event.Status) bool {
	switch status {
	case event.StatusReady, event.StatusRunning, event.StatusPaused:
		return true
	}
	return false
}

func (s *Service) List(ctx context.Context, eventID int64) ([]GameboxView, error) {
	rows, err := s.q.ListGameboxesWithNames(ctx, eventID)
	if err != nil {
		return nil, err
	}
	out := make([]GameboxView, 0, len(rows))
	for _, row := range rows {
		view := GameboxView{
			ID:           row.ID,
			EventID:      row.EventID,
			TeamID:       row.TeamID,
			TeamName:     row.TeamName,
			TargetID:     row.TargetID,
			TargetName:   row.TargetName,
			InternalPort: row.InternalPort,
			ContainerID:  textFrom(row.ContainerID),
			Status:       row.Status,
			LastError:    row.LastError,
		}
		if row.HostPort.Valid {
			port := row.HostPort.Int32
			view.HostPort = &port
		}
		if row.CreatedAt.Valid {
			view.CreatedAt = row.CreatedAt.Time.UTC()
		}
		if row.UpdatedAt.Valid {
			view.UpdatedAt = row.UpdatedAt.Time.UTC()
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *Service) Provision(ctx context.Context, eventID int64) (ProvisionReport, error) {
	unlock := s.lockEvent(eventID)
	defer unlock()

	var report ProvisionReport
	ev, err := s.q.GetEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	if !CanProvision(event.Status(ev.Status)) {
		return report, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	teams, err := s.q.ListApprovedTeamsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	targets, err := s.q.ListEnabledTargetsByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	report.Teams, report.Targets = len(teams), len(targets)

	type pair struct {
		team   db.Team
		target db.Target
	}
	pairs := make([]pair, 0, len(teams)*len(targets))
	for _, team := range teams {
		for _, tg := range targets {
			pairs = append(pairs, pair{team: team, target: tg})
		}
	}

	sem := make(chan struct{}, s.concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, p := range pairs {
		gb, err := s.q.CreateGamebox(ctx, db.CreateGameboxParams{
			EventID: eventID, TeamID: p.team.ID, TargetID: p.target.ID,
		})
		if err != nil {
			mu.Lock()
			report.Failed++
			report.Errors = append(report.Errors, GameboxError{
				Team: p.team.Name, Target: p.target.Name, Error: err.Error(),
			})
			mu.Unlock()
			continue
		}
		switch gb.Status {
		case "running", "creating", "stopped", "removed":
			mu.Lock()
			report.Skipped++
			mu.Unlock()
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(gbID int64, teamName, targetName string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.provisionOne(ctx, gbID); err != nil {
				mu.Lock()
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{
					GameboxID: gbID, Team: teamName, Target: targetName, Error: err.Error(),
				})
				mu.Unlock()
				return
			}
			mu.Lock()
			report.Created++
			mu.Unlock()
		}(gb.ID, p.team.Name, p.target.Name)
	}
	wg.Wait()

	if report.Failed > 0 {
		return report, fmt.Errorf("gamebox: %d 个实例创建失败", report.Failed)
	}
	return report, nil
}

func (s *Service) provisionOne(ctx context.Context, gameboxID int64) error {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return err
	}
	ev, err := s.q.GetEvent(ctx, gb.EventID)
	if err != nil {
		return err
	}
	if !CanProvision(event.Status(ev.Status)) {
		return fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return err
	}

	if gb.ContainerID.Valid {
		handle := Handle{
			ContainerID: gb.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort: int32From(gb.HostPort),
		}
		st, inspectErr := s.rt.Inspect(ctx, handle)
		switch {
		case inspectErr == nil && st.Running:
			return s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
				ID: gb.ID, ContainerID: st.ContainerID, HostPort: st.HostPort,
			})
		case inspectErr != nil && !errors.Is(inspectErr, ErrNotFound):
			return inspectErr
		}
	}

	claimed, err := s.q.BeginGameboxProvision(ctx, gameboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if claimed.ContainerID.Valid {
		handle := Handle{ContainerID: claimed.ContainerID.String, InternalPort: tg.InternalPort}
		if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(ctx, gameboxID, err)
			return err
		}
	}

	network, err := s.rt.EnsureNetwork(ctx, gb.EventID)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	if _, err := s.rt.EnsureImage(ctx, tg.Image); err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	port, _, err := s.ensurePort(ctx, claimed)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	spec, err := buildSpec(claimed, tg, network, port)
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}

	handle, err := s.rt.Create(ctx, spec)
	if err != nil && isPortConflict(err) {
		newPort, allocErr := s.reallocatePort(ctx, claimed)
		if allocErr == nil {
			spec.HostPort = newPort
			handle, err = s.rt.Create(ctx, spec)
		}
	}
	if err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	if err := s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
		ID: claimed.ID, ContainerID: handle.ContainerID, HostPort: handle.HostPort,
	}); err != nil {
		s.failGamebox(ctx, gameboxID, err)
		return err
	}
	s.audit(ctx, gb.EventID, gameboxID, "gamebox.created", map[string]any{
		"container_id": handle.ContainerID,
		"host_port":    handle.HostPort,
	})
	return nil
}

func buildSpec(gb db.Gamebox, tg db.Target, network string, port int32) (Spec, error) {
	in := target.FromDB(tg)
	env := in.Env
	if env == nil {
		env = map[string]string{}
	}
	cpu := in.CPULimit
	if cpu <= 0 {
		cpu = 1
	}
	mem := int64(tg.MemoryMb)
	if mem <= 0 {
		mem = 512
	}
	pids := int64(tg.PidsLimit)
	if pids <= 0 {
		pids = 256
	}
	return Spec{
		GameboxID: gb.ID, EventID: gb.EventID, TeamID: gb.TeamID, TargetID: gb.TargetID,
		Image: tg.Image, InternalPort: tg.InternalPort, HostPort: port, Env: env,
		CPULimit: cpu, MemoryMB: mem, PIDsLimit: pids, NetworkName: network,
	}, nil
}

func (s *Service) ensurePort(ctx context.Context, gb db.Gamebox) (int32, bool, error) {
	if gb.HostPort.Valid {
		port := gb.HostPort.Int32
		allocs, err := s.q.GetPortAllocationForGamebox(ctx, gb.ID)
		if err != nil {
			return 0, false, err
		}
		owned := false
		for _, alloc := range allocs {
			if alloc.Port == port {
				owned = true
				break
			}
		}
		if owned && PortFree(port) {
			return port, false, nil
		}
		if err := s.inTx(ctx, func(tx pgx.Tx) error {
			return s.ports.Release(ctx, tx, gb.ID)
		}); err != nil {
			return 0, false, err
		}
	}

	var port int32
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		allocated, err := s.ports.Allocate(ctx, tx, gb.EventID, gb.ID)
		if err != nil {
			return err
		}
		port = allocated
		_, err = tx.Exec(ctx, `UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`, gb.ID, allocated)
		return err
	})
	return port, gb.HostPort.Valid, err
}

func (s *Service) reallocatePort(ctx context.Context, gb db.Gamebox) (int32, error) {
	var port int32
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.ports.Release(ctx, tx, gb.ID); err != nil {
			return err
		}
		allocated, err := s.ports.Allocate(ctx, tx, gb.EventID, gb.ID)
		if err != nil {
			return err
		}
		port = allocated
		_, err = tx.Exec(ctx, `UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`, gb.ID, allocated)
		return err
	})
	return port, err
}

func (s *Service) failGamebox(ctx context.Context, gameboxID int64, cause error) {
	msg := truncate(cause.Error(), 1024)
	if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{ID: gameboxID, LastError: msg}); err != nil {
		s.log.Error("mark gamebox error failed", "gamebox_id", gameboxID, "error", err)
	}
	s.log.Warn("gamebox operation failed", "gamebox_id", gameboxID, "error", cause)
}

func (s *Service) audit(ctx context.Context, eventID, gameboxID int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	err = s.q.InsertEventAuditLog(ctx, db.InsertEventAuditLogParams{
		EventID:    pgtype.Int8{Int64: eventID, Valid: true},
		Action:     action,
		TargetType: pgtype.Text{String: "gamebox", Valid: true},
		TargetID:   pgtype.Text{String: strconv.FormatInt(gameboxID, 10), Valid: true},
		Detail:     raw,
	})
	if err != nil {
		s.log.Error("gamebox audit insert failed", "event_id", eventID, "gamebox_id", gameboxID, "error", err)
	}
}

func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) lockEvent(eventID int64) func() {
	v, _ := s.locks.LoadOrStore(eventID, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

func int32From(v pgtype.Int4) int32 {
	if v.Valid {
		return v.Int32
	}
	return 0
}

func textFrom(v pgtype.Text) string {
	if v.Valid {
		return v.String
	}
	return ""
}

func truncate(raw string, max int) string {
	if len(raw) <= max {
		return raw
	}
	return raw[:max]
}

func isPortConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "port is already allocated") ||
		strings.Contains(msg, "ports are not available")
}

func EnqueueProvision(ctx context.Context, q *db.Queries, eventID int64) (db.Job, error) {
	payload, err := json.Marshal(ProvisionPayload{EventID: eventID})
	if err != nil {
		return db.Job{}, err
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: JobKindProvision, Payload: payload,
		RunAt:       pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		MaxAttempts: 3,
	})
}
