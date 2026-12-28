package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/api"
	"github.com/mananbatraa/feature-flag-service/internal/metrics"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/stream"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

const adminToken = "test-admin-token-0123456789"

type env struct {
	t   *testing.T
	srv *httptest.Server
	hub *stream.Hub
	rec *usage.Recorder
}

func newEnv(t *testing.T, static string) *env {
	t.Helper()
	return newEnvWith(t, func(c *api.Config) { c.StaticDir = static })
}

func newEnvWith(t *testing.T, configure func(*api.Config)) *env {
	t.Helper()
	st := store.NewMemory()
	svc := service.New(st)
	ctx, cancel := context.WithCancel(context.Background())
	if err := svc.Bootstrap(ctx, []string{"dev", "prod"}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	m := metrics.New()
	hub := stream.NewHub(svc, log, 64, m.HubMetrics())
	done := make(chan struct{})
	go func() { hub.Run(ctx, st); close(done) }()
	cfg := api.Config{
		AdminTokens: map[string]string{adminToken: "tester"},
		Heartbeat:   50 * time.Millisecond,
		CORSOrigins: []string{"http://localhost:5173"},
	}
	configure(&cfg)
	rec := usage.NewRecorder(st, log, usage.Config{}, m.UsageMetrics())
	h := api.New(cfg, svc, hub, st, rec, log, m).Handler()
	srv := httptest.NewServer(h)
	t.Cleanup(func() {
		cancel()
		<-done
		srv.Close()
	})
	return &env{t: t, srv: srv, hub: hub, rec: rec}
}

func (e *env) do(method, path, token string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			rd = strings.NewReader(s)
		} else {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (e *env) admin(method, path string, body any, wantStatus int) []byte {
	e.t.Helper()
	resp, b := e.do(method, path, adminToken, body)
	if resp.StatusCode != wantStatus {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, wantStatus, b)
	}
	return b
}

func (e *env) sdkKey(envKey string) (id, secret string) {
	var k struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(e.admin("POST", "/api/v1/environments/"+envKey+"/keys", map[string]string{"name": "test"}, 201), &k); err != nil {
		e.t.Fatal(err)
	}
	return k.ID, k.Secret
}

func TestAdminAuth(t *testing.T) {
	e := newEnv(t, "")
	for _, tok := range []string{"", "wrong", adminToken + "x"} {
		resp, b := e.do("GET", "/api/v1/flags", tok, nil)
		if resp.StatusCode != 401 || !strings.Contains(string(b), "unauthorized") {
			t.Errorf("token %q: %d %s", tok, resp.StatusCode, b)
		}
	}
	var me map[string]string
	_ = json.Unmarshal(e.admin("GET", "/api/v1/me", nil, 200), &me)
	if me["actor"] != "tester" {
		t.Fatal(me)
	}
	// An SDK key is not an admin token.
	_, secret := e.sdkKey("dev")
	if resp, _ := e.do("GET", "/api/v1/flags", secret, nil); resp.StatusCode != 401 {
		t.Fatalf("sdk key on admin API: %d", resp.StatusCode)
	}
}

func TestFlagLifecycleOverHTTP(t *testing.T) {
	e := newEnv(t, "")
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "checkout", "name": "Checkout", "tags": []string{"web"}}, 201)
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "checkout"}, 409)

	var errResp struct {
		Error struct {
			Code     string         `json:"code"`
			Problems []eval.Problem `json:"problems"`
		} `json:"error"`
	}
	b := e.admin("POST", "/api/v1/flags", map[string]any{"key": "Bad Key"}, 422)
	_ = json.Unmarshal(b, &errResp)
	if errResp.Error.Code != "validation" || errResp.Error.Problems[0].Field != "key" {
		t.Fatalf("%s", b)
	}
	e.admin("POST", "/api/v1/flags", `{"key":"x","bogus":"field"}`, 400)
	e.admin("POST", "/api/v1/flags", `{"key":"x"} {"key":"y"}`, 400)

	var flag service.FlagView
	_ = json.Unmarshal(e.admin("GET", "/api/v1/flags/checkout", nil, 200), &flag)
	dev := flag.Environments["dev"]

	cfg := map[string]any{
		"enabled": true, "offVariation": 1, "version": dev.Version, "comment": "ship it",
		"fallthrough": map[string]any{"variation": 0},
		"rules":       []map[string]any{{"id": "r1", "clauses": []map[string]any{{"attribute": "country", "op": "in", "values": []any{"IN"}}}, "serve": map[string]any{"variation": 1}}},
	}
	var updated store.EnvConfig
	_ = json.Unmarshal(e.admin("PUT", "/api/v1/flags/checkout/environments/dev", cfg, 200), &updated)
	if !updated.Enabled || updated.Version <= dev.Version {
		t.Fatalf("%+v", updated)
	}
	b = e.admin("PUT", "/api/v1/flags/checkout/environments/dev", cfg, 409)
	if !strings.Contains(string(b), "stale") {
		t.Fatalf("%s", b)
	}
	e.admin("PUT", "/api/v1/flags/ghost/environments/dev", cfg, 404)

	e.admin("POST", "/api/v1/flags/checkout/environments/prod/toggle", map[string]any{"enabled": true}, 200)

	var list struct {
		Items []service.FlagView `json:"items"`
	}
	_ = json.Unmarshal(e.admin("GET", "/api/v1/flags", nil, 200), &list)
	if len(list.Items) != 1 || !list.Items[0].Environments["prod"].Enabled {
		t.Fatalf("%+v", list)
	}

	// Server-side evaluation via the admin debugger.
	var ev struct {
		Results map[string]eval.Result `json:"results"`
	}
	_ = json.Unmarshal(e.admin("POST", "/api/v1/environments/dev/evaluate", map[string]any{
		"context": map[string]any{"key": "u1", "attributes": map[string]any{"country": "IN"}},
	}, 200), &ev)
	if r := ev.Results["checkout"]; r.Reason.Kind != eval.ReasonRuleMatch || string(r.Value) != "false" {
		t.Fatalf("%+v", ev)
	}

	e.admin("DELETE", "/api/v1/flags/checkout", nil, 422) // must archive first
	e.admin("POST", "/api/v1/flags/checkout/archive", nil, 200)
	_ = json.Unmarshal(e.admin("GET", "/api/v1/flags", nil, 200), &list)
	if len(list.Items) != 0 {
		t.Fatal("archived flag listed as active")
	}
	_ = json.Unmarshal(e.admin("GET", "/api/v1/flags?archived=true", nil, 200), &list)
	if len(list.Items) != 1 {
		t.Fatal("archived flag missing from archive list")
	}
	e.admin("DELETE", "/api/v1/flags/checkout", nil, 204)
	e.admin("GET", "/api/v1/flags/checkout", nil, 404)

	var audit struct {
		Items      []store.AuditEntry `json:"items"`
		NextBefore string             `json:"nextBefore"`
	}
	_ = json.Unmarshal(e.admin("GET", "/api/v1/audit?resourceKey=checkout&limit=2", nil, 200), &audit)
	if len(audit.Items) != 2 || audit.Items[0].Action != "flag.delete" || audit.Items[0].Actor != "tester" || audit.NextBefore == "" {
		t.Fatalf("%+v", audit)
	}
	_ = json.Unmarshal(e.admin("GET", "/api/v1/audit?resourceKey=checkout&before="+audit.NextBefore, nil, 200), &audit)
	if len(audit.Items) != 3 || audit.Items[len(audit.Items)-1].Action != "flag.create" || audit.NextBefore != "" {
		t.Fatalf("page 2: %+v", audit)
	}
	e.admin("GET", "/api/v1/audit?limit=-1", nil, 400)
}

