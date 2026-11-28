package checker

import (
	"context"
	"sync"
)

// Limiter caps concurrent checker runs globally and per target.
type Limiter struct {
	global    chan struct{}
	perTarget sync.Map
	limit     int
}

// NewLimiter returns a limiter with a global cap and a per-target cap.
// Non-positive values fall back to 64 and 4.
func NewLimiter(global, perTarget int) *Limiter {
	if global <= 0 {
		global = 64
	}
	if perTarget <= 0 {
		perTarget = 4
	}
	return &Limiter{global: make(chan struct{}, global), limit: perTarget}
}

// Acquire blocks until both the per-target and global slots are held, or ctx
// ends. The returned release must be called exactly once.
func (l *Limiter) Acquire(ctx context.Context, targetID int64) (func(), error) {
	sem := l.targetSem(targetID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case l.global <- struct{}{}:
	case <-ctx.Done():
		<-sem
		return nil, ctx.Err()
	}
	return func() {
		<-l.global
		<-sem
	}, nil
}

func (l *Limiter) targetSem(targetID int64) chan struct{} {
	if v, ok := l.perTarget.Load(targetID); ok {
		return v.(chan struct{})
	}
	sem := make(chan struct{}, l.limit)
	actual, _ := l.perTarget.LoadOrStore(targetID, sem)
	return actual.(chan struct{})
}
