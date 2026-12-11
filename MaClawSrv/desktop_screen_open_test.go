package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func TestBashDoesNotOpenTheBotScreen(t *testing.T) {
	req := d97Env(t)
	var opens atomic.Int32
	openBotScreen = func(context.Context, agentruntime.Scope) error {
		opens.Add(1)
		return nil
	}
	calls := 0
	operateDesktopFunc = func(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
		calls++
		return "bash ok", nil
	}
	out, err := invoke(t, req, map[string]any{"action": "bash", "command": "echo hi"})
	if err != nil || !strings.Contains(out, "bash ok") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if calls != 1 || opens.Load() != 0 {
		t.Fatalf("calls=%d opens=%d, a shell must not open a screen", calls, opens.Load())
	}
	if desktopOutageWasSeen(req.Scope.RunID) {
		t.Fatal("a shell step was an outage")
	}
}

func TestOpenScreenActionOpensTheBotScreen(t *testing.T) {
	req := d97Env(t)
	var opens atomic.Int32
	openBotScreen = func(context.Context, agentruntime.Scope) error {
		opens.Add(1)
		return nil
	}
	operateDesktopFunc = operateDesktop
	out, err := invoke(t, req, map[string]any{"action": "open_screen"})
	if err != nil || !strings.Contains(out, "Screen is open") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if opens.Load() != 1 {
		t.Fatalf("opens=%d", opens.Load())
	}
	if !botScreenAlready(req.Scope.RunID) {
		t.Fatal("open_screen did not mark this run's screen")
	}
	resetBotScreens()
	req.Scope.RunID = req.Scope.RunID + "-gui"
	operateDesktopFunc = func(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
		return "opened", nil
	}
	out, err = invoke(t, req, map[string]any{"action": "bash", "command": "xdg-open /tmp/a.pdf", "needs_screen": true})
	if err != nil || !strings.Contains(out, "opened") {
		t.Fatalf("gui bash out=%q err=%v", out, err)
	}
	if opens.Load() != 2 {
		t.Fatalf("opens=%d, needs_screen must open the screen", opens.Load())
	}
}

func TestScreenOpenWaitsOutTheMemoryGate(t *testing.T) {
	req := d97Env(t)
	prev := desktopMemoryPressured
	prevWait := desktopMemoryRecheck
	prevMax := desktopMemoryWaitMax
	prevLease := desktopScreenLeaseOn
	t.Cleanup(func() {
		desktopMemoryPressured = prev
		desktopMemoryRecheck = prevWait
		desktopMemoryWaitMax = prevMax
		desktopScreenLeaseOn = prevLease
	})
	desktopScreenLeaseOn = true
	desktopMemoryRecheck = time.Millisecond
	desktopMemoryWaitMax = 5 * time.Millisecond
	desktopMemoryPressured = func(context.Context, string, string) (bool, string, error) {
		return true, desktopMemoryWaitLine, nil
	}
	var opens atomic.Int32
	openBotScreen = func(context.Context, agentruntime.Scope) error {
		opens.Add(1)
		return nil
	}
	operateDesktopFunc = func(context.Context, agentruntime.Scope, map[string]any) (string, error) {
		return "", errors.New("ran while memory was full")
	}
	_, err := invoke(t, req, map[string]any{"action": "click", "x": 1, "y": 2})
	var admit *desktop.MemoryAdmission
	if !errors.As(err, &admit) || admit.Kind() != desktop.AdmissionMemoryBusy {
		t.Fatalf("err=%v", err)
	}
	if opens.Load() != 0 {
		t.Fatalf("opens=%d, the screen opened before the memory gate", opens.Load())
	}
}

func TestBashWindowPixmapDoesNotRun(t *testing.T) {
	req := d97Env(t)
	operateDesktopFunc = operateDesktop
	_, err := invoke(t, req, map[string]any{"action": "bash", "command": "import -window 0x1a2b snake.png"})
	if err == nil || !strings.Contains(err.Error(), "action=screenshot") {
		t.Fatalf("err=%v", err)
	}
}

