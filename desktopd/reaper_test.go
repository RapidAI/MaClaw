package desktopd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

type reaperDocker struct {
	mu sync.Mutex

	calls []string
	// running is the inspect result. docker stop sets it false unless stopKeepsRunning.
	running          map[string]bool
	stopKeepsRunning bool
	supervisorErr    error
	stopErr          error
	busy             string
	// sessionAfterStop is the idle "running" value after the first idle query.
	sessionAfterStop bool
	idleCalls        int
	// idleOverride, when set, is the idle_seconds of every desktop. Zero keeps
	// the historical split (k1 at 7200s, k2 at 60s).
	idleOverride int
	flushErr     error
	// onFlush runs before the docker lock, while sleep still holds the user
	// lock. It is how a test announces Ensure after flush without deadlocking.
	onFlush func()
}

func (d *reaperDocker) run(_ context.Context, args ...string) (string, error) {
	joined := strings.Join(args, " ")
	if strings.Contains(joined, " flush ") && d.onFlush != nil {
		d.onFlush()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, joined)
	switch {
	case strings.HasPrefix(joined, "ps "):
		return "maclaw-desktop-k1\ttenant-a\tk1\t\nmaclaw-desktop-k2\ttenant-a\tk2\t", nil
	case strings.Contains(joined, " bots-busy"):
		if d.busy == "" {
			return `{"busy":[]}`, nil
		}
		return `{"busy":["` + d.busy + `"]}`, nil
	case strings.HasPrefix(joined, "inspect "):
		name := args[len(args)-1]
		running := "false"
		if d.running[name] {
			running = "true"
		}
		// Ensure uses the full inspectFormat and recreateReason; keep package
		// mounts ready so a concurrent Ensure during sleep does not recreate.
		if strings.Contains(joined, "maclaw.shm") || strings.Contains(joined, ".Mounts") {
			mounts := ""
			for _, pair := range [][2]string{{"tenant-a", "k1"}, {"tenant-a", "k2"}, {"tenant", "alice"}} {
				if containerName(pair[0], pair[1]) == name {
					um, err := desktop.UserMounts(pair[0], pair[1])
					if err != nil {
						return "", err
					}
					parts := make([]string, 0, len(um))
					for _, m := range um {
						parts = append(parts, m.Volume+"="+m.Target)
					}
					mounts = strings.Join(parts, " ")
					break
				}
			}
			return running + "|1g|" + mounts + "|maclaw-gui:2|maclaw-gui:2|", nil
		}
		return running, nil
	case strings.HasPrefix(joined, "stop "):
		if d.stopErr != nil {
			return "", d.stopErr
		}
		if !d.stopKeepsRunning {
			name := args[len(args)-1]
			d.running[name] = false
		}
		return "", nil
	case strings.Contains(joined, " flush "):
		if d.flushErr != nil {
			return "", d.flushErr
		}
		return "", nil
	case strings.Contains(joined, " idle "):
		d.idleCalls++
		if d.idleOverride > 0 {
			return fmt.Sprintf(`{"running":true,"idle_seconds":%d,"known":true}`, d.idleOverride), nil
		}
		key := args[len(args)-1]
		if strings.HasSuffix(key, "k2") || strings.Contains(joined, "maclaw-desktop-k2") {
			return `{"running":true,"idle_seconds":60,"known":true}`, nil
		}
		if d.idleCalls > 1 {
			return `{"running":` + boolJSON(d.sessionAfterStop) + `,"idle_seconds":7200,"known":true}`, nil
		}
		return `{"running":true,"idle_seconds":7200,"known":true}`, nil
	case strings.Contains(joined, " stop "):
		if d.supervisorErr != nil {
			return "", d.supervisorErr
		}
		return "", nil
	default:
		return "", errors.New("unexpected docker args: " + joined)
	}
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func (d *reaperDocker) count(substr string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, call := range d.calls {
		if strings.Contains(call, substr) {
			n++
		}
	}
	return n
}

func newReaperService(d *reaperDocker) *Service {
	if d.running == nil {
		d.running = map[string]bool{"maclaw-desktop-k1": true, "maclaw-desktop-k2": true}
	}
	return &Service{Run: d.run, AdvertiseHost: "dockerd.example"}
}

func TestReaperStopsOnlyIdleDesktops(t *testing.T) {
	key1, err := desktop.UserKey("tenant-a", "k1")
	if err != nil {
		t.Fatal(err)
	}
	docker := &reaperDocker{}
	svc := newReaperService(docker)
	r := &reaper{interval: time.Minute, maxIdle: time.Hour}
	r.once(context.Background(), svc)

	if docker.count(" stop "+key1) != 1 {
		t.Fatalf("supervisor stop count = %d, calls %#v", docker.count(" stop "+key1), docker.calls)
	}
	stops := 0
	docker.mu.Lock()
	for _, call := range docker.calls {
		if strings.HasPrefix(call, "stop ") && strings.Contains(call, "maclaw-desktop-k1") {
			stops++
			if !strings.Contains(call, "--time "+desktopStopGrace) {
				t.Fatalf("docker stop missing grace: %s", call)
			}
		}
		if strings.Contains(call, "maclaw-desktop-k2") && (strings.Contains(call, " stop ") || strings.HasPrefix(call, "stop ")) {
			t.Fatalf("active desktop was reaped: %s", call)
		}
	}
	docker.mu.Unlock()
	if stops != 1 {
		t.Fatalf("idle container was not docker-stopped exactly once: %d", stops)
	}
	if docker.running["maclaw-desktop-k1"] {
		t.Fatal("idle container still marked running")
	}
}

func TestReaperLogsSupervisorStopErrorAndFallsBack(t *testing.T) {
	docker := &reaperDocker{supervisorErr: errors.New("exec failed")}
	logs := captureLog(t)
	svc := newReaperService(docker)
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	text := logs.String()
	if !strings.Contains(text, "supervisor stop failed") || !strings.Contains(text, "exec failed") {
		t.Fatalf("supervisor failure was not logged:\n%s", text)
	}
	if !strings.Contains(text, "via=docker-stop") {
		t.Fatalf("successful docker stop was not confirmed:\n%s", text)
	}
	if strings.Contains(text, "reaper stop failed") {
		t.Fatalf("docker stop fallback was reported as a failure:\n%s", text)
	}
	if docker.count("stop --time") != 1 {
		t.Fatalf("docker stop count = %d", docker.count("stop --time"))
	}
}

func TestReaperSkipsDockerStopWhenContainerAlreadyDown(t *testing.T) {
	docker := &reaperDocker{running: map[string]bool{"maclaw-desktop-k1": false, "maclaw-desktop-k2": true}}
	logs := captureLog(t)
	svc := newReaperService(docker)
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	if docker.count("stop --time") != 0 {
		t.Fatalf("docker stop ran against an already-stopped container: %#v", docker.calls)
	}
	if !strings.Contains(logs.String(), "via=container-already-stopped") {
		t.Fatalf("missing confirmation:\n%s", logs.String())
	}
}

func TestReaperReportsContainerStillRunningAfterDockerStop(t *testing.T) {
	docker := &reaperDocker{stopKeepsRunning: true}
	logs := captureLog(t)
	svc := newReaperService(docker)
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	text := logs.String()
	if !strings.Contains(text, "reaper stop failed") || !strings.Contains(text, "still running after docker stop") {
		t.Fatalf("still-running container was not reported:\n%s", text)
	}
	if strings.Contains(text, "via=docker-stop") {
		t.Fatalf("claimed the container was reaped:\n%s", text)
	}
}

func TestReaperLeavesContainerWhenBotIsBusy(t *testing.T) {
	docker := &reaperDocker{busy: "bot-1", sessionAfterStop: false}
	logs := captureLog(t)
	svc := newReaperService(docker)
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	if docker.count("stop --time") != 0 {
		t.Fatalf("docker stop killed a container with a busy bot: %#v", docker.calls)
	}
	if !strings.Contains(logs.String(), "bot display is busy") {
		t.Fatalf("missing bot explanation:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "reaper stop failed") {
		t.Fatalf("busy bot was reported as a stop failure:\n%s", logs.String())
	}
}

func TestReaperErrorsWhenBusyBotSessionStaysUp(t *testing.T) {
	docker := &reaperDocker{busy: "bot-1", sessionAfterStop: true}
	logs := captureLog(t)
	svc := newReaperService(docker)
	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	if docker.count("stop --time") != 0 {
		t.Fatal("docker stop ran while a bot was busy")
	}
	if !strings.Contains(logs.String(), "reaper stop failed") || !strings.Contains(logs.String(), "still running after supervisor stop") {
		t.Fatalf("session that stayed up was not reported:\n%s", logs.String())
	}
}

func TestReaperStopsIdleRedroidContainer(t *testing.T) {
	now := time.Date(2026, 12, 27, 11, 30, 0, 0, time.UTC)
	startedOld := now.Add(-2 * time.Hour).Format(time.RFC3339Nano)
	startedFresh := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)

	var stopped []string
	svc := &Service{
		Now: func() time.Time { return now },
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			switch {
			case strings.HasPrefix(line, "ps --filter label=maclaw.tenant"):
				return "maclaw-redroid-old\ttenant\tu1::desk::bot_old\tredroid\n" +
					"maclaw-redroid-fresh\ttenant\tu1::desk::bot_fresh\tredroid\n", nil
			case strings.HasPrefix(line, "inspect --format {{.State.Running}} "):
				return "true\n", nil
			case line == "inspect --format {{.State.StartedAt}} maclaw-redroid-old":
				return startedOld + "\n", nil
			case line == "inspect --format {{.State.StartedAt}} maclaw-redroid-fresh":
				return startedFresh + "\n", nil
			case strings.HasPrefix(line, "stop "):
				stopped = append(stopped, args[len(args)-1])
				return "", nil
			}
			return "", nil
		},
	}
	svc.RunHost = svc.Run

	(&reaper{maxIdle: time.Hour}).once(context.Background(), svc)

	if len(stopped) != 1 || stopped[0] != "maclaw-redroid-old" {
		t.Fatalf("expected only maclaw-redroid-old stopped, got %v", stopped)
	}
}
