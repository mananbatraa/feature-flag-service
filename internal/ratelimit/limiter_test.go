package ratelimit

import (
	"sync"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock                   { return &clock{t: time.Unix(1_700_000_000, 0)} }

func TestBurstThenRefill(t *testing.T) {
	c := newClock()
	l := New(10, 5).WithClock(c.now)
	for i := range 5 {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("request %d within burst was rejected", i)
		}
	}
	ok, wait := l.Allow("k")
	if ok {
		t.Fatal("request past burst was allowed")
	}
	if wait <= 0 || wait > 100*time.Millisecond {
		t.Fatalf("wait = %v, want (0, 100ms]", wait)
	}
	c.advance(100 * time.Millisecond)
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("token did not refill after 1/rate")
	}
	if ok, _ := l.Allow("k"); ok {
		t.Fatal("only one token should have refilled")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	c := newClock()
	l := New(1, 1).WithClock(c.now)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("a rejected")
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("a allowed twice")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("b limited by a's bucket")
	}
}

func TestRefillCapsAtBurst(t *testing.T) {
	c := newClock()
	l := New(100, 3).WithClock(c.now)
	l.Allow("k")
	c.advance(time.Hour)
	n := 0
	for {
		if ok, _ := l.Allow("k"); !ok {
			break
		}
		n++
	}
	if n != 3 {
		t.Fatalf("allowed %d after a long idle, want burst 3", n)
	}
}

func TestDisabled(t *testing.T) {
	for _, l := range []*Limiter{nil, New(0, 1)} {
		if l.Enabled() {
			t.Fatal("limiter with rate 0 reports enabled")
		}
		for range 1000 {
			if ok, _ := l.Allow("k"); !ok {
				t.Fatal("disabled limiter rejected a request")
			}
		}
	}
}

func TestIdleBucketsAreSwept(t *testing.T) {
	c := newClock()
	l := New(10, 10).WithClock(c.now)
	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	if l.Len() != 3 {
		t.Fatalf("Len = %d, want 3", l.Len())
	}
	c.advance(time.Minute)
	l.Allow("d")
	if l.Len() != 1 {
		t.Fatalf("Len after idle sweep = %d, want 1", l.Len())
	}
}

func TestConcurrentAllowNeverExceedsBurst(t *testing.T) {
	c := newClock() // frozen clock: no refill, so exactly burst succeed
	l := New(1, 50).WithClock(c.now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if ok, _ := l.Allow("k"); ok {
					mu.Lock()
					allowed++
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if allowed != 50 {
		t.Fatalf("allowed %d of 200 concurrent requests, want exactly the burst (50)", allowed)
	}
}
