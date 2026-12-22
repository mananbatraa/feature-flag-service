package service_test

import (
	"errors"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

func TestUsageStatus(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		now := time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)
		clock := now.AddDate(0, 0, -20)
		f.svc.SetClock(func() time.Time { return clock })
		create := func(key string, tags ...string) {
			t.Helper()
			if _, err := f.svc.CreateFlag(f.ctx, "t", service.CreateFlagInput{Key: key, Tags: tags}); err != nil {
				t.Fatal(err)
			}
		}
		configure := func(key string, edit func(*service.ConfigInput)) {
			t.Helper()
			v, err := f.svc.GetFlag(f.ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			c := v.Environments["prod"]
			in := service.ConfigInput{Enabled: true, OffVariation: c.OffVariation, Fallthrough: c.Fallthrough, Version: c.Version}
			edit(&in)
			if _, err := f.svc.UpdateConfig(f.ctx, "t", key, "prod", in); err != nil {
				t.Fatal(err)
			}
		}
		add := func(env, key string, variation int, at time.Time, n int64) {
			t.Helper()
			err := f.st.InTx(f.ctx, func(tx store.Tx) error {
				return tx.AddUsage(f.ctx, []store.UsageRow{{Env: env, Flag: key, Variation: variation, Hour: at.Truncate(time.Hour), Count: n, LastAt: at}})
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		full := func(*service.ConfigInput) {}
		for _, k := range []string{"launched", "recent-launch", "rules", "rollout", "off", "mixed", "gone", "prereq", "dependent"} {
			create(k)
		}
		create("kill-switch", service.PermanentTag)
		configure("launched", full)
		configure("mixed", full)
		configure("rules", func(in *service.ConfigInput) {
			in.Rules = []eval.Rule{{ID: "r", Clauses: []eval.Clause{{Attribute: "plan", Op: eval.OpIn, Values: []any{"pro"}}}, Serve: eval.Serve{Variation: ptr(1)}}}
		})
		configure("rollout", func(in *service.ConfigInput) {
			in.Fallthrough = eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{{Variation: 0, Weight: 99999}, {Variation: 1, Weight: 1}}}}
		})
		configure("prereq", full)
		configure("dependent", func(in *service.ConfigInput) { in.Prerequisites = []eval.Prerequisite{{Key: "prereq", Variation: 0}} })
		clock = now.AddDate(0, 0, -2)
		configure("recent-launch", full)
		create("fresh")
		clock = now

		statuses := func(env string) map[string]service.UsageStatus {
			t.Helper()
			r, err := f.svc.EnvUsage(f.ctx, env, 7)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]service.UsageStatus{}
			for _, i := range r.Items {
				out[i.Flag] = i.Status
			}
			return out
		}

		// Reports began yesterday: silence about a flag means nothing yet.
		yesterday := now.AddDate(0, 0, -1)
		for _, k := range []string{"launched", "recent-launch", "rules", "rollout"} {
			add("prod", k, 0, yesterday, 10)
		}
		add("prod", "off", 1, yesterday, 10)
		add("prod", "mixed", 0, yesterday, 10)
		add("prod", "mixed", store.UsageDefault, yesterday, 1)
		if s := statuses("prod")["gone"]; s != service.UsageUnknown {
			t.Errorf("gone before a full window of reports: %s", s)
		}

		add("prod", "launched", 0, now.AddDate(0, 0, -10), 5)
		want := map[string]service.UsageStatus{
			"launched": service.UsageLaunched, "off": service.UsageLaunched,
			"recent-launch": service.UsageActive, "rules": service.UsageActive, "rollout": service.UsageActive, "mixed": service.UsageActive,
			"gone": service.UsageInactive, "dependent": service.UsageInactive,
			"prereq": service.UsageActive, "kill-switch": service.UsageActive, "fresh": service.UsageNew,
		}
		got := statuses("prod")
		for k, w := range want {
			if got[k] != w {
				t.Errorf("%s: %s, want %s", k, got[k], w)
			}
		}
		if s := statuses("dev")["gone"]; s != service.UsageUnknown {
			t.Errorf("environment without reports: %s", s)
		}

		// Per flag, over time.
		r, err := f.svc.FlagUsage(f.ctx, "mixed", 7)
		if err != nil {
			t.Fatal(err)
		}
		p := r.Environments["prod"]
		if r.Interval != "day" || len(p.Series) != 7 || p.Total != 11 || len(p.Series[5].Counts) != 2 || len(p.Series[6].Counts) != 0 {
			t.Errorf("series: %+v", p)
		}
		if p.LastEvaluatedAt == nil || !p.LastEvaluatedAt.Equal(yesterday) || p.Variations[0].Variation != nil {
			t.Errorf("summary: %+v", p.FlagUsageSummary)
		}
		if d := r.Environments["dev"]; d.Total != 0 || len(d.Series) != 7 {
			t.Errorf("dev: %+v", d)
		}
		add("prod", "mixed", 0, now.Add(-2*time.Hour), 3)
		r, err = f.svc.FlagUsage(f.ctx, "mixed", 1)
		if err != nil || r.Interval != "hour" || len(r.Environments["prod"].Series) != 24 || r.Environments["prod"].Series[21].Counts[0].Count != 3 {
			t.Errorf("hourly: %+v %v", r, err)
		}
		if _, err := f.svc.FlagUsage(f.ctx, "nope", 7); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("missing flag: %v", err)
		}
		if _, err := f.svc.EnvUsage(f.ctx, "nope", 7); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("missing env: %v", err)
		}
	})
}
