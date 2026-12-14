package guiapp

// 诊断（System Doctor）读画像，但**不该改用户的存储**（§18.1 / §18.2）。
//
// GUI 的 doctor 以前走 userModelForOwner 拿实况 —— 那会把画像存储按读写
// 打开：存储不在就在用户的 data 目录里凭空造一份 user_model.db（建表、
// 补列、导旧档案）。于是 off 模式下（§18.1：画像一个字都不写）打开一次
// System Doctor 就留下一个画像库；命令行那侧的 doctor 早就是只读的
// （corelib/user/facts.go 的 LocalProfileFacts）—— 两边诊断同一份东西，
// 规矩却不一样。
//
// 这两条钉子守的是同一件事的两面：**不写**，以及**读到的还是真相**
// （不能为了不建库就把诊断一起瞎掉 —— 回滚那一档，运维要靠它看
// 「画像还在不在、有几维」）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileDBPathOf 算出本机画像存储的库文件路径。
//
// 与 corelib/user/model_sqlite.go 的 userModelDBPath 同一把尺子：
// user_model.json → user_model.db。
func profileDBPathOf(app *App) string {
	path := app.userModelPath()
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".db"
}

// profileDoctorMessage 从 doctor 报告里取画像那一项的输出。
func profileDoctorMessage(t *testing.T, app *App) string {
	t.Helper()
	report := app.RunDoctor()
	for _, check := range report.Checks {
		if check.ID == "user.profile" {
			return check.Message
		}
	}
	t.Fatal("the doctor report has no user.profile check")
	return ""
}

// off 模式下打开一次 System Doctor，不该凭空造出画像库。
//
// 这条是「诊断不写存储」的正面：库里本来什么都没有，跑完诊断还是什么都没有。
func TestProfileDoctorDoesNotCreateTheProfileStoreWhenTheProfileIsOff(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "off")
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := &App{testHomeDir: home}
	msg := profileDoctorMessage(t, app)

	dbPath := profileDBPathOf(app)
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("off 模式下跑一次 doctor 就建出了画像库: %s", dbPath)
	}
	// 不建库 ≠ 诊断瞎了：这一档要看得见「本机没有画像」。
	if !strings.Contains(msg, "画像存在=否") {
		t.Fatalf("the doctor output does not say that no profile exists: %q", msg)
	}
}

// 画像就在磁盘上时，doctor 要读得到它，**而且一个字都不许改**。
//
// 读的那一半也不能省：为了不建库就把诊断一起瞎掉，比建个空库更坏 ——
// 回滚那一档，运维打开诊断就是要看「画像还在不在、有几维」。
func TestProfileDoctorReadsTheStoreWithoutWritingIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	// 先在 on 模式下造一份画像并落盘。
	t.Setenv(user.ProfileModeEnvVar, "on")
	writer := &App{testHomeDir: home}
	model := writer.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "以后别再搞竞品分析", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionTaboos, "搞竞品分析", ev); err != nil {
		t.Fatal(err)
	}
	writer.saveAndCloseUserModel("test")

	dbPath := profileDBPathOf(writer)
	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("the profile store was not written: %v", err)
	}

	// 切 off，重启（新的 App，内存全空 —— 诊断只能从磁盘上那份读）。
	t.Setenv(user.ProfileModeEnvVar, "off")
	reader := &App{testHomeDir: home}
	msg := profileDoctorMessage(t, reader)

	after, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("the profile store disappeared: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatalf("the doctor rewrote the profile store: mtime %s → %s, size %d → %d",
			before.ModTime(), after.ModTime(), before.Size(), after.Size())
	}
	// 诊断不许把画像按读写打开（那才是写存储的那一步）。
	if reader.userModelCount() != 0 {
		t.Fatalf("the doctor loaded the profile store into memory (%d models)", reader.userModelCount())
	}
	// 读到的还得是真话。
	if !strings.Contains(msg, "画像存在=是") {
		t.Fatalf("the doctor output does not see the profile on disk: %q", msg)
	}
	if !strings.Contains(msg, "dimensions=1") {
		t.Fatalf("the doctor output does not count the dimensions on disk: %q", msg)
	}
}
