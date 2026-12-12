package user

// 老库（首版表结构）上的只读诊断，不能报「没有画像」。
//
// §19.68：首版库（ddf28aef）的 user_profile_dimensions 只有四列
// （name / value / confidence / user_confirmed），后加的几列在那份库里根本
// 不存在。只读诊断**不补列**（诊断不改库，§19.61），所以读的时候必须按
// 库里**实际有的列**取 —— 照着新表结构写死的话，老库上读画像在 prepare
// 阶段就报 no such column，而诊断面把那个错误当成「没有画像」：一份明明在
// 的画像被报成没有，运维朝错的方向查。

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// writeLegacyProfileStore 造一个首版形状的画像库。
func writeLegacyProfileStore(t *testing.T, jsonPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", userModelDBPath(jsonPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
		`INSERT INTO user_profile_dimensions(name, value, confidence, user_confirmed) VALUES('preferred_languages','Go',0.6,0);`,
		// 首版库是**导过**旧 JSON 档案的（标记与 SQLite 库同期引入）——
		// 没有这个标记的话，读写打开会把库里的画像当成空的重新导一遍。
		`INSERT INTO user_profile_meta(key, value) VALUES('legacy_json_imported','1');`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func TestLocalProfileFactsReadsALegacyStore(t *testing.T) {
	jsonPath := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyProfileStore(t, jsonPath)

	facts, ok, err := LocalProfileFacts(jsonPath, DesktopOwnerID)
	if err != nil {
		t.Fatalf("老库上的画像读不动：%v", err)
	}
	if !ok {
		t.Fatal("老库上的画像被读成了「没有画像」")
	}
	if facts.Dimensions != 1 {
		t.Fatalf("维度数不对：%d（%+v）", facts.Dimensions, facts)
	}
	if len(facts.DimensionNames) != 1 || facts.DimensionNames[0] != DimensionPreferredLanguages {
		t.Fatalf("维度名不对：%v", facts.DimensionNames)
	}
}

// 库坏了 ≠ 没有画像：读不动要说「读不动」。
//
// 诊断面以前把这两种情况报成同一句「画像存在=否」—— 运维会去找「为什么没
// 采到」，而真相是「存储坏了，要修存储」（§18.2 的反馈回路）。
func TestLocalProfileFactsReportsAnUnreadableStore(t *testing.T) {
	jsonPath := filepath.Join(t.TempDir(), "user_model.json")
	dbPath := userModelDBPath(jsonPath)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("this is not a sqlite database"), 0o644); err != nil {
		t.Fatal(err)
	}

	facts, ok, err := LocalProfileFacts(jsonPath, DesktopOwnerID)
	if err == nil {
		t.Fatal("a store that cannot be read was reported as 'no profile'")
	}
	if ok {
		t.Fatalf("a store that cannot be read was reported as a profile: %+v", facts)
	}
}

// 升级场景：老库被**读写**打开时，补列要把它补成新表结构，画像照常读得到。
func TestNewModelForOwnerUpgradesALegacyStore(t *testing.T) {
	jsonPath := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyProfileStore(t, jsonPath)

	model, err := NewModelForOwner(jsonPath, DesktopOwnerID)
	if err != nil {
		t.Fatalf("老库开不起来：%v", err)
	}
	defer model.Close()

	profile := model.GetProfile()
	if got := profile.PreferredLanguages.DisplayValue(); got != "Go" {
		t.Fatalf("老库里的取值没读回来：%q", got)
	}
	// 补出来的列**名字要对** —— 补成别的名字，等于没补（这一条逮过一次
	// 把列名落在缝合处的回归）。
	db, err := sql.Open("sqlite", userModelDBPath(jsonPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns, err := userProfileDimensionColumns(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"value_set", "value_times", "value_cleared_times", "updated_at_unix_nano", "expired_at_unix_nano", "cleared_at_unix_nano"} {
		if !columns[want] {
			t.Fatalf("列没补上：%s", want)
		}
	}
}

// 补列是 check-then-act：两个进程同时开同一个旧库，后一个会在自己的
// PRAGMA 之后撞上「duplicate column name」—— 而列其实**已经被前一个加好
// 了**。那一列不再缺，补列这步已经成功，只是报错的是那一下多余的 ALTER。
// 以前这里把任何 ALTER 错误都当致命错误 → 开库直接失败 → 整个画像不可用
// （不是「少一列」，是「整个画像没有」）。
func TestEnsureUserProfileColumnsToleratesAConcurrentAdd(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "user_model.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE user_profile_dimensions (
    name TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    confidence REAL NOT NULL DEFAULT 0,
    user_confirmed INTEGER NOT NULL DEFAULT 0
);`); err != nil {
		t.Fatal(err)
	}

	calls := 0
	err = ensureUserProfileColumnsWith(db, func(db *sql.DB, column string) error {
		calls++
		// 别的进程刚把这一列加上了：列**已经在库里**，这一下 ALTER 报
		// 「重复列名」。
		if _, execErr := db.Exec("ALTER TABLE user_profile_dimensions ADD COLUMN " + column); execErr != nil {
			return execErr
		}
		return errors.New("duplicate column name: " + column)
	})
	if err != nil {
		t.Fatalf("并发补列把整个存储搞挂了：%v", err)
	}
	if calls != 6 {
		// 六列：value_set / value_times / value_cleared_times / updated_at /
		// expired_at / cleared_at（§19.109 多加了逐值墓碑那一列）。
		t.Fatalf("补列次数不对：%d", calls)
	}
	columns, err := userProfileDimensionColumns(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"value_set", "value_times", "value_cleared_times", "updated_at_unix_nano", "expired_at_unix_nano", "cleared_at_unix_nano"} {
		if !columns[want] {
			t.Fatalf("列没补上：%s", want)
		}
	}
}
