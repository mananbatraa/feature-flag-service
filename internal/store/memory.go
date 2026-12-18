package store

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Memory is an in-process Store for development, demos and tests. A
// transaction works on a copy of the state that replaces the original on
// commit; values are deep-copied in and out so callers cannot alias it.
type Memory struct {
	mu        sync.Mutex
	st        *memState
	listenMu  sync.Mutex
	listeners map[int]func(Change)
	nextL     int
}

type memState struct {
	envs     map[string]Environment
	flags    map[string]FlagMeta
	configs  map[[2]string]EnvConfig // {env, flag}
	segments map[[2]string]Segment   // {env, key}
	keys     map[string]APIKey
	audit    []AuditEntry
	auditSeq int64
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{
		st: &memState{
			envs:     map[string]Environment{},
			flags:    map[string]FlagMeta{},
			configs:  map[[2]string]EnvConfig{},
			segments: map[[2]string]Segment{},
			keys:     map[string]APIKey{},
		},
		listeners: map[int]func(Change){},
	}
}

func (s *memState) clone() *memState {
	return &memState{
		envs:     maps.Clone(s.envs),
		flags:    maps.Clone(s.flags),
		configs:  maps.Clone(s.configs),
		segments: maps.Clone(s.segments),
		keys:     maps.Clone(s.keys),
		audit:    slices.Clone(s.audit),
		auditSeq: s.auditSeq,
	}
}

