package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/decimo/awd-arena/internal/config"
)

func TestClientIP(t *testing.T) {
	cases := map[string]struct {
		trust  bool
		remote string
		xff    []string
		realIP string
		want   string
	}{
		"trust off uses remote addr": {
			remote: "203.0.113.7:4321",
			xff:    []string{"198.51.100.1, 10.0.0.1"},
			want:   "203.0.113.7",
		},
		"trust off ignores x-real-ip": {
			remote: "203.0.113.7:4321",
			realIP: "198.51.100.9",
			want:   "203.0.113.7",
		},
		"trust off keeps bare remote addr": {
			remote: "203.0.113.8",
			want:   "203.0.113.8",
		},
		"trust on takes rightmost forwarded hop": {
			trust:  true,
			remote: "172.16.0.2:9999",
			xff:    []string{"198.51.100.1, 10.0.0.1", "172.16.0.42"},
			want:   "172.16.0.42",
		},
		"trust on ignores x-real-ip": {
			trust:  true,
			remote: "172.16.0.2:9999",
			xff:    []string{"203.0.113.50"},
			realIP: "198.51.100.9",
			want:   "203.0.113.50",
		},
		"trust on keeps ipv6": {
			trust:  true,
			remote: "172.16.0.2:9999",
			xff:    []string{"2001:db8::1"},
			want:   "2001:db8::1",
		},
		"trust on falls back on garbage": {
			trust:  true,
			remote: "172.16.0.2:9999",
			xff:    []string{"not-an-ip, also-bad"},
			want:   "172.16.0.2",
		},
		"trust on falls back without forwarded header": {
			trust:  true,
			remote: "172.16.0.2:9999",
			realIP: "198.51.100.9",
			want:   "172.16.0.2",
		},
		"trust on skips invalid trailing entries": {
			trust:  true,
			remote: "172.16.0.2:9999",
			xff:    []string{"198.51.100.9, bogus"},
			want:   "198.51.100.9",
		},
		"trust off keeps ipv6 remote": {
			remote: "[2001:db8::1]:443",
			want:   "2001:db8::1",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := &Handlers{cfg: config.Config{TrustProxy: tc.trust}}
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if got := h.clientIP(req); got != tc.want {
				t.Fatalf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientIPIgnoresTrueClientIP(t *testing.T) {
	h := &Handlers{cfg: config.Config{TrustProxy: true}}
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "172.16.0.2:9999"
	req.Header.Set("True-Client-IP", "198.51.100.9")
	if got := h.clientIP(req); got != "172.16.0.2" {
		t.Fatalf("clientIP = %q, want 172.16.0.2 (True-Client-IP must be ignored)", got)
	}
}