// A screen step needs the screen. When the desktop still reports its
// screen as closed, the step is refused with the coded BOT_SCREEN_CLOSED
// and the model is told to call action=open_screen. The container is
// replaced here so the rule is checked without a docker desktop.
func TestScreenshotBeforeOpenScreenIsRefused(t *testing.T) {
	req := d97Env(t)
	opens := 0
	openBotScreen = func(context.Context, agentruntime.Scope) error {
		opens++
		return nil
	}
	prevEnsure := desktopEnsureFn
	desktopEnsureFn = func(string) (desktopEndpoint, error) {
		return desktopEndpoint{CDP: "http://127.0.0.1:9", Display: ":9"}, nil
	}
	t.Cleanup(func() { desktopEnsureFn = prevEnsure })
	prevShot := desktopRemoteScreenshot
	desktopRemoteScreenshot = func(context.Context, string, string, string) ([]byte, error) {
		return nil, fmt.Errorf("%s: invalid desktop request: this bot's desktop is not open yet", desktopbot.CodeBotScreenClosed)
	}
	t.Cleanup(func() { desktopRemoteScreenshot = prevShot })
	operateDesktopFunc = operateDesktop
	_, err := invoke(t, req, map[string]any{"action": "screenshot"})
	if err == nil || !strings.Contains(err.Error(), "action=open_screen") || !strings.Contains(err.Error(), "BOT_SCREEN_CLOSED") {
		t.Fatalf("err=%v", err)
	}
	// The bot's own screen is opened once before its first screen step, so
	// a cold container does not fail the step with "not open yet". The
	// refusal above is the desktop still reporting the screen as closed.
	if opens != 1 {
		t.Fatalf("opens=%d", opens)
	}
}

func TestThreeBotsOpenScreensConcurrently(t *testing.T) {
	d97Env(t)
	prev := openBotScreen
	t.Cleanup(func() { openBotScreen = prev })
	var mu sync.Mutex
	seen := map[string]int{}
	started := make(chan struct{})
	openBotScreen = func(_ context.Context, scope agentruntime.Scope) error {
		<-started
		_, bot := desktop.SplitDesktopUser(scope.UserID)
		mu.Lock()
		seen[bot]++
		mu.Unlock()
		return nil
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 6)
	for _, bot := range []string{"bot_a", "bot_b", "bot_c"} {
		wg.Add(1)
		go func(bot string) {
			defer wg.Done()
			scope := agentruntime.Scope{
				TenantID: "tenant-d97",
				UserID:   desktop.BotDesktopUser("daniel", bot),
				RunID:    "run-" + bot,
			}
			errCh <- ensureBotScreen(context.Background(), scope, false)
			errCh <- ensureBotScreen(context.Background(), scope, false)
		}(bot)
	}
	time.Sleep(20 * time.Millisecond)
	close(started)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen["bot_a"] != 1 || seen["bot_b"] != 1 || seen["bot_c"] != 1 {
		t.Fatalf("opens=%v", seen)
	}
}

