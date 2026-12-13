package user

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type userModelStore struct {
	db   *sql.DB
	path string
}

func userModelDBPath(jsonPath string) string {
	ext := filepath.Ext(jsonPath)
	if strings.EqualFold(ext, ".json") {
		return strings.TrimSuffix(jsonPath, ext) + ".db"
	}
	return jsonPath + ".db"
}

// openUserModelStore opens (or creates) the SQLite store behind jsonPath.
//
// allowLegacyImport 控制要不要把旧 JSON 档案导进来：只有基座文件（桌面主档案）
// 才导 —— 各助手身份的文件绝不能继承别人的老画像（§12.1）。
func openUserModelStore(jsonPath string, allowLegacyImport bool) (*userModelStore, error) {
	dbPath := userModelDBPath(jsonPath)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create user model directory: %w", err)
	}
	db, err := sql.Open("sqlite", readWriteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("open user model database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS user_profile_dimensions (
    name TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    value_set TEXT NOT NULL DEFAULT '',
    value_times TEXT NOT NULL DEFAULT '',
    value_cleared_times TEXT NOT NULL DEFAULT '',
    confidence REAL NOT NULL DEFAULT 0,
    user_confirmed INTEGER NOT NULL DEFAULT 0,
    updated_at_unix_nano INTEGER NOT NULL DEFAULT 0,
    expired_at_unix_nano INTEGER NOT NULL DEFAULT 0,
    cleared_at_unix_nano INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS user_profile_evidence (
    dimension_name TEXT NOT NULL,
    position INTEGER NOT NULL,
    observation TEXT NOT NULL,
    timestamp_unix_nano INTEGER NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(dimension_name, position)
);
CREATE INDEX IF NOT EXISTS idx_user_profile_evidence_time ON user_profile_evidence(timestamp_unix_nano);
CREATE TABLE IF NOT EXISTS user_profile_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create user model schema: %w", err)
	}

	if err := ensureUserProfileColumns(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	store := &userModelStore{db: db, path: dbPath}
	if allowLegacyImport {
		if err := importLegacyUserProfile(db, jsonPath); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return store, nil
}

// openUserModelStoreReadOnly opens the store for reading only.
//
// 诊断命令（`maclaw-cli doctor`）要读本机画像，但它不该改用户的存储：
// 建表、补列、导旧档案全都跳过 —— 存储不在就当「没有画像」，而不是在
// 用户的 data 目录里凭空造一份出来。
func openUserModelStoreReadOnly(jsonPath string) (*userModelStore, error) {
	return openUserModelStoreReadOnlyDB(userModelDBPath(jsonPath))
}

// openUserModelStoreReadOnlyDB 直接接 **db 路径** 的只读打开。
//
// openUserModelStoreReadOnly 接的是 json 路径（自己推 db 路径）；枚举别的
// owner 的库时手上只有 db 文件名 —— 而把 ".db" 去掉再交给它会被
// filepath.Ext 当成 ".owner-xxx" 扩展名，推出一个 "<x>.owner-xxx.db" 的
// 路径，读的永远是另一份文件（一份永远是空的）。
func openUserModelStoreReadOnlyDB(dbPath string) (*userModelStore, error) {
	// **真只读连接**（§19.78）：mode=ro 让 SQLite 不拿写权限 —— 连接关闭
	// 时不会做 WAL checkpoint，主库的 mtime 一个字节都不变。
	//
	// 以前这里只是「不建表、不补列、不导旧档案」，连接本身仍是**读写**：
	// 诊断看一眼 → 连接关闭 → SQLite 把 WAL 里的东西合并进主库 → 主库的
	// mtime 变了。§19.43 步骤 7 明写「诊断只读：不改库（mtime 不变）」，
	// 真机一跑才发现那条不成立（轮六十一的 off 档验收）。
	//
	// PRAGMA query_only(1) **挡不住**这个：它拦的是写事务，checkpoint
	// 不是写事务 —— 实测它与读写连接一样会把 WAL checkpoint 掉。
	db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("open user model database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open user model database: %w", err)
	}
	return &userModelStore{db: db, path: dbPath}, nil
}

// readWriteDSN 造一个带路径转义的读写 SQLite DSN（与 readOnlyDSN 同一把尺子，
// 防止用户名或自定义 DataDir 含 # / ? / % 时参数被截断）。
func readWriteDSN(dbPath string) string {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		abs = dbPath
	}
	escaped := (&url.URL{Path: filepath.ToSlash(abs)}).EscapedPath()
	return "file:" + escaped + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
}

