// Package stream keeps an in-memory ruleset per environment, applies store
// changes to it, and fans the changes out to SDKs connected over
// Server-Sent Events.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// Loader reads the current state from the store.
type Loader interface {
	Ruleset(ctx context.Context, env string) (*eval.Ruleset, error)
	FlagForEnv(ctx context.Context, env, key string) (eval.Flag, error)
	SegmentForEnv(ctx context.Context, env, key string) (eval.Segment, error)
}

// Event is one SSE message.
type Event struct {
	Name string
	Data []byte
}

// Frame renders the event in SSE wire format.
func (e Event) Frame() []byte {
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", e.Name, e.Data)
}

// PatchData is the payload of "patch" events: an upserted flag or segment.
type PatchData struct {
	Kind    store.ChangeKind `json:"kind"`
	Key     string           `json:"key"`
	Version int64            `json:"version"`
	Data    any              `json:"data"`
}

// DeleteData is the payload of "delete" events.
type DeleteData struct {
	Kind    store.ChangeKind `json:"kind"`
	Key     string           `json:"key"`
	Version int64            `json:"version"`
}

// Subscriber receives events for one environment. Events is closed when the
// subscriber is dropped (too slow, key revoked, or hub closed).
type Subscriber struct {
	env    string
	keyID  string
	events chan Event
	once   sync.Once
}

// Events returns the subscriber's event channel.
func (s *Subscriber) Events() <-chan Event { return s.events }

func (s *Subscriber) close() { s.once.Do(func() { close(s.events) }) }

// Metrics are hooks for instrumentation; nil fields are ignored.
type Metrics struct {
	Subscribers func(env string, delta int)
	Published   func(event string)
	Dropped     func()
}

// Hub owns the per-environment rulesets and their subscribers.
type Hub struct {
	load    Loader
	log     *slog.Logger
	metrics Metrics
	buffer  int

	mu       sync.Mutex
	envs     map[string]*envState
	watchers map[*Watcher]struct{}
	closed   bool
}

// Watcher receives a notice for every change the hub processes, in every
// environment, whether or not an SDK has loaded it. The dashboard uses it to
// refresh what it shows. C is closed when the watcher falls behind or the hub
// closes; the client then reloads and watches again.
type Watcher struct {
	C    <-chan store.Change
	ch   chan store.Change
	once sync.Once
}

func (w *Watcher) close() { w.once.Do(func() { close(w.ch) }) }

type envState struct {
	rs   *eval.Ruleset // immutable; replaced on every change
	subs map[*Subscriber]struct{}
}

// NewHub returns a hub. buffer is the per-subscriber queue length; a
// subscriber that falls that far behind is disconnected and, on reconnect,
// receives a fresh full ruleset.
func NewHub(load Loader, log *slog.Logger, buffer int, m Metrics) *Hub {
	if buffer <= 0 {
		buffer = 256
	}
	return &Hub{load: load, log: log, metrics: m, buffer: buffer, envs: map[string]*envState{}, watchers: map[*Watcher]struct{}{}}
}

// Watch registers a change watcher. Call Unwatch when done.
func (h *Hub) Watch() *Watcher {
	ch := make(chan store.Change, h.buffer)
	w := &Watcher{C: ch, ch: ch}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		w.close()
		return w
	}
	h.watchers[w] = struct{}{}
	return w
}

// Unwatch removes a watcher and closes its channel.
func (h *Hub) Unwatch(w *Watcher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.watchers, w)
	w.close()
}

func (h *Hub) notifyWatchers(c store.Change) {
	for w := range h.watchers {
		select {
		case w.ch <- c:
		default:
			delete(h.watchers, w)
			w.close()
		}
	}
}

// WatcherCount returns the number of change watchers (tests).
func (h *Hub) WatcherCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.watchers)
}

func (h *Hub) state(ctx context.Context, env string) (*envState, error) {
	st, ok := h.envs[env]
	if ok && st.rs != nil {
		return st, nil
	}
	rs, err := h.load.Ruleset(ctx, env)
	if err != nil {
		return nil, err
	}
	if !ok {
		st = &envState{subs: map[*Subscriber]struct{}{}}
		h.envs[env] = st
	}
	st.rs = rs
	return st, nil
}

// Snapshot returns the current ruleset of env (shared; do not modify).
func (h *Hub) Snapshot(ctx context.Context, env string) (*eval.Ruleset, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.state(ctx, env)
	if err != nil {
		return nil, err
	}
	return st.rs, nil
}

// Subscribe registers a subscriber and returns it with the snapshot it must
// start from. Registration and snapshot are atomic with respect to change
// processing, so the subscriber sees every later change exactly once.
func (h *Hub) Subscribe(ctx context.Context, env, keyID string) (*Subscriber, *eval.Ruleset, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.state(ctx, env)
	if err != nil {
		return nil, nil, err
	}
	s := &Subscriber{env: env, keyID: keyID, events: make(chan Event, h.buffer)}
	st.subs[s] = struct{}{}
	if h.metrics.Subscribers != nil {
		h.metrics.Subscribers(env, 1)
	}
	return s, st.rs, nil
}

// Unsubscribe removes a subscriber.
func (h *Hub) Unsubscribe(s *Subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(s)
}

func (h *Hub) remove(s *Subscriber) {
	st, ok := h.envs[s.env]
	if !ok {
		return
	}
	if _, ok := st.subs[s]; ok {
		delete(st.subs, s)
		s.close()
		if h.metrics.Subscribers != nil {
			h.metrics.Subscribers(s.env, -1)
		}
	}
}

