package httpapi

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestExportScoresCSV(t *testing.T) {
	env := newScoresEnv(t)
	rec := env.get("/api/admin/events/"+itoa(env.eventID)+"/export/scores.csv", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content-type = %q", ct)
	}
	body := strings.TrimPrefix(rec.Body.String(), "\ufeff")
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	if len(rows) != 2 { // header + Blue
		t.Fatalf("rows = %d: %v", len(rows), rows)
	}
	if rows[0][0] != "rank" || rows[1][2] != "Blue" {
		t.Fatalf("csv = %v", rows)
	}
	var action string
	if err := env.pool.QueryRow(context.Background(),
		`SELECT action FROM audit_logs WHERE event_id=$1 AND action='event.exported'`, env.eventID).Scan(&action); err != nil {
		t.Fatalf("export audit: %v", err)
	}
}

func TestExportSubmissionsAndAuditDoNotLeakFlags(t *testing.T) {
	env := newPlayerEnv(t)
	// red 提交 blue 的 flag，产生一条有效提交。
	rec := postJSONCSRF(t, env.h, "/api/submissions", env.redTok, env.redCSRF, map[string]any{"flag": env.blueFlag})
	if rec.Code != http.StatusCreated {
		t.Fatalf("submit = %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/submissions.csv", env.blueTok)
	// blue 是普通队员，导出必须 403。
	if rec.Code != http.StatusForbidden {
		t.Fatalf("player export = %d, want 403", rec.Code)
	}
	adminTok, _, _ := newTestUserSession(t, env.pool, env.q, "adminx", "platform_admin")
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/submissions.csv", adminTok)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin export = %d: %s", rec.Code, rec.Body.String())
	}
	if containsFold(rec.Body.String(), "flag{") || containsFold(rec.Body.String(), "flag_hash") {
		t.Fatalf("submissions export leaked flags: %s", rec.Body.String())
	}
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/audit.csv", adminTok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event.exported") {
		t.Fatalf("audit export = %d: %s", rec.Code, rec.Body.String())
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
