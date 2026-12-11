package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/gamebox"
)

// adminGamebox adds SSH credentials to the shared view without putting them on
// GameboxView, which also feeds the realtime broadcast.
type adminGamebox struct {
	gamebox.GameboxView
	SSH *gamebox.SSHCredential `json:"ssh,omitempty"`
}

type gameboxesResponse struct {
	Gameboxes []adminGamebox `json:"gameboxes"`
	Counts    map[string]int `json:"counts"`
}

func gameboxIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_id", "实例 ID 不合法")
		return 0, false
	}
	return id, true
}

func (h *Handlers) listGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if h.gameboxes == nil {
		h.log.Error("gamebox service not configured")
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	boxes, err := h.gameboxes.List(r.Context(), eventID)
	if err != nil {
		h.log.Error("list gameboxes failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	role := h.eventRole(r.Context(), eventID, su.UserID, su.Role)
	showSSH := role == eventRolePlatformRoot || role == eventRoleAdmin
	items := make([]adminGamebox, 0, len(boxes))
	for _, box := range boxes {
		item := adminGamebox{GameboxView: box}
		// Referees never see credentials. Admins get them only for running
		// boxes, and SSHCredential itself re-checks that SSH is enabled. An
		// empty PUBLIC_HOST leaves no usable address, so omit the whole object.
		if showSSH && h.cfg.PublicHost != "" && box.Status == "running" {
			cred, credErr := h.gameboxes.SSHCredential(r.Context(), box.ID)
			switch {
			case credErr == nil:
				cred.Host = h.cfg.PublicHost
				item.SSH = &cred
			case !errors.Is(credErr, gamebox.ErrSSHUnavailable):
				h.log.Warn("decrypt ssh credential failed", "gamebox_id", box.ID, "error", credErr)
			}
		}
		items = append(items, item)
	}
	counts := map[string]int{"pending": 0, "creating": 0, "running": 0, "stopped": 0, "error": 0, "removed": 0}
	for _, box := range items {
		counts[box.Status]++
	}
	writeJSON(w, http.StatusOK, gameboxesResponse{Gameboxes: items, Counts: counts})
}

// maskSSHPorts hides SSH fields from everyone except platform admins and event
// admins. eventRole returns eventRoleNone when its lookup fails, so the
// allow-list form keeps a transient error from leaking ports to a referee.
func maskSSHPorts(result gamebox.ResetResult, role eventRole) gamebox.ResetResult {
	if role == eventRolePlatformRoot || role == eventRoleAdmin {
		return result
	}
	result.SSHHostPort = 0
	result.SSHPortChanged = false
	return result
}

func (h *Handlers) provisionGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	ev, err := h.q.GetEvent(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
			return
		}
		h.log.Error("get event failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !gamebox.CanProvision(event.Status(ev.Status)) {
		writeError(w, http.StatusConflict, "event_not_provisionable", "当前赛事状态不能拉起靶机")
		return
	}
	job, err := gamebox.EnqueueProvision(r.Context(), h.q, eventID)
	if err != nil {
		h.log.Error("enqueue provision job failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "gamebox.provision_requested", map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": "queued"})
}

func (h *Handlers) reconcileGameboxes(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, eventID, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	if h.gameboxes == nil {
		h.log.Error("gamebox service not configured")
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	report, err := h.gameboxes.ReconcileEvent(r.Context(), eventID)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, "request_timeout", "请求超时，未执行对账")
			return
		}
		h.log.Error("reconcile gameboxes failed", "event_id", eventID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "gamebox.reconciled", map[string]any{
		"checked": report.Checked, "missing": report.Missing, "errors": report.Errors,
		"orphans": len(report.Orphans),
	})
	writeJSON(w, http.StatusOK, report)
}

func (h *Handlers) resetGamebox(w http.ResponseWriter, r *http.Request) {
	gameboxID, ok := gameboxIDParam(w, r)
	if !ok {
		return
	}
	if h.gameboxes == nil {
		h.log.Error("gamebox service not configured")
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	gb, err := h.q.GetGamebox(r.Context(), gameboxID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
			return
		}
		h.log.Error("get gamebox failed", "gamebox_id", gameboxID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if !h.requireEventRole(w, r, gb.EventID, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	su, _ := sessionFrom(r.Context())
	role := h.eventRole(r.Context(), gb.EventID, su.UserID, su.Role)
	result, err := h.gameboxes.Reset(r.Context(), gameboxID, &su.UserID)
	switch {
	case errors.Is(err, gamebox.ErrBusy):
		writeError(w, http.StatusConflict, "gamebox_busy", "实例正在创建或重置，请稍后再试")
		return
	case errors.Is(err, gamebox.ErrEventState):
		writeError(w, http.StatusConflict, "event_not_resettable", "当前赛事状态不能重置实例")
		return
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "gamebox_not_found", "实例不存在")
		return
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "request_timeout", "请求超时，未完成重置")
		return
	case err != nil:
		h.log.Error("reset gamebox failed", "gamebox_id", gameboxID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	result = maskSSHPorts(result, role)
	h.auditEvent(r, &su.UserID, gb.EventID, "gamebox.reset_requested", map[string]any{
		"gamebox_id": gameboxID, "self": false, "port_changed": result.PortChanged, "host_port": result.HostPort,
	})
	writeJSON(w, http.StatusOK, result)
}
