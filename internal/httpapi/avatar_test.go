package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/decimo/shrike/internal/config"
	"github.com/decimo/shrike/internal/preflight"
	"github.com/decimo/shrike/internal/store/db"
	"github.com/decimo/shrike/internal/store/storetest"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newMultipartRequest(t *testing.T, method, path string, name string, raw []byte, token, csrf string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	}
	return req
}

func doMultipartRequest(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAvatarRequiresSession(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: t.TempDir()}, Pool: pool, Queries: q})
	body := newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "avatar.png", pngBytes(t, 64, 64), "", "")
	rec := doMultipartRequest(t, h, body)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestAvatarUploadAndDelete(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	token, csrf, userID := newTestUserSession(t, pool, q, "alice", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: dir}, Pool: pool, Queries: q})

	rec := doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "a.png", pngBytes(t, 64, 64), token, csrf))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	var up struct {
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if up.AvatarURL == "" {
		t.Fatal("missing avatar_url")
	}
	if !strings.HasPrefix(up.AvatarURL, "/uploads/avatars/") {
		t.Fatalf("avatar_url = %q", up.AvatarURL)
	}
	if _, err := os.Stat(filepath.Join(dir, "avatars", filepath.Base(up.AvatarURL))); err != nil {
		t.Fatalf("file missing: %v", err)
	}
	me := doSessionRequest(t, h, http.MethodGet, "/api/auth/me", nil, token, "")
	if !strings.Contains(me.Body.String(), filepath.Base(up.AvatarURL)) {
		t.Fatalf("me missing avatar: %s", me.Body.String())
	}
	rec = doSessionRequest(t, h, http.MethodDelete, "/api/account/avatar", nil, token, csrf)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	user, err := q.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if user.AvatarPath.Valid {
		t.Fatalf("avatar_path still set: %+v", user.AvatarPath)
	}
	if _, err := os.Stat(filepath.Join(dir, "avatars", filepath.Base(up.AvatarURL))); !os.IsNotExist(err) {
		t.Fatalf("avatar file still exists: %v", err)
	}
}

func TestAvatarUploadRejectsUnsupportedKeepsOld(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	token, csrf, userID := newTestUserSession(t, pool, q, "bob", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: dir}, Pool: pool, Queries: q})

	rec := doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "a.png", pngBytes(t, 64, 64), token, csrf))
	if rec.Code != http.StatusCreated {
		t.Fatalf("initial upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	old, err := q.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if !old.AvatarPath.Valid {
		t.Fatal("avatar_path not set after upload")
	}

	rec = doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "bad.txt", []byte("not an image"), token, csrf))
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("reject status = %d body = %s", rec.Code, rec.Body.String())
	}
	after, err := q.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AvatarPath.String != old.AvatarPath.String {
		t.Fatalf("avatar_path changed on failure: %q -> %q", old.AvatarPath.String, after.AvatarPath.String)
	}
	if _, err := os.Stat(filepath.Join(dir, old.AvatarPath.String)); err != nil {
		t.Fatalf("old avatar file missing: %v", err)
	}
}

func TestAvatarUploadReplacesAndRemovesOldFile(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	token, csrf, userID := newTestUserSession(t, pool, q, "carol", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: dir}, Pool: pool, Queries: q})

	rec := doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "one.png", pngBytes(t, 64, 64), token, csrf))
	if rec.Code != http.StatusCreated {
		t.Fatalf("first upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	first, err := q.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}

	rec = doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "two.png", pngBytes(t, 128, 128), token, csrf))
	if rec.Code != http.StatusCreated {
		t.Fatalf("second upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	second, err := q.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if second.AvatarPath.String == first.AvatarPath.String {
		t.Fatalf("avatar_path did not change: %q", second.AvatarPath.String)
	}
	if _, err := os.Stat(filepath.Join(dir, first.AvatarPath.String)); !os.IsNotExist(err) {
		t.Fatalf("old avatar file not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, second.AvatarPath.String)); err != nil {
		t.Fatalf("new avatar file missing: %v", err)
	}
}

func TestUploadsStaticServesFilesWithoutListing(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	token, csrf, _ := newTestUserSession(t, pool, q, "dave", "user")
	h := New(Deps{Cfg: config.Config{AppEnv: "development", UploadDir: dir}, Pool: pool, Queries: q})

	rec := doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "a.png", pngBytes(t, 64, 64), token, csrf))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	var up struct {
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatal(err)
	}

	got := doSessionRequest(t, h, http.MethodGet, up.AvatarURL, nil, "", "")
	if got.Code != http.StatusOK {
		t.Fatalf("static status = %d, want 200", got.Code)
	}
	if got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if got.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("content-type = %q, want image/png", got.Header().Get("Content-Type"))
	}

	for _, path := range []string{"/uploads/", "/uploads/avatars/"} {
		dirRec := doSessionRequest(t, h, http.MethodGet, path, nil, "", "")
		if dirRec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, dirRec.Code)
		}
	}
}

