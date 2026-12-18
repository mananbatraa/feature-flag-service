// Package storetest is the contract test suite every store.Store must pass.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func mustTx(t *testing.T, s store.Store, fn func(tx store.Tx) error) {
	t.Helper()
	if err := s.InTx(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func flagMeta(key string) store.FlagMeta {
	return store.FlagMeta{
		Key: key, Name: key, Kind: eval.KindBoolean, Tags: []string{"a"},
		Variations: []eval.Variation{{Value: json.RawMessage("true")}, {Value: json.RawMessage("false")}},
		CreatedAt:  t0, UpdatedAt: t0,
	}
}

// Run runs the suite. newStore must return an empty store.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	ctx := context.Background()

	t.Run("environments", func(t *testing.T) {
		s := newStore(t)
		mustTx(t, s, func(tx store.Tx) error {
			for i, k := range []string{"dev", "prod"} {
				if err := tx.InsertEnvironment(ctx, store.Environment{Key: k, Name: k, CreatedAt: t0.Add(time.Duration(i) * time.Second)}); err != nil {
					return err
				}
			}
			if err := tx.InsertEnvironment(ctx, store.Environment{Key: "dev", Name: "x", CreatedAt: t0}); !errors.Is(err, store.ErrConflict) {
				t.Errorf("duplicate env: %v", err)
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			for want := int64(1); want <= 3; want++ {
				v, err := tx.BumpEnvironment(ctx, "prod")
				if err != nil || v != want {
					t.Errorf("bump = %d, %v; want %d", v, err, want)
				}
			}
			if _, err := tx.BumpEnvironment(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("bump missing: %v", err)
			}
			envs, err := tx.ListEnvironments(ctx)
			if err != nil || len(envs) != 2 || envs[0].Key != "dev" || envs[1].Version != 3 {
				t.Errorf("list: %+v %v", envs, err)
			}
			if _, err := tx.GetEnvironment(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("get missing: %v", err)
			}
			return nil
		})
	})

	t.Run("flags and configs", func(t *testing.T) {
		s := newStore(t)
		mustTx(t, s, func(tx store.Tx) error {
			for _, e := range []string{"dev", "prod"} {
				if err := tx.InsertEnvironment(ctx, store.Environment{Key: e, Name: e, CreatedAt: t0}); err != nil {
					return err
				}
			}
			for _, k := range []string{"b-flag", "a-flag"} {
				if err := tx.InsertFlag(ctx, flagMeta(k)); err != nil {
					return err
				}
			}
			if err := tx.InsertFlag(ctx, flagMeta("a-flag")); !errors.Is(err, store.ErrConflict) {
				t.Errorf("duplicate flag: %v", err)
			}
			return nil
		})
		cfg := store.EnvConfig{
			Enabled: true, OffVariation: 1, Fallthrough: eval.Serve{Variation: ptr(0)},
			Rules: []eval.Rule{{ID: "r", Clauses: []eval.Clause{{Attribute: "plan", Op: eval.OpIn, Values: []any{"pro", 3.5, true}}}, Serve: eval.Serve{Variation: ptr(0)}}},
			Salt:  "abc", Version: 5, UpdatedAt: t0,
		}
		mustTx(t, s, func(tx store.Tx) error {
			if err := tx.PutConfig(ctx, "a-flag", "dev", cfg, 0); err != nil {
				return err
			}
			if err := tx.PutConfig(ctx, "a-flag", "prod", cfg, 0); err != nil {
				return err
			}
			if err := tx.PutConfig(ctx, "a-flag", "dev", cfg, 0); !errors.Is(err, store.ErrConflict) {
				t.Errorf("insert existing config: %v", err)
			}
			if err := tx.PutConfig(ctx, "ghost", "dev", cfg, 0); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("config for missing flag: %v", err)
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			got, err := tx.GetConfig(ctx, "a-flag", "dev")
			if err != nil {
				return err
			}
			if got.Version != 5 || !got.Enabled || got.Salt != "abc" || len(got.Rules) != 1 || got.Rules[0].Clauses[0].Values[1] != 3.5 {
				t.Errorf("round trip: %+v", got)
			}
			next := got
			next.Version, next.Enabled = 9, false
			if err := tx.PutConfig(ctx, "a-flag", "dev", next, 4); !errors.Is(err, store.ErrStale) {
				t.Errorf("stale put: %v", err)
			}
			if err := tx.PutConfig(ctx, "a-flag", "dev", next, 5); err != nil {
				return err
			}
			byEnv, err := tx.ConfigsByEnv(ctx, "dev")
			if err != nil || len(byEnv) != 1 || byEnv["a-flag"].Version != 9 {
				t.Errorf("by env: %+v %v", byEnv, err)
			}
			byFlag, err := tx.ConfigsByFlag(ctx, "a-flag")
			if err != nil || len(byFlag) != 2 || byFlag["prod"].Version != 5 {
				t.Errorf("by flag: %+v %v", byFlag, err)
			}
			flags, err := tx.ListFlags(ctx)
			if err != nil || len(flags) != 2 || flags[0].Key != "a-flag" || flags[0].Tags[0] != "a" {
				t.Errorf("list flags: %+v %v", flags, err)
			}
			f, err := tx.GetFlag(ctx, "b-flag")
			if err != nil {
				return err
			}
			f.Archived, f.Name, f.Tags = true, "renamed", nil
			if err := tx.UpdateFlag(ctx, f); err != nil {
				return err
			}
			if err := tx.UpdateFlag(ctx, flagMeta("ghost")); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("update missing: %v", err)
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			f, err := tx.GetFlag(ctx, "b-flag")
			if err != nil || !f.Archived || f.Name != "renamed" || f.Tags == nil && len(f.Tags) != 0 {
				t.Errorf("updated flag: %+v %v", f, err)
			}
			if string(f.Variations[0].Value) != "true" {
				t.Errorf("variations: %s", f.Variations[0].Value)
			}
			if err := tx.DeleteFlag(ctx, "a-flag"); err != nil {
				return err
			}
			if err := tx.DeleteFlag(ctx, "a-flag"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("double delete: %v", err)
			}
			byFlag, err := tx.ConfigsByFlag(ctx, "a-flag")
			if err != nil || len(byFlag) != 0 {
				t.Errorf("configs survived flag delete: %+v %v", byFlag, err)
			}
			return nil
		})
	})

	t.Run("segments", func(t *testing.T) {
		s := newStore(t)
		seg := store.Segment{
			Segment: eval.Segment{Key: "beta", Name: "Beta", Included: []string{"u1"}, Salt: "s", Version: 2,
				Rules: []eval.SegmentRule{{ID: "r", Clauses: []eval.Clause{{Attribute: "x", Op: eval.OpIn, Values: []any{"y"}}}, Weight: ptr(500)}}},
			Env: "dev", CreatedAt: t0, UpdatedAt: t0,
		}
		mustTx(t, s, func(tx store.Tx) error {
			if err := tx.PutSegment(ctx, seg, 0); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("segment in missing env: %v", err)
			}
			if err := tx.InsertEnvironment(ctx, store.Environment{Key: "dev", Name: "dev", CreatedAt: t0}); err != nil {
				return err
			}
			if err := tx.PutSegment(ctx, seg, 0); err != nil {
				return err
			}
			if err := tx.PutSegment(ctx, seg, 0); !errors.Is(err, store.ErrConflict) {
				t.Errorf("duplicate segment: %v", err)
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			got, err := tx.GetSegment(ctx, "dev", "beta")
			if err != nil || got.Version != 2 || got.Env != "dev" || *got.Rules[0].Weight != 500 || got.Included[0] != "u1" {
				t.Errorf("get: %+v %v", got, err)
			}
			got.Version = 3
			if err := tx.PutSegment(ctx, got, 1); !errors.Is(err, store.ErrStale) {
				t.Errorf("stale: %v", err)
			}
			if err := tx.PutSegment(ctx, got, 2); err != nil {
				return err
			}
			list, err := tx.ListSegments(ctx, "dev")
			if err != nil || len(list) != 1 || list[0].Version != 3 {
				t.Errorf("list: %+v %v", list, err)
			}
			if err := tx.DeleteSegment(ctx, "dev", "beta"); err != nil {
				return err
			}
			if err := tx.DeleteSegment(ctx, "dev", "beta"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("double delete: %v", err)
			}
			return nil
		})
	})

	t.Run("api keys", func(t *testing.T) {
		s := newStore(t)
		mustTx(t, s, func(tx store.Tx) error {
			if err := tx.InsertEnvironment(ctx, store.Environment{Key: "dev", Name: "dev", CreatedAt: t0}); err != nil {
				return err
			}
			for i, id := range []string{"k1", "k2"} {
				k := store.APIKey{ID: id, Env: "dev", Name: id, Prefix: "ffsdk_ab", Hash: "h" + id, CreatedAt: t0.Add(time.Duration(i) * time.Minute)}
				if err := tx.InsertAPIKey(ctx, k); err != nil {
					return err
				}
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			k, err := tx.GetAPIKeyByHash(ctx, "hk2")
			if err != nil || k.ID != "k2" || k.RevokedAt != nil {
				t.Errorf("by hash: %+v %v", k, err)
			}
			if _, err := tx.GetAPIKeyByHash(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("missing hash: %v", err)
			}
			if err := tx.RevokeAPIKey(ctx, "k1", t0.Add(time.Hour)); err != nil {
				return err
			}
			if err := tx.RevokeAPIKey(ctx, "k1", t0.Add(2*time.Hour)); err != nil {
				return err
			}
			k, err = tx.GetAPIKey(ctx, "k1")
			if err != nil || k.RevokedAt == nil || !k.RevokedAt.Equal(t0.Add(time.Hour)) {
				t.Errorf("revoke keeps first time: %+v %v", k, err)
			}
			list, err := tx.ListAPIKeys(ctx, "dev")
			if err != nil || len(list) != 2 || list[0].ID != "k1" {
				t.Errorf("list: %+v %v", list, err)
			}
			if err := tx.RevokeAPIKey(ctx, "ghost", t0); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("revoke missing: %v", err)
			}
			return nil
		})
	})

	t.Run("audit", func(t *testing.T) {
		s := newStore(t)
		mustTx(t, s, func(tx store.Tx) error {
			for i := range 7 {
				e := store.AuditEntry{At: t0.Add(time.Duration(i) * time.Second), Actor: "alice", Action: "flag.update",
					ResourceType: "flag", ResourceKey: []string{"x", "y"}[i%2], Env: "dev", After: json.RawMessage(`{"n":1}`)}
				if i == 6 {
					e.Actor, e.Env, e.Before = "Bob", "", json.RawMessage(`{"n":0}`)
				}
				if err := tx.InsertAudit(ctx, e); err != nil {
					return err
				}
			}
			return nil
		})
		mustTx(t, s, func(tx store.Tx) error {
			all, err := tx.ListAudit(ctx, store.AuditFilter{})
			if err != nil || len(all) != 7 || all[0].ID <= all[1].ID || all[0].Actor != "Bob" {
				t.Fatalf("all: %+v %v", all, err)
			}
			if string(all[0].Before) != `{"n": 0}` && string(all[0].Before) != `{"n":0}` {
				t.Errorf("before json: %s", all[0].Before)
			}
			if all[1].Before != nil {
				t.Errorf("nil before should stay nil: %s", all[1].Before)
			}
			x, _ := tx.ListAudit(ctx, store.AuditFilter{ResourceType: "flag", ResourceKey: "x"})
			if len(x) != 4 {
				t.Errorf("by key: %d", len(x))
			}
			bob, _ := tx.ListAudit(ctx, store.AuditFilter{Actor: "bob"})
			if len(bob) != 1 {
				t.Errorf("actor filter is case-insensitive: %d", len(bob))
			}
			dev, _ := tx.ListAudit(ctx, store.AuditFilter{Env: "dev"})
			if len(dev) != 6 {
				t.Errorf("by env: %d", len(dev))
			}
			page1, _ := tx.ListAudit(ctx, store.AuditFilter{Limit: 3})
			page2, _ := tx.ListAudit(ctx, store.AuditFilter{Limit: 3, BeforeID: page1[2].ID})
			if len(page1) != 3 || len(page2) != 3 || page2[0].ID != page1[2].ID-1 {
				t.Errorf("paging: %v / %v", page1, page2)
			}
			return nil
		})
	})

	t.Run("rollback and change feed", func(t *testing.T) {
		s := newStore(t)
		lctx, cancel := context.WithCancel(ctx)
		defer cancel()
		var mu sync.Mutex
		var got []store.Change
		ready := make(chan struct{})
		go func() {
			_ = s.Listen(lctx, func(c store.Change) {
				mu.Lock()
				defer mu.Unlock()
				if c.Kind == "probe" {
					select {
					case <-ready:
					default:
						close(ready)
					}
					return
				}
				got = append(got, c)
			})
		}()
		// Keep publishing a probe until the listener is attached.
		deadline := time.After(5 * time.Second)
	wait:
		for {
			mustTx(t, s, func(tx store.Tx) error { return tx.Publish(ctx, store.Change{Kind: "probe"}) })
			select {
			case <-ready:
				break wait
			case <-deadline:
				t.Fatal("listener never attached")
			case <-time.After(50 * time.Millisecond):
			}
		}

		boom := errors.New("boom")
		err := s.InTx(ctx, func(tx store.Tx) error {
			if err := tx.InsertEnvironment(ctx, store.Environment{Key: "dev", Name: "dev", CreatedAt: t0}); err != nil {
				return err
			}
			if err := tx.Publish(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "rolled-back"}); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("InTx error: %v", err)
		}
		mustTx(t, s, func(tx store.Tx) error {
			if _, err := tx.GetEnvironment(ctx, "dev"); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("rolled-back write is visible: %v", err)
			}
			if err := tx.InsertEnvironment(ctx, store.Environment{Key: "dev", Name: "dev", CreatedAt: t0}); err != nil {
				return err
			}
			for i := range 3 {
				if err := tx.Publish(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "f", EnvVersion: int64(i + 1)}); err != nil {
					return err
				}
			}
			return nil
		})
		deadline = time.After(5 * time.Second)
		for {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= 3 {
				break
			}
			select {
			case <-deadline:
				t.Fatalf("changes not delivered: %+v", got)
			case <-time.After(10 * time.Millisecond):
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(got) != 3 {
			t.Fatalf("want exactly the 3 committed changes, got %+v", got)
		}
		for i, c := range got {
			if c.Key != "f" || c.EnvVersion != int64(i+1) || c.Env != "dev" {
				t.Errorf("change %d: %+v", i, c)
			}
		}
	})
}
