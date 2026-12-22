package ffclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/testserver"
	"github.com/mananbatraa/feature-flag-service/sdk/go/ffclient"
)

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newClient(t *testing.T, srv *testserver.Server, secret string) *ffclient.Client {
	t.Helper()
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL + "/", SDKKey: secret, Logger: quiet(), InitialBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond})
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLiveUpdates(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("dev")
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "checkout"}, nil)
	c := newClient(t, srv, secret)

	var changes atomic.Int32
	unsub := c.OnChange(func(ev ffclient.ChangeEvent) {
		if ev.Kind == "flag" && ev.Key == "checkout" {
			changes.Add(1)
		}
	})
	defer unsub()

	in := ffclient.User("u1", "country", "IN")
	us := ffclient.User("u2", "country", "US")
	if c.Bool("checkout", in, true) {
		t.Fatal("disabled flag should serve its off variation (false)")
	}
	srv.Admin("POST", "/api/v1/flags/checkout/environments/dev/toggle", map[string]any{"enabled": true}, nil)
	waitFor(t, "toggle", func() bool { return c.Bool("checkout", in, false) })

	// A segment and a rule that uses it arrive as two patches.
	srv.Admin("POST", "/api/v1/environments/dev/segments", map[string]any{
		"key": "india", "rules": []map[string]any{{"id": "c", "clauses": []map[string]any{{"attribute": "country", "op": "in", "values": []string{"IN"}}}}},
	}, nil)
	var flag service.FlagView
	srv.Admin("GET", "/api/v1/flags/checkout", nil, &flag)
	srv.Admin("PUT", "/api/v1/flags/checkout/environments/dev", map[string]any{
		"enabled": true, "offVariation": 1, "version": flag.Environments["dev"].Version,
		"fallthrough": map[string]any{"variation": 0},
		"rules":       []map[string]any{{"id": "india-off", "clauses": []map[string]any{{"op": "segmentMatch", "values": []string{"india"}}}, "serve": map[string]any{"variation": 1}}},
	}, nil)
	waitFor(t, "segment rule", func() bool { return !c.Bool("checkout", in, true) })
	if !c.Bool("checkout", us, false) {
		t.Fatal("US user should fall through to true")
	}
	d := c.Detail("checkout", in)
	if d.Reason.Kind != eval.ReasonRuleMatch || d.Reason.RuleID != "india-off" {
		t.Fatalf("%+v", d.Reason)
	}
	if changes.Load() < 2 {
		t.Fatalf("OnChange fired %d times", changes.Load())
	}

	// Archive then delete: the flag disappears and defaults are served.
	srv.Admin("POST", "/api/v1/flags/checkout/archive", nil, nil)
	srv.Admin("DELETE", "/api/v1/flags/checkout", nil, nil)
	waitFor(t, "delete", func() bool { _, ok := c.Ruleset().Flags["checkout"]; return !ok })
	if !c.Bool("checkout", us, true) || c.Detail("checkout", us).Reason.ErrorKind != eval.ErrFlagNotFound {
		t.Fatal("deleted flag should serve the default")
	}
}

func TestTypedVariations(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("prod")
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "banner", "kind": "string", "onVariation": 1,
		"variations": []map[string]any{{"value": raw("hi")}, {"value": raw("sale")}}}, nil)
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "limit", "kind": "number", "onVariation": 1,
		"variations": []map[string]any{{"value": 10}, {"value": 25.5}}}, nil)
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "cfg", "kind": "json", "onVariation": 1,
		"variations": []map[string]any{{"value": map[string]any{"a": 1}}, {"value": map[string]any{"a": 2, "b": []int{3}}}}}, nil)
	for _, k := range []string{"banner", "limit", "cfg"} {
		srv.Admin("POST", "/api/v1/flags/"+k+"/environments/prod/toggle", map[string]any{"enabled": true}, nil)
	}
	c := newClient(t, srv, secret)
	waitFor(t, "flags", func() bool { return c.String("banner", ffclient.User("u"), "") == "sale" })
	u := ffclient.User("u")
	if got := c.Float64("limit", u, 0); got != 25.5 {
		t.Fatalf("number: %v", got)
	}
	var cfg struct {
		A int   `json:"a"`
		B []int `json:"b"`
	}
	if !c.JSON("cfg", u, &cfg) || cfg.A != 2 || cfg.B[0] != 3 {
		t.Fatalf("json: %+v", cfg)
	}
	// Asking for the wrong type serves the default.
	if got := c.Bool("banner", u, true); !got {
		t.Fatal("wrong type should return the default")
	}
	if got := c.String("missing", u, "dflt"); got != "dflt" {
		t.Fatal(got)
	}
	all := c.AllFlags(u)
	if len(all) != 3 || string(all["banner"]) != `"sale"` {
		t.Fatalf("%v", all)
	}
}

