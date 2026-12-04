package service

import (
	"container/list"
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
// most limit calls per session in each window. Its store is bounded: entries
// are ordered by window start, and when the store is full a new session evicts
// the entry with the earliest window start, so per-session limits keep applying
// to every tracked session and a full store never refuses a new one. Eviction
// takes constant time. An evicted session's counter restarts on its next call.
// It is per process; a host running several replicas admits up to limit calls
// per replica.
type sessionLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	cap     int
	entries map[int64]*list.Element // value: *limiterWindow
	order   *list.List              // front holds the earliest window start
	evicted int                     // entries evicted to make room
	now     func() time.Time
}

type limiterWindow struct {
	key   int64
	start time.Time
	count int
}

func newSessionLimiter(limit int, window time.Duration, capacity int) *sessionLimiter {
	return &sessionLimiter{
		limit: limit, window: window, cap: capacity,
		entries: make(map[int64]*list.Element), order: list.New(), now: time.Now,
	}
}

// allow counts one call for key and reports whether it is within the limit,
// together with how long until the key's window resets. The delay is clamped
// to [1s, window] so it is always a usable Retry-After value. Every call
// counts, including the ones it refuses.
func (l *sessionLimiter) allow(key int64) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var w *limiterWindow
	if el, ok := l.entries[key]; ok {
		w = el.Value.(*limiterWindow)
		if now.Sub(w.start) >= l.window {
			w.start, w.count = now, 0
			l.order.MoveToBack(el)
		}
	} else {
		if l.cap > 0 && len(l.entries) >= l.cap {
			oldest := l.order.Front()
			delete(l.entries, oldest.Value.(*limiterWindow).key)
			l.order.Remove(oldest)
			l.evicted++
		}
		w = &limiterWindow{key: key, start: now}
		l.entries[key] = l.order.PushBack(w)
	}
	w.count++
	retryAfter = min(max(w.start.Add(l.window).Sub(now), time.Second), l.window)
	return w.count <= l.limit, retryAfter
}
