package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

func ptr[T any](v T) *T { return &v }

// stores returns the stores to run service tests against: always memory,
// plus Postgres when FFS_TEST_DATABASE_URL is set.
func stores(t *testing.T) map[string]func(t *testing.T) store.Store {
	out := map[string]func(t *testing.T) store.Store{
		"memory": func(*testing.T) store.Store { return store.NewMemory() },
	}
	if url := os.Getenv("FFS_TEST_DATABASE_URL"); url != "" {
		out["postgres"] = func(t *testing.T) store.Store {
			pg, err := store.OpenPostgres(context.Background(), url, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if err := pg.Truncate(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pg.Close)
			return pg
		}
	}
	return out
}

type fixture struct {
	svc *service.Service
	st  store.Store
	ctx context.Context
}

func setup(t *testing.T, newStore func(t *testing.T) store.Store) fixture {
	t.Helper()
	st := newStore(t)
	svc := service.New(st)
	ctx := context.Background()
	if err := svc.Bootstrap(ctx, []string{"dev", "prod"}); err != nil {
		t.Fatal(err)
	}
	return fixture{svc: svc, st: st, ctx: ctx}
}

func forEachStore(t *testing.T, fn func(t *testing.T, f fixture)) {
	for name, ns := range stores(t) {
		t.Run(name, func(t *testing.T) { fn(t, setup(t, ns)) })
	}
}

func isValidation(err error, field string) bool {
	var ve *eval.ValidationError
	if !errors.As(err, &ve) {
		return false
	}
	for _, p := range ve.Problems {
		if p.Field == field {
			return true
		}
	}
	return false
}

func TestBootstrapIsIdempotent(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		if err := f.svc.Bootstrap(f.ctx, []string{"other"}); err != nil {
			t.Fatal(err)
		}
		envs, _ := f.svc.ListEnvironments(f.ctx)
		if len(envs) != 2 || envs[0].Key != "dev" || envs[0].Name != "Dev" || envs[0].Color == "" {
			t.Fatalf("%+v", envs)
		}
	})
}

func TestCreateFlagDefaults(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		v, err := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "dark-mode", Tags: []string{" UI ", "ui", "web"}})
		if err != nil {
			t.Fatal(err)
		}
		if v.Kind != eval.KindBoolean || len(v.Variations) != 2 || v.Name != "dark-mode" || strings.Join(v.Tags, ",") != "ui,web" {
			t.Fatalf("%+v", v.FlagMeta)
		}
		if len(v.Environments) != 2 {
			t.Fatalf("configs: %+v", v.Environments)
		}
		for env, c := range v.Environments {
			if c.Enabled || c.OffVariation != 1 || *c.Fallthrough.Variation != 0 || c.Salt == "" || c.Version == 0 {
				t.Errorf("%s: %+v", env, c)
			}
		}
		if v.Environments["dev"].Salt == v.Environments["prod"].Salt {
			t.Error("salts should differ per environment")
		}
		if _, err := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "dark-mode"}); !errors.Is(err, service.ErrConflict) {
			t.Fatalf("duplicate: %v", err)
		}
		if _, err := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "Bad Key"}); !isValidation(err, "key") {
			t.Fatalf("bad key: %v", err)
		}
		_, err = f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "s", Kind: eval.KindString,
			Variations: []eval.Variation{{Value: json.RawMessage(`"a"`)}, {Value: json.RawMessage(`"b"`)}}, OffVariation: ptr(5)})
		if !isValidation(err, "offVariation") {
			t.Fatalf("bad off variation: %v", err)
		}
		env, err := f.svc.CreateEnvironment(f.ctx, "alice", "qa", "", "")
		if err != nil || env.Name != "qa" {
			t.Fatalf("%+v %v", env, err)
		}
		v, _ = f.svc.GetFlag(f.ctx, "dark-mode")
		if _, ok := v.Environments["qa"]; !ok {
			t.Fatal("new environment did not get a config for the existing flag")
		}
	})
}

