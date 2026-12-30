package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/mananbatraa/feature-flag-service/eval"
	"github.com/mananbatraa/feature-flag-service/internal/store"
)

// Limits on scheduled changes.
const (
	// MaxPendingChanges is per flag and environment.
	MaxPendingChanges = 50
	// MaxScheduleAhead catches a mistyped year.
	MaxScheduleAhead = 366 * 24 * time.Hour

	finishedShown = 20
	dueBatch      = 500
)

// ScheduleInput describes a change to make later. At least one of Enabled
// and Fallthrough must be set; a nil one is left as it is when the change
// runs, so edits made in the meantime survive.
type ScheduleInput struct {
	RunAt       time.Time   `json:"runAt"`
	Enabled     *bool       `json:"enabled"`
	Fallthrough *eval.Serve `json:"fallthrough"`
	Comment     string      `json:"comment"`
}

// FlagSchedule is a flag's scheduled changes in all environments.
type FlagSchedule struct {
	// Pending is in the order the changes will run.
	Pending []store.ScheduledChange `json:"pending"`
	// Finished has the latest changes that ran, failed or were cancelled,
	// newest first.
	Finished []store.ScheduledChange `json:"finished"`
}

// applyTo returns c with the scheduled change made to it.
func applyTo(c store.EnvConfig, enabled *bool, serve *eval.Serve) store.EnvConfig {
	if enabled != nil {
		c.Enabled = *enabled
	}
	if serve != nil {
		c.Fallthrough = *serve
	}
	return c
}

func publishSchedule(ctx context.Context, tx store.Tx, c store.ScheduledChange) error {
	return tx.Publish(ctx, store.Change{Env: c.Env, Kind: store.ChangeSchedule, Key: c.Flag})
}

// ScheduleChange plans a change to a flag's targeting in env. The change is
// validated against the current targeting now and again when it runs.
func (s *Service) ScheduleChange(ctx context.Context, actor, key, env string, in ScheduleInput) (store.ScheduledChange, error) {
	now := s.now()
	c := store.ScheduledChange{
		ID: "sch_" + randomHex(), Flag: key, Env: env, RunAt: in.RunAt.UTC().Truncate(time.Microsecond),
		Enabled: in.Enabled, Fallthrough: in.Fallthrough, Comment: in.Comment,
		Status: store.SchedulePending, CreatedBy: actor, CreatedAt: now,
	}
	var problems []eval.Problem
	switch {
	case in.RunAt.IsZero():
		problems = append(problems, eval.Problem{Field: "runAt", Message: "is required"})
	case !c.RunAt.After(now):
		problems = append(problems, eval.Problem{Field: "runAt", Message: "must be in the future"})
	case c.RunAt.Sub(now) > MaxScheduleAhead:
		problems = append(problems, eval.Problem{Field: "runAt", Message: "must be within a year"})
	}
	if in.Enabled == nil && in.Fallthrough == nil {
		problems = append(problems, eval.Problem{Field: "enabled", Message: "set enabled, fallthrough or both"})
	}
	if len(problems) > 0 {
		return store.ScheduledChange{}, &eval.ValidationError{Problems: problems}
	}
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		meta, err := tx.GetFlag(ctx, key)
		if err != nil {
			return err
		}
		if meta.Archived {
			return invalid("flag %q is archived", key)
		}
		cfg, err := tx.GetConfig(ctx, key, env)
		if err != nil {
			return err
		}
		if err := s.checkConfig(ctx, tx, meta, env, applyTo(cfg, c.Enabled, c.Fallthrough)); err != nil {
			return err
		}
		pending, err := tx.ListScheduledChanges(ctx, store.ScheduleFilter{Flag: key, Env: env, Limit: MaxPendingChanges})
		if err != nil {
			return err
		}
		if len(pending) >= MaxPendingChanges {
			return invalid("flag %q already has %d scheduled changes in %s", key, MaxPendingChanges, env)
		}
		if err := tx.InsertScheduledChange(ctx, c); err != nil {
			return err
		}
		if err := publishSchedule(ctx, tx, c); err != nil {
			return err
		}
		return audit(ctx, tx, now, actor, "flag.schedule", "flag", key, env, c.Comment, nil, c)
	})
	if err != nil {
		return store.ScheduledChange{}, err
	}
	return c, nil
}

// CancelScheduledChange cancels a pending change of the flag.
func (s *Service) CancelScheduledChange(ctx context.Context, actor, key, id string) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		c, err := tx.GetScheduledChange(ctx, id)
		if err != nil {
			return err
		}
		if c.Flag != key {
			return ErrNotFound
		}
		now := s.now()
		err = tx.FinishScheduledChange(ctx, id, store.ScheduleCancelled, "", now)
		if errors.Is(err, ErrStale) {
			return invalid("this scheduled change has already run or been cancelled")
		}
		if err != nil {
			return err
		}
		if err := publishSchedule(ctx, tx, c); err != nil {
			return err
		}
		return audit(ctx, tx, now, actor, "flag.unschedule", "flag", key, c.Env, "", c, nil)
	})
}

