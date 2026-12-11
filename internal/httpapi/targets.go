package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/target"
)

type targetResponse struct {
	ID            int64             `json:"id"`
	EventID       int64             `json:"event_id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Image         string            `json:"image"`
	InternalPort  int32             `json:"internal_port"`
	Env           map[string]string `json:"env"`
	FlagDelivery  string            `json:"flag_delivery"`
	FlagFilePath  string            `json:"flag_file_path"`
	CheckerType   string            `json:"checker_type"`
	CheckerPath   string            `json:"checker_path"`
	CheckerConfig json.RawMessage   `json:"checker_config"`
	CPULimit      float64           `json:"cpu_limit"`
	MemoryMB      int32             `json:"memory_mb"`
	PIDsLimit     int32             `json:"pids_limit"`
	AttackPoints  int32             `json:"attack_points"`
	DefensePoints *int32            `json:"defense_points"`
	Enabled       bool              `json:"enabled"`
	OrderIndex    int32             `json:"order_index"`
	SSHEnabled    bool              `json:"ssh_enabled"`
	SSHPort       *int32            `json:"ssh_port"`
	SSHUser       string            `json:"ssh_user"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

func toTargetResponse(t db.Target) targetResponse {
	env := map[string]string{}
	if len(t.Env) > 0 {
		// A stored row always holds an object; a decode failure only hides env
		// values, while validation reports the row elsewhere.
		_ = json.Unmarshal(t.Env, &env)
	}
	config := json.RawMessage(t.CheckerConfig)
	if len(bytes.TrimSpace(config)) == 0 || isJSONNull(config) {
		config = json.RawMessage(`{}`)
	}
	resp := targetResponse{
		ID:            t.ID,
		EventID:       t.EventID,
		Name:          t.Name,
		Description:   t.Description,
		Image:         t.Image,
		InternalPort:  t.InternalPort,
		Env:           env,
		FlagDelivery:  t.FlagDelivery,
		CheckerType:   t.CheckerType,
		CheckerConfig: config,
		CPULimit:      numericToFloat(t.CpuLimit),
		MemoryMB:      t.MemoryMb,
		PIDsLimit:     t.PidsLimit,
		AttackPoints:  t.AttackPoints,
		Enabled:       t.Enabled,
		OrderIndex:    t.OrderIndex,
		SSHEnabled:    t.SshEnabled,
		SSHUser:       t.SshUser,
	}
	if t.SshPort.Valid {
		v := t.SshPort.Int32
		resp.SSHPort = &v
	}
	if t.FlagFilePath.Valid {
		resp.FlagFilePath = t.FlagFilePath.String
	}
	if t.CheckerPath.Valid {
		resp.CheckerPath = t.CheckerPath.String
	}
	if t.DefensePoints.Valid {
		v := t.DefensePoints.Int32
		resp.DefensePoints = &v
	}
	if t.CreatedAt.Valid {
		resp.CreatedAt = t.CreatedAt.Time.UTC()
	}
	if t.UpdatedAt.Valid {
		resp.UpdatedAt = t.UpdatedAt.Time.UTC()
	}
	return resp
}

func numericToFloat(n pgtype.Numeric) float64 {
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

// numericFromFloat converts a CPU limit to NUMERIC(4,2); the API accepts at
// most two decimals, so scaling by 100 keeps the stored value exact.
func numericFromFloat(f float64) pgtype.Numeric {
	return pgtype.Numeric{Int: big.NewInt(int64(math.Round(f * 100))), Exp: -2, Valid: true}
}

func targetIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "targetID"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_target_id", "靶机 ID 不合法")
		return 0, false
	}
	return id, true
}

// targetEditableEvent loads the event and enforces the draft-only write rule.
func (h *Handlers) targetEditableEvent(w http.ResponseWriter, r *http.Request, eventID int64) (db.Event, bool) {
	ev, err := h.q.GetEvent(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return db.Event{}, false
		}
		h.log.Error("get event failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Event{}, false
	}
	if !event.CanEdit(event.Status(ev.Status)) {
		writeError(w, http.StatusConflict, "event_not_editable", "仅草稿状态的赛事可修改靶机")
		return db.Event{}, false
	}
	return ev, true
}

// eventTarget loads a target and verifies it belongs to eventID.
func (h *Handlers) eventTarget(w http.ResponseWriter, r *http.Request, eventID, targetID int64) (db.Target, bool) {
	row, err := h.q.GetTarget(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "target_not_found", "靶机不存在")
			return db.Target{}, false
		}
		h.log.Error("get target failed", "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Target{}, false
	}
	if row.EventID != eventID {
		writeError(w, http.StatusNotFound, "target_not_found", "靶机不存在")
		return db.Target{}, false
	}
	return row, true
}

