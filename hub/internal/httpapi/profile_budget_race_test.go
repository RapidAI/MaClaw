package httpapi

// 每日模型调用总闸（D17）在并发下守不住。
//
// 计数器的家在 Hub（两台机器共享一份额度）：`budget.json` 是一次读-改-写。
// 以前这段没有锁 —— 两个请求同时进来时都读到同一个旧值，都以为自己还有
// 额度，于是**发出去的额度比记下来的多**。总闸看着在跑，实际拦不住。
//
// 仓库里已经有同一类问题的先例与修法：签到那条路用 `checkinGrantMu` 把
// 「读标记 → 发额度 → 落盘」串起来（`hub/internal/httpapi/checkin_handlers.go`），
// 并且有并发钉子（`checkin_handlers_test.go`）。

import (
	"fmt"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// 并发领额度不能超过每日上限，而且记下来的数必须跟发出去的一样。
//
// 跑多轮：单轮不一定撞上那个窗口，多轮下来必有一次撞上（有锁时每轮都精确，
// 所以这个钉子不会变成 flaky）。
func TestClaimProfileModelCallsConcurrentClaimsStayWithinTheDailyLimit(t *testing.T) {
	dir := t.TempDir()

	const rounds = 30
	const racers = 16
	for round := 0; round < rounds; round++ {
		// 每个账号一份自己的计数文件（storage key 取 email）。
		principal := &auth.ViewerPrincipal{
			TenantID: "tenant-a",
			UserID:   fmt.Sprintf("user-%d", round),
			Email:    fmt.Sprintf("user-%d@example.com", round),
		}

		start := make(chan struct{})
		granted := make(chan int, racers)
		var wg sync.WaitGroup
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				view, err := claimProfileModelCalls(dir, principal, 1)
				if err != nil {
					granted <- 0
					return
				}
				granted <- view.Granted
			}()
		}
		close(start)
		wg.Wait()
		close(granted)

		total := 0
		for g := range granted {
			total += g
		}
		if total > profileModelCallDailyLimit {
			t.Fatalf("round %d: the daily model call cap was exceeded: granted %d > %d", round, total, profileModelCallDailyLimit)
		}
		stored := loadProfileBudget(dir, principal).Calls
		if stored != total {
			t.Fatalf("round %d: the counter says %d calls but %d were granted —— 计数与发放对不上，总闸守不住", round, stored, total)
		}
	}
}

// 串行领额度：发到上限就该停。
func TestClaimProfileModelCallsStopsAtTheDailyLimit(t *testing.T) {
	dir := t.TempDir()
	principal := profileTestPrincipal()

	total := 0
	for i := 0; i < profileModelCallDailyLimit+5; i++ {
		view, err := claimProfileModelCalls(dir, principal, 1)
		if err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
		total += view.Granted
	}
	if total != profileModelCallDailyLimit {
		t.Fatalf("granted %d calls, want the daily limit %d", total, profileModelCallDailyLimit)
	}
}
