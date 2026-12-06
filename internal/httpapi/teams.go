package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/team"
)

const (
	teamStatusPending  = "pending"
	teamStatusApproved = "approved"
	teamStatusRejected = "rejected"

	teamRoleCaptain = "captain"
	teamRoleMember  = "member"

	// inviteCodeAttempts bounds retries when a generated code collides with an
	// existing team's code (64-bit space, so this is effectively never).
	inviteCodeAttempts = 3
)

type teamResponse struct {
	ID          int64     `json:"id"`
	EventID     int64     `json:"event_id"`
	Name        string    `json:"name"`
	Affiliation string    `json:"affiliation"`
	InviteCode  string    `json:"invite_code"`
	Status      string    `json:"status"`
	MemberCount int64     `json:"member_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type teamMemberResponse struct {
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	AvatarURL any    `json:"avatar_url"`
	Role      string `json:"role"`
}

func toTeamResponse(tm db.Team, memberCount int64) teamResponse {
	return teamResponse{
		ID:          tm.ID,
		EventID:     tm.EventID,
		Name:        tm.Name,
		Affiliation: tm.Affiliation,
		InviteCode:  tm.InviteCode,
		Status:      tm.Status,
		MemberCount: memberCount,
		CreatedAt:   teamTime(tm.CreatedAt),
		UpdatedAt:   teamTime(tm.UpdatedAt),
	}
}

func teamTime(ts pgtype.Timestamptz) time.Time {
	if !ts.Valid {
		return time.Time{}
	}
	return ts.Time.UTC()
}

// uniqueConstraint returns the constraint name of a PostgreSQL unique
// violation, or "" for any other error.
func uniqueConstraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName
	}
	return ""
}

func teamIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_team_id", "队伍 ID 不合法")
		return 0, false
	}
	return id, true
}

// teamReadAccess reports the caller's role in the team ("" when they are not a
// member) and whether they may read it: members, event staff, and platform
// admins can; everyone else cannot.
func (h *Handlers) teamReadAccess(ctx context.Context, tm db.Team, su SessionUser) (string, bool, error) {
	member, err := h.q.GetTeamMember(ctx, db.GetTeamMemberParams{TeamID: tm.ID, UserID: su.UserID})
	if err == nil {
		return member.Role, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}
	role := h.eventRole(ctx, tm.EventID, su.UserID, su.Role)
	return "", role != eventRoleNone, nil
}

func (h *Handlers) getTeamByID(w http.ResponseWriter, r *http.Request) (db.Team, bool) {
	id, ok := teamIDParam(w, r)
	if !ok {
		return db.Team{}, false
	}
	tm, err := h.q.GetTeam(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "team_not_found", "队伍不存在")
			return db.Team{}, false
		}
		h.log.Error("get team failed", "team_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Team{}, false
	}
	return tm, true
}

func (h *Handlers) requireTeamCaptain(w http.ResponseWriter, r *http.Request, tm db.Team, su SessionUser) bool {
	member, err := h.q.GetTeamMember(r.Context(), db.GetTeamMemberParams{TeamID: tm.ID, UserID: su.UserID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusForbidden, "forbidden", "仅队长可执行该操作")
			return false
		}
		h.log.Error("get team member failed", "team_id", tm.ID, "user_id", su.UserID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return false
	}
	if member.Role != teamRoleCaptain {
		writeError(w, http.StatusForbidden, "forbidden", "仅队长可执行该操作")
		return false
	}
	return true
}

// requireRegistrationStatus writes 409 when the event has left registration.
func requireRegistrationStatus(w http.ResponseWriter, ev db.Event) bool {
	return requireRegistrationEventStatus(w, ev.Status)
}

// requireRegistrationEventStatus is requireRegistrationStatus for a bare status
// string, which is what an in-transaction event row lock returns.
func requireRegistrationEventStatus(w http.ResponseWriter, status string) bool {
	if status != string(event.StatusRegistration) {
		writeError(w, http.StatusConflict, "registration_not_open", "赛事当前不在报名阶段")
		return false
	}
	return true
}

type createTeamRequest struct {
	EventID     int64  `json:"event_id"`
	Name        string `json:"name"`
	Affiliation string `json:"affiliation"`
}

func (h *Handlers) createTeam(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req createTeamRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if req.EventID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_event_id", "赛事 ID 不合法")
		return
	}
	name := strings.TrimSpace(req.Name)
	if err := team.ValidName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_name", err.Error())
		return
	}
	if h.pool == nil {
		h.log.Error("team creation requires a database pool", "event_id", req.EventID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin create team tx failed", "event_id", req.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	// The event row lock serializes this write with lifecycle transitions: the
	// status checked here cannot change until this transaction ends.
	var eventStatus, registrationMode string
	if err := tx.QueryRow(r.Context(),
		`SELECT status, registration_mode FROM events WHERE id=$1 FOR SHARE`, req.EventID).
		Scan(&eventStatus, &registrationMode); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("lock event failed", "event_id", req.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !requireRegistrationEventStatus(w, eventStatus) {
		return
	}
	if registrationMode == "closed" {
		writeError(w, http.StatusForbidden, "registration_closed", "赛事未开放报名")
		return
	}

	qtx := db.New(tx)
	// Friendly pre-checks; the UNIQUE constraints below stay authoritative and
	// cover the race between these reads and the insert.
	if _, err := qtx.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: req.EventID, UserID: su.UserID}); err == nil {
		writeError(w, http.StatusConflict, "already_in_team", "你已加入该赛事的队伍")
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		h.log.Error("get team for user failed", "event_id", req.EventID, "user_id", su.UserID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := qtx.GetTeamByEventAndName(r.Context(), db.GetTeamByEventAndNameParams{EventID: req.EventID, Name: name}); err == nil {
		writeError(w, http.StatusConflict, "team_name_taken", "队名已被使用")
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		h.log.Error("get team by name failed", "event_id", req.EventID, "name", name, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	status := teamStatusApproved
	if registrationMode == "open_approval" {
		status = teamStatusPending
	}
	created, err := createTeamWithInviteCode(r.Context(), tx, db.CreateTeamParams{
		EventID:     req.EventID,
		Name:        name,
		Affiliation: strings.TrimSpace(req.Affiliation),
		Status:      status,
	}, su.UserID)
	if err != nil {
		switch uniqueConstraint(err) {
		case "teams_event_id_name_key":
			writeError(w, http.StatusConflict, "team_name_taken", "队名已被使用")
		case "team_members_event_id_user_id_key":
			writeError(w, http.StatusConflict, "already_in_team", "你已加入该赛事的队伍")
		default:
			h.log.Error("create team failed", "event_id", req.EventID, "user_id", su.UserID, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		}
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit create team tx failed", "event_id", req.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.auditEvent(r, &su.UserID, req.EventID, "event.team_created", map[string]any{
		"team_id": created.ID, "name": created.Name, "status": created.Status,
	})
	writeJSON(w, http.StatusCreated, toTeamResponse(created, 1))
}

// createTeamWithInviteCode creates the team and its captain inside the caller's
// transaction. invite_code is globally unique; a collision rolls back only the
// team savepoint and retries with a fresh code.
func createTeamWithInviteCode(ctx context.Context, tx pgx.Tx, params db.CreateTeamParams, captainID int64) (db.Team, error) {
	var lastErr error
	for attempt := 0; attempt < inviteCodeAttempts; attempt++ {
		code, err := team.NewInviteCode()
		if err != nil {
			return db.Team{}, err
		}
		params.InviteCode = code
		sub, err := tx.Begin(ctx)
		if err != nil {
			return db.Team{}, err
		}
		subq := db.New(sub)
		created, err := subq.CreateTeam(ctx, params)
		if err == nil {
			// The membership event_id always comes from the team row, never from
			// the caller, so the two cannot disagree.
			err = subq.AddTeamMember(ctx, db.AddTeamMemberParams{
				TeamID: created.ID, UserID: captainID, EventID: created.EventID, Role: teamRoleCaptain,
			})
		}
		if err == nil {
			if err := sub.Commit(ctx); err != nil {
				return db.Team{}, err
			}
			return created, nil
		}
		_ = sub.Rollback(ctx)
		if uniqueConstraint(err) != "teams_invite_code_key" {
			return db.Team{}, err
		}
		lastErr = err
	}
	return db.Team{}, fmt.Errorf("invite code collision limit reached: %w", lastErr)
}

type joinTeamRequest struct {
	InviteCode string `json:"invite_code"`
}

func (h *Handlers) joinTeam(w http.ResponseWriter, r *http.Request) {
	su, _ := sessionFrom(r.Context())
	var req joinTeamRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	code := strings.TrimSpace(req.InviteCode)
	if code == "" {
		writeError(w, http.StatusBadRequest, "invalid_invite_code", "邀请码不能为空")
		return
	}
	if h.pool == nil {
		h.log.Error("team join requires a database pool")
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin join team tx failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	qtx := h.q.WithTx(tx)

	tm, err := qtx.GetTeamByInviteCode(r.Context(), code)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "invalid_invite_code", "邀请码无效")
			return
		}
		h.log.Error("get team by invite code failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// Lock order is event then team, matching every other lifecycle write, so a
	// join cannot deadlock against a transition or an approval.
	var eventStatus, registrationMode string
	if err := tx.QueryRow(r.Context(),
		`SELECT status, registration_mode FROM events WHERE id=$1 FOR SHARE`, tm.EventID).
		Scan(&eventStatus, &registrationMode); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("lock event failed", "event_id", tm.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !requireRegistrationEventStatus(w, eventStatus) {
		return
	}
	// Matches createTeam: closed events are roster-managed (CSV import), so
	// invite-code self-join is refused even for an already-approved team.
	if registrationMode == "closed" {
		writeError(w, http.StatusForbidden, "registration_closed", "赛事未开放报名")
		return
	}
	// Lock the team row so concurrent joins serialize and the capacity check
	// cannot be overshot by two requests reading the same count.
	var teamStatus string
	if err := tx.QueryRow(r.Context(), `SELECT status FROM teams WHERE id=$1 FOR UPDATE`, tm.ID).Scan(&teamStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "team_not_found", "队伍不存在")
			return
		}
		h.log.Error("lock team failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if teamStatus != teamStatusApproved {
		writeError(w, http.StatusConflict, "team_not_approved", "队伍尚未通过审核")
		return
	}
	tm.Status = teamStatus
	ev, err := qtx.GetEvent(r.Context(), tm.EventID)
	if err != nil {
		h.log.Error("get event for join failed", "event_id", tm.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		h.log.Error("stored event rules are invalid", "event_id", ev.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := qtx.GetTeamForUser(r.Context(), db.GetTeamForUserParams{EventID: tm.EventID, UserID: su.UserID}); err == nil {
		writeError(w, http.StatusConflict, "already_in_team", "你已加入该赛事的队伍")
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		h.log.Error("get team for user failed", "event_id", tm.EventID, "user_id", su.UserID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	count, err := qtx.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		h.log.Error("count team members failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if count >= int64(rules.MaxTeamSize) {
		writeError(w, http.StatusConflict, "team_full", "队伍人数已达上限")
		return
	}
	// event_id comes from the team row, never from the request.
	if err := qtx.AddTeamMember(r.Context(), db.AddTeamMemberParams{
		TeamID: tm.ID, UserID: su.UserID, EventID: tm.EventID, Role: teamRoleMember,
	}); err != nil {
		switch uniqueConstraint(err) {
		case "team_members_event_id_user_id_key", "team_members_pkey":
			writeError(w, http.StatusConflict, "already_in_team", "你已加入该赛事的队伍")
		default:
			h.log.Error("add team member failed", "team_id", tm.ID, "user_id", su.UserID, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		}
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit join team tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.auditEvent(r, &su.UserID, tm.EventID, "event.team_joined", map[string]any{
		"team_id": tm.ID, "name": tm.Name,
	})
	writeJSON(w, http.StatusCreated, toTeamResponse(tm, count+1))
}

func (h *Handlers) getTeam(w http.ResponseWriter, r *http.Request) {
	tm, ok := h.getTeamByID(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	_, allowed, err := h.teamReadAccess(r.Context(), tm, su)
	if err != nil {
		h.log.Error("check team access failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "无权访问该队伍")
		return
	}
	count, err := h.q.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		h.log.Error("count team members failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, toTeamResponse(tm, count))
}

func (h *Handlers) listTeamMembers(w http.ResponseWriter, r *http.Request) {
	tm, ok := h.getTeamByID(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	_, allowed, err := h.teamReadAccess(r.Context(), tm, su)
	if err != nil {
		h.log.Error("check team access failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "无权访问该队伍")
		return
	}
	rows, err := h.q.ListTeamMembers(r.Context(), tm.ID)
	if err != nil {
		h.log.Error("list team members failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]teamMemberResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, teamMemberResponse{
			UserID: row.UserID, Username: row.Username,
			AvatarURL: avatarURL(row.AvatarPath), Role: row.Role,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": out})
}

type updateTeamRequest struct {
	Name        *string `json:"name"`
	Affiliation *string `json:"affiliation"`
}

func (h *Handlers) updateTeam(w http.ResponseWriter, r *http.Request) {
	tm, ok := h.getTeamByID(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	if !h.requireTeamCaptain(w, r, tm, su) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), tm.EventID)
	if err != nil {
		h.log.Error("get event failed", "event_id", tm.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !requireRegistrationStatus(w, ev) {
		return
	}
	var req updateTeamRequest
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if req.Name == nil && req.Affiliation == nil {
		writeError(w, http.StatusBadRequest, "no_fields", "没有需要更新的字段")
		return
	}
	name := tm.Name
	affiliation := tm.Affiliation
	var changed []string
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if err := team.ValidName(name); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_name", err.Error())
			return
		}
		if name != tm.Name {
			if existing, err := h.q.GetTeamByEventAndName(r.Context(), db.GetTeamByEventAndNameParams{EventID: tm.EventID, Name: name}); err == nil && existing.ID != tm.ID {
				writeError(w, http.StatusConflict, "team_name_taken", "队名已被使用")
				return
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				h.log.Error("get team by name failed", "event_id", tm.EventID, "name", name, "error", err)
				writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
				return
			}
			changed = append(changed, "name")
		}
	}
	if req.Affiliation != nil {
		affiliation = strings.TrimSpace(*req.Affiliation)
		if affiliation != tm.Affiliation {
			changed = append(changed, "affiliation")
		}
	}
	if h.pool == nil {
		h.log.Error("team update requires a database pool", "team_id", tm.ID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin update team tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	// Re-check registration inside the write transaction so a rename cannot
	// commit after the event moved on.
	if !h.lockRegistrationEventTx(w, r, tx, tm.EventID) {
		return
	}
	if err := db.New(tx).UpdateTeam(r.Context(), db.UpdateTeamParams{ID: tm.ID, Name: name, Affiliation: affiliation}); err != nil {
		if uniqueConstraint(err) == "teams_event_id_name_key" {
			writeError(w, http.StatusConflict, "team_name_taken", "队名已被使用")
			return
		}
		h.log.Error("update team failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit update team tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if len(changed) > 0 {
		h.auditEvent(r, &su.UserID, tm.EventID, "team.updated", map[string]any{
			"team_id": tm.ID, "fields": changed,
		})
	}
	updated, err := h.q.GetTeam(r.Context(), tm.ID)
	if err != nil {
		h.log.Error("reload team after update failed", "team_id", tm.ID, "error", err)
		writeJSON(w, http.StatusOK, map[string]any{"id": tm.ID})
		return
	}
	count, err := h.q.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		h.log.Warn("count team members failed", "team_id", tm.ID, "error", err)
	}
	writeJSON(w, http.StatusOK, toTeamResponse(updated, count))
}

func (h *Handlers) removeTeamMember(w http.ResponseWriter, r *http.Request) {
	tm, ok := h.getTeamByID(w, r)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	if !h.requireTeamCaptain(w, r, tm, su) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), tm.EventID)
	if err != nil {
		h.log.Error("get event failed", "event_id", tm.EventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !requireRegistrationStatus(w, ev) {
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "userID"), 10, 64)
	if err != nil || userID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_user_id", "用户 ID 不合法")
		return
	}
	if userID == su.UserID {
		writeError(w, http.StatusBadRequest, "cannot_remove_self", "队长不能移除自己")
		return
	}
	if _, err := h.q.GetTeamMember(r.Context(), db.GetTeamMemberParams{TeamID: tm.ID, UserID: userID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "member_not_found", "该用户不是队伍成员")
			return
		}
		h.log.Error("get team member failed", "team_id", tm.ID, "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if h.pool == nil {
		h.log.Error("member removal requires a database pool", "team_id", tm.ID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin remove team member tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	if !h.lockRegistrationEventTx(w, r, tx, tm.EventID) {
		return
	}
	if err := db.New(tx).DeleteTeamMember(r.Context(), db.DeleteTeamMemberParams{TeamID: tm.ID, UserID: userID}); err != nil {
		h.log.Error("delete team member failed", "team_id", tm.ID, "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit remove team member tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	h.auditEvent(r, &su.UserID, tm.EventID, "team.member_removed", map[string]any{
		"team_id": tm.ID, "user_id": userID,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) listEventTeams(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	// Authorize before revealing whether the event exists.
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	rows, err := h.q.ListTeamsByEvent(r.Context(), id)
	if err != nil {
		h.log.Error("list event teams failed", "event_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]teamResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, teamResponse{
			ID:          row.ID,
			EventID:     row.EventID,
			Name:        row.Name,
			Affiliation: row.Affiliation,
			InviteCode:  row.InviteCode,
			Status:      row.Status,
			MemberCount: row.MemberCount,
			CreatedAt:   teamTime(row.CreatedAt),
			UpdatedAt:   teamTime(row.UpdatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": out})
}

func (h *Handlers) updateTeamStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	teamID, err := strconv.ParseInt(chi.URLParam(r, "teamID"), 10, 64)
	if err != nil || teamID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_team_id", "队伍 ID 不合法")
		return
	}
	tm, err := h.q.GetTeam(r.Context(), teamID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "team_not_found", "队伍不存在")
			return
		}
		h.log.Error("get team failed", "team_id", teamID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// The team must belong to the event in the URL, otherwise the path is a lie.
	if tm.EventID != id {
		writeError(w, http.StatusNotFound, "team_not_found", "队伍不存在")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	if req.Status != teamStatusApproved && req.Status != teamStatusRejected {
		writeError(w, http.StatusBadRequest, "invalid_status", "状态只能是 approved 或 rejected")
		return
	}
	if tm.Status != teamStatusPending {
		writeError(w, http.StatusConflict, "team_not_pending", "仅待审核队伍可变更状态")
		return
	}
	if h.pool == nil {
		h.log.Error("team status update requires a database pool", "team_id", tm.ID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		h.log.Error("begin team status tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	// Roster decisions belong to the registration phase. Holding the event row
	// here also blocks a concurrent transition to ready until this decision ends.
	eventStatus, err := lockEventForUpdate(r.Context(), tx, id)
	if err != nil {
		h.writeEventLockError(w, id, err)
		return
	}
	if !requireRegistrationEventStatus(w, eventStatus) {
		return
	}
	rows, err := db.New(tx).UpdatePendingTeamStatus(r.Context(), db.UpdatePendingTeamStatusParams{ID: tm.ID, Status: req.Status})
	if err != nil {
		h.log.Error("update team status failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// The WHERE status='pending' guard makes the transition atomic: a concurrent
	// approve/reject that got here first leaves 0 rows for this request.
	if rows == 0 {
		writeError(w, http.StatusConflict, "team_not_pending", "仅待审核队伍可变更状态")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.log.Error("commit team status tx failed", "team_id", tm.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "event.team_status_changed", map[string]any{
		"team_id": tm.ID, "team_name": tm.Name, "from": tm.Status, "to": req.Status,
	})
	count, err := h.q.CountTeamMembers(r.Context(), tm.ID)
	if err != nil {
		h.log.Warn("count team members failed", "team_id", tm.ID, "error", err)
	}
	tm.Status = req.Status
	writeJSON(w, http.StatusOK, toTeamResponse(tm, count))
}
