package httpapi

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// keyedLimiter 按 key（登录场景为 IP + 规范化用户名）维护独立的令牌桶，
// 并顺手淘汰长时间未使用的条目，避免 key 无限增长。
type keyedLimiter struct {
	mu      sync.Mutex
	entries map[string]*limiterEntry
}

type limiterEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

func newKeyedLimiter() *keyedLimiter {
	return &keyedLimiter{entries: map[string]*limiterEntry{}}
}

func (l *keyedLimiter) Allow(key string, limit rate.Limit, burst int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e, ok := l.entries[key]
	if !ok {
		e = &limiterEntry{lim: rate.NewLimiter(limit, burst)}
		l.entries[key] = e
	}
	e.seen = now
	if len(l.entries) > 10000 {
		for k, v := range l.entries {
			if now.Sub(v.seen) > 10*time.Minute {
				delete(l.entries, k)
			}
		}
	}
	return e.lim.Allow()
}
