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

	"github.com/decimo/shrike/internal/credential"
	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

var (
	ErrEventState     = errors.New("gamebox: 当前赛事状态不允许该操作")
	ErrBusy           = errors.New("gamebox: 实例正在创建或重置")
	ErrGameboxesExist = errors.New("gamebox: 仍有未回收的实例")
	ErrSSHUnavailable = errors.New("gamebox: SSH 凭据不可用")
)

const (
	JobKindProvision = "gamebox.provision"
	JobKindStop      = "gamebox.stop"
	JobKindTeardown  = "gamebox.teardown"
)

const finalizeTimeout = 5 * time.Second

// finalizeContext is a fresh bounded context for the DB writes that follow a
// Docker call. The caller's cancellation must not strand a gamebox in
// status=creating: Provision skips creating rows, so they would never retry.
func finalizeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), finalizeTimeout)
}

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
	Publisher   *realtime.Publisher
	Credentials *credential.Keyring
}

type Service struct {
	pool        *pgxpool.Pool
	q           *db.Queries
	rt          Runtime
	ports       PortPool
	log         *slog.Logger
	concurrency int
	locks       sync.Map
	resetLocks  sync.Map
	pub         *realtime.Publisher
	credentials *credential.Keyring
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
		pub: cfg.Publisher, credentials: cfg.Credentials,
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

func (s *Service) publishGameboxes(ctx context.Context, eventID int64) {
	if s.pub == nil || eventID <= 0 {
		return
	}
	views, err := s.List(ctx, eventID)
	if err != nil {
		s.log.Warn("publish gameboxes failed", "event_id", eventID, "error", err)
		return
	}
	out := realtime.Gameboxes{Gameboxes: make([]realtime.GameboxState, 0, len(views))}
	for _, v := range views {
		out.Gameboxes = append(out.Gameboxes, realtime.GameboxState{
			ID: v.ID, TeamID: v.TeamID, TeamName: v.TeamName,
			TargetID: v.TargetID, TargetName: v.TargetName, Status: v.Status,
		})
	}
	s.pub.Publish(eventID, "gameboxes", out)
}

func (s *Service) Provision(ctx context.Context, eventID int64) (ProvisionReport, error) {
	unlock, err := s.lockEvent(ctx, eventID)
	if err != nil {
		return ProvisionReport{}, err
	}
	defer unlock()
	return s.provisionLocked(ctx, eventID)
}

// ProvisionLocked is Provision without taking the event lock. The caller must
// hold the lock from AcquireEventLock; the round engine uses this to keep
// provisioning and round start atomic with teardown/reset.
func (s *Service) ProvisionLocked(ctx context.Context, eventID int64) (ProvisionReport, error) {
	return s.provisionLocked(ctx, eventID)
}

func (s *Service) provisionLocked(ctx context.Context, eventID int64) (ProvisionReport, error) {
	// Provision is the worker path and ProvisionLocked the round path; both end
	// here, so the status publish lives here rather than in either wrapper.
	defer s.publishGameboxes(ctx, eventID)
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
			created, err := s.provisionOne(ctx, gbID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{
					GameboxID: gbID, Team: teamName, Target: targetName, Error: err.Error(),
				})
				return
			}
			if created {
				report.Created++
				return
			}
			report.Skipped++
		}(gb.ID, p.team.Name, p.target.Name)
	}
	wg.Wait()

	if report.Failed > 0 {
		return report, fmt.Errorf("gamebox: %d 个实例创建失败", report.Failed)
	}
	return report, nil
}

// AcquireEventLock serialises Docker work for one event. The round engine holds
// this lock across provisioning, flag rotation and teardown-sensitive writes.
func (s *Service) AcquireEventLock(ctx context.Context, eventID int64) (func(), error) {
	return s.lockEvent(ctx, eventID)
}

type GameboxDetail struct {
	Gamebox db.Gamebox
	Team    db.Team
	Target  db.Target
}

func (s *Service) Detail(ctx context.Context, gameboxID int64) (GameboxDetail, error) {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return GameboxDetail{}, err
	}
	team, err := s.q.GetTeam(ctx, gb.TeamID)
	if err != nil {
		return GameboxDetail{}, err
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return GameboxDetail{}, err
	}
	return GameboxDetail{Gamebox: gb, Team: team, Target: tg}, nil
}

