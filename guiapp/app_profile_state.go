package guiapp

// 画像的本机实况 → 诊断状态（§18.2）。

import (
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// syncProfileState 把本机画像的实况写进诊断状态。
//
// **维度数、过期数、画像是否存在这三个字段以前没人写** —— doctor 里永远是
// 0 / false：「画像是看不见的子系统」（§18.2），owner 隔离、跨端合并、每日
// 总闸三处出问题时，运维看不见任何东西。欢迎页层 2（「画像在 Hub 上却读不到
// 时用本机项目」）也因为 `ProfileExists` 永远是 false 而**从来没跑过**。
//
// 「画像存在」是**或**的关系：Hub 上有（拉回来过）或本机有，都算数。
func (a *App) syncProfileState(ownerID string) {
	if a == nil {
		return
	}
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return
	}
	profile := model.GetProfile()
	now := time.Now()
	dimensions, expired := 0, 0
	for _, name := range user.DimensionNames {
		dim, ok := user.ProfileDimension(profile, name)
		if !ok {
			continue
		}
		// 过期维度值还留着（§15.3），所以它既算「有值」，也算「过期」。
		if dim.DisplayValue() == "" {
			continue
		}
		dimensions++
		if dim.IsExpired(now, user.DimensionTTL(name)) {
			expired++
		}
	}
	user.UpdateSyncState(func(state *user.SyncState) {
		state.Dimensions = dimensions
		state.Expired = expired
		state.ProfileExists = state.ProfileExists || dimensions > 0
	})
}
