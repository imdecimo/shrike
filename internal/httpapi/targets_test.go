package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
	"github.com/decimo/shrike/internal/target"
)

type targetJSON struct {
	ID            int64             `json:"id"`
	EventID       int64             `json:"event_id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Image         string            `json:"image"`
	InternalPort  int               `json:"internal_port"`
	Env           map[string]string `json:"env"`
	FlagDelivery  string            `json:"flag_delivery"`
	FlagFilePath  string            `json:"flag_file_path"`
	CheckerType   string            `json:"checker_type"`
	CheckerPath   string            `json:"checker_path"`
	CheckerConfig json.RawMessage   `json:"checker_config"`
	CPULimit      float64           `json:"cpu_limit"`
	MemoryMB      int               `json:"memory_mb"`
	PIDsLimit     int               `json:"pids_limit"`
	AttackPoints  int               `json:"attack_points"`
	DefensePoints *int              `json:"defense_points"`
	Enabled       bool              `json:"enabled"`
	OrderIndex    int               `json:"order_index"`
	SSHEnabled    bool              `json:"ssh_enabled"`
	SSHPort       *int              `json:"ssh_port"`
	SSHUser       string            `json:"ssh_user"`
}

func writeTargetChecker(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatalf("write checker %s: %v", name, err)
	}
	return path
}

func toPreflightErrors(errs []target.FieldError) []preflight.FieldError {
	out := make([]preflight.FieldError, 0, len(errs))
	for _, e := range errs {
		out = append(out, preflight.FieldError{Field: e.Field, Message: e.Message})
	}
	return out
}

// newTargetTestServer wires the real target validator into both the API and
// preflight so tests exercise the same rules the server runs.
func newTargetTestServer(t *testing.T) (*pgxpool.Pool, *db.Queries, http.Handler, string) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	checkerDir := t.TempDir()
	writeTargetChecker(t, checkerDir, "check.sh", 0o755)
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
	return pool, q, h, checkerDir
}

func targetsPath(eventID int64) string {
	return eventPath(eventID) + "/targets"
}

func targetPath(eventID, targetID int64) string {
	return targetsPath(eventID) + "/" + strconv.FormatInt(targetID, 10)
}

func scriptTargetBody(name string) map[string]any {
	return map[string]any{
		"name":           name,
		"description":    "web front end",
		"image":          "nginx:1.27",
		"internal_port":  8080,
		"env":            map[string]string{"FLAG_PATH": "/flag"},
		"flag_delivery":  "file",
		"flag_file_path": "/flag",
		"checker_type":   "script",
		"checker_path":   "check.sh",
		"cpu_limit":      1.5,
		"memory_mb":      256,
		"pids_limit":     128,
		"attack_points":  60,
		"defense_points": 10,
		"enabled":        true,
		"order_index":    2,
	}
}

func mustCreateTarget(t *testing.T, h http.Handler, eventID int64, token, csrf string, body map[string]any) targetJSON {
	t.Helper()
	rec := doSessionRequest(t, h, http.MethodPost, targetsPath(eventID), body, token, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out targetJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode target: %v body = %s", err, rec.Body.String())
	}
	return out
}

func decodeTargetList(t *testing.T, h http.Handler, eventID int64, token string) []targetJSON {
	t.Helper()
	rec := doSessionRequest(t, h, http.MethodGet, targetsPath(eventID), nil, token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list targets status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Targets []targetJSON `json:"targets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode target list: %v body = %s", err, rec.Body.String())
	}
	return out.Targets
}

