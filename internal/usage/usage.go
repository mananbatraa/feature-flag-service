// Package usage counts flag evaluations reported by SDKs. Reports are summed
// in memory and written to the store as hourly rollups every few seconds, so
// the write load depends on how many flags are in use and not on how many
// clients report. A crash loses at most one flush interval of counts.
package usage

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// Limits on one report. They keep a buggy client from overflowing counters
// or the buffer.
const (
	MaxCounts        = 2000
	MaxCountPerEntry = 1_000_000_000
)

// maxPending bounds the buffer (distinct env+flag+variation+hour) while the
// store is unavailable.
const maxPending = 200_000

// Count is one line of a report: how often a flag served a variation (nil:
// the caller's default) since the client's previous report.
type Count struct {
	Flag      string `json:"flag"`
	Variation *int   `json:"variation"`
	Count     int64  `json:"count"`
}

// Metrics receives counters; nil funcs are ignored.
type Metrics struct {
	Recorded func(env string, n int64)
	Dropped  func(reason string, n int64)
	Flushed  func(err error)
}

// Config tunes a Recorder. Zero values mean 10 seconds and 90 days.
type Config struct {
	FlushInterval time.Duration
	Retention     time.Duration
	Now           func() time.Time
}

type key struct {
	env, flag string
	variation int
	hour      time.Time
}

type pending struct {
	count  int64
	lastAt time.Time
}

// Recorder buffers usage and flushes it to a store. It is safe for
// concurrent use.
type Recorder struct {
	st  store.Store
	log *slog.Logger
	cfg Config
	m   Metrics

	mu  sync.Mutex
	buf map[key]pending
}

// NewRecorder returns a Recorder; call Run to start flushing.
func NewRecorder(st store.Store, log *slog.Logger, cfg Config, m Metrics) *Recorder {
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 10 * time.Second
	}
	if cfg.Retention <= 0 {
		cfg.Retention = 90 * 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if m.Recorded == nil {
		m.Recorded = func(string, int64) {}
	}
	if m.Dropped == nil {
		m.Dropped = func(string, int64) {}
	}
	if m.Flushed == nil {
		m.Flushed = func(error) {}
	}
	return &Recorder{st: st, log: log, cfg: cfg, m: m, buf: map[key]pending{}}
}

// Record adds counts for the environment rs belongs to. Counts are filed
// under the time they arrive, because client clocks cannot be trusted. Flags
// and variations that do not exist in rs are dropped.
func (r *Recorder) Record(rs *eval.Ruleset, counts []Count) {
	now := r.cfg.Now().UTC().Truncate(time.Microsecond)
	hour := now.Truncate(time.Hour)
	var recorded, unknown, full int64
	r.mu.Lock()
	for _, c := range counts {
		f, ok := rs.Flags[c.Flag]
		v := store.UsageDefault
		if c.Variation != nil {
			v = *c.Variation
			ok = ok && v >= 0 && v < len(f.Variations)
		}
		if !ok {
			unknown += c.Count
			continue
		}
		if !r.add(key{rs.Environment, c.Flag, v, hour}, pending{c.Count, now}) {
			full += c.Count
			continue
		}
		recorded += c.Count
	}
	r.mu.Unlock()
	if recorded > 0 {
		r.m.Recorded(rs.Environment, recorded)
	}
	if unknown > 0 {
		r.m.Dropped("unknown_flag", unknown)
	}
	if full > 0 {
		r.m.Dropped("buffer_full", full)
	}
}

// add merges p into the buffer; r.mu must be held.
func (r *Recorder) add(k key, p pending) bool {
	old, ok := r.buf[k]
	if !ok && len(r.buf) >= maxPending {
		return false
	}
	p.count += old.count
	if old.lastAt.After(p.lastAt) {
		p.lastAt = old.lastAt
	}
	r.buf[k] = p
	return true
}

// Flush writes buffered counts in one transaction. If that fails they go
// back into the buffer for the next attempt.
func (r *Recorder) Flush(ctx context.Context) error {
	r.mu.Lock()
	batch := r.buf
	r.buf = make(map[key]pending, len(batch))
	r.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	rows := make([]store.UsageRow, 0, len(batch))
	for k, p := range batch {
		rows = append(rows, store.UsageRow{Env: k.env, Flag: k.flag, Variation: k.variation, Hour: k.hour, Count: p.count, LastAt: p.lastAt})
	}
	err := r.st.InTx(ctx, func(tx store.Tx) error { return tx.AddUsage(ctx, rows) })
	r.m.Flushed(err)
	if err == nil {
		return nil
	}
	var full int64
	r.mu.Lock()
	for k, p := range batch {
		if !r.add(k, p) {
			full += p.count
		}
	}
	r.mu.Unlock()
	if full > 0 {
		r.m.Dropped("buffer_full", full)
	}
	return err
}

// flushDetached flushes even if ctx has ended: cancelling a commit in flight
// leaves it unknown whether the counts were stored, and retrying them would
// then count twice.
func (r *Recorder) flushDetached(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return r.Flush(ctx)
}

// Prune deletes usage older than the retention period.
func (r *Recorder) Prune(ctx context.Context) error {
	before := r.cfg.Now().UTC().Add(-r.cfg.Retention).Truncate(time.Hour)
	var n int64
	err := r.st.InTx(ctx, func(tx store.Tx) (err error) {
		n, err = tx.PruneUsage(ctx, before)
		return err
	})
	if err == nil && n > 0 {
		r.log.Info("pruned flag usage", "rows", n, "before", before)
	}
	return err
}

// Run flushes periodically and prunes hourly until ctx ends, then flushes
// once more.
func (r *Recorder) Run(ctx context.Context) {
	flush := time.NewTicker(r.cfg.FlushInterval)
	defer flush.Stop()
	// Pruning twice is harmless; the jitter only keeps replicas that started
	// together from doing the same work at the same moment.
	prune := time.NewTimer(time.Minute + rand.N(time.Minute))
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := r.flushDetached(ctx); err != nil {
				r.log.Error("final usage flush failed; counts lost", "err", err)
			}
			return
		case <-flush.C:
			if err := r.flushDetached(ctx); err != nil {
				r.log.Warn("usage flush failed; will retry", "err", err)
			}
		case <-prune.C:
			if err := r.Prune(ctx); err != nil && ctx.Err() == nil {
				r.log.Warn("usage pruning failed", "err", err)
			}
			prune.Reset(time.Hour)
		}
	}
}
