package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
)

type teamJSON struct {
	ID          int64  `json:"id"`
	EventID     int64  `json:"event_id"`
	Name        string `json:"name"`
	Affiliation string `json:"affiliation"`
	InviteCode  string `json:"invite_code"`
	Status      string `json:"status"`
	MemberCount int64  `json:"member_count"`
}

type teamListJSON struct {
	Teams []teamJSON `json:"teams"`
}

type teamMemberJSON struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type teamMemberListJSON struct {
	Members []teamMemberJSON `json:"members"`
}

func teamPath(teamID int64) string {
	return "/api/teams/" + strconv.FormatInt(teamID, 10)
}

func teamMembersPath(teamID int64) string {
	return teamPath(teamID) + "/members"
}

func teamMemberPath(teamID, userID int64) string {
	return teamMembersPath(teamID) + "/" + strconv.FormatInt(userID, 10)
}

func eventTeamsPath(eventID int64) string {
	return eventPath(eventID) + "/teams"
}

func eventTeamPath(eventID, teamID int64) string {
	return eventTeamsPath(eventID) + "/" + strconv.FormatInt(teamID, 10)
}

func decodeTeam(t *testing.T, rec *httptest.ResponseRecorder) teamJSON {
	t.Helper()
	var tm teamJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &tm); err != nil {
		t.Fatalf("decode team: %v body = %s", err, rec.Body.String())
	}
	return tm
}

func decodeTeamList(t *testing.T, rec *httptest.ResponseRecorder) teamListJSON {
	t.Helper()
	var list teamListJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode team list: %v body = %s", err, rec.Body.String())
	}
	return list
}

func decodeTeamMembers(t *testing.T, rec *httptest.ResponseRecorder) teamMemberListJSON {
	t.Helper()
	var list teamMemberListJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode team members: %v body = %s", err, rec.Body.String())
	}
	return list
}

// createRegistrationEvent creates an event and walks the state machine into the
// registration phase so team endpoints accept writes.
func createRegistrationEvent(t *testing.T, h http.Handler, token, csrf string, body map[string]any) eventJSON {
	t.Helper()
	ev := createTestEvent(t, h, token, csrf, body)
	rec := postJSONCSRF(t, h, eventPath(ev.ID)+"/transition", token, csrf, map[string]string{"action": "open_registration"})
	if rec.Code != http.StatusOK {
		t.Fatalf("open registration status = %d body = %s", rec.Code, rec.Body.String())
	}
	var updated eventJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode event transition: %v body = %s", err, rec.Body.String())
	}
	if updated.Status != "registration" {
		t.Fatalf("event status = %q, want registration", updated.Status)
	}
	return updated
}