// readOnlyDSN 造一个真只读的 SQLite DSN。
//
// file: URI + mode=ro：SQLite 不拿写权限，连接关闭时不做 WAL
// checkpoint —— 诊断看一眼不会把用户的存储改掉（§19.43 步骤 7、
// §19.78）。
//
// 路径转义只动 path 部分（空格、#、? 这些字符会被 URL 吃掉），斜杠
// 保持原样 —— Windows 上 file:C:/Users/... SQLite 认得。
func readOnlyDSN(dbPath string) string {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		abs = dbPath
	}
	escaped := (&url.URL{Path: filepath.ToSlash(abs)}).EscapedPath()
	return "file:" + escaped + "?_pragma=busy_timeout(5000)&mode=ro"
}

// ensureOwnerMeta 记下这个存储属于谁。
//
// 任务级画像的「退休」（汇总 + 回收，§19.120）要认出「这份存储是哪个
// 身份的」—— 文件名里只有哈希（owner id 哈希过，路径拼不出来），认不出
// 主人就只能靠存储自己说。
//
// **登记缺失的老存储认不出来**：那时宁可不回收，也不误删别人的档案
// （OwnerIDOfStore 返回空）。
func ensureOwnerMeta(db *sql.DB, ownerID string) error {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil
	}
	var existing string
	err := db.QueryRow(`SELECT value FROM user_profile_meta WHERE key='owner_id'`).Scan(&existing)
	switch {
	case err == nil:
		if existing == ownerID {
			return nil
		}
		// 认到另一个主人：这份存储不该有两个主人。不覆盖，也不让它
		// 悄悄改掉 —— 返回错误，让调用方记下来。
		return fmt.Errorf("user model store owner mismatch: stored=%q want=%q", existing, ownerID)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("read user model owner: %w", err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO user_profile_meta(key, value) VALUES('owner_id', ?)`, ownerID); err != nil {
		return fmt.Errorf("record user model owner: %w", err)
	}
	return nil
}

// ensureUserProfileColumns adds the columns newer builds need to older stores.
//
// 老库只有 value / confidence / user_confirmed；多值、更新时间、过期时刻都是后加的。
func ensureUserProfileColumns(db *sql.DB) error {
	return ensureUserProfileColumnsWith(db, addUserProfileColumn)
}

// ensureUserProfileColumnsWith 补列；ALTER 那一下交给调用方。
//
// 单独拎出这一层，是为了让「补列」这一步能被换掉：并发开库的那种情形在
// 单进程里复现不了（§19.68）。
func ensureUserProfileColumnsWith(db *sql.DB, alter func(*sql.DB, string) error) error {
	existing, err := userProfileDimensionColumns(db)
	if err != nil {
		return err
	}

	additions := []struct {
		name   string
		column string
	}{
		{"value_set", "value_set TEXT NOT NULL DEFAULT ''"},
		// 取值级时刻表（§19.76）：每条取值最后一次被提到的时刻。
		{"value_times", "value_times TEXT NOT NULL DEFAULT ''"},
		// 逐值墓碑表（§19.109）：用户撤掉某一条取值时的时刻。
		{"value_cleared_times", "value_cleared_times TEXT NOT NULL DEFAULT ''"},
		{"updated_at_unix_nano", "updated_at_unix_nano INTEGER NOT NULL DEFAULT 0"},
		{"expired_at_unix_nano", "expired_at_unix_nano INTEGER NOT NULL DEFAULT 0"},
		// 删除标记：用户删过这一维的记录（§4.5 的删除也要跨端）。
		{"cleared_at_unix_nano", "cleared_at_unix_nano INTEGER NOT NULL DEFAULT 0"},
	}
	for _, addition := range additions {
		if existing[addition.name] {
			continue
		}
		if err := alter(db, addition.column); err != nil {
			// 可能是**别人**刚把这一列加上了（并发开库）：列在不在，再看一眼。
			// 在的话补列这步其实已经成功，报错的是那一下多余的 ALTER。
			if now, readErr := userProfileDimensionColumns(db); readErr == nil && now[addition.name] {
				continue
			}
			return fmt.Errorf("add user model column %s: %w", addition.name, err)
		}
	}
	return nil
}

// addUserProfileColumn 补一列（column 是**完整的列定义**，含列名）。
func addUserProfileColumn(db *sql.DB, column string) error {
	_, err := db.Exec("ALTER TABLE user_profile_dimensions ADD COLUMN " + column)
	return err
}

// userProfileDimensionColumns 读维度表实际有哪些列。
//
// 老库（首版）只有 value / confidence / user_confirmed —— 后面几列是后加的。
// 只读诊断**不补列**（诊断不改库，§19.61），所以读的时候得按库里**实际
// 有什么**来，不能照着新表结构写死。
func userProfileDimensionColumns(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(user_profile_dimensions)`)
	if err != nil {
		return nil, fmt.Errorf("read user model columns: %w", err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull int
		var defaultValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan user model columns: %w", err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("read user model columns: %w", err)
	}
	_ = rows.Close()
	return existing, nil
}

func importLegacyUserProfile(db *sql.DB, jsonPath string) error {
	var imported int
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_profile_meta WHERE key='legacy_json_imported'`).Scan(&imported); err != nil {
		return fmt.Errorf("read user model import marker: %w", err)
	}
	if imported > 0 {
		return nil
	}
	profile := Profile{}
	data, err := os.ReadFile(jsonPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read user model file: %w", err)
	}
	if err == nil && len(data) > 0 {
		_ = json.Unmarshal(data, &profile)
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin user model import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeUserProfile(tx, profile); err != nil {
		return fmt.Errorf("import user model: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO user_profile_meta(key, value) VALUES('legacy_json_imported', '1')`); err != nil {
		return fmt.Errorf("mark user model import: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user model import: %w", err)
	}
	return nil
}

