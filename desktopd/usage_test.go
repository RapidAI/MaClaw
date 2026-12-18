package desktopd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// usageTestClock builds a service whose meta lands in a temp dir and whose
// clock the test drives, so settle intervals are deterministic.
func usageTestClock(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	current := base
	svc := &Service{
		ComputerDir: t.TempDir(),
		Now:         func() time.Time { return current },
	}
	return svc, &current
}

func advanceUsageClock(current *time.Time, d time.Duration) {
	*current = current.Add(d)
}

func TestBotUsageMeterSettlesOnReads(t *testing.T) {
	svc, clock := usageTestClock(t)
	spec := Spec{TenantID: "acme", UserID: "user-1", BotID: "bot-a"}

	// The container comes up: an open interval starts.
	svc.noteBotUsage(spec, true, nil)
	if got := svc.botUsageSeconds("acme", "user-1", "bot-a"); got != 0 {
		t.Fatalf("fresh meter = %d, want 0", got)
	}

	// Two settle passes while it stays up: each charges the elapsed span and
	// restarts the stamp.
	advanceUsageClock(clock, 10*time.Minute)
	svc.noteBotUsage(spec, true, nil)
	advanceUsageClock(clock, 5*time.Minute)
	svc.noteBotUsage(spec, true, nil)
	if got := svc.botUsageSeconds("acme", "user-1", "bot-a"); got != 900 {
		t.Fatalf("meter after 15m open = %d, want 900", got)
	}

	// The desktop closes: the tail is charged and the stamp clears, so a
	// later read does not charge anything more.
	advanceUsageClock(clock, 2*time.Minute)
	svc.noteBotUsage(spec, false, nil)
	if got := svc.botUsageSeconds("acme", "user-1", "bot-a"); got != 1020 {
		t.Fatalf("meter after close = %d, want 1020", got)
	}
	advanceUsageClock(clock, time.Hour)
	svc.noteBotUsage(spec, false, nil)
	if got := svc.botUsageSeconds("acme", "user-1", "bot-a"); got != 1020 {
		t.Fatalf("closed meter charged again: %d", got)
	}

	// Two bots keep separate meters in the same owner meta.
	other := Spec{TenantID: "acme", UserID: "user-1", BotID: "bot-b"}
	svc.noteBotUsage(other, true, nil)
	advanceUsageClock(clock, time.Minute)
	svc.noteBotUsage(other, true, nil)
	if got := svc.botUsageSeconds("acme", "user-1", "bot-a"); got != 1020 {
		t.Fatalf("bot-a drifted: %d", got)
	}
	if got := svc.botUsageSeconds("acme", "user-1", "bot-b"); got != 60 {
		t.Fatalf("bot-b meter = %d, want 60", got)
	}
}

func TestBotUsageClampSkipsRestartDowntime(t *testing.T) {
	svc, clock := usageTestClock(t)
	spec := Spec{TenantID: "acme", UserID: "user-2", BotID: "bot-a"}
	svc.noteBotUsage(spec, true, nil)
	advanceUsageClock(clock, 5*time.Minute)

	// The container restarted mid-interval: the stamp predates the new
	// container life, so only the span the current container has been alive
	// is real runtime.
	restarted := *clock
	svc.noteBotUsage(spec, true, &restarted)
	if got := svc.botUsageSeconds("acme", "user-2", "bot-a"); got != 0 {
		t.Fatalf("clamp did not zero the pre-restart span: %d", got)
	}
	advanceUsageClock(clock, 3*time.Minute)
	svc.noteBotUsage(spec, true, &restarted)
	if got := svc.botUsageSeconds("acme", "user-2", "bot-a"); got != 180 {
		t.Fatalf("post-restart runtime = %d, want 180", got)
	}
}

func TestMarkComputerAbsentSettlesOpenIntervals(t *testing.T) {
	svc, clock := usageTestClock(t)
	spec := Spec{TenantID: "acme", UserID: "user-3", BotID: "bot-a"}
	svc.noteBotUsage(spec, true, nil)
	advanceUsageClock(clock, 30*time.Minute)

	svc.markComputerAbsent(spec)
	if got := svc.botUsageSeconds("acme", "user-3", "bot-a"); got != 1800 {
		t.Fatalf("meter after absent = %d, want 1800", got)
	}
	meta, err := svc.ReadComputerMeta("acme", "user-3")
	if err != nil {
		t.Fatal(err)
	}
	if meta.BotUsage["bot-a"].RunningSince != "" {
		t.Fatalf("stamp left open after absent: %+v", meta.BotUsage["bot-a"])
	}
}

func TestClearRunningUsageStampsDropsButDoesNotCharge(t *testing.T) {
	svc, clock := usageTestClock(t)
	spec := Spec{TenantID: "acme", UserID: "user-4", BotID: "bot-a"}
	svc.noteBotUsage(spec, true, nil)
	advanceUsageClock(clock, 2*time.Hour)
	before := svc.botUsageSeconds("acme", "user-4", "bot-a")

	svc.ClearRunningUsageStamps()
	if got := svc.botUsageSeconds("acme", "user-4", "bot-a"); got != before {
		t.Fatalf("sweep charged the unknown downtime: %d -> %d", before, got)
	}
	meta, err := svc.ReadComputerMeta("acme", "user-4")
	if err != nil {
		t.Fatal(err)
	}
	if meta.BotUsage["bot-a"].RunningSince != "" {
		t.Fatalf("stamp survived the sweep: %+v", meta.BotUsage["bot-a"])
	}
}

