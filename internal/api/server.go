// Package api is the HTTP layer: the admin API used by the dashboard, the SDK
// API (ruleset, SSE stream, server-side evaluation), health checks, metrics
// and, optionally, the built dashboard itself.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/metrics"
	"github.com/mananbatraa/feature-flag-service/internal/ratelimit"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/stream"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

// Config configures the HTTP layer.
type Config struct {
	// AdminTokens maps a bearer token to the actor name recorded in the
	// audit log.
	AdminTokens map[string]string
	// StaticDir, if set, is served at / with an index.html fallback (the
	// built dashboard).
	StaticDir string
	// Heartbeat is the SSE keep-alive interval.
	Heartbeat time.Duration
	// CORSOrigins lists origins allowed to call the admin API from a
	// browser ("*" for any). SDK endpoints allow any origin.
	CORSOrigins []string
	// SDKRateLimit is the per-SDK-key request rate (requests/second) on the
	// SDK endpoints; 0 disables limiting. SDKRateBurst is the bucket size.
	SDKRateLimit float64
	SDKRateBurst int
}

// Server wires handlers to the service and hub.
type Server struct {
	cfg     Config
	svc     *service.Service
	hub     *stream.Hub
	st      store.Store
	log     *slog.Logger
	metrics *metrics.Metrics
	limiter *ratelimit.Limiter
	usage   *usage.Recorder
}

// New returns a Server.
func New(cfg Config, svc *service.Service, hub *stream.Hub, st store.Store, rec *usage.Recorder, log *slog.Logger, m *metrics.Metrics) *Server {
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = 15 * time.Second
	}
	return &Server{cfg: cfg, svc: svc, hub: hub, st: st, log: log, metrics: m, usage: rec,
		limiter: ratelimit.New(cfg.SDKRateLimit, cfg.SDKRateBurst)}
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	admin := func(pattern string, h func(w http.ResponseWriter, r *http.Request, actor string)) {
		mux.Handle(pattern, s.requireAdmin(h))
	}
	admin("GET /api/v1/me", s.me)
	admin("GET /api/v1/environments", s.listEnvironments)
	admin("POST /api/v1/environments", s.createEnvironment)
	admin("GET /api/v1/flags", s.listFlags)
	admin("POST /api/v1/flags", s.createFlag)
	admin("GET /api/v1/flags/{key}", s.getFlag)
	admin("PATCH /api/v1/flags/{key}", s.updateFlag)
	admin("DELETE /api/v1/flags/{key}", s.deleteFlag)
	admin("POST /api/v1/flags/{key}/archive", s.archiveFlag(true))
	admin("POST /api/v1/flags/{key}/restore", s.archiveFlag(false))
	admin("GET /api/v1/flags/{key}/usage", s.flagUsage)
	admin("PUT /api/v1/flags/{key}/environments/{env}", s.updateConfig)
	admin("POST /api/v1/flags/{key}/environments/{env}/toggle", s.toggle)
	admin("GET /api/v1/flags/{key}/schedule", s.flagSchedule)
	admin("DELETE /api/v1/flags/{key}/schedule/{id}", s.cancelScheduled)
	admin("POST /api/v1/flags/{key}/environments/{env}/schedule", s.scheduleChange)
	admin("GET /api/v1/environments/{env}/schedule", s.envSchedule)
	admin("GET /api/v1/environments/{env}/segments", s.listSegments)
	admin("POST /api/v1/environments/{env}/segments", s.createSegment)
	admin("GET /api/v1/environments/{env}/segments/{key}", s.getSegment)
	admin("PUT /api/v1/environments/{env}/segments/{key}", s.updateSegment)
	admin("DELETE /api/v1/environments/{env}/segments/{key}", s.deleteSegment)
	admin("GET /api/v1/environments/{env}/keys", s.listKeys)
	admin("POST /api/v1/environments/{env}/keys", s.createKey)
	admin("DELETE /api/v1/environments/{env}/keys/{id}", s.revokeKey)
	admin("POST /api/v1/environments/{env}/evaluate", s.adminEvaluate)
	admin("GET /api/v1/environments/{env}/usage", s.envUsage)
	admin("GET /api/v1/audit", s.listAudit)
	admin("GET /api/v1/events", s.adminEvents)

	sdk := func(pattern string, h func(w http.ResponseWriter, r *http.Request, key store.APIKey)) {
		mux.Handle(pattern, s.requireSDKKey(h))
	}
	sdk("GET /sdk/v1/ruleset", s.ruleset)
	sdk("GET /sdk/v1/stream", s.stream)
	sdk("POST /sdk/v1/evaluate", s.sdkEvaluate)
	sdk(usageRoute, s.reportUsage)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.st.Ping(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	if s.metrics != nil {
		mux.Handle("GET /metrics", s.metrics.Handler())
	}
	var static http.Handler
	if s.cfg.StaticDir != "" {
		static = spa(s.cfg.StaticDir)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		isAPI := strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/sdk/")
		if static == nil || isAPI || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
			return
		}
		static.ServeHTTP(w, r)
	})
	return requestID(s.recover(s.observe(s.cors(mux))))
}

