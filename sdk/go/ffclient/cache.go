package ffclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
)

// cacheFile is the on-disk format of Config.CacheFile. The key fingerprint
// stops a process that switched SDK keys (and so, perhaps, environments)
// from serving another environment's flags.
type cacheFile struct {
	KeyFingerprint string        `json:"keyFingerprint"`
	SavedAt        time.Time     `json:"savedAt"`
	Ruleset        *eval.Ruleset `json:"ruleset"`
}

func fingerprint(sdkKey string) string {
	sum := sha256.Sum256([]byte("ffclient-cache:" + sdkKey))
	return hex.EncodeToString(sum[:8])
}

// loadCache reads the cache file, returning nil if it is missing, unreadable
// or for a different key.
func (c *Client) loadCache() *eval.Ruleset {
	b, err := os.ReadFile(c.cfg.CacheFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.log.Warn("feature flags: cannot read cache file", "path", c.cfg.CacheFile, "err", err)
		}
		return nil
	}
	var f cacheFile
	if err := json.Unmarshal(b, &f); err != nil || f.Ruleset == nil {
		c.log.Warn("feature flags: ignoring corrupt cache file", "path", c.cfg.CacheFile)
		return nil
	}
	if f.KeyFingerprint != fingerprint(c.cfg.SDKKey) {
		c.log.Info("feature flags: ignoring cache file written for another SDK key", "path", c.cfg.CacheFile)
		return nil
	}
	return f.Ruleset
}

// writeCache saves rs atomically (temp file + rename), so a crash mid-write
// never leaves a truncated cache behind.
func (c *Client) writeCache(rs *eval.Ruleset) error {
	b, err := json.Marshal(cacheFile{KeyFingerprint: fingerprint(c.cfg.SDKKey), SavedAt: time.Now().UTC(), Ruleset: rs})
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.cfg.CacheFile)
	tmp, err := os.CreateTemp(dir, ".ffclient-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.cfg.CacheFile)
}

// persist writes the ruleset whenever it changes, coalescing bursts of
// updates into one write, until ctx ends (with a final write if needed).
func (c *Client) persist(ctx context.Context) {
	var written *eval.Ruleset
	save := func() {
		rs := c.rs.Load()
		if rs == nil || rs == written || c.fromCache.Load() {
			return
		}
		if err := c.writeCache(rs); err != nil {
			c.log.Warn("feature flags: cache write failed", "path", c.cfg.CacheFile, "err", err)
			return
		}
		written = rs
	}
	for {
		select {
		case <-ctx.Done():
			save()
			return
		case <-c.dirty:
			save()
			// Coalesce: a burst of patches within this window is one write.
			select {
			case <-ctx.Done():
				save()
				return
			case <-time.After(c.cfg.CacheWriteDelay):
			}
			save()
		}
	}
}

func (c *Client) markDirty() {
	if c.dirty == nil {
		return
	}
	select {
	case c.dirty <- struct{}{}:
	default:
	}
}

// NewFromFile returns an offline client serving the ruleset in path: either
// a cache file written by Config.CacheFile, or the JSON served by
// GET /sdk/v1/ruleset (handy for tests and local development).
func NewFromFile(path string) (*Client, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var probe struct {
		Ruleset *eval.Ruleset `json:"ruleset"`
	}
	if err := json.Unmarshal(b, &probe); err == nil && probe.Ruleset != nil {
		return NewFromRuleset(probe.Ruleset), nil
	}
	var rs eval.Ruleset
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("ffclient: %s is not a ruleset: %w", path, err)
	}
	if rs.Flags == nil {
		rs.Flags = map[string]eval.Flag{}
	}
	if rs.Segments == nil {
		rs.Segments = map[string]eval.Segment{}
	}
	return NewFromRuleset(&rs), nil
}