func TestUpdateConfigValidationAndConcurrency(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		v, _ := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "checkout"})
		dev := v.Environments["dev"]
		in := service.ConfigInput{
			Enabled: true, OffVariation: 1, Version: dev.Version, Comment: "50/50",
			Fallthrough: eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{{Variation: 0, Weight: 50000}, {Variation: 1, Weight: 50000}}}},
			Targets:     []eval.Target{{Variation: 0, Values: []string{"qa-user"}}},
		}
		c, err := f.svc.UpdateConfig(f.ctx, "alice", "checkout", "dev", in)
		if err != nil {
			t.Fatal(err)
		}
		if !c.Enabled || c.Version <= dev.Version || c.Salt != dev.Salt {
			t.Fatalf("%+v", c)
		}
		// Re-using the old version is a lost update.
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "checkout", "dev", in); !errors.Is(err, service.ErrStale) {
			t.Fatalf("stale write: %v", err)
		}
		in.Version = c.Version
		in.Fallthrough.Rollout.Variations[0].Weight = 10
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "checkout", "dev", in); !isValidation(err, "fallthrough.rollout") {
			t.Fatalf("bad weights: %v", err)
		}
		in.Fallthrough = eval.Serve{Variation: ptr(0)}
		in.Rules = []eval.Rule{{ID: "seg", Clauses: []eval.Clause{{Op: eval.OpSegmentMatch, Values: []any{"ghost"}}}, Serve: eval.Serve{Variation: ptr(0)}}}
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "checkout", "dev", in); !isValidation(err, "rules[0].clauses[0].values[0]") {
			t.Fatalf("missing segment: %v", err)
		}
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "checkout", "nope", in); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("missing env: %v", err)
		}
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "ghost", "dev", in); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("missing flag: %v", err)
		}
		// Failed writes leave nothing behind.
		got, _ := f.svc.GetFlag(f.ctx, "checkout")
		if got.Environments["dev"].Version != c.Version {
			t.Fatalf("a failed update changed the version: %d != %d", got.Environments["dev"].Version, c.Version)
		}
	})
}

func TestPrerequisites(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		for _, k := range []string{"a", "b", "c"} {
			if _, err := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: k}); err != nil {
				t.Fatal(err)
			}
		}
		set := func(key string, prereqs ...eval.Prerequisite) error {
			v, _ := f.svc.GetFlag(f.ctx, key)
			c := v.Environments["dev"]
			_, err := f.svc.UpdateConfig(f.ctx, "alice", key, "dev", service.ConfigInput{
				Enabled: true, OffVariation: 1, Fallthrough: c.Fallthrough, Prerequisites: prereqs, Version: c.Version,
			})
			return err
		}
		if err := set("a", eval.Prerequisite{Key: "b", Variation: 0}); err != nil {
			t.Fatal(err)
		}
		if err := set("b", eval.Prerequisite{Key: "c", Variation: 0}); err != nil {
			t.Fatal(err)
		}
		if err := set("c", eval.Prerequisite{Key: "a", Variation: 0}); !isValidation(err, "prerequisites") {
			t.Fatalf("cycle: %v", err)
		}
		if err := set("c", eval.Prerequisite{Key: "ghost", Variation: 0}); !isValidation(err, "prerequisites[0].key") {
			t.Fatalf("missing prerequisite: %v", err)
		}
		if err := set("c", eval.Prerequisite{Key: "a", Variation: 7}); !isValidation(err, "prerequisites[0].variation") && !isValidation(err, "prerequisites") {
			t.Fatalf("bad variation: %v", err)
		}
		var ie *service.InvalidError
		if _, err := f.svc.SetArchived(f.ctx, "alice", "b", true); !errors.As(err, &ie) || !strings.Contains(ie.Msg, `"a" in dev`) {
			t.Fatalf("archive a prerequisite: %v", err)
		}
	})
}