func TestSegmentsOverHTTP(t *testing.T) {
	e := newEnv(t, "")
	e.admin("POST", "/api/v1/environments/dev/segments", map[string]any{"key": "beta", "included": []string{"u1"}}, 201)
	var sg store.Segment
	_ = json.Unmarshal(e.admin("GET", "/api/v1/environments/dev/segments/beta", nil, 200), &sg)
	e.admin("PUT", "/api/v1/environments/dev/segments/beta", map[string]any{"key": "other", "version": sg.Version}, 400)
	e.admin("PUT", "/api/v1/environments/dev/segments/beta", map[string]any{"name": "Beta", "included": []string{"u1", "u2"}, "version": sg.Version}, 200)
	e.admin("PUT", "/api/v1/environments/dev/segments/beta", map[string]any{"version": sg.Version}, 409)
	var list struct {
		Items []store.Segment `json:"items"`
	}
	_ = json.Unmarshal(e.admin("GET", "/api/v1/environments/dev/segments", nil, 200), &list)
	if len(list.Items) != 1 || list.Items[0].Name != "Beta" || len(list.Items[0].Included) != 2 {
		t.Fatalf("%+v", list)
	}
	e.admin("GET", "/api/v1/environments/nope/segments", nil, 404)
	e.admin("DELETE", "/api/v1/environments/dev/segments/beta", nil, 204)
	e.admin("DELETE", "/api/v1/environments/dev/segments/beta", nil, 404)
}

