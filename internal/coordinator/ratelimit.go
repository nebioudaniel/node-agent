package coordinator

import (
	"errors"
	"sync"
	"time"
)

// RateLimiter tracks fixed-window counters per key. It is used to limit login
// attempts per IP address and per account email.
type RateLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	limit   int
	window  time.Duration
	windows map[string]*window
}

type window struct {
	count int
	reset time.Time
}

var ErrRateLimited = errors.New("too many attempts")

func NewRateLimiter(limit int, windowDur time.Duration) *RateLimiter {
	return &RateLimiter{
		now:     time.Now,
		limit:   limit,
		window:  windowDur,
		windows: make(map[string]*window),
	}
}

func (r *RateLimiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	w, ok := r.windows[key]
	if !ok || !now.Before(w.reset) {
		w = &window{reset: now.Add(r.window)}
		r.windows[key] = w
	}

	if w.count >= r.limit {
		return false, w.reset.Sub(now)
	}
	w.count++
	return true, 0
}

func (r *RateLimiter) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.windows = make(map[string]*window)
}

func (r *RateLimiter) SetNow(now func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
}