func TestSegmentsLifecycle(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		sg, err := f.svc.SaveSegment(f.ctx, "alice", "dev", service.SegmentInput{
			Key: "beta", Included: []string{"u1", " u1 ", "u2", ""},
			Rules: []eval.SegmentRule{{ID: "pro", Clauses: []eval.Clause{{Attribute: "plan", Op: eval.OpIn, Values: []any{"pro"}}}}},
		}, true)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(sg.Included, ",") != "u1,u2" || sg.Name != "beta" || sg.Salt == "" {
			t.Fatalf("%+v", sg)
		}
		if _, err := f.svc.SaveSegment(f.ctx, "alice", "dev", service.SegmentInput{Key: "beta"}, true); !errors.Is(err, service.ErrConflict) {
			t.Fatalf("duplicate: %v", err)
		}
		if _, err := f.svc.SaveSegment(f.ctx, "alice", "dev", service.SegmentInput{Key: "x", Rules: []eval.SegmentRule{{ID: "r"}}}, true); !isValidation(err, "rules[0].clauses") {
			t.Fatalf("invalid: %v", err)
		}
		upd, err := f.svc.SaveSegment(f.ctx, "bob", "dev", service.SegmentInput{Key: "beta", Included: sg.Included, Rules: sg.Rules, Excluded: []string{"u3"}, Version: sg.Version}, false)
		if err != nil || upd.Salt != sg.Salt || !upd.CreatedAt.Equal(sg.CreatedAt) || upd.Version <= sg.Version {
			t.Fatalf("%+v %v", upd, err)
		}
		if _, err := f.svc.SaveSegment(f.ctx, "bob", "dev", service.SegmentInput{Key: "beta", Version: sg.Version}, false); !errors.Is(err, service.ErrStale) {
			t.Fatalf("stale: %v", err)
		}
		v, _ := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "uses-beta"})
		c := v.Environments["dev"]
		if _, err := f.svc.UpdateConfig(f.ctx, "alice", "uses-beta", "dev", service.ConfigInput{
			OffVariation: 1, Fallthrough: c.Fallthrough, Version: c.Version,
			Rules: []eval.Rule{{ID: "r", Clauses: []eval.Clause{{Op: eval.OpSegmentMatch, Values: []any{"beta"}}}, Serve: eval.Serve{Variation: ptr(0)}}},
		}); err != nil {
			t.Fatal(err)
		}
		var ie *service.InvalidError
		if err := f.svc.DeleteSegment(f.ctx, "alice", "dev", "beta"); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "uses-beta") {
			t.Fatalf("delete used segment: %v", err)
		}
		rs, err := f.svc.Ruleset(f.ctx, "dev")
		if err != nil || len(rs.Segments) != 1 || len(rs.Flags) != 1 {
			t.Fatalf("ruleset: %+v %v", rs, err)
		}
		if r := eval.Evaluate(rs, "uses-beta", eval.Context{Key: "u2"}); r.Reason.Kind != eval.ReasonOff {
			t.Fatalf("disabled flag: %+v", r)
		}
		if _, err := f.svc.SetEnabled(f.ctx, "alice", "uses-beta", "dev", true, ""); err != nil {
			t.Fatal(err)
		}
		rs, _ = f.svc.Ruleset(f.ctx, "dev")
		if r := eval.Evaluate(rs, "uses-beta", eval.Context{Key: "u2"}); r.Reason.Kind != eval.ReasonRuleMatch {
			t.Fatalf("segment rule: %+v", r)
		}
		if r := eval.Evaluate(rs, "uses-beta", eval.Context{Key: "u3", Attributes: map[string]any{"plan": "pro"}}); r.Reason.Kind != eval.ReasonFallthrough {
			t.Fatalf("excluded key: %+v", r)
		}
	})
}

