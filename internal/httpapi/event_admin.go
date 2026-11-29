package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/gamebox"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/round"
	"github.com/decimo/shrike/internal/store/db"
)

const (
	eventNameMaxLen = 64
	minRoundSeconds = 60
	maxRoundSeconds = 1800
)

type eventFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type eventResponse struct {
	ID                   int64           `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Status               string          `json:"status"`
	RegistrationMode     string          `json:"registration_mode"`
	StartAt              *time.Time      `json:"start_at"`
	EndAt                *time.Time      `json:"end_at"`
	RoundDurationSeconds int32           `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           string          `json:"flag_format"`
	PublicScoreboard     bool            `json:"public_scoreboard"`
	ScreenToken          string          `json:"screen_token"`
	CreatedBy            *int64          `json:"created_by"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

func toEventResponse(ev db.Event) eventResponse {
	rules := json.RawMessage(ev.Rules)
	if len(rules) == 0 {
		rules = json.RawMessage(`{}`)
	}
	resp := eventResponse{
		ID:                   ev.ID,
		Name:                 ev.Name,
		Description:          ev.Description,
		Status:               ev.Status,
		RegistrationMode:     ev.RegistrationMode,
		RoundDurationSeconds: ev.RoundDurationSeconds,
		Rules:                rules,
		FlagFormat:           ev.FlagFormat,
		PublicScoreboard:     ev.PublicScoreboard,
		ScreenToken:          ev.ScreenToken,
	}
	if ev.StartAt.Valid {
		t := ev.StartAt.Time.UTC()
		resp.StartAt = &t
	}
	if ev.EndAt.Valid {
		t := ev.EndAt.Time.UTC()
		resp.EndAt = &t
	}
	if ev.CreatedBy.Valid {
		id := ev.CreatedBy.Int64
		resp.CreatedBy = &id
	}
	if ev.CreatedAt.Valid {
		resp.CreatedAt = ev.CreatedAt.Time.UTC()
	}
	if ev.UpdatedAt.Valid {
		resp.UpdatedAt = ev.UpdatedAt.Time.UTC()
	}
	return resp
}

func eventIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "赛事 ID 不合法")
		return 0, false
	}
	return id, true
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请求格式错误")
		return false
	}
	return true
}

func writeErrorFields(w http.ResponseWriter, status int, code, message string, fields []eventFieldError) {
	writeJSON(w, status, map[string]any{
		"error":  map[string]string{"code": code, "message": message},
		"fields": fields,
	})
}

func writeErrorChecks(w http.ResponseWriter, status int, code, message string, checks []preflight.Check) {
	if checks == nil {
		checks = []preflight.Check{}
	}
	writeJSON(w, status, map[string]any{
		"error":  map[string]string{"code": code, "message": message},
		"checks": checks,
	})
}

func newScreenToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

func parseEventTime(raw string) (pgtype.Timestamptz, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return pgtype.Timestamptz{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return pgtype.Timestamptz{}, err
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}, nil
}

// parseEventRules decodes admin-supplied rules over base so a partial PATCH
// keeps untouched keys. Unknown keys are rejected here; stored blobs stay
// lenient through event.ParseRules.
func parseEventRules(raw json.RawMessage, base event.Rules) (event.Rules, []eventFieldError) {
	rules := base
	if len(raw) > 0 && !isJSONNull(raw) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rules); err != nil {
			return event.Rules{}, []eventFieldError{{Field: "rules", Message: err.Error()}}
		}
	}
	if err := rules.Validate(); err != nil {
		return event.Rules{}, []eventFieldError{{Field: "rules", Message: err.Error()}}
	}
	return rules, nil
}

func validateEventBasics(name, registrationMode, flagFormat string, roundSeconds int32) []eventFieldError {
	var fields []eventFieldError
	if name == "" {
		fields = append(fields, eventFieldError{Field: "name", Message: "名称不能为空"})
	} else if utf8.RuneCountInString(name) > eventNameMaxLen {
		fields = append(fields, eventFieldError{Field: "name", Message: "名称不能超过 64 个字符"})
	}
	switch registrationMode {
	case "closed", "invite", "open_approval":
	default:
		fields = append(fields, eventFieldError{Field: "registration_mode", Message: "报名模式不合法"})
	}
	if roundSeconds < minRoundSeconds || roundSeconds > maxRoundSeconds {
		fields = append(fields, eventFieldError{Field: "round_duration_seconds", Message: "回合时长需在 60–1800 秒之间"})
	}
	if strings.TrimSpace(flagFormat) == "" {
		fields = append(fields, eventFieldError{Field: "flag_format", Message: "Flag 格式不能为空"})
	} else if utf8.RuneCountInString(flagFormat) > eventNameMaxLen {
		fields = append(fields, eventFieldError{Field: "flag_format", Message: "Flag 格式不能超过 64 个字符"})
	}
	return fields
}

func validateEventTimes(startAt, endAt pgtype.Timestamptz) []eventFieldError {
	if startAt.Valid && endAt.Valid && !endAt.Time.After(startAt.Time) {
		return []eventFieldError{{Field: "end_at", Message: "结束时间必须晚于开始时间"}}
	}
	return nil
}

type createEventRequest struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	RegistrationMode     *string         `json:"registration_mode"`
	StartAt              string          `json:"start_at"`
	EndAt                string          `json:"end_at"`
	RoundDurationSeconds *int32          `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           *string         `json:"flag_format"`
	PublicScoreboard     *bool           `json:"public_scoreboard"`
}