func (s *Service) DetailsForEvent(ctx context.Context, eventID int64) ([]GameboxDetail, error) {
	boxes, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return nil, err
	}
	out := make([]GameboxDetail, 0, len(boxes))
	for _, gb := range boxes {
		team, err := s.q.GetTeam(ctx, gb.TeamID)
		if err != nil {
			return nil, err
		}
		tg, err := s.q.GetTarget(ctx, gb.TargetID)
		if err != nil {
			return nil, err
		}
		out = append(out, GameboxDetail{Gamebox: gb, Team: team, Target: tg})
	}
	return out, nil
}

func (s *Service) WriteFile(ctx context.Context, gameboxID int64, path string, content []byte) error {
	detail, err := s.Detail(ctx, gameboxID)
	if err != nil {
		return err
	}
	if !detail.Gamebox.ContainerID.Valid {
		return ErrNotFound
	}
	handle := Handle{
		ContainerID:     detail.Gamebox.ContainerID.String,
		InternalPort:    detail.Target.InternalPort,
		HostPort:        int32From(detail.Gamebox.HostPort),
		SSHInternalPort: sshInternalPort(detail.Target),
		SSHHostPort:     int32From(detail.Gamebox.SshHostPort),
	}
	return s.rt.WriteFile(ctx, handle, path, content)
}

func (s *Service) MarkError(ctx context.Context, gameboxID int64, cause error) {
	s.failGamebox(gameboxID, cause)
	if s.pub == nil {
		return
	}
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return
	}
	s.publishGameboxes(ctx, gb.EventID)
}

// provisionOne drives one gamebox row to running. It reports whether this call
// created the container; a lost claim or an already-running container is a
// skip, not a creation.
func (s *Service) provisionOne(ctx context.Context, gameboxID int64) (bool, error) {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return false, err
	}
	ev, err := s.q.GetEvent(ctx, gb.EventID)
	if err != nil {
		return false, err
	}
	if !CanProvision(event.Status(ev.Status)) {
		return false, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return false, err
	}

	if gb.ContainerID.Valid {
		handle := Handle{
			ContainerID: gb.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort:        int32From(gb.HostPort),
			SSHInternalPort: sshInternalPort(tg), SSHHostPort: int32From(gb.SshHostPort),
		}
		st, inspectErr := s.rt.Inspect(ctx, handle)
		switch {
		case inspectErr == nil && st.Running:
			if !tg.SshEnabled {
				if err := s.releasePortKind(ctx, gb, "ssh"); err != nil {
					return false, err
				}
			}
			fctx, cancel := finalizeContext()
			defer cancel()
			return false, s.q.SetGameboxRunning(fctx, db.SetGameboxRunningParams{
				ID: gb.ID, ContainerID: st.ContainerID, HostPort: st.HostPort,
				SshHostPort:           sshHostPortParam(tg, st.SSHHostPort),
				SshPasswordCiphertext: gb.SshPasswordCiphertext,
			})
		case inspectErr != nil && !errors.Is(inspectErr, ErrNotFound):
			return false, inspectErr
		}
	}

	claimed, err := s.q.BeginGameboxProvision(ctx, gameboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if claimed.ContainerID.Valid {
		handle := Handle{ContainerID: claimed.ContainerID.String, InternalPort: tg.InternalPort}
		if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(gameboxID, err)
			return false, err
		}
	}

	network, err := s.rt.EnsureNetwork(ctx, gb.EventID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}
	if _, err := s.rt.EnsureImage(ctx, tg.Image); err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}
	port, sshPort, err := s.ensurePorts(ctx, claimed, tg)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}
	sshPassword, sshCipher, err := s.sshCredential(tg)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}
	spec, err := buildSpec(claimed, tg, network, port, sshPort, sshPassword)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}

	handle, err := s.rt.Create(ctx, spec)
	if err != nil && isPortConflict(err) {
		newPort, newSSHPort, allocErr := s.reallocatePorts(ctx, claimed, tg)
		if allocErr == nil {
			spec.HostPort, spec.SSHHostPort = newPort, newSSHPort
			handle, err = s.rt.Create(ctx, spec)
		}
	}
	if err != nil {
		s.failGamebox(gameboxID, err)
		return false, err
	}
	fctx, cancel := finalizeContext()
	defer cancel()
	if err := s.q.SetGameboxRunning(fctx, db.SetGameboxRunningParams{
		ID: claimed.ID, ContainerID: handle.ContainerID, HostPort: handle.HostPort,
		SshHostPort:           sshHostPortParam(tg, handle.SSHHostPort),
		SshPasswordCiphertext: sshCipher,
	}); err != nil {
		s.discardContainer(handle)
		s.failGamebox(gameboxID, err)
		return false, err
	}
	s.audit(gb.EventID, gameboxID, nil, "gamebox.created", map[string]any{
		"container_id": handle.ContainerID,
		"host_port":    handle.HostPort,
	})
	if len(sshCipher) > 0 {
		s.auditSSHRotated(gb.EventID, gameboxID, nil)
	}
	return true, nil
}