func TestUpdateFlagMetaAndArchiveDelete(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		v, _ := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "f"})
		before := v.Environments["prod"].Version
		u, err := f.svc.UpdateFlag(f.ctx, "bob", "f", service.UpdateFlagInput{Name: ptr("Renamed"), Description: ptr("d")})
		if err != nil || u.Name != "Renamed" || u.Environments["prod"].Version != before {
			t.Fatalf("rename should not touch SDK versions: %+v %v", u, err)
		}
		vars := []eval.Variation{{Value: json.RawMessage("true"), Name: "Yes"}, {Value: json.RawMessage("false"), Name: "No"}}
		u, err = f.svc.UpdateFlag(f.ctx, "bob", "f", service.UpdateFlagInput{Variations: vars})
		if err != nil || u.Variations[0].Name != "Yes" || u.Environments["prod"].Version <= before {
			t.Fatalf("variation change must bump SDK versions: %+v %v", u, err)
		}
		var ie *service.InvalidError
		if _, err := f.svc.UpdateFlag(f.ctx, "bob", "f", service.UpdateFlagInput{Variations: vars[:1]}); !errors.As(err, &ie) {
			t.Fatalf("removing a variation: %v", err)
		}
		if _, err := f.svc.UpdateFlag(f.ctx, "bob", "f", service.UpdateFlagInput{Name: ptr("  ")}); !errors.As(err, &ie) {
			t.Fatalf("empty name: %v", err)
		}
		if err := f.svc.DeleteFlag(f.ctx, "bob", "f"); !errors.As(err, &ie) {
			t.Fatalf("delete before archive: %v", err)
		}
		if a, err := f.svc.SetArchived(f.ctx, "bob", "f", true); err != nil || !a.Archived {
			t.Fatalf("archive: %+v %v", a, err)
		}
		rs, _ := f.svc.Ruleset(f.ctx, "prod")
		if r := eval.Evaluate(rs, "f", eval.Context{Key: "u"}); r.Reason.ErrorKind != eval.ErrFlagNotFound {
			t.Fatalf("archived flag evaluates: %+v", r)
		}
		if err := f.svc.DeleteFlag(f.ctx, "bob", "f"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.GetFlag(f.ctx, "f"); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("deleted flag: %v", err)
		}
	})
}

func TestAuditTrail(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		v, _ := f.svc.CreateFlag(f.ctx, "alice", service.CreateFlagInput{Key: "f"})
		if _, err := f.svc.SetEnabled(f.ctx, "bob", "f", "prod", true, "launch"); err != nil {
			t.Fatal(err)
		}
		c := v.Environments["dev"]
		c2, err := f.svc.UpdateConfig(f.ctx, "carol", "f", "dev", service.ConfigInput{
			Enabled: true, OffVariation: 1, Fallthrough: eval.Serve{Variation: ptr(1)}, Version: c.Version, Comment: "serve false",
		})
		if err != nil {
			t.Fatal(err)
		}
		entries, err := f.svc.ListAudit(f.ctx, store.AuditFilter{ResourceType: "flag", ResourceKey: "f"})
		if err != nil {
			t.Fatal(err)
		}
		var actions []string
		for _, e := range entries {
			actions = append(actions, e.Actor+":"+e.Action+"@"+e.Env)
		}
		want := "carol:flag.targeting@dev,bob:flag.turn_on@prod,alice:flag.create@"
		if strings.Join(actions, ",") != want {
			t.Fatalf("got %s", strings.Join(actions, ","))
		}
		top := entries[0]
		if top.Comment != "serve false" {
			t.Errorf("comment: %q", top.Comment)
		}
		var before, after store.EnvConfig
		if json.Unmarshal(top.Before, &before) != nil || json.Unmarshal(top.After, &after) != nil {
			t.Fatal("before/after are not configs")
		}
		if before.Version != c.Version || after.Version != c2.Version || *after.Fallthrough.Variation != 1 {
			t.Errorf("diff: %+v -> %+v", before, after)
		}
		// A rejected write records nothing.
		_, _ = f.svc.UpdateConfig(f.ctx, "mallory", "f", "dev", service.ConfigInput{Version: 1})
		if again, _ := f.svc.ListAudit(f.ctx, store.AuditFilter{Actor: "mallory"}); len(again) != 0 {
			t.Fatalf("failed write was audited: %+v", again)
		}
	})
}

