package doctor

// 本机额度按 owner 分桶：非桌面助手身份用掉的额度，诊断里以前读成 0。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// doctor 只读桌面桶（modelCallBudgetKey 把空 owner 归一成 desktop-user），
// 而额度是按 owner 分桶的：别的助手身份用掉的额度在诊断里永远是 0 ——
// 额度明明用掉了，运维看不见（§18.2 的反馈回路）。
func TestProfileCheckReportsTheLocalBudgetOfEveryOwner(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	if !user.DefaultModelCallBudget.Allow("desktop-user:D:/projects/a", time.Now()) {
		t.Fatal("the budget refused the first call")
	}

	check := ProfileCheck()
	local, ok := check.Detail["local_model_calls_today"].(int)
	if !ok || local < 1 {
		t.Fatalf("local_model_calls_today = %v, want >= 1", check.Detail["local_model_calls_today"])
	}
}
