package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/decimo/shrike/internal/store/db"
)

const importCSVHeader = "team_name,affiliation,captain_username,member_usernames\n"

type importErrorJSON struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Limit  int `json:"limit"`
	Fields []struct {
		Row     int    `json:"row"`
		Field   string `json:"field"`
		Message string `json:"message"`
	} `json:"fields"`
}

func importPath(eventID int64) string {
	return eventPath(eventID) + "/teams/import"
}

func postCSV(t *testing.T, h http.Handler, path, token, csrf, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeImportError(t *testing.T, rec *httptest.ResponseRecorder) importErrorJSON {
	t.Helper()
	var body importErrorJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode import error: %v body = %s", err, rec.Body.String())
	}
	return body
}

func requireImportFieldError(t *testing.T, rec *httptest.ResponseRecorder, row int, field string) {
	t.Helper()
	body := decodeImportError(t, rec)
	for _, fe := range body.Fields {
		if fe.Row == row && fe.Field == field {
			if fe.Message == "" {
				t.Fatalf("field error %d/%s has empty message", row, field)
			}
			return
		}
	}
	t.Fatalf("fields = %+v, want row %d field %s (body = %s)", body.Fields, row, field, rec.Body.String())
}

func countEventTeams(t *testing.T, pool *pgxpool.Pool, eventID int64) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM teams WHERE event_id=$1`, eventID).Scan(&n); err != nil {
		t.Fatalf("count teams: %v", err)
	}
	return n
}

func TestImportTeamsHTTPCreatesCredentials(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	_, _, aliceID := newTestUserSession(t, pool, q, "alice", "user")

	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Import Cup", "rules": map[string]any{"max_team_size": 3},
	})

	const body = importCSVHeader +
		"Blue Team,CS,alice,bob;carol\n" +
		"Red Team,EE,dave,\n"
	rec := postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="credentials.csv"` {
		t.Fatalf("Content-Disposition = %q", got)
	}

	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse credentials csv: %v body = %s", err, rec.Body.String())
	}
	if len(records) != 5 {
		t.Fatalf("credentials rows = %d, want header + 4 users: %v", len(records), records)
	}
	if got := strings.Join(records[0], ","); got != "username,password,team" {
		t.Fatalf("credentials header = %q", got)
	}
	passwords := map[string]string{}
	teamsByUser := map[string]string{}
	for _, row := range records[1:] {
		if len(row) != 3 {
			t.Fatalf("credential row = %v, want 3 columns", row)
		}
		passwords[row[0]] = row[1]
		teamsByUser[row[0]] = row[2]
	}
	if len(passwords) != 4 {
		t.Fatalf("users in credentials = %v, want 4 distinct", passwords)
	}
	if pw, ok := passwords["alice"]; !ok || pw != "" {
		t.Fatalf("alice password = %q (present %v), want empty", pw, ok)
	}
	if teamsByUser["alice"] != "Blue Team" || teamsByUser["carol"] != "Blue Team" || teamsByUser["dave"] != "Red Team" {
		t.Fatalf("credential team column = %v", teamsByUser)
	}
	for _, username := range []string{"bob", "carol", "dave"} {
		pw := passwords[username]
		if len(pw) != 16 {
			t.Fatalf("%s password = %q, want 16 chars", username, pw)
		}
		if _, err := hex.DecodeString(pw); err != nil {
			t.Fatalf("%s password is not hex: %v", username, err)
		}
	}
	// The handed-out credential actually logs the account in.
	login := postJSON(t, h, "/api/auth/login", map[string]string{"username": "bob", "password": passwords["bob"]})
	if login.Code != http.StatusOK {
		t.Fatalf("login with generated password status = %d body = %s", login.Code, login.Body.String())
	}

	// Database state: approved teams, correct memberships, event-scoped ids.
	list, err := q.ListTeamsByEvent(ctx, ev.ID)
	if err != nil {
		t.Fatalf("ListTeamsByEvent: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("teams = %d, want 2", len(list))
	}
	for _, tm := range list {
		if tm.Status != "approved" {
			t.Fatalf("team %q status = %q", tm.Name, tm.Status)
		}
	}
	var captainUsername string
	var captainEventID int64
	if err := pool.QueryRow(ctx,
		`SELECT u.username, m.event_id FROM team_members m
		   JOIN users u ON u.id=m.user_id JOIN teams t ON t.id=m.team_id
		  WHERE t.event_id=$1 AND t.name='Blue Team' AND m.role='captain'`, ev.ID).
		Scan(&captainUsername, &captainEventID); err != nil {
		t.Fatalf("query captain: %v", err)
	}
	if captainUsername != "alice" || captainEventID != ev.ID {
		t.Fatalf("captain = %s/%d, want alice/%d", captainUsername, captainEventID, ev.ID)
	}
	var memberCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM team_members WHERE team_id=(SELECT id FROM teams WHERE event_id=$1 AND name='Blue Team')`,
		ev.ID).Scan(&memberCount); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if memberCount != 3 {
		t.Fatalf("Blue Team members = %d, want 3", memberCount)
	}
	// The existing account was reused, not recreated.
	var aliceUsers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE username='alice'`).Scan(&aliceUsers); err != nil {
		t.Fatalf("count alice: %v", err)
	}
	if aliceUsers != 1 {
		t.Fatalf("alice rows = %d, want 1", aliceUsers)
	}
	if got, err := q.GetTeamForUser(ctx, db.GetTeamForUserParams{EventID: ev.ID, UserID: aliceID}); err != nil || got.Name != "Blue Team" {
		t.Fatalf("GetTeamForUser alice = %+v err=%v", got, err)
	}

	// Audit detail counts teams and users.
	var auditTeams, auditUsers int
	if err := pool.QueryRow(ctx,
		`SELECT (detail->>'teams')::int, (detail->>'users')::int
		   FROM audit_logs WHERE event_id=$1 AND action='event.teams_imported'`, ev.ID).
		Scan(&auditTeams, &auditUsers); err != nil {
		t.Fatalf("query import audit: %v", err)
	}
	if auditTeams != 2 || auditUsers != 4 {
		t.Fatalf("audit detail = {teams:%d users:%d}, want {2 4}", auditTeams, auditUsers)
	}
	// No generated password may end up in the audit trail.
	for username, pw := range passwords {
		if pw == "" {
			continue
		}
		var leaks int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, pw).Scan(&leaks); err != nil {
			t.Fatalf("scan audit for leaks: %v", err)
		}
		if leaks != 0 {
			t.Fatalf("password for %s leaked into %d audit rows", username, leaks)
		}
	}
}