func TestAPIKeys(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		k, secret, err := f.svc.CreateAPIKey(f.ctx, "alice", "prod", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(secret, "ffsdk_") || len(secret) < 30 || !strings.HasPrefix(secret, k.Prefix) || k.Name != "SDK key" {
			t.Fatalf("%+v %q", k, secret)
		}
		got, err := f.svc.Authenticate(f.ctx, secret)
		if err != nil || got.ID != k.ID || got.Env != "prod" {
			t.Fatalf("auth: %+v %v", got, err)
		}
		for _, bad := range []string{"", "ffsdk_wrong", secret + "x", strings.TrimPrefix(secret, "ffsdk_")} {
			if _, err := f.svc.Authenticate(f.ctx, bad); !errors.Is(err, service.ErrUnauthorized) {
				t.Errorf("%q: %v", bad, err)
			}
		}
		if err := f.svc.RevokeAPIKey(f.ctx, "alice", "dev", k.ID); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("revoke via wrong env: %v", err)
		}
		if err := f.svc.RevokeAPIKey(f.ctx, "alice", "prod", k.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Authenticate(f.ctx, secret); !errors.Is(err, service.ErrUnauthorized) {
			t.Fatalf("revoked key: %v", err)
		}
		keys, _ := f.svc.ListAPIKeys(f.ctx, "prod")
		if len(keys) != 1 || keys[0].RevokedAt == nil {
			t.Fatalf("%+v", keys)
		}
		if _, _, err := f.svc.CreateAPIKey(f.ctx, "alice", "nope", "x"); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("missing env: %v", err)
		}
	})
}

func TestChangesArePublished(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		var mu sync.Mutex
		var got []store.Change
		go func() {
			_ = f.st.Listen(ctx, func(c store.Change) {
				mu.Lock()
				got = append(got, c)
				mu.Unlock()
			})
		}()
		time.Sleep(100 * time.Millisecond) // let LISTEN attach
		if _, err := f.svc.CreateFlag(f.ctx, "a", service.CreateFlagInput{Key: "f"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.SetEnabled(f.ctx, "a", "f", "dev", true, ""); err != nil {
			t.Fatal(err)
		}
		k, _, _ := f.svc.CreateAPIKey(f.ctx, "a", "dev", "k")
		if err := f.svc.RevokeAPIKey(f.ctx, "a", "dev", k.ID); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= 4 || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(got) != 4 {
			t.Fatalf("want 4 changes, got %+v", got)
		}
		if got[2].Env != "dev" || got[2].Key != "f" || got[2].EnvVersion <= got[0].EnvVersion && got[0].Env == "dev" {
			t.Errorf("toggle change: %+v", got[2])
		}
		if got[3].Kind != store.ChangeAPIKey || got[3].Key != k.ID {
			t.Errorf("revoke change: %+v", got[3])
		}
	})
}

func TestSeedDemo(t *testing.T) {
	forEachStore(t, func(t *testing.T, f fixture) {
		key, err := f.svc.SeedDemo(f.ctx, "system")
		if err != nil || key == "" {
			t.Fatalf("%q %v", key, err)
		}
		again, err := f.svc.SeedDemo(f.ctx, "system")
		if err != nil || again != "" {
			t.Fatalf("second seed should be a no-op: %q %v", again, err)
		}
		rs, _ := f.svc.Ruleset(f.ctx, "dev")
		if r := eval.Evaluate(rs, "new-checkout", eval.Context{Key: "user-ada"}); r.Reason.Kind != eval.ReasonRuleMatch {
			t.Fatalf("%+v", r)
		}
	})
}
