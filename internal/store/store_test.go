package store_test

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mananbatraa/feature-flag-service/internal/store"
	"github.com/mananbatraa/feature-flag-service/internal/store/storetest"
)

func TestMemory(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemory() })
}

// TestPostgres runs the contract suite against a real database when
// FFS_TEST_DATABASE_URL is set (CI provides one).
func TestPostgres(t *testing.T) {
	url := os.Getenv("FFS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("FFS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	storetest.Run(t, func(t *testing.T) store.Store {
		pg, err := store.OpenPostgres(ctx, url, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		if err := pg.Truncate(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pg.Close)
		return pg
	})
}

func TestPostgresStartupLockSerializes(t *testing.T) {
	url := os.Getenv("FFS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("FFS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	a, err := store.OpenPostgres(ctx, url, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := store.OpenPostgres(ctx, url, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var inside, maxInside atomic.Int32
	var wg sync.WaitGroup
	for _, s := range []store.Store{a, b, a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = store.WithStartupLock(ctx, s, func() error {
				n := inside.Add(1)
				for {
					m := maxInside.Load()
					if n <= m || maxInside.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				inside.Add(-1)
				return nil
			})
		}()
	}
	wg.Wait()
	if maxInside.Load() != 1 {
		t.Fatalf("%d holders at once", maxInside.Load())
	}
}
