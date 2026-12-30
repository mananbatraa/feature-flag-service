// Package testserver starts a complete in-memory server for tests of the
// API and the SDKs.
package testserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/api"
	"github.com/mananbatraa/feature-flag-service/internal/metrics"
	"github.com/mananbatraa/feature-flag-service/internal/scheduler"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/stream"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

// AdminToken is accepted by every test server.
const AdminToken = "test-admin-token-0123456789"

// Server is a running test server.
type Server struct {
	*httptest.Server
	Svc *service.Service
	Hub *stream.Hub
	t   testing.TB
}

// Start runs a server with environments dev and prod, stopped at test end.
func Start(t testing.TB) *Server {
	t.Helper()
	st := store.NewMemory()
	svc := service.New(st)
	ctx, cancel := context.WithCancel(context.Background())
	if err := svc.Bootstrap(ctx, []string{"dev", "prod"}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	m := metrics.New()
	hub := stream.NewHub(svc, log, 256, m.HubMetrics())
	done := make(chan struct{})
	go func() { hub.Run(ctx, st); close(done) }()
	rec := usage.NewRecorder(st, log, usage.Config{FlushInterval: 20 * time.Millisecond}, m.UsageMetrics())
	recDone := make(chan struct{})
	go func() { rec.Run(ctx); close(recDone) }()
	schedDone := make(chan struct{})
	go func() {
		scheduler.New(svc, log, 20*time.Millisecond, m.ScheduledChanges).Run(ctx)
		close(schedDone)
	}()
	h := api.New(api.Config{AdminTokens: map[string]string{AdminToken: "tester"}, Heartbeat: 200 * time.Millisecond}, svc, hub, st, rec, log, m).Handler()
	srv := httptest.NewServer(h)
	t.Cleanup(func() {
		cancel()
		<-done
		<-recDone
		<-schedDone
		srv.Close()
	})
	return &Server{Server: srv, Svc: svc, Hub: hub, t: t}
}

// Admin calls the admin API and decodes the response into out (if not nil),
// failing the test on a non-2xx status.
func (s *Server) Admin(method, path string, body, out any) {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+AdminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		s.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			s.t.Fatal(err)
		}
	}
}

// SDKKey creates an SDK key for env and returns its id and secret.
func (s *Server) SDKKey(env string) (id, secret string) {
	var k struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	s.Admin("POST", fmt.Sprintf("/api/v1/environments/%s/keys", env), map[string]string{"name": "test"}, &k)
	return k.ID, k.Secret
}
