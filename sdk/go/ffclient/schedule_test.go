package ffclient_test

import (
	"context"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/testserver"
	"github.com/mananbatraa/feature-flag-service/sdk/go/ffclient"
)

// A scheduled change reaches a connected SDK like any other change.
func TestScheduledChangeReachesClient(t *testing.T) {
	srv := testserver.Start(t)
	srv.Admin("POST", "/api/v1/flags", map[string]any{"key": "f"}, nil)
	_, secret := srv.SDKKey("prod")
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: secret})
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	changed := make(chan time.Time, 1)
	c.OnChange(func(ev ffclient.ChangeEvent) {
		if ev.Key == "f" {
			changed <- time.Now()
		}
	})
	runAt := time.Now().Add(300 * time.Millisecond)
	srv.Admin("POST", "/api/v1/flags/f/environments/prod/schedule", map[string]any{"runAt": runAt, "enabled": true}, nil)
	select {
	case at := <-changed:
		if at.Before(runAt.Truncate(time.Microsecond)) {
			t.Fatalf("applied %s early", runAt.Sub(at))
		}
	case <-ctx.Done():
		t.Fatal("the scheduled change never arrived")
	}
	if !c.Bool("f", ffclient.User("u"), false) {
		t.Fatal("flag still off")
	}
}