func TestImportTeamsHTTPGuards(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	eventAdminToken, eventAdminCSRF, _ := newTestUserSession(t, pool, q, "eventadmin", "user")
	refereeToken, refereeCSRF, _ := newTestUserSession(t, pool, q, "referee", "user")
	outsiderToken, outsiderCSRF, _ := newTestUserSession(t, pool, q, "outsider", "user")

	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Guards Cup", "rules": map[string]any{"max_team_size": 2},
	})
	for username, role := range map[string]string{"eventadmin": "admin", "referee": "referee"} {
		rec := postJSONCSRF(t, h, eventPath(ev.ID)+"/staff", rootToken, rootCSRF,
			map[string]string{"username": username, "role": role})
		if rec.Code != http.StatusCreated {
			t.Fatalf("add staff %s status = %d body = %s", username, rec.Code, rec.Body.String())
		}
	}

	validCSV := importCSVHeader + "Staff Team,CS,erin,\n"

	// Non-staff and referees may not import; nothing is written.
	for name, tc := range map[string]struct{ token, csrf string }{
		"outsider": {outsiderToken, outsiderCSRF},
		"referee":  {refereeToken, refereeCSRF},
	} {
		rec := postCSV(t, h, importPath(ev.ID), tc.token, tc.csrf, "text/csv", validCSV)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s import status = %d, want 403", name, rec.Code)
		}
		if code := errorCode(t, rec); code != "forbidden" {
			t.Fatalf("%s import code = %q, want forbidden", name, code)
		}
	}
	if got := countEventTeams(t, pool, ev.ID); got != 0 {
		t.Fatalf("teams after forbidden imports = %d, want 0", got)
	}

	// Content-Type must be text/csv.
	rec := postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "application/json", validCSV)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("json content-type status = %d, want 415 (body = %s)", rec.Code, rec.Body.String())
	}

	// Bad header → 400 with a header field error.
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		"name,captain_username\nAlpha,alice\n")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad header status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_csv" {
		t.Fatalf("bad header code = %q, want invalid_csv", code)
	}
	requireImportFieldError(t, rec, 1, "header")

	// Duplicate team names in the file → 400, zero writes.
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Alpha,CS,alice,\nAlpha,CS,bob,\n")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate team status = %d, want 400", rec.Code)
	}
	requireImportFieldError(t, rec, 3, "team_name")

	// More members than max_team_size → 400.
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Alpha,CS,alice,bob;carol\n")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized team status = %d, want 400 (body = %s)", rec.Code, rec.Body.String())
	}
	requireImportFieldError(t, rec, 2, "member_usernames")

	// One username in two teams → 400.
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Alpha,CS,alice,\nBravo,CS,alice,\n")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate username status = %d, want 400", rec.Code)
	}
	requireImportFieldError(t, rec, 3, "captain_username")

	if got := countEventTeams(t, pool, ev.ID); got != 0 {
		t.Fatalf("teams after invalid imports = %d, want 0", got)
	}
	var users int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE username IN ('alice','bob','carol')`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 0 {
		t.Fatalf("invalid import created %d users, want 0", users)
	}

	// Missing event: platform admin gets 404, non-staff keeps getting 403.
	if rec := postCSV(t, h, importPath(999999), outsiderToken, outsiderCSRF, "text/csv", validCSV); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider missing event status = %d, want 403", rec.Code)
	}

	// Event admins may import while the event is in draft (M1 exit state).
	rec = postCSV(t, h, importPath(ev.ID), eventAdminToken, eventAdminCSRF, "text/csv", validCSV)
	if rec.Code != http.StatusCreated {
		t.Fatalf("event admin draft import status = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := countEventTeams(t, pool, ev.ID); got != 1 {
		t.Fatalf("teams after draft import = %d, want 1", got)
	}

	// Once the event leaves registration-eligible states, import is refused.
	if _, err := q.UpdateEventStatus(context.Background(), db.UpdateEventStatusParams{
		ID: ev.ID, Status: "ready", FromStatus: "draft",
	}); err != nil {
		t.Fatalf("UpdateEventStatus: %v", err)
	}
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Late Team,CS,frank,\n")
	if rec.Code != http.StatusConflict {
		t.Fatalf("ready import status = %d, want 409 (body = %s)", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "event_not_editable" {
		t.Fatalf("ready import code = %q, want event_not_editable", code)
	}
	if got := countEventTeams(t, pool, ev.ID); got != 1 {
		t.Fatalf("teams after ready import = %d, want 1", got)
	}

	// Platform admin on a genuinely missing event.
	rec = postCSV(t, h, importPath(999999), rootToken, rootCSRF, "text/csv", validCSV)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("missing event code = %q, want event_not_found", code)
	}
}

func TestImportTeamsHTTPAccountLimit(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Limit Cup"})

	// 201 unique usernames is under the 500-row cap but over the account cap;
	// the request must be rejected before the argon2 work starts.
	var b strings.Builder
	b.WriteString(importCSVHeader)
	for i := 0; i <= 200; i++ {
		fmt.Fprintf(&b, "Team %03d,CS,user%03d,\n", i, i)
	}
	usersBefore := countUsers(t, pool)
	start := time.Now()
	rec := postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv", b.String())
	elapsed := time.Since(start)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("account-limit status = %d, want 400 (body = %s)", rec.Code, rec.Body.String())
	}
	body := decodeImportError(t, rec)
	if body.Error.Code != "too_many_accounts" {
		t.Fatalf("error code = %q, want too_many_accounts", body.Error.Code)
	}
	if body.Limit != 200 {
		t.Fatalf("limit = %d, want 200", body.Limit)
	}
	if !strings.Contains(body.Error.Message, "200") {
		t.Fatalf("message = %q, want the 200-account limit", body.Error.Message)
	}
	// Hashing 201 accounts takes seconds; rejection is immediate.
	if elapsed > 5*time.Second {
		t.Fatalf("rejection took %v, want no hashing", elapsed)
	}
	if got := countEventTeams(t, pool, ev.ID); got != 0 {
		t.Fatalf("teams = %d, want 0", got)
	}
	if got := countUsers(t, pool); got != usersBefore {
		t.Fatalf("users = %d, want %d", got, usersBefore)
	}
}

func TestImportTeamsHTTPBodyLimit(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Big Cup"})

	huge := importCSVHeader + strings.Repeat("a", 2<<20)
	rec := postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv", huge)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413 (body = %.200s)", rec.Code, rec.Body.String())
	}
	if got := countEventTeams(t, pool, ev.ID); got != 0 {
		t.Fatalf("teams = %d, want 0", got)
	}
}

func TestImportTeamsHTTPRegistrationAndRollback(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Registration Cup", "registration_mode": "invite",
		"rules": map[string]any{"max_team_size": 4},
	})
	rec := postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Blue Team,CS,alice,bob\n")
	if rec.Code != http.StatusCreated {
		t.Fatalf("registration import status = %d body = %s", rec.Code, rec.Body.String())
	}

	// A team name already used in this event aborts the whole batch: the new
	// team from the same CSV must not exist afterwards.
	usersBefore := countUsers(t, pool)
	rec = postCSV(t, h, importPath(ev.ID), rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Green Team,CS,carol,\nBlue Team,CS,dave,\n")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("conflict import status = %d, want 400 (body = %s)", rec.Code, rec.Body.String())
	}
	requireImportFieldError(t, rec, 3, "team_name")
	if got := countEventTeams(t, pool, ev.ID); got != 1 {
		t.Fatalf("teams = %d, want 1 (batch rolled back)", got)
	}
	if got := countUsers(t, pool); got != usersBefore {
		t.Fatalf("users = %d, want %d (no accounts created)", got, usersBefore)
	}
	var green int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM teams WHERE event_id=$1 AND name='Green Team'`, ev.ID).Scan(&green); err != nil {
		t.Fatalf("count green: %v", err)
	}
	if green != 0 {
		t.Fatalf("Green Team rows = %d, want 0", green)
	}
	if _, err := q.GetUserByUsername(ctx, "carol"); err == nil {
		t.Fatal("carol account created by a rolled-back import")
	}

	// Malformed request path id.
	if rec := postCSV(t, h, "/api/admin/events/not-a-number/teams/import", rootToken, rootCSRF, "text/csv",
		importCSVHeader+"Alpha,CS,erin,\n"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad event id status = %d, want 400", rec.Code)
	}
}

func countUsers(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatalf("count users: %v", err)
	}
	return n
}
