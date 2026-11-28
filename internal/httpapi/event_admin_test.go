package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func postJSONCSRF(t *testing.T, h http.Handler, path, token, csrf string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type eventJSON struct {
	ID                   int64           `json:"id"`
	Name                 string          `json:"name"`
	Description          string          `json:"description"`
	Status               string          `json:"status"`
	RegistrationMode     string          `json:"registration_mode"`
	StartAt              *string         `json:"start_at"`
	EndAt                *string         `json:"end_at"`
	RoundDurationSeconds int32           `json:"round_duration_seconds"`
	Rules                json.RawMessage `json:"rules"`
	FlagFormat           string          `json:"flag_format"`
	PublicScoreboard     bool            `json:"public_scoreboard"`
	ScreenToken          string          `json:"screen_token"`
	CreatedBy            *int64          `json:"created_by"`
}

type preflightReport struct {
	OK     bool              `json:"ok"`
	Checks []preflight.Check `json:"checks"`
}

func newEventTestServer(t *testing.T) (*pgxpool.Pool, *db.Queries, http.Handler) {
	t.Helper()
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{
		Cfg:     config.Config{AppEnv: "development", PublicHost: "127.0.0.1"},
		Pool:    pool,
		Queries: q,
		Preflight: preflight.Runner{
			Queries: q, PublicHost: "127.0.0.1",
			ValidateTarget: func(db.Target) []preflight.FieldError { return nil },
		},
	})
	return pool, q, h
}

func createTestEvent(t *testing.T, h http.Handler, token, csrf string, body map[string]any) eventJSON {
	t.Helper()
	rec := postJSONCSRF(t, h, "/api/admin/events", token, csrf, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create event status = %d body = %s", rec.Code, rec.Body.String())
	}
	var ev eventJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
		t.Fatalf("decode event: %v body = %s", err, rec.Body.String())
	}
	return ev
}

func eventPath(id int64) string {
	return "/api/admin/events/" + strconv.FormatInt(id, 10)
}

func insertTestTarget(t *testing.T, pool *pgxpool.Pool, eventID int64, name string, enabled bool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO targets (event_id, name, image, internal_port, enabled) VALUES ($1, $2, 'nginx:latest', 8080, $3)`,
		eventID, name, enabled); err != nil {
		t.Fatalf("insert target: %v", err)
	}
}

func insertTestTeam(t *testing.T, pool *pgxpool.Pool, eventID int64, name, inviteCode, status string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO teams (event_id, name, invite_code, status) VALUES ($1, $2, $3, $4)`,
		eventID, name, inviteCode, status); err != nil {
		t.Fatalf("insert team: %v", err)
	}
}

func decodeRules(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var rules map[string]any
	if err := json.Unmarshal(raw, &rules); err != nil {
		t.Fatalf("decode rules %s: %v", raw, err)
	}
	return rules
}