func TestTargetCRUD(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Targets"})

	web := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, scriptTargetBody("web"))
	if web.ID == 0 || web.EventID != ev.ID {
		t.Fatalf("created target = %+v", web)
	}
	if web.CPULimit != 1.5 {
		t.Fatalf("cpu_limit = %v, want 1.5", web.CPULimit)
	}
	if web.DefensePoints == nil || *web.DefensePoints != 10 {
		t.Fatalf("defense_points = %v, want 10", web.DefensePoints)
	}
	if web.Env["FLAG_PATH"] != "/flag" {
		t.Fatalf("env = %+v, want FLAG_PATH=/flag", web.Env)
	}
	if web.CheckerPath != "check.sh" || web.FlagFilePath != "/flag" {
		t.Fatalf("paths = %q/%q", web.CheckerPath, web.FlagFilePath)
	}
	if string(web.CheckerConfig) != "{}" {
		t.Fatalf("checker_config = %s, want {}", web.CheckerConfig)
	}

	dbBody := scriptTargetBody("db")
	dbBody["order_index"] = 1
	dbBody["enabled"] = false
	delete(dbBody, "defense_points")
	disabled := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, dbBody)
	if disabled.Enabled {
		t.Fatal("second target must be stored disabled")
	}
	if disabled.DefensePoints != nil {
		t.Fatalf("defense_points = %v, want nil (inherit)", disabled.DefensePoints)
	}

	list := decodeTargetList(t, h, ev.ID, rootToken)
	if len(list) != 2 || list[0].Name != "db" || list[1].Name != "web" {
		t.Fatalf("list = %+v, want db then web by order_index", list)
	}
	if list[0].Enabled {
		t.Fatal("disabled target must stay visible in the list")
	}

	rec := doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, web.ID), map[string]any{
		"name": "web2", "enabled": false, "cpu_limit": 2, "defense_points": nil,
	}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("update target status = %d body = %s", rec.Code, rec.Body.String())
	}
	var updated targetJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if updated.Name != "web2" || updated.Enabled || updated.CPULimit != 2 {
		t.Fatalf("updated target = %+v", updated)
	}
	if updated.DefensePoints != nil {
		t.Fatalf("defense_points = %v, want nil after clearing", updated.DefensePoints)
	}
	stored, err := q.GetTarget(context.Background(), web.ID)
	if err != nil {
		t.Fatalf("GetTarget: %v", err)
	}
	if stored.DefensePoints.Valid {
		t.Fatalf("stored defense_points = %+v, want NULL", stored.DefensePoints)
	}
	if cpu, err := stored.CpuLimit.Float64Value(); err != nil || !cpu.Valid || cpu.Float64 != 2 {
		t.Fatalf("stored cpu_limit = %+v err=%v, want 2", cpu, err)
	}

	rec = doSessionRequest(t, h, http.MethodDelete, targetPath(ev.ID, disabled.ID), nil, rootToken, rootCSRF)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete target status = %d body = %s", rec.Code, rec.Body.String())
	}
	if list = decodeTargetList(t, h, ev.ID, rootToken); len(list) != 1 || list[0].ID != web.ID {
		t.Fatalf("list after delete = %+v", list)
	}
	if rec = doSessionRequest(t, h, http.MethodDelete, targetPath(ev.ID, disabled.ID), nil, rootToken, rootCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing target status = %d, want 404", rec.Code)
	}

	rows, err := pool.Query(context.Background(),
		`SELECT action FROM audit_logs WHERE event_id=$1 AND action LIKE 'target.%' ORDER BY id`, ev.ID)
	if err != nil {
		t.Fatalf("query audit logs: %v", err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatalf("scan audit action: %v", err)
		}
		actions = append(actions, action)
	}
	want := []string{"target.created", "target.created", "target.updated", "target.deleted"}
	if len(actions) != len(want) {
		t.Fatalf("audit actions = %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("audit actions = %v, want %v", actions, want)
		}
	}
}

