package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

var schedT0 = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

func percentOn(weight int) *eval.Serve {
	return &eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{{Variation: 0, Weight: weight}, {Variation: 1, Weight: 100000 - weight}}}}
}

// at moves the service's clock to minutes after schedT0.
func (f fixture) at(minutes int) time.Time {
	now := schedT0.Add(time.Duration(minutes) * time.Minute)
	f.svc.SetClock(func() time.Time { return now })
	return now
}

func (f fixture) schedule(t *testing.T, env string, in service.ScheduleInput) store.ScheduledChange {
	t.Helper()
	c, err := f.svc.ScheduleChange(f.ctx, "ann", "f", env, in)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f fixture) runDue(t *testing.T, want service.ScheduleRun) {
	t.Helper()
	got, err := f.svc.RunDueChanges(f.ctx)
	if err != nil || got != want {
		t.Fatalf("run due changes: %+v, %v; want %+v", got, err, want)
	}
}

func (f fixture) config(t *testing.T, env string) store.EnvConfig {
	t.Helper()
	v, err := f.svc.GetFlag(f.ctx, "f")
	if err != nil {
		t.Fatal(err)
	}
	return v.Environments[env]
}

func forEachStoreWithFlag(t *testing.T, fn func(t *testing.T, f fixture)) {
	forEachStore(t, func(t *testing.T, f fixture) {
		f.at(0)
		if _, err := f.svc.CreateFlag(f.ctx, "ann", service.CreateFlagInput{Key: "f"}); err != nil {
			t.Fatal(err)
		}
		fn(t, f)
	})
}

func TestScheduledRollout(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		// Created out of order: they run by time.
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(60 * time.Minute), Fallthrough: percentOn(50000), Comment: "half"})
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(10 * time.Minute), Enabled: ptr(true), Fallthrough: percentOn(10000)})
		f.schedule(t, "dev", service.ScheduleInput{RunAt: schedT0.Add(60 * time.Minute), Enabled: ptr(true)})

		f.at(9)
		f.runDue(t, service.ScheduleRun{})
		if f.config(t, "prod").Enabled {
			t.Fatal("applied early")
		}
		f.at(10)
		f.runDue(t, service.ScheduleRun{Applied: 1})
		c := f.config(t, "prod")
		if !c.Enabled || c.Fallthrough.Rollout.Variations[0].Weight != 10000 {
			t.Fatalf("first step: %+v", c)
		}

		// An edit made between two steps survives the second.
		if _, err := f.svc.UpdateConfig(f.ctx, "bob", "f", "prod", service.ConfigInput{
			Enabled: true, OffVariation: c.OffVariation, Fallthrough: c.Fallthrough, Version: c.Version,
			Targets: []eval.Target{{Variation: 1, Values: []string{"user-1"}}},
		}); err != nil {
			t.Fatal(err)
		}
		f.at(61)
		f.runDue(t, service.ScheduleRun{Applied: 2})
		f.runDue(t, service.ScheduleRun{})
		c = f.config(t, "prod")
		if !c.Enabled || c.Fallthrough.Rollout.Variations[0].Weight != 50000 || len(c.Targets) != 1 {
			t.Fatalf("second step: %+v", c)
		}
		if d := f.config(t, "dev"); !d.Enabled || d.Fallthrough.Variation == nil {
			t.Fatalf("dev: %+v", d)
		}

		sched, err := f.svc.FlagSchedule(f.ctx, "f")
		if err != nil || len(sched.Pending) != 0 || len(sched.Finished) != 3 || sched.Finished[2].Status != store.ScheduleApplied {
			t.Fatalf("schedule: %+v %v", sched, err)
		}
		log, err := f.svc.ListAudit(f.ctx, store.AuditFilter{ResourceKey: "f", Env: "prod", Limit: 1})
		if err != nil || log[0].Action != "flag.scheduled_change" || log[0].Actor != "ann" || log[0].Comment != "half" ||
			!strings.Contains(string(log[0].Before), "10000") || !strings.Contains(string(log[0].After), "50000") {
			t.Fatalf("audit: %+v %v", log, err)
		}
	})
}

// Changes that came due while no server was running are caught up in order.
func TestScheduleCatchesUpInOrder(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(2 * time.Minute), Enabled: ptr(false)})
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(1 * time.Minute), Enabled: ptr(true)})
		f.at(500)
		f.runDue(t, service.ScheduleRun{Applied: 2})
		if f.config(t, "prod").Enabled {
			t.Fatal("the later change must win")
		}
	})
}

