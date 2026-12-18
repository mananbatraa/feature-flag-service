// Package service implements the feature flag domain: creating and changing
// flags, segments, environments and API keys with validation, optimistic
// concurrency, an audit entry for every write, and a change notification for
// every write that SDKs must see.
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// Errors returned by the service (besides *eval.ValidationError).
var (
	ErrNotFound     = store.ErrNotFound
	ErrConflict     = store.ErrConflict
	ErrStale        = store.ErrStale
	ErrUnauthorized = errors.New("unauthorized")
)

// InvalidError is a request that is well-formed but not allowed, such as
// deleting a segment that flags still use.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// Service is the domain API used by the HTTP layer.
type Service struct {
	st  store.Store
	now func() time.Time
}

// New returns a Service over st.
func New(st store.Store) *Service {
	return &Service{st: st, now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func audit(ctx context.Context, tx store.Tx, at time.Time, actor, action, typ, key, env, comment string, before, after any) error {
	e := store.AuditEntry{At: at, Actor: actor, Action: action, ResourceType: typ, ResourceKey: key, Env: env, Comment: comment}
	if before != nil {
		e.Before = mustJSON(before)
	}
	if after != nil {
		e.After = mustJSON(after)
	}
	return tx.InsertAudit(ctx, e)
}

// ---- environments ----

// ListEnvironments returns all environments, oldest first.
func (s *Service) ListEnvironments(ctx context.Context) ([]store.Environment, error) {
	var out []store.Environment
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		out, err = tx.ListEnvironments(ctx)
		return err
	})
	return out, err
}

// CreateEnvironment adds an environment and gives every existing flag a
// default (off) configuration in it.
func (s *Service) CreateEnvironment(ctx context.Context, actor, key, name, color string) (store.Environment, error) {
	if err := eval.ValidateKey(key); err != nil {
		return store.Environment{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = key
	}
	env := store.Environment{Key: key, Name: name, Color: color, CreatedAt: s.now()}
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertEnvironment(ctx, env); err != nil {
			return err
		}
		flags, err := tx.ListFlags(ctx)
		if err != nil {
			return err
		}
		for _, f := range flags {
			v, err := tx.BumpEnvironment(ctx, key)
			if err != nil {
				return err
			}
			if err := tx.PutConfig(ctx, f.Key, key, defaultConfig(f, v, s.now()), 0); err != nil {
				return err
			}
		}
		env, err = tx.GetEnvironment(ctx, key)
		if err != nil {
			return err
		}
		return audit(ctx, tx, s.now(), actor, "environment.create", "environment", key, key, "", nil, env)
	})
	return env, err
}

// ---- flags ----

// FlagView is a flag with its configuration in every environment.
type FlagView struct {
	store.FlagMeta
	Environments map[string]store.EnvConfig `json:"environments"`
}

// ListFlags returns all flags with their per-environment configs.
func (s *Service) ListFlags(ctx context.Context) ([]FlagView, error) {
	var out []FlagView
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		flags, err := tx.ListFlags(ctx)
		if err != nil {
			return err
		}
		envs, err := tx.ListEnvironments(ctx)
		if err != nil {
			return err
		}
		byEnv := map[string]map[string]store.EnvConfig{}
		for _, e := range envs {
			if byEnv[e.Key], err = tx.ConfigsByEnv(ctx, e.Key); err != nil {
				return err
			}
		}
		out = make([]FlagView, len(flags))
		for i, f := range flags {
			v := FlagView{FlagMeta: f, Environments: map[string]store.EnvConfig{}}
			for env, cfgs := range byEnv {
				if c, ok := cfgs[f.Key]; ok {
					v.Environments[env] = c
				}
			}
			out[i] = v
		}
		return nil
	})
	return out, err
}

// GetFlag returns one flag with its per-environment configs.
func (s *Service) GetFlag(ctx context.Context, key string) (FlagView, error) {
	var v FlagView
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		v, err = getFlag(ctx, tx, key)
		return err
	})
	return v, err
}

