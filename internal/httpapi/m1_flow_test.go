package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
	"github.com/decimo/shrike/internal/target"
)

// TestM1EventFlow walks the M1 acceptance path through the real router and a
// real database: create draft → configure target → import roster → preflight →
// ready. Nothing is stubbed except the public host and checker directory.
func TestM1EventFlow(t *testing.T) {
	ctx := context.Background()
	pool := storetest.NewDB(t)
	q := db.New(pool)

	checkerDir := t.TempDir()
	writeTargetChecker(t, checkerDir, "checker.sh", 0o755)

	h := New(Deps{
		Cfg:     config.Config{AppEnv: "development", PublicHost: "127.0.0.1", CheckerDir: checkerDir},
		Pool:    pool,
		Queries: q,
		Preflight: preflight.Runner{
			Queries:    q,
			CheckerDir: checkerDir,
			PublicHost: "127.0.0.1",
			ValidateTarget: func(row db.Target) []preflight.FieldError {
				return toPreflightErrors(target.ValidateDB(row, checkerDir))
			},
		},
	})
	token, csrf, adminID := newTestUserSession(t, pool, q, "root", "platform_admin")

	// 1. A platform admin creates a draft event with room for four members.
	created := createTestEvent(t, h, token, csrf, map[string]any{
		"name":              "M1 验收赛",
		"registration_mode": "closed",
		"rules":             map[string]any{"max_team_size": 4},
	})
	if created.Status != "draft" {
		t.Fatalf("created status = %q, want draft", created.Status)
	}
	rules := decodeRules(t, created.Rules)
	if rules["max_team_size"] != float64(4) {
		t.Fatalf("max_team_size = %v, want 4", rules["max_team_size"])
	}
	// A partial rules patch keeps the rest of the defaults.
	if rules["defense_points"] != float64(30) {
		t.Fatalf("defense_points = %v, want default 30", rules["defense_points"])
	}
	if rules["attack_mode"] != "fixed" {
		t.Fatalf("attack_mode = %v, want default fixed", rules["attack_mode"])
	}
	path := eventPath(created.ID)

	// A checker path escaping CHECKER_DIR must be rejected by the same router
	// the flow below uses; this is what the mutation check in the report
	// exercises.
	rec := postJSONCSRF(t, h, path+"/targets", token, csrf, map[string]any{
		"name": "escape", "image": "nginx:latest", "internal_port": 80,
		"flag_delivery": "file", "flag_file_path": "/flag",
		"checker_type": "script", "checker_path": "../outside.sh",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal target status = %d body = %s", rec.Code, rec.Body.String())
	}
	requireTargetFieldError(t, rec, "checker_path")

	// 2. Configure a script checker target that writes its flag to a file.
	rec = postJSONCSRF(t, h, path+"/targets", token, csrf, map[string]any{
		"name": "web", "image": "nginx:latest", "internal_port": 8080,
		"flag_delivery": "file", "flag_file_path": "/flag",
		"checker_type": "script", "checker_path": "checker.sh",
		"cpu_limit": 0.5, "memory_mb": 256, "pids_limit": 128, "attack_points": 50,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target status = %d body = %s", rec.Code, rec.Body.String())
	}
	var createdTarget targetJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &createdTarget); err != nil {
		t.Fatalf("decode target: %v body = %s", err, rec.Body.String())
	}
	if createdTarget.ID == 0 || createdTarget.EventID != created.ID {
		t.Fatalf("created target = %+v", createdTarget)
	}
	if createdTarget.CheckerType != "script" || createdTarget.CheckerPath != "checker.sh" ||
		createdTarget.FlagDelivery != "file" || createdTarget.FlagFilePath != "/flag" {
		t.Fatalf("created target config = %+v", createdTarget)
	}

	// 3. Import two teams / four accounts; the response is a one-time
	// credential sheet.
	const roster = importCSVHeader +
		"Blue Team,CS,alice,bob\n" +
		"Red Team,EE,carol,dave\n"
	rec = postCSV(t, h, path+"/teams/import", token, csrf, "text/csv", roster)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d body = %s", rec.Code, rec.Body.String())
	}
	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse credentials: %v body = %s", err, rec.Body.String())
	}
	if len(records) != 5 {
		t.Fatalf("credential rows = %d, want header + 4 users: %v", len(records), records)
	}
	if got := strings.Join(records[0], ","); got != "username,password,team" {
		t.Fatalf("credential header = %q", got)
	}
	usernames := map[string]bool{}
	teamsByUser := map[string]string{}
	for _, row := range records[1:] {
		if len(row) != 3 || row[0] == "" || row[1] == "" || row[2] == "" {
			t.Fatalf("credential row = %v, want username,password,team", row)
		}
		usernames[row[0]] = true
		teamsByUser[row[0]] = row[2]
	}
	for _, want := range []string{"alice", "bob", "carol", "dave"} {
		if !usernames[want] {
			t.Fatalf("credentials missing %q: %v", want, usernames)
		}
	}
	for user, team := range map[string]string{
		"alice": "Blue Team", "bob": "Blue Team",
		"carol": "Red Team", "dave": "Red Team",
	} {
		if got := teamsByUser[user]; got != team {
			t.Fatalf("credential team for %s = %q, want %q (teams = %v)", user, got, team, teamsByUser)
		}
	}
	if approved, err := q.CountApprovedTeamsByEvent(ctx, created.ID); err != nil {
		t.Fatalf("CountApprovedTeamsByEvent: %v", err)
	} else if approved != 2 {
		t.Fatalf("approved teams = %d, want 2", approved)
	}

	// 4. Preflight passes every check.
	rec = postJSONCSRF(t, h, path+"/preflight", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report preflightReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v body = %s", err, rec.Body.String())
	}
	if !report.OK {
		t.Fatalf("preflight not ok: %+v", report.Checks)
	}
	if len(report.Checks) == 0 {
		t.Fatalf("preflight report has no checks")
	}
	names := map[string]bool{}
	for _, check := range report.Checks {
		if !check.OK || check.Message == "" {
			t.Fatalf("preflight check not ok: %+v", check)
		}
		names[check.Name] = true
	}
	for _, want := range []string{"event", "public_host", "targets", "target:web", "teams"} {
		if !names[want] {
			t.Fatalf("preflight checks %v missing %q", names, want)
		}
	}

	// 5. draft → preflight → ready.
	for _, step := range []struct{ action, status string }{
		{"preflight", "preflight"},
		{"ready", "ready"},
	} {
		rec = postJSONCSRF(t, h, path+"/transition", token, csrf, map[string]string{"action": step.action})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s transition status = %d body = %s", step.action, rec.Code, rec.Body.String())
		}
		var moved eventJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &moved); err != nil {
			t.Fatalf("decode %s transition: %v body = %s", step.action, err, rec.Body.String())
		}
		if moved.Status != step.status {
			t.Fatalf("%s transition status = %q, want %q", step.action, moved.Status, step.status)
		}
	}

	// 6. A ready event no longer accepts target edits.
	rec = doSessionRequest(t, h, http.MethodPatch,
		path+"/targets/"+strconv.FormatInt(createdTarget.ID, 10), map[string]any{"name": "renamed"}, token, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("patch target on ready status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "event_not_editable" {
		t.Fatalf("error code = %q, want event_not_editable", code)
	}

	// 7. Every write above is audited against the event.
	rows, err := pool.Query(ctx,
		`SELECT action, event_id, actor_user_id FROM audit_logs WHERE event_id=$1 ORDER BY id`, created.ID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	actions := map[string]int{}
	for rows.Next() {
		var (
			action  string
			eventID *int64
			actor   *int64
		)
		if err := rows.Scan(&action, &eventID, &actor); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		// The WHERE clause already restricts rows to this event, so a scanned
		// event_id proves the audit association without a separate NULL check.
		if *eventID != created.ID {
			t.Fatalf("audit %s event_id = %d, want %d", action, *eventID, created.ID)
		}
		if actor == nil || *actor != adminID {
			t.Fatalf("audit %s actor = %v, want %d", action, actor, adminID)
		}
		actions[action]++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	for _, want := range []string{"event.created", "event.teams_imported", "event.status_changed"} {
		if actions[want] == 0 {
			t.Fatalf("audit actions = %v, want at least one %q", actions, want)
		}
	}
}

func requireTargetFieldError(t *testing.T, rec *httptest.ResponseRecorder, field string) {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Fields []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v body = %s", err, rec.Body.String())
	}
	if body.Error.Code != "invalid_target" {
		t.Fatalf("error code = %q, want invalid_target (body = %s)", body.Error.Code, rec.Body.String())
	}
	for _, f := range body.Fields {
		if f.Field == field && f.Message != "" {
			return
		}
	}
	t.Fatalf("fields = %+v, want %q (body = %s)", body.Fields, field, rec.Body.String())
}
