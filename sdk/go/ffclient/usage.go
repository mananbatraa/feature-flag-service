package ffclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
)

// Limits the server puts on one report.
const (
	maxUsageCounts = 2000
	maxUsageCount  = 1_000_000_000
)

// reportTimeout bounds one report; closeTimeout bounds all reporting after
// Close.
const (
	reportTimeout = 10 * time.Second
	closeTimeout  = 2 * time.Second
)

// codeDefault stands for "the caller got its default value".
const codeDefault = -1

type usageKey struct {
	flag      string
	variation int
}

// usageCounter counts evaluations between reports. The counters live in a
// copy-on-write map, so counting costs a map lookup and an atomic add; the
// lock is taken only the first time a flag serves a variation. The map never
// outgrows the flags the client has seen, because unknown keys are not counted.
type usageCounter struct {
	mu       sync.Mutex
	counters atomic.Pointer[map[usageKey]*atomic.Int64]
}

func newUsageCounter() *usageCounter {
	u := &usageCounter{}
	u.counters.Store(&map[usageKey]*atomic.Int64{})
	return u
}

func (u *usageCounter) add(k usageKey, n int64) {
	c, ok := (*u.counters.Load())[k]
	if !ok {
		c = u.create(k)
	}
	c.Add(n)
}

func (u *usageCounter) create(k usageKey) *atomic.Int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	cur := *u.counters.Load()
	if c, ok := cur[k]; ok {
		return c
	}
	next := maps.Clone(cur)
	c := &atomic.Int64{}
	next[k] = c
	u.counters.Store(&next)
	return c
}

type usageCount struct {
	Flag      string `json:"flag"`
	Variation *int   `json:"variation"`
	Count     int64  `json:"count"`
}

func (c usageCount) key() usageKey {
	if c.Variation == nil {
		return usageKey{c.Flag, codeDefault}
	}
	return usageKey{c.Flag, *c.Variation}
}

// take removes and returns up to one report's worth of counts.
func (u *usageCounter) take() []usageCount {
	var out []usageCount
	for k, c := range *u.counters.Load() {
		if len(out) == maxUsageCounts {
			break
		}
		n := c.Swap(0)
		if n > maxUsageCount {
			c.Add(n - maxUsageCount)
			n = maxUsageCount
		}
		if n == 0 {
			continue
		}
		uc := usageCount{Flag: k.flag, Count: n}
		if k.variation != codeDefault {
			uc.Variation = &k.variation
		}
		out = append(out, uc)
	}
	return out
}

// count records that key returned r (or, with usedDefault, that the caller
// got its default although the flag exists).
func (c *Client) count(rs *eval.Ruleset, key string, r eval.Result, usedDefault bool) {
	if c.usage == nil || rs == nil {
		return
	}
	k := usageKey{key, codeDefault}
	if r.Variation != nil && !usedDefault {
		k.variation = *r.Variation
	} else if _, ok := rs.Flags[key]; !ok {
		return
	}
	c.usage.add(k, 1)
}

// errUsageUnsupported: the server has no usage endpoint, or rejects the key.
var errUsageUnsupported = errors.New("ffclient: usage reports not accepted")

// reportUsage sends counts until the client closes, then once more.
func (c *Client) reportUsage(ctx context.Context) {
	// Closing the client must not cut off a report in flight: the server may
	// have counted it already, and the final report would count it again. So
	// requests outlive ctx, by at most closeTimeout.
	rctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(closeTimeout, cancel) })()
	for {
		// Jitter, so a fleet deployed at once does not report at once.
		wait := c.cfg.UsageInterval/2 + rand.N(c.cfg.UsageInterval)
		select {
		case <-ctx.Done():
			if err := c.flushUsage(rctx); err != nil && !errors.Is(err, errUsageUnsupported) {
				c.log.Debug("feature flags: final usage report failed", "err", err)
			}
			return
		case <-time.After(wait):
		}
		if err := c.flushUsage(rctx); errors.Is(err, errUsageUnsupported) {
			c.log.Info("feature flags: usage reporting is off", "reason", err)
			return
		} else if err != nil && ctx.Err() == nil {
			c.log.Debug("feature flags: usage report failed; will retry", "err", err)
		}
	}
}

// flushUsage reports everything counted so far. Counts the server did not
// accept are kept for the next report. If only the response is lost they are
// sent twice: usage is an estimate, and over-counting never makes a flag that
// is in use look unused.
func (c *Client) flushUsage(ctx context.Context) error {
	for {
		counts := c.usage.take()
		if len(counts) == 0 {
			return nil
		}
		keep, err := c.postUsage(ctx, counts)
		if keep {
			for _, uc := range counts {
				c.usage.add(uc.key(), uc.Count)
			}
		}
		if err != nil {
			return err
		}
	}
}

func (c *Client) postUsage(ctx context.Context, counts []usageCount) (keep bool, err error) {
	body, err := json.Marshal(map[string]any{"counts": counts})
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/sdk/v1/usage", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.SDKKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch s := resp.StatusCode; {
	case s/100 == 2:
		return false, nil
	case s == http.StatusUnauthorized || s == http.StatusForbidden || s == http.StatusNotFound || s == http.StatusMethodNotAllowed:
		return false, fmt.Errorf("%w: HTTP %d", errUsageUnsupported, s)
	case s == http.StatusTooManyRequests || s >= 500:
		return true, fmt.Errorf("ffclient: usage report: HTTP %d", s)
	default:
		// The report itself is unacceptable; sending it again cannot help.
		return false, fmt.Errorf("ffclient: usage report rejected: HTTP %d", s)
	}
}