func getFlag(ctx context.Context, tx store.Tx, key string) (FlagView, error) {
	f, err := tx.GetFlag(ctx, key)
	if err != nil {
		return FlagView{}, err
	}
	cfgs, err := tx.ConfigsByFlag(ctx, key)
	if err != nil {
		return FlagView{}, err
	}
	return FlagView{FlagMeta: f, Environments: cfgs}, nil
}

// CreateFlagInput describes a new flag. OnVariation is served by the
// fallthrough once the flag is enabled; OffVariation while it is disabled.
// They default to the first and last variation.
type CreateFlagInput struct {
	Key          string           `json:"key"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	Kind         eval.Kind        `json:"kind"`
	Variations   []eval.Variation `json:"variations"`
	Tags         []string         `json:"tags"`
	OnVariation  *int             `json:"onVariation"`
	OffVariation *int             `json:"offVariation"`
}

// BooleanVariations is the default variation list for boolean flags.
func BooleanVariations() []eval.Variation {
	return []eval.Variation{{Value: json.RawMessage("true"), Name: "On"}, {Value: json.RawMessage("false"), Name: "Off"}}
}

func defaultConfig(f store.FlagMeta, version int64, now time.Time) store.EnvConfig {
	on, off := 0, len(f.Variations)-1
	return store.EnvConfig{
		OffVariation:  off,
		Fallthrough:   eval.Serve{Variation: &on},
		Targets:       []eval.Target{},
		Rules:         []eval.Rule{},
		Prerequisites: []eval.Prerequisite{},
		Salt:          randomHex(8),
		Version:       version,
		UpdatedAt:     now,
	}
}

func normalizeTags(tags []string) []string {
	out := []string{}
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// CreateFlag creates a flag, disabled in every environment.
func (s *Service) CreateFlag(ctx context.Context, actor string, in CreateFlagInput) (FlagView, error) {
	if in.Kind == "" {
		in.Kind = eval.KindBoolean
	}
	if in.Kind == eval.KindBoolean && len(in.Variations) == 0 {
		in.Variations = BooleanVariations()
	}
	if err := eval.ValidateKey(in.Key); err != nil {
		return FlagView{}, err
	}
	if err := eval.ValidateVariations(in.Kind, in.Variations); err != nil {
		return FlagView{}, err
	}
	n := len(in.Variations)
	for name, p := range map[string]*int{"onVariation": in.OnVariation, "offVariation": in.OffVariation} {
		if p != nil && (*p < 0 || *p >= n) {
			return FlagView{}, &eval.ValidationError{Problems: []eval.Problem{{Field: name, Message: "variation index out of range"}}}
		}
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = in.Key
	}
	now := s.now()
	meta := store.FlagMeta{
		Key: in.Key, Name: in.Name, Description: in.Description, Kind: in.Kind,
		Variations: in.Variations, Tags: normalizeTags(in.Tags), CreatedAt: now, UpdatedAt: now,
	}
	var view FlagView
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if err := tx.InsertFlag(ctx, meta); err != nil {
			return err
		}
		envs, err := tx.ListEnvironments(ctx)
		if err != nil {
			return err
		}
		for _, e := range envs {
			v, err := tx.BumpEnvironment(ctx, e.Key)
			if err != nil {
				return err
			}
			c := defaultConfig(meta, v, now)
			if in.OnVariation != nil {
				c.Fallthrough = eval.Serve{Variation: in.OnVariation}
			}
			if in.OffVariation != nil {
				c.OffVariation = *in.OffVariation
			}
			if err := tx.PutConfig(ctx, meta.Key, e.Key, c, 0); err != nil {
				return err
			}
			if err := tx.Publish(ctx, store.Change{Env: e.Key, Kind: store.ChangeFlag, Key: meta.Key, EnvVersion: v}); err != nil {
				return err
			}
		}
		if view, err = getFlag(ctx, tx, meta.Key); err != nil {
			return err
		}
		return audit(ctx, tx, now, actor, "flag.create", "flag", meta.Key, "", "", nil, view)
	})
	return view, err
}

// UpdateFlagInput changes a flag's definition. Nil fields are unchanged.
// Variations may be renamed or given new values but not added or removed,
// because targeting refers to them by index.
type UpdateFlagInput struct {
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	Tags        []string         `json:"tags"`
	Variations  []eval.Variation `json:"variations"`
	Comment     string           `json:"comment"`
}

// UpdateFlag changes a flag's definition.
func (s *Service) UpdateFlag(ctx context.Context, actor, key string, in UpdateFlagInput) (FlagView, error) {
	var view FlagView
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		before, err := getFlag(ctx, tx, key)
		if err != nil {
			return err
		}
		m := before.FlagMeta
		if in.Name != nil {
			if strings.TrimSpace(*in.Name) == "" {
				return invalid("name cannot be empty")
			}
			m.Name = *in.Name
		}
		if in.Description != nil {
			m.Description = *in.Description
		}
		if in.Tags != nil {
			m.Tags = normalizeTags(in.Tags)
		}
		sdkVisible := false
		if in.Variations != nil {
			if len(in.Variations) != len(m.Variations) {
				return invalid("variations can be edited but not added or removed (have %d, got %d)", len(m.Variations), len(in.Variations))
			}
			if err := eval.ValidateVariations(m.Kind, in.Variations); err != nil {
				return err
			}
			m.Variations = in.Variations
			sdkVisible = true
		}
		m.UpdatedAt = s.now()
		if err := tx.UpdateFlag(ctx, m); err != nil {
			return err
		}
		if sdkVisible {
			if err := s.touchAllEnvs(ctx, tx, key); err != nil {
				return err
			}
		}
		if view, err = getFlag(ctx, tx, key); err != nil {
			return err
		}
		return audit(ctx, tx, m.UpdatedAt, actor, "flag.update", "flag", key, "", in.Comment, before.FlagMeta, view.FlagMeta)
	})
	return view, err
}

// touchAllEnvs gives a flag a new version in every environment and notifies
// SDKs, after a change to its environment-independent definition.
func (s *Service) touchAllEnvs(ctx context.Context, tx store.Tx, key string) error {
	cfgs, err := tx.ConfigsByFlag(ctx, key)
	if err != nil {
		return err
	}
	envs := make([]string, 0, len(cfgs))
	for e := range cfgs {
		envs = append(envs, e)
	}
	slices.Sort(envs) // fixed lock order across writers
	for _, env := range envs {
		c := cfgs[env]
		prev := c.Version
		v, err := tx.BumpEnvironment(ctx, env)
		if err != nil {
			return err
		}
		c.Version, c.UpdatedAt = v, s.now()
		if err := tx.PutConfig(ctx, key, env, c, prev); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeFlag, Key: key, EnvVersion: v}); err != nil {
			return err
		}
	}
	return nil
}

// SetArchived archives or restores a flag. Archived flags are hidden from
// SDK evaluation (they return the caller's default) but keep their history.
func (s *Service) SetArchived(ctx context.Context, actor, key string, archived bool) (FlagView, error) {
	var view FlagView
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		m, err := tx.GetFlag(ctx, key)
		if err != nil {
			return err
		}
		if m.Archived == archived {
			view, err = getFlag(ctx, tx, key)
			return err
		}
		if archived {
			if dep, err := dependents(ctx, tx, key); err != nil {
				return err
			} else if dep != "" {
				return invalid("flag %q is a prerequisite of %s", key, dep)
			}
		}
		m.Archived, m.UpdatedAt = archived, s.now()
		if err := tx.UpdateFlag(ctx, m); err != nil {
			return err
		}
		if err := s.touchAllEnvs(ctx, tx, key); err != nil {
			return err
		}
		if view, err = getFlag(ctx, tx, key); err != nil {
			return err
		}
		action := "flag.archive"
		if !archived {
			action = "flag.restore"
		}
		return audit(ctx, tx, m.UpdatedAt, actor, action, "flag", key, "", "", nil, nil)
	})
	return view, err
}

// dependents names flags (in any environment) that have key as a
// prerequisite, or "" if there are none.
func dependents(ctx context.Context, tx store.Tx, key string) (string, error) {
	envs, err := tx.ListEnvironments(ctx)
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range envs {
		cfgs, err := tx.ConfigsByEnv(ctx, e.Key)
		if err != nil {
			return "", err
		}
		for fk, c := range cfgs {
			for _, p := range c.Prerequisites {
				if p.Key == key {
					found = append(found, fmt.Sprintf("%q in %s", fk, e.Key))
				}
			}
		}
	}
	slices.Sort(found)
	return strings.Join(found, ", "), nil
}

// DeleteFlag permanently removes an archived flag.
func (s *Service) DeleteFlag(ctx context.Context, actor, key string) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		before, err := getFlag(ctx, tx, key)
		if err != nil {
			return err
		}
		if !before.Archived {
			return invalid("archive flag %q before deleting it", key)
		}
		if dep, err := dependents(ctx, tx, key); err != nil {
			return err
		} else if dep != "" {
			return invalid("flag %q is a prerequisite of %s", key, dep)
		}
		envs := make([]string, 0, len(before.Environments))
		for e := range before.Environments {
			envs = append(envs, e)
		}
		slices.Sort(envs)
		versions := map[string]int64{}
		for _, e := range envs {
			if versions[e], err = tx.BumpEnvironment(ctx, e); err != nil {
				return err
			}
		}
		if err := tx.DeleteFlag(ctx, key); err != nil {
			return err
		}
		for _, e := range envs {
			if err := tx.Publish(ctx, store.Change{Env: e, Kind: store.ChangeFlag, Key: key, Deleted: true, EnvVersion: versions[e]}); err != nil {
				return err
			}
		}
		return audit(ctx, tx, s.now(), actor, "flag.delete", "flag", key, "", "", before, nil)
	})
}

// ConfigInput is a flag's complete targeting in one environment.
type ConfigInput struct {
	Enabled       bool                `json:"enabled"`
	OffVariation  int                 `json:"offVariation"`
	Fallthrough   eval.Serve          `json:"fallthrough"`
	Targets       []eval.Target       `json:"targets"`
	Rules         []eval.Rule         `json:"rules"`
	Prerequisites []eval.Prerequisite `json:"prerequisites"`
	// Version must equal the stored version (optimistic concurrency).
	Version int64  `json:"version"`
	Comment string `json:"comment"`
}

// UpdateConfig replaces a flag's targeting in env.
func (s *Service) UpdateConfig(ctx context.Context, actor, key, env string, in ConfigInput) (store.EnvConfig, error) {
	var out store.EnvConfig
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		v, err := tx.BumpEnvironment(ctx, env)
		if err != nil {
			return err
		}
		meta, err := tx.GetFlag(ctx, key)
		if err != nil {
			return err
		}
		before, err := tx.GetConfig(ctx, key, env)
		if err != nil {
			return err
		}
		if in.Version != before.Version {
			return ErrStale
		}
		c := store.EnvConfig{
			Enabled: in.Enabled, OffVariation: in.OffVariation, Fallthrough: in.Fallthrough,
			Targets: nonNil(in.Targets), Rules: nonNil(in.Rules), Prerequisites: nonNil(in.Prerequisites),
			Salt: before.Salt, Version: v, UpdatedAt: s.now(),
		}
		if err := s.checkConfig(ctx, tx, meta, env, c); err != nil {
			return err
		}
		if err := tx.PutConfig(ctx, key, env, c, before.Version); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeFlag, Key: key, EnvVersion: v}); err != nil {
			return err
		}
		out = c
		return audit(ctx, tx, c.UpdatedAt, actor, "flag.targeting", "flag", key, env, in.Comment, before, c)
	})
	return out, err
}

// SetEnabled turns a flag on or off in env without touching its targeting
// (no version needed: a toggle is safe to apply on top of any edit).
func (s *Service) SetEnabled(ctx context.Context, actor, key, env string, enabled bool, comment string) (store.EnvConfig, error) {
	var out store.EnvConfig
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		v, err := tx.BumpEnvironment(ctx, env)
		if err != nil {
			return err
		}
		if _, err := tx.GetFlag(ctx, key); err != nil {
			return err
		}
		c, err := tx.GetConfig(ctx, key, env)
		if err != nil {
			return err
		}
		if c.Enabled == enabled {
			out = c
			return nil
		}
		prev := c.Version
		c.Enabled, c.Version, c.UpdatedAt = enabled, v, s.now()
		if err := tx.PutConfig(ctx, key, env, c, prev); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeFlag, Key: key, EnvVersion: v}); err != nil {
			return err
		}
		out = c
		action := "flag.turn_off"
		if enabled {
			action = "flag.turn_on"
		}
		return audit(ctx, tx, c.UpdatedAt, actor, action, "flag", key, env, comment, nil, nil)
	})
	return out, err
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// checkConfig validates a config and its references: prerequisite flags and
// segments must exist in env, and prerequisites must not form a cycle.
func (s *Service) checkConfig(ctx context.Context, tx store.Tx, meta store.FlagMeta, env string, c store.EnvConfig) error {
	f := store.ToEval(meta, c)
	if err := eval.ValidateFlag(&f); err != nil {
		return err
	}
	var problems []eval.Problem
	cfgs, err := tx.ConfigsByEnv(ctx, env)
	if err != nil {
		return err
	}
	for i, p := range c.Prerequisites {
		pm, err := tx.GetFlag(ctx, p.Key)
		if errors.Is(err, store.ErrNotFound) {
			problems = append(problems, eval.Problem{Field: fmt.Sprintf("prerequisites[%d].key", i), Message: fmt.Sprintf("flag %q does not exist", p.Key)})
			continue
		} else if err != nil {
			return err
		}
		if p.Variation >= len(pm.Variations) {
			problems = append(problems, eval.Problem{Field: fmt.Sprintf("prerequisites[%d].variation", i), Message: "variation index out of range"})
		}
	}
	// Cycle check over the env's prerequisite graph with this config applied.
	graph := map[string][]string{}
	for k, other := range cfgs {
		for _, p := range other.Prerequisites {
			graph[k] = append(graph[k], p.Key)
		}
	}
	graph[meta.Key] = nil
	for _, p := range c.Prerequisites {
		graph[meta.Key] = append(graph[meta.Key], p.Key)
	}
	if reaches(graph, meta.Key, meta.Key, map[string]bool{}) {
		problems = append(problems, eval.Problem{Field: "prerequisites", Message: "prerequisites form a cycle"})
	}
	segs, err := tx.ListSegments(ctx, env)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, sg := range segs {
		known[sg.Key] = true
	}
	for i, r := range c.Rules {
		for j, cl := range r.Clauses {
			if cl.Op != eval.OpSegmentMatch {
				continue
			}
			for k, v := range cl.Values {
				if key, _ := v.(string); !known[key] {
					problems = append(problems, eval.Problem{Field: fmt.Sprintf("rules[%d].clauses[%d].values[%d]", i, j, k), Message: fmt.Sprintf("segment %v does not exist in %s", v, env)})
				}
			}
		}
	}
	if len(problems) > 0 {
		return &eval.ValidationError{Problems: problems}
	}
	return nil
}

func reaches(g map[string][]string, from, target string, seen map[string]bool) bool {
	for _, next := range g[from] {
		if next == target {
			return true
		}
		if !seen[next] {
			seen[next] = true
			if reaches(g, next, target, seen) {
				return true
			}
		}
	}
	return false
}

// ---- segments ----

// SegmentInput creates or replaces a segment.
type SegmentInput struct {
	Key         string             `json:"key"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Included    []string           `json:"included"`
	Excluded    []string           `json:"excluded"`
	Rules       []eval.SegmentRule `json:"rules"`
	Version     int64              `json:"version"`
	Comment     string             `json:"comment"`
}

