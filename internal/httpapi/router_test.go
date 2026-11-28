package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/decimo/awd-arena/internal/config"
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
