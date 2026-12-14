package guiapp

// 每日总闸是**账号级**的（§15.2 / D17）：一天 9 次，这个账号在这台机器上的
// 所有助手身份共享同一份。
//
// 以前本机兜底那份按 owner 分桶：桌面身份领满了，项目里那个助手身份照样能领
// ——「每账号每日不超过 9 次」在真实调用次数上不成立（§19.91）。Hub 那边是
// 同一个口径：`POST /api/profile/budget` 只收「几次」，不收助手身份。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 同一台机器上的两个助手身份共用一份额度。
//
// 证据抽取那处走的是项目里的助手身份（owner 带着路径），建议生成与排序那处
// 走桌面身份。桌面那份领满之后，另一个身份必须也领不到 —— 否则「每账号每日
// 9 次」被绕过（D17）。
func TestProfileModelCallGateSharesOneBudgetAcrossAssistantIdentities(t *testing.T) {
	app := newProfileTestApp(t)
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	// 桌面身份把当天的额度领满。
	for i := 0; i < user.ModelCallDailyLimit; i++ {
		if !app.profileModelCallAllowed(desktopUserID) {
			t.Fatalf("call %d was refused before the daily limit", i+1)
		}
	}
	if app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the gate allowed a call past the daily limit")
	}

	// 项目里那个助手身份（另一个 owner）来领：同一份额度已经用完 → 领不到，
	// 模型那头一个请求都不该再收到。
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"preferred_languages: Go"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	h := &IMMessageHandler{app: app, standaloneConfig: &StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{Model: "test-model", URL: srv.URL, Key: "k"}
		},
	}}
	summarize := h.profileEvidenceSummarizer("desktop-user:D:/projects/a")
	if _, err := summarize("以后都用 Go 写"); err == nil {
		t.Fatal("another assistant identity got its own budget: 每账号每日 9 次被绕过了")
	}
	if got := atomic.LoadInt32(&requests); got != 0 {
		t.Fatalf("the model was called %d times, want 0 —— 额度用尽后不该再打模型", got)
	}
}

// 本机兜底那份的桶键是**账号**（Hub 登录身份），不是助手身份。
//
// 清洗口径与 Hub 那边一致（租户 + 小写 email）：同一个账号在两台机器上落到
// 同一个桶里。助手身份（owner）不在里面 —— owner 是「哪个助手」，账号是
// 「谁在用」，额度的归属是后者（D17）。
func TestProfileBudgetAccountKeyIsTheHubIdentity(t *testing.T) {
	if got := profileBudgetAccountKey(" Tenant-A ", "Owner@Example.com"); got != "tenant:tenant-a|email:owner@example.com" {
		t.Fatalf("profileBudgetAccountKey() = %q", got)
	}
	// 只有 email：租户还没定下来时也要分得出账号。
	if got := profileBudgetAccountKey("", "owner@example.com"); got != "email:owner@example.com" {
		t.Fatalf("profileBudgetAccountKey() = %q", got)
	}
	// 只有租户。
	if got := profileBudgetAccountKey("tenant-a", ""); got != "tenant:tenant-a" {
		t.Fatalf("profileBudgetAccountKey() = %q", got)
	}
	// 两样都没有 → 空串 → 机器级桶（这台机器没登 Hub）。
	if got := profileBudgetAccountKey("  ", ""); got != "" {
		t.Fatalf("profileBudgetAccountKey() = %q, want the machine bucket", got)
	}
}

// 没有 Hub 身份时，额度落在机器级桶上：一台机器一份。
//
// 分不出账号时宁可这台机器严一点：宁可少给，也不能让某个账号超发。
func TestProfileBudgetAccountIDWithoutALoginIsTheMachineBucket(t *testing.T) {
	app := newProfileTestApp(t)
	if got := app.profileBudgetAccountID(); got != "" {
		t.Fatalf("profileBudgetAccountID() = %q, want the machine bucket without a Hub login", got)
	}
}