// ListSegments returns the segments of env.
func (s *Service) ListSegments(ctx context.Context, env string) ([]store.Segment, error) {
	var out []store.Segment
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetEnvironment(ctx, env); err != nil {
			return err
		}
		var err error
		out, err = tx.ListSegments(ctx, env)
		return err
	})
	return out, err
}

// GetSegment returns one segment.
func (s *Service) GetSegment(ctx context.Context, env, key string) (store.Segment, error) {
	var out store.Segment
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		out, err = tx.GetSegment(ctx, env, key)
		return err
	})
	return out, err
}

// SaveSegment creates a segment (create true) or replaces one whose version
// is in.Version.
func (s *Service) SaveSegment(ctx context.Context, actor, env string, in SegmentInput, create bool) (store.Segment, error) {
	var out store.Segment
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		v, err := tx.BumpEnvironment(ctx, env)
		if err != nil {
			return err
		}
		now := s.now()
		seg := store.Segment{
			Segment: eval.Segment{
				Key: in.Key, Name: in.Name, Description: in.Description,
				Included: dedupe(in.Included), Excluded: dedupe(in.Excluded), Rules: nonNil(in.Rules), Version: v,
			},
			Env: env, CreatedAt: now, UpdatedAt: now,
		}
		if strings.TrimSpace(seg.Name) == "" {
			seg.Name = seg.Key
		}
		var before *store.Segment
		prev := int64(0)
		if create {
			seg.Salt = randomHex(8)
		} else {
			cur, err := tx.GetSegment(ctx, env, in.Key)
			if err != nil {
				return err
			}
			if cur.Version != in.Version {
				return ErrStale
			}
			before, prev = &cur, cur.Version
			seg.Salt, seg.CreatedAt = cur.Salt, cur.CreatedAt
		}
		if err := eval.ValidateSegment(&seg.Segment); err != nil {
			return err
		}
		if err := tx.PutSegment(ctx, seg, prev); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeSegment, Key: seg.Key, EnvVersion: v}); err != nil {
			return err
		}
		out = seg
		action := "segment.update"
		var b any
		if create {
			action = "segment.create"
		} else {
			b = before
		}
		return audit(ctx, tx, now, actor, action, "segment", seg.Key, env, in.Comment, b, seg)
	})
	return out, err
}