func TestEventCreateDefaultsAndRBAC(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	adminToken, adminCSRF, adminID := newTestUserSession(t, pool, q, "root", "platform_admin")
	memberToken, memberCSRF, _ := newTestUserSession(t, pool, q, "member", "user")

	body := map[string]any{
		"name": "Spring AWD", "registration_mode": "closed",
		"round_duration_seconds": 300,
		"rules":                  map[string]any{"attack_points": 80, "max_team_size": 4},
	}
	created := createTestEvent(t, h, adminToken, adminCSRF, body)
	if created.Status != "draft" || created.ScreenToken == "" {
		t.Fatalf("unexpected created event: %+v", created)
	}
	if created.CreatedBy == nil || *created.CreatedBy != adminID {
		t.Fatalf("created_by = %v, want %d", created.CreatedBy, adminID)
	}
	if _, err := hex.DecodeString(created.ScreenToken); err != nil || len(created.ScreenToken) != 32 {
		t.Fatalf("screen_token = %q, want 32 hex chars", created.ScreenToken)
	}

	stored, err := q.GetEvent(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if stored.Status != "draft" {
		t.Fatalf("stored status = %q, want draft", stored.Status)
	}
	rules := decodeRules(t, stored.Rules)
	if rules["attack_points"] != float64(80) {
		t.Fatalf("stored attack_points = %v, want 80", rules["attack_points"])
	}
	if rules["defense_points"] != float64(30) {
		t.Fatalf("stored defense_points = %v, want default 30", rules["defense_points"])
	}
	if rules["max_team_size"] != float64(4) {
		t.Fatalf("stored max_team_size = %v, want 4", rules["max_team_size"])
	}

	rec := postJSONCSRF(t, h, "/api/admin/events", memberToken, memberCSRF, body)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create status = %d, want 403", rec.Code)
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/preflight", adminToken, adminCSRF, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report preflightReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if report.OK {
		t.Fatalf("preflight without targets/teams must not be ok")
	}
	if len(report.Checks) == 0 {
		t.Fatalf("preflight report must include checks")
	}

	if _, err := q.UpdateEventStatus(context.Background(), db.UpdateEventStatusParams{
		ID: created.ID, Status: "ready", FromStatus: "draft",
	}); err != nil {
		t.Fatalf("force status: %v", err)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID), map[string]any{"name": "x"}, adminToken, adminCSRF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("patch non-draft status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_editable" {
		t.Fatalf("error code = %q, want event_not_editable", code)
	}

	var auditCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action='event.created' AND actor_user_id=$2`,
		created.ID, adminID).Scan(&auditCount); err != nil {
		t.Fatalf("query audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("event.created audit rows = %d, want 1", auditCount)
	}
}

func TestEventPreflightAndTransitionLifecycle(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	created := createTestEvent(t, h, token, csrf, map[string]any{"name": "Lifecycle", "registration_mode": "closed"})

	rec := postJSONCSRF(t, h, eventPath(created.ID)+"/preflight", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	var report preflightReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if report.OK {
		t.Fatalf("preflight with no targets/teams must not be ok")
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "preflight"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("failed preflight transition status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "preflight_failed" {
		t.Fatalf("error code = %q, want preflight_failed", code)
	}
	var failed struct {
		Checks []preflight.Check `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &failed); err != nil {
		t.Fatalf("decode failed preflight: %v", err)
	}
	if len(failed.Checks) == 0 {
		t.Fatalf("preflight_failed must include checks")
	}
	stored, err := q.GetEvent(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if stored.Status != "draft" {
		t.Fatalf("status after failed preflight = %q, want draft", stored.Status)
	}

	insertTestTarget(t, pool, created.ID, "web", true)
	insertTestTeam(t, pool, created.ID, "team1", "invite-1", "approved")

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/preflight", token, csrf, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status = %d body = %s", rec.Code, rec.Body.String())
	}
	report = preflightReport{}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode preflight: %v", err)
	}
	if !report.OK {
		t.Fatalf("preflight must be ok with target+team, checks = %+v", report.Checks)
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "preflight"})
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight transition status = %d body = %s", rec.Code, rec.Body.String())
	}
	var transitioned eventJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &transitioned); err != nil {
		t.Fatalf("decode transition: %v", err)
	}
	if transitioned.Status != "preflight" {
		t.Fatalf("status = %q, want preflight", transitioned.Status)
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "ready"})
	if rec.Code != http.StatusOK {
		t.Fatalf("ready transition status = %d body = %s", rec.Code, rec.Body.String())
	}
	transitioned = eventJSON{}
	if err := json.Unmarshal(rec.Body.Bytes(), &transitioned); err != nil {
		t.Fatalf("decode transition: %v", err)
	}
	if transitioned.Status != "ready" {
		t.Fatalf("status = %q, want ready", transitioned.Status)
	}

	rec = doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID), map[string]any{"name": "x"}, token, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("patch non-draft status = %d, want 409", rec.Code)
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "start"})
	if rec.Code != http.StatusOK {
		t.Fatalf("start transition status = %d body = %s", rec.Code, rec.Body.String())
	}
	transitioned = eventJSON{}
	if err := json.Unmarshal(rec.Body.Bytes(), &transitioned); err != nil {
		t.Fatalf("decode transition: %v", err)
	}
	if transitioned.Status != "running" {
		t.Fatalf("status = %q, want running", transitioned.Status)
	}

	rec = postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "preflight"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("invalid transition status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "invalid_transition" {
		t.Fatalf("error code = %q, want invalid_transition", code)
	}
}

