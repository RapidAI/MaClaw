package user

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ModelCallDailyLimit 是每账号每日模型调用总闸（D17）。
//
// 四处调用点共享这一份额度：布宝建议生成、listwise 排序、画像抽取、开机画像。
const ModelCallDailyLimit = 9

// ModelCallBudgetFilename 是本机离线兜底额度计数的持久化文件名。
const ModelCallBudgetFilename = "profile_model_budget.json"

// localBudgetAccount 是「这台机器没有 Hub 身份」时用的桶。
//
// 分不出账号时宁可这台机器严一点：宁可少给，也不能让某个账号超发
// （D17 是账号级总闸）。
const localBudgetAccount = "local-machine"

// ModelCallBudget 是每日模型调用总闸的计数。
//
// D17 定的是「计数存 Hub」，本机计数作为 Hub 离线时的兜底保留；挂载
// backingPath 后会原子落盘，重启进程不会清零当天离线已用额度。
//
// 总闸只降级质量、不降级可用性（§18.3）：额度用尽时调用点退回规则兜底，
// 不硬跑、不清空画像。
type ModelCallBudget struct {
	mu          sync.Mutex
	days        map[string]int
	backingPath string
}

type persistedModelCallBudget struct {
	Days map[string]int `json:"days"`
}

// NewModelCallBudget 建一个空的计数表。
func NewModelCallBudget() *ModelCallBudget {
	return &ModelCallBudget{days: map[string]int{}}
}

// DefaultModelCallBudget 是全进程共享的本机总闸。
var DefaultModelCallBudget = NewModelCallBudget()

// SetBackingFile 绑定本机离线兜底计数的持久化文件路径。
//
// 路径未变时幂等返回；首次绑定时与磁盘已有计数按 key 取较大值合并，避免
// 覆盖同进程已记录的计数；切换数据目录（旧路径 != 新路径）时切到新目录的
// 磁盘快照，避免两个数据目录互相串账。
func (b *ModelCallBudget) SetBackingFile(path string) {
	if b == nil {
		return
	}
	path = strings.TrimSpace(path)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.backingPath == path {
		return
	}
	switchedDir := b.backingPath != "" && path != "" && b.backingPath != path
	b.backingPath = path
	if b.days == nil || switchedDir {
		b.days = map[string]int{}
	}
	if path == "" {
		return
	}
	disk := readPersistedModelCallBudgetMap(path)
	for k, v := range disk {
		if v > b.days[k] {
			b.days[k] = v
		}
	}
}

// BackingFile 返回当前绑定的持久化文件路径。
func (b *ModelCallBudget) BackingFile() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.backingPath
}

// ReadPersistedModelCallBudget 直接从持久化文件读取指定自然日的本机总计数
// （供独立进程如 CLI doctor 使用）。文件不存在或损坏时返回 0。
func ReadPersistedModelCallBudget(path string, now time.Time) int {
	disk := readPersistedModelCallBudgetMap(strings.TrimSpace(path))
	if len(disk) == 0 {
		return 0
	}
	suffix := "|" + ProfileCallDay(now)
	total := 0
	for k, count := range disk {
		if strings.HasSuffix(k, suffix) && count > 0 {
			total += count
		}
	}
	return total
}

func readPersistedModelCallBudgetMap(path string) map[string]int {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var doc persistedModelCallBudget
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Days) == 0 {
		return nil
	}
	return doc.Days
}

func (b *ModelCallBudget) persistLocked() {
	if b.backingPath == "" {
		return
	}
	dir := filepath.Dir(b.backingPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	snap := make(map[string]int, len(b.days))
	for k, v := range b.days {
		if v > 0 {
			snap[k] = v
		}
	}
	raw, err := json.Marshal(persistedModelCallBudget{Days: snap})
	if err != nil {
		return
	}
	tmp := b.backingPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, b.backingPath); err != nil {
		_ = os.Remove(b.backingPath)
		_ = os.Rename(tmp, b.backingPath)
	}
}

// AllowAccount 说这次调用能不能用掉一份额度。用掉即计数。
//
// accountID 是**账号**身份（Hub 登录身份），**不是**助手身份（owner）。
// D17 的总闸是账号级的：一天 9 次，这个账号在这台机器上的所有助手身份共享
// 同一份 —— 以前这里拼的是 owner，同一台机器上 N 个助手身份就有 N 份额度，
// 「每账号每日不超过 9 次」在真实调用次数上不成立（§19.91）。
//
// Hub 那边是同一个口径：`POST /api/profile/budget` 只收「几次」，不收助手身份。
func (b *ModelCallBudget) AllowAccount(accountID string, now time.Time) bool {
	return b.AllowAccountWithLimit(accountID, now, ModelCallDailyLimit)
}

// AllowAccountWithLimit 是带自定义上限的 AllowAccount。
func (b *ModelCallBudget) AllowAccountWithLimit(accountID string, now time.Time, limit int) bool {
	if b == nil || limit <= 0 {
		return false
	}
	key := modelCallBudgetKey(accountID, now)
	todaySuffix := "|" + ProfileCallDay(now)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.days == nil {
		b.days = map[string]int{}
	}
	for k := range b.days {
		if !strings.HasSuffix(k, todaySuffix) {
			delete(b.days, k)
		}
	}
	if b.days[key] >= limit {
		return false
	}
	b.days[key]++
	b.persistLocked()
	return true
}

// UsedAccount 返回这个账号今天已经用掉几份额度。
func (b *ModelCallBudget) UsedAccount(accountID string, now time.Time) int {
	if b == nil {
		return 0
	}
	key := modelCallBudgetKey(accountID, now)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.days[key]
}

// UsedTodayTotal 返回本机今天所有账号桶加起来用了几份额度。
//
// 额度按**账号**分桶（modelCallBudgetKey 把账号拼进键），而 doctor 只有一个
// 画像诊断项 —— 只读一个账号桶的话，别的账号在这台机器上用掉的额度在诊断里
// 永远是 0：额度明明用掉了，运维看不见。
func (b *ModelCallBudget) UsedTodayTotal(now time.Time) int {
	if b == nil {
		return 0
	}
	suffix := "|" + ProfileCallDay(now)
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for key, count := range b.days {
		if strings.HasSuffix(key, suffix) {
			total += count
		}
	}
	return total
}

// Reset 清空计数并解绑持久化文件（测试与数据目录切换用）。
func (b *ModelCallBudget) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.days = map[string]int{}
	b.backingPath = ""
}

// modelCallBudgetKey 把**账号**与自然日拼成计数的键。
//
// 账号身份为空（这台机器没登 Hub）时归到机器级桶：一台机器一份额度。
func modelCallBudgetKey(accountID string, now time.Time) string {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		accountID = localBudgetAccount
	}
	return accountID + "|" + ProfileCallDay(now)
}