func TestTargetCreateValidation(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Validation"})

	builtin := map[string]any{"url": "http://no-placeholder/", "method": "GET", "expected_status": []int{200}, "timeout_ms": 1000}
	tests := []struct {
		name  string
		mut   func(map[string]any)
		field string
	}{
		{"port zero", func(b map[string]any) { b["internal_port"] = 0 }, "internal_port"},
		{"port too high", func(b map[string]any) { b["internal_port"] = 70000 }, "internal_port"},
		{"cpu too high", func(b map[string]any) { b["cpu_limit"] = 9 }, "cpu_limit"},
		{"cpu too low", func(b map[string]any) { b["cpu_limit"] = 0 }, "cpu_limit"},
		{"memory too low", func(b map[string]any) { b["memory_mb"] = 8 }, "memory_mb"},
		{"pids too low", func(b map[string]any) { b["pids_limit"] = 4 }, "pids_limit"},
		{"missing flag path", func(b map[string]any) { delete(b, "flag_file_path") }, "flag_file_path"},
		{"relative flag path", func(b map[string]any) { b["flag_file_path"] = "flag" }, "flag_file_path"},
		{"checker traversal", func(b map[string]any) { b["checker_path"] = "../evil.sh" }, "checker_path"},
		{"checker outside", func(b map[string]any) { b["checker_path"] = "/etc/passwd" }, "checker_path"},
		{"checker missing", func(b map[string]any) { b["checker_path"] = "nope.sh" }, "checker_path"},
		{"checker delivery builtin", func(b map[string]any) {
			b["flag_delivery"] = "checker"
			b["checker_type"] = "builtin_http"
			b["checker_config"] = builtin
		}, "checker_type"},
		{"bad builtin config", func(b map[string]any) {
			b["flag_delivery"] = "none"
			delete(b, "flag_file_path")
			b["checker_type"] = "builtin_http"
			b["checker_config"] = builtin
		}, "checker_config"},
		{"bad env key", func(b map[string]any) { b["env"] = map[string]string{"9BAD": "x"} }, "env"},
		{"defense too high", func(b map[string]any) { b["defense_points"] = 1001 }, "defense_points"},
		{"negative order", func(b map[string]any) { b["order_index"] = -1 }, "order_index"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := scriptTargetBody("bad-" + tc.name)
			tc.mut(body)
			rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), body, rootToken, rootCSRF)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
			}
			if code := errorCode(t, rec); code != "invalid_target" {
				t.Fatalf("code = %q, want invalid_target", code)
			}
			var out struct {
				Fields []target.FieldError `json:"fields"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode fields: %v body = %s", err, rec.Body.String())
			}
			found := false
			for _, f := range out.Fields {
				if f.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("fields = %+v, want %s", out.Fields, tc.field)
			}
		})
	}

	var count int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM targets WHERE event_id=$1`, ev.ID).Scan(&count); err != nil {
		t.Fatalf("count targets: %v", err)
	}
	if count != 0 {
		t.Fatalf("targets inserted despite validation errors: %d", count)
	}
}