func TestAvatarAppearsInTeamAndUserLists(t *testing.T) {
	pool := storetest.NewDB(t)
	q := db.New(pool)
	dir := t.TempDir()
	h := New(Deps{
		Cfg:     config.Config{AppEnv: "development", PublicHost: "127.0.0.1", UploadDir: dir},
		Pool:    pool,
		Queries: q,
		Preflight: preflight.Runner{
			Queries: q, PublicHost: "127.0.0.1",
			ValidateTarget: func(db.Target) []preflight.FieldError { return nil },
		},
	})
	rootToken, rootCSRF, _ := newTestUserSession(t, pool, q, "root", "platform_admin")
	aliceToken, aliceCSRF, _ := newTestUserSession(t, pool, q, "alice", "user")
	bobToken, bobCSRF, _ := newTestUserSession(t, pool, q, "bob", "user")

	ev := createRegistrationEvent(t, h, rootToken, rootCSRF, map[string]any{
		"name": "Avatar Cup", "registration_mode": "invite",
	})

	rec := doMultipartRequest(t, h, newMultipartRequest(t, http.MethodPost, "/api/account/avatar", "a.png", pngBytes(t, 64, 64), aliceToken, aliceCSRF))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d body = %s", rec.Code, rec.Body.String())
	}
	var up struct {
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if !strings.HasPrefix(up.AvatarURL, "/uploads/avatars/") {
		t.Fatalf("avatar_url = %q", up.AvatarURL)
	}

	team := createTeamJSON(t, h, aliceToken, aliceCSRF, ev.ID, "Alpha")
	if rec := postJSONCSRF(t, h, "/api/teams/join", bobToken, bobCSRF, map[string]string{"invite_code": team.InviteCode}); rec.Code != http.StatusCreated {
		t.Fatalf("join status = %d body = %s", rec.Code, rec.Body.String())
	}

	// RawMessage distinguishes a present null from a missing key.
	type listEntry struct {
		Username  string          `json:"username"`
		AvatarURL json.RawMessage `json:"avatar_url"`
	}
	checkEntries := func(label string, entries []listEntry) {
		t.Helper()
		seen := map[string]string{}
		for _, e := range entries {
			seen[e.Username] = string(e.AvatarURL)
		}
		if got := seen["alice"]; got != strconv.Quote(up.AvatarURL) {
			t.Fatalf("%s alice avatar_url = %s, want %s", label, got, up.AvatarURL)
		}
		if got, ok := seen["bob"]; !ok || got != "null" {
			t.Fatalf("%s bob avatar_url = %q (present = %v), want null", label, got, ok)
		}
	}

	rec = doSessionRequest(t, h, http.MethodGet, teamMembersPath(team.ID), nil, aliceToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("members status = %d body = %s", rec.Code, rec.Body.String())
	}
	var members struct {
		Members []listEntry `json:"members"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &members); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	checkEntries("members", members.Members)

	rec = doSessionRequest(t, h, http.MethodGet, "/api/admin/users", nil, rootToken, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin users status = %d body = %s", rec.Code, rec.Body.String())
	}
	var users struct {
		Users []listEntry `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	checkEntries("admin users", users.Users)
}
