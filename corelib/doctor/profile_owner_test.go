package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 核对面要看得见**本机除桌面之外**还有几份画像（§19.77）。
//
// 以前核对面只报桌面那一份：本机有 5 份画像时，核对面说「dimensions=4」，
// 另外 4 份（任务级身份就是其中一类）没人看得见，也就永远没人核对。
func TestProfileCheckReportsTheOtherOwnerProfiles(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	path := filepath.Join(base, "data", "user_model.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	desktop, err := user.NewModelForOwner(path, user.DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	if err := desktop.UpdateDimension(user.DimensionTaboos, "搞竞品分析", user.Evidence{
		Observation: "以后别再搞竞品分析",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := desktop.Save(); err != nil {
		t.Fatal(err)
	}
	if err := desktop.Close(); err != nil {
		t.Fatal(err)
	}

	// 另一个助手身份：任务级身份（owner id = 任务的工作目录）。
	owner, err := user.NewModelForOwner(path, "desktop-user:D:/tasks/北京天气-生成pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := owner.Save(); err != nil {
		t.Fatal(err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "另有 1 个助手身份的画像") {
		t.Fatalf("the check does not mention the other owner profiles: %q", check.Message)
	}
	if !strings.Contains(check.Message, "1 个有值") {
		t.Fatalf("the check does not say how many of them have values: %q", check.Message)
	}
	// 桌面那一份的字段一个字都不能少。
	if !strings.Contains(check.Message, "dimensions=1") {
		t.Fatalf("the desktop profile is no longer reported: %q", check.Message)
	}
}

// 读不动的那一份**不算「没有值」**（§19.69）：损坏的库要单独报出来，
// 别混进「0 个有值」里 —— 那是两种相反的诊断方向。
func TestProfileCheckReportsUnreadableOwnerStores(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 一个不是 SQLite 的库文件：只读打开会失败。
	broken := filepath.Join(dataDir, "user_model.owner-broken.db")
	if err := os.WriteFile(broken, []byte("this is not a sqlite database"), 0o644); err != nil {
		t.Fatal(err)
	}

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "1 个读不动") {
		t.Fatalf("the check does not report the unreadable store: %q", check.Message)
	}
	// 读不动的那一份**不算**「有值」。
	if strings.Contains(check.Message, "1 个有值") {
		t.Fatalf("an unreadable store must not count as a profile with values: %q", check.Message)
	}
}
