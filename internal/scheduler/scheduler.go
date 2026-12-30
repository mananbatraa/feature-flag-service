// Package scheduler applies scheduled flag changes when they are due. Every
// replica runs one: the service makes sure a change is applied once, so there
// is no leader to elect and any surviving replica keeps the schedule.
package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/service"
)

// Runner applies due changes; *service.Service implements it.
type Runner interface {
	RunDueChanges(ctx context.Context) (service.ScheduleRun, error)
}

// Scheduler polls a Runner.
type Scheduler struct {
	run      Runner
	log      *slog.Logger
	interval time.Duration
	observe  func(applied, failed int)
}

// New returns a Scheduler that checks for due changes every interval
// (default one second). observe, if not nil, is told what each pass did.
func New(run Runner, log *slog.Logger, interval time.Duration, observe func(applied, failed int)) *Scheduler {
	if interval <= 0 {
		interval = time.Second
	}
	if observe == nil {
		observe = func(int, int) {}
	}
	return &Scheduler{run: run, log: log, interval: interval, observe: observe}
}

// Run applies due changes until ctx ends, starting with any that came due
// while no server was running.
func (s *Scheduler) Run(ctx context.Context) {
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	for {
		res, err := s.run.RunDueChanges(ctx)
		s.observe(res.Applied, res.Failed)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("scheduled changes not applied; will retry", "err", err)
		}
		if res.Applied+res.Failed > 0 {
			s.log.Info("ran scheduled changes", "applied", res.Applied, "failed", res.Failed)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
