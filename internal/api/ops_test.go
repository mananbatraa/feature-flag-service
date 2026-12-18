package api_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/api"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

func TestRequestID(t *testing.T) {
	e := newEnv(t, "")
	resp, _ := e.do("GET", "/healthz", "", nil)
	id := resp.Header.Get(api.RequestIDHeader)
	if len(id) != 24 {
		t.Fatalf("generated request id %q, want 24 hex chars", id)
	}
	resp2, _ := e.do("GET", "/healthz", "", nil)
	if resp2.Header.Get(api.RequestIDHeader) == id {
		t.Fatal("request ids repeat")
	}

	for in, keep := range map[string]bool{
		"trace-abc.123:4":       true,
		"has space":             false,
		"new\nline":             false,
		strings.Repeat("a", 65): false,
	} {
		req, _ := http.NewRequest("GET", e.srv.URL+"/healthz", nil)
		req.Header.Set(api.RequestIDHeader, in)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			if !keep {
				continue // the client itself refused the header value
			}
			t.Fatal(err)
		}
		resp.Body.Close()
		got := resp.Header.Get(api.RequestIDHeader)
		if keep && got != in {
			t.Errorf("valid id %q not echoed (got %q)", in, got)
		}
		if !keep && (got == in || got == "") {
			t.Errorf("invalid id %q: got %q, want a fresh id", in, got)
		}
	}
}

func TestSDKRateLimit(t *testing.T) {
	e := newEnvWith(t, func(c *api.Config) { c.SDKRateLimit, c.SDKRateBurst = 0.5, 3 })
	_, secret := e.sdkKey("dev")
	_, other := e.sdkKey("dev")
	for i := range 3 {
		if resp, b := e.do("GET", "/sdk/v1/ruleset", secret, nil); resp.StatusCode != 200 {
			t.Fatalf("request %d within burst: %d %s", i, resp.StatusCode, b)
		}
	}
	resp, b := e.do("POST", "/sdk/v1/evaluate", secret, `{"context":{"key":"u"}}`)
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(b), "rate_limited") {
		t.Fatalf("over the limit: %d %s", resp.StatusCode, b)
	}
	if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || ra < 1 || ra > 2 {
		t.Fatalf("Retry-After = %q, want 1-2 seconds at 0.5 req/s", resp.Header.Get("Retry-After"))
	}
	// Buckets are per key, and the admin API is never limited.
	if resp, _ := e.do("GET", "/sdk/v1/ruleset", other, nil); resp.StatusCode != 200 {
		t.Fatalf("second key limited by the first: %d", resp.StatusCode)
	}
	for range 5 {
		e.admin("GET", "/api/v1/flags", nil, 200)
	}
	// An invalid key is rejected before it can consume anyone's tokens.
	if resp, _ := e.do("GET", "/sdk/v1/ruleset", "nope", nil); resp.StatusCode != 401 {
		t.Fatalf("bad key: %d", resp.StatusCode)
	}
	e.wantMetric(`ffs_sdk_rate_limited_total{route="POST /sdk/v1/evaluate"} 1`)
}

func TestAdminEventsStream(t *testing.T) {
	e := newEnv(t, "")
	if resp, _ := e.do("GET", "/api/v1/events", "", nil); resp.StatusCode != 401 {
		t.Fatalf("events without a token: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	events := readEvents(t, resp.Body)
	if ev := next(t, events, true); ev.name != "ready" {
		t.Fatalf("first event %+v, want ready", ev)
	}

	change := func() store.Change {
		t.Helper()
		ev := next(t, events, true)
		var c store.Change
		if ev.name != "change" || json.Unmarshal([]byte(ev.data), &c) != nil {
			t.Fatalf("want a change event, got %+v", ev)
		}
		return c
	}
	// Creating a flag touches every environment; nobody has loaded any
	// ruleset, and the dashboard is still told.
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, 201)
	seen := map[string]bool{}
	for range 2 {
		c := change()
		if c.Kind != store.ChangeFlag || c.Key != "f" {
			t.Fatalf("flag create change: %+v", c)
		}
		seen[c.Env] = true
	}
	if !seen["dev"] || !seen["prod"] {
		t.Fatalf("expected a change per environment, saw %v", seen)
	}
	e.admin("POST", "/api/v1/flags/f/environments/prod/toggle", map[string]any{"enabled": true}, 200)
	if c := change(); c.Env != "prod" || c.Key != "f" {
		t.Fatalf("toggle change: %+v", c)
	}
	e.admin("POST", "/api/v1/environments/dev/segments", map[string]any{"key": "beta"}, 201)
	if c := change(); c.Kind != store.ChangeSegment || c.Key != "beta" || c.Env != "dev" {
		t.Fatalf("segment change: %+v", c)
	}
	e.wantMetric("ffs_admin_event_streams 1")

	resp.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for e.hub.WatcherCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := e.hub.WatcherCount(); n != 0 {
		t.Fatalf("watchers leaked after disconnect: %d", n)
	}
}

func TestStreamMetricsPerEnvironment(t *testing.T) {
	e := newEnv(t, "")
	_, dev := e.sdkKey("dev")
	req, _ := http.NewRequest("GET", e.srv.URL+"/sdk/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+dev)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ev := next(t, readEvents(t, resp.Body), true); ev.name != "put" {
		t.Fatalf("%+v", ev)
	}
	e.wantMetric(`ffs_sse_connections{env="dev"} 1`)
}

// wantMetric fails unless /metrics has a line equal to line.
func (e *env) wantMetric(line string) {
	e.t.Helper()
	_, body := e.do("GET", "/metrics", "", nil)
	name, _, _ := strings.Cut(line, " ")
	name, _, _ = strings.Cut(name, "{")
	var related []string
	for _, l := range strings.Split(string(body), "\n") {
		if l == line {
			return
		}
		if strings.HasPrefix(l, name) {
			related = append(related, l)
		}
	}
	e.t.Fatalf("metric line %q not found; have:\n%s", line, strings.Join(related, "\n"))
}
