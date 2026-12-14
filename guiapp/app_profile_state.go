package guiapp

// 画像的本机实况 → 诊断状态（§18.2）。

import (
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
//
// **诊断是读，不是写**：这条路的实况只该读出来。以前它走
// `userModelForOwner` —— 那会把画像存储按读写打开：存储不在就建一份出来
// （建表、补列、导旧档案）。于是 off 模式下（§18.1：画像一个字都不写）
// 打开一次 System Doctor，就在用户的 data 目录里凭空造出 `user_model.db`。
// 命令行那侧的 doctor 早就是只读的（`corelib/user/facts.go` 的
// `LocalProfileFacts`：「存储不在就当『没有画像』，而不是在用户的 data 目录里
// 凭空造一份出来」）—— 两边诊断同一份东西，规矩却不一样。
func (a *App) syncProfileState(ownerID string) {
	if a == nil {
		return
	}
	isDesktop := user.NormalizeOwnerID(ownerID) == user.DesktopOwnerID
	facts, ok, readErr := a.profileFactsForState(ownerID)
	if !ok {
		user.UpdateSyncState(func(state *user.SyncState) {
			state.RuntimeObserved = true
			if isDesktop {
				state.ProfileReadError = ""
				if readErr != nil {
					state.ProfileReadError = readErr.Error()
				}
			}
			if readErr == nil {
				if isDesktop {
					state.Dimensions = 0
					state.Expired = 0
					state.DimensionNames = nil
				}
				// 本机没有这个 owner 的画像 → 本机那半复位。以前那一个全局位只会
				// 越置越真：删掉的画像在诊断里还「存在」（§19.93）。
				state.SetProfileLocal(ownerID, false)
			}
		})
		return
	}
	user.UpdateSyncState(func(state *user.SyncState) {
		if isDesktop {
			state.Dimensions = facts.Dimensions
			state.Expired = facts.Expired
			state.DimensionNames = facts.DimensionNames
			// 读到了：把上一轮的「读不动」清掉，别留着一个过期的错。
			state.ProfileReadError = ""
		}
		// 本机那半：**按 owner 记**（画像按 owner 隔离，§12.1）。以前是一个
		// 全局位：项目里那个身份本机有画像，桌面主助手那份明明是空的也被说成
		// 「画像存在」（§19.93）。
		state.SetProfileLocal(ownerID, facts.Dimensions > 0)
		// 这个进程确实看见了运行期状态 —— doctor 据此区分「没有」与
		// 「本进程没看见」（§19.43 步骤 1 的核对面是另一个进程）。
		state.RuntimeObserved = true
	})
}

// profileFactsForState 算这个 owner 的画像实况，**绝不新建存储**。
//
// 内存里已经有一份就用它（那是新鲜的：刚纠正过、还没落盘的那一维，诊断要
// 看得见）；没有就读磁盘上那份 —— **只读**（存储不在就当「没有画像」，
// 读不动就报出原因，§19.69）。
func (a *App) profileFactsForState(ownerID string) (user.ProfileFacts, bool, error) {
	if model := a.loadedUserModelForOwner(ownerID); model != nil {
		return user.ProfileFactsOf(model.GetProfile()), true, nil
	}
	return user.LocalProfileFacts(a.userModelPath(), ownerID)
}

// loadedUserModelForOwner 返回内存里已经加载好的画像模型，**不开存储**。
//
// 与 `userModelForOwner` 的差别就是这一句：那边会顺手把存储打开（存储不在
// 就建一份出来），这边只是看一眼内存里有没有。
func (a *App) loadedUserModelForOwner(ownerID string) *user.Model {
	if a == nil {
		return nil
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	if model, ok := a.userModels[ownerID]; ok && model != nil {
		return model
	}
	return nil
}