// Several servers polling the same store make each change exactly once.
func TestScheduleRunsOnceAcrossServers(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		const changes = 20
		for i := range changes {
			f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(time.Duration(i+1) * time.Second), Enabled: ptr(i%2 == 0), Fallthrough: percentOn(1000 * (i + 1))})
		}
		var mu sync.Mutex
		var total service.ScheduleRun
		var wg sync.WaitGroup
		for range 4 {
			replica := service.New(f.st)
			replica.SetClock(func() time.Time { return schedT0.Add(time.Hour) })
			wg.Go(func() {
				r, err := replica.RunDueChanges(f.ctx)
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				total.Applied += r.Applied
				total.Failed += r.Failed
			})
		}
		wg.Wait()
		if total != (service.ScheduleRun{Applied: changes}) {
			t.Fatalf("applied %+v, want %d in total", total, changes)
		}
		if c := f.config(t, "prod"); c.Enabled || c.Fallthrough.Rollout.Variations[0].Weight != 20000 {
			t.Fatalf("the last change must win: %+v", c)
		}
		log, err := f.svc.ListAudit(f.ctx, store.AuditFilter{ResourceKey: "f", Limit: changes})
		if err != nil || len(log) != changes {
			t.Fatal(len(log), err)
		}
		for _, e := range log {
			if e.Action != "flag.scheduled_change" {
				t.Fatalf("unexpected audit entry %+v", e)
			}
		}
	})
}

func TestScheduleValidation(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		soon := schedT0.Add(time.Minute)
		for field, in := range map[string]service.ScheduleInput{
			"runAt":                 {RunAt: schedT0, Enabled: ptr(true)},
			"enabled":               {RunAt: soon},
			"fallthrough.rollout":   {RunAt: soon, Fallthrough: &eval.Serve{Rollout: &eval.Rollout{Variations: []eval.WeightedVariation{{Variation: 0, Weight: 5}}}}},
			"fallthrough.variation": {RunAt: soon, Fallthrough: &eval.Serve{Variation: ptr(7)}},
		} {
			if _, err := f.svc.ScheduleChange(f.ctx, "ann", "f", "prod", in); !isValidation(err, field) {
				t.Errorf("%s: %v", field, err)
			}
		}
		for name, at := range map[string]time.Time{"missing": {}, "too far": schedT0.Add(service.MaxScheduleAhead + time.Minute)} {
			if _, err := f.svc.ScheduleChange(f.ctx, "ann", "f", "prod", service.ScheduleInput{RunAt: at, Enabled: ptr(true)}); !isValidation(err, "runAt") {
				t.Errorf("%s: %v", name, err)
			}
		}
		ok := service.ScheduleInput{RunAt: soon, Enabled: ptr(true)}
		if _, err := f.svc.ScheduleChange(f.ctx, "ann", "nope", "prod", ok); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("missing flag: %v", err)
		}
		if _, err := f.svc.ScheduleChange(f.ctx, "ann", "f", "nope", ok); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("missing environment: %v", err)
		}
		if _, err := f.svc.FlagSchedule(f.ctx, "nope"); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("schedule of a missing flag: %v", err)
		}
		if _, err := f.svc.EnvSchedule(f.ctx, "nope"); !errors.Is(err, service.ErrNotFound) {
			t.Errorf("schedule of a missing environment: %v", err)
		}
		var ie *service.InvalidError
		for range service.MaxPendingChanges {
			f.schedule(t, "prod", ok)
		}
		if _, err := f.svc.ScheduleChange(f.ctx, "ann", "f", "prod", ok); !errors.As(err, &ie) {
			t.Errorf("over the limit: %v", err)
		}
		f.schedule(t, "dev", ok) // the limit is per environment
	})
}

func TestCancelScheduledChange(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		c := f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(time.Minute), Enabled: ptr(true)})
		if err := f.svc.CancelScheduledChange(f.ctx, "bob", "other", c.ID); !errors.Is(err, service.ErrNotFound) {
			t.Fatalf("cancel through another flag: %v", err)
		}
		if err := f.svc.CancelScheduledChange(f.ctx, "bob", "f", c.ID); err != nil {
			t.Fatal(err)
		}
		f.at(5)
		f.runDue(t, service.ScheduleRun{})
		if f.config(t, "prod").Enabled {
			t.Fatal("a cancelled change was applied")
		}
		var ie *service.InvalidError
		if err := f.svc.CancelScheduledChange(f.ctx, "bob", "f", c.ID); !errors.As(err, &ie) {
			t.Fatalf("cancel twice: %v", err)
		}
		log, _ := f.svc.ListAudit(f.ctx, store.AuditFilter{ResourceKey: "f", Limit: 2})
		if log[0].Action != "flag.unschedule" || log[0].Actor != "bob" || log[1].Action != "flag.schedule" || log[1].Actor != "ann" {
			t.Fatalf("audit: %+v", log)
		}
	})
}

