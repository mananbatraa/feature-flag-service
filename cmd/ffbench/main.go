// Command ffbench measures update propagation: it connects N Go SDK clients
// to a server, changes a flag through the admin API repeatedly, and reports
// how long each change takes to reach every client over SSE.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/mananbatraa/feature-flag-service/sdk/go/ffclient"
)

func main() {
	url := flag.String("url", "http://localhost:8080", "server base URL the SDK clients connect to")
	adminURL := flag.String("admin-url", "", "server the changes are written to (default: -url); use another replica to measure cross-replica fan-out")
	token := flag.String("token", os.Getenv("FFS_ADMIN_TOKEN"), "admin token")
	env := flag.String("env", "development", "environment")
	clients := flag.Int("clients", 500, "SDK clients (one SSE stream each)")
	updates := flag.Int("updates", 30, "flag changes to measure")
	gap := flag.Duration("gap", 100*time.Millisecond, "pause between changes")
	jsonOut := flag.Bool("json", false, "print JSON")
	perKey := flag.Int("clients-per-key", 50, "clients sharing one SDK key (the server rate-limits each key; default burst 100)")
	flag.Parse()
	if *adminURL == "" {
		*adminURL = *url
	}
	if err := run(*url, *adminURL, *token, *env, *clients, max(*perKey, 1), *updates, *gap, *jsonOut); err != nil {
		fmt.Fprintln(os.Stderr, "ffbench:", err)
		os.Exit(1)
	}
}

func call(url, token, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func pct(d []time.Duration, p float64) time.Duration {
	return d[min(len(d)-1, int(float64(len(d))*p))]
}

func run(url, adminURL, token, env string, n, perKey, updates int, gap time.Duration, jsonOut bool) error {
	// Like real fleets (one key per service), spread clients over several
	// keys so the per-key rate limit does not throttle the connect burst.
	secrets := make([]string, (n+perKey-1)/perKey)
	for i := range secrets {
		var key struct {
			Secret string `json:"secret"`
		}
		if err := call(adminURL, token, "POST", "/api/v1/environments/"+env+"/keys", map[string]string{"name": fmt.Sprintf("ffbench-%d", i)}, &key); err != nil {
			return err
		}
		secrets[i] = key.Secret
	}
	flagKey := fmt.Sprintf("bench-%d", time.Now().UnixNano())
	if err := call(adminURL, token, "POST", "/api/v1/flags", map[string]any{"key": flagKey}, nil); err != nil {
		return err
	}

	transport := &http.Transport{MaxIdleConnsPerHost: n, MaxConnsPerHost: 0}
	log := slog.New(slog.DiscardHandler)
	var mu sync.Mutex
	seen := map[bool][]time.Time{} // value -> arrival times for the current change
	var want bool
	cs := make([]*ffclient.Client, n)
	for i := range cs {
		c := ffclient.New(ffclient.Config{BaseURL: url, SDKKey: secrets[i/perKey], HTTPClient: &http.Client{Transport: transport}, Logger: log})
		cs[i] = c
		c.OnChange(func(ev ffclient.ChangeEvent) {
			if ev.Key != flagKey {
				return
			}
			at := time.Now()
			v := c.Bool(flagKey, ffclient.User("u"), false)
			mu.Lock()
			if v == want {
				seen[v] = append(seen[v], at)
			}
			mu.Unlock()
		})
	}
	defer func() {
		for _, c := range cs {
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, c := range cs {
		if err := c.WaitForInitialization(ctx); err != nil {
			return err
		}
	}

	var all []time.Duration
	var fullFanout []time.Duration
	for i := range updates {
		mu.Lock()
		want = i%2 == 0
		seen[want] = nil
		mu.Unlock()
		start := time.Now()
		if err := call(adminURL, token, "POST", "/api/v1/flags/"+flagKey+"/environments/"+env+"/toggle", map[string]any{"enabled": want}, nil); err != nil {
			return err
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			mu.Lock()
			got := len(seen[want])
			mu.Unlock()
			if got >= n {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("change %d reached %d/%d clients", i, got, n)
			}
			time.Sleep(time.Millisecond)
		}
		mu.Lock()
		last := start
		for _, at := range seen[want] {
			all = append(all, at.Sub(start))
			if at.After(last) {
				last = at
			}
		}
		mu.Unlock()
		fullFanout = append(fullFanout, last.Sub(start))
		time.Sleep(gap)
	}
	slices.Sort(all)
	slices.Sort(fullFanout)
	res := map[string]any{
		"clients": n, "updates": updates,
		"p50_ms": ms(pct(all, .50)), "p95_ms": ms(pct(all, .95)), "p99_ms": ms(pct(all, .99)), "max_ms": ms(all[len(all)-1]),
		"fanout_p50_ms": ms(pct(fullFanout, .50)), "fanout_max_ms": ms(fullFanout[len(fullFanout)-1]),
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	fmt.Printf("%d clients, %d changes (write -> client sees new value)\n", n, updates)
	fmt.Printf("  per client: p50 %.1fms  p95 %.1fms  p99 %.1fms  max %.1fms\n", res["p50_ms"], res["p95_ms"], res["p99_ms"], res["max_ms"])
	fmt.Printf("  all clients updated: p50 %.1fms  max %.1fms\n", res["fanout_p50_ms"], res["fanout_max_ms"])
	return nil
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