func TestEventRBACScopes(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	outsiderToken, outsiderCSRF, outsiderID := newTestUserSession(t, pool, q, "outsider", "user")
	refereeToken, refereeCSRF, _ := newTestUserSession(t, pool, q, "referee", "user")
	eventAdminToken, eventAdminCSRF, eventAdminID := newTestUserSession(t, pool, q, "eventadmin", "user")

	created := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Scoped"})
	path := eventPath(created.ID)

	if rec := doSessionRequest(t, h, http.MethodGet, path, nil, outsiderToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider get status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, path, map[string]any{"name": "hijack"}, outsiderToken, outsiderCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider patch status = %d, want 403", rec.Code)
	}
	if rec := postJSONCSRF(t, h, path+"/preflight", outsiderToken, outsiderCSRF, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider preflight status = %d, want 403", rec.Code)
	}
	if rec := postJSONCSRF(t, h, path+"/transition", outsiderToken, outsiderCSRF, map[string]string{"action": "preflight"}); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider transition status = %d, want 403", rec.Code)
	}

	var list struct {
		Events []eventJSON `json:"events"`
	}
	rec := doSessionRequest(t, h, http.MethodGet, "/api/admin/events", nil, outsiderToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("outsider list status = %d body = %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Events) != 0 {
		t.Fatalf("outsider list = %+v, want empty", list.Events)
	}

	if err := q.UpsertEventStaff(context.Background(), db.UpsertEventStaffParams{EventID: created.ID, UserID: outsiderID, Role: "referee"}); err != nil {
		t.Fatalf("UpsertEventStaff: %v", err)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, path, nil, outsiderToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("referee get status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := postJSONCSRF(t, h, path+"/preflight", refereeToken, refereeCSRF, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("referee preflight status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, path, map[string]any{"name": "nope"}, outsiderToken, outsiderCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("referee patch status = %d, want 403", rec.Code)
	}
	if rec := postJSONCSRF(t, h, path+"/transition", outsiderToken, outsiderCSRF, map[string]string{"action": "open_registration"}); rec.Code != http.StatusForbidden {
		t.Fatalf("referee transition status = %d, want 403", rec.Code)
	}

	if err := q.UpsertEventStaff(context.Background(), db.UpsertEventStaffParams{EventID: created.ID, UserID: eventAdminID, Role: "admin"}); err != nil {
		t.Fatalf("UpsertEventStaff: %v", err)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, path, map[string]any{"name": "Managed by event admin"}, eventAdminToken, eventAdminCSRF); rec.Code != http.StatusOK {
		t.Fatalf("event admin patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodDelete, path, nil, eventAdminToken, eventAdminCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("event admin delete status = %d, want 403", rec.Code)
	}

	rec = doSessionRequest(t, h, http.MethodGet, "/api/admin/events", nil, outsiderToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("referee list status = %d body = %s", rec.Code, rec.Body.String())
	}
	list = struct {
		Events []eventJSON `json:"events"`
	}{}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Events) != 1 {
		t.Fatalf("referee list = %+v, want 1 event", list.Events)
	}

	if rec := doSessionRequest(t, h, http.MethodDelete, path, nil, rootToken, rootCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("root delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodGet, path, nil, rootToken, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted status = %d, want 404", rec.Code)
	}
	if _, err := q.GetEvent(context.Background(), created.ID); err == nil {
		t.Fatalf("event still exists after delete")
	}
}

func TestEventPartialPatch(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	created := createTestEvent(t, h, token, csrf, map[string]any{
		"name":                   "Original",
		"description":            "keep me",
		"registration_mode":      "invite",
		"round_duration_seconds": 600,
		"rules":                  map[string]any{"attack_points": 60, "max_team_size": 5},
		"flag_format":            "shrike{",
		"public_scoreboard":      false,
	})

	rec := doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID), map[string]any{"name": "Renamed"}, token, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	var updated eventJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if updated.Name != "Renamed" {
		t.Fatalf("name = %q, want Renamed", updated.Name)
	}
	if updated.Description != "keep me" || updated.RegistrationMode != "invite" ||
		updated.RoundDurationSeconds != 600 || updated.FlagFormat != "shrike{" || updated.PublicScoreboard {
		t.Fatalf("patch clobbered untouched fields: %+v", updated)
	}

	// rules is merged over the stored rules, not reset to defaults.
	rec = doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID), map[string]any{"rules": map[string]any{"attack_points": 90}}, token, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch rules status = %d body = %s", rec.Code, rec.Body.String())
	}
	updated = eventJSON{}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	rules := decodeRules(t, updated.Rules)
	if rules["attack_points"] != float64(90) {
		t.Fatalf("attack_points = %v, want 90", rules["attack_points"])
	}
	if rules["max_team_size"] != float64(5) {
		t.Fatalf("max_team_size = %v, want preserved 5", rules["max_team_size"])
	}

	rec = doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID),
		map[string]any{"registration_mode": "open_approval", "round_duration_seconds": 120, "public_scoreboard": true}, token, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	updated = eventJSON{}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if updated.RegistrationMode != "open_approval" || updated.RoundDurationSeconds != 120 || !updated.PublicScoreboard {
		t.Fatalf("patch did not apply fields: %+v", updated)
	}
	if updated.Name != "Renamed" {
		t.Fatalf("name = %q, want Renamed", updated.Name)
	}
}