func dedupe(in []string) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// DeleteSegment removes a segment that no flag in env refers to.
func (s *Service) DeleteSegment(ctx context.Context, actor, env, key string) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		v, err := tx.BumpEnvironment(ctx, env)
		if err != nil {
			return err
		}
		before, err := tx.GetSegment(ctx, env, key)
		if err != nil {
			return err
		}
		cfgs, err := tx.ConfigsByEnv(ctx, env)
		if err != nil {
			return err
		}
		var users []string
		for fk, c := range cfgs {
			for _, r := range c.Rules {
				for _, cl := range r.Clauses {
					if cl.Op == eval.OpSegmentMatch && slices.Contains(cl.Values, any(key)) {
						users = append(users, fk)
					}
				}
			}
		}
		if len(users) > 0 {
			slices.Sort(users)
			return invalid("segment %q is used by flags: %s", key, strings.Join(slices.Compact(users), ", "))
		}
		if err := tx.DeleteSegment(ctx, env, key); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeSegment, Key: key, Deleted: true, EnvVersion: v}); err != nil {
			return err
		}
		return audit(ctx, tx, s.now(), actor, "segment.delete", "segment", key, env, "", before, nil)
	})
}

// ---- API keys ----

// keyPrefix marks SDK keys so they are recognisable in logs and by secret
// scanners.
const keyPrefix = "ffsdk_"