func TestReconnectAfterConnectionLoss(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("dev")
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, nil)
	c := newClient(t, srv, secret)
	var puts atomic.Int32
	c.OnChange(func(ev ffclient.ChangeEvent) {
		if ev.Kind == "put" {
			puts.Add(1)
		}
	})
	srv.CloseClientConnections()
	waitFor(t, "reconnect", func() bool { return puts.Load() >= 1 })
	srv.Admin("POST", "/api/v1/flags/f/environments/dev/toggle", map[string]any{"enabled": true}, nil)
	waitFor(t, "update after reconnect", func() bool { return c.Bool("f", ffclient.User("u"), false) })
}

func TestRevokedKeyStopsClient(t *testing.T) {
	srv := testserver.Start(t)
	id, secret := srv.SDKKey("dev")
	c := newClient(t, srv, secret)
	srv.Admin("DELETE", "/api/v1/environments/dev/keys/"+id, nil, nil)
	waitFor(t, "unauthorized", func() bool { return errors.Is(c.Err(), ffclient.ErrUnauthorized) })
	// The last known ruleset keeps serving.
	if !c.Initialized() {
		t.Fatal("client lost its ruleset")
	}
}

func TestBadKeyFailsInitialization(t *testing.T) {
	srv := testserver.Start(t)
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: "ffsdk_nope", Logger: quiet()})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); !errors.Is(err, ffclient.ErrUnauthorized) {
		t.Fatalf("got %v", err)
	}
	if c.Bool("anything", ffclient.User("u"), true) != true {
		t.Fatal("uninitialized client must serve defaults")
	}
}

func TestInitializationTimeoutServesDefaults(t *testing.T) {
	c := ffclient.New(ffclient.Config{BaseURL: "http://127.0.0.1:1", SDKKey: "ffsdk_x", Logger: quiet(), InitialBackoff: 10 * time.Millisecond})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.WaitForInitialization(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if c.String("x", ffclient.User("u"), "d") != "d" || c.Detail("x", ffclient.User("u")).Reason.ErrorKind != eval.ErrNotReady {
		t.Fatal("not-ready client must serve defaults")
	}
}

func TestOfflineClient(t *testing.T) {
	on := 0
	c := ffclient.NewFromRuleset(&eval.Ruleset{Flags: map[string]eval.Flag{"x": {
		Key: "x", Kind: eval.KindBoolean, Enabled: true,
		Variations:  []eval.Variation{{Value: json.RawMessage("true")}, {Value: json.RawMessage("false")}},
		Fallthrough: eval.Serve{Variation: &on},
	}}})
	defer c.Close()
	if !c.Bool("x", ffclient.User("u"), false) {
		t.Fatal("offline flag")
	}
	if err := c.WaitForInitialization(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkClientBool(b *testing.B) {
	benchmarkBool(b, ffclient.NewFromRuleset)
}

// BenchmarkClientBoolCounted is the same evaluation with usage counting.
func BenchmarkClientBoolCounted(b *testing.B) {
	benchmarkBool(b, ffclient.NewCountingForTest)
}

func benchmarkBool(b *testing.B, newClient func(*eval.Ruleset) *ffclient.Client) {
	on := 0
	f := eval.Flag{
		Key: "x", Kind: eval.KindBoolean, Enabled: true, Salt: "s",
		Variations:  []eval.Variation{{Value: json.RawMessage("true")}, {Value: json.RawMessage("false")}},
		Rules:       []eval.Rule{{ID: "r", Clauses: []eval.Clause{{Attribute: "plan", Op: eval.OpIn, Values: []any{"enterprise"}}}, Serve: eval.Serve{Variation: &on}}},
		Fallthrough: eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{{Variation: 0, Weight: 50000}, {Variation: 1, Weight: 50000}}}},
	}
	c := newClient(&eval.Ruleset{Flags: map[string]eval.Flag{"x": f}})
	u := ffclient.User("user-123", "plan", "pro")
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.Bool("x", u, false)
		}
	})
}