func loadUserProfile(db *sql.DB) (Profile, error) {
	profile := Profile{}
	columns, err := userProfileDimensionColumns(db)
	if err != nil {
		return profile, err
	}
	// **按库里实际有的列取**：老库只有四列（value / confidence /
	// user_confirmed），后加的几列在那份库里根本不存在。照着新表结构写死
	// 的话，老库上读画像会在 prepare 阶段就报 no such column —— 而诊断面
	// 把那个错误当成「没有画像」，一份明明在的画像被报成没有（§19.68）。
	selected := []string{"name", "value", "confidence", "user_confirmed"}
	for _, optional := range []string{"value_set", "value_times", "value_cleared_times", "updated_at_unix_nano", "expired_at_unix_nano", "cleared_at_unix_nano"} {
		if columns[optional] {
			selected = append(selected, optional)
		}
	}
	rows, err := db.Query(`SELECT ` + strings.Join(selected, ", ") + ` FROM user_profile_dimensions`)
	if err != nil {
		return profile, fmt.Errorf("load user dimensions: %w", err)
	}
	for rows.Next() {
		var name string
		var dimension Dimension
		var confirmed int
		var valueSet string
		var valueTimes string
		var valueClearedTimes string
		var updatedAt int64
		var expiredAt int64
		var clearedAt int64
		// 缺哪列就少扫哪个 —— 缺的那列保持零值（老库里本来就没有）。
		targets := []any{&name, &dimension.Value, &dimension.Confidence, &confirmed}
		for _, optional := range selected[4:] {
			switch optional {
			case "value_set":
				targets = append(targets, &valueSet)
			case "value_times":
				targets = append(targets, &valueTimes)
			case "value_cleared_times":
				targets = append(targets, &valueClearedTimes)
			case "updated_at_unix_nano":
				targets = append(targets, &updatedAt)
			case "expired_at_unix_nano":
				targets = append(targets, &expiredAt)
			case "cleared_at_unix_nano":
				targets = append(targets, &clearedAt)
			}
		}
		if err := rows.Scan(targets...); err != nil {
			_ = rows.Close()
			return profile, fmt.Errorf("scan user dimension: %w", err)
		}
		dimension.UserConfirmed = confirmed != 0
		dimension.Values = decodeDimensionValues(valueSet)
		dimension.ValueUpdatedAt = decodeValueUpdatedAt(valueTimes)
		dimension.ValueClearedAt = decodeValueUpdatedAt(valueClearedTimes)
		if updatedAt != 0 {
			dimension.UpdatedAt = time.Unix(0, updatedAt)
		}
		if expiredAt != 0 {
			deadline := time.Unix(0, expiredAt)
			dimension.ExpiredAt = &deadline
		}
		if clearedAt != 0 {
			cleared := time.Unix(0, clearedAt)
			dimension.ClearedAt = &cleared
		}
		if target := profileDimension(&profile, name); target != nil {
			*target = dimension
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return profile, fmt.Errorf("read user dimensions: %w", err)
	}
	_ = rows.Close()
	evidenceRows, err := db.Query(`SELECT dimension_name, observation, timestamp_unix_nano, source
		FROM user_profile_evidence ORDER BY dimension_name, position`)
	if err != nil {
		return profile, fmt.Errorf("load user evidence: %w", err)
	}
	defer evidenceRows.Close()
	for evidenceRows.Next() {
		var name, source string
		var evidence Evidence
		var timestamp int64
		if err := evidenceRows.Scan(&name, &evidence.Observation, &timestamp, &source); err != nil {
			return profile, fmt.Errorf("scan user evidence: %w", err)
		}
		if timestamp != 0 {
			evidence.Timestamp = time.Unix(0, timestamp)
		}
		evidence.Source = source
		if dimension := profileDimension(&profile, name); dimension != nil {
			dimension.Evidence = append(dimension.Evidence, evidence)
		}
	}
	if err := evidenceRows.Err(); err != nil {
		return profile, fmt.Errorf("read user evidence: %w", err)
	}
	return profile, nil
}

func saveUserProfile(db *sql.DB, profile Profile) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin user model save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeUserProfile(tx, profile); err != nil {
		return fmt.Errorf("write user model: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user model save: %w", err)
	}
	return nil
}

