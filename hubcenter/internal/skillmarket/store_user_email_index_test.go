package skillmarket

import (
	"context"
	"strings"
	"testing"
)

// The account lookup is case-insensitive: "WHERE email = ? COLLATE NOCASE".
// The plain UNIQUE index on email cannot serve that comparison, so SQLite
// fell back to a full table scan on every lookup. The migration must add an
// index whose collation matches the comparison.
func TestStoreMigrateAddsCaseInsensitiveEmailIndex(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	var indexSQL string
	row := store.readDB.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'idx_sm_users_email_nocase_created'")
	if err := row.Scan(&indexSQL); err != nil {
		t.Fatalf("case-insensitive email index is missing: %v", err)
	}
	if indexSQL == "" {
		t.Fatal("case-insensitive email index has no definition")
	}

	// The index must actually be usable for the lookup's comparison.
	plan := store.readDB.QueryRowContext(ctx,
		"EXPLAIN QUERY PLAN SELECT id FROM sm_users WHERE email = ? COLLATE NOCASE ORDER BY created_at ASC LIMIT 1",
		"user@example.com")
	var id, parent, notUsed int
	var detail string
	if err := plan.Scan(&id, &parent, &notUsed, &detail); err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	if !containsIndexScan(detail, "idx_sm_users_email_nocase_created") {
		t.Fatalf("lookup plan does not use the case-insensitive index: %s", detail)
	}
}

// The lookup keeps working after the index is added.
func TestGetUserByEmailRemainsCaseInsensitiveWithTheIndex(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	created := createTestUser(t, store, "Case.User@Example.com", 7)

	found, err := store.GetUserByEmail(ctx, "case.user@example.com")
	if err != nil {
		t.Fatalf("lookup by lower-cased address: %v", err)
	}
	if found == nil || found.ID != created.ID {
		t.Fatalf("lookup returned %+v, want the user %s", found, created.ID)
	}
}

func containsIndexScan(detail, index string) bool {
	return strings.Contains(detail, index)
}
