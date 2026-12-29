package state

import (
	"fmt"
	"sync"
	"testing"
)

func TestStoreLifecycle(t *testing.T) {
	store := NewStore(t.TempDir())

	// Initially empty.
	f, err := store.Load()
	if err != nil {
		t.Fatalf("Load empty: %v", err)
	}
	if len(f.Branches) != 0 {
		t.Fatalf("expected empty branches, got %d", len(f.Branches))
	}

	e, err := store.Set("feat/auth", "running", "claude", "refactoring jwt")
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	if e.Status != StatusRunning || e.Agent != "claude" {
		t.Fatalf("unexpected entry: %+v", e)
	}

	// Updating without agent preserves previous agent.
	e2, err := store.Set("feat/auth", "WAITING", "", "needs approval")
	if err != nil {
		t.Fatalf("Set update failed: %v", err)
	}
	if e2.Status != StatusWaiting || e2.Agent != "claude" || e2.Note != "needs approval" {
		t.Fatalf("unexpected updated entry: %+v", e2)
	}

	// Invalid status fails.
	if _, err := store.Set("feat/auth", "bogus", "", ""); err == nil {
		t.Fatal("expected error for invalid status")
	}

	// Prune removes inactive branches.
	_, _ = store.Set("old/branch", "done", "", "merged")
	pruned, err := store.Prune(map[string]bool{"feat/auth": true})
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(pruned) != 1 || pruned[0] != "old/branch" {
		t.Fatalf("unexpected pruned list: %v", pruned)
	}

	// Delete removes entry.
	if err := store.Delete("feat/auth"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	f, err = store.Load()
	if err != nil {
		t.Fatalf("Load after delete: %v", err)
	}
	if len(f.Branches) != 0 {
		t.Fatalf("expected 0 branches, got %d", len(f.Branches))
	}
}

func TestStoreConcurrentWrites(t *testing.T) {
	store := NewStore(t.TempDir())
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			branch := fmt.Sprintf("feat/worker-%d", idx)
			if _, err := store.Set(branch, "running", "codex", fmt.Sprintf("task %d", idx)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Set error: %v", err)
	}
	f, err := store.Load()
	if err != nil {
		t.Fatalf("Load after concurrent writes: %v", err)
	}
	if len(f.Branches) != workers {
		t.Fatalf("expected %d branches, got %d", workers, len(f.Branches))
	}
}
