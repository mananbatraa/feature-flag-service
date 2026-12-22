package usage_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

func ptr[T any](v T) *T { return &v }

// flakyStore fails transactions while down is true.
type flakyStore struct {
	*store.Memory
	mu   sync.Mutex
	down bool
}

func (s *flakyStore) set(down bool) {
	s.mu.Lock()
	s.down = down
	s.mu.Unlock()
}

func (s *flakyStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	s.mu.Lock()
	down := s.down
	s.mu.Unlock()
	if down {
		return errors.New("store down")
	}
	return s.Memory.InTx(ctx, fn)
}

func setup(t *testing.T) (*flakyStore, *eval.Ruleset) {
	t.Helper()
	st := &flakyStore{Memory: store.NewMemory()}
	vars := []eval.Variation{{Value: json.RawMessage("true")}, {Value: json.RawMessage("false")}}
	err := st.InTx(context.Background(), func(tx store.Tx) error {
		if err := tx.InsertEnvironment(context.Background(), store.Environment{Key: "prod"}); err != nil {
			return err
		}
		return tx.InsertFlag(context.Background(), store.FlagMeta{Key: "f", Variations: vars})
	})
	if err != nil {
		t.Fatal(err)
	}
	return st, &eval.Ruleset{Environment: "prod", Flags: map[string]eval.Flag{"f": {Key: "f", Variations: vars}}}
}

func hours(t *testing.T, st store.Store) []store.UsageRow {
	t.Helper()
	var out []store.UsageRow
	err := st.InTx(context.Background(), func(tx store.Tx) (err error) {
		out, err = tx.UsageHours(context.Background(), "f", time.Time{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecorderRollsUpByHourAndDropsUnknown(t *testing.T) {
	st, rs := setup(t)
	now := time.Date(2026, 12, 22, 9, 59, 0, 0, time.UTC)
	var recorded int64
	dropped := map[string]int64{}
	r := usage.NewRecorder(st, slog.New(slog.DiscardHandler), usage.Config{Now: func() time.Time { return now }}, usage.Metrics{
		Recorded: func(_ string, n int64) { recorded += n },
		Dropped:  func(why string, n int64) { dropped[why] += n },
	})
	r.Record(rs, []usage.Count{{Flag: "f", Variation: ptr(0), Count: 3}, {Flag: "f", Count: 2}, {Flag: "typo", Count: 7}, {Flag: "f", Variation: ptr(2), Count: 1}, {Flag: "f", Variation: ptr(-1), Count: 1}})
	now = now.Add(2 * time.Minute)
	r.Record(rs, []usage.Count{{Flag: "f", Variation: ptr(0), Count: 4}})
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := hours(t, st)
	if len(got) != 3 || got[0].Variation != store.UsageDefault || got[0].Count != 2 || got[1].Count != 3 || got[2].Count != 4 || got[2].Hour.Hour() != 10 {
		t.Fatalf("%+v", got)
	}
	if recorded != 9 || dropped["unknown_flag"] != 9 {
		t.Fatalf("recorded %d, dropped %v", recorded, dropped)
	}
}

func TestRecorderKeepsCountsWhileTheStoreIsDown(t *testing.T) {
	st, rs := setup(t)
	r := usage.NewRecorder(st, slog.New(slog.DiscardHandler), usage.Config{}, usage.Metrics{})
	st.set(true)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				r.Record(rs, []usage.Count{{Flag: "f", Variation: ptr(1), Count: 1}})
				_ = r.Flush(context.Background())
			}
		})
	}
	wg.Wait()
	st.set(false)
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, h := range hours(t, st) {
		total += h.Count
	}
	if total != 800 {
		t.Fatalf("stored %d evaluations, want exactly 800", total)
	}
}

func TestRunFlushesOnShutdownAndPrunes(t *testing.T) {
	st, rs := setup(t)
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	r := usage.NewRecorder(st, slog.New(slog.DiscardHandler), usage.Config{FlushInterval: time.Hour, Now: func() time.Time { return now }}, usage.Metrics{})
	for range 2 {
		r.Record(rs, []usage.Count{{Flag: "f", Count: 1}})
		now = now.Add(100 * 24 * time.Hour)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Run(ctx) // returns at once, after a final flush
	if got := hours(t, st); len(got) != 2 {
		t.Fatalf("final flush: %+v", got)
	}
	if err := r.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := hours(t, st); len(got) != 1 {
		t.Fatalf("after prune: %+v", got)
	}
}
