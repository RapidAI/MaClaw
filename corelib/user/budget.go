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

// Allow 说这次调用能不能用掉一份额度。用掉即计数。
func (b *ModelCallBudget) Allow(ownerID string, now time.Time) bool {
	return b.AllowWithLimit(ownerID, now, ModelCallDailyLimit)
}

// AllowWithLimit 是带自定义上限的 Allow。
func (b *ModelCallBudget) AllowWithLimit(ownerID string, now time.Time, limit int) bool {
	if b == nil || limit <= 0 {
		return false
	}
	key := modelCallBudgetKey(ownerID, now)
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

// Used 返回今天已经用掉几份额度。
func (b *ModelCallBudget) Used(ownerID string, now time.Time) int {
	if b == nil {
		return 0
	}
	key := modelCallBudgetKey(ownerID, now)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.days[key]
}

// UsedTodayTotal 返回本机今天所有 owner 桶加起来用了几份额度。
//
// 额度按 owner 分桶（modelCallBudgetKey 把 owner 拼进键），而 doctor
// 只有一个画像诊断项 —— 只读桌面桶的话，别的 owner（非桌面助手身份）
// 在本机用掉的额度在诊断里永远是 0：额度明明用掉了，运维看不见。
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

// modelCallBudgetKey 把 owner 与日期拼成计数的键。
func modelCallBudgetKey(ownerID string, now time.Time) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		ownerID = DesktopOwnerID
	}
	return ownerID + "|" + now.UTC().Format("2006-01-02")
}
