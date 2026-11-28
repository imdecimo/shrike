package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/decimo/awd-arena/internal/config"
)

func TestSPAFallbackAndAPI404(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html>app</html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, WebFS: fsys})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("SPA route: %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("api 404 status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("api 404 content-type = %q", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("api 404 is not JSON: %v", err)
	}
}

func TestSPABoundaries(t *testing.T) {
	fsys := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>app</html>")}}
	h := New(Deps{Cfg: config.Config{AppEnv: "development"}, WebFS: fsys})

	cases := []struct {
		path      string
		status    int
		wantJSON  bool
		wantIndex bool
	}{
		{path: "/api", status: http.StatusNotFound, wantJSON: true},
		{path: "/api/", status: http.StatusNotFound, wantJSON: true},
		{path: "/assets/missing.js", status: http.StatusNotFound},
		{path: "/", status: http.StatusOK, wantIndex: true},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			ct := rec.Header().Get("Content-Type")
			if tc.wantJSON && !strings.Contains(ct, "application/json") {
				t.Fatalf("content-type = %q, want JSON", ct)
			}
			if !tc.wantJSON && !tc.wantIndex && strings.Contains(ct, "text/html") {
				t.Fatalf("missing asset fell back to HTML: %q", ct)
			}
			if tc.wantIndex && !strings.Contains(rec.Body.String(), "app") {
				t.Fatalf("body = %q, want index", rec.Body.String())
			}
		})
	}
}
