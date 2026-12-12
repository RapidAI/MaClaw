package user

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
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

// TestTheReadonlyOpenIsReallyReadOnlyAndEscapesThePath：只读连接真的只读，
// 而且路径里的特殊字符不把它带沟里。
//
// 这一条同时咬两个守卫：
//
//  1. **真只读** —— 连接写不进去。`mode=ro` 没了的话它就红（写进去了）。
//  2. **URI 转义** —— 只读 DSN 走 `file:` URI，路径里的 `#` 是 fragment 的
//     分隔符（Windows 文件名允许 `#`），不转义就把路径截断了：SQLite 会
//     打开**另一个**文件（还会顺手把它建出来），顺带 `mode=ro` 也一起丢掉
//     —— 实测：不转义时那条连接是**读写**的，而且指向一个空库。
//
// 空格（`C:\Users\John Smith\...`）在 URI 里 SQLite 反而容忍，咬不住 ——
// `#` 才是那个真会断的字符。
func TestTheReadonlyOpenIsReallyReadOnlyAndEscapesThePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data dir#with space")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	jsonPath := filepath.Join(dir, "user_model.json")
	dbPath := userModelDBPath(jsonPath)

	writer, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open writer: %v", err)
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec(`CREATE TABLE user_profile_dimensions (
		name TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT '',
		confidence REAL NOT NULL DEFAULT 0,
		user_confirmed INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := writer.Exec(`INSERT INTO user_profile_dimensions(name, value) VALUES('communication_style', '先给结论')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	store, err := openUserModelStoreReadOnly(jsonPath)
	if err != nil {
		t.Fatalf("openUserModelStoreReadOnly: %v", err)
	}
	defer func() { _ = store.db.Close() }()

	var value string
	if err := store.db.QueryRow(`SELECT value FROM user_profile_dimensions LIMIT 1`).Scan(&value); err != nil {
		t.Fatalf("query: %v —— 路径里的 # 没转义，只读连接打开了另一个文件", err)
	}
	if value != "先给结论" {
		t.Fatalf("value = %q, want %q", value, "先给结论")
	}

	if _, err := store.db.Exec(`INSERT INTO user_profile_dimensions(name, value) VALUES('x', 'y')`); err == nil {
		t.Fatalf("只读连接竟然写进去了 —— 那不是只读")
	} else if !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("写失败的理由不对: %v —— 该报 readonly 才对", err)
	}
}
