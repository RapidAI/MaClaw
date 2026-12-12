package guiapp

// 总开关（§18.1）：off 模式下画像**一个字都不写** —— 连画像存储都不该开。
//
// off 是出事时的回滚开关（§18.1）。回滚之后画像还在读写，比没有这个开关
// 还糟。上一轮给诊断面立了同一条规矩（§19.61）：读画像要用只读那把尺子，
// 不能把存储按读写打开 —— 存储不在就在用户的数据目录里凭空造一份出来。
//
// 这一轮补的是剩下两条路：**提示词注入**（每轮组系统提示词都要走一遍）与
// **推荐候选池**（开机建 M8 卡时走）。这两条以前都是「先取画像、再判开关」：
// 取画像会打开画像的 SQLite 存储（建表、补列、导旧档案），于是 off 模式下：
//
//  1. 用户说一句话 → 组提示词要取画像 → 画像库凭空出现；
//  2. 程序启动一次 → 开机建卡要读画像 → 画像库凭空出现。
//
// 闸看着在跑（「画像不注入」「画像不进推荐」都成立），存储却照样被建出来。
//
// 修法不是「换一把只读的尺子」，而是**先把开关判掉**：off 模式下画像根本
// 不该被读，也就不该被开。shadow 仍要取画像（它得记下「本该注入什么」），
// 而 shadow 下画像照常采集存储，存储本来就在，不算副作用。

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// off 模式下组系统提示词不许开画像库 —— 这条路每轮对话都要走一遍。
func TestProfilePromptSectionDoesNotOpenTheProfileStoreWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	h := &IMMessageHandler{app: app}
	if section := h.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		t.Fatal("off 模式不该注入画像")
	}

	// 库文件不该被建出来（路径换算与 corelib/user/model_sqlite.go 同一把尺子：
	// user_model.json → user_model.db）。
	if _, err := os.Stat(profileDBPathOf(app)); err == nil {
		t.Fatalf("off 模式下组一次提示词就建出了画像库: %s", profileDBPathOf(app))
	}
	// 画像一份都没加载。
	if got := app.userModelCount(); got != 0 {
		t.Fatalf("off 模式下加载了 %d 份画像 —— 画像还在参与", got)
	}
}

// off 模式下开 M8 卡不许开画像库 —— 这条路每次开机都要走一遍。
func TestProfileCandidatePoolDoesNotOpenTheProfileStoreWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	pool, order, calls := app.bubaoProfileCandidatePool(context.Background(), corelib.MaclawLLMConfig{}, BubaoUserProfile{})
	if len(pool) != 0 || len(order) != 0 || calls != 0 {
		t.Fatalf("off 模式下候选池不是空的: %d 条候选 / %d 条顺序 / %d 次调用", len(pool), len(order), calls)
	}
	if _, err := os.Stat(profileDBPathOf(app)); err == nil {
		t.Fatalf("off 模式下开一次 M8 卡就建出了画像库: %s", profileDBPathOf(app))
	}
	if got := app.userModelCount(); got != 0 {
		t.Fatalf("off 模式下加载了 %d 份画像 —— 画像还在参与", got)
	}
}

// shadow 护栏：提示词那条路仍要记下「本该注入什么」—— 别把闸关死。
//
// 闸关死了 shadow 就没意义了：切 on 之前逐条核对的正是这份记录。
func TestProfilePromptSectionStillRecordsShadowWhenTheProfileIsShadow(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatal(err)
	}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	before := time.Now()
	h := &IMMessageHandler{app: app}
	if section := h.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		t.Fatal("shadow 模式不该注入画像")
	}
	event, ok := user.LastShadowEvent(user.ShadowKindPromptProfile)
	if !ok || event.At.Before(before) {
		t.Fatal("shadow 模式没记下「本该注入什么」")
	}
	if !strings.Contains(event.Payload, "简短") {
		t.Fatalf("shadow payload = %q", event.Payload)
	}
}

// on 护栏：推荐那条路照常开库照常召回 —— 别把闸关死。
func TestProfileCandidatePoolStillOpensTheProfileStoreWhenTheProfileIsOn(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	app.bubaoProfileCandidatePool(context.Background(), corelib.MaclawLLMConfig{}, BubaoUserProfile{})
	if got := app.userModelCount(); got != 1 {
		t.Fatalf("on 模式下加载了 %d 份画像，want 1 —— 别把闸关死", got)
	}
	if _, err := os.Stat(profileDBPathOf(app)); err != nil {
		t.Fatalf("on 模式下画像库没建出来: %v", err)
	}
}
