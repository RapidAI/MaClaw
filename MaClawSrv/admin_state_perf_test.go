package main

import (
	"strings"
	"testing"
	"time"
)

func TestAdminSessionsTokenHashIndexUsed(t *testing.T) {
	dataRoot := t.TempDir()
	db, release, err := acquireAdminStateDB(dataRoot)
	if err != nil {
		t.Fatalf("acquireAdminStateDB: %v", err)
	}
	defer release()

	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT id FROM admin_sessions WHERE token_hash = ?`, "hash-1")
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "idx_admin_sessions_token_hash") {
		t.Fatalf("expected idx_admin_sessions_token_hash in plan, got:\n%s", joined)
	}
}

func TestAdminStateDBPoolReusesHandleAndAuthenticates(t *testing.T) {
	prev := adminStateDBPoolForceEnabled
	adminStateDBPoolForceEnabled = true
	defer func() {
		closeAllAdminStateDBs()
		adminStateDBPoolForceEnabled = prev
	}()

	dataRoot := t.TempDir()
	now := time.Now().UTC()
	user := adminUserRecord{
		ID: "adm-1", Username: "owner", DisplayName: "Owner", Role: "owner", Status: "active",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := saveAdminUsers(dataRoot, []adminUserRecord{user}); err != nil {
		t.Fatalf("saveAdminUsers: %v", err)
	}
	rawToken := adminSessionTokenPrefix + "pooled-test-token"
	session := adminSessionRecord{
		ID: "sess-1", TokenHash: hashAdminToken(rawToken), UserID: user.ID,
		Username: user.Username, Role: user.Role,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	if err := saveAdminSessions(dataRoot, []adminSessionRecord{session}); err != nil {
		t.Fatalf("saveAdminSessions: %v", err)
	}

	db1, rel1, err := acquireAdminStateDB(dataRoot)
	if err != nil {
		t.Fatalf("acquire 1: %v", err)
	}
	rel1()
	db2, rel2, err := acquireAdminStateDB(dataRoot)
	if err != nil {
		t.Fatalf("acquire 2: %v", err)
	}
	rel2()
	if db1 != db2 {
		t.Fatal("expected pooled *sql.DB handle reuse across calls")
	}

	gotSess, gotUser, err := getAdminSessionUser(dataRoot, rawToken, now)
	if err != nil {
		t.Fatalf("getAdminSessionUser: %v", err)
	}
	if gotSess.ID != "sess-1" || gotUser.ID != "adm-1" {
		t.Fatalf("unexpected auth result: sess=%+v user=%+v", gotSess, gotUser)
	}
}

func BenchmarkGetAdminSessionUser_Pooled(b *testing.B) {
	prev := adminStateDBPoolForceEnabled
	adminStateDBPoolForceEnabled = true
	defer func() {
		closeAllAdminStateDBs()
		adminStateDBPoolForceEnabled = prev
	}()

	dataRoot := b.TempDir()
	now := time.Now().UTC()
	user := adminUserRecord{
		ID: "adm-bench", Username: "owner", Role: "owner", Status: "active",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := saveAdminUsers(dataRoot, []adminUserRecord{user}); err != nil {
		b.Fatalf("saveAdminUsers: %v", err)
	}
	rawToken := adminSessionTokenPrefix + "bench-token"
	session := adminSessionRecord{
		ID: "sess-bench", TokenHash: hashAdminToken(rawToken), UserID: user.ID,
		Username: user.Username, Role: user.Role,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	if err := saveAdminSessions(dataRoot, []adminSessionRecord{session}); err != nil {
		b.Fatalf("saveAdminSessions: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := getAdminSessionUser(dataRoot, rawToken, now); err != nil {
			b.Fatalf("getAdminSessionUser: %v", err)
		}
	}
}
