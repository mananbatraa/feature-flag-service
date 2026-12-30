// Command ffserver runs the feature flag service.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/api"
	"github.com/mananbatraa/feature-flag-service/internal/config"
	"github.com/mananbatraa/feature-flag-service/internal/metrics"
	"github.com/mananbatraa/feature-flag-service/internal/scheduler"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/stream"
	"github.com/mananbatraa/feature-flag-service/internal/usage"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var st store.Store
	if cfg.DatabaseURL == "" {
		log.Warn("DATABASE_URL is not set: using the in-memory store (data is lost on restart)")
		st = store.NewMemory()
	} else {
		pg, err := store.OpenPostgres(ctx, cfg.DatabaseURL, log)
		if err != nil {
			return err
		}
		st = pg
	}
	defer st.Close()

	svc := service.New(st)
	// Replicas starting together must not both bootstrap or seed.
	err = store.WithStartupLock(ctx, st, func() error {
		if err := svc.Bootstrap(ctx, cfg.BootstrapEnvs); err != nil {
			return err
		}
		if !cfg.SeedDemo {
			return nil
		}
		key, err := svc.SeedDemo(ctx, "system")
		if err != nil {
			return err
		}
		if key != "" {
			log.Info("seeded demo data", "sdk_key", key)
		}
		return nil
	})
	if err != nil {
		return err
	}

	m := metrics.New()
	hub := stream.NewHub(svc, log, cfg.SSEBuffer, m.HubMetrics())
	hubCtx, stopHub := context.WithCancel(context.Background())
	hubDone := make(chan struct{})
	go func() { hub.Run(hubCtx, st); close(hubDone) }()

	rec := usage.NewRecorder(st, log, usage.Config{FlushInterval: cfg.UsageFlushInterval, Retention: cfg.UsageRetention}, m.UsageMetrics())
	recCtx, stopRec := context.WithCancel(context.Background())
	recDone := make(chan struct{})
	go func() { rec.Run(recCtx); close(recDone) }()
	// Deferred so that it runs after the HTTP server has drained: the last
	// flush then includes reports accepted during shutdown.
	defer func() { stopRec(); <-recDone }()

	// Every replica runs a scheduler; each change is applied by exactly one.
	schedDone := make(chan struct{})
	go func() {
		scheduler.New(svc, log, cfg.ScheduleInterval, m.ScheduledChanges).Run(ctx)
		close(schedDone)
	}()
	// Before the store closes (deferred above), let a change in flight end.
	defer func() { stop(); <-schedDone }()

	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: api.New(api.Config{
			AdminTokens:  cfg.AdminTokens,
			StaticDir:    cfg.StaticDir,
			Heartbeat:    cfg.SSEHeartbeat,
			CORSOrigins:  cfg.CORSOrigins,
			SDKRateLimit: cfg.SDKRateLimit,
			SDKRateBurst: cfg.SDKRateBurst,
		}, svc, hub, st, rec, log, m).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "store", map[bool]string{true: "memory", false: "postgres"}[cfg.DatabaseURL == ""])
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		stopHub()
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	// Close SDK streams first: Shutdown waits for active handlers, and SSE
	// handlers only return once their subscription ends.
	stopHub()
	<-hubDone
	sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
