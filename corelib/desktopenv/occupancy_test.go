package desktopenv

import (
	"sync"
	"testing"
	"time"
)

func TestWindowsHomeQueuesEvenWithExtraSessions(t *testing.T) {
	p := PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 4}
	if p.ParallelSessions() || p.Mode() != ModeQueue {
		t.Fatalf("home should queue, mode=%s parallel=%v", p.Mode(), p.ParallelSessions())
	}
}

func TestWindowsProParallelOnlyWhenOSAllows(t *testing.T) {
	single := PlatformPolicy{OS: "windows", Edition: "Pro", InteractiveSessions: 1}
	if single.ParallelSessions() {
		t.Fatal("one foreground session must queue")
	}
	multi := PlatformPolicy{OS: "windows", Edition: "Enterprise", InteractiveSessions: 2}
	if !multi.ParallelSessions() || multi.Mode() != ModeParallel {
		t.Fatalf("enterprise multi = parallel %v mode %s", multi.ParallelSessions(), multi.Mode())
	}
}

func TestSameSessionNeverShared(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "linux", InteractiveSessions: 4})
	hold, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-1")
	if err != nil || !granted || hold.BotID != "bot-1" {
		t.Fatalf("first acquire %+v granted %v err %v", hold, granted, err)
	}
	again, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-1")
	if err != nil || !granted || again.Since != hold.Since {
		t.Fatalf("idempotent acquire %+v %v %v", again, granted, err)
	}
	queued, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-2")
	if err != nil || granted || queued.BotID != "" {
		t.Fatalf("second bot must queue, got %+v granted %v err %v", queued, granted, err)
	}
	if depth := lock.QueueDepth("alice", "user-a", "seat-1"); depth != 1 {
		t.Fatalf("queue depth %d", depth)
	}
	released, ok := lock.Release("bot-1")
	if !ok || released.BotID != "bot-1" {
		t.Fatalf("release %+v %v", released, ok)
	}
	holder, ok := lock.Holder("alice", "user-a", "seat-1")
	if !ok || holder.BotID != "bot-2" {
		t.Fatalf("promoted holder %+v %v", holder, ok)
	}
}

func TestSameAccountQueuesOnOneUserAndParallelsOnTwo(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "darwin", InteractiveSessions: 2})
	if _, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	_, granted, err := lock.Acquire("alice", "user-b", "seat-2", "bot-2")
	if err != nil || !granted {
		t.Fatalf("different system users should run together: granted %v err %v", granted, err)
	}
	home := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	if _, granted, err := home.Acquire("alice", "console", "seat-1", "bot-1"); err != nil || !granted {
		t.Fatal(err)
	}
	if _, granted, err := home.Acquire("alice", "console", "seat-2", "bot-2"); err != nil || granted {
		t.Fatalf("home must queue a second bot, granted %v err %v", granted, err)
	}
	if depth := home.QueueDepth("alice", "console", "seat-2"); depth != 1 {
		t.Fatalf("account queue hidden: %d", depth)
	}
}

func TestPromoteSkipsWaiterWhoAlreadyHoldsAnotherSession(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	if _, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-1"); err != nil || !granted {
		t.Fatal(err)
	}
	if _, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-2"); err != nil || granted {
		t.Fatalf("queue bot-2: granted %v err %v", granted, err)
	}
	if _, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-3"); err != nil || granted {
		t.Fatalf("queue bot-3: granted %v err %v", granted, err)
	}
	if _, granted, err := lock.Acquire("alice", "user-b", "seat-2", "bot-2"); err != nil || !granted {
		t.Fatalf("bot-2 should hold the other session: granted %v err %v", granted, err)
	}
	if _, ok := lock.Release("bot-1"); !ok {
		t.Fatal("release")
	}
	holder, ok := lock.Holder("alice", "user-a", "seat-1")
	if !ok || holder.BotID != "bot-3" {
		t.Fatalf("promoted %+v %v", holder, ok)
	}
}

