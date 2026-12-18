// Package ffclient is the Go SDK for the feature flag service. It keeps a
// local copy of an environment's ruleset, updated live over Server-Sent
// Events, and evaluates flags in-process: an evaluation is a map lookup and a
// few comparisons, with no network call.
//
//	client := ffclient.New(ffclient.Config{BaseURL: "http://localhost:8080", SDKKey: os.Getenv("FF_SDK_KEY")})
//	defer client.Close()
//	if err := client.WaitForInitialization(ctx); err != nil { ... } // serve defaults until then
//	if client.Bool("new-checkout", ffclient.User("user-42", "plan", "pro"), false) { ... }
package ffclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
)

// Config configures a Client. Only BaseURL and SDKKey are required.
type Config struct {
	BaseURL string
	SDKKey  string
	// HTTPClient must not have a Timeout: the stream is a long-lived request.
	HTTPClient *http.Client
	Logger     *slog.Logger
	// InitialBackoff and MaxBackoff bound the reconnect delay (with jitter).
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// ReadTimeout reconnects a stream that sends nothing (not even a
	// heartbeat) for this long. The server sends heartbeats every 15s.
	ReadTimeout time.Duration
}

// ErrUnauthorized is reported when the server rejects the SDK key; the
// client stops retrying.
var ErrUnauthorized = errors.New("ffclient: SDK key rejected")

// Context is the evaluation subject. Build one with User or eval.Context.
type Context = eval.Context

// User builds a context from a key and attribute name/value pairs:
// User("u1", "plan", "pro", "age", 31). A trailing name without a value is
// ignored.
func User(key string, attrs ...any) Context {
	c := Context{Key: key, Attributes: map[string]any{}}
	for i := 0; i+1 < len(attrs); i += 2 {
		if name, ok := attrs[i].(string); ok {
			c.Attributes[name] = attrs[i+1]
		}
	}
	return c
}

// ChangeEvent describes a flag or segment update received from the server.
type ChangeEvent struct {
	Kind    string // "flag", "segment" or "put" (full reload)
	Key     string
	Version int64
}

// Client evaluates flags against a live local ruleset. It is safe for
// concurrent use.
type Client struct {
	cfg    Config
	log    *slog.Logger
	rs     atomic.Pointer[eval.Ruleset]
	ready  chan struct{}
	once   sync.Once
	cancel context.CancelFunc
	done   chan struct{}

	errMu   sync.Mutex
	lastErr error

	lmu       sync.Mutex
	listeners map[int]func(ChangeEvent)
	nextL     int
}

// New starts a client. It connects in the background; until the first
// ruleset arrives every evaluation returns the caller's default.
func New(cfg Config) *Client {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = 500 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 45 * time.Second
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{cfg: cfg, log: cfg.Logger, ready: make(chan struct{}), cancel: cancel, done: make(chan struct{}), listeners: map[int]func(ChangeEvent){}}
	go c.run(ctx)
	return c
}

// NewFromRuleset returns an offline client serving a fixed ruleset (tests,
// local development, or a bootstrap file).
func NewFromRuleset(rs *eval.Ruleset) *Client {
	c := &Client{ready: make(chan struct{}), done: make(chan struct{}), cancel: func() {}, listeners: map[int]func(ChangeEvent){}, log: slog.Default()}
	c.rs.Store(rs)
	c.markReady()
	close(c.done)
	return c
}

func (c *Client) markReady() { c.once.Do(func() { close(c.ready) }) }

// WaitForInitialization blocks until the first ruleset is loaded, the key
// is rejected, or ctx ends.
func (c *Client) WaitForInitialization(ctx context.Context) error {
	select {
	case <-c.ready:
		if c.rs.Load() == nil {
			return c.Err()
		}
		return nil
	case <-ctx.Done():
		if err := c.Err(); err != nil {
			return fmt.Errorf("%w (last error: %w)", ctx.Err(), err)
		}
		return ctx.Err()
	}
}

// Initialized reports whether a ruleset has been loaded.
func (c *Client) Initialized() bool { return c.rs.Load() != nil }

// Err returns the most recent connection error, if any.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.lastErr
}

