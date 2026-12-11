package guiapp

// 每日模型调用总闸（§15.2 / D17）只管住了一个调用点。
//
// 总闸是账号级的：一天最多 9 次，四处调用点共享 —— 建议生成、证据抽取、
// listwise 排序、人层重算。以前只有证据抽取那一处领额度：建议生成
// （`bubao-profile`）与 listwise 排序（`bubao-profile-rerank`）直接打模型，
// 不问额度。总闸看着在跑，实际拦不住 ——「每账号每日不超过 9 次」在真实调用
// 次数上不成立。

import (
	"context"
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
	profile := bubaoProfileBuild(testProfileProjects())
	if _, _, err := app.bubaoProfileAskWithPool(context.Background(), corelib.MaclawLLMConfig{}, profile, nil, nil, bubaoProfileHumanGuards{}); err == nil {
		t.Fatal("the suggestion called the model without asking for the daily budget")
	}
	if *calls != 2 {
		t.Fatalf("the daily budget was consulted %d times, want 2 —— 建议生成与 listwise 排序都要先领额度", *calls)
	}
}

// 额度闸真的记在本机计数上：Hub 不通时退回本机那份（§15.2）。
func TestProfileModelCallGateCountsTheLocalBudgetWhenTheHubIsUnreachable(t *testing.T) {
	app := newProfileTestApp(t)
	user.DefaultModelCallBudget.Reset()
	t.Cleanup(func() { user.DefaultModelCallBudget.Reset() })

	if !app.profileModelCallAllowed(desktopUserID) {
		t.Fatal("the first call must be allowed")
	}
	if used := user.DefaultModelCallBudget.Used(desktopUserID, time.Now()); used != 1 {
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

	profile := bubaoProfileBuild(testProfileProjects())
	pool, order, calls := app.bubaoProfileCandidatePool(context.Background(), corelib.MaclawLLMConfig{}, profile)
	if len(pool) == 0 {
		t.Fatal("no candidates: the profile-driven layer lost its pool")
	}
	if len(order) != 0 || calls != 0 {
		t.Fatalf("the ranking ran anyway: order=%v calls=%d", order, calls)
	}
}