func TestIOSSimulatorDoesNotShareTheConsoleQueue(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	sim, granted, err := lock.Acquire("alice", "ios-simulator", "sim:AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE", "bot-a")
	if err != nil || !granted || sim.BotID != "bot-a" {
		t.Fatalf("simulator hold %+v granted %v err %v", sim, granted, err)
	}
	host, hostGranted, err := lock.Acquire("alice", "console", "seat", "host-bot")
	if err != nil || !hostGranted || host.BotID != "host-bot" {
		t.Fatalf("host hold %+v granted %v err %v", host, hostGranted, err)
	}
	if holder, ok := lock.Holder("alice", "ios-simulator", sim.Session); !ok || holder.BotID != "bot-a" {
		t.Fatalf("simulator displaced %+v %v", holder, ok)
	}
	lock.Release("host-bot")
	busy, _, err := lock.Acquire("alice", "console", "other", "bot-a")
	if err != ErrSessionBusy || busy.BotID != "" {
		t.Fatalf("same bot second seat %+v err %v", busy, err)
	}
}

func TestSimulatorHoldDoesNotBlockConsolePromotion(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	if _, granted, err := lock.Acquire("alice", "ios-simulator", "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := lock.Acquire("alice", "console", "seat", "bot-host"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, err := lock.Enqueue("alice", "console", "seat", "bot-wait"); err != nil {
		t.Fatal(err)
	}
	if _, ok := lock.Release("bot-host"); !ok {
		t.Fatal("release")
	}
	holder, ok := lock.Holder("alice", "console", "seat")
	if !ok || holder.BotID != "bot-wait" {
		t.Fatalf("console waiter was not promoted: %+v %v", holder, ok)
	}
	sim, ok := lock.Holder("alice", "ios-simulator", "sim:1")
	if !ok || sim.BotID != "bot-sim" {
		t.Fatalf("simulator %+v %v", sim, ok)
	}

	// The account queue is the other promotion path. A console waiter
	// parked there must also pass a simulator hold.
	other := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	if _, granted, err := other.Acquire("alice", "ios-simulator", "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := other.Acquire("alice", "console", "seat", "bot-host"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := other.Acquire("alice", "console", "seat", "bot-wait"); err != nil || granted {
		t.Fatalf("waiter granted %v err %v", granted, err)
	}
	if depth := other.QueueDepth("alice", "ios-simulator", "sim:1"); depth != 0 {
		t.Fatalf("simulator queue counted the console waiter: %d", depth)
	}
	if depth := other.QueueDepth("alice", "console", "seat"); depth != 1 {
		t.Fatalf("console queue = %d", depth)
	}
	if _, ok := other.Release("bot-host"); !ok {
		t.Fatal("release")
	}
	holder, ok = other.Holder("alice", "console", "seat")
	if !ok || holder.BotID != "bot-wait" {
		t.Fatalf("account queue was not promoted: %+v %v", holder, ok)
	}
}

func TestWaiterIsNotQueuedTwice(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	if _, granted, err := lock.Acquire("alice", "console", "seat-1", "bot-1"); err != nil || !granted {
		t.Fatal(err)
	}
	// The first wait lands on the account line, because this machine runs
	// one console. A later wait for the same seat used to add a second
	// entry on the session line.
	if _, granted, err := lock.Acquire("alice", "console", "seat-1", "bot-2"); err != nil || granted {
		t.Fatalf("second acquire granted %v err %v", granted, err)
	}
	if _, err := lock.Enqueue("alice", "console", "seat-1", "bot-2"); err != nil {
		t.Fatal(err)
	}
	if depth := lock.QueueDepth("alice", "console", "seat-1"); depth != 1 {
		t.Fatalf("one waiter counted twice: %d", depth)
	}
	if _, ok := lock.Release("bot-1"); !ok {
		t.Fatal("release holder")
	}
	holder, ok := lock.Holder("alice", "console", "seat-1")
	if !ok || holder.BotID != "bot-2" {
		t.Fatalf("promoted %+v %v", holder, ok)
	}
	if _, ok := lock.Release("bot-2"); !ok {
		t.Fatal("release waiter")
	}
	if lock.Occupied() {
		holder, _ = lock.Holder("alice", "console", "seat-1")
		t.Fatalf("released waiter still holds %+v", holder)
	}
	if depth := lock.QueueDepth("alice", "console", "seat-1"); depth != 0 {
		t.Fatalf("queue left behind: %d", depth)
	}
}