// auditSSHRotated records that a fresh password replaced the previous one. The
// detail stays limited to the identifiers: passwords and ports never enter the
// audit log.
func (s *Service) auditSSHRotated(eventID, gameboxID int64, actor *int64) {
	s.audit(eventID, gameboxID, actor, "gamebox.ssh.rotated", map[string]any{
		"gamebox_id": gameboxID,
		"event_id":   eventID,
	})
}

func buildSpec(gb db.Gamebox, tg db.Target, network string, port, sshHostPort int32, sshPassword string) (Spec, error) {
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
	spec := Spec{
		GameboxID: gb.ID, EventID: gb.EventID, TeamID: gb.TeamID, TargetID: gb.TargetID,
		Image: tg.Image, InternalPort: tg.InternalPort, HostPort: port, Env: env,
		SSHHostPort: sshHostPort,
		CPULimit:    cpu, MemoryMB: mem, PIDsLimit: pids, NetworkName: network,
	}
	if tg.SshEnabled {
		spec.SSHInternalPort = tg.SshPort.Int32
		if sshPassword != "" {
			spec.Env["SSH_USER"] = tg.SshUser
			spec.Env["SSH_PASSWORD"] = sshPassword
			spec.Env["SSH_PORT"] = strconv.Itoa(int(tg.SshPort.Int32))
		}
	}
	return spec, nil
}

// sshCredential mints the password injected into a new container together with
// its encrypted form for the gamebox row. Targets without SSH get neither.
func (s *Service) sshCredential(tg db.Target) (string, []byte, error) {
	if !tg.SshEnabled {
		return "", nil, nil
	}
	if s.credentials == nil {
		return "", nil, errors.New("gamebox: SSH 凭据密钥未配置")
	}
	password, err := credential.GeneratePassword()
	if err != nil {
		return "", nil, err
	}
	ciphertext, err := s.credentials.Encrypt(password)
	if err != nil {
		return "", nil, err
	}
	return password, ciphertext, nil
}

// SSHCredential is the API-facing connection info for one gamebox. Host is
// filled by the caller, which is the only layer that knows PUBLIC_HOST.
type SSHCredential struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Host     string `json:"host"`
	Port     int32  `json:"port"`
}

// SSHCredential decrypts the password of a running gamebox whose target
// enables SSH. Unavailable states (disabled, not running, no port, no stored
// ciphertext) return ErrSSHUnavailable so callers can omit the field without
// logging; decryption failures return the underlying error.
func (s *Service) SSHCredential(ctx context.Context, gameboxID int64) (SSHCredential, error) {
	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return SSHCredential{}, err
	}
	tg, err := s.q.GetTarget(ctx, gb.TargetID)
	if err != nil {
		return SSHCredential{}, err
	}
	if !tg.SshEnabled || gb.Status != "running" || !gb.SshHostPort.Valid || len(gb.SshPasswordCiphertext) == 0 {
		return SSHCredential{}, ErrSSHUnavailable
	}
	if s.credentials == nil {
		return SSHCredential{}, errors.New("gamebox: SSH 凭据密钥未配置")
	}
	password, err := s.credentials.Decrypt(gb.SshPasswordCiphertext)
	if err != nil {
		return SSHCredential{}, err
	}
	return SSHCredential{
		Username: tg.SshUser,
		Password: password,
		Port:     gb.SshHostPort.Int32,
	}, nil
}

// ensurePorts returns the host ports for both published kinds. SSH is only
// allocated when the target enables it; the service port always exists.
func (s *Service) ensurePorts(ctx context.Context, gb db.Gamebox, tg db.Target) (servicePort, sshPort int32, err error) {
	servicePort, _, err = s.ensurePortKind(ctx, gb, "service")
	if err != nil {
		return 0, 0, err
	}
	if tg.SshEnabled {
		sshPort, _, err = s.ensurePortKind(ctx, gb, "ssh")
		return servicePort, sshPort, err
	}
	if err := s.releasePortKind(ctx, gb, "ssh"); err != nil {
		return 0, 0, err
	}
	return servicePort, 0, nil
}

// releasePortKind frees the gamebox's allocation of one kind. Disabling SSH on
// a target must not keep the old SSH port reserved for the rest of the event.
func (s *Service) releasePortKind(ctx context.Context, gb db.Gamebox, kind string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`DELETE FROM port_allocations WHERE gamebox_id=$1 AND kind=$2`, gb.ID, kind)
		return err
	})
}

