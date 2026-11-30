package service

import (
	"sync"
	"time"
)

// authorizeWindow is the window of the per-host-session authorize limit.
const authorizeWindow = time.Minute

// authorizeLimiterCapacity bounds the sessions the authorize limiter tracks at
// once. Its keys are live host sessions that passed authentication, not
// attacker-chosen values, and an entry expires with its window.
const authorizeLimiterCapacity = 65536

// sessionLimiter is an in-process fixed-window counter keyed by session id: at
// most limit calls per session in each window. Its store is bounded: expired
// windows are swept when the store is full, and a new session is refused while
// every tracked window is still open (fail closed). It is per process; a host
// running several replicas admits up to limit calls per replica.
type sessionLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	cap     int
	entries map[int64]*limiterWindow
	now     func() time.Time
}

type limiterWindow struct {
	start time.Time
	count int
}

func newSessionLimiter(limit int, window time.Duration, capacity int) *sessionLimiter {
	return &sessionLimiter{
		limit: limit, window: window, cap: capacity,
		entries: make(map[int64]*limiterWindow), now: time.Now,
	}
}

// allow counts one call for key and reports whether it is within the limit.
// Every call counts, including the ones it refuses.
func (l *sessionLimiter) allow(key int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w, ok := l.entries[key]
	if ok && now.Sub(w.start) >= l.window {
		w.start, w.count = now, 0
	}
	if !ok {
		if len(l.entries) >= l.cap {
			l.sweep(now)
			if len(l.entries) >= l.cap {
				return false
			}
		}
		w = &limiterWindow{start: now}
		l.entries[key] = w
	}
	w.count++
	return w.count <= l.limit
}

// sweep drops every entry whose window has closed.
func (l *sessionLimiter) sweep(now time.Time) {
	for k, w := range l.entries {
		if now.Sub(w.start) >= l.window {
			delete(l.entries, k)
		}
	}
}
