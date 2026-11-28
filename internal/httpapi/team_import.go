package httpapi

import (
	"errors"
	"fmt"
	"mime"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/team"
)

const (
	// teamImportBodyLimit caps the CSV upload. 500 rows fit far below this.
	teamImportBodyLimit = 2 << 20
	// teamImportContentType is the only accepted request media type.
	teamImportContentType = "text/csv"
)

// importTeams replaces nothing: it appends a whole roster batch and answers
// with a one-time credential sheet. Every row is validated and imported in one
// transaction, so a bad row yields 400 and zero writes.
func (h *Handlers) importTeams(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	// Authorize before revealing whether the event exists.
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
	// Rosters are organizer-managed, so import is allowed exactly while the
	// event is still being prepared (draft) or is taking registrations.
	if ev.Status != string(event.StatusDraft) && ev.Status != string(event.StatusRegistration) {
		writeError(w, http.StatusConflict, "event_not_editable", "赛事当前状态不允许导入队伍")
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != teamImportContentType {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "请求内容必须是 text/csv")
		return
	}
	rules, err := event.ParseRules(ev.Rules)
	if err != nil {
		h.log.Error("stored event rules are invalid", "event_id", ev.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, teamImportBodyLimit)

	rows, err := team.ParseCSV(r.Body, rules.MaxTeamSize)
	if err != nil {
		h.writeImportError(w, id, err)
		return
	}
	if h.pool == nil {
		h.log.Error("team import requires a database pool", "event_id", ev.ID)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	result, err := team.Import(r.Context(), h.pool, h.q, ev.ID, rows, rules.MaxTeamSize)
	if err != nil {
		h.writeImportError(w, id, err)
		return
	}
	credentials, err := team.CredentialsCSV(result.Credentials)
	if err != nil {
		// The import already committed; do not pretend otherwise, but the
		// organizer gets no usable sheet, so surface a server error.
		h.log.Error("render credential csv failed", "event_id", ev.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	su, _ := sessionFrom(r.Context())
	// Audited after commit and without any password: only counts leave here.
	h.auditEvent(r, &su.UserID, ev.ID, "event.teams_imported", map[string]any{
		"teams": result.Teams, "users": result.Users,
	})

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="credentials.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(credentials)
}

// writeImportError maps parser/importer errors to responses. Row-level problems
// are 400 with the offending fields; an oversized body is 413; anything else is
// an internal failure, logged without the CSV contents or any password.
func (h *Handlers) writeImportError(w http.ResponseWriter, eventID int64, err error) {
	// The event left draft/registration after the handler's first check but
	// before the import transaction took its lock; nothing was written.
	if errors.Is(err, team.ErrEventNotEditable) {
		writeError(w, http.StatusConflict, "event_not_editable", "赛事当前状态不允许导入队伍")
		return
	}
	var tooMany *team.TooManyAccountsError
	if errors.As(err, &tooMany) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]string{
				"code":    "too_many_accounts",
				"message": fmt.Sprintf("单次最多导入 %d 个账号，本次 %d 个，请分批导入", tooMany.Limit, tooMany.Accounts),
			},
			"limit": tooMany.Limit,
		})
		return
	}
	var validation *team.ValidationError
	if errors.As(err, &validation) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":  map[string]string{"code": "invalid_csv", "message": "CSV 内容有误"},
			"fields": validation.FieldErrors,
		})
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "CSV 文件不能超过 2MB")
		return
	}
	h.log.Error("team import failed", "event_id", eventID, "error", err)
	writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
}
