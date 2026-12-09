package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Two writers that each read the row and write it back must not lose an
// update. The transaction takes the write lock up front, so the second
// writer reads what the first one stored.
func TestMutateSettingDoesNotLoseAConcurrentUpdate(t *testing.T) {
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "hub-settings-concurrent.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 4,
		MaxWriteIdleConns: 2,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	repo := &systemRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	if err := repo.Set(ctx, "counter", "0"); err != nil {
		t.Fatalf("set: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = repo.MutateSetting(ctx, "counter", func(current string) (string, error) {
				n, convErr := strconv.Atoi(current)
				if convErr != nil {
					return "", convErr
				}
				// Widen the window between the read and the write.
				time.Sleep(20 * time.Millisecond)
				return strconv.Itoa(n + 1), nil
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	stored, err := repo.Get(ctx, "counter")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored != "2" {
		t.Fatalf("counter = %q, want 2: one update was lost", stored)
	}
}

// MutateSetting reads the current value of a settings row and writes the
// returned value. Both halves share one transaction, so the mutation always
// sees the row as it is stored and a failed mutation leaves it untouched.
func TestMutateSettingReadsAndWritesOneRow(t *testing.T) {
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "hub-settings-transaction.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	repo := &systemRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	if err := repo.Set(ctx, "llm_service_registry", `{"a":1}`); err != nil {
		t.Fatalf("set: %v", err)
	}
	seen := ""
	next, err := repo.MutateSetting(ctx, "llm_service_registry", func(current string) (string, error) {
		seen = current
		return `{"a":2}`, nil
	})
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}
	if seen != `{"a":1}` {
		t.Fatalf("the mutation saw %q, want the stored value", seen)
	}
	if next != `{"a":2}` {
		t.Fatalf("the mutation returned %q", next)
	}
	stored, err := repo.Get(ctx, "llm_service_registry")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if stored != `{"a":2}` {
		t.Fatalf("stored value = %q, want the mutated value", stored)
	}
	// A row that does not exist yet is created by the mutation.
	if _, err := repo.MutateSetting(ctx, "brand_new_key", func(current string) (string, error) {
		if current != "" {
			t.Fatalf("missing row read %q, want empty", current)
		}
		return "created", nil
	}); err != nil {
		t.Fatalf("mutate new row: %v", err)
	}
	if stored, err := repo.Get(ctx, "brand_new_key"); err != nil || stored != "created" {
		t.Fatalf("new row = %q err=%v", stored, err)
	}
	// A failed mutation leaves the stored row untouched.
	if _, err := repo.MutateSetting(ctx, "llm_service_registry", func(current string) (string, error) {
		return "", errors.New("boom")
	}); err == nil {
		t.Fatal("expected the failed mutation to return its error")
	}
	if stored, err := repo.Get(ctx, "llm_service_registry"); err != nil || stored != `{"a":2}` {
		t.Fatalf("row after a failed mutation = %q err=%v", stored, err)
	}
}