func TestEventCreateValidation(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")

	cases := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"missing name", map[string]any{}, "name"},
		{"blank name", map[string]any{"name": "   "}, "name"},
		{"long name", map[string]any{"name": strings.Repeat("a", 65)}, "name"},
		{"bad mode", map[string]any{"name": "e", "registration_mode": "nope"}, "registration_mode"},
		{"round too low", map[string]any{"name": "e", "round_duration_seconds": 59}, "round_duration_seconds"},
		{"round too high", map[string]any{"name": "e", "round_duration_seconds": 1801}, "round_duration_seconds"},
		{"unknown rule", map[string]any{"name": "e", "rules": map[string]any{"bogus": 1}}, "rules"},
		{"invalid rule", map[string]any{"name": "e", "rules": map[string]any{"attack_points": -1}}, "rules"},
		{"bad start", map[string]any{"name": "e", "start_at": "yesterday"}, "start_at"},
		{"end before start", map[string]any{
			"name": "e", "start_at": "2026-01-02T00:00:00Z", "end_at": "2026-01-01T00:00:00Z",
		}, "end_at"},
		{"empty flag format", map[string]any{"name": "e", "flag_format": ""}, "flag_format"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSONCSRF(t, h, "/api/admin/events", token, csrf, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			if code := errorCode(t, rec); code != "invalid_event" {
				t.Fatalf("error code = %q, want invalid_event", code)
			}
			var body struct {
				Fields []struct {
					Field   string `json:"field"`
					Message string `json:"message"`
				} `json:"fields"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode fields: %v body = %s", err, rec.Body.String())
			}
			found := false
			for _, f := range body.Fields {
				if f.Field == tc.field && f.Message != "" {
					found = true
				}
			}
			if !found {
				t.Fatalf("fields = %+v, want field %q", body.Fields, tc.field)
			}
		})
	}

	events, err := q.ListEvents(context.Background())
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("invalid requests created %d events", len(events))
	}
}

func TestEventTransitionInvalidInput(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	created := createTestEvent(t, h, token, csrf, map[string]any{"name": "Transitions"})
	path := eventPath(created.ID) + "/transition"

	rec := postJSONCSRF(t, h, path, token, csrf, map[string]string{"action": "start"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("start from draft status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "invalid_transition" {
		t.Fatalf("error code = %q, want invalid_transition", code)
	}

	// close_registration has no state-machine edge and is deliberately not wired.
	rec = postJSONCSRF(t, h, path, token, csrf, map[string]string{"action": "close_registration"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("close_registration status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "invalid_action" {
		t.Fatalf("error code = %q, want invalid_action", code)
	}

	rec = postJSONCSRF(t, h, path, token, csrf, map[string]string{"action": ""})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty action status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec = postJSONCSRF(t, h, path, token, csrf, map[string]string{"action": "open_registration"})
	if rec.Code != http.StatusOK {
		t.Fatalf("open_registration status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodDelete, eventPath(created.ID), nil, token, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete non-draft status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestEventAuditRows(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	token, csrf, rootID := newTestUserSession(t, pool, q, "root", "platform_admin")
	created := createTestEvent(t, h, token, csrf, map[string]any{"name": "Audited"})

	if rec := doSessionRequest(t, h, http.MethodPatch, eventPath(created.ID), map[string]any{"description": "d"}, token, csrf); rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "open_registration"}); rec.Code != http.StatusOK {
		t.Fatalf("transition status = %d body = %s", rec.Code, rec.Body.String())
	}

	rows, err := pool.Query(context.Background(),
		`SELECT action, actor_user_id FROM audit_logs WHERE event_id=$1 ORDER BY id`, created.ID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var (
			action  string
			actorID *int64
		)
		if err := rows.Scan(&action, &actorID); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		if actorID == nil || *actorID != rootID {
			t.Fatalf("action %s actor = %v, want %d", action, actorID, rootID)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	want := []string{"event.created", "event.updated", "event.status_changed"}
	if len(actions) != len(want) {
		t.Fatalf("audit actions = %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("audit actions = %v, want %v", actions, want)
		}
	}

	// Delete writes its audit row before removing the event; the FK nulls
	// event_id, so the row survives with a detail snapshot.
	if rec := postJSONCSRF(t, h, eventPath(created.ID)+"/transition", token, csrf, map[string]string{"action": "revert_draft"}); rec.Code != http.StatusOK {
		t.Fatalf("revert_draft status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodDelete, eventPath(created.ID), nil, token, csrf); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	var (
		deletedEventID *int64
		detail         []byte
	)
	if err := pool.QueryRow(context.Background(),
		`SELECT event_id, detail FROM audit_logs WHERE action='event.deleted' AND actor_user_id=$1`, rootID).
		Scan(&deletedEventID, &detail); err != nil {
		t.Fatalf("query delete audit: %v", err)
	}
	if deletedEventID != nil {
		t.Fatalf("delete audit event_id = %v, want NULL after cascade", *deletedEventID)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(detail, &snapshot); err != nil {
		t.Fatalf("decode delete detail: %v", err)
	}
	if snapshot["name"] != "Audited" {
		t.Fatalf("delete detail = %v, want name Audited", snapshot)
	}
}

func TestEventConcurrentTransitionSingleWinner(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	created := createTestEvent(t, h, token, csrf, map[string]any{"name": "Race Transition"})
	if _, err := pool.Exec(ctx, `UPDATE events SET status='ready' WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("force ready: %v", err)
	}
	path := eventPath(created.ID) + "/transition"

	// Two starts race from ready: the event row lock plus the from_status guard
	// must let exactly one of them win.
	results := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = postJSONCSRF(t, h, path, token, csrf, map[string]string{"action": "start"})
		}(i)
	}
	wg.Wait()

	codes := map[int]int{}
	for _, rec := range results {
		codes[rec.Code]++
		switch rec.Code {
		case http.StatusOK:
		case http.StatusConflict:
			if code := errorCode(t, rec); code != "invalid_transition" {
				t.Fatalf("loser code = %q, want invalid_transition", code)
			}
		default:
			t.Fatalf("concurrent transition status = %d body = %s", rec.Code, rec.Body.String())
		}
	}
	if codes[http.StatusOK] != 1 || codes[http.StatusConflict] != 1 {
		t.Fatalf("concurrent transitions = %v, want one 200 and one 409", codes)
	}
	stored, err := q.GetEvent(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetEvent after race: %v", err)
	}
	if stored.Status != "running" {
		t.Fatalf("status after race = %q, want running", stored.Status)
	}
}
