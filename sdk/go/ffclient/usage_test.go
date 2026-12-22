package ffclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/service"
	"github.com/mananbatraa/feature-flag-service/internal/testserver"
	"github.com/mananbatraa/feature-flag-service/sdk/go/ffclient"
)

func usageOf(srv *testserver.Server, flag string) map[int]int64 {
	var r service.FlagUsageReport
	srv.Admin("GET", "/api/v1/flags/"+flag+"/usage", nil, &r)
	out := map[int]int64{}
	for _, v := range r.Environments["dev"].Variations {
		if v.Variation == nil {
			out[-1] = v.Count
		} else {
			out[*v.Variation] = v.Count
		}
	}
	return out
}

func TestUsageReachesTheServer(t *testing.T) {
	srv := testserver.Start(t)
	_, secret := srv.SDKKey("dev")
	for _, k := range []string{"checkout", "unused", "old"} {
		srv.Admin("POST", "/api/v1/flags", map[string]any{"key": k}, nil)
	}
	srv.Admin("POST", "/api/v1/flags/old/archive", nil, nil)
	c := ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: secret, Logger: quiet(), UsageInterval: 20 * time.Millisecond})
	defer c.Close()
	u := ffclient.User("u1")
	c.Bool("checkout", u, true) // not initialized (or just): must not break anything
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	c.Close()

	c = ffclient.New(ffclient.Config{BaseURL: srv.URL, SDKKey: secret, Logger: quiet(), UsageInterval: 20 * time.Millisecond})
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	before := usageOf(srv, "checkout")[1]
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 500 {
				c.Bool("checkout", u, true)
				time.Sleep(10 * time.Microsecond) // overlap with several reports
			}
		})
	}
	wg.Wait()
	c.String("checkout", u, "x") // wrong type: the caller gets its default
	var out bool
	c.JSON("checkout", u, &out)
	c.Bool("old", u, false) // archived but still in the code
	c.Bool("missing", u, false)
	c.AllFlags(u)
	c.Close() // sends what is left

	waitFor(t, "usage to be stored", func() bool { return usageOf(srv, "checkout")[1]-before >= 4001 && usageOf(srv, "old")[-1] == 1 })
	if got := usageOf(srv, "checkout"); got[1]-before != 4001 || got[-1] != 1 {
		t.Errorf("checkout: %v (before: %d), want 4001 off and 1 default", got, before)
	}
	if got := usageOf(srv, "unused"); len(got) != 0 {
		t.Errorf("unused flag has usage: %v", got)
	}
}

// usageServer serves one flag and answers usage reports with the status
// that status returns.
func usageServer(t *testing.T, status func(n int) int) (url string, accepted *atomic.Int64, reports *atomic.Int32) {
	t.Helper()
	accepted, reports = &atomic.Int64{}, &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sdk/v1/usage" {
			if r.URL.Path != "/sdk/v1/ruleset" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"environment":"dev","version":1,"flags":{"f":{"key":"f","kind":"boolean","variations":[{"value":true},{"value":false}],"offVariation":1,"salt":"s","version":1}}}`))
			return
		}
		code := status(int(reports.Add(1)))
		var in struct {
			Counts []struct{ Count int64 }
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if code == http.StatusAccepted {
			for _, c := range in.Counts {
				accepted.Add(c.Count)
			}
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	return s.URL, accepted, reports
}

func usageClient(t *testing.T, url string, disable bool) *ffclient.Client {
	t.Helper()
	c := ffclient.New(ffclient.Config{BaseURL: url, SDKKey: "k", Logger: quiet(), UsageInterval: 5 * time.Millisecond, DisableUsage: disable})
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.WaitForInitialization(ctx); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUsageIsKeptUntilAccepted(t *testing.T) {
	url, accepted, reports := usageServer(t, func(n int) int {
		return []int{0, 503, 429, 500, http.StatusAccepted}[min(n, 4)]
	})
	c := usageClient(t, url, false)
	for range 10 {
		c.Bool("f", ffclient.User("u"), false)
	}
	waitFor(t, "a successful retry", func() bool { return accepted.Load() == 10 })
	if reports.Load() < 4 {
		t.Fatalf("%d reports", reports.Load())
	}
}

func TestUsageStopsWhenTheServerDoesNotSupportIt(t *testing.T) {
	url, _, reports := usageServer(t, func(int) int { return http.StatusNotFound })
	c := usageClient(t, url, false)
	c.Bool("f", ffclient.User("u"), false)
	waitFor(t, "the first report", func() bool { return reports.Load() == 1 })
	c.Bool("f", ffclient.User("u"), false)
	time.Sleep(50 * time.Millisecond)
	if n := reports.Load(); n != 1 {
		t.Fatalf("%d reports to a server without the endpoint", n)
	}
}

func TestDisableUsage(t *testing.T) {
	url, _, reports := usageServer(t, func(int) int { return http.StatusAccepted })
	c := usageClient(t, url, true)
	c.Bool("f", ffclient.User("u"), false)
	c.Close()
	if n := reports.Load(); n != 0 {
		t.Fatalf("%d reports although disabled", n)
	}
}

// Closing while a report is in flight waits for it instead of cancelling and
// sending the same counts again.
func TestCloseDoesNotReportTwice(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	url, accepted, reports := usageServer(t, func(int) int {
		once.Do(func() { close(started) })
		time.Sleep(100 * time.Millisecond)
		return http.StatusAccepted
	})
	c := usageClient(t, url, false)
	c.Bool("f", ffclient.User("u"), false)
	<-started
	c.Close()
	if n, r := accepted.Load(), reports.Load(); n != 1 || r != 1 {
		t.Fatalf("%d evaluations in %d reports, want 1 in 1", n, r)
	}
}
