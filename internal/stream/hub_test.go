package stream

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// fakeLoader serves a mutable in-memory ruleset.
type fakeLoader struct {
	mu    sync.Mutex
	rs    map[string]*eval.Ruleset
	loads int
}

func (f *fakeLoader) Ruleset(_ context.Context, env string) (*eval.Ruleset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	rs, ok := f.rs[env]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *rs
	return &cp, nil
}

func (f *fakeLoader) FlagForEnv(_ context.Context, env, key string) (eval.Flag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.rs[env].Flags[key]
	if !ok {
		return eval.Flag{}, store.ErrNotFound
	}
	return fl, nil
}

func (f *fakeLoader) SegmentForEnv(_ context.Context, env, key string) (eval.Segment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rs[env].Segments[key]
	if !ok {
		return eval.Segment{}, store.ErrNotFound
	}
	return s, nil
}

func (f *fakeLoader) setFlag(env string, fl eval.Flag, envVersion int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rs := f.rs[env]
	flags := map[string]eval.Flag{}
	for k, v := range rs.Flags {
		flags[k] = v
	}
	flags[fl.Key] = fl
	f.rs[env] = &eval.Ruleset{Environment: env, Version: envVersion, Flags: flags, Segments: rs.Segments}
}

func newFake() *fakeLoader {
	return &fakeLoader{rs: map[string]*eval.Ruleset{
		"dev": {Environment: "dev", Version: 1, Flags: map[string]eval.Flag{"a": {Key: "a", Version: 1}}, Segments: map[string]eval.Segment{}},
	}}
}

func drain(s *Subscriber) []Event {
	var out []Event
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				return append(out, Event{Name: "closed"})
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestPatchAndStaleChanges(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	h := NewHub(f, slog.New(slog.DiscardHandler), 8, Metrics{})
	sub, rs, err := h.Subscribe(ctx, "dev", "k1")
	if err != nil || rs.Version != 1 {
		t.Fatal(rs, err)
	}
	f.setFlag("dev", eval.Flag{Key: "a", Version: 2, Enabled: true}, 2)
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", EnvVersion: 2})
	// Duplicate and out-of-date notifications are ignored.
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", EnvVersion: 2})
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", EnvVersion: 1})
	// Changes for environments nobody watches are ignored too.
	h.Apply(ctx, store.Change{Env: "prod", Kind: store.ChangeFlag, Key: "a", EnvVersion: 9})
	evs := drain(sub)
	if len(evs) != 1 || evs[0].Name != "patch" {
		t.Fatalf("%+v", evs)
	}
	var p PatchData
	_ = json.Unmarshal(evs[0].Data, &p)
	if p.Key != "a" || p.Version != 2 {
		t.Fatalf("%+v", p)
	}
	snap, _ := h.Snapshot(ctx, "dev")
	if !snap.Flags["a"].Enabled || snap.Version != 2 {
		t.Fatalf("snapshot not updated: %+v", snap)
	}
	if rs.Flags["a"].Version != 1 {
		t.Fatal("snapshots handed out earlier must not change")
	}

	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", Deleted: true, EnvVersion: 3})
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", Deleted: true, EnvVersion: 3})
	evs = drain(sub)
	if len(evs) != 1 || evs[0].Name != "delete" {
		t.Fatalf("%+v", evs)
	}
	snap, _ = h.Snapshot(ctx, "dev")
	if _, ok := snap.Flags["a"]; ok || snap.Version != 3 {
		t.Fatalf("%+v", snap)
	}
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	dropped := 0
	h := NewHub(f, slog.New(slog.DiscardHandler), 2, Metrics{Dropped: func() { dropped++ }})
	slow, _, _ := h.Subscribe(ctx, "dev", "k")
	for v := int64(2); v <= 5; v++ {
		f.setFlag("dev", eval.Flag{Key: "a", Version: v}, v)
		h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeFlag, Key: "a", EnvVersion: v})
	}
	evs := drain(slow)
	if len(evs) != 3 || evs[2].Name != "closed" || dropped != 1 || h.SubscriberCount() != 0 {
		t.Fatalf("events=%d dropped=%d subs=%d", len(evs), dropped, h.SubscriberCount())
	}
}

func TestRevokeAndResync(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	h := NewHub(f, slog.New(slog.DiscardHandler), 8, Metrics{})
	a, _, _ := h.Subscribe(ctx, "dev", "k1")
	b, _, _ := h.Subscribe(ctx, "dev", "k2")
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeAPIKey, Key: "k1", Deleted: true})
	if evs := drain(a); len(evs) != 1 || evs[0].Name != "closed" {
		t.Fatalf("revoked: %+v", evs)
	}
	f.setFlag("dev", eval.Flag{Key: "b", Version: 7}, 7)
	h.Apply(ctx, store.Change{Kind: store.ChangeResync})
	evs := drain(b)
	if len(evs) != 1 || evs[0].Name != "put" || !strings.Contains(string(evs[0].Data), `"b"`) {
		t.Fatalf("resync: %+v", evs)
	}
	if _, _, err := h.Subscribe(ctx, "nope", "k"); err == nil {
		t.Fatal("unknown environment should fail")
	}
	h.Close()
	if evs := drain(b); len(evs) != 1 || evs[0].Name != "closed" {
		t.Fatalf("close: %+v", evs)
	}
}

func TestFrame(t *testing.T) {
	got := string(Event{Name: "patch", Data: []byte(`{"a":1}`)}.Frame())
	if got != "event: patch\ndata: {\"a\":1}\n\n" {
		t.Fatalf("%q", got)
	}
}

func TestWatchersSeeEveryChangeAndSlowOnesAreDropped(t *testing.T) {
	h := NewHub(newFake(), slog.New(slog.DiscardHandler), 2, Metrics{})
	fast, slow := h.Watch(), h.Watch()
	ctx := context.Background()
	// "prod" was never loaded by an SDK; watchers are told anyway.
	for i, c := range []store.Change{
		{Env: "prod", Kind: store.ChangeFlag, Key: "x", EnvVersion: 1},
		{Env: "dev", Kind: store.ChangeAPIKey, Key: "k1"},
	} {
		h.Apply(ctx, c)
		if got := <-fast.C; got != c {
			t.Fatalf("change %d: got %+v", i, got)
		}
	}
	// slow has not read: its buffer (2) is full, so the next change drops it.
	h.Apply(ctx, store.Change{Env: "dev", Kind: store.ChangeSegment, Key: "s", EnvVersion: 2})
	<-fast.C
	n := 0
	for range slow.C {
		n++
	}
	if n != 2 {
		t.Fatalf("slow watcher got %d buffered changes before close, want 2", n)
	}
	if h.WatcherCount() != 1 {
		t.Fatalf("WatcherCount = %d, want 1", h.WatcherCount())
	}
	h.Unwatch(slow) // idempotent after a drop
	h.Close()
	if _, ok := <-fast.C; ok {
		t.Fatal("Close did not close watcher channels")
	}
	late := h.Watch()
	if _, ok := <-late.C; ok {
		t.Fatal("watching a closed hub should return a closed channel")
	}
}