// deep copies v through JSON so stored values never share slices or maps
// with callers.
func deep[T any](v T) T {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

// InTx implements Store.
func (m *Memory) InTx(ctx context.Context, fn func(Tx) error) error {
	m.mu.Lock()
	tx := &memTx{st: m.st.clone()}
	if err := fn(tx); err != nil {
		m.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.st = tx.st
	m.mu.Unlock()

	m.listenMu.Lock()
	fns := slices.Collect(maps.Values(m.listeners))
	m.listenMu.Unlock()
	for _, c := range tx.changes {
		for _, f := range fns {
			f(c)
		}
	}
	return nil
}

// Listen implements Store.
func (m *Memory) Listen(ctx context.Context, fn func(Change)) error {
	m.listenMu.Lock()
	id := m.nextL
	m.nextL++
	m.listeners[id] = fn
	m.listenMu.Unlock()
	<-ctx.Done()
	m.listenMu.Lock()
	delete(m.listeners, id)
	m.listenMu.Unlock()
	return nil
}

// Ping implements Store.
func (m *Memory) Ping(context.Context) error { return nil }

// Close implements Store.
func (m *Memory) Close() {}

type memTx struct {
	st      *memState
	changes []Change
}

func (t *memTx) ListEnvironments(context.Context) ([]Environment, error) {
	out := slices.Collect(maps.Values(t.st.envs))
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func (t *memTx) GetEnvironment(_ context.Context, key string) (Environment, error) {
	e, ok := t.st.envs[key]
	if !ok {
		return Environment{}, ErrNotFound
	}
	return e, nil
}

func (t *memTx) InsertEnvironment(_ context.Context, e Environment) error {
	if _, ok := t.st.envs[e.Key]; ok {
		return ErrConflict
	}
	t.st.envs[e.Key] = e
	return nil
}

func (t *memTx) BumpEnvironment(_ context.Context, key string) (int64, error) {
	e, ok := t.st.envs[key]
	if !ok {
		return 0, ErrNotFound
	}
	e.Version++
	t.st.envs[key] = e
	return e.Version, nil
}

func (t *memTx) ListFlags(context.Context) ([]FlagMeta, error) {
	out := make([]FlagMeta, 0, len(t.st.flags))
	for _, f := range t.st.flags {
		out = append(out, deep(f))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (t *memTx) GetFlag(_ context.Context, key string) (FlagMeta, error) {
	f, ok := t.st.flags[key]
	if !ok {
		return FlagMeta{}, ErrNotFound
	}
	return deep(f), nil
}

func (t *memTx) InsertFlag(_ context.Context, f FlagMeta) error {
	if _, ok := t.st.flags[f.Key]; ok {
		return ErrConflict
	}
	t.st.flags[f.Key] = deep(f)
	return nil
}

func (t *memTx) UpdateFlag(_ context.Context, f FlagMeta) error {
	if _, ok := t.st.flags[f.Key]; !ok {
		return ErrNotFound
	}
	t.st.flags[f.Key] = deep(f)
	return nil
}

func (t *memTx) DeleteFlag(_ context.Context, key string) error {
	if _, ok := t.st.flags[key]; !ok {
		return ErrNotFound
	}
	delete(t.st.flags, key)
	for k := range t.st.configs {
		if k[1] == key {
			delete(t.st.configs, k)
		}
	}
	return nil
}

func (t *memTx) GetConfig(_ context.Context, flag, env string) (EnvConfig, error) {
	c, ok := t.st.configs[[2]string{env, flag}]
	if !ok {
		return EnvConfig{}, ErrNotFound
	}
	return deep(c), nil
}

func (t *memTx) ConfigsByEnv(_ context.Context, env string) (map[string]EnvConfig, error) {
	out := map[string]EnvConfig{}
	for k, c := range t.st.configs {
		if k[0] == env {
			out[k[1]] = deep(c)
		}
	}
	return out, nil
}

func (t *memTx) ConfigsByFlag(_ context.Context, flag string) (map[string]EnvConfig, error) {
	out := map[string]EnvConfig{}
	for k, c := range t.st.configs {
		if k[1] == flag {
			out[k[0]] = deep(c)
		}
	}
	return out, nil
}

func (t *memTx) PutConfig(_ context.Context, flag, env string, c EnvConfig, prev int64) error {
	if _, ok := t.st.flags[flag]; !ok {
		return ErrNotFound
	}
	if _, ok := t.st.envs[env]; !ok {
		return ErrNotFound
	}
	k := [2]string{env, flag}
	cur, exists := t.st.configs[k]
	switch {
	case prev == 0 && exists:
		return ErrConflict
	case prev != 0 && (!exists || cur.Version != prev):
		return ErrStale
	}
	t.st.configs[k] = deep(c)
	return nil
}

func (t *memTx) ListSegments(_ context.Context, env string) ([]Segment, error) {
	out := []Segment{}
	for k, s := range t.st.segments {
		if k[0] == env {
			out = append(out, deep(s))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (t *memTx) GetSegment(_ context.Context, env, key string) (Segment, error) {
	s, ok := t.st.segments[[2]string{env, key}]
	if !ok {
		return Segment{}, ErrNotFound
	}
	return deep(s), nil
}

func (t *memTx) PutSegment(_ context.Context, s Segment, prev int64) error {
	if _, ok := t.st.envs[s.Env]; !ok {
		return ErrNotFound
	}
	k := [2]string{s.Env, s.Key}
	cur, exists := t.st.segments[k]
	switch {
	case prev == 0 && exists:
		return ErrConflict
	case prev != 0 && (!exists || cur.Version != prev):
		return ErrStale
	}
	t.st.segments[k] = deep(s)
	return nil
}

func (t *memTx) DeleteSegment(_ context.Context, env, key string) error {
	k := [2]string{env, key}
	if _, ok := t.st.segments[k]; !ok {
		return ErrNotFound
	}
	delete(t.st.segments, k)
	return nil
}

func (t *memTx) InsertAPIKey(_ context.Context, k APIKey) error {
	if _, ok := t.st.envs[k.Env]; !ok {
		return ErrNotFound
	}
	if _, ok := t.st.keys[k.ID]; ok {
		return ErrConflict
	}
	t.st.keys[k.ID] = k
	return nil
}

func (t *memTx) ListAPIKeys(_ context.Context, env string) ([]APIKey, error) {
	out := []APIKey{}
	for _, k := range t.st.keys {
		if k.Env == env {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (t *memTx) GetAPIKey(_ context.Context, id string) (APIKey, error) {
	k, ok := t.st.keys[id]
	if !ok {
		return APIKey{}, ErrNotFound
	}
	return k, nil
}

func (t *memTx) GetAPIKeyByHash(_ context.Context, hash string) (APIKey, error) {
	for _, k := range t.st.keys {
		if k.Hash == hash {
			return k, nil
		}
	}
	return APIKey{}, ErrNotFound
}

func (t *memTx) RevokeAPIKey(_ context.Context, id string, at time.Time) error {
	k, ok := t.st.keys[id]
	if !ok {
		return ErrNotFound
	}
	if k.RevokedAt == nil {
		k.RevokedAt = &at
		t.st.keys[id] = k
	}
	return nil
}

func (t *memTx) InsertAudit(_ context.Context, e AuditEntry) error {
	t.st.auditSeq++
	e.ID = t.st.auditSeq
	t.st.audit = append(t.st.audit, e)
	return nil
}

func (t *memTx) ListAudit(_ context.Context, f AuditFilter) ([]AuditEntry, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	out := []AuditEntry{}
	for i := len(t.st.audit) - 1; i >= 0 && len(out) < limit; i-- {
		e := t.st.audit[i]
		switch {
		case f.BeforeID > 0 && e.ID >= f.BeforeID,
			f.ResourceType != "" && e.ResourceType != f.ResourceType,
			f.ResourceKey != "" && e.ResourceKey != f.ResourceKey,
			f.Env != "" && e.Env != f.Env,
			f.Actor != "" && !strings.EqualFold(e.Actor, f.Actor):
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func (t *memTx) Publish(_ context.Context, c Change) error {
	t.changes = append(t.changes, c)
	return nil
}
