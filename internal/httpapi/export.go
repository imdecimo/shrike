package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/decimo/shrike/internal/store/db"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// safeCell neutralises spreadsheet formula injection for participant-controlled
// text. Numbers (including negatives like -20) are left untouched so scoring
// columns stay numeric.
func safeCell(value string) string {
	if value == "" {
		return value
	}
	if _, err := strconv.ParseFloat(value, 64); err == nil {
		return value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}

func sanitizeCells(cells []string) []string {
	out := make([]string, len(cells))
	for i, cell := range cells {
		out[i] = safeCell(cell)
	}
	return out
}

func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	writer := csv.NewWriter(&buf)
	_ = writer.Write(sanitizeCells(header))
	for _, row := range rows {
		_ = writer.Write(sanitizeCells(row))
	}
	writer.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handlers) exportScores(w http.ResponseWriter, r *http.Request) {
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
	rows, err := h.q.ListLatestSnapshots(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Rank != rows[j].Rank {
			return rows[i].Rank < rows[j].Rank
		}
		return rows[i].TeamID < rows[j].TeamID
	})
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{
			strconv.Itoa(int(row.Rank)), strconv.FormatInt(row.TeamID, 10), row.TeamName,
			strconv.Itoa(int(row.AttackPoints)), strconv.Itoa(int(row.DefensePoints)),
			strconv.Itoa(int(row.AdjustmentPoints)), strconv.Itoa(int(row.RoundTotal)),
			strconv.Itoa(int(row.CumulativeTotal)), row.LastScoreAt.Time.UTC().Format(time.RFC3339),
		})
	}
	h.exportAudit(r, id, "scores", len(out))
	writeCSV(w, fmt.Sprintf("scores-%d.csv", id),
		[]string{"rank", "team_id", "team_name", "attack_points", "defense_points", "adjustment_points", "round_total", "cumulative_total", "last_score_at"},
		out)
}

func (h *Handlers) exportSubmissions(w http.ResponseWriter, r *http.Request) {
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
	rows, err := h.q.ListSubmissionsForExport(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// The row count is already known from the slice, so record the export
	// before streaming: a client that disconnects mid-download still exported.
	h.exportAudit(r, id, "submissions", len(rows))
	// Stream straight to the response: a big event can have far more
	// submissions than fit comfortably in a second buffered copy.
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("submissions-%d.csv", id)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(utf8BOM)
	writer := csv.NewWriter(w)
	_ = writer.Write(sanitizeCells(
		[]string{"id", "round_seq", "submitter_team", "victim_team", "target", "points", "created_at", "ip"}))
	for _, row := range rows {
		cells := []string{
			strconv.FormatInt(row.ID, 10), strconv.Itoa(int(row.RoundSeq)),
			row.SubmitterTeamName, row.VictimTeamName, row.TargetName,
			strconv.Itoa(int(row.Points)), row.CreatedAt.Time.UTC().Format(time.RFC3339),
			row.Ip,
		}
		if err := writer.Write(sanitizeCells(cells)); err != nil {
			h.log.Warn("csv export write failed", "kind", "submissions", "event_id", id, "error", err)
			break
		}
	}
	writer.Flush()
}

const auditExportPageSize = 1000

func auditExportCells(row db.ListEventAuditLogsAfterRow) []string {
	return []string{
		strconv.FormatInt(row.ID, 10), row.CreatedAt.Time.UTC().Format(time.RFC3339),
		row.ActorUsername, row.Action, row.TargetType, row.TargetID,
		row.Ip, string(row.Detail),
	}
}

func (h *Handlers) exportAuditCSV(w http.ResponseWriter, r *http.Request) {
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
	first, err := h.q.ListEventAuditLogsAfter(r.Context(), db.ListEventAuditLogsAfterParams{
		EventID: id, Action: "", AfterID: 0, RowLimit: auditExportPageSize,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("audit-%d.csv", id)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(utf8BOM)
	writer := csv.NewWriter(w)
	_ = writer.Write(sanitizeCells(
		[]string{"id", "created_at", "actor", "action", "target_type", "target_id", "ip", "detail"}))
	// Page forward by id so the whole event is exported without buffering it,
	// and without the old 10k-row silent cap. The limit is only a page size.
	written := 0
	page := first
	for {
		failed := false
		for _, row := range page {
			if err := writer.Write(sanitizeCells(auditExportCells(row))); err != nil {
				h.log.Warn("csv export write failed", "kind", "audit", "event_id", id, "error", err)
				failed = true
				break
			}
			written++
		}
		if failed || len(page) < auditExportPageSize {
			break
		}
		page, err = h.q.ListEventAuditLogsAfter(r.Context(), db.ListEventAuditLogsAfterParams{
			EventID: id, Action: "", AfterID: page[len(page)-1].ID, RowLimit: auditExportPageSize,
		})
		if err != nil {
			h.log.Warn("audit export page failed", "event_id", id, "error", err)
			break
		}
	}
	writer.Flush()
	// Record the export even if the client went away mid-stream.
	h.exportAudit(r.WithContext(context.WithoutCancel(r.Context())), id, "audit", written)
}

func (h *Handlers) exportAudit(r *http.Request, eventID int64, kind string, rows int) {
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "event.exported", map[string]any{"kind": kind, "rows": rows})
}