func writeUserProfile(tx *sql.Tx, profile Profile) error {
	if _, err := tx.Exec(`DELETE FROM user_profile_evidence`); err != nil {
		return err
	}
	for _, name := range DimensionNames {
		dimension := profileDimension(&profile, name)
		if dimension == nil {
			continue
		}
		confirmed := 0
		if dimension.UserConfirmed {
			confirmed = 1
		}
		var updatedAt int64
		if !dimension.UpdatedAt.IsZero() {
			updatedAt = dimension.UpdatedAt.UnixNano()
		}
		var expiredAt int64
		if dimension.ExpiredAt != nil {
			expiredAt = dimension.ExpiredAt.UnixNano()
		}
		var clearedAt int64
		if dimension.ClearedAt != nil {
			clearedAt = dimension.ClearedAt.UnixNano()
		}
		if _, err := tx.Exec(`INSERT INTO user_profile_dimensions(name, value, value_set, value_times, value_cleared_times, confidence, user_confirmed, updated_at_unix_nano, expired_at_unix_nano, cleared_at_unix_nano)
				VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value,
				value_set=excluded.value_set, value_times=excluded.value_times, value_cleared_times=excluded.value_cleared_times, confidence=excluded.confidence, user_confirmed=excluded.user_confirmed,
			updated_at_unix_nano=excluded.updated_at_unix_nano, expired_at_unix_nano=excluded.expired_at_unix_nano,
			cleared_at_unix_nano=excluded.cleared_at_unix_nano`,
			name, dimension.Value, encodeDimensionValues(dimension.Values), encodeValueUpdatedAt(dimension.ValueUpdatedAt),
			// 逐值墓碑表与取值级时刻表是同一种形状（键 → 时刻），共用这一对编解码（§19.109）。
			encodeValueUpdatedAt(dimension.ValueClearedAt), dimension.Confidence, confirmed, updatedAt, expiredAt, clearedAt); err != nil {
			return err
		}
		for position, evidence := range dimension.Evidence {
			var timestamp int64
			if !evidence.Timestamp.IsZero() {
				timestamp = evidence.Timestamp.UnixNano()
			}
			if _, err := tx.Exec(`INSERT INTO user_profile_evidence(
				dimension_name, position, observation, timestamp_unix_nano, source) VALUES(?,?,?,?,?)`,
				name, position, evidence.Observation, timestamp, evidence.Source); err != nil {
				return err
			}
		}
	}
	return nil
}

