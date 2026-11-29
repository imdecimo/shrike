package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/decimo/shrike/internal/realtime"
	"github.com/decimo/shrike/internal/store/db"
)

type bulletinView struct {
	ID          int64      `json:"id"`
	EventID     int64      `json:"event_id"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Severity    string     `json:"severity"`
	PublishedAt *time.Time `json:"published_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func bulletinViewFromRow(row db.Bulletin) bulletinView {
	out := bulletinView{
		ID: row.ID, EventID: row.EventID, Title: row.Title, Body: row.Body,
		Severity: row.Severity, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time,
	}
	if row.PublishedAt.Valid {
		t := row.PublishedAt.Time
		out.PublishedAt = &t
	}
	return out
}

func publishedBulletinFromRow(row db.Bulletin) realtime.Bulletin {
	view := bulletinViewFromRow(row)
	out := realtime.Bulletin{ID: view.ID, Title: view.Title, Body: view.Body, Severity: view.Severity}
	if view.PublishedAt != nil {
		out.PublishedAt = *view.PublishedAt
	}
	return out
}

func validSeverity(s string) bool {
	return s == "info" || s == "warning" || s == "critical"
}

func (h *Handlers) publishBulletin(eventID int64, view bulletinView) {
	if h.hub == nil || view.PublishedAt == nil {
		return
	}
	h.hub.Publish(eventID, "bulletins", realtime.Bulletins{Bulletins: []realtime.Bulletin{{
		ID: view.ID, Title: view.Title, Body: view.Body, Severity: view.Severity,
		PublishedAt: *view.PublishedAt,
	}}})
}

func (h *Handlers) listPublicBulletins(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if _, err := h.q.GetEvent(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	rows, err := h.q.ListPublishedBulletins(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]bulletinView, 0, len(rows))
	for _, row := range rows {
		out = append(out, bulletinViewFromRow(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulletins": out})
}

func (h *Handlers) listAdminBulletins(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	if !h.requireEventExists(w, r, id) {
		return
	}
	rows, err := h.q.ListBulletinsByEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([]bulletinView, 0, len(rows))
	for _, row := range rows {
		out = append(out, bulletinViewFromRow(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bulletins": out})
}

func (h *Handlers) createBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	var req struct {
		Title     string `json:"title"`
		Body      string `json:"body"`
		Severity  string `json:"severity"`
		Published bool   `json:"published"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)
	if req.Title == "" || req.Body == "" {
		writeError(w, http.StatusBadRequest, "invalid_bulletin", "标题和内容不能为空")
		return
	}
	if req.Severity == "" {
		req.Severity = "info"
	}
	if !validSeverity(req.Severity) {
		writeError(w, http.StatusBadRequest, "invalid_severity", "公告级别不合法")
		return
	}
	su, _ := sessionFrom(r.Context())
	publishedAt := pgtype.Timestamptz{}
	if req.Published {
		publishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	row, err := h.q.CreateBulletin(r.Context(), db.CreateBulletinParams{
		EventID: id, Title: req.Title, Body: req.Body, Severity: req.Severity,
		PublishedAt: publishedAt, CreatedBy: pgtype.Int8{Int64: su.UserID, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	view := bulletinViewFromRow(row)
	h.auditEvent(r, &su.UserID, id, "bulletin.created", map[string]any{"bulletin_id": row.ID, "published": req.Published})
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusCreated, map[string]any{"bulletin": view})
}

func (h *Handlers) loadBulletin(w http.ResponseWriter, r *http.Request, eventID int64) (db.Bulletin, bool) {
	bulletinID, err := strconv.ParseInt(chi.URLParam(r, "bulletinID"), 10, 64)
	if err != nil || bulletinID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_bulletin_id", "公告 ID 不合法")
		return db.Bulletin{}, false
	}
	row, err := h.q.GetBulletin(r.Context(), bulletinID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.EventID != eventID) {
		writeError(w, http.StatusNotFound, "bulletin_not_found", "公告不存在")
		return db.Bulletin{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return db.Bulletin{}, false
	}
	return row, true
}

func (h *Handlers) updateBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	var req struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
	}
	if !decodeStrictJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Body = strings.TrimSpace(req.Body)
	if req.Title == "" || req.Body == "" {
		writeError(w, http.StatusBadRequest, "invalid_bulletin", "标题和内容不能为空")
		return
	}
	if !validSeverity(req.Severity) {
		writeError(w, http.StatusBadRequest, "invalid_severity", "公告级别不合法")
		return
	}
	if err := h.q.UpdateBulletin(r.Context(), db.UpdateBulletinParams{
		ID: row.ID, Title: req.Title, Body: req.Body, Severity: req.Severity,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "bulletin.updated", map[string]any{"bulletin_id": row.ID})
	row.Title, row.Body, row.Severity = req.Title, req.Body, req.Severity
	view := bulletinViewFromRow(row)
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusOK, map[string]any{"bulletin": view})
}

func (h *Handlers) publishBulletinHandler(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	su, _ := sessionFrom(r.Context())
	if !row.PublishedAt.Valid {
		rows, err := h.q.PublishBulletin(r.Context(), row.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		if rows == 0 {
			// 并发发布已经落库，重读后按当前状态返回。
			if latest, err := h.q.GetBulletin(r.Context(), row.ID); err == nil {
				row = latest
			}
		} else {
			row.PublishedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		h.auditEvent(r, &su.UserID, id, "bulletin.published", map[string]any{"bulletin_id": row.ID})
	}
	view := bulletinViewFromRow(row)
	h.publishBulletin(id, view)
	writeJSON(w, http.StatusOK, map[string]any{"bulletin": view})
}

func (h *Handlers) deleteBulletin(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin) {
		return
	}
	row, ok := h.loadBulletin(w, r, id)
	if !ok {
		return
	}
	if err := h.q.DeleteBulletin(r.Context(), row.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, id, "bulletin.deleted", map[string]any{"bulletin_id": row.ID})
	if h.hub != nil {
		h.hub.Publish(id, "bulletins", realtime.Bulletins{DeletedID: row.ID})
	}
	w.WriteHeader(http.StatusNoContent)
}
