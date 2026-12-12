package user

// 画像的只读快照：给人看的「机器现在怎么理解我」。

import (
	"errors"
	"fmt"
	"os"
)

// LocalProfileSnapshot 打开本机存储，**只读**，返回这个 owner 的完整画像。
//
// 与 LocalProfileFacts 同一把尺子（§19.61：诊断、预览、导出必须用只读那把
// 尺子）：存储不在就报「没有画像」，读不动就报出原因，**绝不因为用户看了一眼
// 设置页就在他的 data 目录里凭空造出一份画像出来**。
//
// 与 LocalProfileFacts 的差别：它只回「有几条」，这里回**每一条的完整内容**
// —— 取值、置信度、是否用户确认、过期与否、最后更新时间。设置页的「查看
// 画像」要把这些都摆给人看，只给一个条数等于没给。
//
// 三态，不是两态（§19.69）：
//
//   - 存储不在 → (profile, false, nil)：确实没有画像；
//   - 存储在但**读不动**（库损坏 / 被独占锁 / 目录读不了）→ (profile, false, err)；
//   - 读到了 → (profile, true, nil)。
func LocalProfileSnapshot(filePath string, ownerID string) (Profile, bool, error) {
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