// profileDimension returns the profile field backing one storage dimension.
func profileDimension(profile *Profile, name string) *Dimension {
	if profile == nil {
		return nil
	}
	switch CanonicalDimensionName(name) {
	case DimensionCommunicationStyle:
		return &profile.CommunicationStyle
	case DimensionWorkPatterns:
		return &profile.WorkPatterns
	case DimensionDeliveryPreferences:
		return &profile.DeliveryPreferences
	case DimensionDomainExpertise:
		return &profile.DomainExpertise
	case DimensionTechnicalLevel:
		return &profile.TechnicalLevel
	case DimensionPreferredLanguages:
		return &profile.PreferredLanguages
	case DimensionToolPreferences:
		return &profile.ToolPreferences
	case DimensionCurrentGoals:
		return &profile.CurrentGoals
	case DimensionTaboos:
		return &profile.Taboos
	case DimensionCollaborationRhythm:
		return &profile.CollaborationRhythm
	default:
		return nil
	}
}

// encodeDimensionValues serializes the multi-value set for storage.
func encodeDimensionValues(values []string) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// encodeValueUpdatedAt 把取值级时刻表落成一份紧凑的 JSON（UnixNano）。
//
// 键是取值本身 —— 一张表就能说清「每条取值最后一次被提到是什么时候」。
func encodeValueUpdatedAt(times map[string]time.Time) string {
	if len(times) == 0 {
		return ""
	}
	encoded := make(map[string]int64, len(times))
	for value, at := range times {
		if at.IsZero() {
			continue
		}
		encoded[value] = at.UnixNano()
	}
	if len(encoded) == 0 {
		return ""
	}
	raw, err := json.Marshal(encoded)
	if err != nil {
		return ""
	}
	return string(raw)
}

// decodeValueUpdatedAt 读回取值级时刻表。
//
// 老库里没有这一列（读出来是空串）→ 返回 nil → 那一维按**维度级**
// 时效走，与升级前完全一致（§19.76）。
func decodeValueUpdatedAt(raw string) map[string]time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var encoded map[string]int64
	if err := json.Unmarshal([]byte(raw), &encoded); err != nil {
		return nil
	}
	out := make(map[string]time.Time, len(encoded))
	for value, nanos := range encoded {
		if nanos == 0 {
			continue
		}
		out[value] = time.Unix(0, nanos)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// decodeDimensionValues reads the multi-value set back.
func decodeDimensionValues(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}