func hashKey(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// CreateAPIKey issues an SDK key for env. The secret is returned only here.
func (s *Service) CreateAPIKey(ctx context.Context, actor, env, name string) (store.APIKey, string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return store.APIKey{}, "", err
	}
	secret := keyPrefix + base64.RawURLEncoding.EncodeToString(raw)
	if strings.TrimSpace(name) == "" {
		name = "SDK key"
	}
	k := store.APIKey{
		ID: "key_" + randomHex(8), Env: env, Name: name, Prefix: secret[:len(keyPrefix)+6],
		Hash: hashKey(secret), CreatedAt: s.now(),
	}
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetEnvironment(ctx, env); err != nil {
			return err
		}
		if err := tx.InsertAPIKey(ctx, k); err != nil {
			return err
		}
		return audit(ctx, tx, k.CreatedAt, actor, "apikey.create", "apikey", k.ID, env, "", nil, k)
	})
	if err != nil {
		return store.APIKey{}, "", err
	}
	return k, secret, nil
}

// ListAPIKeys returns env's keys (without secrets).
func (s *Service) ListAPIKeys(ctx context.Context, env string) ([]store.APIKey, error) {
	var out []store.APIKey
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetEnvironment(ctx, env); err != nil {
			return err
		}
		var err error
		out, err = tx.ListAPIKeys(ctx, env)
		return err
	})
	return out, err
}