func (s *Service) ensurePortKind(ctx context.Context, gb db.Gamebox, kind string) (int32, bool, error) {
	var current int32
	switch kind {
	case "service":
		current = int32From(gb.HostPort)
	case "ssh":
		current = int32From(gb.SshHostPort)
	default:
		return 0, false, fmt.Errorf("gamebox: 未知端口类型 %q", kind)
	}
	if current > 0 {
		allocs, err := s.q.GetPortAllocationForGamebox(ctx, gb.ID)
		if err != nil {
			return 0, false, err
		}
		owned := false
		for _, alloc := range allocs {
			if alloc.Port == current && alloc.Kind == kind {
				owned = true
				break
			}
		}
		if owned && PortFree(current) {
			return current, true, nil
		}
	}
	port, err := s.allocatePort(ctx, gb, kind)
	return port, false, err
}

// allocatePort hands the gamebox a fresh port of one kind in one transaction.
// The unique (gamebox_id, kind) index allows one row per kind, so the stale
// row is detached instead of replaced: it keeps the rejected port reserved
// while the pool picks a new one, then it is deleted. Releasing the port first
// would hand back the very port Docker just rejected. Rows of the other kind
// are never touched.
func (s *Service) allocatePort(ctx context.Context, gb db.Gamebox, kind string) (int32, error) {
	var port int32
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT port FROM port_allocations WHERE gamebox_id=$1 AND kind=$2`, gb.ID, kind)
		if err != nil {
			return err
		}
		var stale []int32
		for rows.Next() {
			var p int32
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return err
			}
			stale = append(stale, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(stale) > 0 {
			if _, err := tx.Exec(ctx,
				`UPDATE port_allocations SET gamebox_id=NULL WHERE gamebox_id=$1 AND kind=$2`, gb.ID, kind); err != nil {
				return err
			}
		}
		allocated, err := s.ports.Allocate(ctx, tx, gb.EventID, gb.ID, kind)
		if err != nil {
			return err
		}
		if len(stale) > 0 {
			if _, err := tx.Exec(ctx,
				`DELETE FROM port_allocations WHERE gamebox_id IS NULL AND kind=$2 AND port = ANY($1)`, stale, kind); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			portColumnUpdate(kind), gb.ID, allocated); err != nil {
			return err
		}
		port = allocated
		return nil
	})
	return port, err
}

// portColumnUpdate keeps the gamebox row and its allocation in sync. Callers
// pass one of the fixed kinds, so the column name is a literal.
func portColumnUpdate(kind string) string {
	if kind == "ssh" {
		return `UPDATE gameboxes SET ssh_host_port=$2, updated_at=now() WHERE id=$1`
	}
	return `UPDATE gameboxes SET host_port=$2, updated_at=now() WHERE id=$1`
}

func (s *Service) reallocatePort(ctx context.Context, gb db.Gamebox, kind string) (int32, error) {
	return s.allocatePort(ctx, gb, kind)
}

// reallocatePorts releases and reassigns every kind this target publishes. A
// conflicting publish error does not say which port clashed, so both are
// renewed before the single retry.
func (s *Service) reallocatePorts(ctx context.Context, gb db.Gamebox, tg db.Target) (servicePort, sshPort int32, err error) {
	servicePort, err = s.reallocatePort(ctx, gb, "service")
	if err != nil {
		return 0, 0, err
	}
	if tg.SshEnabled {
		sshPort, err = s.reallocatePort(ctx, gb, "ssh")
	}
	return servicePort, sshPort, err
}

func sshInternalPort(tg db.Target) int32 {
	if tg.SshEnabled {
		return tg.SshPort.Int32
	}
	return 0
}

func sshHostPortParam(tg db.Target, port int32) pgtype.Int4 {
	if !tg.SshEnabled || port <= 0 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: port, Valid: true}
}

// discardContainer removes a container whose creation succeeded but whose id
// never reached the gamebox row. Without it the deterministic name stays taken;
// the finalize context lets the cleanup finish after the request was cancelled.
func (s *Service) discardContainer(handle Handle) {
	ctx, cancel := finalizeContext()
	defer cancel()
	if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
		s.log.Warn("remove unrecorded container failed", "container_id", handle.ContainerID, "error", err)
	}
}

func (s *Service) failGamebox(gameboxID int64, cause error) {
	msg := truncate(cause.Error(), 1024)
	ctx, cancel := finalizeContext()
	defer cancel()
	if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{ID: gameboxID, LastError: msg}); err != nil {
		s.log.Error("mark gamebox error failed", "gamebox_id", gameboxID, "error", err)
	}
	s.log.Warn("gamebox operation failed", "gamebox_id", gameboxID, "error", cause)
}

// audit records a gamebox lifecycle row. actor is nil for background work
// (jobs, provisioning) and the acting user for request-driven operations.
func (s *Service) audit(eventID, gameboxID int64, actor *int64, action string, detail any) {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte(`{"error":"detail_marshal_failed"}`)
	}
	ctx, cancel := finalizeContext()
	defer cancel()
	var actorID pgtype.Int8
	if actor != nil {
		actorID = pgtype.Int8{Int64: *actor, Valid: true}
	}
	err = s.q.InsertEventAuditLog(ctx, db.InsertEventAuditLogParams{
		ActorUserID: actorID,
		EventID:     pgtype.Int8{Int64: eventID, Valid: true},
		Action:      action,
		TargetType:  pgtype.Text{String: "gamebox", Valid: true},
		TargetID:    pgtype.Text{String: strconv.FormatInt(gameboxID, 10), Valid: true},
		Detail:      raw,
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
	defer func() {
		rctx, cancel := finalizeContext()
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type eventLock struct{ ch chan struct{} }

// lockEvent serialises Docker work for one event. Waiting is context-aware so
// that a reset or reconcile queued behind a slow provision aborts with the
// request instead of running after the client has already given up.
func (s *Service) lockEvent(ctx context.Context, eventID int64) (func(), error) {
	v, _ := s.locks.LoadOrStore(eventID, &eventLock{ch: make(chan struct{}, 1)})
	l := v.(*eventLock)
	select {
	case l.ch <- struct{}{}:
		return func() { <-l.ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tryLockReset guards a single gamebox reset against a second reset started at
// the same time. The DB claim rejects a row that is already status=creating,
// but the first reset can finish before the second one reaches the database;
// by then the row is running again and the claim would succeed. This guard
// fails the loser immediately instead of causing a second needless recreate.
func (s *Service) tryLockReset(gameboxID int64) (func(), bool) {
	v, _ := s.resetLocks.LoadOrStore(gameboxID, &sync.Mutex{})
	m := v.(*sync.Mutex)
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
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

type ResetResult struct {
	GameboxID      int64  `json:"gamebox_id"`
	ContainerID    string `json:"container_id"`
	HostPort       int32  `json:"host_port"`
	PortChanged    bool   `json:"port_changed"`
	OldPort        *int32 `json:"old_port,omitempty"`
	SSHHostPort    int32  `json:"ssh_host_port,omitempty"`
	SSHPortChanged bool   `json:"ssh_port_changed,omitempty"`
}

func (s *Service) Reset(ctx context.Context, gameboxID int64, actor *int64) (ResetResult, error) {
	unlockReset, ok := s.tryLockReset(gameboxID)
	if !ok {
		return ResetResult{}, ErrBusy
	}
	defer unlockReset()

	gb, err := s.q.GetGamebox(ctx, gameboxID)
	if err != nil {
		return ResetResult{}, err
	}
	ev, err := s.q.GetEvent(ctx, gb.EventID)
	if err != nil {
		return ResetResult{}, err
	}
	if !CanReset(event.Status(ev.Status)) {
		return ResetResult{}, fmt.Errorf("%w: %s", ErrEventState, ev.Status)
	}

	// Claim the row before taking the event lock: a second concurrent reset
	// must see status=creating and fail with ErrBusy instead of queueing.
	claimed, err := s.q.BeginGameboxReset(ctx, gameboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ResetResult{}, ErrBusy
	}
	if err != nil {
		return ResetResult{}, err
	}
	defer s.publishGameboxes(ctx, claimed.EventID)

	unlock, err := s.lockEvent(ctx, claimed.EventID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	defer unlock()

	ev, err = s.q.GetEvent(ctx, claimed.EventID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	if !CanReset(event.Status(ev.Status)) {
		err := fmt.Errorf("%w: %s", ErrEventState, ev.Status)
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	current, err := s.q.GetGamebox(ctx, claimed.ID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	if current.Status == "removed" {
		return ResetResult{}, ErrEventState
	}
	tg, err := s.q.GetTarget(ctx, claimed.TargetID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	oldPort := int32From(claimed.HostPort)
	oldSSHPort := int32From(claimed.SshHostPort)
	if claimed.ContainerID.Valid {
		handle := Handle{
			ContainerID: claimed.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort: oldPort, SSHInternalPort: sshInternalPort(tg), SSHHostPort: oldSSHPort,
		}
		if err := s.rt.Stop(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(gameboxID, err)
			return ResetResult{}, err
		}
		if err := s.rt.Remove(ctx, handle); err != nil && !errors.Is(err, ErrNotFound) {
			s.failGamebox(gameboxID, err)
			return ResetResult{}, err
		}
	}

	network, err := s.rt.EnsureNetwork(ctx, claimed.EventID)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	if _, err := s.rt.EnsureImage(ctx, tg.Image); err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	port, sshPort, err := s.ensurePorts(ctx, claimed, tg)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	portChanged := oldPort > 0 && port != oldPort
	// A box that gains its first SSH port has changed too, even though the old
	// port was zero.
	sshPortChanged := sshPort > 0 && sshPort != oldSSHPort
	sshPassword, sshCipher, err := s.sshCredential(tg)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	spec, err := buildSpec(claimed, tg, network, port, sshPort, sshPassword)
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	handle, err := s.rt.Create(ctx, spec)
	if err != nil && isPortConflict(err) {
		newPort, newSSHPort, allocErr := s.reallocatePorts(ctx, claimed, tg)
		if allocErr == nil {
			portChanged = portChanged || (oldPort > 0 && newPort != oldPort)
			sshPortChanged = sshPortChanged || (newSSHPort > 0 && newSSHPort != oldSSHPort)
			spec.HostPort, spec.SSHHostPort = newPort, newSSHPort
			handle, err = s.rt.Create(ctx, spec)
		}
	}
	if err != nil {
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	fctx, cancelFinalize := finalizeContext()
	defer cancelFinalize()
	if err := s.q.SetGameboxRunning(fctx, db.SetGameboxRunningParams{
		ID: claimed.ID, ContainerID: handle.ContainerID, HostPort: handle.HostPort,
		SshHostPort:           sshHostPortParam(tg, handle.SSHHostPort),
		SshPasswordCiphertext: sshCipher,
	}); err != nil {
		s.discardContainer(handle)
		s.failGamebox(gameboxID, err)
		return ResetResult{}, err
	}
	result := ResetResult{
		GameboxID: claimed.ID, ContainerID: handle.ContainerID,
		HostPort: handle.HostPort, PortChanged: portChanged,
		SSHHostPort: handle.SSHHostPort, SSHPortChanged: sshPortChanged,
	}
	if oldPort > 0 {
		result.OldPort = &oldPort
	}
	if len(sshCipher) > 0 {
		s.auditSSHRotated(claimed.EventID, claimed.ID, actor)
	}
	s.audit(claimed.EventID, claimed.ID, actor, "gamebox.reset", map[string]any{
		"old_container_id": textFrom(claimed.ContainerID),
		"new_container_id": handle.ContainerID,
		"old_port":         oldPort,
		"new_port":         handle.HostPort,
		"port_changed":     portChanged,
	})
	return result, nil
}

type TeardownReport struct {
	Checked int            `json:"checked"`
	Stopped int            `json:"stopped"`
	Removed int            `json:"removed"`
	Failed  int            `json:"failed"`
	Errors  []GameboxError `json:"errors,omitempty"`
}

func (s *Service) Teardown(ctx context.Context, eventID int64, remove bool) (TeardownReport, error) {
	var report TeardownReport
	unlock, err := s.lockEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	defer unlock()
	defer s.publishGameboxes(ctx, eventID)

	boxes, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, gb := range boxes {
		report.Checked++
		if gb.ContainerID.Valid {
			handle := Handle{ContainerID: gb.ContainerID.String}
			var opErr error
			if remove {
				opErr = s.rt.Remove(ctx, handle)
			} else {
				opErr = s.rt.Stop(ctx, handle)
			}
			if opErr != nil && !errors.Is(opErr, ErrNotFound) {
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{
					GameboxID: gb.ID, Error: opErr.Error(),
				})
				s.log.Warn("gamebox teardown failed", "event_id", eventID, "gamebox_id", gb.ID, "remove", remove, "error", opErr)
				continue
			}
		}
		if remove {
			err := s.inTx(ctx, func(tx pgx.Tx) error {
				q := db.New(tx)
				if err := q.DeletePortAllocationsForGamebox(ctx, gb.ID); err != nil {
					return err
				}
				return q.SetGameboxRemoved(ctx, gb.ID)
			})
			if err != nil {
				report.Failed++
				report.Errors = append(report.Errors, GameboxError{GameboxID: gb.ID, Error: err.Error()})
				s.log.Warn("gamebox teardown failed", "event_id", eventID, "gamebox_id", gb.ID, "remove", remove, "error", err)
				continue
			}
			report.Removed++
			continue
		}
		if err := s.q.MarkGameboxStopped(ctx, gb.ID); err != nil {
			report.Failed++
			report.Errors = append(report.Errors, GameboxError{GameboxID: gb.ID, Error: err.Error()})
			s.log.Warn("gamebox teardown failed", "event_id", eventID, "gamebox_id", gb.ID, "remove", remove, "error", err)
			continue
		}
		report.Stopped++
	}
	if remove && report.Failed == 0 {
		if err := s.rt.RemoveNetwork(ctx, eventID); err != nil {
			s.log.Warn("remove event network failed", "event_id", eventID, "error", err)
		}
	}
	if report.Failed > 0 {
		return report, fmt.Errorf("gamebox: %d 个实例回收失败", report.Failed)
	}
	return report, nil
}

type PortMismatch struct {
	GameboxID int64  `json:"gamebox_id"`
	TargetID  int64  `json:"target_id"`
	Kind      string `json:"kind,omitempty"`
	DBPort    int32  `json:"db_port"`
	Actual    int32  `json:"actual_port"`
}

type ReconcileReport struct {
	Checked        int            `json:"checked"`
	Running        int            `json:"running"`
	Stopped        int            `json:"stopped"`
	Missing        int            `json:"missing"`
	Errors         int            `json:"errors"`
	Orphans        []string       `json:"orphans,omitempty"`
	PortMismatches []PortMismatch `json:"port_mismatches,omitempty"`
	Messages       []string       `json:"messages,omitempty"`
}

func (s *Service) ReconcileEvent(ctx context.Context, eventID int64) (ReconcileReport, error) {
	var report ReconcileReport
	unlock, err := s.lockEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	defer unlock()
	defer s.publishGameboxes(ctx, eventID)

	boxes, err := s.q.ListGameboxesWithContainersByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	seen := make(map[string]bool, len(boxes))
	for _, gb := range boxes {
		report.Checked++
		tg, err := s.q.GetTarget(ctx, gb.TargetID)
		if err != nil {
			report.Errors++
			report.Messages = append(report.Messages, "读取靶机失败: "+err.Error())
			continue
		}
		handle := Handle{
			ContainerID: gb.ContainerID.String, InternalPort: tg.InternalPort,
			HostPort:        int32From(gb.HostPort),
			SSHInternalPort: sshInternalPort(tg), SSHHostPort: int32From(gb.SshHostPort),
		}
		st, err := s.rt.Inspect(ctx, handle)
		if errors.Is(err, ErrNotFound) {
			if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{
				ID: gb.ID, LastError: "容器不存在",
			}); err != nil {
				report.Errors++
			}
			report.Missing++
			continue
		}
		if err != nil {
			report.Errors++
			report.Messages = append(report.Messages, "检查容器失败: "+err.Error())
			continue
		}
		seen[st.ContainerID] = true
		if !st.Running {
			if err := s.q.MarkGameboxStopped(ctx, gb.ID); err != nil {
				report.Errors++
			}
			report.Stopped++
			continue
		}
		if st.HostPort > 0 && st.HostPort != int32From(gb.HostPort) {
			mismatch := PortMismatch{
				GameboxID: gb.ID, TargetID: gb.TargetID, Kind: "service",
				DBPort: int32From(gb.HostPort), Actual: st.HostPort,
			}
			if err := s.reconcilePort(ctx, gb, st.HostPort, "service"); err != nil {
				report.Errors++
				report.Messages = append(report.Messages, "修复端口失败: "+err.Error())
			} else {
				report.PortMismatches = append(report.PortMismatches, mismatch)
			}
		}
		if tg.SshEnabled && st.SSHHostPort > 0 && st.SSHHostPort != int32From(gb.SshHostPort) {
			mismatch := PortMismatch{
				GameboxID: gb.ID, TargetID: gb.TargetID, Kind: "ssh",
				DBPort: int32From(gb.SshHostPort), Actual: st.SSHHostPort,
			}
			if err := s.reconcilePort(ctx, gb, st.SSHHostPort, "ssh"); err != nil {
				report.Errors++
				report.Messages = append(report.Messages, "修复 SSH 端口失败: "+err.Error())
			} else {
				report.PortMismatches = append(report.PortMismatches, mismatch)
			}
		}
		if err := s.q.SetGameboxRunning(ctx, db.SetGameboxRunningParams{
			ID: gb.ID, ContainerID: st.ContainerID, HostPort: st.HostPort,
			SshHostPort:           sshHostPortParam(tg, st.SSHHostPort),
			SshPasswordCiphertext: gb.SshPasswordCiphertext,
		}); err != nil {
			report.Errors++
			continue
		}
		report.Running++
	}

	containers, err := s.rt.ListEventContainers(ctx, eventID)
	if err == nil {
		for _, c := range containers {
			if !seen[c.ID] {
				report.Orphans = append(report.Orphans, c.ID)
			}
		}
	}

	// A crash between BeginGameboxProvision/Reset and container creation leaves
	// a row in "creating" with no container id. It cannot be inspected, so
	// surface it as an error instead of letting it block future provisions.
	all, err := s.q.ListGameboxesByEvent(ctx, eventID)
	if err != nil {
		return report, err
	}
	for _, gb := range all {
		if gb.Status == "creating" && !gb.ContainerID.Valid {
			if err := s.q.SetGameboxError(ctx, db.SetGameboxErrorParams{
				ID: gb.ID, LastError: "创建中断，请重试",
			}); err != nil {
				report.Errors++
				continue
			}
			report.Errors++
			report.Messages = append(report.Messages, "实例 "+strconv.FormatInt(gb.ID, 10)+" 创建中断")
		}
	}
	return report, nil
}

func (s *Service) ReconcileAll(ctx context.Context) (ReconcileReport, error) {
	var total ReconcileReport
	events, err := s.q.ListEvents(ctx)
	if err != nil {
		return total, err
	}
	for _, ev := range events {
		switch event.Status(ev.Status) {
		case event.StatusReady, event.StatusRunning, event.StatusPaused, event.StatusFinished:
		default:
			continue
		}
		report, err := s.ReconcileEvent(ctx, ev.ID)
		if err != nil {
			total.Errors++
			total.Messages = append(total.Messages, "赛事 "+strconv.FormatInt(ev.ID, 10)+": "+err.Error())
			continue
		}
		total.Checked += report.Checked
		total.Running += report.Running
		total.Stopped += report.Stopped
		total.Missing += report.Missing
		total.Errors += report.Errors
		total.Orphans = append(total.Orphans, report.Orphans...)
		total.PortMismatches = append(total.PortMismatches, report.PortMismatches...)
		total.Messages = append(total.Messages, report.Messages...)
	}
	return total, nil
}

func (s *Service) reconcilePort(ctx context.Context, gb db.Gamebox, actual int32, kind string) error {
	if s.ports.Start > 0 && (actual < s.ports.Start || actual > s.ports.End) {
		return fmt.Errorf("实际端口 %d 不在端口池 %d-%d 内", actual, s.ports.Start, s.ports.End)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeletePortAllocationsForGameboxKind(ctx, db.DeletePortAllocationsForGameboxKindParams{
			GameboxID: gb.ID, Kind: kind,
		}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO port_allocations (port, event_id, gamebox_id, kind) VALUES ($1,$2,$3,$4)`,
			actual, gb.EventID, gb.ID, kind); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, portColumnUpdate(kind), gb.ID, actual)
		return err
	})
}