func createTeamJSON(t *testing.T, h http.Handler, token, csrf string, eventID int64, name string) teamJSON {
	t.Helper()
	rec := postJSONCSRF(t, h, "/api/teams", token, csrf, map[string]any{
		"event_id": eventID, "name": name, "affiliation": "CS",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create team %q status = %d body = %s", name, rec.Code, rec.Body.String())
	}
	return decodeTeam(t, rec)
}

func TestTeamCreateJoinAndMemberManagement(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, aliceID := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, bobID := newTestUserSession(t, pool, q, "bob", "user")
	carolToken, carolCSRF, _ := newTestUserSession(t, pool, q, "carol", "user")
	outsiderToken, outsiderCSRF, outsiderID := newTestUserSession(t, pool, q, "outsider", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Invite Cup", "registration_mode": "invite",
		"rules": map[string]any{"max_team_size": 2},
	})

	// Captain creates the team; invite mode approves immediately.
	rec := postJSONCSRF(t, h, "/api/teams", aliceToken, aliceCSRF, map[string]any{
		"event_id": ev.ID, "name": "Blue Team", "affiliation": "CS",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create team status = %d body = %s", rec.Code, rec.Body.String())
	}
	blue := decodeTeam(t, rec)
	if blue.EventID != ev.ID || blue.Name != "Blue Team" || blue.Affiliation != "CS" {
		t.Fatalf("created team = %+v", blue)
	}
	if blue.Status != "approved" {
		t.Fatalf("invite-mode team status = %q, want approved", blue.Status)
	}
	if blue.MemberCount != 1 {
		t.Fatalf("member_count = %d, want 1", blue.MemberCount)
	}
	if len(blue.InviteCode) != 16 {
		t.Fatalf("invite code = %q, want 16 chars", blue.InviteCode)
	}
	if _, err := hex.DecodeString(blue.InviteCode); err != nil {
		t.Fatalf("invite code %q is not hex: %v", blue.InviteCode, err)
	}
	captain, err := q.GetTeamMember(ctx, db.GetTeamMemberParams{TeamID: blue.ID, UserID: aliceID})
	if err != nil {
		t.Fatalf("GetTeamMember captain: %v", err)
	}
	if captain.Role != "captain" || captain.EventID != ev.ID {
		t.Fatalf("captain membership = %+v, want captain of event %d", captain, ev.ID)
	}

	// Duplicate name in the same event.
	rec = postJSONCSRF(t, h, "/api/teams", bobToken, bobCSRF, map[string]any{
		"event_id": ev.ID, "name": "Blue Team",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_name_taken" {
		t.Fatalf("duplicate name code = %q, want team_name_taken", code)
	}

	// Same user cannot own a second team in the same event.
	rec = postJSONCSRF(t, h, "/api/teams", aliceToken, aliceCSRF, map[string]any{
		"event_id": ev.ID, "name": "Red Team",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("second team status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "already_in_team" {
		t.Fatalf("second team code = %q, want already_in_team", code)
	}

	// Invalid name and unknown event.
	rec = postJSONCSRF(t, h, "/api/teams", bobToken, bobCSRF, map[string]any{"event_id": ev.ID, "name": "a"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short name status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_name" {
		t.Fatalf("short name code = %q, want invalid_name", code)
	}
	rec = postJSONCSRF(t, h, "/api/teams", bobToken, bobCSRF, map[string]any{"event_id": int64(999999), "name": "Ghost"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("unknown event code = %q, want event_not_found", code)
	}

	// Reads: members and staff can read, outsiders cannot.
	if rec := doSessionRequest(t, h, http.MethodGet, teamPath(blue.ID), nil, aliceToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("captain get team status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodGet, teamPath(blue.ID), nil, rootToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("platform admin get team status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodGet, teamPath(blue.ID), nil, outsiderToken, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider get team status = %d, want 403", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodGet, teamPath(999999), nil, rootToken, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing team get status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_not_found" {
		t.Fatalf("missing team get code = %q, want team_not_found", code)
	}
	rec = doSessionRequest(t, h, http.MethodGet, teamMembersPath(blue.ID), nil, aliceToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("captain list members status = %d body = %s", rec.Code, rec.Body.String())
	}
	members := decodeTeamMembers(t, rec)
	if len(members.Members) != 1 || members.Members[0].UserID != aliceID ||
		members.Members[0].Username != "alice" || members.Members[0].Role != "captain" {
		t.Fatalf("members = %+v, want only alice as captain", members.Members)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, teamMembersPath(blue.ID), nil, rootToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("platform admin list members status = %d", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, teamMembersPath(blue.ID), nil, outsiderToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list members status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, teamMembersPath(999999), nil, rootToken, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing team members status = %d, want 404", rec.Code)
	}

	// Join by invite code.
	rec = postJSONCSRF(t, h, "/api/teams/join", bobToken, bobCSRF, map[string]string{"invite_code": blue.InviteCode})
	if rec.Code != http.StatusCreated {
		t.Fatalf("join status = %d body = %s", rec.Code, rec.Body.String())
	}
	if joined := decodeTeam(t, rec); joined.MemberCount != 2 {
		t.Fatalf("joined member_count = %d, want 2", joined.MemberCount)
	}
	bobMember, err := q.GetTeamMember(ctx, db.GetTeamMemberParams{TeamID: blue.ID, UserID: bobID})
	if err != nil {
		t.Fatalf("GetTeamMember bob: %v", err)
	}
	if bobMember.Role != "member" || bobMember.EventID != ev.ID {
		t.Fatalf("bob membership = %+v, want member of event %d", bobMember, ev.ID)
	}
	rec = postJSONCSRF(t, h, "/api/teams/join", bobToken, bobCSRF, map[string]string{"invite_code": blue.InviteCode})
	if rec.Code != http.StatusConflict {
		t.Fatalf("repeat join status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "already_in_team" {
		t.Fatalf("repeat join code = %q, want already_in_team", code)
	}
	rec = postJSONCSRF(t, h, "/api/teams/join", carolToken, carolCSRF, map[string]string{"invite_code": "0123456789abcdef"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bad invite status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_invite_code" {
		t.Fatalf("bad invite code = %q, want invalid_invite_code", code)
	}
	rec = postJSONCSRF(t, h, "/api/teams/join", carolToken, carolCSRF, map[string]string{"invite_code": blue.InviteCode})
	if rec.Code != http.StatusConflict {
		t.Fatalf("full team join status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_full" {
		t.Fatalf("full team join code = %q, want team_full", code)
	}

	// Carol creates her own team so the duplicate-name patch can be exercised.
	beta := createTeamJSON(t, h, carolToken, carolCSRF, ev.ID, "Beta")

	// PATCH: captain only, name uniqueness enforced.
	if rec := doSessionRequest(t, h, http.MethodPatch, teamPath(blue.ID), map[string]any{"name": "Hijack"}, bobToken, bobCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("member patch status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, teamPath(blue.ID), map[string]any{"name": "Hijack"}, outsiderToken, outsiderCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider patch status = %d, want 403", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, teamPath(blue.ID), map[string]any{"name": beta.Name}, aliceToken, aliceCSRF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate rename status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_name_taken" {
		t.Fatalf("duplicate rename code = %q, want team_name_taken", code)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, teamPath(blue.ID),
		map[string]any{"name": "Blue Squad", "affiliation": "EE"}, aliceToken, aliceCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("captain patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	patched := decodeTeam(t, rec)
	if patched.Name != "Blue Squad" || patched.Affiliation != "EE" {
		t.Fatalf("patched team = %+v", patched)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, teamPath(999999), map[string]any{"name": "Ghost"}, aliceToken, aliceCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("patch missing team status = %d, want 404", rec.Code)
	}

	// Team reads do not leak other teams to ordinary users.
	if rec := doSessionRequest(t, h, http.MethodGet, teamPath(beta.ID), nil, bobToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("member read other team status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodGet, teamMembersPath(beta.ID), nil, bobToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("member read other team members status = %d, want 403", rec.Code)
	}

	// Member removal: captain only, never self, 404 for non-members.
	rec = doSessionRequest(t, h, http.MethodDelete, teamMemberPath(blue.ID, bobID), nil, bobToken, bobCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member delete peer status = %d, want 403", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodDelete, teamMemberPath(blue.ID, aliceID), nil, aliceToken, aliceCSRF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("captain delete self status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "cannot_remove_self" {
		t.Fatalf("captain delete self code = %q, want cannot_remove_self", code)
	}
	rec = doSessionRequest(t, h, http.MethodDelete, teamMemberPath(blue.ID, outsiderID), nil, aliceToken, aliceCSRF)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete non-member status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "member_not_found" {
		t.Fatalf("delete non-member code = %q, want member_not_found", code)
	}
	rec = doSessionRequest(t, h, http.MethodDelete, teamMembersPath(blue.ID)+"/not-a-number", nil, aliceToken, aliceCSRF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete malformed member status = %d, want 400", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodDelete, teamMemberPath(blue.ID, bobID), nil, aliceToken, aliceCSRF)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("captain delete member status = %d body = %s", rec.Code, rec.Body.String())
	}
	if _, err := q.GetTeamMember(ctx, db.GetTeamMemberParams{TeamID: blue.ID, UserID: bobID}); err == nil {
		t.Fatalf("bob membership still exists after removal")
	}

	// Audit trail.
	for action, want := range map[string]int{
		"event.team_created":  2,
		"event.team_joined":   1,
		"team.updated":        1,
		"team.member_removed": 1,
	} {
		var got int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action=$2`, ev.ID, action).Scan(&got); err != nil {
			t.Fatalf("query audit %s: %v", action, err)
		}
		if got != want {
			t.Fatalf("%s audits = %d, want %d", action, got, want)
		}
	}
}

func TestTeamRegistrationGuards(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, _ := newTestUserSession(t, pool, q, "bob", "user")

	// Closed registration mode refuses team creation.
	closed := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Closed Cup", "registration_mode": "closed",
	})
	rec := postJSONCSRF(t, h, "/api/teams", aliceToken, aliceCSRF, map[string]any{"event_id": closed.ID, "name": "Nope"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("closed create status = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec); code != "registration_closed" {
		t.Fatalf("closed create code = %q, want registration_closed", code)
	}

	// A closed event never accepts invite-code self-join, even for a team that
	// was put on the roster (approved) by the organizer.
	insertTestTeam(t, pool, closed.ID, "Roster Team", "aaaabbbbccccdddd", "approved")
	rec = postJSONCSRF(t, h, "/api/teams/join", bobToken, bobCSRF, map[string]string{"invite_code": "aaaabbbbccccdddd"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("closed join status = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec); code != "registration_closed" {
		t.Fatalf("closed join code = %q, want registration_closed", code)
	}

	// Draft events are not open for registration yet.
	draft := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Draft Cup", "registration_mode": "invite",
	})
	rec = postJSONCSRF(t, h, "/api/teams", aliceToken, aliceCSRF, map[string]any{"event_id": draft.ID, "name": "Early"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("draft create status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "registration_not_open" {
		t.Fatalf("draft create code = %q, want registration_not_open", code)
	}

	// open_approval parks the team in pending, and pending teams cannot be joined.
	approval := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Approval Cup", "registration_mode": "open_approval",
	})
	pending := createTeamJSON(t, h, aliceToken, aliceCSRF, approval.ID, "Pending Team")
	if pending.Status != "pending" {
		t.Fatalf("open_approval team status = %q, want pending", pending.Status)
	}
	rec = postJSONCSRF(t, h, "/api/teams/join", bobToken, bobCSRF, map[string]string{"invite_code": pending.InviteCode})
	if rec.Code != http.StatusConflict {
		t.Fatalf("join pending status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_not_approved" {
		t.Fatalf("join pending code = %q, want team_not_approved", code)
	}
}

func TestTeamAdminApproval(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	eventAdminToken, eventAdminCSRF, _ := newTestUserSession(t, pool, q, "eventadmin", "user")
	refereeToken, refereeCSRF, _ := newTestUserSession(t, pool, q, "referee", "user")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, _ := newTestUserSession(t, pool, q, "bob", "user")
	carolToken, carolCSRF, _ := newTestUserSession(t, pool, q, "carol", "user")
	outsiderToken, outsiderCSRF, _ := newTestUserSession(t, pool, q, "outsider", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Approval Cup", "registration_mode": "open_approval",
	})
	for username, role := range map[string]string{"eventadmin": "admin", "referee": "referee"} {
		rec := postJSONCSRF(t, h, eventPath(ev.ID)+"/staff", rootToken, rootCSRF, map[string]string{"username": username, "role": role})
		if rec.Code != http.StatusCreated {
			t.Fatalf("add staff %s status = %d body = %s", username, rec.Code, rec.Body.String())
		}
	}

	pending := createTeamJSON(t, h, aliceToken, aliceCSRF, ev.ID, "Pending Team")

	// Admin list: staff and platform admins only.
	rec := doSessionRequest(t, h, http.MethodGet, eventTeamsPath(ev.ID), nil, rootToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("root list teams status = %d body = %s", rec.Code, rec.Body.String())
	}
	list := decodeTeamList(t, rec)
	if len(list.Teams) != 1 || list.Teams[0].ID != pending.ID || list.Teams[0].MemberCount != 1 {
		t.Fatalf("admin team list = %+v, want one pending team with 1 member", list.Teams)
	}
	for name, tc := range map[string]struct{ token string }{
		"event admin":   {eventAdminToken},
		"event referee": {refereeToken},
	} {
		if rec := doSessionRequest(t, h, http.MethodGet, eventTeamsPath(ev.ID), nil, tc.token, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s list teams status = %d", name, rec.Code)
		}
	}
	if rec := doSessionRequest(t, h, http.MethodGet, eventTeamsPath(ev.ID), nil, outsiderToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list teams status = %d, want 403", rec.Code)
	}
	// Authorization precedes existence: non-staff learn nothing about event ids.
	if rec := doSessionRequest(t, h, http.MethodGet, eventTeamsPath(999999), nil, outsiderToken, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list missing event teams status = %d, want 403", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodGet, eventTeamsPath(999999), nil, rootToken, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("root list missing event teams status = %d, want 404", rec.Code)
	}

	// Status changes: event admin/platform admin only, pending only, valid values only.
	patchPath := eventTeamPath(ev.ID, pending.ID)
	if rec := doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "approved"}, outsiderToken, outsiderCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider approve status = %d, want 403", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "approved"}, refereeToken, refereeCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("referee approve status = %d, want 403", rec.Code)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "pending"}, eventAdminToken, eventAdminCSRF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status value = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_status" {
		t.Fatalf("invalid status code = %q, want invalid_status", code)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "approved"}, eventAdminToken, eventAdminCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status = %d body = %s", rec.Code, rec.Body.String())
	}
	if approved := decodeTeam(t, rec); approved.Status != "approved" {
		t.Fatalf("approved team = %+v", approved)
	}
	stored, err := q.GetTeam(ctx, pending.ID)
	if err != nil {
		t.Fatalf("GetTeam after approve: %v", err)
	}
	if stored.Status != "approved" {
		t.Fatalf("stored status = %q, want approved", stored.Status)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "rejected"}, rootToken, rootCSRF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("reject approved team status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_not_pending" {
		t.Fatalf("reject approved team code = %q, want team_not_pending", code)
	}

	// Reject another pending team.
	rejected := createTeamJSON(t, h, bobToken, bobCSRF, ev.ID, "Second Team")
	rec = doSessionRequest(t, h, http.MethodPatch, eventTeamPath(ev.ID, rejected.ID), map[string]string{"status": "rejected"}, rootToken, rootCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject status = %d body = %s", rec.Code, rec.Body.String())
	}
	if got := decodeTeam(t, rec); got.Status != "rejected" {
		t.Fatalf("rejected team = %+v", got)
	}

	// A team from another event cannot be patched through this event's path.
	other := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Other Cup", "registration_mode": "invite",
	})
	foreign := createTeamJSON(t, h, carolToken, carolCSRF, other.ID, "Foreign")
	if rec := doSessionRequest(t, h, http.MethodPatch, eventTeamPath(ev.ID, foreign.ID), map[string]string{"status": "approved"}, rootToken, rootCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-event team patch status = %d, want 404", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, eventTeamPath(ev.ID, 999999), map[string]string{"status": "approved"}, rootToken, rootCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("missing team patch status = %d, want 404", rec.Code)
	}
	if rec := doSessionRequest(t, h, http.MethodPatch, eventTeamsPath(ev.ID)+"/not-a-number", map[string]string{"status": "approved"}, rootToken, rootCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed team id status = %d, want 400", rec.Code)
	}

	// Audit records the pending → approved / pending → rejected transitions.
	var approvedAudits, rejectedAudits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action='event.team_status_changed'
		   AND detail->>'from'='pending' AND detail->>'to'='approved'`, ev.ID).Scan(&approvedAudits); err != nil {
		t.Fatalf("query approve audit: %v", err)
	}
	if approvedAudits != 1 {
		t.Fatalf("approve audits = %d, want 1", approvedAudits)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action='event.team_status_changed'
		   AND detail->>'from'='pending' AND detail->>'to'='rejected'`, ev.ID).Scan(&rejectedAudits); err != nil {
		t.Fatalf("query reject audit: %v", err)
	}
	if rejectedAudits != 1 {
		t.Fatalf("reject audits = %d, want 1", rejectedAudits)
	}
}

func TestTeamConcurrentJoinOnlyOneTeamPerEvent(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, _ := newTestUserSession(t, pool, q, "bob", "user")
	carolToken, carolCSRF, carolID := newTestUserSession(t, pool, q, "carol", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Race Cup", "registration_mode": "invite",
	})
	first := createTeamJSON(t, h, aliceToken, aliceCSRF, ev.ID, "Alpha")
	second := createTeamJSON(t, h, bobToken, bobCSRF, ev.ID, "Bravo")

	results := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i, code := range []string{first.InviteCode, second.InviteCode} {
		wg.Add(1)
		go func(i int, code string) {
			defer wg.Done()
			results[i] = postJSONCSRF(t, h, "/api/teams/join", carolToken, carolCSRF, map[string]string{"invite_code": code})
		}(i, code)
	}
	wg.Wait()

	codes := map[int]int{}
	for _, rec := range results {
		codes[rec.Code]++
	}
	if codes[http.StatusCreated] != 1 || codes[http.StatusConflict] != 1 {
		t.Fatalf("concurrent join statuses = %v, want one 201 and one 409", codes)
	}
	for _, rec := range results {
		if rec.Code == http.StatusConflict {
			if code := errorCode(t, rec); code != "already_in_team" {
				t.Fatalf("concurrent conflict code = %q, want already_in_team", code)
			}
		}
	}
	var memberships int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM team_members WHERE event_id=$1 AND user_id=$2`, ev.ID, carolID).Scan(&memberships); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	if memberships != 1 {
		t.Fatalf("carol memberships = %d, want 1", memberships)
	}
}

func TestTeamConcurrentApprovalSingleWinner(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Race Approval", "registration_mode": "open_approval",
	})
	pending := createTeamJSON(t, h, aliceToken, aliceCSRF, ev.ID, "Pending Team")
	patchPath := eventTeamPath(ev.ID, pending.ID)

	// Approve and reject race for the same pending team: the WHERE status='pending'
	// guard in UpdatePendingTeamStatus must let exactly one of them win.
	statuses := []string{"approved", "rejected"}
	results := make([]*httptest.ResponseRecorder, len(statuses))
	var wg sync.WaitGroup
	for i, status := range statuses {
		wg.Add(1)
		go func(i int, status string) {
			defer wg.Done()
			results[i] = doSessionRequest(t, h, http.MethodPatch, patchPath,
				map[string]string{"status": status}, rootToken, rootCSRF)
		}(i, status)
	}
	wg.Wait()

	winners := 0
	losers := 0
	var winningStatus string
	for _, rec := range results {
		switch rec.Code {
		case http.StatusOK:
			winners++
			winningStatus = decodeTeam(t, rec).Status
		case http.StatusConflict:
			losers++
			if code := errorCode(t, rec); code != "team_not_pending" {
				t.Fatalf("concurrent loser code = %q, want team_not_pending", code)
			}
		default:
			t.Fatalf("concurrent approval status = %d body = %s", rec.Code, rec.Body.String())
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("concurrent approval = %d winners, %d losers, want 1/1", winners, losers)
	}
	stored, err := q.GetTeam(ctx, pending.ID)
	if err != nil {
		t.Fatalf("GetTeam after race: %v", err)
	}
	if stored.Status != winningStatus {
		t.Fatalf("stored status = %q, winner reported %q", stored.Status, winningStatus)
	}

	// Once settled, any further status change is a 409.
	rec := doSessionRequest(t, h, http.MethodPatch, patchPath, map[string]string{"status": "rejected"}, rootToken, rootCSRF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("post-race patch status = %d, want 409", rec.Code)
	}
	if code := errorCode(t, rec); code != "team_not_pending" {
		t.Fatalf("post-race patch code = %q, want team_not_pending", code)
	}

	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action='event.team_status_changed'`, ev.ID).Scan(&audits); err != nil {
		t.Fatalf("query status audits: %v", err)
	}
	if audits != 1 {
		t.Fatalf("event.team_status_changed audits = %d, want 1", audits)
	}
}

func TestTeamApprovalRequiresRegistration(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	ctx := context.Background()
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Freeze Cup", "registration_mode": "open_approval",
	})
	pending := createTeamJSON(t, h, aliceToken, aliceCSRF, ev.ID, "Pending Team")

	// The roster freezes once the event leaves registration: approving now must
	// not work, otherwise teams could join a contest that already started.
	if _, err := q.UpdateEventStatus(ctx, db.UpdateEventStatusParams{
		ID: ev.ID, Status: "ready", FromStatus: "registration",
	}); err != nil {
		t.Fatalf("force ready: %v", err)
	}
	rec := doSessionRequest(t, h, http.MethodPatch, eventTeamPath(ev.ID, pending.ID),
		map[string]string{"status": "approved"}, rootToken, rootCSRF)
	if rec.Code != http.StatusConflict {
		t.Fatalf("approve after ready status = %d body = %s, want 409", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "registration_not_open" {
		t.Fatalf("approve after ready code = %q, want registration_not_open", code)
	}
	stored, err := q.GetTeam(ctx, pending.ID)
	if err != nil {
		t.Fatalf("GetTeam after refused approval: %v", err)
	}
	if stored.Status != "pending" {
		t.Fatalf("team status after refused approval = %q, want pending", stored.Status)
	}
	var audits int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_logs WHERE event_id=$1 AND action='event.team_status_changed'`, ev.ID).Scan(&audits); err != nil {
		t.Fatalf("query status audits: %v", err)
	}
	if audits != 0 {
		t.Fatalf("refused approval wrote %d audits, want 0", audits)
	}
}
