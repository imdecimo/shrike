package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/decimo/shrike/internal/event"
	"github.com/decimo/shrike/internal/store/db"
)

// lockEventForUpdate locks the event row for the rest of the transaction and
// returns its current status. Transitions hold this lock so two lifecycle
// changes serialize instead of racing on a stale status.
func lockEventForUpdate(ctx context.Context, tx pgx.Tx, eventID int64) (string, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM events WHERE id=$1 FOR UPDATE`, eventID).Scan(&status)
	return status, err
}

// lockEventRowForUpdate locks the event row and returns its full row so the
// transition handler can read rules before enqueueing lifecycle jobs.
func lockEventRowForUpdate(ctx context.Context, tx pgx.Tx, eventID int64) (db.Event, error) {
	var id int64
	if err := tx.QueryRow(ctx, `SELECT id FROM events WHERE id=$1 FOR UPDATE`, eventID).Scan(&id); err != nil {
		return db.Event{}, err
	}
	return db.New(tx).GetEvent(ctx, eventID)
}

// lockEventForShare locks the event row for the rest of the transaction in
// share mode and returns its current status. Draft/registration-only writers
// hold this lock so a concurrent transition either waits for the write to
// commit or makes the writer observe the new status and abort.
func lockEventForShare(ctx context.Context, tx pgx.Tx, eventID int64) (string, error) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM events WHERE id=$1 FOR SHARE`, eventID).Scan(&status)
	return status, err
}

// writeEventLockError maps a failed event row lock to a response.
func (h *Handlers) writeEventLockError(w http.ResponseWriter, eventID int64, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "event_not_found", "赛事不存在")
		return
	}
	h.log.Error("lock event failed", "event_id", eventID, "error", err)
	writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
}

// lockDraftEventTx acquires the draft-only guard inside a write transaction on
// the event row. It writes the 409/404/500 itself and reports whether the write
// may proceed.
func (h *Handlers) lockDraftEventTx(w http.ResponseWriter, r *http.Request, tx pgx.Tx, eventID int64) bool {
	status, err := lockEventForShare(r.Context(), tx, eventID)
	if err != nil {
		h.writeEventLockError(w, eventID, err)
		return false
	}
	if !event.CanEdit(event.Status(status)) {
		writeError(w, http.StatusConflict, "event_not_editable", "仅草稿状态的赛事可修改")
		return false
	}
	return true
}

// lockRegistrationEventTx acquires the registration-phase guard inside a write
// transaction on the event row.
func (h *Handlers) lockRegistrationEventTx(w http.ResponseWriter, r *http.Request, tx pgx.Tx, eventID int64) bool {
	status, err := lockEventForShare(r.Context(), tx, eventID)
	if err != nil {
		h.writeEventLockError(w, eventID, err)
		return false
	}
	if status != string(event.StatusRegistration) {
		writeError(w, http.StatusConflict, "registration_not_open", "赛事当前不在报名阶段")
		return false
	}
	return true
}
