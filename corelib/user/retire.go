package user

// 任务级画像的「退休」：结论汇总进主档案 + 本体回收。
//
// 两条是配对的，缺一条就出问题：
//
//   - **只汇总不回收**：任务级画像一份份躺在数据目录里，越攒越多 ——
//     画像库是「被打开就创建」的副产物（§19.114），而画像侧零回收；
//   - **只回收不汇总**：任务里学到的经验随文件一起没了 —— 任务级身份的
//     结论**回不到主档案**，助手跨任务用不上这条经验（§19.113）。
//
// 合并用 §4.5 那把尺子（与跨端合并同一套）：用户亲口说的胜出、多值维度
// 取并集、互斥取值取新的并降置信度、删过的那条跟着走。
//
// **口径差**：§12.1 写的是「A 的偏好不能进 B 的档案」。汇总的是**同一个人的
// 另一个身份**（任务级身份 = owner id 是任务的工作目录），不是别人的档案 ——
// 「不跨人」那条没有被动。这条口径差记在台账 §19.120。

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// OwnerStorePath 返回某个助手身份的存储路径（json 路径）。
//
// 桌面主助手拿到基座文件，其余身份各一份（§12.1）。
func OwnerStorePath(filePath string, ownerID string) string {
	return localStorePath(filePath, ownerID)
}

// OwnerStorePaths 列出本机除桌面主档案之外的助手身份存储（json 路径）。
//
// 枚举的是**文件名**（owner id 哈希过，路径拼不出来），所以这里返回的
// 是路径而不是 owner id —— 要知道某个存储属于谁，得问存储自己
// （OwnerIDOfStore）。
func OwnerStorePaths(filePath string) ([]string, error) {
	storePath := userModelDBPath(filePath)
	dir := filepath.Dir(storePath)
	base := strings.TrimSuffix(filepath.Base(storePath), filepath.Ext(storePath))
	matches, err := filepath.Glob(filepath.Join(dir, base+".owner-*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	pattern := ownerStoreNamePattern(base)
	for _, match := range matches {
		name := filepath.Base(match)
		// **只认存储文件**：批量队列文件（`….owner-<hash>.json.batch-queue.json`）
		// 也会被 `user_model.owner-*` 这个通配符捞进来 —— 它不是存储，
		// 当成存储去删就是「把用户说过的话弄丢」（§18.3）。
		if !pattern.MatchString(name) {
			continue
		}
		// 同一个存储有两个文件（.json 与 .db）—— 只留一份 json 路径。
		trimmed := strings.TrimSuffix(strings.TrimSuffix(name, ".db"), ".json")
		jsonPath := filepath.Join(dir, trimmed+".json")
		if seen[jsonPath] {
			continue
		}
		seen[jsonPath] = true
		out = append(out, jsonPath)
	}
	return out, nil
}

// ownerStoreNamePattern 说哪些文件名算「助手身份的存储」。
//
// 形状是硬约定：`<基座>.owner-<owner id 哈希的 16 位十六进制>.json|.db`
// （sha256 前 8 字节 = 16 个十六进制字符）。
// **不能只靠通配符** —— `user_model.owner-*` 会把批量队列文件
// （`user_model.owner-<hash>.json.batch-queue.json`）一起捞进来。
func ownerStoreNamePattern(base string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(base) + `\.owner-[0-9a-f]{16}\.(json|db)$`)
}

// OwnerIDOfStore 读一个存储里记着的 owner id。
//
// 文件名里只有哈希，认不出主人 —— 存储自己说（写入时登记的，§19.120）。
// 登记缺失（老存储）时返回空字符串：**认不出来就不动**，宁可留着也不误删。
func OwnerIDOfStore(storePath string) (string, error) {
	dbPath := userModelDBPath(storePath)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat user model store: %w", err)
	}
	db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
	if err != nil {
		return "", fmt.Errorf("open user model database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var ownerID string
	err = db.QueryRow(`SELECT value FROM user_profile_meta WHERE key='owner_id'`).Scan(&ownerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// 老存储没登记过主人。
			return "", nil
		}
		return "", fmt.Errorf("read user model owner: %w", err)
	}
	return ownerID, nil
}

// LoadProfileForOwner 只读地读某个身份的画像。
//
// 存储不在 → (空画像, false, nil)；读不动 → (空画像, false, err)。
// **不建库**：读一份画像不该在数据目录里凭空造一份出来（§19.61）。
func LoadProfileForOwner(filePath string, ownerID string) (Profile, bool, error) {
	storePath := localStorePath(filePath, ownerID)
	if _, err := os.Stat(userModelDBPath(storePath)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Profile{}, false, nil
		}
		return Profile{}, false, fmt.Errorf("stat user model store: %w", err)
	}
	store, err := openUserModelStoreReadOnly(storePath)
	if err != nil {
		return Profile{}, false, err
	}
	defer store.db.Close()
	profile, err := loadUserProfile(store.db)
	if err != nil {
		return Profile{}, false, err
	}
	return profile, true, nil
}

// MergeProfileInto 把另一份画像的维度并进这一份（§4.5 的合并口径）。
//
// 返回并进去几条维度。空的那条跳过 —— 它带不来任何结论，只会搅乱
// 「这边本来有没有结论」这件事。
func (m *Model) MergeProfileInto(incoming Profile) (int, error) {
	if m == nil {
		return 0, fmt.Errorf("merge profile: no model")
	}
	merged := 0
	for _, name := range DimensionNames {
		dim := profileDimension(&incoming, name)
		if dim == nil || (strings.TrimSpace(dim.DisplayValue()) == "" && len(dim.ValueClearedAt) == 0 && dim.ClearedAt == nil) {
			continue
		}
		if err := m.MergeDimension(name, *dim); err != nil {
			return merged, fmt.Errorf("merge dimension %s: %w", name, err)
		}
		merged++
	}
	return merged, nil
}

// DeleteOwnerStore 删掉一个助手身份的存储（含 WAL/SHM 残留）。
//
// 只删**这一个身份**的文件：桌面主档案的基座文件不在其中。
func DeleteOwnerStore(storePath string) error {
	if strings.TrimSpace(storePath) == "" {
		return fmt.Errorf("delete owner store: empty path")
	}
	dbPath := userModelDBPath(storePath)
	var firstErr error
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", storePath} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
