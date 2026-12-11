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

import (
	"errors"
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
var profileModelCallGate = func(a *App, ownerID string) bool {
	return a.profileModelCallAllowed(ownerID)
}

// profileModelCallAllowed 领一次额度：先问 Hub（跨端共享一份），Hub 不通时
// 退回本机计数。
//
// Hub 是权威：它回了「没额度」，本机就不再自己放行（客户端没有第二道防线）。
func (a *App) profileModelCallAllowed(ownerID string) bool {
	if a != nil {
		if granted, reachedHub := a.ClaimProfileModelCall(ownerID); reachedHub {
			return granted
		}
	}
	return user.DefaultModelCallBudget.Allow(ownerID, time.Now())
}