func TestReleaseAllClearsHoldsAndQueue(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	_, _, _ = lock.Acquire("alice", "console", "seat-1", "bot-1")
	_, _, _ = lock.Acquire("alice", "console", "seat-1", "bot-2")
	if got := lock.ReleaseAll(); len(got) != 1 {
		t.Fatalf("released %d", len(got))
	}
	if lock.Occupied() || lock.QueueDepth("alice", "console", "seat-1") != 0 {
		t.Fatal("tool off must drop occupancy")
	}
}

func TestConcurrentAcquireDoesNotDoubleGrant(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	var wg sync.WaitGroup
	grantedN := 0
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, granted, err := lock.Acquire("alice", "user-a", "seat-1", "bot-"+string(rune('a'+n)))
			if err != nil {
				t.Errorf("acquire: %v", err)
				return
			}
			if granted {
				mu.Lock()
				grantedN++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if grantedN != 1 {
		t.Fatalf("granted %d, want 1", grantedN)
	}
}

func TestCodeSpendsOnceAndBindsAccount(t *testing.T) {
	book := NewCodeBook()
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	book.SetNow(func() time.Time { return now })
	issued, err := book.Issue("alice@example.com")
	if err != nil || len(issued.Code) != 16 {
		t.Fatalf("issue %+v %v", issued, err)
	}
	if _, err := book.Spend(issued.Code, "bob@example.com"); err != ErrCodeAccount {
		t.Fatalf("other account: %v", err)
	}
	if _, err := book.Spend(issued.Code, "alice@example.com"); err != ErrCodeUsed {
		t.Fatalf("wrong-account attempt must spend the code: %v", err)
	}
	fresh, err := book.Issue("alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	issued = fresh
	spent, err := book.Spend(stringsLower(issued.Code), "alice@example.com")
	if err != nil || spent.Account == "" {
		t.Fatalf("spend %+v %v", spent, err)
	}
	if _, err := book.Spend(issued.Code, "alice@example.com"); err != ErrCodeUsed {
		t.Fatalf("second spend: %v", err)
	}
	late, err := book.Issue("alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	book.SetNow(func() time.Time { return now.Add(CodeTTL + time.Minute) })
	if _, err := book.Spend(late.Code, "alice@example.com"); err != ErrCodeExpired {
		t.Fatalf("expired: %v", err)
	}
}

func TestEnqueueDoesNotTakeAFreeSeat(t *testing.T) {
	lock := NewLocker(PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	hold, err := lock.Enqueue("alice", "carol", "foreground", "bot-1")
	if err != nil {
		t.Fatal(err)
	}
	if hold.BotID != "" || lock.Occupied() {
		t.Fatalf("refused launch must not occupy, hold %+v occupied %v", hold, lock.Occupied())
	}
	if depth := lock.QueueDepth("alice", "carol", "foreground"); depth != 1 {
		t.Fatalf("waiter missing, depth %d", depth)
	}
	taken, granted, err := lock.Acquire("alice", "console", "1", "bot-2")
	if err != nil || !granted || taken.BotID != "bot-2" {
		t.Fatalf("free console must still attach, %+v granted %v err %v", taken, granted, err)
	}
}

func stringsLower(s string) string {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return string(out)
}
