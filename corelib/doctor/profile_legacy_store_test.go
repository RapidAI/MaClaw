package doctor

// 核对面（`maclaw-cli doctor`）在**老库**上也得说真话。
//
// §19.68：老库只有四列，读画像的那条路照着新表结构写死 → 报「没有画像」。
// 运维按 §19.43 步骤 1 核对采集对不对时，看到的是一台「没有画像」的机器
// —— 而库里明明有。

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileCheckSeesALegacyStore(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	path := filepath.Join(base, "data", "user_model.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// 库名就是 JSON 档案换个后缀（与 `userModelDBPath` 同一个约定）。
	dbPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".db"
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE user_profile_dimensions (
    name TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    confidence REAL NOT NULL DEFAULT 0,
    user_confirmed INTEGER NOT NULL DEFAULT 0
);`,
		`CREATE TABLE user_profile_evidence (
    dimension_name TEXT NOT NULL,
    position INTEGER NOT NULL,
    observation TEXT NOT NULL,
    timestamp_unix_nano INTEGER NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(dimension_name, position)
);`,
		`CREATE TABLE user_profile_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`,
		`INSERT INTO user_profile_dimensions(name, value, confidence, user_confirmed) VALUES('taboos','搞竞品分析',0.8,0);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "画像存在=是") {
		t.Fatalf("核对面在老库上把画像报成了没有：%q", check.Message)
	}
	if !strings.Contains(check.Message, "dimensions=1") {
		t.Fatalf("核对面在老库上看不到维度数：%q", check.Message)
	}
	if !strings.Contains(check.Message, "维度=taboos") {
		t.Fatalf("核对面在老库上看不到维度名：%q", check.Message)
	}
}
