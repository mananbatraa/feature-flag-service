package store_test

import (
	"context"
	"log/slog"
	"os"
	"testing"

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