func TestSDKRulesetAndETag(t *testing.T) {
	e := newEnv(t, "")
	_, secret := e.sdkKey("dev")
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, 201)

	if resp, _ := e.do("GET", "/sdk/v1/ruleset", "", nil); resp.StatusCode != 401 {
		t.Fatalf("no key: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", "/sdk/v1/ruleset", adminToken, nil); resp.StatusCode != 401 {
		t.Fatalf("admin token on SDK API: %d", resp.StatusCode)
	}
	resp, b := e.do("GET", "/sdk/v1/ruleset", secret, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	var rs eval.Ruleset
	_ = json.Unmarshal(b, &rs)
	if rs.Environment != "dev" || len(rs.Flags) != 1 || rs.Version == 0 {
		t.Fatalf("%+v", rs)
	}
	etag := resp.Header.Get("ETag")
	req, _ := http.NewRequest("GET", e.srv.URL+"/sdk/v1/ruleset", nil)
	req.Header.Set("Authorization", secret) // bare key works too
	req.Header.Set("If-None-Match", etag)
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusNotModified {
		t.Fatalf("If-None-Match: %d", r2.StatusCode)
	}

	resp, b = e.do("POST", "/sdk/v1/evaluate", secret, map[string]any{"context": map[string]any{"key": "u"}, "flags": []string{"f", "nope"}})
	var ev struct {
		Results map[string]eval.Result `json:"results"`
	}
	_ = json.Unmarshal(b, &ev)
	if resp.StatusCode != 200 || ev.Results["f"].Reason.Kind != eval.ReasonOff || ev.Results["nope"].Reason.ErrorKind != eval.ErrFlagNotFound {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

type sseEvent struct {
	name string
	data string
}

func readEvents(t *testing.T, body io.Reader) <-chan sseEvent {
	ch := make(chan sseEvent, 64)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.name != "" {
					ch <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			case strings.HasPrefix(line, ":"):
				ch <- sseEvent{name: "comment"}
			}
		}
	}()
	return ch
}

func next(t *testing.T, ch <-chan sseEvent, skipComments bool) sseEvent {
	t.Helper()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return sseEvent{name: "closed"}
			}
			if skipComments && ev.name == "comment" {
				continue
			}
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for an SSE event")
		}
	}
}

