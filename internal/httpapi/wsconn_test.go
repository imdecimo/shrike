package httpapi

import (
	"net/http"
	"testing"
)

func TestConnTrackerCap(t *testing.T) {
	tr := newConnTracker()
	if !tr.acquire("user:1:7", 2) {
		t.Fatalf("first acquire should pass")
	}
	if !tr.acquire("user:1:7", 2) {
		t.Fatalf("second acquire should pass")
	}
	tr.release("user:1:7")
	if !tr.acquire("user:1:7", 2) {
		t.Fatalf("after release acquire should pass")
	}
	if tr.acquire("user:1:7", 2) {
		t.Fatalf("acquire over the cap should fail")
	}
	if !tr.acquire("screen:tok:7", 2) {
		t.Fatalf("different key must not share the cap")
	}
}

func TestOriginAllowed(t *testing.T) {
	req := func(origin string) *http.Request {
		r, _ := http.NewRequest("GET", "http://ctf.example/ws", nil)
		r.Host = "ctf.example"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	cases := []struct {
		origin string
		base   string
		want   bool
	}{
		{"", "", true},
		{"https://ctf.example", "", true},
		{"https://evil.example", "", false},
		{"null", "", false},
		{"https://public.example", "https://public.example", true},
		{"https://public.example:8443", "https://public.example", false},
	}
	for _, c := range cases {
		if got := originAllowed(req(c.origin), c.base); got != c.want {
			t.Fatalf("origin=%q base=%q got=%v want=%v", c.origin, c.base, got, c.want)
		}
	}
}
