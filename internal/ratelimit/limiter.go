// Package ratelimit is a keyed token-bucket limiter used to protect the SDK
// endpoints from a misbehaving client (for example a server-side SDK
// evaluating over HTTP in a hot loop, or a reconnect storm).
package ratelimit

import (
	"math"
	"sync"
	"time"
)

// Limiter holds one token bucket per key. Buckets idle for longer than it
// takes them to refill are forgotten, so memory is bounded by the number of
// keys active within that window.
type Limiter struct {
	rate  float64 // tokens per second
	burst float64
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	sweepAt time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns a limiter allowing rate requests per second per key with the
// given burst. A rate <= 0 disables limiting (Allow always succeeds).
func New(rate float64, burst int) *Limiter {
	if burst < 1 {
		burst = 1
	}
	return &Limiter{rate: rate, burst: float64(burst), now: time.Now, buckets: map[string]*bucket{}}
}

// WithClock replaces the time source (tests).
func (l *Limiter) WithClock(now func() time.Time) *Limiter {
	l.now = now
	return l
}

// Enabled reports whether the limiter limits anything.
func (l *Limiter) Enabled() bool { return l != nil && l.rate > 0 }

// Allow takes one token from key's bucket. When the bucket is empty it
// returns false and how long until a token is available.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	if !l.Enabled() {
		return true, 0
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(now)
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if el := now.Sub(b.last).Seconds(); el > 0 {
		b.tokens = math.Min(l.burst, b.tokens+el*l.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	return false, wait
}

// fullAfter is how long an untouched bucket takes to refill completely;
// after that it is indistinguishable from a new one and can be dropped.
func (l *Limiter) fullAfter() time.Duration {
	return time.Duration(l.burst/l.rate*float64(time.Second)) + time.Second
}

func (l *Limiter) sweep(now time.Time) {
	if now.Before(l.sweepAt) {
		return
	}
	idle := l.fullAfter()
	for k, b := range l.buckets {
		if now.Sub(b.last) > idle {
			delete(l.buckets, k)
		}
	}
	l.sweepAt = now.Add(idle)
}

// Len returns the number of tracked keys (tests, metrics).
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