func (h *Hub) broadcast(st *envState, ev Event) {
	for s := range st.subs {
		select {
		case s.events <- ev:
		default:
			h.log.Warn("dropping slow SSE subscriber", "env", s.env)
			if h.metrics.Dropped != nil {
				h.metrics.Dropped()
			}
			h.remove(s)
		}
	}
	if h.metrics.Published != nil {
		h.metrics.Published(ev.Name)
	}
}

// PutEvent renders a full ruleset as a "put" event.
func PutEvent(rs *eval.Ruleset) Event {
	b, _ := json.Marshal(rs)
	return Event{Name: "put", Data: b}
}

// Apply processes one committed change. Changes must be applied in commit
// order; Run does that for a store's change feed.
func (h *Hub) Apply(ctx context.Context, c store.Change) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notifyWatchers(c)
	switch c.Kind {
	case store.ChangeResync:
		for env, st := range h.envs {
			rs, err := h.load.Ruleset(ctx, env)
			if err != nil {
				h.log.Error("resync failed; dropping subscribers", "env", env, "err", err)
				st.rs = nil
				for s := range st.subs {
					h.remove(s)
				}
				continue
			}
			st.rs = rs
			h.broadcast(st, PutEvent(rs))
		}
		return
	case store.ChangeAPIKey:
		if st, ok := h.envs[c.Env]; ok {
			for s := range st.subs {
				if s.keyID == c.Key {
					h.remove(s)
				}
			}
		}
		return
	case store.ChangeSchedule:
		return // not part of the ruleset; only watchers need it
	}
	st, ok := h.envs[c.Env]
	if !ok || st.rs == nil {
		return // nobody has loaded this environment; it loads fresh on demand
	}
	if c.EnvVersion <= st.rs.Version && !c.Deleted {
		// Already contained in the snapshot (loaded after this commit).
		if cur, ok := itemVersion(st.rs, c); ok && cur >= c.EnvVersion {
			return
		}
	}
	next := &eval.Ruleset{
		Environment: st.rs.Environment,
		Version:     max(st.rs.Version, c.EnvVersion),
		Flags:       st.rs.Flags,
		Segments:    st.rs.Segments,
	}
	var ev Event
	if c.Deleted {
		cur, ok := itemVersion(st.rs, c)
		if !ok || cur >= c.EnvVersion {
			return
		}
		switch c.Kind {
		case store.ChangeFlag:
			next.Flags = maps.Clone(st.rs.Flags)
			delete(next.Flags, c.Key)
		case store.ChangeSegment:
			next.Segments = maps.Clone(st.rs.Segments)
			delete(next.Segments, c.Key)
		}
		b, _ := json.Marshal(DeleteData{Kind: c.Kind, Key: c.Key, Version: c.EnvVersion})
		ev = Event{Name: "delete", Data: b}
	} else {
		var data any
		var version int64
		switch c.Kind {
		case store.ChangeFlag:
			f, err := h.load.FlagForEnv(ctx, c.Env, c.Key)
			if errors.Is(err, store.ErrNotFound) {
				return // deleted by a later commit; its delete change follows
			}
			if err != nil {
				h.log.Error("load changed flag", "env", c.Env, "flag", c.Key, "err", err)
				st.rs = nil // force a full reload for the next reader
				return
			}
			if cur, ok := st.rs.Flags[c.Key]; ok && cur.Version >= f.Version {
				return
			}
			next.Flags = maps.Clone(st.rs.Flags)
			next.Flags[c.Key] = f
			data, version = f, f.Version
		case store.ChangeSegment:
			sg, err := h.load.SegmentForEnv(ctx, c.Env, c.Key)
			if errors.Is(err, store.ErrNotFound) {
				return
			}
			if err != nil {
				h.log.Error("load changed segment", "env", c.Env, "segment", c.Key, "err", err)
				st.rs = nil
				return
			}
			if cur, ok := st.rs.Segments[c.Key]; ok && cur.Version >= sg.Version {
				return
			}
			next.Segments = maps.Clone(st.rs.Segments)
			next.Segments[c.Key] = sg
			data, version = sg, sg.Version
		default:
			return
		}
		next.Version = max(next.Version, version)
		b, _ := json.Marshal(PatchData{Kind: c.Kind, Key: c.Key, Version: version, Data: data})
		ev = Event{Name: "patch", Data: b}
	}
	st.rs = next
	h.broadcast(st, ev)
}

func itemVersion(rs *eval.Ruleset, c store.Change) (int64, bool) {
	switch c.Kind {
	case store.ChangeFlag:
		f, ok := rs.Flags[c.Key]
		return f.Version, ok
	case store.ChangeSegment:
		s, ok := rs.Segments[c.Key]
		return s.Version, ok
	}
	return 0, false
}

// Run feeds the store's change feed into the hub until ctx ends. Changes are
// queued so a slow load never blocks the feed; if the queue overflows the hub
// resyncs everything instead of silently losing a change.
func (h *Hub) Run(ctx context.Context, st store.Store) {
	queue := make(chan store.Change, 4096)
	var overflow sync.Once
	go func() {
		_ = st.Listen(ctx, func(c store.Change) {
			select {
			case queue <- c:
			default:
				overflow.Do(func() { h.log.Error("change queue overflow; resyncing") })
				select {
				case queue <- store.Change{Kind: store.ChangeResync}:
				case <-ctx.Done():
				}
			}
		})
	}()
	for {
		select {
		case <-ctx.Done():
			h.Close()
			return
		case c := <-queue:
			h.Apply(ctx, c)
		}
	}
}

// Close disconnects every subscriber.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for w := range h.watchers {
		delete(h.watchers, w)
		w.close()
	}
	for _, st := range h.envs {
		for s := range st.subs {
			h.remove(s)
		}
	}
}

// SubscriberCount returns the number of connected subscribers (tests, metrics).
func (h *Hub) SubscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, st := range h.envs {
		n += len(st.subs)
	}
	return n
}
