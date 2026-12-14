package doctor

// 诊断项的「画像存在」说的是**桌面主助手**那一份（§18.2）：别的助手身份有
// 画像，桌面这份没有，就要说没有。

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileCheckReportsTheDesktopOwnerPresenceOnly(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.SetProfileHub("desktop-user:D:/projects/a", true)
	})

	// 用临时目录：**不能**用 ProfileCheck() —— 那是本机真实 home，本机
	// 桌面主助手那份真有画像，本机那半会被回填成真，这条钉子就与机器状态
	// 绑死了（CI 上必红）。
	check := ProfileCheckAt(t.TempDir())
	if exists, ok := check.Detail["profile_exists"].(bool); !ok || exists {
		t.Fatalf("profile_exists = %v, want false —— 别的助手身份有画像，桌面主助手那份没有", check.Detail["profile_exists"])
	}
}

// 存储在，但里面没有值 → 「画像存在=否」。空壳不是画像。
func TestProfileCheckSaysNoWhenTheStoreHasNoValues(t *testing.T) {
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
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	if err := model.Close(); err != nil {
		t.Fatal(err)
	}

	check := ProfileCheckAt(base)
	if exists, ok := check.Detail["profile_exists"].(bool); !ok || exists {
		t.Fatalf("profile_exists = %v, want false —— 存储在，但里面没有值", check.Detail["profile_exists"])
	}
}