func (c *Client) setErr(err error) {
	c.errMu.Lock()
	c.lastErr = err
	c.errMu.Unlock()
}

// Close stops the background connection.
func (c *Client) Close() {
	c.cancel()
	<-c.done
}

// OnChange registers fn to be called after each update is applied; the
// returned function unregisters it. fn runs on the SDK's goroutine and must
// not block.
func (c *Client) OnChange(fn func(ChangeEvent)) (unsubscribe func()) {
	c.lmu.Lock()
	id := c.nextL
	c.nextL++
	c.listeners[id] = fn
	c.lmu.Unlock()
	return func() {
		c.lmu.Lock()
		delete(c.listeners, id)
		c.lmu.Unlock()
	}
}

func (c *Client) emit(ev ChangeEvent) {
	c.lmu.Lock()
	fns := make([]func(ChangeEvent), 0, len(c.listeners))
	for _, f := range c.listeners {
		fns = append(fns, f)
	}
	c.lmu.Unlock()
	for _, f := range fns {
		f(ev)
	}
}

// ---- evaluation ----

// Detail evaluates a flag and explains the result.
func (c *Client) Detail(key string, ctx Context) eval.Result {
	return eval.Evaluate(c.rs.Load(), key, ctx)
}

func typed[T any](c *Client, key string, ctx Context, def T) (T, eval.Result) {
	r := c.Detail(key, ctx)
	if r.Variation == nil {
		return def, r
	}
	var v T
	if err := json.Unmarshal(r.Value, &v); err != nil {
		r.Reason = eval.Reason{Kind: eval.ReasonError, ErrorKind: eval.ErrWrongType}
		return def, r
	}
	return v, r
}

// Bool evaluates a boolean flag, returning def if it cannot be evaluated.
func (c *Client) Bool(key string, ctx Context, def bool) bool {
	v, _ := typed(c, key, ctx, def)
	return v
}

// String evaluates a string flag.
func (c *Client) String(key string, ctx Context, def string) string {
	v, _ := typed(c, key, ctx, def)
	return v
}

// Float64 evaluates a number flag.
func (c *Client) Float64(key string, ctx Context, def float64) float64 {
	v, _ := typed(c, key, ctx, def)
	return v
}

// JSON evaluates a flag into out (any JSON-decodable value); it returns
// false, leaving out untouched, if the flag cannot be evaluated or decoded.
func (c *Client) JSON(key string, ctx Context, out any) bool {
	r := c.Detail(key, ctx)
	if r.Variation == nil {
		return false
	}
	return json.Unmarshal(r.Value, out) == nil
}

// AllFlags evaluates every flag for ctx (e.g. to bootstrap a browser).
func (c *Client) AllFlags(ctx Context) map[string]json.RawMessage {
	rs := c.rs.Load()
	out := map[string]json.RawMessage{}
	if rs == nil {
		return out
	}
	for k, r := range eval.EvaluateAll(rs, ctx) {
		if r.Variation != nil {
			out[k] = r.Value
		}
	}
	return out
}

// Ruleset returns the current ruleset snapshot (nil before initialization).
// Do not modify it.
func (c *Client) Ruleset() *eval.Ruleset { return c.rs.Load() }

// ---- data source ----