// Hub 那份与本机兜底那份**加起来**才是这个账号今天真实用掉的次数。
//
// 两次计数不重叠：Hub 答了的调用由 Hub 记（账号级，跨端共享），Hub 没答的
// 才走本机那份。Hub 一连通，本机离线时用掉的那几次不能被抹掉 —— 否则
// 「每账号每日 9 次」在跨过断线时会被绕过（§19.91）。
func TestProfileModelCallGateCountsTheHubAndTheLocalFallbackTogether(t *testing.T) {
	app := newProfileTestApp(t)
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	// 假 Hub：答「还有额度」，并报出它那份计数（used 含这一次调用）。
	var claims int32
	original := profileClaimModelCallFn
	profileClaimModelCallFn = func(a *App) (bool, bool) {
		atomic.AddInt32(&claims, 1)
		user.UpdateSyncState(func(state *user.SyncState) {
			state.ModelCallsToday = 5
			state.ModelCallsDay = user.ProfileCallDay(time.Now())
		})
		return true, true
	}
	t.Cleanup(func() { profileClaimModelCallFn = original })

	// 离线时用掉 5 次（Hub 不通 → 走本机兜底那份）。
	for i := 0; i < 5; i++ {
		if !user.DefaultModelCallBudget.AllowAccount(app.profileBudgetAccountID(), time.Now()) {
			t.Fatalf("the local fallback refused call %d", i+1)
		}
	}

	// 第一件：客户端已经知道 Hub 那份的数（4）→ 4 + 5 = 9 → 已经在上限上 →
	// 不该打模型，也不该去问 Hub（问一次就是记一次）。
	user.UpdateSyncState(func(state *user.SyncState) {
		state.ModelCallsToday = 4
		state.ModelCallsDay = user.ProfileCallDay(time.Now())
	})
	if app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the gate handed out a call past the account limit (Hub 4 + 本机 5)")
	}
	if got := atomic.LoadInt32(&claims); got != 0 {
		t.Fatalf("the gate asked the Hub %d times, want 0 —— 超额时不该去问 Hub（问一次就是记一次）", got)
	}

	// 第二件：客户端不知道 Hub 那份（刚启动）→ 问 Hub → Hub 报回 used=5
	//（含这一次）→ 5 + 5 = 10 > 9 → 这一次也不该打模型。
	user.ResetSyncState()
	if app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the gate handed out a call past the account limit (Hub 5 + 本机 5)")
	}
	if got := atomic.LoadInt32(&claims); got != 1 {
		t.Fatalf("the gate asked the Hub %d times, want 1", got)
	}
}

// 真的问 Hub 领一次额度：Hub 答「给了」，本机把 Hub 那份计数记下来。
//
// 这一条钉住 Hub 那条路本身（接缝 `profileClaimModelCallFn` 的真身）：请求
// 里只带「几次」，不带动手身份 —— 额度是账号级的（D17）。
func TestProfileClaimModelCallAsksTheHubForOneCall(t *testing.T) {
	app := newProfileTestApp(t)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	var claims int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/profile/budget") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		atomic.AddInt32(&claims, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"day":"2026-01-01","used":3,"limit":9,"granted":1,"remaining":6}`))
	}))
	defer srv.Close()

	granted, reachedHub := app.ClaimProfileModelCall(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: "test-token",
		Email:    "owner@example.com",
	})
	if !reachedHub {
		t.Fatal("the client did not reach the Hub")
	}
	if !granted {
		t.Fatal("the Hub granted one call, but the client refused it")
	}
	if got := atomic.LoadInt32(&claims); got != 1 {
		t.Fatalf("the Hub was asked %d times, want 1", got)
	}
	if got := user.CurrentSyncState().ModelCallsTodayCount(time.Now()); got != 3 {
		t.Fatalf("model calls today = %d, want 3 —— Hub 那份计数没记下来", got)
	}
}