func TestTargetSSHConfig(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "SSH"})

	plain := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, scriptTargetBody("plain"))
	if plain.SSHEnabled || plain.SSHPort != nil || plain.SSHUser != "root" {
		t.Fatalf("plain target ssh = %+v", plain)
	}

	body := scriptTargetBody("ssh-default")
	body["ssh_enabled"] = true
	created := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, body)
	if !created.SSHEnabled || created.SSHPort == nil || *created.SSHPort != 22 || created.SSHUser != "root" {
		t.Fatalf("default ssh config = %+v", created)
	}
	row, err := q.GetTarget(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetTarget: %v", err)
	}
	if !row.SshPort.Valid || row.SshPort.Int32 != 22 {
		t.Fatalf("stored ssh_port = %+v, want 22", row.SshPort)
	}

	custom := scriptTargetBody("ssh-custom")
	custom["ssh_enabled"] = true
	custom["ssh_port"] = 2222
	custom["ssh_user"] = "player"
	created = mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, custom)
	if !created.SSHEnabled || created.SSHPort == nil || *created.SSHPort != 2222 || created.SSHUser != "player" {
		t.Fatalf("custom ssh config = %+v", created)
	}

	badPort := scriptTargetBody("ssh-conflict")
	badPort["ssh_enabled"] = true
	badPort["ssh_port"] = 8080
	rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), badPort, rootToken, rootCSRF)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_target" {
		t.Fatalf("ssh port conflict status = %d body = %s", rec.Code, rec.Body.String())
	}
	var fields struct {
		Fields []target.FieldError `json:"fields"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatalf("decode fields: %v body = %s", err, rec.Body.String())
	}
	if !hasTargetField(fields.Fields, "ssh_port") {
		t.Fatalf("fields = %+v, want ssh_port", fields.Fields)
	}

	badUser := scriptTargetBody("ssh-bad-user")
	badUser["ssh_enabled"] = true
	badUser["ssh_port"] = 22
	badUser["ssh_user"] = "bad user"
	rec = doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), badUser, rootToken, rootCSRF)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_target" {
		t.Fatalf("ssh user status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatalf("decode fields: %v body = %s", err, rec.Body.String())
	}
	if !hasTargetField(fields.Fields, "ssh_user") {
		t.Fatalf("fields = %+v, want ssh_user", fields.Fields)
	}

	rec = doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, plain.ID), map[string]any{
		"ssh_enabled": true,
	}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable ssh status = %d body = %s", rec.Code, rec.Body.String())
	}
	var updated targetJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if !updated.SSHEnabled || updated.SSHPort == nil || *updated.SSHPort != 22 || updated.Name != "plain" {
		t.Fatalf("enable ssh target = %+v", updated)
	}

	rec = doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, plain.ID), map[string]any{
		"ssh_enabled": true, "ssh_port": 2022, "ssh_user": "deploy",
	}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("configure ssh status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if updated.SSHUser != "deploy" || updated.SSHPort == nil || *updated.SSHPort != 2022 {
		t.Fatalf("configured ssh target = %+v", updated)
	}

	rec = doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, plain.ID), map[string]any{
		"name": "plain-renamed",
	}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename target status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if updated.Name != "plain-renamed" || !updated.SSHEnabled || updated.SSHPort == nil ||
		*updated.SSHPort != 2022 || updated.SSHUser != "deploy" {
		t.Fatalf("unrelated patch lost ssh config = %+v", updated)
	}

	rec = doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, plain.ID), map[string]any{
		"ssh_enabled": false,
	}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable ssh status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated target: %v", err)
	}
	if updated.SSHEnabled || updated.SSHPort != nil || updated.SSHUser != "deploy" {
		t.Fatalf("disabled ssh target = %+v", updated)
	}
	row, err = q.GetTarget(context.Background(), plain.ID)
	if err != nil {
		t.Fatalf("GetTarget: %v", err)
	}
	if row.SshPort.Valid {
		t.Fatalf("stored ssh_port = %+v, want NULL after disable", row.SshPort)
	}
}

func hasTargetField(fields []target.FieldError, name string) bool {
	for _, f := range fields {
		if f.Field == name {
			return true
		}
	}
	return false
}

func TestTargetAccessControlAndDraftLock(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	adminToken, adminCSRF, adminID := newTestUserSession(t, pool, q, "alice", "user")
	refToken, refCSRF, _ := newTestUserSession(t, pool, q, "bob", "user")
	outsiderToken, outsiderCSRF, _ := newTestUserSession(t, pool, q, "carol", "user")

	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Locked"})
	postJSONCSRF(t, h, eventStaffPath(ev.ID), rootToken, rootCSRF, map[string]string{"username": "alice", "role": "admin"})
	postJSONCSRF(t, h, eventStaffPath(ev.ID), rootToken, rootCSRF, map[string]string{"username": "bob", "role": "referee"})
	if _, err := q.GetEventStaffRole(context.Background(), db.GetEventStaffRoleParams{EventID: ev.ID, UserID: adminID}); err != nil {
		t.Fatalf("event admin staff row: %v", err)
	}

	// Outsiders cannot read or write; referees read but do not write.
	if rec := doSessionRequest(t, h, http.MethodGet, targetsPath(ev.ID), nil, outsiderToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), scriptTargetBody("x"), outsiderToken, outsiderCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider create status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, targetsPath(ev.ID), nil, refToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("referee list status = %d, want 200", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), scriptTargetBody("x"), refToken, refCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("referee create status = %d, want 403", rec.Code)
	}

	// Event admins manage targets of their own event.
	web := mustCreateTarget(t, h, ev.ID, adminToken, adminCSRF, scriptTargetBody("web"))

	// Duplicate names inside one event are rejected.
	if rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), scriptTargetBody("web"), adminToken, adminCSRF); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409, body = %s", rec.Code, rec.Body.String())
	} else if code := errorCode(t, rec); code != "target_name_taken" {
		t.Fatalf("duplicate name code = %q", code)
	}

	// The same name in another event is fine, but the target is not addressable
	// through that event.
	other := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Other"})
	mustCreateTarget(t, h, other.ID, rootToken, rootCSRF, scriptTargetBody("web"))
	rec := doSessionRequest(t, h, http.MethodPatch, targetPath(other.ID, web.ID), map[string]any{"name": "stolen"}, rootToken, rootCSRF)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-event update status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "target_not_found" {
		t.Fatalf("cross-event code = %q", code)
	}
	if rec := doSessionRequest(t, h, http.MethodDelete, targetPath(other.ID, web.ID), nil, rootToken, rootCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-event delete status = %d, want 404", rec.Code)
	}

	// Unknown event.
	if rec := doSessionRequest(t, h, http.MethodPost, targetsPath(999999), scriptTargetBody("ghost"), rootToken, rootCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("missing event status = %d body = %s, want 404", rec.Code, rec.Body.String())
	}

	// Once the event leaves draft, all target writes are locked.
	if _, err := pool.Exec(context.Background(), `UPDATE events SET status='registration' WHERE id=$1`, ev.ID); err != nil {
		t.Fatalf("move event out of draft: %v", err)
	}
	if rec := doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), scriptTargetBody("late"), adminToken, adminCSRF); rec.Code != http.StatusConflict {
		t.Fatalf("create after draft status = %d body = %s, want 409", rec.Code, rec.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, web.ID), map[string]any{"name": "late"}, adminToken, adminCSRF)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "event_not_editable" {
		t.Fatalf("update after draft status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodDelete, targetPath(ev.ID, web.ID), nil, adminToken, adminCSRF); rec.Code != http.StatusConflict {
		t.Fatalf("delete after draft status = %d, want 409", rec.Code)
	}
}

func insertBadBuiltinTarget(t *testing.T, pool *pgxpool.Pool, eventID int64, name string, enabled bool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, flag_delivery, checker_type, checker_config, enabled)
		 VALUES ($1, $2, 'app:latest', 80, 'none', 'builtin_http', $3, $4)`,
		eventID, name,
		`{"url":"http://missing-placeholders/","method":"GET","expected_status":[200],"timeout_ms":1000}`,
		enabled); err != nil {
		t.Fatalf("insert bad target: %v", err)
	}
}

