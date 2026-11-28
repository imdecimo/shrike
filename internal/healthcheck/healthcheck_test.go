package healthcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestURL(t *testing.T) {
	cases := map[string]struct {
		addr string
		want string
	}{
		"port only":     {":8080", "http://127.0.0.1:8080/readyz"},
		"ipv4 wildcard": {"0.0.0.0:8080", "http://127.0.0.1:8080/readyz"},
		"ipv6 wildcard": {"[::]:8080", "http://127.0.0.1:8080/readyz"},
		"loopback":      {"127.0.0.1:8080", "http://127.0.0.1:8080/readyz"},
		"hostname":      {"localhost:9090", "http://localhost:9090/readyz"},
		"ipv6 loopback": {"[::1]:8081", "http://[::1]:8081/readyz"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := URL(tc.addr)
			if err != nil {
				t.Fatalf("URL(%q) error = %v", tc.addr, err)
			}
			if got != tc.want {
				t.Fatalf("URL(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}

func TestURLRejectsInvalid(t *testing.T) {
	for _, addr := range []string{"", "8080", "not-an-addr", "127.0.0.1:"} {
		if got, err := URL(addr); err == nil {
			t.Fatalf("URL(%q) = %q, want error", addr, got)
		}
	}
}

func TestRun(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Errorf("path = %q, want /readyz", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	if err := Run(context.Background(), ok.URL+"/readyz"); err != nil {
		t.Fatalf("Run(ok) error = %v", err)
	}

	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer unhealthy.Close()
	if err := Run(context.Background(), unhealthy.URL+"/readyz"); err == nil {
		t.Fatalf("Run(503) returned nil, want error")
	}
}

func TestRunHonoursContext(t *testing.T) {
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer slow.Close()
	defer close(block)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := Run(ctx, slow.URL); err == nil {
		t.Fatalf("Run(slow) returned nil, want timeout error")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Run(slow) took %v, want context timeout well under the 3s request timeout", elapsed)
	}
}