// RevokeAPIKey revokes a key; open SDK streams using it are disconnected.
func (s *Service) RevokeAPIKey(ctx context.Context, actor, env, id string) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		k, err := tx.GetAPIKey(ctx, id)
		if err != nil {
			return err
		}
		if k.Env != env {
			return ErrNotFound
		}
		if k.RevokedAt != nil {
			return nil
		}
		if err := tx.RevokeAPIKey(ctx, id, s.now()); err != nil {
			return err
		}
		if err := tx.Publish(ctx, store.Change{Env: env, Kind: store.ChangeAPIKey, Key: id, Deleted: true}); err != nil {
			return err
		}
		return audit(ctx, tx, s.now(), actor, "apikey.revoke", "apikey", id, env, "", nil, nil)
	})
}

// Authenticate resolves an SDK key secret to its (unrevoked) key record.
func (s *Service) Authenticate(ctx context.Context, secret string) (store.APIKey, error) {
	if !strings.HasPrefix(secret, keyPrefix) {
		return store.APIKey{}, ErrUnauthorized
	}
	var k store.APIKey
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		k, err = tx.GetAPIKeyByHash(ctx, hashKey(secret))
		return err
	})
	if errors.Is(err, store.ErrNotFound) || (err == nil && k.RevokedAt != nil) {
		return store.APIKey{}, ErrUnauthorized
	}
	return k, err
}

