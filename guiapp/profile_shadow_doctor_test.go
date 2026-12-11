package guiapp

// GUI 写的对照记录，doctor 读得到 —— 而且读的是**同一份文件**。
//
// 两边的路径口径不一样的话，doctor 读的是另一份文件（一份永远是空的）：
// 核对面在命令行就成了空的，而这一位恰恰是切 on 的判据（§17.1）。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/doctor"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileShadowRecordsReachTheDoctorFromTheSameFile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindPromptProfile,
		Payload: "本该注入的画像",
	})
	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindSuggestion,
		Payload: "本该改哪一条",
	})

	base := filepath.Join(app.testHomeDir, ".maclaw")
	check := doctor.ProfileCheckAt(base)
	if !strings.Contains(check.Message, "shadow 对照记录 累计 2 条") {
		t.Fatalf("the doctor does not see the records the GUI wrote: %q", check.Message)
	}
	if !strings.Contains(check.Message, "prompt_profile×1") {
		t.Fatalf("the doctor does not break the records down by kind: %q", check.Message)
	}
}

// GUI 自己那一档也看得见累计：落盘那份是同一份文件，doctor 与诊断弹窗
// 读的是同一个数。
func TestProfileShadowRecordsShowUpInTheGuiDoctorToo(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindTaskSuggestions,
		Payload: "本该推哪几条",
	})

	base := filepath.Join(app.testHomeDir, ".maclaw")
	check := doctor.ProfileCheckAt(base)
	if !strings.Contains(check.Message, "shadow 对照记录 本次进程 1 条") {
		t.Fatalf("the doctor lost the per-process count: %q", check.Message)
	}
	if !strings.Contains(check.Message, "shadow 对照记录 累计 1 条") {
		t.Fatalf("the doctor lost the on-disk count: %q", check.Message)
	}
}