// FlagSchedule returns a flag's pending and latest finished changes.
func (s *Service) FlagSchedule(ctx context.Context, key string) (FlagSchedule, error) {
	var out FlagSchedule
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetFlag(ctx, key); err != nil {
			return err
		}
		pending, err := tx.ListScheduledChanges(ctx, store.ScheduleFilter{Flag: key})
		if err != nil {
			return err
		}
		finished, err := tx.ListScheduledChanges(ctx, store.ScheduleFilter{Flag: key, Finished: true, Limit: finishedShown})
		out = FlagSchedule{Pending: nonNil(pending), Finished: nonNil(finished)}
		return err
	})
	return out, err
}

// EnvSchedule returns every pending change in env, in the order they will run.
func (s *Service) EnvSchedule(ctx context.Context, env string) ([]store.ScheduledChange, error) {
	var out []store.ScheduledChange
	err := s.st.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.GetEnvironment(ctx, env); err != nil {
			return err
		}
		pending, err := tx.ListScheduledChanges(ctx, store.ScheduleFilter{Env: env})
		out = nonNil(pending)
		return err
	})
	return out, err
}

// ScheduleRun counts what one pass over the due changes did.
type ScheduleRun struct{ Applied, Failed int }

// RunDueChanges applies every pending change whose time has come, in order.
// Any number of servers may call it at the same time: each change is made
// once. A change that is no longer valid is marked failed. One that could not
// be stored stays pending for the next call, and holds back later changes to
// the same flag and environment, so changes never apply out of order.
func (s *Service) RunDueChanges(ctx context.Context) (ScheduleRun, error) {
	var res ScheduleRun
	var due []store.ScheduledChange
	err := s.st.InTx(ctx, func(tx store.Tx) (err error) {
		due, err = tx.ListScheduledChanges(ctx, store.ScheduleFilter{DueBy: s.now(), Limit: dueBatch})
		return err
	})
	if err != nil {
		return res, err
	}
	var errs []error
	blocked := map[[2]string]bool{}
	for _, c := range due {
		target := [2]string{c.Env, c.Flag}
		if blocked[target] {
			continue
		}
		err := s.applyScheduled(ctx, c)
		status := store.ScheduleApplied
		var ve *eval.ValidationError
		var ie *InvalidError
		if errors.As(err, &ve) || errors.As(err, &ie) {
			status = store.ScheduleFailed
			err = s.failScheduled(ctx, c, err.Error())
		}
		switch {
		case errors.Is(err, ErrStale), errors.Is(err, ErrNotFound):
			// Another server ran it, or it was cancelled or its flag deleted.
		case err != nil:
			blocked[target] = true
			errs = append(errs, fmt.Errorf("%s (flag %s in %s): %w", c.ID, c.Flag, c.Env, err))
		case status == store.ScheduleApplied:
			res.Applied++
		default:
			res.Failed++
		}
	}
	return res, errors.Join(errs...)
}

// applyScheduled marks c applied and makes the change in one transaction, so
// a crash can neither lose the change nor make it twice.
func (s *Service) applyScheduled(ctx context.Context, c store.ScheduledChange) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		// Serialises with other writers, including another server that is
		// applying the same change.
		v, err := tx.BumpEnvironment(ctx, c.Env)
		if err != nil {
			return err
		}
		now := s.now()
		if err := tx.FinishScheduledChange(ctx, c.ID, store.ScheduleApplied, "", now); err != nil {
			return err
		}
		meta, err := tx.GetFlag(ctx, c.Flag)
		if err != nil {
			return err
		}
		if meta.Archived {
			return invalid("the flag was archived")
		}
		before, err := tx.GetConfig(ctx, c.Flag, c.Env)
		if err != nil {
			return err
		}
		after := applyTo(before, c.Enabled, c.Fallthrough)
		// Someone may have made the same edit by hand; SDKs then have nothing
		// to learn.
		if !reflect.DeepEqual(before, after) {
			if err := s.checkConfig(ctx, tx, meta, c.Env, after); err != nil {
				return err
			}
			after.Version, after.UpdatedAt = v, now
			if err := tx.PutConfig(ctx, c.Flag, c.Env, after, before.Version); err != nil {
				return err
			}
			if err := tx.Publish(ctx, store.Change{Env: c.Env, Kind: store.ChangeFlag, Key: c.Flag, EnvVersion: v}); err != nil {
				return err
			}
		}
		if err := publishSchedule(ctx, tx, c); err != nil {
			return err
		}
		return audit(ctx, tx, now, c.CreatedBy, "flag.scheduled_change", "flag", c.Flag, c.Env, c.Comment, before, after)
	})
}

func (s *Service) failScheduled(ctx context.Context, c store.ScheduledChange, reason string) error {
	return s.st.InTx(ctx, func(tx store.Tx) error {
		now := s.now()
		if err := tx.FinishScheduledChange(ctx, c.ID, store.ScheduleFailed, reason, now); err != nil {
			return err
		}
		if err := publishSchedule(ctx, tx, c); err != nil {
			return err
		}
		return audit(ctx, tx, now, c.CreatedBy, "flag.schedule_failed", "flag", c.Flag, c.Env, reason, c, nil)
	})
}
