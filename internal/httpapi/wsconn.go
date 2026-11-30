package httpapi

import (
	"net/http"
	"net/url"
	"sync"
)

// connTracker counts live WebSocket connections per (principal, event) key so a
// single account or screen cannot exhaust the server's sockets.
type connTracker struct {
	mu     sync.Mutex
	counts map[string]int
}

func newConnTracker() *connTracker {
	return &connTracker{counts: map[string]int{}}
}

func (t *connTracker) acquire(key string, max int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts[key] >= max {
		return false
	}
	t.counts[key]++
	return true
}

func (t *connTracker) release(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts[key] <= 1 {
		delete(t.counts, key)
		return
	}
	t.counts[key]--
}

// originAllowed accepts same-origin browser handshakes and clients that send no
// Origin header at all (non-browser tools). The host of PUBLIC_BASE_URL is also
// trusted so a reverse-proxied console keeps working.
func originAllowed(r *http.Request, publicBaseURL string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	if publicBaseURL == "" {
		return false
	}
	base, err := url.Parse(publicBaseURL)
	if err != nil {
		return false
	}
	return base.Host == u.Host
}