func TestClosedScreenIsNotAnOutageAnd4xxDoesNotWait(t *testing.T) {
	if desktopOutageFailure(errors.New(d97NotOpen)) || desktopOutageFailure(errors.New("BOT_SCREEN_CLOSED: this bot's desktop is not open yet")) {
		t.Fatal("not open yet waited as an outage")
	}
	if !desktopNonRetryableStatus(errors.New("docker service rejected the desktop request (HTTP 400): invalid desktop request: bad command")) {
		t.Fatal("a plain HTTP 400 should not be waited out")
	}
	if desktopOutageFailure(errors.New("docker service rejected the desktop request (HTTP 400): invalid desktop request: bad command")) {
		t.Fatal("HTTP 400 waited")
	}
	for _, msg := range []string{
		"docker service rejected the desktop request (HTTP 409): DESKTOP_ASLEEP",
		"docker service rejected the desktop request (HTTP 423): locked",
		"docker service rejected the desktop request (HTTP 429): slow down",
		"桌面正在唤醒，再试一次。",
	} {
		if desktopNonRetryableStatus(errors.New(msg)) {
			t.Fatalf("recoverable status treated as a hard 4xx: %s", msg)
		}
	}
	if !desktopOutageFailure(errors.New("docker service rejected the desktop request (HTTP 502): 502 Bad Gateway")) {
		t.Fatal("HTTP 502 must still be an outage")
	}
	if !desktopOutageFailure(errors.New(d97Refused)) {
		t.Fatal("connection refused must still be an outage")
	}
	// A supervisor that answers but has no session line yet is mid-boot:
	// the same warm start a refused dial waits out, even though it is a 400.
	warm := "docker service rejected the desktop request (HTTP 400): invalid desktop request: desktop supervisor returned no endpoint"
	if !desktopOutageFailure(errors.New(warm)) {
		t.Fatal("a mid-boot supervisor must be waited out")
	}
	if !desktopNonRetryableStatus(errors.New(warm)) {
		t.Fatal("a 400 stays non-retryable; the outage check orders ahead of it")
	}
}

func TestClosedScreenDoesNotOpenItself(t *testing.T) {
	req := d97Env(t)
	opens := 0
	openBotScreen = func(context.Context, agentruntime.Scope) error {
		opens++
		return nil
	}
	calls := 0
	operateDesktopFunc = func(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
		calls++
		return "", errors.New("BOT_SCREEN_CLOSED: this bot's desktop is not open yet")
	}
	_, err := invoke(t, req, map[string]any{"action": "bash", "command": "echo hi"})
	if err == nil || !strings.Contains(err.Error(), "action=open_screen") || !strings.Contains(err.Error(), "BOT_SCREEN_CLOSED") {
		t.Fatalf("err=%v", err)
	}
	if calls != 1 || opens != 0 {
		t.Fatalf("calls=%d opens=%d", calls, opens)
	}
	if desktopOutageWasSeen(req.Scope.RunID) {
		t.Fatal("the bounded retry was an outage wait")
	}
}

func TestBotScreenOpenBudgetOutlastsRedroidBoot(t *testing.T) {
	if botScreenOpenBudget < desktop.RedroidFirstBootWait || botScreenOpenBudget != desktop.RedroidOpenBudget {
		t.Fatalf("screen open budget %s, want %s over boot %s", botScreenOpenBudget, desktop.RedroidOpenBudget, desktop.RedroidFirstBootWait)
	}
	resetBotScreens()
	t.Cleanup(resetBotScreens)
	var deadline time.Time
	var has bool
	if err := doBotScreen(context.Background(), "budget-check", func(ctx context.Context) error {
		deadline, has = ctx.Deadline()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !has {
		t.Fatal("shared open has no deadline")
	}
	if remain := time.Until(deadline); remain < desktop.RedroidFirstBootWait {
		t.Fatalf("open deadline remaining %s is shorter than redroid boot %s", remain, desktop.RedroidFirstBootWait)
	}
	// The shared open calls Hub. A 2 minute client cancels Session while the
	// work context above is still inside redroidBootWait.
	t.Setenv("MACLAW_HUB_URL", "http://hub.example")
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "test-token")
	client := desktopHubClientFromEnv()
	if client == nil || client.http == nil || client.http.Timeout < desktop.RedroidFirstBootWait || client.http.Timeout != desktop.RedroidOpenBudget {
		t.Fatalf("hub client timeout %v, want %s", clientTimeout(client), desktop.RedroidOpenBudget)
	}
}

func clientTimeout(client *desktopHubClient) time.Duration {
	if client == nil || client.http == nil {
		return 0
	}
	return client.http.Timeout
}