func (h *Handlers) createEvent(w http.ResponseWriter, r *http.Request) {
	var req createEventRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	registrationMode := "closed"
	if req.RegistrationMode != nil {
		registrationMode = *req.RegistrationMode
	}
	flagFormat := "flag"
	if req.FlagFormat != nil {
		flagFormat = *req.FlagFormat
	}
	roundSeconds := int32(300)
	if req.RoundDurationSeconds != nil {
		roundSeconds = *req.RoundDurationSeconds
	}
	publicScoreboard := true
	if req.PublicScoreboard != nil {
		publicScoreboard = *req.PublicScoreboard
	}

	var fields []eventFieldError
	fields = append(fields, validateEventBasics(name, registrationMode, flagFormat, roundSeconds)...)
	startAt, err := parseEventTime(req.StartAt)
	if err != nil {
		fields = append(fields, eventFieldError{Field: "start_at", Message: "开始时间需为 RFC3339 格式"})
	}
	endAt, err := parseEventTime(req.EndAt)
	if err != nil {
		fields = append(fields, eventFieldError{Field: "end_at", Message: "结束时间需为 RFC3339 格式"})
	}
	fields = append(fields, validateEventTimes(startAt, endAt)...)
	rules, ruleErrs := parseEventRules(req.Rules, event.DefaultRules())
	fields = append(fields, ruleErrs...)
	if len(fields) > 0 {
		writeErrorFields(w, http.StatusBadRequest, "invalid_event", "赛事参数不合法", fields)
		return
	}

	rulesRaw, err := json.Marshal(rules)
	if err != nil {
		h.log.Error("marshal event rules failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	screenToken, err := newScreenToken()
	if err != nil {
		h.log.Error("generate screen token failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	created, err := h.q.CreateEvent(r.Context(), db.CreateEventParams{
		Name:                 name,
		Description:          req.Description,
		RegistrationMode:     registrationMode,
		StartAt:              startAt,
		EndAt:                endAt,
		RoundDurationSeconds: roundSeconds,
		Rules:                rulesRaw,
		FlagFormat:           flagFormat,
		PublicScoreboard:     publicScoreboard,
		ScreenToken:          screenToken,
		CreatedBy:            pgtype.Int8{Int64: su.UserID, Valid: true},
	})
	if err != nil {
		h.log.Error("create event failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.auditEvent(r, &su.UserID, created.ID, "event.created", map[string]any{"name": created.Name})
	writeJSON(w, http.StatusCreated, toEventResponse(created))
}

func (h *Handlers) listEvents(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var (
		events []db.Event
		err    error
	)
	if su.Role == "platform_admin" {
		events, err = h.q.ListEvents(r.Context())
	} else {
		events, err = h.q.ListEventsForStaff(r.Context(), su.UserID)
	}
	if err != nil {
		h.log.Error("list events failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]eventResponse, 0, len(events))
	for _, ev := range events {
		out = append(out, toEventResponse(ev))
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out})
}

func (h *Handlers) getEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("get event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, toEventResponse(ev))
}

type updateEventRequest struct {
	Name                 *string         `json:"name"`
	Description          *string         `json:"description"`
	RegistrationMode     *string         `json:"registration_mode"`
	StartAt              *string         `json:"start_at"`
	EndAt                *string         `json:"end_at"`
	RoundDurationSeconds *int32          `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           *string         `json:"flag_format"`
	PublicScoreboard     *bool           `json:"public_scoreboard"`
}

func (h *Handlers) updateEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("get event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !event.CanEdit(event.Status(ev.Status)) {
		writeError(w, http.StatusConflict, "event_not_editable", "仅草稿状态的赛事可修改")
		return
	}

	var req updateEventRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}

	var (
		changed []string
		fields  []eventFieldError
	)
	name := ev.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		changed = append(changed, "name")
	}
	description := ev.Description
	if req.Description != nil {
		description = *req.Description
		changed = append(changed, "description")
	}
	registrationMode := ev.RegistrationMode
	if req.RegistrationMode != nil {
		registrationMode = *req.RegistrationMode
		changed = append(changed, "registration_mode")
	}
	roundSeconds := ev.RoundDurationSeconds
	if req.RoundDurationSeconds != nil {
		roundSeconds = *req.RoundDurationSeconds
		changed = append(changed, "round_duration_seconds")
	}
	flagFormat := ev.FlagFormat
	if req.FlagFormat != nil {
		flagFormat = *req.FlagFormat
		changed = append(changed, "flag_format")
	}
	publicScoreboard := ev.PublicScoreboard
	if req.PublicScoreboard != nil {
		publicScoreboard = *req.PublicScoreboard
		changed = append(changed, "public_scoreboard")
	}
	startAt := ev.StartAt
	if req.StartAt != nil {
		parsed, err := parseEventTime(*req.StartAt)
		if err != nil {
			fields = append(fields, eventFieldError{Field: "start_at", Message: "开始时间需为 RFC3339 格式"})
		} else {
			startAt = parsed
		}
		changed = append(changed, "start_at")
	}
	endAt := ev.EndAt
	if req.EndAt != nil {
		parsed, err := parseEventTime(*req.EndAt)
		if err != nil {
			fields = append(fields, eventFieldError{Field: "end_at", Message: "结束时间需为 RFC3339 格式"})
		} else {
			endAt = parsed
		}
		changed = append(changed, "end_at")
	}

	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		// Our own writes should always be valid; fall back rather than block edits.
		h.log.Error("stored event rules are invalid", "event_id", id, "error", err)
		rules = event.DefaultRules()
	}
	if req.Rules != nil {
		base := rules
		if isJSONNull(req.Rules) {
			base = event.DefaultRules()
		}
		parsed, ruleErrs := parseEventRules(req.Rules, base)
		fields = append(fields, ruleErrs...)
		rules = parsed
		changed = append(changed, "rules")
	}

	fields = append(fields, validateEventBasics(name, registrationMode, flagFormat, roundSeconds)...)
	fields = append(fields, validateEventTimes(startAt, endAt)...)
	if len(fields) > 0 {
		writeErrorFields(w, http.StatusBadRequest, "invalid_event", "赛事参数不合法", fields)
		return
	}

	rulesRaw, err := json.Marshal(rules)
	if err != nil {
		h.log.Error("marshal event rules failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rows, err := h.q.UpdateEvent(r.Context(), db.UpdateEventParams{
		ID:                   id,
		Name:                 name,
		Description:          description,
		RegistrationMode:     registrationMode,
		StartAt:              startAt,
		EndAt:                endAt,
		RoundDurationSeconds: roundSeconds,
		Rules:                rulesRaw,
		FlagFormat:           flagFormat,
		PublicScoreboard:     publicScoreboard,
		FromStatus:           ev.Status,
	})
	if err != nil {
		h.log.Error("update event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// The WHERE status=$from guard makes the draft-only rule atomic: a concurrent
	// transition that won the lock first leaves 0 rows for this request.
	if rows == 0 {
		writeError(w, http.StatusConflict, "event_not_editable", "仅草稿状态的赛事可修改")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "event.updated", map[string]any{"fields": changed})

	updated, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		h.log.Error("reload event after update failed", "event_id", id, "error", err)
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
		return
	}
	writeJSON(w, http.StatusOK, toEventResponse(updated))
}

func (h *Handlers) deleteEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("get event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	status := event.Status(ev.Status)
	if status != event.StatusDraft && status != event.StatusArchived {
		writeError(w, http.StatusConflict, "event_not_editable", "仅草稿或已归档的赛事可删除")
		return
	}
	// Only a fully reclaimed event may be dropped; deleting it with live
	// gameboxes would leave containers and port rows without an owner.
	count, err := h.q.CountActiveGameboxesByEvent(r.Context(), id)
	if err != nil {
		h.log.Error("count gameboxes failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if count > 0 {
		writeError(w, http.StatusConflict, "gameboxes_exist", "请先回收靶机再删除赛事")
		return
	}
	su, _ := sessionFrom(r.Context())
	// Audit before delete: audit_logs.event_id has ON DELETE SET NULL, so the
	// row survives with a null event_id and the detail snapshot below.
	h.auditEvent(r, &su.UserID, id, "event.deleted", map[string]any{"name": ev.Name, "status": ev.Status})
	if err := h.q.DeleteEvent(r.Context(), id); err != nil {
		h.log.Error("delete event failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) runPreflight(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if h.preflight.Queries == nil {
		h.log.Error("preflight runner has no queries", "event_id", id)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	checks, err := h.preflight.Run(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("run preflight failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": preflight.AllOK(checks), "checks": checks})
}

func parseEventAction(raw string) (event.Action, bool) {
	// ActionCloseRegistration is intentionally absent: the state machine has no
	// edge for it, and "ready" closes registration instead.
	switch action := event.Action(raw); action {
	case event.ActionPreflight, event.ActionOpenRegistration, event.ActionReady,
		event.ActionStart, event.ActionPause, event.ActionResume, event.ActionFinish,
		event.ActionArchive, event.ActionRevertDraft:
		return action, true
	}
	return "", false
}

func (h *Handlers) transitionEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	// Authorize before parsing the body: non-staff must not learn whether their
	// action string was malformed. Referees are staff too, but only the
	// pause/resume actions below are theirs.
	su, _ := sessionFrom(r.Context())
	role := h.eventRole(r.Context(), id, su.UserID, su.Role)
	if role != eventRolePlatformRoot && role != eventRoleAdmin && role != eventRoleReferee {
		writeError(w, http.StatusForbidden, "forbidden", "无权访问该赛事")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	action, ok := parseEventAction(req.Action)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_action", "操作不合法")
		return
	}
	if role == eventRoleReferee && action != event.ActionPause && action != event.ActionResume {
		writeError(w, http.StatusForbidden, "forbidden", "裁判只能暂停或恢复比赛")
		return
	}
	if h.pool == nil {
		h.log.Error("event transition requires a database pool", "event_id", id)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin event transition failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// Hold the event row for the whole read/check/write so two transitions cannot
	// both act on the same status. Under READ COMMITTED the locking read sees the
	// row as of lock acquisition, so this sighting is authoritative.
	ev, err := lockEventRowForUpdate(r.Context(), tx, id)
	if err != nil {
		h.writeEventLockError(w, id, err)
		return
	}
	current := event.Status(ev.Status)
	next, allowed := event.Next(current, action)
	if !allowed {
		writeError(w, http.StatusConflict, "invalid_transition", "当前状态不允许该操作")
		return
	}
	// Sending an event back to draft while its gameboxes still exist would
	// orphan containers and ports: make the operator reclaim them first.
	if action == event.ActionRevertDraft {
		count, err := db.New(tx).CountActiveGameboxesByEvent(r.Context(), id)
		if err != nil {
			h.log.Error("count gameboxes failed", "event_id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if count > 0 {
			writeError(w, http.StatusConflict, "gameboxes_exist", "请先回收靶机再退回草稿")
			return
		}
	}
	if action == event.ActionPreflight || action == event.ActionReady {
		if h.preflight.Queries == nil {
			h.log.Error("preflight runner has no queries", "event_id", id)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		checks, err := h.preflight.Run(r.Context(), id)
		if err != nil {
			h.log.Error("run preflight failed", "event_id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		// AllOK covers the approved-team check, so a passing report guarantees
		// at least one approved team for ready.
		if !preflight.AllOK(checks) {
			writeErrorChecks(w, http.StatusBadRequest, "preflight_failed", "预检未通过，请修正后重试", checks)
			return
		}
	}
	rows, err := db.New(tx).UpdateEventStatus(r.Context(), db.UpdateEventStatusParams{
		ID: id, Status: string(next), FromStatus: string(current),
	})
	if err != nil {
		h.log.Error("update event status failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// The from_status guard backs up the row lock; zero rows means the event
	// moved while this request waited, which is a lost race, not a server error.
	if rows == 0 {
		writeError(w, http.StatusConflict, "invalid_transition", "当前状态不允许该操作")
		return
	}
	// Gamebox jobs join the status write in the same transaction: a transition
	// either persists both or neither.
	if err := h.enqueueLifecycleJobs(r.Context(), tx, ev, action); err != nil {
		if errors.Is(err, round.ErrRoundActive) {
			writeError(w, http.StatusConflict, "round_active", "请等待当前回合结算完成")
			return
		}
		if errors.Is(err, round.ErrRoundSettling) {
			writeError(w, http.StatusConflict, "round_settling", "请等待当前回合结算完成")
			return
		}
		h.log.Error("enqueue lifecycle jobs failed", "event_id", id, "action", action, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit event transition failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.auditEvent(r, &su.UserID, id, "event.status_changed", map[string]any{
		"action": string(action), "from": string(current), "to": string(next),
	})
	if h.hub != nil {
		if payload, err := h.roundSnapshot(r.Context(), id); err == nil {
			h.hub.Publish(id, "round", payload)
		}
	}
	updated, err := h.q.GetEvent(r.Context(), id)
	if err != nil {
		h.log.Error("reload event after transition failed", "event_id", id, "error", err)
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": string(next)})
		return
	}
	writeJSON(w, http.StatusOK, toEventResponse(updated))
}

// enqueueLifecycleJobs adds the gamebox jobs that a status change implies. It
// runs inside the transition transaction so the jobs and the new status commit
// together.
func (h *Handlers) enqueueLifecycleJobs(ctx context.Context, tx pgx.Tx, ev db.Event, action event.Action) error {
	q := db.New(tx)
	switch action {
	case event.ActionStart:
		if _, err := gamebox.EnqueueProvision(ctx, q, ev.ID); err != nil {
			return err
		}
		_, err := round.EnqueueStart(ctx, q, ev.ID, 1, time.Now().UTC())
		return err
	case event.ActionPause:
		return round.PauseTx(ctx, tx, ev.ID)
	case event.ActionResume:
		return round.ResumeTx(ctx, tx, ev.ID)
	case event.ActionFinish:
		rules, err := event.ParseRules(ev.Rules)
		if err != nil {
			rules = event.DefaultRules()
		}
		runAt := time.Now().UTC().Add(time.Duration(rules.TeardownDelaySeconds) * time.Second)
		if _, err := gamebox.EnqueueTeardown(ctx, q, ev.ID, false, runAt); err != nil {
			return err
		}
		return round.FinishTx(ctx, tx, ev.ID)
	case event.ActionArchive:
		if _, err := q.GetRunningRound(ctx, ev.ID); err == nil {
			return round.ErrRoundActive
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := q.GetSettlingRound(ctx, ev.ID); err == nil {
			return round.ErrRoundActive
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		count, err := q.CountActiveGameboxesByEvent(ctx, ev.ID)
		if err != nil {
			return err
		}
		if _, err := q.CancelPendingJobsForEvent(ctx, ev.ID); err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		_, err = gamebox.EnqueueTeardown(ctx, q, ev.ID, true, time.Now().UTC())
		return err
	}
	return nil
}