func (s *Service) HandleProvisionJob(ctx context.Context, payload json.RawMessage) error {
	var p ProvisionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 {
		return errors.New("gamebox.provision: 缺少 event_id")
	}
	_, err := s.Provision(ctx, p.EventID)
	return err
}

func (s *Service) HandleTeardownJob(ctx context.Context, payload json.RawMessage) error {
	var p TeardownPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.EventID <= 0 {
		return errors.New("gamebox.teardown: 缺少 event_id")
	}
	ev, err := s.q.GetEvent(ctx, p.EventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	remove := p.Remove || ev.Status == string(event.StatusArchived)
	report, err := s.Teardown(ctx, p.EventID, remove)
	for _, entry := range report.Errors {
		s.log.Error("gamebox teardown job failure",
			"event_id", p.EventID, "gamebox_id", entry.GameboxID,
			"team", entry.Team, "target", entry.Target, "error", entry.Error)
	}
	return err
}

func EnqueueTeardown(ctx context.Context, q *db.Queries, eventID int64, remove bool, runAt time.Time) (db.Job, error) {
	payload, err := json.Marshal(TeardownPayload{EventID: eventID, Remove: remove})
	if err != nil {
		return db.Job{}, err
	}
	kind := JobKindStop
	if remove {
		kind = JobKindTeardown
	}
	return q.EnqueueJob(ctx, db.EnqueueJobParams{
		Kind: kind, Payload: payload,
		RunAt:       pgtype.Timestamptz{Time: runAt.UTC(), Valid: true},
		MaxAttempts: 3,
	})
}
