package user

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 诊断读画像**不改用户的存储**（§19.43 步骤 7、§19.78）。
//
// 这一条以前只钉了「不建库」：存储不在就当「没有画像」，而不是在用户的
// data 目录里凭空造一份出来（§19.61）。off 档真机验收（轮六十一）才发现
// 另一半：**存储已经在了**的情况下，只读连接关闭时 SQLite 仍会做 WAL
// checkpoint —— 主库的 mtime 变了（实测）。
//
// 判据是**主库的 mtime**：内容没变不算数（WAL 合并之后内容一模一样，
// mtime 变了）。

// writeProfileStoreWithWAL 造一份「WAL 还在盘上、且没有别的连接」的存储，
// 返回它的 json 路径。
//
// **为什么要复制一份**：WAL checkpoint 发生在「最后一个连接关闭」的时候 ——
// 写连接还开着的时候，只读连接关掉什么也不会发生（实测：钉子当时红了 0 条）。
// 真机上 doctor 是**唯一**那个连接，所以那份库上没有别的连接在。
//
// 于是这里把 db + wal + shm 三件套复制到另一个目录，再关掉写连接：副本上
// 只剩待测的只读连接，前提与真机一致。
func writeProfileStoreWithWAL(t *testing.T, jsonPath string) string {
	t.Helper()
	dbPath := userModelDBPath(jsonPath)
	writer, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`CREATE TABLE IF NOT EXISTS user_profile_dimensions (
		name TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT '',
		confidence REAL NOT NULL DEFAULT 0,
		user_confirmed INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`CREATE TABLE IF NOT EXISTS user_profile_evidence (
		dimension_name TEXT NOT NULL,
		position INTEGER NOT NULL,
		observation TEXT NOT NULL,
		timestamp_unix_nano INTEGER NOT NULL,
		source TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(dimension_name, position)
	)`); err != nil {
		t.Fatalf("create evidence table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO user_profile_dimensions(name, value) VALUES('communication_style', '先给结论')`); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// 三件套复制到副本目录。
	snapDir := t.TempDir()
	snapDB := filepath.Join(snapDir, "user_model.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(dbPath + suffix)
		if err != nil {
			continue
		}
		if err := os.WriteFile(snapDB+suffix, raw, 0o600); err != nil {
			t.Fatalf("copy %s: %v", suffix, err)
		}
	}
	_ = writer.Close()
	return filepath.Join(snapDir, "user_model.json")
}

// TestTheReadonlyOpenDoesNotTouchTheStore：只读打开存储不该动用户的存储。
func TestTheReadonlyOpenDoesNotTouchTheStore(t *testing.T) {
	dir := t.TempDir()
	jsonPath := writeProfileStoreWithWAL(t, filepath.Join(dir, "user_model.json"))
	dbPath := userModelDBPath(jsonPath)

	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	store, err := openUserModelStoreReadOnly(jsonPath)
	if err != nil {
		t.Fatalf("openUserModelStoreReadOnly: %v", err)
	}
	var name, value string
	if err := store.db.QueryRow(`SELECT name, value FROM user_profile_dimensions LIMIT 1`).Scan(&name, &value); err != nil {
		t.Fatalf("query: %v", err)
	}
	if value != "先给结论" {
		t.Fatalf("value = %q, want %q —— 只读连接读不到东西", value, "先给结论")
	}
	if err := store.db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	after, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("mtime = %v, want %v —— 诊断读画像不该改用户的存储（WAL checkpoint 改了主库）",
			after.ModTime().Format(time.RFC3339Nano), before.ModTime().Format(time.RFC3339Nano))
	}
}

// TestLocalProfileFactsDoesNotTouchTheStore：诊断面那个入口也一样。
//
// `LocalProfileFacts` 是两条诊断路（`maclaw-cli doctor` 与 GUI 的
// System Doctor 在 off 档下）共用的那一条 —— 它改库，用户看到的就是
// 「我只是看了一眼诊断，用户的画像库就被改了」。
func TestLocalProfileFactsDoesNotTouchTheStore(t *testing.T) {
	dir := t.TempDir()
	jsonPath := writeProfileStoreWithWAL(t, filepath.Join(dir, "user_model.json"))
	dbPath := userModelDBPath(jsonPath)

	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	facts, ok, err := LocalProfileFacts(jsonPath, "")
	if err != nil {
		t.Fatalf("LocalProfileFacts: %v", err)
	}
	if !ok {
		t.Fatalf("LocalProfileFacts says there is no profile —— 读不到东西")
	}
	if facts.Dimensions != 1 {
		t.Fatalf("dimensions = %d, want 1", facts.Dimensions)
	}

	after, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("mtime = %v, want %v —— 诊断读画像不该改用户的存储",
			after.ModTime().Format(time.RFC3339Nano), before.ModTime().Format(time.RFC3339Nano))
	}
}
