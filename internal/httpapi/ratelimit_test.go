package httpapi

import (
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
