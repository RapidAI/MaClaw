package botmgmt

import (
	"context"
	"errors"
	"testing"
	"time"
)

// usageDesktopFake answers the desktopd meter per desktop user.
type usageDesktopFake struct {
	desktopCounter
	seconds map[string]int64
	errFor  string
	calls   int
}

func (f *usageDesktopFake) DesktopBotUsageSeconds(_ context.Context, _, desktopUser, _ string) (int64, error) {
	f.calls++
	if f.errFor != "" && f.errFor == desktopUser {
		return 0, errors.New("desktopd unreachable")
	}
	return f.seconds[desktopUser], nil
}

func newUsageTestService(t *testing.T) *Service {
	t.Helper()
	settings := &memSettings{}
	return NewService(settings)
}

func TestMarkBotUsageFillsBothMeters(t *testing.T) {
	svc := newUsageTestService(t)
	svc.Desktop = &usageDesktopFake{seconds: map[string]int64{
		"alice":                7200,
		"alice::desk::bot_bob": 3600,
	}}
	srvSeconds := map[string]int64{"inst_alice": 1800, "inst_bob": 640}
	svc.srvSummarySecondsFn = func(_ context.Context, _, _, instanceID, _ string) (int64, error) {
		return srvSeconds[instanceID], nil
	}
	bots := []Bot{
		{ID: "bot_alice", Name: "shared", InstanceID: "inst_alice", OwnerUserID: "alice"},
		{ID: "bot_bob", Name: "isolated", InstanceID: "inst_bob", OwnerUserID: "alice", DesktopMode: "isolated"},
		{ID: "bot_none", Name: "headless", InstanceID: "inst_none", OwnerUserID: "alice", DesktopMode: "none"},
	}
	got := svc.MarkBotUsage(context.Background(), "tenant-a", bots)
	if got[0].DesktopActiveSeconds != 7200 || got[0].BotActiveSeconds != 1800 {
		t.Fatalf("shared bot marks = %d/%d", got[0].DesktopActiveSeconds, got[0].BotActiveSeconds)
	}
	// The isolated bot's computer is its own desktop user, not the owner's.
	if got[1].DesktopActiveSeconds != 3600 || got[1].BotActiveSeconds != 640 {
		t.Fatalf("isolated bot marks = %d/%d", got[1].DesktopActiveSeconds, got[1].BotActiveSeconds)
	}
	if got[2].DesktopActiveSeconds != 0 {
		t.Fatalf("a bot without a desktop has no desktop time: %d", got[2].DesktopActiveSeconds)
	}

	// The marks are view-only: storing the record drops them, exactly like
	// desktop_over.
	if err := svc.save(context.Background(), "tenant-a", record{Bots: got, Grants: []Grant{}}); err != nil {
		t.Fatal(err)
	}
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, bot := range rec.Bots {
		if bot.DesktopActiveSeconds != 0 || bot.BotActiveSeconds != 0 || bot.DesktopOver {
			t.Fatalf("usage marks leaked into storage: %+v", bot)
		}
	}
}

func TestMarkBotUsageCachesWithinTTL(t *testing.T) {
	svc := newUsageTestService(t)
	desktop := &usageDesktopFake{seconds: map[string]int64{"alice": 100}}
	svc.Desktop = desktop
	srvCalls := 0
	svc.srvSummarySecondsFn = func(context.Context, string, string, string, string) (int64, error) {
		srvCalls++
		return 50, nil
	}
	bots := []Bot{{ID: "bot_alice", InstanceID: "inst_alice", OwnerUserID: "alice"}}
	first := svc.MarkBotUsage(context.Background(), "tenant-a", bots)
	if first[0].DesktopActiveSeconds != 100 || first[0].BotActiveSeconds != 50 {
		t.Fatalf("first marks = %+v", first[0])
	}
	second := svc.MarkBotUsage(context.Background(), "tenant-a", bots)
	if second[0].DesktopActiveSeconds != 100 || second[0].BotActiveSeconds != 50 {
		t.Fatalf("cached marks = %+v", second[0])
	}
	if desktop.calls != 1 || srvCalls != 1 {
		t.Fatalf("TTL cache did not absorb the second view: desktop=%d srv=%d", desktop.calls, srvCalls)
	}

	// Per-source degradation: an srv outage keeps the bot's last known busy
	// figure while the desktop figure refreshes, and the cache stores the
	// merge (so the next view inside the TTL serves both without re-fetching
	// the healthy source).
	svc.srvSummarySecondsFn = func(context.Context, string, string, string, string) (int64, error) {
		return 0, errors.New("srv down")
	}
	svc.usageCache = map[string]botUsageSnapshot{
		"tenant-a\x00bot_alice": {desktopSeconds: 100, botSeconds: 50, checkedAt: time.Now().Add(-2 * botUsageCacheTTL)},
	}
	third := svc.MarkBotUsage(context.Background(), "tenant-a", bots)
	if third[0].DesktopActiveSeconds != 100 {
		t.Fatalf("desktop figure should refresh through an srv outage: %+v", third[0])
	}
	if third[0].BotActiveSeconds != 50 {
		t.Fatalf("a failed srv fetch must keep the bot's last known figure: %d", third[0].BotActiveSeconds)
	}

	// Both sources failing touches neither the marks nor the cache: the next
	// view retries both instead of freezing on the zeros.
	bothDown := time.Now().Add(-2 * botUsageCacheTTL)
	svc.usageCache = map[string]botUsageSnapshot{
		"tenant-a\x00bot_alice": {desktopSeconds: 100, botSeconds: 50, checkedAt: bothDown},
	}
	desktop.errFor = "alice"
	fourth := svc.MarkBotUsage(context.Background(), "tenant-a", bots)
	if fourth[0].DesktopActiveSeconds != 100 || fourth[0].BotActiveSeconds != 50 {
		t.Fatalf("double failure must keep the last known marks: %+v", fourth[0])
	}
	svc.usageMu.Lock()
	keptAt := svc.usageCache["tenant-a\x00bot_alice"].checkedAt
	svc.usageMu.Unlock()
	if !keptAt.Equal(bothDown) {
		t.Fatalf("double failure refreshed the cache stamp: %v", keptAt)
	}
}