func TestScheduledChangeOfArchivedFlagFails(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(time.Minute), Enabled: ptr(true)})
		if _, err := f.svc.SetArchived(f.ctx, "ann", "f", true); err != nil {
			t.Fatal(err)
		}
		var ie *service.InvalidError
		if _, err := f.svc.ScheduleChange(f.ctx, "ann", "f", "prod", service.ScheduleInput{RunAt: schedT0.Add(time.Hour), Enabled: ptr(true)}); !errors.As(err, &ie) {
			t.Fatalf("scheduling on an archived flag: %v", err)
		}
		before := f.config(t, "prod")
		f.at(2)
		f.runDue(t, service.ScheduleRun{Failed: 1})
		f.runDue(t, service.ScheduleRun{}) // not retried
		if after := f.config(t, "prod"); after.Enabled || after.Version != before.Version {
			t.Fatalf("a failed change must leave nothing behind: %+v", after)
		}
		sched, _ := f.svc.FlagSchedule(f.ctx, "f")
		if len(sched.Finished) != 1 || sched.Finished[0].Status != store.ScheduleFailed || sched.Finished[0].Error != "the flag was archived" {
			t.Fatalf("%+v", sched)
		}
	})
}

// A change that is already in effect finishes without a new flag version.
func TestScheduledChangeAlreadyInEffect(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(time.Minute), Enabled: ptr(true)})
		c, err := f.svc.SetEnabled(f.ctx, "bob", "f", "prod", true, "")
		if err != nil {
			t.Fatal(err)
		}
		f.at(1)
		f.runDue(t, service.ScheduleRun{Applied: 1})
		if got := f.config(t, "prod"); got.Version != c.Version {
			t.Fatalf("version %d -> %d", c.Version, got.Version)
		}
	})
}

// flakyStore fails the nth transaction as a lost connection would.
type flakyStore struct {
	store.Store
	n, failAt int
}

var errLost = errors.New("connection lost")

func (s *flakyStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	s.n++
	return s.Store.InTx(ctx, func(tx store.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if s.n == s.failAt {
			return errLost
		}
		return nil
	})
}

// If a change cannot be stored, later changes to the same flag must wait for
// it: otherwise its retry would undo them.
func TestScheduleRetriesInOrder(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(1 * time.Minute), Enabled: ptr(true)})
		f.schedule(t, "prod", service.ScheduleInput{RunAt: schedT0.Add(2 * time.Minute), Enabled: ptr(false)})
		f.schedule(t, "dev", service.ScheduleInput{RunAt: schedT0.Add(3 * time.Minute), Enabled: ptr(true)})
		svc := service.New(&flakyStore{Store: f.st, failAt: 2}) // 1: list, 2: first change
		svc.SetClock(func() time.Time { return schedT0.Add(time.Hour) })
		res, err := svc.RunDueChanges(f.ctx)
		if !errors.Is(err, errLost) || res != (service.ScheduleRun{Applied: 1}) {
			t.Fatalf("%+v %v; want only the other environment's change", res, err)
		}
		if f.config(t, "prod").Enabled || !f.config(t, "dev").Enabled {
			t.Fatal("wrong changes applied")
		}
		if res, err = svc.RunDueChanges(f.ctx); err != nil || res.Applied != 2 {
			t.Fatalf("retry: %+v %v", res, err)
		}
		if f.config(t, "prod").Enabled {
			t.Fatal("changes applied out of order")
		}
	})
}

// A flag that is about to change is not a removal candidate.
func TestPendingChangeKeepsFlagOutOfRemovalCandidates(t *testing.T) {
	forEachStoreWithFlag(t, func(t *testing.T, f fixture) {
		now := f.at(60 * 24 * 60)
		mark := func(hour time.Time) {
			if err := f.st.InTx(f.ctx, func(tx store.Tx) error {
				return tx.AddUsage(f.ctx, []store.UsageRow{{Env: "prod", Flag: "f", Variation: 1, Hour: hour.Truncate(time.Hour), Count: 1, LastAt: hour}})
			}); err != nil {
				t.Fatal(err)
			}
		}
		mark(now.Add(-30 * 24 * time.Hour))
		mark(now)
		status := func() service.UsageStatus {
			r, err := f.svc.FlagUsage(f.ctx, "f", 7)
			if err != nil {
				t.Fatal(err)
			}
			return r.Environments["prod"].Status
		}
		if got := status(); got != service.UsageLaunched {
			t.Fatalf("without a schedule: %s", got)
		}
		f.schedule(t, "prod", service.ScheduleInput{RunAt: now.Add(time.Hour), Enabled: ptr(true)})
		if got := status(); got != service.UsageActive {
			t.Fatalf("with a pending change: %s", got)
		}
	})
}
