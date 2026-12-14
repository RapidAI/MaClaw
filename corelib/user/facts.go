package user

// 画像的实况：哪些维度有值、其中几个过期 —— 诊断面要的就是这几样。
//
// 以前这两个数各写一份（guiapp 的 syncProfileState 一处、doctor 要用的地方
// 又得自己算一遍），两处迟早漂：doctor 报的是 3 个维度、诊断面板显示 4 个，
// 运维对着两个数猜哪里出了问题。

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProfileFacts 是一份画像的实况。
type ProfileFacts struct {
	// Dimensions 是有值的维度条数。
	Dimensions int
	// Expired 是其中已过期的条数。
	//
	// 过期维度**也算有值**：它的值还留在库里，只是过期了（§15.3）——
	// 诊断面要看出「这条过期了」，不是「这条没了」。
	Expired int
	// DimensionNames 是有值的那些维度的规范名（顺序即维度表顺序）。
	DimensionNames []string
}

// ProfileFactsOf 算一份画像的实况。
func ProfileFactsOf(profile Profile) ProfileFacts {
	facts := ProfileFacts{}
	now := time.Now()
	for _, name := range DimensionNames {
		dim, ok := ProfileDimension(profile, name)
		if !ok {
			continue
		}
		if strings.TrimSpace(dim.DisplayValue()) == "" {
			continue
		}
		facts.Dimensions++
		facts.DimensionNames = append(facts.DimensionNames, name)
		if dim.IsExpired(now, DimensionTTL(name)) {
			facts.Expired++
		}
	}
	return facts
}

// LocalProfileFacts 打开本机存储，算出这个 owner 的画像实况。
//
// **只读**：存储不在就报「没有」，绝不因为诊断跑一趟就在用户的 data 目录
// 里凭空造一份画像出来（旧档案的导入也不做 —— 那是 GUI 启动时的事）。
//
// 读的是**落盘那份**：另一个进程（`maclaw-cli doctor`）没有运行期状态，
// 只有磁盘上这份是真的 —— 而 §19.43 步骤 1 指定的核对面就是那条命令。
//
// **三态，不是两态**（§19.69）：
//
//   - 存储不在 → (facts, false, nil)：确实没有画像；
//   - 存储在但**读不动**（库损坏 / 被独占锁 / 目录读不了）→ (facts, false, err)；
//   - 读到了 → (facts, true, nil)。
//
// 「读不动」以前也报成「没有画像」：运维看到「画像存在=否」会去找「为什么
// 没采到」，而真相是「存储坏了，要修存储」—— 方向完全相反（§18.2 的反馈
// 回路）。
func LocalProfileFacts(filePath string, ownerID string) (ProfileFacts, bool, error) {
	storePath := localStorePath(filePath, ownerID)
	if _, err := os.Stat(userModelDBPath(storePath)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProfileFacts{}, false, nil
		}
		// 目录都读不了：这是「读不动」，不是「没有画像」。
		return ProfileFacts{}, false, fmt.Errorf("stat user model store: %w", err)
	}
	store, err := openUserModelStoreReadOnly(storePath)
	if err != nil {
		return ProfileFacts{}, false, err
	}
	defer store.db.Close()
	profile, err := loadUserProfile(store.db)
	if err != nil {
		return ProfileFacts{}, false, err
	}
	return ProfileFactsOf(profile), true, nil
}

// OwnerProfileFacts 是某个助手身份的本机画像实况。
type OwnerProfileFacts struct {
	// StoreName 是存储文件名（不含目录）：owner id 里有本机路径，
	// 诊断面不报路径，只报文件名（§4.6：人层不含本机路径）。
	StoreName string
	// Dimensions 是这个身份有值的维度条数。
	Dimensions int
	// Expired 是其中已过期的条数。
	Expired int
	// DimensionNames 是有值的那些维度的规范名。
	DimensionNames []string
	// ReadError 是这一份读不动的原因（空 = 读到了）。
	//
	// **「读不动」不是「没有」**（§19.69）：库坏了 / 被独占锁 / 目录读不了，
	// 报成「0 维度」就等于说「这个身份没有画像」—— 方向完全相反。
	ReadError string
}

// LocalOwnerProfiles 列出本机**除桌面主档案之外**还有哪些助手身份的画像。
//
// 核对面以前只报桌面那一份（§19.113）：这台机器上有 5 份画像，核对面只说
// 「dimensions=4」—— 另外 4 份（任务级身份就是其中一类）没人看得见。
// 看得见才谈得上核对（§17.1 的核对是按条对值的）。
//
// **只读**：每个库都是只读打开的 —— 诊断不改用户的存储（§19.61）。
func LocalOwnerProfiles(filePath string) ([]OwnerProfileFacts, error) {
	storePath := userModelDBPath(filePath)
	dir := filepath.Dir(storePath)
	base := strings.TrimSuffix(filepath.Base(storePath), filepath.Ext(storePath))
	matches, err := filepath.Glob(filepath.Join(dir, base+".owner-*.db"))
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)
	out := make([]OwnerProfileFacts, 0, len(matches))
	for _, path := range matches {
		store, err := openUserModelStoreReadOnlyDB(path)
		if err != nil {
			// 读不动的那一份照样列出来（只是没内容）—— 报成「没有」是撒谎
			// （§19.69 的那条规矩）。
			out = append(out, OwnerProfileFacts{StoreName: filepath.Base(path), ReadError: err.Error()})
			continue
		}
		profile, err := loadUserProfile(store.db)
		_ = store.db.Close()
		if err != nil {
			out = append(out, OwnerProfileFacts{StoreName: filepath.Base(path), ReadError: err.Error()})
			continue
		}
		facts := ProfileFactsOf(profile)
		out = append(out, OwnerProfileFacts{
			StoreName:      filepath.Base(path),
			Dimensions:     facts.Dimensions,
			Expired:        facts.Expired,
			DimensionNames: facts.DimensionNames,
		})
	}
	return out, nil
}

// localStorePath 是某个 owner 的存储文件路径。
//
// 与 `NewModelForOwner` 同一把尺子 —— 两处算出来的路径不一样的话，
// doctor 读的就是另一份文件（一份永远是空的）。
func localStorePath(filePath string, ownerID string) string {
	ownerID = NormalizeOwnerID(ownerID)
	if ownerID == DesktopOwnerID {
		return filePath
	}
	return ownerModelPathForOwner(filePath, ownerID)
}
