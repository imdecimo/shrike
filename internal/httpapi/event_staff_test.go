package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/store/db"
)

type eventStaffJSON struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type eventStaffListJSON struct {
	Staff []eventStaffJSON `json:"staff"`
}

func eventStaffPath(eventID int64) string {
	return eventPath(eventID) + "/staff"
}

func eventStaffMemberPath(eventID, userID int64) string {
	return eventStaffPath(eventID) + "/" + strconv.FormatInt(userID, 10)
}

func decodeEventStaff(t *testing.T, rec *httptest.ResponseRecorder) eventStaffJSON {
	t.Helper()
	var row eventStaffJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
		t.Fatalf("decode staff row: %v body = %s", err, rec.Body.String())
	}
	return row
}

func decodeEventStaffList(t *testing.T, rec *httptest.ResponseRecorder) eventStaffListJSON {
	t.Helper()
	var list eventStaffListJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode staff list: %v body = %s", err, rec.Body.String())
	}
	return list
}

func TestEventStaffManagement(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, rootID := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, aliceID := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, bobID := newTestUserSession(t, pool, q, "bob", "user")
	outsiderToken, _, _ := newTestUserSession(t, pool, q, "outsider", "user")

	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Staffed"})
	staffPath := eventStaffPath(ev.ID)

	// Platform admin adds a referee.
	rec := postJSONCSRF(t, h, staffPath, rootToken, rootCSRF, map[string]string{"username": "alice", "role": "referee"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add staff status = %d body = %s", rec.Code, rec.Body.String())
	}
	row := decodeEventStaff(t, rec)
	if row.UserID != aliceID || row.Username != "alice" || row.Role != "referee" {
		t.Fatalf("added staff = %+v, want alice/referee/%d", row, aliceID)
	}
	storedRole, err := q.GetEventStaffRole(context.Background(), db.GetEventStaffRoleParams{EventID: ev.ID, UserID: aliceID})
	if err != nil {
		t.Fatalf("GetEventStaffRole: %v", err)
	}
	if storedRole != "referee" {
		t.Fatalf("stored role = %q, want referee", storedRole)
	}

	// Adding the same user again updates the role instead of duplicating.
	rec = postJSONCSRF(t, h, staffPath, rootToken, rootCSRF, map[string]string{"username": "alice", "role": "admin"})
	if rec.Code != http.StatusOK {
		t.Fatalf("update staff role status = %d body = %s", rec.Code, rec.Body.String())
	}
	row = decodeEventStaff(t, rec)
	if row.UserID != aliceID || row.Role != "admin" {
		t.Fatalf("updated staff = %+v, want alice/admin", row)
	}
	storedRole, err = q.GetEventStaffRole(context.Background(), db.GetEventStaffRoleParams{EventID: ev.ID, UserID: aliceID})
	if err != nil {
		t.Fatalf("GetEventStaffRole after update: %v", err)
	}
	if storedRole != "admin" {
		t.Fatalf("stored role after update = %q, want admin", storedRole)
	}
	var staffRows int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM event_staff WHERE event_id=$1`, ev.ID).Scan(&staffRows); err != nil {
		t.Fatalf("count event_staff: %v", err)
	}
	if staffRows != 1 {
		t.Fatalf("event_staff rows = %d, want 1 after upsert", staffRows)
	}

	// Second member: bob as referee.
	rec = postJSONCSRF(t, h, staffPath, rootToken, rootCSRF, map[string]string{"username": "bob", "role": "referee"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("add bob status = %d body = %s", rec.Code, rec.Body.String())
	}

	// Unknown user.
	rec = postJSONCSRF(t, h, staffPath, rootToken, rootCSRF, map[string]string{"username": "ghost", "role": "referee"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown user status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "user_not_found" {
		t.Fatalf("unknown user code = %q, want user_not_found", code)
	}

	// Invalid role.
	rec = postJSONCSRF(t, h, staffPath, rootToken, rootCSRF, map[string]string{"username": "outsider", "role": "owner"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid role status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "invalid_role" {
		t.Fatalf("invalid role code = %q, want invalid_role", code)
	}

	// Event staff cannot grant roles; only platform admins can.
	rec = postJSONCSRF(t, h, staffPath, aliceToken, aliceCSRF, map[string]string{"username": "outsider", "role": "referee"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("event admin add staff status = %d, want 403", rec.Code)
	}

	// Unknown event.
	missingEvent := int64(999999)
	rec = postJSONCSRF(t, h, eventStaffPath(missingEvent), rootToken, rootCSRF, map[string]string{"username": "alice", "role": "referee"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("add staff to missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("add staff to missing event code = %q, want event_not_found", code)
	}

	// Platform admin lists staff.
	rec = doSessionRequest(t, h, http.MethodGet, staffPath, nil, rootToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("root list staff status = %d body = %s", rec.Code, rec.Body.String())
	}
	list := decodeEventStaffList(t, rec)
	if len(list.Staff) != 2 {
		t.Fatalf("staff list = %+v, want 2 rows", list.Staff)
	}
	if list.Staff[0].Username != "alice" || list.Staff[0].Role != "admin" ||
		list.Staff[1].Username != "bob" || list.Staff[1].Role != "referee" {
		t.Fatalf("staff list = %+v, want alice/admin then bob/referee", list.Staff)
	}

	// Event staff (both admin and referee) can list their event's staff.
	for name, tc := range map[string]struct{ token, csrf string }{
		"event admin":   {aliceToken, aliceCSRF},
		"event referee": {bobToken, bobCSRF},
	} {
		rec = doSessionRequest(t, h, http.MethodGet, staffPath, nil, tc.token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s list staff status = %d body = %s", name, rec.Code, rec.Body.String())
		}
	}

	// Outsiders cannot list staff.
	rec = doSessionRequest(t, h, http.MethodGet, staffPath, nil, outsiderToken, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list staff status = %d, want 403", rec.Code)
	}

	// Unknown event for GET and DELETE.
	rec = doSessionRequest(t, h, http.MethodGet, eventStaffPath(missingEvent), nil, rootToken, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("list staff of missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("list staff of missing event code = %q, want event_not_found", code)
	}
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffMemberPath(missingEvent, aliceID), nil, rootToken, rootCSRF)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("remove staff from missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("remove staff from missing event code = %q, want event_not_found", code)
	}

	// Event staff still cannot remove staff.
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffMemberPath(ev.ID, bobID), nil, aliceToken, aliceCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("event admin remove staff status = %d, want 403", rec.Code)
	}

	// Platform admin removes a staff member.
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffMemberPath(ev.ID, aliceID), nil, rootToken, rootCSRF)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove staff status = %d body = %s", rec.Code, rec.Body.String())
	}
	if _, err := q.GetEventStaffRole(context.Background(), db.GetEventStaffRoleParams{EventID: ev.ID, UserID: aliceID}); err == nil {
		t.Fatalf("staff row still exists after delete")
	}
	// Removing again is a 404.
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffMemberPath(ev.ID, aliceID), nil, rootToken, rootCSRF)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second remove status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "staff_not_found" {
		t.Fatalf("second remove code = %q, want staff_not_found", code)
	}

	// Audit trail: one add per grant and one removal.
	var addAudits int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs
		 WHERE event_id=$1 AND action='event.staff_added' AND actor_user_id=$2
		   AND detail->>'role' IN ('referee','admin')`,
		ev.ID, rootID).Scan(&addAudits); err != nil {
		t.Fatalf("query staff audit: %v", err)
	}
	if addAudits != 3 {
		t.Fatalf("event.staff_added audits = %d, want 3", addAudits)
	}
	var removeAudits int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs
		 WHERE event_id=$1 AND action='event.staff_removed' AND actor_user_id=$2
		   AND detail->>'user_id' = $3`,
		ev.ID, rootID, strconv.FormatInt(aliceID, 10)).Scan(&removeAudits); err != nil {
		t.Fatalf("query staff removal audit: %v", err)
	}
	if removeAudits != 1 {
		t.Fatalf("event.staff_removed audits = %d, want 1", removeAudits)
	}
}

func TestEventStaffMissingEventOrder(t *testing.T) {
	pool, q, h := newEventTestServer(t)
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	outsiderToken, _, _ := newTestUserSession(t, pool, q, "outsider", "user")

	missingEvent := int64(999999)

	// Authorization comes first: a non-staff caller cannot use staff endpoints to
	// tell an existing event from a missing one.
	rec := doSessionRequest(t, h, http.MethodGet, eventStaffPath(missingEvent), nil, outsiderToken, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider list staff of missing event status = %d, want 403", rec.Code)
	}
	if code := errorCode(t, rec); code != "forbidden" {
		t.Fatalf("outsider list staff of missing event code = %q, want forbidden", code)
	}

	// Platform admins pass RBAC and only then learn the event is missing.
	rec = doSessionRequest(t, h, http.MethodGet, eventStaffPath(missingEvent), nil, rootToken, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("root list staff of missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("root list staff of missing event code = %q, want event_not_found", code)
	}

	// DELETE resolves the event before the URL user id, so a malformed id on a
	// missing event is still event_not_found.
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffPath(missingEvent)+"/not-a-number", nil, rootToken, rootCSRF)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete malformed staff id on missing event status = %d, want 404", rec.Code)
	}
	if code := errorCode(t, rec); code != "event_not_found" {
		t.Fatalf("delete malformed staff id on missing event code = %q, want event_not_found", code)
	}

	// On a real event the user id is validated normally.
	ev := createTestEvent(t, h, rootToken, rootCSRF, map[string]any{"name": "Ordered"})
	rec = doSessionRequest(t, h, http.MethodDelete, eventStaffPath(ev.ID)+"/not-a-number", nil, rootToken, rootCSRF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete malformed staff id status = %d, want 400", rec.Code)
	}
	if code := errorCode(t, rec); code != "bad_user_id" {
		t.Fatalf("delete malformed staff id code = %q, want bad_user_id", code)
	}
}
