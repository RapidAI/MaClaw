package guiapp

// 每日模型调用总闸（§15.2 / D17）：画像侧的模型调用点都要先领额度。
//
// 总闸是账号级的：一天最多 9 次，几个调用点共享 —— 建议生成、证据抽取、
// listwise 排序。以前只有证据抽取那一处领额度：建议生成（`bubao-profile`）与
// listwise 排序（`bubao-profile-rerank`）直接打模型，不问额度。总闸看着在跑，
// 实际拦不住 ——「每账号每日不超过 9 次」在真实调用次数上不成立（轮三十二修的）。
//
// 证据抽取那一处（`im_evidence_hook.go` `profileEvidenceSummarizer`）走的是
// handler 那条接缝（`h.profileModelCallAllowed`），不是 App 侧那个替身
// （`profileModelCallGate`）—— 于是「数领了几次」的那条钉子**数不到它**：
// 把它的闸掏空，整套画像用例照绿（轮四十六钉上）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// withProfileModelCallGate 替身额度闸：记录领了几次，并按给定答复放行。
func withProfileModelCallGate(t *testing.T, granted bool) *int {
	t.Helper()
	calls := 0
	original := profileModelCallGate
	profileModelCallGate = func(a *App, ownerID string) bool {
		calls++
		return granted
	}
	t.Cleanup(func() { profileModelCallGate = original })
	return &calls
}

// 两个模型调用点都要先领额度：额度用尽就不打模型。
func TestProfileModelCallSitesClaimTheDailyBudgetFirst(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	calls := withProfileModelCallGate(t, false)

	candidates := []bubaoProfileCandidate{{Key: "a", Title: "甲"}, {Key: "b", Title: "乙"}}
	if _, err := app.bubaoProfileRankCandidates(context.Background(), corelib.MaclawLLMConfig{}, candidates, bubaoProfileHumanFacts{}); err == nil {
		t.Fatal("the ranking called the model without asking for the daily budget")
	}
	profile := bubaoProfileBuild(testProfileProjects(), "")
	if _, _, err := app.bubaoProfileAskWithPool(context.Background(), corelib.MaclawLLMConfig{}, profile, nil, nil, bubaoProfileHumanGuards{}); err == nil {
		t.Fatal("the suggestion called the model without asking for the daily budget")
	}
	if *calls != 2 {
		t.Fatalf("the daily budget was consulted %d times, want 2 —— 建议生成与 listwise 排序都要先领额度", *calls)
	}
}

// 证据抽取那处也要先领额度（D17 的第三点）。
//
// 这一处以前**没有任何用例咬住**：它走 handler 那条接缝
// （`h.profileModelCallAllowed`），不是 App 侧那个替身
// （`profileModelCallGate`）—— 「数领了几次」的那条钉子数不到它。把这里的
// 闸掏空，整套画像用例照绿：额度用尽时抽取照样打模型，「每账号每日不超过
// 9 次」在真实调用次数上就不成立（抽取还是**最忙**的一条路：每 10 轮一次）。
func TestProfileEvidenceExtractionClaimsTheDailyBudgetFirst(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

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
	summarize := h.profileEvidenceSummarizer(desktopUserID)

	// 第一件：打模型之前先领额度 —— 本机计数上多一条（Hub 不通时退回本机那份，
	// §15.2）。
	if _, err := summarize("以后都用 Go 写"); err != nil {
		t.Fatalf("evidence extraction failed: %v", err)
	}
	used := user.DefaultModelCallBudget.UsedAccount(app.profileBudgetAccountID(), time.Now())
	if used != 1 {
		t.Fatalf("the daily budget was used %d times, want 1 —— 证据抽取那处没有先领额度", used)
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Fatalf("the model was called %d times, want 1", got)
	}

	// 第二件：额度用尽就不打模型 —— 模型那头一个请求都不该再收到。
	used = user.DefaultModelCallBudget.UsedAccount(app.profileBudgetAccountID(), time.Now())
	for i := used; i < user.ModelCallDailyLimit; i++ {
		if !user.DefaultModelCallBudget.AllowAccount(app.profileBudgetAccountID(), time.Now()) {
			t.Fatalf("the local budget refused call %d before the daily limit", i+1)
		}
	}
	if _, err := summarize("以后都用 Go 写"); err == nil {
		t.Fatal("the extraction called the model after the daily budget was exhausted")
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Fatalf("the model was called %d times, want 1 —— 额度用尽后不该再打模型", got)
	}
}

// 额度闸真的记在本机计数上：Hub 不通时退回本机那份（§15.2）。
func TestProfileModelCallGateCountsTheLocalBudgetWhenTheHubIsUnreachable(t *testing.T) {
	app := newProfileTestApp(t)
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	if !app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the first call must be allowed")
	}
	if used := user.DefaultModelCallBudget.UsedAccount(app.profileBudgetAccountID(), time.Now()); used != 1 {
		t.Fatalf("used = %d, want 1: 额度没有被记下来", used)
	}
	for i := 1; i < user.ModelCallDailyLimit; i++ {
		if !app.profileModelCallAllowed(desktopUserID) {
			t.Fatalf("call %d was refused before the daily limit", i+1)
		}
	}
	if app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the gate allowed a call past the daily limit")
	}
}

// 额度用尽时建议照常出：排序不排，候选单还在（§11.6）。
func TestProfileRankingRefusedByTheBudgetKeepsTheSuggestions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	withProfileModelCallGate(t, false)

	profile := bubaoProfileBuild(testProfileProjects(), "")
	pool, order, calls := app.bubaoProfileCandidatePool(context.Background(), corelib.MaclawLLMConfig{}, profile)
	if len(pool) == 0 {
		t.Fatal("no candidates: the profile-driven layer lost its pool")
	}
	if len(order) != 0 || calls != 0 {
		t.Fatalf("the ranking ran anyway: order=%v calls=%d", order, calls)
	}
}
