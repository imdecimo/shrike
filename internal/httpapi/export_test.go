package httpapi

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func parseCSVBody(t *testing.T, body string) [][]string {
	t.Helper()
	if !strings.HasPrefix(body, "\xEF\xBB\xBF") {
		t.Fatalf("body does not start with UTF-8 BOM: %q", body)
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xEF\xBB\xBF"))).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v", err)
	}
	return rows
}

func TestExportScoresCSV(t *testing.T) {
	env := newScoresEnv(t)
	rec := env.get("/api/admin/events/"+itoa(env.eventID)+"/export/scores.csv", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("content-type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cache-control = %q", cc)
	}
	rows := parseCSVBody(t, rec.Body.String())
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

func TestExportScoresNeutralisesFormulas(t *testing.T) {
	env := newScoresEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx,
		`UPDATE teams SET name=$2 WHERE id=$1`, env.teamID, `=HYPERLINK("https://evil")`); err != nil {
		t.Fatalf("rename team: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE score_snapshots SET adjustment_points=-20 WHERE team_id=$1`, env.teamID); err != nil {
		t.Fatalf("negative adjustment: %v", err)
	}
	rec := env.get("/api/admin/events/"+itoa(env.eventID)+"/export/scores.csv", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	rows := parseCSVBody(t, rec.Body.String())
	if len(rows) != 2 {
		t.Fatalf("rows = %d: %v", len(rows), rows)
	}
	if want := `'=HYPERLINK("https://evil")`; rows[1][2] != want {
		t.Fatalf("team name cell = %q, want %q", rows[1][2], want)
	}
	if rows[1][5] != "-20" {
		t.Fatalf("adjustment cell = %q, want %q (numeric negatives must stay unescaped)", rows[1][5], "-20")
	}
	if _, err := env.pool.Exec(ctx,
		`UPDATE teams SET name=$2 WHERE id=$1`, env.teamID, ` =HYPERLINK("https://evil")`); err != nil {
		t.Fatalf("rename team with leading space: %v", err)
	}
	rec = env.get("/api/admin/events/"+itoa(env.eventID)+"/export/scores.csv", env.adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	rows = parseCSVBody(t, rec.Body.String())
	if want := `' =HYPERLINK("https://evil")`; rows[1][2] != want {
		t.Fatalf("leading-space team name cell = %q, want %q", rows[1][2], want)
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
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "submissions-"+itoa(env.eventID)+".csv") {
		t.Fatalf("content-disposition = %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cache-control = %q", cc)
	}
	body := rec.Body.String()
	if containsFold(body, "flag{") || containsFold(body, "flag_hash") {
		t.Fatalf("submissions export leaked flags: %s", body)
	}
	rows := parseCSVBody(t, body)
	if len(rows) < 2 {
		t.Fatalf("submissions rows = %d: %v", len(rows), rows)
	}
	if rows[1][2] != "Red" || rows[1][3] != "Blue" {
		t.Fatalf("submission row = %v, want submitter Red and victim Blue", rows[1])
	}
	var kind string
	var rowCount int
	if err := env.pool.QueryRow(context.Background(),
		`SELECT detail->>'kind', (detail->>'rows')::int FROM audit_logs
		 WHERE event_id=$1 AND action='event.exported' AND detail->>'kind'='submissions'
		 ORDER BY id DESC LIMIT 1`, env.eventID).Scan(&kind, &rowCount); err != nil {
		t.Fatalf("export audit: %v", err)
	}
	if kind != "submissions" || rowCount < 1 {
		t.Fatalf("export audit kind=%q rows=%d", kind, rowCount)
	}
	rec = env.get(t, "/api/admin/events/"+itoa(env.eventID)+"/export/audit.csv", adminTok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event.exported") {
		t.Fatalf("audit export = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExportUnknownEventNotFound(t *testing.T) {
	env := newScoresEnv(t)
	for _, kind := range []string{"scores.csv", "submissions.csv", "audit.csv"} {
		rec := env.get("/api/admin/events/999999/export/"+kind, env.adminToken)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s export of missing event = %d: %s", kind, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "event_not_found") {
			t.Fatalf("%s export error body = %s", kind, rec.Body.String())
		}
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
