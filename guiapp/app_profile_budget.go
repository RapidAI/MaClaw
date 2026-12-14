package guiapp

// 画像侧模型调用的每日额度闸（§15.2 / D17）。
//
// 总闸是**账号级**的：一天最多 9 次，四处调用点共享 —— 建议生成、证据抽取、
// listwise 排序、人层重算。计数优先问 Hub（两台机器共享一份），Hub 不通时
// 退回本机计数。
//
// 以前这份额度只被证据抽取那一处领走：建议生成（`bubao-profile`）与 listwise
// 排序（`bubao-profile-rerank`）直接打模型，不问额度。总闸看着在跑，实际拦不
// 住 ——「每账号每日不超过 9 次」在真实调用次数上不成立（§15.2 的表把这两处
// 明确列在四条调用点里）。
//
// **额度按账号算，不按助手身份算**：Hub 那边 `POST /api/profile/budget` 只收
// 「几次」，不收助手身份 —— 账号才是额度的归属。本机兜底原来按 owner 分桶，
// 同一台机器上 N 个助手身份就有 N 份额度（§19.91）。

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// errProfileModelBudget 说这次模型调用是被每日额度挡下来的。
//
// 不是故障：调用方退回规则兜底，建议照常出（§11.6 / §18.3「总闸只降级质量、
// 不降级可用性」）。
var errProfileModelBudget = errors.New("profile model call budget exhausted")

// profileModelCallGate 是画像侧模型调用点共用的额度闸。
//
// 做成包级变量是为了能钉住「调用点真的领了额度」—— 额度一断，模型调用照旧
// 发生，总闸就等于没有。
//
// ownerID 是发起这次调用的**助手身份**。额度**不看**它（D17 是账号级总闸）：
// 留着它是为了让「身份 ≠ 额度归属」在一处看得见，也为了将来真要按身份分额度
// 时有个明确的接入点。
var profileModelCallGate = func(a *App, ownerID string) bool {
	return a.profileModelCallAllowed(ownerID)
}

// profileClaimModelCallFn 是「问 Hub 领一次额度」那条接缝。
//
// 做成包级变量是为了能钉住「额度总数是怎么算的」：那条算式要同时看 Hub
// 那份与本机兜底那份，而 Hub 那份只能从一次真的往返里拿到。替身只覆盖走这条
// 接缝的调用点（闸门是唯一一处）；Hub 那条路本身另有钉子
// （TestProfileClaimModelCallAsksTheHubForOneCall）。
var profileClaimModelCallFn = func(a *App) (granted bool, reachedHub bool) {
	return a.ClaimProfileModelCall(ProfileSyncRequest{})
}

func (a *App) ensureProfileBudgetPersistence() {
	if a == nil {
		return
	}
	dataDir := strings.TrimSpace(a.GetDataDir())
	if dataDir == "" {
		return
	}
	user.DefaultModelCallBudget.SetBackingFile(filepath.Join(dataDir, user.ModelCallBudgetFilename))
}

// profileModelCallAllowed 领一次额度：先问 Hub（跨端共享一份），Hub 不通时
// 退回本机计数（已绑定数据目录持久化，重启不丢失当天离线计数）。
//
// Hub 是权威：它回了「没额度」，本机就不再自己放行（客户端没有第二道防线）。
func (a *App) profileModelCallAllowed(ownerID string) bool {
	if a == nil {
		return user.DefaultModelCallBudget.AllowAccount("", time.Now())
	}
	a.ensureProfileBudgetPersistence()
	account := a.profileBudgetAccountID()
	now := time.Now()
	// 本机兜底那份：Hub 不通时用的那些调用（Hub 答了就不走本机这份）。
	localUsed := user.DefaultModelCallBudget.UsedAccount(account, now)
	// 总数 = Hub 那份（账号级，跨端共享）+ 本机兜底那份。
	//
	// 两次计数**不重叠**：Hub 答了的调用由 Hub 记，Hub 没答的才走本机那份。
	// 所以今天真实用掉的次数是**加起来** —— 只看一份的话，Hub 一连通，本机
	// 离线时用掉的那几次就被抹掉了，「每账号每日 9 次」在跨过断线时会被绕过
	// （§19.91）。
	//
	// 先按**已经知道的**那份判，别等问完 Hub 才发现超了：问一次就是记一次
	//（Hub 那份计数只增不减），额度会被白白吃掉一份，而那次调用根本不会发生。
	if user.CurrentSyncState().ModelCallsTodayCount(now)+localUsed >= user.ModelCallDailyLimit {
		return false
	}
	if granted, reachedHub := profileClaimModelCallFn(a); reachedHub {
		if !granted {
			return false
		}
		// Hub 报回来的 used **已经含这一次调用**：加上本机兜底那份才是这个
		// 账号今天真实用掉的次数。超了就不打模型 —— 这一次已经被 Hub 记掉了
		//（宁可今天少给一点，也不要让账号超发）。
		if user.CurrentSyncState().ModelCallsTodayCount(now)+localUsed > user.ModelCallDailyLimit {
			return false
		}
		return true
	}
	// Hub 不通：走本机兜底那份（按账号分桶，一台机器一份）。
	return user.DefaultModelCallBudget.AllowAccount(account, now)
}

// profileBudgetAccountID 是本机画像额度的**账号**身份。
//
// 取本机配置里的 Hub 身份（租户 + email）—— 那正是 Hub 那边计数器的键
// （`profileAccountKey`：租户 + 清洗后的小写 email）。没有登录 Hub 时退回
// 机器级桶：这时分不出账号，宁可这台机器严一点，也不能让某个账号超发
// （D17 是账号级总闸）。
//
// **这里不能放助手身份**：owner 是「哪个助手」，账号是「谁在用」—— 额度的
// 归属是后者（§19.91）。
func (a *App) profileBudgetAccountID() string {
	if a == nil {
		return ""
	}
	cfg, _ := a.LoadConfig()
	return profileBudgetAccountKey(cfg.RemoteTenantID, cfg.RemoteEmail)
}

// profileBudgetAccountKey 把 Hub 身份拼成本机兜底那份的桶键。
//
// 清洗口径与 Hub 那边一致（租户 + 小写 email）：同一个账号在两台机器上落到
// 同一个桶里 —— 额度是账号级的（D17），不是助手身份级的。
//
// 两样都没有 → 空串 → 机器级桶（这台机器没登 Hub）。
func profileBudgetAccountKey(tenant string, email string) string {
	tenant = strings.ToLower(strings.TrimSpace(tenant))
	email = strings.ToLower(strings.TrimSpace(email))
	switch {
	case tenant != "" && email != "":
		return "tenant:" + tenant + "|email:" + email
	case email != "":
		return "email:" + email
	case tenant != "":
		return "tenant:" + tenant
	}
	return ""
}
