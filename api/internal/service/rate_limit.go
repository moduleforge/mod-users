package service

import (
	"container/list"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/moduleforge/mod-users/api/internal/clientip"
	"github.com/moduleforge/mod-users/api/internal/config"
)

// rateLimitWindow is the window of every auth rate limit: the per-host-session
// authorize limit, the per-client-IP handoff and token limits, the
// per-redemption-code handoff limit and the per-lineage refresh-failure limit.
const rateLimitWindow = time.Minute

// rateLimiterCapacity bounds the keys one limiter tracks at once. The
// authorize and refresh-failure keys exist only once a host session
// authenticated or a refresh token resolved; the client-IP and code keys can
// be attacker-chosen, so the bound is what keeps their stores finite. An entry
// also expires with its window.
const rateLimiterCapacity = 65536

// windowLimiter is an in-process fixed-window counter: at most limit counted
// events per key in each window. Its store is bounded: entries are ordered by
// window start, and when the store is full a new key evicts the entry with the
// earliest window start, so per-key limits keep applying to every tracked key
// and a full store never refuses a new one. Eviction takes constant time. An
// evicted key's counter restarts on its next event. It is per process; a host
// running several replicas admits up to limit events per replica.
type windowLimiter[K comparable] struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	cap     int
	entries map[K]*list.Element // value: *limiterWindow[K]
	order   *list.List          // front holds the earliest window start
	evicted int                 // entries evicted to make room
	now     func() time.Time
}

type limiterWindow[K comparable] struct {
	key   K
	start time.Time
	count int
}

func newWindowLimiter[K comparable](limit int, window time.Duration, capacity int) *windowLimiter[K] {
	return &windowLimiter[K]{
		limit: limit, window: window, cap: capacity,
		entries: make(map[K]*list.Element), order: list.New(), now: time.Now,
	}
}

// allow counts one event for key and reports whether it is within the limit,
// together with how long until the key's window resets. The delay is clamped
// to [1s, window] so it is always a usable Retry-After value. Every call
// counts, including the ones it refuses.
func (l *windowLimiter[K]) allow(key K) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var w *limiterWindow[K]
	if el, ok := l.entries[key]; ok {
		w = el.Value.(*limiterWindow[K])
		if now.Sub(w.start) >= l.window {
			w.start, w.count = now, 0
			l.order.MoveToBack(el)
		}
	} else {
		if l.cap > 0 && len(l.entries) >= l.cap {
			oldest := l.order.Front()
			delete(l.entries, oldest.Value.(*limiterWindow[K]).key)
			l.order.Remove(oldest)
			l.evicted++
		}
		w = &limiterWindow[K]{key: key, start: now}
		l.entries[key] = l.order.PushBack(w)
	}
	w.count++
	retryAfter = min(max(w.start.Add(l.window).Sub(now), time.Second), l.window)
	return w.count <= l.limit, retryAfter
}

// exhausted reports whether key has used its whole budget in the current
// window, without counting an event and without tracking a new key.
func (l *windowLimiter[K]) exhausted(key K) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.entries[key]
	if !ok {
		return false
	}
	w := el.Value.(*limiterWindow[K])
	return l.now().Sub(w.start) < l.window && w.count >= l.limit
}

// authRateLimits are the per-client-IP, per-redemption-code and per-lineage
// limits of POST /v1/auth/handoff and POST /v1/auth/token.
type authRateLimits struct {
	clientIP        *clientip.Resolver
	handoff         *windowLimiter[string]
	handoffCode     *windowLimiter[[sha256.Size]byte]
	token           *windowLimiter[string]
	refreshFailures *windowLimiter[uuid.UUID]
}

