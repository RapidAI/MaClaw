package doctor

// 本机兜底那份额度在诊断里看得见；Hub 那份与本机兜底那份是**同一份额度的两半**。

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 本机兜底用掉的额度，诊断里看得见（§18.2 的反馈回路）。
//
// 额度按**账号**分桶，而 doctor 只有一个画像诊断项：只读一个桶的话，这台
// 机器上别的账号用掉的额度在诊断里永远是 0 —— 额度明明用掉了，运维看不见。
func TestProfileCheckReportsTheLocalFallbackBudget(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	if !user.DefaultModelCallBudget.AllowAccount("email:owner@example.com", time.Now()) {
		t.Fatal("the budget refused the first call")
	}

	check := ProfileCheck()
	local, ok := check.Detail["local_model_calls_today"].(int)
	if !ok || local < 1 {
		t.Fatalf("local_model_calls_today = %v, want >= 1", check.Detail["local_model_calls_today"])
	}
}

// Hub 那份与本机兜底那份**加起来**才是今天真实用掉的次数。
//
// 两次计数不重叠：Hub 答了的调用由 Hub 记（账号级，跨端共享），Hub 没答的
// 才走本机那份。诊断以前只取一份（Hub 那份非 0 就用它）：Hub 一连通，本机
// 离线时用掉的那几次就被抹掉了 —— 额度用掉了，诊断说没用（§19.91）。
func TestProfileCheckAddsTheHubCountAndTheLocalFallback(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.ModelCallsToday = 3
		state.ModelCallsDay = user.ProfileCallDay(time.Now())
	})
	for i := 0; i < 2; i++ {
		if !user.DefaultModelCallBudget.AllowAccount("email:owner@example.com", time.Now()) {
			t.Fatalf("the local fallback refused call %d", i+1)
		}
	}

	check := ProfileCheckAt(t.TempDir())
	used, ok := check.Detail["model_calls_today"].(int)
	if !ok || used != 5 {
		t.Fatalf("model_calls_today = %v, want 5 —— Hub 那 3 次与本机兜底那 2 次都要算进去", check.Detail["model_calls_today"])
	}
}

// 独立 CLI doctor 进程未持有 GUI 内存计数时，必须从 <base>/data/profile_model_budget.json
// 读出本机当日离线额度（与 GUI 落盘路径一致）。
func TestProfileCheckReadsPersistedOfflineBudgetFromDataDir(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	base := t.TempDir()
	budgetFile := filepath.Join(base, "data", user.ModelCallBudgetFilename)
	writer := user.NewModelCallBudget()
	writer.SetBackingFile(budgetFile)
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !writer.AllowAccount("email:cli@example.com", now) {
			t.Fatalf("writer refused call %d", i+1)
		}
	}

	check := ProfileCheckAt(base)
	local, ok := check.Detail["local_model_calls_today"].(int)
	if !ok || local != 3 {
		t.Fatalf("local_model_calls_today = %v, want 3 (from %s)", check.Detail["local_model_calls_today"], budgetFile)
	}
	used, ok := check.Detail["model_calls_today"].(int)
	if !ok || used != 3 {
		t.Fatalf("model_calls_today = %v, want 3", check.Detail["model_calls_today"])
	}
}
