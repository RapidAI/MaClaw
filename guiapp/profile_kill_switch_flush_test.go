package guiapp

// 总开关（§18.1）：off 模式下画像**一个字都不写** —— 批量抽取这条也不例外。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// off 模式下队列不许被抽 —— 抽一次就是画像被写了一次。
//
// 采集入口（`runEvidenceCollection`）查了开关，所以 off 模式下不会有新的话
// 进队；但**上一个进程攒下的那批还在磁盘上**（队列落盘，`profile_batch_queue.go`）。
// `/new`、`/exit`、「新会话」三个入口都走 `flushEvidenceOnSessionEnd` →
// `flushEvidenceBatch` —— 这条路以前没查开关，于是 off 模式下：
//
//  1. 把队列抽出来（**打模型**，烧掉共享的每日额度）；
//  2. 抽出来的维度**写进画像**并落盘；
//  3. 队列空了，磁盘上那份也被删掉 —— 用户说过的话没了。
//
// off 是出事时的回滚开关（§18.1）：回滚之后画像还在读写，比没有这个开关还糟。
func TestProfileBatchFlushIsRefusedWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	// 攒一条排队的话（英文软信号：只进队列，不直接写维度）。
	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")
	saveProfileBatchQueue(app, user.DesktopOwnerID, collector)

	path := profileBatchQueuePath(app, user.DesktopOwnerID)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("队列没有落盘: %v", err)
	}

	h := &IMMessageHandler{app: app}
	// 抽取函数不该被调用 —— off 模式下连模型都不该打。
	called := false
	applied, err := h.flushEvidenceBatch(user.DesktopOwnerID, func(text string) (string, error) {
		called = true
		return "办事偏好: 先跑通", nil
	})
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	if called {
		t.Fatal("off 模式下抽了队列 —— 画像还在参与（还烧了额度）")
	}
	if applied != 0 {
		t.Fatalf("off 模式下落进了 %d 条维度 —— 画像还在写", applied)
	}

	// 维度一个字都没写进画像。
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "" {
		t.Fatalf("off 模式写了画像: %q", got)
	}

	// 用户说过的话不许被 off 模式弄丢：队列还在磁盘上。
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("off 模式下队列被删了: %v", err)
	}
	if !strings.Contains(string(raw), "microservices") {
		t.Fatalf("队列内容不对: %s", raw)
	}
}

// off 模式下会话结束不许建画像库 —— 「一个字都不写」也包括不在用户的数据
// 目录里凭空造一份出来。
//
// `flushEvidenceOnSessionEnd`（`/new`、`/exit`、「新会话」三个入口）以前先调
// `getEvidenceCollector`，那会打开画像的 SQLite 存储：建表、补列、导旧档案。
// off 模式下画像应该完全不被碰到 —— 磁盘上连 `user_model.db` 都不该冒出来。
func TestProfileSessionEndDoesNotOpenTheProfileStoreWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	h := &IMMessageHandler{app: app}
	h.flushEvidenceOnSessionEnd(user.DesktopOwnerID)

	// 库文件不该被建出来（路径换算与 `corelib/user/model_sqlite.go` 同一把尺子：
	// `user_model.json` → `user_model.db`）。
	storePath := strings.TrimSuffix(app.userModelPath(), filepath.Ext(app.userModelPath())) + ".db"
	if _, err := os.Stat(storePath); err == nil {
		t.Fatalf("off 模式下建出了画像库: %s", storePath)
	}

	// 画像一份都没加载。
	if got := app.userModelCount(); got != 0 {
		t.Fatalf("off 模式下加载了 %d 份画像 —— 画像还在参与", got)
	}
}

// on 模式下队列照常被抽 —— 这是上一条的护栏，别把闸关死。
func TestProfileBatchFlushStillRunsWhenTheProfileIsOn(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")

	h := &IMMessageHandler{app: app}
	applied, err := h.flushEvidenceBatch(user.DesktopOwnerID, func(text string) (string, error) {
		return "办事偏好: 先跑通", nil
	})
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	if applied != 1 {
		t.Fatalf("on 模式下落了 %d 条维度，want 1 —— 别把闸关死", applied)
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "先跑通" {
		t.Fatalf("value = %q, want %q", got, "先跑通")
	}
}
