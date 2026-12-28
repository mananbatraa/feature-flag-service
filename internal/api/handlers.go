package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/stream"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

func (s *Server) me(w http.ResponseWriter, _ *http.Request, actor string) {
	writeJSON(w, http.StatusOK, map[string]string{"actor": actor})
}

func (s *Server) listEnvironments(w http.ResponseWriter, r *http.Request, _ string) {
	envs, err := s.svc.ListEnvironments(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": envs})
}

func (s *Server) createEnvironment(w http.ResponseWriter, r *http.Request, actor string) {
	var in struct {
		Key   string `json:"key"`
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if !decode(w, r, &in) {
		return
	}
	env, err := s.svc.CreateEnvironment(r.Context(), actor, in.Key, in.Name, in.Color)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, env)
}

func (s *Server) listFlags(w http.ResponseWriter, r *http.Request, _ string) {
	flags, err := s.svc.ListFlags(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archived := r.URL.Query().Get("archived") == "true"
	out := make([]service.FlagView, 0, len(flags))
	for _, f := range flags {
		if f.Archived == archived {
			out = append(out, f)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) createFlag(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.CreateFlagInput
	if !decode(w, r, &in) {
		return
	}
	f, err := s.svc.CreateFlag(r.Context(), actor, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (s *Server) getFlag(w http.ResponseWriter, r *http.Request, _ string) {
	f, err := s.svc.GetFlag(r.Context(), r.PathValue("key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) updateFlag(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.UpdateFlagInput
	if !decode(w, r, &in) {
		return
	}
	f, err := s.svc.UpdateFlag(r.Context(), actor, r.PathValue("key"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) archiveFlag(archived bool) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, actor string) {
		f, err := s.svc.SetArchived(r.Context(), actor, r.PathValue("key"), archived)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, f)
	}
}

func (s *Server) deleteFlag(w http.ResponseWriter, r *http.Request, actor string) {
	if err := s.svc.DeleteFlag(r.Context(), actor, r.PathValue("key")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) updateConfig(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.ConfigInput
	if !decode(w, r, &in) {
		return
	}
	c, err := s.svc.UpdateConfig(r.Context(), actor, r.PathValue("key"), r.PathValue("env"), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) toggle(w http.ResponseWriter, r *http.Request, actor string) {
	var in struct {
		Enabled bool   `json:"enabled"`
		Comment string `json:"comment"`
	}
	if !decode(w, r, &in) {
		return
	}
	c, err := s.svc.SetEnabled(r.Context(), actor, r.PathValue("key"), r.PathValue("env"), in.Enabled, in.Comment)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) listSegments(w http.ResponseWriter, r *http.Request, _ string) {
	segs, err := s.svc.ListSegments(r.Context(), r.PathValue("env"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": segs})
}

func (s *Server) getSegment(w http.ResponseWriter, r *http.Request, _ string) {
	sg, err := s.svc.GetSegment(r.Context(), r.PathValue("env"), r.PathValue("key"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sg)
}

func (s *Server) createSegment(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.SegmentInput
	if !decode(w, r, &in) {
		return
	}
	sg, err := s.svc.SaveSegment(r.Context(), actor, r.PathValue("env"), in, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, sg)
}

func (s *Server) updateSegment(w http.ResponseWriter, r *http.Request, actor string) {
	var in service.SegmentInput
	if !decode(w, r, &in) {
		return
	}
	if in.Key == "" {
		in.Key = r.PathValue("key")
	}
	if in.Key != r.PathValue("key") {
		writeError(w, http.StatusBadRequest, "bad_request", "segment key in body does not match the URL")
		return
	}
	sg, err := s.svc.SaveSegment(r.Context(), actor, r.PathValue("env"), in, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sg)
}

func (s *Server) deleteSegment(w http.ResponseWriter, r *http.Request, actor string) {
	if err := s.svc.DeleteSegment(r.Context(), actor, r.PathValue("env"), r.PathValue("key")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request, _ string) {
	keys, err := s.svc.ListAPIKeys(r.Context(), r.PathValue("env"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": keys})
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request, actor string) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	k, secret, err := s.svc.CreateAPIKey(r.Context(), actor, r.PathValue("env"), in.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		store.APIKey
		Secret string `json:"secret"`
	}{k, secret})
}

func (s *Server) revokeKey(w http.ResponseWriter, r *http.Request, actor string) {
	if err := s.svc.RevokeAPIKey(r.Context(), actor, r.PathValue("env"), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	f := store.AuditFilter{
		ResourceType: q.Get("resourceType"),
		ResourceKey:  q.Get("resourceKey"),
		Env:          q.Get("env"),
		Actor:        q.Get("actor"),
	}
	for name, dst := range map[string]any{"before": &f.BeforeID, "limit": &f.Limit} {
		v := q.Get(name)
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", name+" must be a non-negative integer")
			return
		}
		switch d := dst.(type) {
		case *int64:
			*d = n
		case *int:
			*d = int(n)
		}
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	entries, err := s.svc.ListAudit(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next := ""
	if len(entries) == f.Limit {
		next = strconv.FormatInt(entries[len(entries)-1].ID, 10)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": entries, "nextBefore": next})
}

type evaluateRequest struct {
	Context eval.Context `json:"context"`
	Flags   []string     `json:"flags"`
}

// evaluate answers both evaluate endpoints. With countUsage, flags the
// caller named are counted as used; an "evaluate everything" request says
// nothing about which flags the application needs, so it is not.
func (s *Server) evaluate(w http.ResponseWriter, r *http.Request, env string, countUsage bool) {
	var in evaluateRequest
	if !decode(w, r, &in) {
		return
	}
	rs, err := s.hub.Snapshot(r.Context(), env)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var results map[string]eval.Result
	if len(in.Flags) == 0 {
		results = eval.EvaluateAll(rs, in.Context)
	} else {
		results = make(map[string]eval.Result, len(in.Flags))
		for _, k := range in.Flags {
			results[k] = eval.Evaluate(rs, k, in.Context)
		}
		if countUsage {
			counts := make([]usage.Count, 0, len(results))
			for k, res := range results {
				counts = append(counts, usage.Count{Flag: k, Variation: res.Variation, Count: 1})
			}
			s.usage.Record(rs, counts)
		}
	}
	if s.metrics != nil {
		for _, res := range results {
			s.metrics.Evaluations.WithLabelValues(string(res.Reason.Kind)).Inc()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"environment": env, "version": rs.Version, "results": results})
}

func (s *Server) adminEvaluate(w http.ResponseWriter, r *http.Request, _ string) {
	s.evaluate(w, r, r.PathValue("env"), false)
}

func (s *Server) sdkEvaluate(w http.ResponseWriter, r *http.Request, k store.APIKey) {
	s.evaluate(w, r, k.Env, true)
}

func (s *Server) ruleset(w http.ResponseWriter, r *http.Request, k store.APIKey) {
	rs, err := s.hub.Snapshot(r.Context(), k.Env)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	etag := fmt.Sprintf(`"%s-%d"`, k.Env, rs.Version)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

// stream serves the SSE feed: a "put" with the full ruleset, then "patch"
// and "delete" events, with comment heartbeats so proxies keep the
// connection open and clients can detect a dead link.
// startSSE writes the event-stream response headers and the reconnect hint.
func startSSE(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Ask clients to wait a second before reconnecting after a clean close.
	_, err := fmt.Fprint(w, "retry: 1000\n\n")
	return err
}

// pumpSSE forwards events until the client leaves or events closes, sending
// a comment line every heartbeat so proxies and clients see a live stream.
func pumpSSE[T any](w http.ResponseWriter, r *http.Request, heartbeat time.Duration, events <-chan T, frame func(T) []byte) {
	rc := http.NewResponseController(w)
	if err := rc.Flush(); err != nil {
		return
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-events:
			if !ok {
				return // dropped (slow, revoked, shutdown): client reconnects
			}
			if _, err := w.Write(frame(ev)); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-tick.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request, k store.APIKey) {
	sub, rs, err := s.hub.Subscribe(r.Context(), k.Env, k.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer s.hub.Unsubscribe(sub)
	if err := startSSE(w); err != nil {
		return
	}
	if _, err := w.Write(stream.PutEvent(rs).Frame()); err != nil {
		return
	}
	pumpSSE(w, r, s.cfg.Heartbeat, sub.Events(), stream.Event.Frame)
}

// adminEvents streams a "change" event for every committed change to flags,
// segments and SDK keys, in every environment, so dashboards refresh what
// they show without polling. A "ready" event is sent first: a client that
// reconnects should refetch, because changes made while it was away are not
// replayed. A change of kind "resync" means notifications may have been
// lost and everything should be reloaded.
func (s *Server) adminEvents(w http.ResponseWriter, r *http.Request, _ string) {
	wt := s.hub.Watch()
	defer s.hub.Unwatch(wt)
	if s.metrics != nil {
		s.metrics.AdminWatchers.Inc()
		defer s.metrics.AdminWatchers.Dec()
	}
	if err := startSSE(w); err != nil {
		return
	}
	if _, err := fmt.Fprint(w, "event: ready\ndata: {}\n\n"); err != nil {
		return
	}
	pumpSSE(w, r, s.cfg.Heartbeat, wt.C, func(c store.Change) []byte {
		b, _ := json.Marshal(c)
		return stream.Event{Name: "change", Data: b}.Frame()
	})
}