func TestSSEStream(t *testing.T) {
	e := newEnv(t, "")
	id, secret := e.sdkKey("dev")
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, 201)

	req, _ := http.NewRequest("GET", e.srv.URL+"/sdk/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	events := readEvents(t, resp.Body)

	put := next(t, events, true)
	var rs eval.Ruleset
	if put.name != "put" || json.Unmarshal([]byte(put.data), &rs) != nil || !strings.Contains(put.data, `"f"`) {
		t.Fatalf("first event: %+v", put)
	}
	if hb := next(t, events, false); hb.name != "comment" {
		t.Fatalf("expected heartbeat, got %+v", hb)
	}

	e.admin("POST", "/api/v1/flags/f/environments/dev/toggle", map[string]any{"enabled": true}, 200)
	patch := next(t, events, true)
	var p struct {
		Kind    string    `json:"kind"`
		Key     string    `json:"key"`
		Version int64     `json:"version"`
		Data    eval.Flag `json:"data"`
	}
	if patch.name != "patch" || json.Unmarshal([]byte(patch.data), &p) != nil || p.Key != "f" || !p.Data.Enabled || p.Version <= rs.Flags["f"].Version {
		t.Fatalf("patch: %+v", patch)
	}

	// A change in another environment is not sent to this stream.
	e.admin("POST", "/api/v1/flags/f/environments/prod/toggle", map[string]any{"enabled": true}, 200)
	e.admin("POST", "/api/v1/environments/dev/segments", map[string]any{"key": "s"}, 201)
	if ev := next(t, events, true); ev.name != "patch" || !strings.Contains(ev.data, `"kind":"segment"`) {
		t.Fatalf("segment patch: %+v", ev)
	}
	e.admin("DELETE", "/api/v1/environments/dev/segments/s", nil, 204)
	if ev := next(t, events, true); ev.name != "delete" || !strings.Contains(ev.data, `"key":"s"`) {
		t.Fatalf("delete: %+v", ev)
	}

	// Revoking the key closes the stream.
	e.admin("DELETE", "/api/v1/environments/dev/keys/"+id, nil, 204)
	if ev := next(t, events, true); ev.name != "closed" {
		t.Fatalf("stream should close after revoke, got %+v", ev)
	}
	if resp, _ := e.do("GET", "/sdk/v1/stream", secret, nil); resp.StatusCode != 401 {
		t.Fatalf("revoked key reconnect: %d", resp.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for e.hub.SubscriberCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := e.hub.SubscriberCount(); n != 0 {
		t.Fatalf("subscribers leaked: %d", n)
	}
}

func TestCORSAndOps(t *testing.T) {
	e := newEnv(t, "")
	req, _ := http.NewRequest("OPTIONS", e.srv.URL+"/sdk/v1/stream", nil)
	req.Header.Set("Origin", "https://shop.example")
	req.Header.Set("Access-Control-Request-Method", "GET")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "https://shop.example" {
		t.Fatalf("sdk preflight: %d %v", resp.StatusCode, resp.Header)
	}
	req.URL.Path = "/api/v1/flags"
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("admin API must not allow arbitrary origins")
	}
	req.Header.Set("Origin", "http://localhost:5173")
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatal("configured origin should be allowed")
	}

	for _, p := range []string{"/healthz", "/readyz"} {
		if resp, b := e.do("GET", p, "", nil); resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", p, resp.StatusCode, b)
		}
	}
	e.admin("GET", "/api/v1/flags", nil, 200)
	_, b := e.do("GET", "/metrics", "", nil)
	if !strings.Contains(string(b), `ffs_http_requests_total{code="200",route="GET /api/v1/flags"}`) {
		t.Fatalf("metrics missing route label:\n%s", b)
	}
	if resp, _ := e.do("GET", "/api/v1/nope", adminToken, nil); resp.StatusCode != 404 {
		t.Fatalf("unknown api path: %d", resp.StatusCode)
	}
}

func TestStaticDashboard(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>dashboard</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644)
	e := newEnv(t, dir)
	for path, want := range map[string]string{"/": "dashboard", "/flags/checkout": "dashboard", "/assets/app.js": "console.log"} {
		resp, b := e.do("GET", path, "", nil)
		if resp.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Errorf("%s: %d %s", path, resp.StatusCode, b)
		}
	}
	if resp, _ := e.do("GET", "/assets/missing.js", "", nil); resp.StatusCode != 404 {
		t.Errorf("missing asset: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", "/../../etc/passwd", "", nil); resp.StatusCode != 200 {
		t.Errorf("traversal should fall back to index: %d", resp.StatusCode)
	}
}
