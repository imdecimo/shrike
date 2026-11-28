package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/shrike/internal/config"
)

func TestHealthz(t *testing.T) {
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != `{"status":"ok"}`+"\n" {
		t.Fatalf("body = %q", got)
	}
}

func TestReadyzWithoutPool(t *testing.T) {
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}})
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "db_unavailable" {
		t.Fatalf("error code = %q, want db_unavailable", body.Error.Code)
	}
}

func TestIsLongRunningAPI(t *testing.T) {
	cases := map[string]bool{
		"/api/admin/events/1/preflight":           true,
		"/api/admin/events/1/transition":          true,
		"/api/admin/events/1/gameboxes/reconcile": true,
		"/api/admin/gameboxes/1/reset":            true,
		"/api/admin/events/1/targets":             false,
		"/api/admin/events/1/gameboxes":           false,
		"/screen":                                 false,
	}
	for path, want := range cases {
		if got := isLongRunningAPI(path); got != want {
			t.Fatalf("isLongRunningAPI(%q) = %v, want %v", path, got, want)
		}
	}
}