func (c *Client) run(ctx context.Context) {
	defer close(c.done)
	backoff := c.cfg.InitialBackoff
	for ctx.Err() == nil {
		start := time.Now()
		err := c.stream(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrUnauthorized) {
			c.setErr(err)
			c.log.Error("feature flags: SDK key rejected; not retrying")
			c.markReady()
			return
		}
		c.setErr(err)
		// A stream that stayed up a while resets the backoff.
		if time.Since(start) > time.Minute {
			backoff = c.cfg.InitialBackoff
		}
		// While the stream is down, try a plain fetch so a first start
		// still initializes (e.g. through a proxy that buffers SSE).
		if !c.Initialized() {
			if ferr := c.fetch(ctx); errors.Is(ferr, ErrUnauthorized) {
				c.setErr(ferr)
				c.markReady()
				return
			}
		}
		delay := backoff/2 + rand.N(backoff/2+1)
		c.log.Warn("feature flags: stream disconnected; reconnecting", "err", err, "in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		backoff = min(backoff*2, c.cfg.MaxBackoff)
	}
}

func (c *Client) request(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.SDKKey)
	if path == "/sdk/v1/stream" {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		resp.Body.Close()
		return nil, ErrUnauthorized
	case resp.StatusCode != http.StatusOK:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("ffclient: %s returned %d: %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

func (c *Client) fetch(ctx context.Context) error {
	resp, err := c.request(ctx, "/sdk/v1/ruleset")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var rs eval.Ruleset
	if err := json.NewDecoder(resp.Body).Decode(&rs); err != nil {
		return err
	}
	c.put(&rs)
	return nil
}

func (c *Client) stream(ctx context.Context) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := c.request(sctx, "/sdk/v1/stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Watchdog: any received line proves the link is alive.
	alive := make(chan struct{}, 1)
	go func() {
		t := time.NewTimer(c.cfg.ReadTimeout)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-alive:
				t.Reset(c.cfg.ReadTimeout)
			case <-t.C:
				c.log.Warn("feature flags: stream idle too long; reconnecting")
				cancel()
				return
			}
		}
	}()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	var name string
	var data strings.Builder
	for sc.Scan() {
		select {
		case alive <- struct{}{}:
		default:
		}
		line := sc.Text()
		switch {
		case line == "":
			if name != "" || data.Len() > 0 {
				if err := c.handle(name, []byte(data.String())); err != nil {
					return err
				}
			}
			name = ""
			data.Reset()
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

type patchMsg struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Version int64           `json:"version"`
	Data    json.RawMessage `json:"data"`
}

func (c *Client) put(rs *eval.Ruleset) {
	if rs.Flags == nil {
		rs.Flags = map[string]eval.Flag{}
	}
	if rs.Segments == nil {
		rs.Segments = map[string]eval.Segment{}
	}
	c.rs.Store(rs)
	c.setErr(nil)
	c.markReady()
	c.emit(ChangeEvent{Kind: "put", Version: rs.Version})
}

// handle applies one SSE event. Updates are copy-on-write so evaluations
// never see a half-applied change, and versioned so a stale or duplicate
// event cannot roll a flag back.
func (c *Client) handle(name string, data []byte) error {
	switch name {
	case "put":
		var rs eval.Ruleset
		if err := json.Unmarshal(data, &rs); err != nil {
			return fmt.Errorf("ffclient: bad put event: %w", err)
		}
		c.put(&rs)
	case "patch", "delete":
		var m patchMsg
		if err := json.Unmarshal(data, &m); err != nil {
			return fmt.Errorf("ffclient: bad %s event: %w", name, err)
		}
		cur := c.rs.Load()
		if cur == nil {
			return nil // a put always comes first; ignore strays
		}
		next := &eval.Ruleset{Environment: cur.Environment, Version: max(cur.Version, m.Version), Flags: cur.Flags, Segments: cur.Segments}
		switch m.Kind {
		case "flag":
			if old, ok := cur.Flags[m.Key]; ok && old.Version >= m.Version {
				return nil
			}
			next.Flags = maps.Clone(cur.Flags)
			if name == "delete" {
				delete(next.Flags, m.Key)
			} else {
				var f eval.Flag
				if err := json.Unmarshal(m.Data, &f); err != nil {
					return fmt.Errorf("ffclient: bad flag patch: %w", err)
				}
				next.Flags[m.Key] = f
			}
		case "segment":
			if old, ok := cur.Segments[m.Key]; ok && old.Version >= m.Version {
				return nil
			}
			next.Segments = maps.Clone(cur.Segments)
			if name == "delete" {
				delete(next.Segments, m.Key)
			} else {
				var s eval.Segment
				if err := json.Unmarshal(m.Data, &s); err != nil {
					return fmt.Errorf("ffclient: bad segment patch: %w", err)
				}
				next.Segments[m.Key] = s
			}
		default:
			return nil
		}
		c.rs.Store(next)
		c.emit(ChangeEvent{Kind: m.Kind, Key: m.Key, Version: m.Version})
	}
	return nil
}