// ---- audit and SDK data ----

// ListAudit returns audit entries, newest first.
func (s *Service) ListAudit(ctx context.Context, f store.AuditFilter) ([]store.AuditEntry, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	var out []store.AuditEntry
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		out, err = tx.ListAudit(ctx, f)
		return err
	})
	return out, err
}

// Ruleset loads a full snapshot of env for SDKs.
func (s *Service) Ruleset(ctx context.Context, env string) (*eval.Ruleset, error) {
	var rs *eval.Ruleset
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		e, err := tx.GetEnvironment(ctx, env)
		if err != nil {
			return err
		}
		flags, err := tx.ListFlags(ctx)
		if err != nil {
			return err
		}
		cfgs, err := tx.ConfigsByEnv(ctx, env)
		if err != nil {
			return err
		}
		segs, err := tx.ListSegments(ctx, env)
		if err != nil {
			return err
		}
		rs = &eval.Ruleset{Environment: env, Version: e.Version, Flags: map[string]eval.Flag{}, Segments: map[string]eval.Segment{}}
		for _, f := range flags {
			if c, ok := cfgs[f.Key]; ok {
				rs.Flags[f.Key] = store.ToEval(f, c)
			}
		}
		for _, sg := range segs {
			rs.Segments[sg.Key] = sg.Segment
		}
		return nil
	})
	return rs, err
}

// FlagForEnv loads one flag in its evaluable form.
func (s *Service) FlagForEnv(ctx context.Context, env, key string) (eval.Flag, error) {
	var f eval.Flag
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		m, err := tx.GetFlag(ctx, key)
		if err != nil {
			return err
		}
		c, err := tx.GetConfig(ctx, key, env)
		if err != nil {
			return err
		}
		f = store.ToEval(m, c)
		return nil
	})
	return f, err
}

// SegmentForEnv loads one segment in its evaluable form.
func (s *Service) SegmentForEnv(ctx context.Context, env, key string) (eval.Segment, error) {
	sg, err := s.GetSegment(ctx, env, key)
	return sg.Segment, err
}

// Bootstrap creates the given environments if the store has none, so a fresh
// install is usable immediately.
func (s *Service) Bootstrap(ctx context.Context, envs []string) error {
	existing, err := s.ListEnvironments(ctx)
	if err != nil || len(existing) > 0 {
		return err
	}
	colors := []string{"#3b82f6", "#f59e0b", "#ef4444", "#10b981", "#8b5cf6"}
	for i, e := range envs {
		name := strings.ToUpper(e[:1]) + e[1:]
		if _, err := s.CreateEnvironment(ctx, "system", e, name, colors[i%len(colors)]); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return nil
}