// spa serves files from dir and falls back to index.html for client-side
// routes.
func spa(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(dir, "index.html"))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fs.ServeHTTP(w, r)
	})
}

// ---- middleware ----

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		d := time.Since(start)
		streaming := strings.HasSuffix(route, "/stream")
		if s.metrics != nil {
			s.metrics.Observe(route, sw.code, d, streaming)
		}
		if route != "GET /healthz" && route != "GET /metrics" {
			s.logger(r).Debug("request", "method", r.Method, "path", r.URL.Path, "route", route, "status", sw.code, "duration", d)
		}
	})
}

func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v)
				}
				s.logger(r).Error("panic in handler", "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		allowed := false
		if origin != "" {
			if strings.HasPrefix(r.URL.Path, "/sdk/") {
				allowed = true
			} else {
				for _, o := range s.cfg.CORSOrigins {
					if o == "*" || o == origin {
						allowed = true
					}
				}
			}
		}
		if allowed {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, If-None-Match, Last-Event-ID, X-Request-ID")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Access-Control-Expose-Headers", "ETag, Retry-After, X-Request-ID")
			h.Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if t, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return strings.TrimSpace(h)
}

func (s *Server) requireAdmin(h func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		actor := ""
		for t, name := range s.cfg.AdminTokens {
			// Compare every token in constant time so timing does not
			// reveal how many prefix bytes matched.
			if subtle.ConstantTimeCompare([]byte(t), []byte(tok)) == 1 {
				actor = name
			}
		}
		if tok == "" || actor == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="admin"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "a valid admin token is required")
			return
		}
		h(w, r, actor)
	})
}

func (s *Server) requireSDKKey(h func(http.ResponseWriter, *http.Request, store.APIKey)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k, err := s.svc.Authenticate(r.Context(), bearer(r))
		if err != nil {
			if errors.Is(err, service.ErrUnauthorized) {
				writeError(w, http.StatusUnauthorized, "unauthorized", "a valid SDK key is required")
				return
			}
			s.fail(w, r, err)
			return
		}
		bucket := k.ID
		if r.Pattern == usageRoute {
			// Usage reports have their own budget: many clients reporting at
			// once must not keep others from loading their ruleset.
			bucket += "/usage"
		}
		if ok, wait := s.limiter.Allow(bucket); !ok {
			if s.metrics != nil {
				s.metrics.RateLimited.WithLabelValues(r.Pattern).Inc()
			}
			secs := int(math.Ceil(wait.Seconds()))
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests for this SDK key; retry later")
			return
		}
		h(w, r, k)
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error struct {
		Code     string         `json:"code"`
		Message  string         `json:"message"`
		Problems []eval.Problem `json:"problems,omitempty"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var b errorBody
	b.Error.Code, b.Error.Message = code, msg
	writeJSON(w, status, b)
}

// fail maps domain errors to HTTP responses.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *eval.ValidationError
	var ie *service.InvalidError
	switch {
	case errors.As(err, &ve):
		var b errorBody
		b.Error.Code, b.Error.Message, b.Error.Problems = "validation", ve.Error(), ve.Problems
		writeJSON(w, http.StatusUnprocessableEntity, b)
	case errors.As(err, &ie):
		writeError(w, http.StatusUnprocessableEntity, "invalid", ie.Msg)
	case errors.Is(err, service.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, service.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "a resource with that key already exists")
	case errors.Is(err, service.ErrStale):
		writeError(w, http.StatusConflict, "stale", "the resource changed since you loaded it; reload and retry")
	case errors.Is(err, r.Context().Err()):
		// Client went away; nothing useful to send.
	default:
		s.logger(r).Error("request failed", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

const maxBody = 1 << 20

// decode reads a JSON body strictly: unknown fields are rejected so typos in
// targeting rules do not silently do nothing.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "body must contain a single JSON value")
		return false
	}
	return true
}
