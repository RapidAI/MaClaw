package doctor

// 核对面在**另一个进程**里也要能看见本机画像。
//
// §19.43 步骤 1 指定的核对面命令是 `maclaw-cli doctor --pretty` —— 它是
// 另一个进程，运行期状态（维度数、推拉、Hub、shadow 计数）不共享。以前它
// 读到的是一份空状态：画像存在=否、dimensions 那一段根本不出现 —— 运维
// 按清单核对「采集对不对」时，看到的是一台「没有画像」的机器。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 另一个进程：运行期状态没观察到 → 从本机存储现算。
func TestProfileCheckReadsTheLocalStoreInAnotherProcess(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	path := filepath.Join(base, "data", "user_model.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	model, err := user.NewModelForOwner(path, user.DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	ev := user.Evidence{Observation: "以后别再搞竞品分析", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionTaboos, "搞竞品分析", ev); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	if err := model.Close(); err != nil {
		t.Fatal(err)
	}

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "画像存在=是") {
		t.Fatalf("the CLI does not see the local profile: %q", check.Message)
	}
	if !strings.Contains(check.Message, "dimensions=1") {
		t.Fatalf("the CLI does not see the dimension count: %q", check.Message)
	}
	// 核对面要认得出「哪一维」—— 清单里要判的是「雷区有没有被一次性吐槽
	// 污染」（taboos）。
	if !strings.Contains(check.Message, "维度=taboos") {
		t.Fatalf("the CLI does not name the dimension: %q", check.Message)
	}
	// **没说观察到的就别装成「否」**：Hub 通不通=否 是撒谎 —— 运维会以为
	// Hub 断了，而这个进程根本没去看过。
	if strings.Contains(check.Message, "Hub 通不通=否") {
		t.Fatalf("the CLI claims the Hub is down: %q", check.Message)
	}
	if !strings.Contains(check.Message, "未观察") {
		t.Fatalf("the CLI does not say the runtime state is not in this process: %q", check.Message)
	}
}

// 运行期状态观察到的那一档（GUI）：老话照说，一个字都不变。
func TestProfileCheckKeepsTheRuntimeFactsWhenObserved(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.RuntimeObserved = true
		state.SetProfileLocal(user.DesktopOwnerID, true)
		state.HubReachable = true
		state.Dimensions = 2
		state.DimensionNames = []string{user.DimensionTaboos, user.DimensionPreferredLanguages}
	})
	check := ProfileCheckAt(t.TempDir())
	if !strings.Contains(check.Message, "Hub 通不通=是") {
		t.Fatalf("the observed runtime state is not reported: %q", check.Message)
	}
	if strings.Contains(check.Message, "未观察") {
		t.Fatalf("an observed runtime state must not be reported as unobserved: %q", check.Message)
	}
	if !strings.Contains(check.Message, "维度=taboos,preferred_languages") {
		t.Fatalf("the dimension names are missing: %q", check.Message)
	}
}