func (h *Handlers) targetFieldErrors(in target.Input) []eventFieldError {
	errs := target.Validate(in, h.cfg.CheckerDir)
	if len(errs) == 0 {
		return nil
	}
	out := make([]eventFieldError, 0, len(errs))
	for _, e := range errs {
		out = append(out, eventFieldError{Field: e.Field, Message: e.Message})
	}
	return out
}

func writeInvalidTarget(w http.ResponseWriter, fields []eventFieldError) {
	writeErrorFields(w, http.StatusBadRequest, "invalid_target", "靶机参数不合法", fields)
}

// targetParams converts validated input into write params shared by create and
// update.
func targetParams(eventID int64, in target.Input) (db.CreateTargetParams, error) {
	in = target.NormalizeSSH(in)
	env := in.Env
	if env == nil {
		env = map[string]string{}
	}
	envRaw, err := json.Marshal(env)
	if err != nil {
		return db.CreateTargetParams{}, err
	}
	config := in.CheckerConfig
	if len(bytes.TrimSpace(config)) == 0 {
		config = []byte(`{}`)
	}
	params := db.CreateTargetParams{
		EventID:       eventID,
		Name:          strings.TrimSpace(in.Name),
		Description:   in.Description,
		Image:         strings.TrimSpace(in.Image),
		InternalPort:  int32(in.InternalPort),
		Env:           envRaw,
		FlagDelivery:  in.FlagDelivery,
		FlagFilePath:  pgtype.Text{String: in.FlagFilePath, Valid: in.FlagFilePath != ""},
		CheckerType:   in.CheckerType,
		CheckerPath:   pgtype.Text{String: in.CheckerPath, Valid: in.CheckerPath != ""},
		CheckerConfig: config,
		CpuLimit:      numericFromFloat(in.CPULimit),
		MemoryMb:      int32(in.MemoryMB),
		PidsLimit:     int32(in.PIDsLimit),
		AttackPoints:  int32(in.AttackPoints),
		Enabled:       in.Enabled,
		OrderIndex:    int32(in.OrderIndex),
		SshEnabled:    in.SSHEnabled,
		SshUser:       in.SSHUser,
	}
	if in.DefensePoints != nil {
		params.DefensePoints = pgtype.Int4{Int32: int32(*in.DefensePoints), Valid: true}
	}
	if in.SSHEnabled {
		params.SshPort = pgtype.Int4{Int32: int32(in.SSHPort), Valid: true}
	}
	return params, nil
}

type createTargetRequest struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Image         string            `json:"image"`
	InternalPort  int               `json:"internal_port"`
	Env           map[string]string `json:"env"`
	FlagDelivery  *string           `json:"flag_delivery"`
	FlagFilePath  string            `json:"flag_file_path"`
	CheckerType   *string           `json:"checker_type"`
	CheckerPath   string            `json:"checker_path"`
	CheckerConfig json.RawMessage   `json:"checker_config"`
	CPULimit      *float64          `json:"cpu_limit"`
	MemoryMB      *int              `json:"memory_mb"`
	PIDsLimit     *int              `json:"pids_limit"`
	AttackPoints  *int              `json:"attack_points"`
	DefensePoints *int              `json:"defense_points"`
	Enabled       *bool             `json:"enabled"`
	OrderIndex    *int              `json:"order_index"`
	SSHEnabled    *bool             `json:"ssh_enabled"`
	SSHPort       *int              `json:"ssh_port"`
	SSHUser       string            `json:"ssh_user"`
}

func (req createTargetRequest) input() target.Input {
	in := target.Input{
		Name:          req.Name,
		Description:   req.Description,
		Image:         req.Image,
		InternalPort:  req.InternalPort,
		Env:           req.Env,
		FlagDelivery:  "file",
		FlagFilePath:  req.FlagFilePath,
		CheckerType:   "script",
		CheckerPath:   req.CheckerPath,
		CheckerConfig: req.CheckerConfig,
		CPULimit:      1,
		MemoryMB:      512,
		PIDsLimit:     256,
		AttackPoints:  50,
		DefensePoints: req.DefensePoints,
		Enabled:       true,
		SSHUser:       "root",
	}
	if req.FlagDelivery != nil {
		in.FlagDelivery = *req.FlagDelivery
	}
	if req.CheckerType != nil {
		in.CheckerType = *req.CheckerType
	}
	if req.CPULimit != nil {
		in.CPULimit = *req.CPULimit
	}
	if req.MemoryMB != nil {
		in.MemoryMB = *req.MemoryMB
	}
	if req.PIDsLimit != nil {
		in.PIDsLimit = *req.PIDsLimit
	}
	if req.AttackPoints != nil {
		in.AttackPoints = *req.AttackPoints
	}
	if req.Enabled != nil {
		in.Enabled = *req.Enabled
	}
	if req.OrderIndex != nil {
		in.OrderIndex = *req.OrderIndex
	}
	if req.SSHEnabled != nil {
		in.SSHEnabled = *req.SSHEnabled
	}
	if req.SSHPort != nil {
		in.SSHPort = *req.SSHPort
	}
	if req.SSHUser != "" {
		in.SSHUser = req.SSHUser
	}
	return in
}

