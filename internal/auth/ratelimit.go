package auth

import (
	"context"
	"sync"
	"time"
)

// limiter is a per-IP fixed-window counter guarding the unauthenticated
// endpoints.
//
// A fixed window rather than a token bucket because the thing being limited is
// human: a person mistyping a password wants a handful of attempts a minute,
// and the burst smoothing a bucket buys is irrelevant at that scale. The window
// is also trivially explainable in an error message, which a bucket is not.
//
// Deliberately per-process. Two replicas mean two budgets, so the effective
// limit scales with replica count — acceptable, because this exists to stop
// scripted guessing and CPU exhaustion from one source, not to enforce an exact
// quota. A shared counter would mean Redis, and a login path that fails when
// Redis is down is worse than one that occasionally allows twice the attempts.
type limiter struct {
	mu      sync.Mutex
	counts  map[string]*window
	limit   int
	period  time.Duration
	stopped bool
}

type window struct {
	count int
	reset time.Time
}

func newLimiter(limit int, period time.Duration) *limiter {
	return &limiter{
		counts: make(map[string]*window),
		limit:  limit,
		period: period,
	}
}

// allow records an attempt and reports whether it is within budget. It also
// returns how long until the window resets, so the caller can say so rather
// than making the person guess.
func (l *limiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	w, ok := l.counts[key]
	if !ok || now.After(w.reset) {
		l.counts[key] = &window{count: 1, reset: now.Add(l.period)}
		return true, 0
	}
	w.count++
	if w.count > l.limit {
		return false, time.Until(w.reset)
	}
	return true, 0
}

// janitor drops expired windows so the map does not grow with every IP that
// ever touched the service.
//
// The ticker re-arms independently of the sweep. A version that slept
// after doing the work would stop ticking the moment the work took longer than
// expected — and the sweep holding a lock is exactly the case where it might.
func (l *limiter) janitor(ctx context.Context) {
	t := time.NewTicker(l.period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.sweep(time.Now())
		}
	}
}

func (l *limiter) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, w := range l.counts {
		if now.After(w.reset) {
			delete(l.counts, k)
		}
	}
}
