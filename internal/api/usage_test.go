package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mananbatraa/feature-flag-service/internal/api"
	"github.com/mananbatraa/feature-flag-service/internal/service"
)

func TestUsageReports(t *testing.T) {
	e := newEnv(t, "")
	_, secret := e.sdkKey("dev")
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "checkout"}, 201)
	e.admin("POST", "/api/v1/flags", map[string]any{"key": "other"}, 201)

	report := func(body string, want int) string {
		t.Helper()
		resp, b := e.do("POST", "/sdk/v1/usage", secret, body)
		if resp.StatusCode != want {
			t.Fatalf("%.80s: %d %s, want %d", body, resp.StatusCode, b, want)
		}
		return string(b)
	}
	report(`{"counts":[{"flag":"checkout","variation":1,"count":40},{"flag":"checkout","variation":null,"count":2},{"flag":"typo","variation":0,"count":5}]}`, http.StatusAccepted)
	report(`{"counts":[]}`, http.StatusAccepted)
	if b := report(`{"counts":[{"flag":"checkout","count":0}]}`, http.StatusUnprocessableEntity); !strings.Contains(b, "counts[0].count") {
		t.Errorf("field path missing: %s", b)
	}
	report(`{"counts":[`+strings.Repeat(`{"flag":"a","count":1},`, 2000)+`{"flag":"a","count":1}]}`, http.StatusUnprocessableEntity)
	report(`{"count":[]}`, http.StatusBadRequest)
	if resp, _ := e.do("POST", "/sdk/v1/usage", "nope", `{"counts":[]}`); resp.StatusCode != 401 {
		t.Errorf("bad key: %d", resp.StatusCode)
	}

	// Naming a flag in a server-side evaluation counts; evaluating everything
	// and the dashboard's debugger do not.
	e.do("POST", "/sdk/v1/evaluate", secret, `{"context":{"key":"u"},"flags":["checkout"]}`)
	e.do("POST", "/sdk/v1/evaluate", secret, `{"context":{"key":"u"}}`)
	e.admin("POST", "/api/v1/environments/dev/evaluate", map[string]any{"context": map[string]any{"key": "u"}, "flags": []string{"checkout"}}, 200)
	if err := e.rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	var env service.EnvUsageReport
	if err := json.Unmarshal(e.admin("GET", "/api/v1/environments/dev/usage", nil, 200), &env); err != nil {
		t.Fatal(err)
	}
	if env.Days != 7 || len(env.Items) != 2 || env.Items[0].Total != 43 || env.Items[1].Total != 0 || env.Items[1].Status != service.UsageNew {
		t.Fatalf("%+v", env)
	}
	var flag service.FlagUsageReport
	if err := json.Unmarshal(e.admin("GET", "/api/v1/flags/checkout/usage?days=1", nil, 200), &flag); err != nil {
		t.Fatal(err)
	}
	if flag.Environments["dev"].Total != 43 || flag.Environments["prod"].Total != 0 || len(flag.Environments["dev"].Series) != 24 {
		t.Fatalf("%+v", flag)
	}
	for _, d := range []string{"0", "31", "x"} {
		e.admin("GET", "/api/v1/environments/dev/usage?days="+d, nil, 400)
	}
	e.admin("GET", "/api/v1/environments/nope/usage", nil, 404)
	e.admin("GET", "/api/v1/flags/nope/usage", nil, 404)
	e.wantMetric(`ffs_usage_evaluations_total{env="dev"} 43`)
	e.wantMetric(`ffs_usage_dropped_evaluations_total{reason="unknown_flag"} 5`)
}

func TestUsageReportsHaveTheirOwnRateLimit(t *testing.T) {
	e := newEnvWith(t, func(c *api.Config) { c.SDKRateLimit, c.SDKRateBurst = 0.01, 2 })
	_, secret := e.sdkKey("dev")
	for i, want := range []int{202, 202, 429} {
		if resp, _ := e.do("POST", "/sdk/v1/usage", secret, `{"counts":[]}`); resp.StatusCode != want {
			t.Fatalf("report %d: %d, want %d", i, resp.StatusCode, want)
		}
	}
	if resp, _ := e.do("GET", "/sdk/v1/ruleset", secret, nil); resp.StatusCode != 200 {
		t.Fatalf("usage reports used up the ruleset budget: %d", resp.StatusCode)
	}
}
