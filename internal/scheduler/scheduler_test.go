package scheduler_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/scheduler"
	"github.com/mananbatraa/feature-flag-service/internal/service"
)

type fakeRunner struct{ calls chan int }

func (f fakeRunner) RunDueChanges(context.Context) (service.ScheduleRun, error) {
	n := <-f.calls
	if n == 1 {
		return service.ScheduleRun{}, errors.New("database down")
	}
	return service.ScheduleRun{Applied: n, Failed: 1}, nil
}

// The first pass happens at once (to catch up after downtime), an error does
// not stop the loop, and Run returns when its context ends.
func TestRunPollsAndSurvivesErrors(t *testing.T) {
	f := fakeRunner{calls: make(chan int, 2)}
	f.calls <- 1
	f.calls <- 2
	seen := make(chan int, 2)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		scheduler.New(f, slog.New(slog.DiscardHandler), time.Millisecond, func(applied, failed int) { seen <- applied + failed }).Run(ctx)
		close(done)
	}()
	for _, want := range []int{0, 3} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("observed %d, want %d", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no pass")
		}
	}
	cancel()
	close(f.calls) // release a pass that is waiting
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}
