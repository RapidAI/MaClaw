package guiapp

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// The 定时任务 tab holds a timer. The clock is the host's, so the command
// travels to the schedule's commitment, which is the control-plane identity
// of the series.
func TestPauseDesktopBotScheduleHoldsTheHostClockThroughTheCommitment(t *testing.T) {
	shareAccessRemoteUserOverride = "local"
	t.Cleanup(func() {
		shareAccessRemoteUserOverride = ""
		desktopBotExchangeOverride = nil
	})
	var calls []string
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		calls = append(calls, method+" "+path)
		return http.StatusOK, nil
	}
	app := &App{}
	if err := app.PauseDesktopBotSchedule("bot_1", "srv-weather"); err != nil {
		t.Fatal(err)
	}
	want := "POST /api/v1/bots/bot_1/commitments/commitment_schedule_srv-weather/pause"
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("pause calls = %v", calls)
	}
	calls = nil
	if err := app.ResumeDesktopBotSchedule("bot_1", "srv-weather"); err != nil {
		t.Fatal(err)
	}
	want = "POST /api/v1/bots/bot_1/commitments/commitment_schedule_srv-weather/resume"
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("resume calls = %v", calls)
	}
}

// A machine with no hub keeps the clock itself, so the row it owns is the
// one that has to hold.
func TestPauseDesktopBotScheduleHoldsTheLocalRowWithoutAHub(t *testing.T) {
	shareAccessRemoteUserOverride = "local"
	t.Cleanup(func() { shareAccessRemoteUserOverride = "" })
	mgr, err := scheduler.NewManager(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	app := &App{scheduledTaskManager: mgr}
	id, err := app.ArmDesktopBotSchedule("bot_1", "本机定时", "create", "每分钟问好。", 1, -1, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.PauseDesktopBotSchedule("bot_1", id); err != nil {
		t.Fatal(err)
	}
	tasks := mgr.List()
	if len(tasks) != 1 || tasks[0].Status != "paused" {
		t.Fatalf("paused tasks = %#v", tasks)
	}
	if err := app.ResumeDesktopBotSchedule("bot_1", id); err != nil {
		t.Fatal(err)
	}
	tasks = mgr.List()
	if len(tasks) != 1 || tasks[0].Status != "active" {
		t.Fatalf("resumed tasks = %#v", tasks)
	}
	if err := app.PauseDesktopBotSchedule("bot_2", id); err == nil || !strings.Contains(err.Error(), "no desktop bot schedule matched") {
		t.Fatalf("cross-bot pause = %v", err)
	}
}

// The host owns the clock: a refusal there is the answer, not a reason to
// touch a local copy that does not run this timer.
func TestPauseDesktopBotScheduleReportsTheHostRefusal(t *testing.T) {
	shareAccessRemoteUserOverride = "local"
	t.Cleanup(func() {
		shareAccessRemoteUserOverride = ""
		desktopBotExchangeOverride = nil
	})
	desktopBotExchangeOverride = func(_ context.Context, _ string, _ string, _ any, _ any, _ time.Duration, _ map[string]string) (int, error) {
		return 0, errDesktopSchedulesLocal
	}
	app := &App{}
	if err := app.PauseDesktopBotSchedule("bot_1", "srv-weather"); err == nil || !strings.Contains(err.Error(), "hub schedules are not configured") {
		t.Fatalf("pause = %v", err)
	}
}
