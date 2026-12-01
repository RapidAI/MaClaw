package desktopd

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestParseMemUsage(t *testing.T) {
	got, ok := ParseMemUsage("2.85GiB / 3GiB")
	if !ok || got.LimitBytes != 3*1024*1024*1024 {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if got.Percent < 0.94 || got.Percent > 0.96 {
		t.Fatalf("percent %v", got.Percent)
	}
	if _, ok := ParseMemUsage("nope"); ok {
		t.Fatal("accepted a non-stat")
	}
}

func TestMemoryStatsTheOwnerContainer(t *testing.T) {
	owner := containerName("tenant-a", "alice")
	var got string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		got = strings.Join(args, " ")
		return "1.2GiB / 3GiB", nil
	}}
	rep, err := svc.Memory(context.Background(), "tenant-a", desktop.BotDesktopUser("alice", "bot1"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, " "+owner) {
		t.Fatalf("stats %q want %s", got, owner)
	}
	botName := containerName("tenant-a", desktop.BotDesktopUser("alice", "bot1"))
	if botName == owner || strings.Contains(got, botName) {
		t.Fatalf("stats used the bot container %q in %q", botName, got)
	}
	if rep.LimitBytes != 3*1024*1024*1024 || rep.UsedBytes == 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestMemoryPressureReclaimsOneIdleBotBeforeReporting(t *testing.T) {
	oldSettle := memoryReclaimSettle
	memoryReclaimSettle = 0
	defer func() { memoryReclaimSettle = oldSettle }()
	owner := containerName("tenant-a", "alice")
	var calls []string
	stats := 0
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		calls = append(calls, line)
		switch {
		case strings.HasPrefix(line, "stats "):
			stats++
			if stats == 1 {
				return "2.8GiB / 3GiB", nil
			}
			return "1GiB / 3GiB", nil
		case strings.HasPrefix(line, "exec "+owner+" "):
			if !strings.Contains(line, "reclaim-bot") {
				t.Fatalf("unexpected exec %q", line)
			}
			return `{"stopped":true,"key":"bot"}`, nil
		default:
			t.Fatalf("unexpected docker call %q", line)
			return "", nil
		}
	}}
	rep, err := svc.Memory(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if rep.UsedBytes != 1024*1024*1024 {
		t.Fatalf("memory after reclaim %+v", rep)
	}
	if stats != 2 || len(calls) != 3 || !strings.HasPrefix(calls[0], "stats ") || !strings.HasPrefix(calls[1], "exec ") || !strings.HasPrefix(calls[2], "stats ") {
		t.Fatalf("calls=%v stats=%d", calls, stats)
	}
}