func newAuthRateLimits(cfg SessionConfig) authRateLimits {
	orDefault := func(n, def int) int {
		if n <= 0 {
			return def
		}
		return n
	}
	return authRateLimits{
		clientIP: clientip.New(cfg.TrustedProxies),
		handoff: newWindowLimiter[string](
			orDefault(cfg.HandoffRateLimit, config.DefaultHandoffRateLimit), rateLimitWindow, rateLimiterCapacity),
		handoffCode: newWindowLimiter[[sha256.Size]byte](
			orDefault(cfg.HandoffCodeRateLimit, config.DefaultHandoffCodeRateLimit), rateLimitWindow, rateLimiterCapacity),
		token: newWindowLimiter[string](
			orDefault(cfg.TokenRateLimit, config.DefaultTokenRateLimit), rateLimitWindow, rateLimiterCapacity),
		refreshFailures: newWindowLimiter[uuid.UUID](
			orDefault(cfg.RefreshFailureLimit, config.DefaultRefreshFailureLimit), rateLimitWindow, rateLimiterCapacity),
	}
}

// ClientIP returns the client address the per-client-IP limits of
// AllowHandoff and AllowToken key on: the connection peer, or, when the peer
// is one of AUTH_TRUSTED_PROXIES, the rightmost X-Forwarded-For address that
// is not a configured proxy (clientip.Resolver). The address is exact; the
// limits key an IPv6 client on its /64 prefix (clientip.LimitKey).
func (s *SessionService) ClientIP(r *http.Request) string {
	if s == nil {
		return clientip.New(nil).Resolve(r)
	}
	return s.limits.clientIP.Resolve(r)
}

// AllowHandoff counts one POST /v1/auth/handoff call from clientIP and
// reports whether the client (an IPv6 client keyed by its /64 prefix) is
// within AUTH_HANDOFF_RATE_LIMIT calls in the
// current one-minute window, with the time until its window resets (between
// one second and the window). Every call counts, refused ones included. A
// service without the limit refuses.
func (s *SessionService) AllowHandoff(clientIP string) (bool, time.Duration) {
	if s == nil || s.limits.handoff == nil {
		return false, rateLimitWindow
	}
	return s.limits.handoff.allow(clientip.LimitKey(clientIP))
}

// AllowHandoffCode counts one POST /v1/auth/handoff call naming code and
// reports whether the code is within AUTH_HANDOFF_CODE_RATE_LIMIT calls in
// the current one-minute window. The limiter keys on the code's SHA-256 and
// never holds the code. A refusal carries no delay: Retry-After reports only
// the caller's own client-IP limit. A service without the limit refuses.
func (s *SessionService) AllowHandoffCode(code string) bool {
	if s == nil || s.limits.handoffCode == nil {
		return false
	}
	ok, _ := s.limits.handoffCode.allow(sha256.Sum256([]byte(code)))
	return ok
}

// AllowToken counts one POST /v1/auth/token call from clientIP, whatever its
// grant type, and reports whether the client (an IPv6 client
// keyed by its /64 prefix) is within AUTH_TOKEN_RATE_LIMIT calls in the current one-minute window, with the time
// until its window resets (between one second and the window). Every call
// counts, refused ones included. A service without the limit refuses.
func (s *SessionService) AllowToken(clientIP string) (bool, time.Duration) {
	if s == nil || s.limits.token == nil {
		return false, rateLimitWindow
	}
	return s.limits.token.allow(clientip.LimitKey(clientIP))
}

// refreshLineageExhausted reports whether lineage has taken
// AUTH_REFRESH_FAILURE_LIMIT failed refreshes in the current window. A
// service without the limit refuses every lineage.
func (s *SessionService) refreshLineageExhausted(lineage uuid.UUID) bool {
	return s.limits.refreshFailures == nil || s.limits.refreshFailures.exhausted(lineage)
}

// recordRefreshFailure counts one failed refresh of lineage.
func (s *SessionService) recordRefreshFailure(lineage uuid.UUID) {
	if s.limits.refreshFailures != nil {
		s.limits.refreshFailures.allow(lineage)
	}
}
