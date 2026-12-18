package ffclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/testserver"
	"github.com/mananbatraa/feature-flag-service/sdk/go/ffclient"
)

// deadURL is a server address that refuses connections.
func deadURL(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.NotFoundHandler())
	u := s.URL
	s.Close()
	return u
}

func TestCacheFileSurvivesAServerOutage(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("dev")
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "checkout"}, nil)
	srv.Admin("POST", "/api/v1/flags/checkout/environments/dev/toggle", map[string]any{"enabled": true}, nil)
	path := filepath.Join(t.TempDir(), "flags.json")

	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: secret, Logger: quiet(), CacheFile: path, CacheWriteDelay: 10 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	if c.FromCache() {
		t.Fatal("a client that reached the server reports FromCache")
	}
	waitFor(t, "cache file", func() bool { _, err := os.Stat(path); return err == nil })

	// A live change is persisted too.
	srv.Admin("POST", "/api/v1/environments/dev/segments", map[string]any{"key": "beta"}, nil)
	waitFor(t, "segment in cache", func() bool {
		b, _ := os.ReadFile(path)
		var f struct {
			Ruleset eval.Ruleset `json:"ruleset"`
		}
		return json.Unmarshal(b, &f) == nil && f.Ruleset.Segments["beta"].Key == "beta"
	})
	c.Close()

	// The server is gone; a restarted process still serves the real rules.
	offline := ffclient.New(ffclient.Config{BaseURL: deadURL(t), SDKKey: secret, Logger: quiet(), CacheFile: path, InitialBackoff: time.Hour})
	defer offline.Close()
	if !offline.Initialized() || !offline.FromCache() {
		t.Fatal("client should initialize synchronously from the cache file")
	}
	if !offline.Bool("checkout", ffclient.User("u1"), false) {
		t.Fatal("cached ruleset not used: got the code default")
	}
	if err := offline.WaitForInitialization(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCacheFileForAnotherKeyOrCorruptIsIgnored(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("dev")
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "checkout"}, nil)
	path := filepath.Join(t.TempDir(), "flags.json")
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: secret, Logger: quiet(), CacheFile: path, CacheWriteDelay: time.Millisecond})
	waitFor(t, "cache file", func() bool { _, err := os.Stat(path); return err == nil })
	c.Close()

	other := ffclient.New(ffclient.Config{BaseURL: deadURL(t), SDKKey: "a-different-key", Logger: quiet(), CacheFile: path, InitialBackoff: time.Hour})
	if other.Initialized() {
		t.Fatal("cache written for another SDK key must not be served")
	}
	other.Close()

	if err := os.WriteFile(path, []byte(`{"ruleset": tru`), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := ffclient.New(ffclient.Config{BaseURL: deadURL(t), SDKKey: secret, Logger: quiet(), CacheFile: path, InitialBackoff: time.Hour})
	if corrupt.Initialized() {
		t.Fatal("corrupt cache must be ignored")
	}
	corrupt.Close()
	if b, _ := os.ReadFile(path); string(b) != `{"ruleset": tru` {
		t.Fatal("a client that never reached the server must not overwrite the cache")
	}
}

func TestNewFromFile(t *testing.T) {
	dir := t.TempDir()
	rs := eval.Ruleset{Environment: "dev", Version: 3, Flags: map[string]eval.Flag{
		"f": {Key: "f", Enabled: true, Variations: []eval.Variation{{Value: json.RawMessage(`"blue"`)}}, Fallthrough: eval.Serve{Variation: new(0)}},
	}}
	plain := filepath.Join(dir, "ruleset.json")
	b, _ := json.Marshal(rs)
	_ = os.WriteFile(plain, b, 0o600)
	wrapped := filepath.Join(dir, "cache.json")
	b, _ = json.Marshal(map[string]any{"keyFingerprint": "x", "ruleset": rs})
	_ = os.WriteFile(wrapped, b, 0o600)
	for _, p := range []string{plain, wrapped} {
		c, err := ffclient.NewFromFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.String("f", ffclient.User("u"), "red"); got != "blue" {
			t.Fatalf("%s: got %q", filepath.Base(p), got)
		}
		c.Close()
	}
	if _, err := ffclient.NewFromFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file: expected error")
	}
	_ = os.WriteFile(filepath.Join(dir, "bad.json"), []byte("[1,2]"), 0o600)
	if _, err := ffclient.NewFromFile(filepath.Join(dir, "bad.json")); err == nil {
		t.Fatal("non-ruleset file: expected error")
	}
}

func TestRetryAfterIsHonoured(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: "k", Logger: quiet(), InitialBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond})
	defer c.Close()
	waitFor(t, "first attempt", func() bool { return c.Err() != nil })
	if _, ok := errors.AsType[*ffclient.RateLimitedError](c.Err()); !ok {
		t.Fatalf("Err = %v, want *RateLimitedError", c.Err())
	}
	time.Sleep(150 * time.Millisecond)
	// One stream attempt plus one fallback fetch, then a 30s wait; with
	// a 5ms max backoff it would otherwise have retried dozens of times.
	if n := calls.Load(); n > 2 {
		t.Fatalf("client retried %d times despite Retry-After: 30", n)
	}
}
