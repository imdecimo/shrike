package httpapi

import (
	"sort"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	limiterMaxEntries = 10000
	limiterIdleTTL    = 10 * time.Minute
)

// keyedLimiter 按 key（登录场景为 IP 或 IP + 规范化用户名）维护独立的令牌桶。
// key 由请求内容派生，因此必须有硬上限：先清理空闲条目，再按最后使用时间
// 从旧到新淘汰，保证条目数确定收敛，攻击者无法靠不断更换 key 撑爆内存。
type keyedLimiter struct {
	mu      sync.Mutex
	entries map[string]*limiterEntry
	max     int
}

type limiterEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

func newKeyedLimiter() *keyedLimiter {
	return &keyedLimiter{entries: map[string]*limiterEntry{}, max: limiterMaxEntries}
}

func (l *keyedLimiter) Allow(key string, limit rate.Limit, burst int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e, ok := l.entries[key]
	if !ok {
		e = &limiterEntry{lim: rate.NewLimiter(limit, burst), seen: now}
		l.entries[key] = e
	}
	e.seen = now
	if l.max > 0 && len(l.entries) > l.max {
		l.evictLocked(now)
	}
	return e.lim.Allow()
}

func (l *keyedLimiter) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func (l *keyedLimiter) evictLocked(now time.Time) {
	for k, v := range l.entries {
		if now.Sub(v.seen) > limiterIdleTTL {
			delete(l.entries, k)
		}
	}
	// 一次淘汰到上限的 90%，把全表扫描摊薄；否则每次新增都要扫一遍。
	target := l.max - l.max/10
	if target < 1 {
		target = 1
	}
	if len(l.entries) <= target {
		return
	}
	type candidate struct {
		key  string
		seen time.Time
	}
	candidates := make([]candidate, 0, len(l.entries))
	for k, v := range l.entries {
		candidates = append(candidates, candidate{key: k, seen: v.seen})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].seen.Equal(candidates[j].seen) {
			return candidates[i].seen.Before(candidates[j].seen)
		}
		return candidates[i].key < candidates[j].key
	})
	for i := 0; len(l.entries) > target; i++ {
		delete(l.entries, candidates[i].key)
	}
}
