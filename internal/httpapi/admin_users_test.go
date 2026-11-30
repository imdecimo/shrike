package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/decimo/shrike/internal/auth"
	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func doSessionRequest(t *testing.T, h http.Handler, method, path string, body any, token, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		req = httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAdminUsersRequireRole(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "member", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	raw, _ := json.Marshal(map[string]string{"username": "newuser", "password": "a-long-password", "role": "user"})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestAdminCreatesUserAndResetsPassword(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	createBody, _ := json.Marshal(map[string]string{
		"username": "alice", "password": "alice-password-123", "role": "user",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", bytes.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}

	resetBody, _ := json.Marshal(map[string]string{"new_password": "reset-password-456"})
	req = httptest.NewRequest(http.MethodPost, "/api/admin/users/2/reset-password", bytes.NewReader(resetBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}

	alice, err := q.GetUserByID(context.Background(), 2)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	ok, _ := auth.VerifyPassword(alice.PasswordHash, "reset-password-456")
	if !ok {
		t.Fatalf("password not reset")
	}
}

func TestAdminCreateUserDuplicateUsername(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	body := map[string]string{"username": "alice", "password": "alice-password-123", "role": "user"}
	if rec := doSessionRequest(t, h, http.MethodPost, "/api/admin/users", body, token, csrf); rec.Code != http.StatusCreated {
		t.Fatalf("first create status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec := doSessionRequest(t, h, http.MethodPost, "/api/admin/users", body, token, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "username_taken" {
		t.Fatalf("error code = %q, want username_taken", code)
	}
}

func TestAdminCreateUserValidation(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	cases := []struct {
		name string
		body map[string]string
		code string
	}{
		{"bad role", map[string]string{"username": "alice", "password": "alice-password-123", "role": "superuser"}, "invalid_role"},
		{"empty role", map[string]string{"username": "alice", "password": "alice-password-123"}, "invalid_role"},
		{"bad username", map[string]string{"username": "a", "password": "alice-password-123", "role": "user"}, "invalid_username"},
		{"short password", map[string]string{"username": "alice", "password": "short", "role": "user"}, "invalid_password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doSessionRequest(t, h, http.MethodPost, "/api/admin/users", tc.body, token, csrf)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			if code := errorCode(t, rec); code != tc.code {
				t.Fatalf("error code = %q, want %q", code, tc.code)
			}
		})
	}
}

func TestAdminCannotDisableLastAdmin(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, rootID := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	path := "/api/admin/users/" + strconv.FormatInt(rootID, 10)
	rec := doSessionRequest(t, h, http.MethodPatch, path, map[string]bool{"disabled": true}, token, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec); code != "last_admin" {
		t.Fatalf("error code = %q, want last_admin", code)
	}

	if _, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "root2", PasswordHash: "hash", GlobalRole: "platform_admin",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rec = doSessionRequest(t, h, http.MethodPatch, path, map[string]bool{"disabled": true}, token, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	root, err := q.GetUserByID(context.Background(), rootID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if !root.Disabled {
		t.Fatalf("root.Disabled = false, want true")
	}
}

func TestAdminPatchRequiresDisabledField(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	user, err := q.CreateUser(context.Background(), db.CreateUserParams{
		Username: "alice", PasswordHash: "hash", GlobalRole: "user",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	path := "/api/admin/users/" + strconv.FormatInt(user.ID, 10)
	for _, body := range []any{map[string]string{}, map[string]string{"disabled": "yes"}} {
		rec := doSessionRequest(t, h, http.MethodPatch, path, body, token, csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %v: status = %d body = %s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminResetPasswordDeletesTargetSessions(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	adminToken, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	targetToken, _, targetID := newTestUserSession(t, pool, q, "alice", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	path := "/api/admin/users/" + strconv.FormatInt(targetID, 10) + "/reset-password"
	rec := doSessionRequest(t, h, http.MethodPost, path, map[string]string{"new_password": "reset-password-456"}, adminToken, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}

	if _, err := q.GetSession(context.Background(), auth.HashToken(targetToken)); err == nil {
		t.Fatalf("target session still valid after admin password reset")
	}

	rec = doSessionRequest(t, h, http.MethodPost, path, map[string]string{"new_password": "short"}, adminToken, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short password status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestAdminUnknownUser(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	rec := doSessionRequest(t, h, http.MethodPatch, "/api/admin/users/999", map[string]bool{"disabled": true}, token, csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodPost, "/api/admin/users/999/reset-password", map[string]string{"new_password": "reset-password-456"}, token, csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func TestAdminWritesAuditRows(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, rootID := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	if rec := doSessionRequest(t, h, http.MethodPost, "/api/admin/users",
		map[string]string{"username": "alice", "password": "alice-password-123", "role": "user"}, token, csrf); rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	alice, err := q.GetUserByUsername(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	path := "/api/admin/users/" + strconv.FormatInt(alice.ID, 10)
	if rec := doSessionRequest(t, h, http.MethodPatch, path, map[string]bool{"disabled": true}, token, csrf); rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body = %s", rec.Code, rec.Body.String())
	}
	if rec := doSessionRequest(t, h, http.MethodPost, path+"/reset-password",
		map[string]string{"new_password": "reset-password-456"}, token, csrf); rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d body = %s", rec.Code, rec.Body.String())
	}

	rows, err := pool.Query(context.Background(),
		`SELECT action, actor_user_id, target_id FROM audit_logs WHERE action LIKE 'admin.user.%' ORDER BY id`)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var (
			action  string
			actorID *int64
			target  *string
		)
		if err := rows.Scan(&action, &actorID, &target); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		if actorID == nil || *actorID != rootID {
			t.Fatalf("action %s actor = %v, want %d", action, actorID, rootID)
		}
		if target == nil || *target != strconv.FormatInt(alice.ID, 10) {
			t.Fatalf("action %s target = %v, want %d", action, target, alice.ID)
		}
		actions = append(actions, action)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	want := []string{"admin.user.created", "admin.user.disabled_changed", "admin.user.password_reset"}
	if len(actions) != len(want) {
		t.Fatalf("audit actions = %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("audit actions = %v, want %v", actions, want)
		}
	}
}

func TestAdminListsUsers(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	token, csrf, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, Pool: pool, Queries: q})

	body := map[string]string{"username": "alice", "password": "alice-password-123", "role": "user"}
	if rec := doSessionRequest(t, h, http.MethodPost, "/api/admin/users", body, token, csrf); rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}

	rec := doSessionRequest(t, h, http.MethodGet, "/api/admin/users", nil, token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Users []struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
			Disabled bool   `json:"disabled"`
		} `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(resp.Users) != 2 {
		t.Fatalf("users = %+v, want root and alice", resp.Users)
	}
	seen := map[string]string{}
	for _, u := range resp.Users {
		seen[u.Username] = u.Role
	}
	if seen["root"] != "platform_admin" || seen["alice"] != "user" {
		t.Fatalf("roles = %+v", seen)
	}

	memberToken, memberCSRF, _ := newTestUserSession(t, pool, q, "member", "user")
	if rec := doSessionRequest(t, h, http.MethodGet, "/api/admin/users", nil, memberToken, memberCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin list status = %d, want 403", rec.Code)
	}
}
