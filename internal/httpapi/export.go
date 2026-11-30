package httpapi

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/decimo/shrike/internal/store/db"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func writeCSV(w http.ResponseWriter, filename string, header []string, rows [][]string) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	writer := csv.NewWriter(&buf)
	_ = writer.Write(header)
	_ = writer.WriteAll(rows)
	writer.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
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
	rows, err := h.q.ListSubmissionsForExport(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([][]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, []string{
			strconv.FormatInt(row.ID, 10), strconv.Itoa(int(row.RoundSeq)),
			row.SubmitterTeamName, row.VictimTeamName, row.TargetName,
			strconv.Itoa(int(row.Points)), row.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	h.exportAudit(r, id, "submissions", len(out))
	writeCSV(w, fmt.Sprintf("submissions-%d.csv", id),
		[]string{"id", "round_seq", "submitter_team", "victim_team", "target", "points", "created_at"}, out)
}

func (h *Handlers) exportAuditCSV(w http.ResponseWriter, r *http.Request) {
	id, ok := eventIDParam(w, r)
	if !ok {
		return
	}
	if !h.requireEventRole(w, r, id, eventRolePlatformRoot, eventRoleAdmin, eventRoleReferee) {
		return
	}
	rows, err := h.q.ListEventAuditLogs(r.Context(), db.ListEventAuditLogsParams{
		EventID: id, Action: "", BeforeID: 0, RowLimit: 10000,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	out := make([][]string, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		out = append(out, []string{
			strconv.FormatInt(row.ID, 10), row.CreatedAt.Time.UTC().Format(time.RFC3339),
			row.ActorUsername, row.Action, row.TargetType, row.TargetID,
			row.Ip, string(row.Detail),
		})
	}
	h.exportAudit(r, id, "audit", len(out))
	writeCSV(w, fmt.Sprintf("audit-%d.csv", id),
		[]string{"id", "created_at", "actor", "action", "target_type", "target_id", "ip", "detail"}, out)
}

func (h *Handlers) exportAudit(r *http.Request, eventID int64, kind string, rows int) {
	su, _ := sessionFrom(r.Context())
	h.auditEvent(r, &su.UserID, eventID, "event.exported", map[string]any{"kind": kind, "rows": rows})
}