func findPreflightCheck(t *testing.T, checks []preflight.Check, name string) preflight.Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, checks)
	return preflight.Check{}
}

func TestPreflightUsesRealTargetValidation(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Preflight"})

	mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, scriptTargetBody("web"))
	insertBadBuiltinTarget(t, pool, ev.ID, "bad", true)
	insertBadBuiltinTarget(t, pool, ev.ID, "off", false)

	rec := doSessionRequest(t, h, http.MethodPost, eventPath(ev.ID)+"/preflight", nil, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report preflightReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if report.OK {
		t.Fatalf("preflight must fail without an approved team: %+v", report.Checks)
	}
	if got := findPreflightCheck(t, report.Checks, "targets"); !got.OK {
		t.Fatalf("targets check = %+v, want ok with one enabled target", got)
	}
	if got := findPreflightCheck(t, report.Checks, "target:web"); !got.OK {
		t.Fatalf("target:web check = %+v, want ok", got)
	}
	if got := findPreflightCheck(t, report.Checks, "target:bad"); got.OK {
		t.Fatalf("target:bad check = %+v, want failure from real validator", got)
	}
	for _, c := range report.Checks {
		if c.Name == "target:off" {
			t.Fatalf("disabled target must not be validated, got %+v", report.Checks)
		}
	}
}

func TestPreflightFailsWithoutEnabledTargets(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "NoEnabled"})

	body := scriptTargetBody("off")
	body["enabled"] = false
	mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, body)

	rec := doSessionRequest(t, h, http.MethodPost, eventPath(ev.ID)+"/preflight", nil, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report preflightReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if got := findPreflightCheck(t, report.Checks, "targets"); got.OK {
		t.Fatalf("targets check = %+v, want failure with zero enabled targets", got)
	}
	for _, c := range report.Checks {
		if c.Name == "target:off" {
			t.Fatalf("disabled target must not be validated, got %+v", report.Checks)
		}
	}
}

func TestTargetCreateBuiltinHTTP(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Builtin"})

	config := map[string]any{
		"url": "http://{host}:{port}/healthz", "method": "GET",
		"expected_status": []int{200, 204}, "timeout_ms": 1500,
	}
	body := map[string]any{
		"name": "api", "image": "app:latest", "internal_port": 80,
		"flag_delivery": "none", "checker_type": "builtin_http", "checker_config": config,
	}
	created := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, body)
	if created.FlagDelivery != "none" || created.CheckerType != "builtin_http" {
		t.Fatalf("created target = %+v", created)
	}
	if created.CheckerPath != "" {
		t.Fatalf("checker_path = %q, want empty", created.CheckerPath)
	}
	if created.CPULimit != 1 || created.MemoryMB != 512 || created.PIDsLimit != 256 || created.AttackPoints != 50 {
		t.Fatalf("defaults = cpu %v mem %d pids %d points %d", created.CPULimit, created.MemoryMB, created.PIDsLimit, created.AttackPoints)
	}
	var stored map[string]any
	if err := json.Unmarshal(created.CheckerConfig, &stored); err != nil {
		t.Fatalf("decode checker_config: %v raw = %s", err, created.CheckerConfig)
	}
	if stored["url"] != config["url"] || stored["timeout_ms"].(float64) != 1500 {
		t.Fatalf("checker_config = %+v", stored)
	}
}

