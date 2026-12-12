package user

import (
	"strings"
	"sync"
	"time"
)

// ModelCallDailyLimit 是每账号每日模型调用总闸（D17）。
//
// 四处调用点共享这一份额度：布宝建议生成、listwise 排序、画像抽取、开机画像。
const ModelCallDailyLimit = 9

// localBudgetAccount 是「这台机器没有 Hub 身份」时用的桶。
//
// 分不出账号时宁可这台机器严一点：宁可少给，也不能让某个账号超发
// （D17 是账号级总闸）。
const localBudgetAccount = "local-machine"

// ModelCallBudget 是每日模型调用总闸的计数。
//
// D17 定的是「计数存 Hub」，那是阶段二的事；阶段一先有本机计数兜底，
// 免得采集端接上真 LLM 后一天烧掉几百次。跨端共享的计数在阶段二接上，
// 届时本机计数仍作为兜底保留。
//
// 总闸只降级质量、不降级可用性（§18.3）：额度用尽时调用点退回规则兜底，
// 不硬跑、不清空画像。
type ModelCallBudget struct {
	mu   sync.Mutex
	days map[string]int
}

// NewModelCallBudget 建一个空的计数表。
func NewModelCallBudget() *ModelCallBudget {
	return &ModelCallBudget{days: map[string]int{}}
}

// DefaultModelCallBudget 是全进程共享的本机总闸。
var DefaultModelCallBudget = NewModelCallBudget()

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
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.days == nil {
		b.days = map[string]int{}
	}
	if b.days[key] >= limit {
		return false
	}
	b.days[key]++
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
	suffix := "|" + now.UTC().Format("2006-01-02")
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

// Reset 清空计数（测试与数据目录切换用）。
func (b *ModelCallBudget) Reset() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.days = map[string]int{}
}

// modelCallBudgetKey 把**账号**与日期拼成计数的键。
//
// 账号身份为空（这台机器没登 Hub）时归到机器级桶：一台机器一份额度。
func modelCallBudgetKey(accountID string, now time.Time) string {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		accountID = localBudgetAccount
	}
	return accountID + "|" + now.UTC().Format("2006-01-02")
}