// TestViewStateErrorKeepsRecordedUsage pins the docker-blink contract: an
// unreadable container state must neither touch the meter nor blank the
// recorded total — hub would otherwise cache the failure as zero.
func TestViewStateErrorKeepsRecordedUsage(t *testing.T) {
	svc, clock := usageTestClock(t)
	spec := Spec{TenantID: "acme", UserID: "user-7", BotID: "bot-a"}
	svc.noteBotUsage(spec, true, nil)
	advanceUsageClock(clock, 40*time.Minute)
	recorded := svc.botUsageSeconds("acme", "user-7", "bot-a")

	svc.Run = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if strings.HasPrefix(line, "inspect --format {{.State.Running}}") {
			return "", errors.New("docker daemon blink")
		}
		return "", nil
	}
	session, err := svc.ViewState(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if session.State != DesktopUnavailable {
		t.Fatalf("state = %q, want unavailable", session.State)
	}
	if session.RunningSeconds != recorded {
		t.Fatalf("running_seconds = %d, want the recorded %d", session.RunningSeconds, recorded)
	}
	if got := svc.botUsageSeconds("acme", "user-7", "bot-a"); got != recorded {
		t.Fatalf("meter moved on an unreadable state: %d -> %d", recorded, got)
	}
	meta, err := svc.ReadComputerMeta("acme", "user-7")
	if err != nil {
		t.Fatal(err)
	}
	if meta.BotUsage["bot-a"].RunningSince == "" {
		t.Fatal("unreadable state closed the open interval")
	}
}

// TestReaperCheckpointsUsage covers the two reaper branches: a redroid
// container is settled from its container state, and a Linux desktop's open
// bot intervals are settled through a bot display read.
func TestReaperCheckpointsUsage(t *testing.T) {
	svc, clock := usageTestClock(t)

	// A redroid bot: labels fold the bot into the desktop user.
	redroidSpec := Spec{TenantID: "acme", UserID: "user-5", BotID: "bot-r"}
	svc.noteBotUsage(redroidSpec, true, nil)
	advanceUsageClock(clock, 10*time.Minute)

	// A Linux bot with an open interval; its display reads as running.
	linuxSpec := Spec{TenantID: "acme", UserID: "user-6", BotID: "bot-l"}
	svc.noteBotUsage(linuxSpec, true, nil)
	advanceUsageClock(clock, 10*time.Minute)

	run := func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "ps --filter label=maclaw.tenant"):
			return "maclaw-redroid-x\tacme\tuser-5::desk::bot-r\tredroid\n" +
				"maclaw-desktop-y\tacme\tuser-6\t\n", nil
		case strings.HasPrefix(line, "inspect --format {{.State.Running}} maclaw-redroid-x"):
			return "true\n", nil
		case strings.Contains(line, "desktop_supervisor.py display"):
			return `{"display":":21","running":true}` + "\n", nil
		case strings.Contains(line, "desktop_supervisor.py idle"):
			return `{"running":true,"idle_seconds":0,"known":true}` + "\n", nil
		}
		return "", nil
	}
	svc.Run = run
	svc.RunHost = run

	(&reaper{interval: time.Minute, maxIdle: time.Hour}).once(context.Background(), svc)

	// The redroid stamp started at 10:00 and the tick runs at 10:20 (two
	// clock advances below): the whole 20 minutes is real open time.
	if got := svc.botUsageSeconds("acme", "user-5", "bot-r"); got < 1195 || got > 1205 {
		t.Fatalf("redroid meter = %d, want ~1200", got)
	}
	if got := svc.botUsageSeconds("acme", "user-6", "bot-l"); got < 595 || got > 605 {
		t.Fatalf("linux bot meter = %d, want ~600", got)
	}

	// A Linux bot whose display read fails closes its interval instead of
	// keeping a stamp that spans the outage.
	failing := func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "desktop_supervisor.py") {
			return "", errors.New("container is gone")
		}
		if strings.HasPrefix(line, "ps --filter label=maclaw.tenant") {
			return "maclaw-desktop-y\tacme\tuser-6\t\n", nil
		}
		return "", nil
	}
	svc.Run = failing
	svc.RunHost = failing
	advanceUsageClock(clock, time.Minute)
	(&reaper{interval: time.Minute, maxIdle: time.Hour}).once(context.Background(), svc)
	meta, err := svc.ReadComputerMeta("acme", "user-6")
	if err != nil {
		t.Fatal(err)
	}
	if entry := meta.BotUsage["bot-l"]; entry.RunningSince != "" {
		t.Fatalf("failed display read left the interval open: %+v", entry)
	}
}