func (h *Handlers) listTargets(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, eventID) {
		return
	}
	rows, err := h.q.ListTargetsByEvent(r.Context(), eventID)
	if err != nil {
		h.log.Error("list targets failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]targetResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, toTargetResponse(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": out})
}

func (h *Handlers) createTarget(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if _, ok := h.targetEditableEvent(w, r, eventID); !ok {
		return
	}
	var req createTargetRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	in := req.input()
	if fields := h.targetFieldErrors(in); len(fields) > 0 {
		writeInvalidTarget(w, fields)
		return
	}
	params, err := targetParams(eventID, in)
	if err != nil {
		h.log.Error("marshal target env failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if h.pool == nil {
		h.log.Error("target creation requires a database pool", "event_id", eventID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin create target failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	// Re-check the draft rule under a row lock so the insert cannot commit after
	// a concurrent transition left draft.
	if !h.lockDraftEventTx(w, r, tx, eventID) {
		return
	}
	created, err := db.New(tx).CreateTarget(r.Context(), params)
	if err != nil {
		if uniqueConstraint(err) == "targets_event_id_name_key" {
			writeError(w, http.StatusConflict, "target_name_taken", "靶机名称已存在")
			return
		}
		h.log.Error("create target failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit create target failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "target.created", map[string]any{
		"target_id": created.ID, "name": created.Name,
	})
	writeJSON(w, http.StatusCreated, toTargetResponse(created))
}

type updateTargetRequest struct {
	Name          *string            `json:"name"`
	Description   *string            `json:"description"`
	Image         *string            `json:"image"`
	InternalPort  *int               `json:"internal_port"`
	Env           *map[string]string `json:"env"`
	FlagDelivery  *string            `json:"flag_delivery"`
	FlagFilePath  *string            `json:"flag_file_path"`
	CheckerType   *string            `json:"checker_type"`
	CheckerPath   *string            `json:"checker_path"`
	CheckerConfig json.RawMessage    `json:"checker_config"`
	CPULimit      *float64           `json:"cpu_limit"`
	MemoryMB      *int               `json:"memory_mb"`
	PIDsLimit     *int               `json:"pids_limit"`
	AttackPoints  *int               `json:"attack_points"`
	DefensePoints json.RawMessage    `json:"defense_points"`
	Enabled       *bool              `json:"enabled"`
	OrderIndex    *int               `json:"order_index"`
	SSHEnabled    *bool              `json:"ssh_enabled"`
	SSHPort       *int               `json:"ssh_port"`
	SSHUser       *string            `json:"ssh_user"`
}

func (h *Handlers) updateTarget(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if _, ok := h.targetEditableEvent(w, r, eventID); !ok {
		return
	}
	targetID, ok := targetIDParam(w, r)
	if !ok {
		return
	}
	existing, ok := h.eventTarget(w, r, eventID, targetID)
	if !ok {
		return
	}
	var req updateTargetRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}

	in := target.FromDB(existing)
	var changed []string
	if req.Name != nil {
		in.Name = *req.Name
		changed = append(changed, "name")
	}
	if req.Description != nil {
		in.Description = *req.Description
		changed = append(changed, "description")
	}
	if req.Image != nil {
		in.Image = *req.Image
		changed = append(changed, "image")
	}
	if req.InternalPort != nil {
		in.InternalPort = *req.InternalPort
		changed = append(changed, "internal_port")
	}
	if req.Env != nil {
		in.Env = *req.Env
		changed = append(changed, "env")
	}
	if req.FlagDelivery != nil {
		in.FlagDelivery = *req.FlagDelivery
		changed = append(changed, "flag_delivery")
	}
	if req.FlagFilePath != nil {
		in.FlagFilePath = *req.FlagFilePath
		changed = append(changed, "flag_file_path")
	}
	if req.CheckerType != nil {
		in.CheckerType = *req.CheckerType
		changed = append(changed, "checker_type")
	}
	if req.CheckerPath != nil {
		in.CheckerPath = *req.CheckerPath
		changed = append(changed, "checker_path")
	}
	if req.CheckerConfig != nil {
		if isJSONNull(req.CheckerConfig) {
			in.CheckerConfig = []byte(`{}`)
		} else {
			in.CheckerConfig = req.CheckerConfig
		}
		changed = append(changed, "checker_config")
	}
	if req.CPULimit != nil {
		in.CPULimit = *req.CPULimit
		changed = append(changed, "cpu_limit")
	}
	if req.MemoryMB != nil {
		in.MemoryMB = *req.MemoryMB
		changed = append(changed, "memory_mb")
	}
	if req.PIDsLimit != nil {
		in.PIDsLimit = *req.PIDsLimit
		changed = append(changed, "pids_limit")
	}
	if req.AttackPoints != nil {
		in.AttackPoints = *req.AttackPoints
		changed = append(changed, "attack_points")
	}
	if req.DefensePoints != nil {
		if isJSONNull(req.DefensePoints) {
			in.DefensePoints = nil
		} else {
			var points int
			if err := json.Unmarshal(req.DefensePoints, &points); err != nil {
				writeInvalidTarget(w, []eventFieldError{{Field: "defense_points", Message: "防御分必须为整数"}})
				return
			}
			in.DefensePoints = &points
		}
		changed = append(changed, "defense_points")
	}
	if req.Enabled != nil {
		in.Enabled = *req.Enabled
		changed = append(changed, "enabled")
	}
	if req.OrderIndex != nil {
		in.OrderIndex = *req.OrderIndex
		changed = append(changed, "order_index")
	}
	if req.SSHEnabled != nil {
		in.SSHEnabled = *req.SSHEnabled
		changed = append(changed, "ssh_enabled")
	}
	if req.SSHPort != nil {
		in.SSHPort = *req.SSHPort
		changed = append(changed, "ssh_port")
	}
	if req.SSHUser != nil {
		in.SSHUser = *req.SSHUser
		changed = append(changed, "ssh_user")
	}

	if fields := h.targetFieldErrors(in); len(fields) > 0 {
		writeInvalidTarget(w, fields)
		return
	}
	params, err := targetParams(eventID, in)
	if err != nil {
		h.log.Error("marshal target env failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if h.pool == nil {
		h.log.Error("target update requires a database pool", "event_id", eventID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin update target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	if !h.lockDraftEventTx(w, r, tx, eventID) {
		return
	}
	if err := db.New(tx).UpdateTarget(r.Context(), db.UpdateTargetParams{
		ID:            targetID,
		Name:          params.Name,
		Description:   params.Description,
		Image:         params.Image,
		InternalPort:  params.InternalPort,
		Env:           params.Env,
		FlagDelivery:  params.FlagDelivery,
		FlagFilePath:  params.FlagFilePath,
		CheckerType:   params.CheckerType,
		CheckerPath:   params.CheckerPath,
		CheckerConfig: params.CheckerConfig,
		CpuLimit:      params.CpuLimit,
		MemoryMb:      params.MemoryMb,
		PidsLimit:     params.PidsLimit,
		AttackPoints:  params.AttackPoints,
		DefensePoints: params.DefensePoints,
		Enabled:       params.Enabled,
		OrderIndex:    params.OrderIndex,
		SshEnabled:    params.SshEnabled,
		SshPort:       params.SshPort,
		SshUser:       params.SshUser,
	}); err != nil {
		if uniqueConstraint(err) == "targets_event_id_name_key" {
			writeError(w, http.StatusConflict, "target_name_taken", "靶机名称已存在")
			return
		}
		h.log.Error("update target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit update target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "target.updated", map[string]any{
		"target_id": targetID, "fields": changed,
	})
	updated, err := h.q.GetTarget(r.Context(), targetID)
	if err != nil {
		h.log.Error("reload target failed", "target_id", targetID, "error", err)
		writeJSON(w, http.StatusOK, map[string]any{"id": targetID})
		return
	}
	writeJSON(w, http.StatusOK, toTargetResponse(updated))
}

func (h *Handlers) deleteTarget(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if _, ok := h.targetEditableEvent(w, r, eventID); !ok {
		return
	}
	targetID, ok := targetIDParam(w, r)
	if !ok {
		return
	}
	existing, ok := h.eventTarget(w, r, eventID, targetID)
	if !ok {
		return
	}
	if h.pool == nil {
		h.log.Error("target deletion requires a database pool", "event_id", eventID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin delete target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	if !h.lockDraftEventTx(w, r, tx, eventID) {
		return
	}
	if err := db.New(tx).DeleteTarget(r.Context(), targetID); err != nil {
		h.log.Error("delete target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit delete target failed", "event_id", eventID, "target_id", targetID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "target.deleted", map[string]any{
		"target_id": targetID, "name": existing.Name,
	})
	w.WriteHeader(http.StatusNoContent)
}