func TestTargetUpdateValidationDoesNotMutateRow(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Atomic"})
	web := mustCreateTarget(t, h, ev.ID, rootToken, rootCSRF, scriptTargetBody("web"))

	before, err := q.GetTarget(context.Background(), web.ID)
	if err != nil {
		t.Fatalf("GetTarget before: %v", err)
	}
	tests := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{
			name:  "memory too low",
			body:  map[string]any{"name": "renamed", "memory_mb": 8},
			field: "memory_mb",
		},
		{
			name:  "order index overflow",
			body:  map[string]any{"order_index": math.MaxInt32 + 1},
			field: "order_index",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := doSessionRequest(t, h, http.MethodPatch, targetPath(ev.ID, web.ID), tc.body, rootToken, rootCSRF)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s, want 400", rec.Code, rec.Body.String())
			}
			if code := errorCode(t, rec); code != "invalid_target" {
				t.Fatalf("code = %q, want invalid_target", code)
			}
			var out struct {
				Fields []target.FieldError `json:"fields"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode fields: %v body = %s", err, rec.Body.String())
			}
			found := false
			for _, f := range out.Fields {
				if f.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("fields = %+v, want %s", out.Fields, tc.field)
			}

			after, err := q.GetTarget(context.Background(), web.ID)
			if err != nil {
				t.Fatalf("GetTarget after: %v", err)
			}
			if after.Name != before.Name || after.MemoryMb != before.MemoryMb || after.OrderIndex != before.OrderIndex {
				t.Fatalf("row mutated by rejected update: before=%+v after=%+v", before, after)
			}
			if after.OrderIndex < 0 {
				t.Fatalf("stored order_index = %d, must stay non-negative", after.OrderIndex)
			}
		})
	}
}

// waitForLockWaiter blocks until some connection of this database is waiting on
// a lock, which is how the test observes that a handler reached its event row
// lock instead of racing past it.
func waitForLockWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var waiters int
		if err := pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND datname=current_database()`).Scan(&waiters); err != nil {
			t.Fatalf("count lock waiters: %v", err)
		}
		if waiters > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the target create to block on the event lock")
}

func TestTargetCreateDoesNotCommitAfterReady(t *testing.T) {
	pool, q, h, _ := newTargetTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Race Target"})

	// Hold the event row the way a transition does, then let a target create run
	// into its own share lock and block.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin blocker: %v", err)
	}
	defer func() { _ = blocker.Rollback(ctx) }()
	var lockedID int64
	if err := blocker.QueryRow(ctx, `SELECT id FROM events WHERE id=$1 FOR UPDATE`, ev.ID).Scan(&lockedID); err != nil {
		t.Fatalf("lock event: %v", err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- doSessionRequest(t, h, http.MethodPost, targetsPath(ev.ID), scriptTargetBody("late"), rootToken, rootCSRF)
	}()
	waitForLockWaiter(t, pool)

	// The transition commits ready while the create waits; the create must then
	// observe the new status instead of inserting into a ready event.
	if _, err := blocker.Exec(ctx, `UPDATE events SET status='ready' WHERE id=$1`, ev.ID); err != nil {
		t.Fatalf("set ready: %v", err)
	}
	if err := blocker.Commit(ctx); err != nil {
		t.Fatalf("commit blocker: %v", err)
	}

	rec := <-done
	if rec.Code != http.StatusConflict {
		t.Fatalf("blocked create status = %d body = %s, want 409", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "event_not_editable" {
		t.Fatalf("blocked create code = %q, want event_not_editable", code)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM targets WHERE event_id=$1`, ev.ID).Scan(&count); err != nil {
		t.Fatalf("count targets: %v", err)
	}
	if count != 0 {
		t.Fatalf("targets after blocked create = %d, want 0", count)
	}
}
