package llmservice

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

// transactionalSettingsRepo stores settings rows and can read and write one
// row inside a single transaction.
type transactionalSettingsRepo struct {
	mu        sync.Mutex
	values    map[string]string
	mutations int
	sets      int
}

func (r *transactionalSettingsRepo) Get(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key], nil
}

func (r *transactionalSettingsRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sets++
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *transactionalSettingsRepo) MutateSetting(_ context.Context, key string, mutate func(current string) (string, error)) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mutations++
	next, err := mutate(r.values[key])
	if err != nil {
		return "", err
	}
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = next
	return next, nil
}

// plainSettingsRepo stores settings rows without the transactional path.
type plainSettingsRepo struct {
	values map[string]string
}

func (r *plainSettingsRepo) Get(_ context.Context, key string) (string, error) {
	return r.values[key], nil
}

func (r *plainSettingsRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func storedRegistryWithGrant(t *testing.T, grantID string) string {
	t.Helper()
	data, err := json.Marshal(&Registry{Grants: []Grant{{ID: grantID, Source: TokenBankGrantSource, CreditsUsed: 5}}})
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	return string(data)
}

func registryHasGrant(reg *Registry, grantID string) bool {
	for _, grant := range reg.Grants {
		if grant.ID == grantID {
			return true
		}
	}
	return false
}

// The registry is one multi-MB JSON row. Reading it, merging the stored
// token-bank grants into it and writing it back must happen in one
// transaction, or a writer outside this process can store a grant between
// the read and the write and have that grant dropped.
func TestSaveRegistryMergesAStoredGrantThroughTheTransactionalPath(t *testing.T) {
	repo := &transactionalSettingsRepo{values: map[string]string{
		RegistryKey: storedRegistryWithGrant(t, "grant-stored"),
	}}
	caller := &Registry{Grants: []Grant{{ID: "grant-caller", Source: TokenBankGrantSource}}}
	if err := SaveRegistry(context.Background(), repo, caller); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	if repo.mutations != 1 {
		t.Fatalf("transactional mutations = %d, want 1", repo.mutations)
	}
	if repo.sets != 0 {
		t.Fatalf("plain writes = %d, want 0: the transactional path must not write outside the transaction", repo.sets)
	}
	if !registryHasGrant(caller, "grant-stored") {
		t.Fatal("the stored grant was dropped")
	}
	if !registryHasGrant(caller, "grant-caller") {
		t.Fatal("the caller's own grant was dropped")
	}
}

// A repository without the transactional path keeps the previous behavior:
// the stored grant is still merged into the caller's registry.
func TestSaveRegistryMergesAStoredGrantWithoutTheTransactionalPath(t *testing.T) {
	repo := &plainSettingsRepo{values: map[string]string{
		RegistryKey: storedRegistryWithGrant(t, "grant-stored"),
	}}
	caller := &Registry{Grants: []Grant{{ID: "grant-caller", Source: TokenBankGrantSource}}}
	if err := SaveRegistry(context.Background(), repo, caller); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	if !registryHasGrant(caller, "grant-stored") {
		t.Fatal("the stored grant was dropped")
	}
}
