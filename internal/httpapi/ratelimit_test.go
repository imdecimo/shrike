package httpapi

import (
	"strconv"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestLimiterAllowsThenBlocks(t *testing.T) {
	l := newKeyedLimiter()
	for i := 0; i < 10; i++ {
		if !l.Allow("k", rate.Limit(10.0/60.0), 10) {
			t.Fatalf("request %d should pass", i+1)
		}
	}
	if l.Allow("k", rate.Limit(10.0/60.0), 10) {
		t.Fatalf("11th request should be blocked")
	}
	if !l.Allow("other", rate.Limit(10.0/60.0), 10) {
		t.Fatalf("different key should pass")
	}
	_ = time.Second
}

func TestLimiterHardCap(t *testing.T) {
	l := &keyedLimiter{entries: map[string]*limiterEntry{}, max: 5}
	for i := 0; i < 50; i++ {
		l.Allow("k"+strconv.Itoa(i), rate.Limit(1), 1)
		if got := l.len(); got > 5 {
			t.Fatalf("after %d keys entries = %d, want <= 5", i+1, got)
		}
	}
	l.Allow("newest", rate.Limit(1), 1)
	if got := l.len(); got > 5 {
		t.Fatalf("entries = %d after cap overflow, want <= 5", got)
	}
	l.mu.Lock()
	_, kept := l.entries["newest"]
	l.mu.Unlock()
	if !kept {
		t.Fatalf("newest key was evicted instead of the oldest")
	}
}
