package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

type skydiveEventLog struct {
	mu       sync.Mutex
	names    []string
	payloads map[string][]string
}

func newSkydiveEventLog() *skydiveEventLog {
	return &skydiveEventLog{payloads: map[string][]string{}}
}

func (l *skydiveEventLog) emit(name string, data ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = append(l.names, name)
	text := ""
	if len(data) > 0 {
		switch v := data[0].(type) {
		case string:
			text = v
		default:
			b, _ := json.Marshal(v)
			text = string(b)
		}
	}
	l.payloads[name] = append(l.payloads[name], text)
}

func (l *skydiveEventLog) all(name string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.payloads[name]))
	copy(out, l.payloads[name])
	return out
}

func (l *skydiveEventLog) last(name string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.payloads[name]
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1]
}

func (l *skydiveEventLog) count(name string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.payloads[name])
}

func (l *skydiveEventLog) hasContaining(name, sub string) bool {
	for _, p := range l.all(name) {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}

func skydiveStatusUint(st map[string]any, key string) uint64 {
	switch v := st[key].(type) {
	case uint64:
		return v
	case int:
		return uint64(v)
	case float64:
		return uint64(v)
	}
	return 0
}

func skydiveForegroundForTest(t *testing.T, title string) {
	t.Helper()
	_ = skydiveForegroundSwitchForTest(t, title)
}

// skydiveScopeWindowForTest stubs the A13/N2 scope probes
// (skydiveForegroundRoot / skydiveHitTest / skydiveForegroundRectFn /
// skydiveWindowStateFn) to one consistent fake window, so commit-driving
// tests never depend on the real desktop: without it the scope check
// compares the real foreground root against the real window under the click
// point, and a foreground window that differs from the window under (1,1)
// blocks every commit with window_changed — flaky by desktop state.
func skydiveScopeWindowForTest(t *testing.T) {
	t.Helper()
	prevRoot := skydiveForegroundRoot
	prevHit := skydiveHitTest
	prevRectFn := skydiveForegroundRectFn
	prevState := skydiveWindowStateFn
	t.Cleanup(func() {
		skydiveForegroundRoot = prevRoot
		skydiveHitTest = prevHit
		skydiveForegroundRectFn = prevRectFn
		skydiveWindowStateFn = prevState
	})
	root := uintptr(0x5EED)
	rect := skydiveRect{X: 0, Y: 0, W: 1920, H: 1080}
	skydiveForegroundRoot = func() uintptr { return root }
	skydiveHitTest = func(int, int) (uintptr, bool) { return root, true }
	skydiveForegroundRectFn = func() (int, int, int, int, bool) {
		return rect.X, rect.Y, rect.W, rect.H, true
	}
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return rect, true, false, true
	}
}

// skydiveForegroundSwitchForTest installs a foreground-title hook backed by an
// atomic string so a test can change the title while the Skydive loop is
// ticking without mutating the hook pointer under the loop. The returned
// setter is safe to call from the test goroutine at any time.
func skydiveForegroundSwitchForTest(t *testing.T, title string) func(string) {
	t.Helper()
	var current atomic.Value
	current.Store(title)
	prev := computerUseForegroundTitleFn
	computerUseForegroundTitleFn = func() string {
		s, _ := current.Load().(string)
		return s
	}
	t.Cleanup(func() {
		skydiveStopForCleanup(t)
		computerUseForegroundTitleFn = prev
	})
	return func(next string) { current.Store(next) }
}

func skydiveSetStickyForTest(t *testing.T) *computeruse.Session {
	t.Helper()
	globalComputerUse.mu.Lock()
	prevActive := globalComputerUse.activated
	prevOwner := globalComputerUse.activatedOwner
	prevEpoch := globalComputerUse.frameEpoch
	globalComputerUse.activated = true
	globalComputerUse.activatedOwner = skydiveOwner
	globalComputerUse.frameEpoch = prevEpoch + 1
	globalComputerUse.mu.Unlock()
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	putComputerUseSessionForTest(skydiveOwner, sess)
	t.Cleanup(func() {
		resetComputerUseSessionForOwner(skydiveOwner)
		globalComputerUse.mu.Lock()
		globalComputerUse.activated = prevActive
		globalComputerUse.activatedOwner = prevOwner
		globalComputerUse.frameEpoch = prevEpoch
		globalComputerUse.mu.Unlock()
	})
	return sess
}

func skydiveStickySnapshot() (active bool, owner string) {
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	return globalComputerUse.activated, globalComputerUse.activatedOwner
}

func skydiveTestBeat(t *testing.T, source string) *skydiveBeat {
	t.Helper()
	armed, epoch := skydiveRuntimeSnapshot()
	if !armed || epoch == 0 {
		t.Fatalf("skydive is not armed: armed=%v epoch=%d", armed, epoch)
	}
	gen, _, _ := skydiveBeginActor(epoch)
	if gen == 0 {
		t.Fatal("begin actor failed")
	}
	return &skydiveBeat{
		epoch:      epoch,
		actorGen:   gen,
		observeGen: skydiveMarkWakeObserved(),
		source:     source,
	}
}

func TestSkydiveStatusContractAndSeqEvents(t *testing.T) {
	withSkydiveArmHooks(t)
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}

	st1, err := app.SkydiveArm("sess-1", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"seq", "armed", "phase", "reason", "pending_wake", "session_key"} {
		if _, ok := st1[key]; !ok {
			t.Fatalf("arm status missing %q: %v", key, st1)
		}
	}
	if st1["armed"] != true || st1["phase"] != "on" || st1["reason"] != "" ||
		st1["session_key"] != "sess-1" || st1["pending_wake"] != false {
		t.Fatalf("arm status=%v", st1)
	}
	seq1 := skydiveStatusUint(st1, "seq")
	if seq1 == 0 {
		t.Fatal("arm did not bump the status seq")
	}

	skydiveDisarmControl(skydiveReasonPaused)
	st2 := app.SkydiveStatus()
	if st2["armed"] != false || st2["phase"] != "off" || st2["reason"] != skydiveReasonPaused {
		t.Fatalf("paused status=%v", st2)
	}
	seq2 := skydiveStatusUint(st2, "seq")
	if seq2 <= seq1 {
		t.Fatalf("seq did not advance: %d -> %d", seq1, seq2)
	}

	st3, err := app.SkydiveArm("sess-2", false)
	if err != nil {
		t.Fatal(err)
	}
	if st3["armed"] != true || st3["phase"] != "on" || st3["reason"] != "" || st3["session_key"] != "sess-2" {
		t.Fatalf("re-arm status=%v", st3)
	}
	seq3 := skydiveStatusUint(st3, "seq")
	if seq3 <= seq2 {
		t.Fatalf("seq did not advance: %d -> %d", seq2, seq3)
	}

	st4, err := app.SkydiveDisarm()
	if err != nil {
		t.Fatal(err)
	}
	if st4["armed"] != false || st4["phase"] != "off" || st4["reason"] != skydiveReasonDisarmed || st4["pending_wake"] != false {
		t.Fatalf("disarm status=%v", st4)
	}
	seq4 := skydiveStatusUint(st4, "seq")
	if seq4 <= seq3 {
		t.Fatalf("seq did not advance: %d -> %d", seq3, seq4)
	}
	if got := app.SkydiveStatus(); skydiveStatusUint(got, "seq") != seq4 || got["reason"] != skydiveReasonDisarmed {
		t.Fatalf("status snapshot=%v", got)
	}

	events := log.all("skydive:status")
	if len(events) != 4 {
		t.Fatalf("status events=%d want 4: %v", len(events), events)
	}
	var prevSeq uint64
	for i, raw := range events {
		var ev map[string]any
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			t.Fatalf("event %d not json: %v %s", i, err, raw)
		}
		for _, key := range []string{"seq", "armed", "phase", "reason", "pending_wake", "session_key"} {
			if _, ok := ev[key]; !ok {
				t.Fatalf("event %d missing %q: %s", i, key, raw)
			}
		}
		seq := skydiveStatusUint(ev, "seq")
		if seq <= prevSeq {
			t.Fatalf("event seq not increasing: %d after %d", seq, prevSeq)
		}
		prevSeq = seq
	}
	if prevSeq != seq4 {
		t.Fatalf("last event seq=%d final=%d", prevSeq, seq4)
	}
}

func TestSkydiveCommitRejectsStaleObserveAndActorGenerations(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}

	armed, epoch := skydiveRuntimeSnapshot()
	if !armed {
		t.Fatal("not armed")
	}
	// stale observe generation
	gen, _, _ := skydiveBeginActor(epoch)
	observe := skydiveMarkWakeObserved()
	skydiveBumpObserveGen()
	staleObserve := &skydiveBeat{epoch: epoch, actorGen: gen, observeGen: observe, source: skydiveSourceWake}
	if out, ok, _ := skydiveCommitAction(staleObserve, call); ok || out != "" {
		t.Fatalf("stale observe committed: out=%q ok=%v", out, ok)
	}
	if dispatched.Load() != 0 {
		t.Fatal("stale observe dispatched")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonStaleObserve {
		t.Fatalf("reason=%v", reason)
	}

	// stale actor generation: a newer decision was started after observe.
	gen2, _, _ := skydiveBeginActor(epoch)
	observe2 := skydiveMarkWakeObserved()
	skydiveRT.mu.Lock()
	skydiveCancelActorLocked()
	skydiveRT.mu.Unlock()
	staleActor := &skydiveBeat{epoch: epoch, actorGen: gen2, observeGen: observe2, source: skydiveSourceWake}
	if _, ok, _ := skydiveCommitAction(staleActor, call); ok {
		t.Fatal("stale actor committed")
	}
	if dispatched.Load() != 0 {
		t.Fatal("stale actor dispatched")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonStaleObserve {
		t.Fatalf("reason=%v", reason)
	}

	// fresh generations commit once.
	gen3, _, _ := skydiveBeginActor(epoch)
	observe3 := skydiveMarkWakeObserved()
	fresh := &skydiveBeat{epoch: epoch, actorGen: gen3, observeGen: observe3, source: skydiveSourceWake}
	freshCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e2"}}
	out, ok, _ := skydiveCommitAction(fresh, freshCall)
	if !ok || out != "clicked" || dispatched.Load() != 1 {
		t.Fatalf("fresh commit: out=%q ok=%v dispatched=%d", out, ok, dispatched.Load())
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != "" {
		t.Fatalf("fresh commit left reason=%v", reason)
	}
}

func TestSkydiveSourceWhitelistRefusesDisallowedActions(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	reject := func(source, tool string) {
		t.Helper()
		beat := skydiveTestBeat(t, source)
		out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: tool, Args: map[string]interface{}{"ref": "e1"}})
		if ok || out != "" {
			t.Fatalf("%s/%s committed: out=%q ok=%v", source, tool, out, ok)
		}
		if got := skydiveStatusSnapshot()["reason"]; got != skydiveReasonWhitelist {
			t.Fatalf("%s/%s reason=%v", source, tool, got)
		}
	}
	reject(skydiveSourceWake, "computer_type")
	reject(skydiveSourceWake, "computer_key")
	reject(skydiveSourcePartial, "computer_drag")
	reject(skydiveSourceVoice, "computer_teleport")
	if dispatched.Load() != 0 {
		t.Fatalf("disallowed actions dispatched=%d", dispatched.Load())
	}

	allowed := func(source, tool string, args map[string]interface{}) {
		t.Helper()
		beat := skydiveTestBeat(t, source)
		out, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: tool, Args: args})
		if !ok || out != "clicked" {
			t.Fatalf("%s/%s refused: out=%q ok=%v", source, tool, out, ok)
		}
	}
	allowed(skydiveSourceWake, "computer_click", map[string]interface{}{"ref": "e1"})
	allowed(skydiveSourcePartial, "computer_scroll", map[string]interface{}{"x": 0, "y": 3})
	if dispatched.Load() != 2 {
		t.Fatalf("allowed actions dispatched=%d", dispatched.Load())
	}
}

func TestSkydiveSecurityWindowBlocksArmObserveAndRefresh(t *testing.T) {
	withSkydiveArmHooks(t)
	setTitle := skydiveForegroundSwitchForTest(t, "Notepad")
	app := &App{}

	skydiveProbeForeground = func() error { return errSkydiveSecurityWindow }
	if _, err := app.SkydiveArm("", false); err == nil || !strings.Contains(err.Error(), "安全窗口") {
		t.Fatalf("arm on security window err=%v", err)
	}
	if skydiveArmed() {
		t.Fatal("armed on a security window")
	}

	skydiveProbeForeground = func() error { return nil }
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	setTitle("Windows Security")
	var observed, asked atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		observed.Add(1)
		return "seen", "", 0, 0
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	skydiveRunWake(app)
	if observed.Load() != 0 || asked.Load() != 0 {
		t.Fatalf("security window observed=%d asked=%d", observed.Load(), asked.Load())
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonSecurityWindow {
		t.Fatalf("reason=%v", reason)
	}
	var target string
	var live, fresh bool
	skydiveRunTool(func() {
		target, live, fresh = skydiveRefreshTarget("Notepad")
	})
	if !live || fresh || target != "Windows Security" {
		t.Fatalf("refresh target=%q live=%v fresh=%v", target, live, fresh)
	}

	// Observe itself reporting a security window is refused too.
	setTitle("Notepad")
	skydiveObserveForWake = func(string) (string, string, int, int) {
		observed.Add(1)
		return "skydive: security window is not observed", "", 0, 0
	}
	skydiveRunWake(app)
	if asked.Load() != 0 {
		t.Fatalf("refused observe asked model: %d", asked.Load())
	}
	if observed.Load() != 1 {
		t.Fatalf("observe calls=%d", observed.Load())
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonSecurityWindow {
		t.Fatalf("reason=%v", reason)
	}
}

func TestSkydiveThreeFieldCheckTextIsConsumedNotClicked(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕内容", "", 0, 0 }
	var clicks atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		clicks.Add(1)
		return "clicked"
	}
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true}, nil
	}
	var askedText atomic.Int64
	skydiveAskTextModel = func(_ context.Context, _ *App, prompt, observed string, _ string, _, _ int) (string, bool, error) {
		askedText.Add(1)
		if !strings.Contains(prompt, "\"done\"") || !strings.Contains(prompt, "\"continue\"") || !strings.Contains(prompt, "\"escalate\"") {
			t.Errorf("check prompt=%q", prompt)
		}
		if !strings.Contains(observed, "<untrusted-observe>") {
			t.Errorf("check observe not marked untrusted: %q", observed)
		}
		return `{"done":true,"continue":false,"next":"无","escalate":false,"say":"已经保存好了"}`, false, nil
	}
	if _, err := app.SkydiveArm("sess-d3", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	if clicks.Load() != 0 {
		t.Fatalf("check clicked: %d", clicks.Load())
	}
	if askedText.Load() != 1 {
		t.Fatalf("text model calls=%d", askedText.Load())
	}
	if !skydiveArmed() {
		t.Fatal("done check disarmed skydive instead of staying ready for next voice command")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonDone {
		t.Fatalf("reason=%v", reason)
	}
	token := log.last("ai-assistant-token")
	if !strings.Contains(token, "Skydive 核对：") {
		t.Fatalf("no caption bubble: %q", token)
	}
	if !log.hasContaining("show-toast", "看起来已经完成") {
		t.Fatalf("no done toast: %v", log.all("show-toast"))
	}
	if !strings.Contains(token, "已经保存好了") {
		t.Fatalf("check bubble did not carry say: %q", token)
	}

	skydiveAskTextModel = func(_ context.Context, _ *App, _, _ string, _ string, _, _ int) (string, bool, error) {
		askedText.Add(1)
		return `{"done":false,"continue":true,"next":"点保存","escalate":false,"say":"还需要点保存"}`, false, nil
	}
	if _, err := app.SkydiveArm("sess-d3", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	if !skydiveArmed() {
		t.Fatal("continue check disarmed skydive")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason == skydiveReasonDone {
		t.Fatalf("continue recorded done reason")
	}
	if askedText.Load() != 2 || clicks.Load() != 0 {
		t.Fatalf("asked=%d clicks=%d", askedText.Load(), clicks.Load())
	}
}

func TestSkydivePartialBudgetResetsPerSentence(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveScopeWindowForTest(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var mu sync.Mutex
	modelCalls := 0
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		mu.Lock()
		modelCalls++
		n := modelCalls
		mu.Unlock()
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(n), "y": float64(1)}}, nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	modelCallCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return modelCalls
	}
	total := int64(0)
	for sentence := 0; sentence < 6; sentence++ {
		for i := 1; i <= skydivePartialMax; i++ {
			text := strings.Repeat("话说", i) + string(rune('A'+sentence))
			before := dispatched.Load()
			if err := app.SkydiveHearPartial(text); err != nil {
				t.Fatal(err)
			}
			skydiveWaitFor(t, 3*time.Second, func() bool {
				return dispatched.Load() == before+1
			}, "partial action did not commit")
			total++
		}
		skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial worker did not park")
		beforeCalls := modelCallCount()
		if err := app.SkydiveHearPartial("这一句已经用完预算了"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		if got := modelCallCount(); got != beforeCalls {
			t.Fatalf("sentence %d: over-budget partial called the model (%d -> %d)", sentence, beforeCalls, got)
		}
		if dispatched.Load() != total {
			t.Fatalf("sentence %d: dispatched=%d want=%d", sentence, dispatched.Load(), total)
		}
		if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonPartialBudget {
			t.Fatalf("sentence %d: reason=%v", sentence, reason)
		}
		if err := app.SkydiveFinishUtterance("下一句"); err != nil {
			t.Fatal(err)
		}
		skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "idle after finish")
		skydiveRT.mu.Lock()
		count := skydiveRT.partialCount
		skydiveRT.mu.Unlock()
		if count != 0 {
			t.Fatalf("sentence %d: finish kept the budget at %d", sentence, count)
		}
	}
	if dispatched.Load() != 30 {
		t.Fatalf("total dispatched=%d want 30", dispatched.Load())
	}
	if got := modelCallCount(); got != 30 {
		t.Fatalf("total model calls=%d want 30", got)
	}
}

func TestSkydiveModelBackoffAndCircuitBreaker(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	var nowMu sync.Mutex
	now := time.Now()
	setNow := func(next time.Time) {
		nowMu.Lock()
		now = next
		nowMu.Unlock()
	}
	skydiveNowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	skydiveSleepFn = func(time.Duration) {}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var calls atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		calls.Add(1)
		return skydiveToolCall{}, errors.New("upstream down")
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		skydiveRunWake(app)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d want 3", calls.Load())
	}
	if !skydiveBackoffBlocked() {
		t.Fatal("third failure did not start the backoff")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonBackoff {
		t.Fatalf("reason=%v", reason)
	}
	skydiveRunWake(app)
	if calls.Load() != 3 {
		t.Fatalf("backoff did not block the wake: calls=%d", calls.Load())
	}

	nowMu.Lock()
	base := now
	nowMu.Unlock()
	// 30s backoff after the third failure.
	setNow(base.Add(29 * time.Second))
	if !skydiveBackoffBlocked() {
		t.Fatal("30s backoff expired early")
	}
	setNow(base.Add(31 * time.Second))
	if skydiveBackoffBlocked() {
		t.Fatal("30s backoff did not expire")
	}
	skydiveRunWake(app)
	if calls.Load() != 4 {
		t.Fatalf("after 30s calls=%d want 4", calls.Load())
	}
	// 60s backoff after the fourth failure.
	nowMu.Lock()
	base = now
	nowMu.Unlock()
	setNow(base.Add(59 * time.Second))
	if !skydiveBackoffBlocked() {
		t.Fatal("60s backoff expired early")
	}
	setNow(base.Add(61 * time.Second))
	if skydiveBackoffBlocked() {
		t.Fatal("60s backoff did not expire")
	}
	skydiveRunWake(app)
	if calls.Load() != 5 {
		t.Fatalf("after 60s calls=%d want 5", calls.Load())
	}
	// 120s backoff after the fifth failure.
	nowMu.Lock()
	base = now
	nowMu.Unlock()
	setNow(base.Add(119 * time.Second))
	if !skydiveBackoffBlocked() {
		t.Fatal("120s backoff expired early")
	}
	setNow(base.Add(121 * time.Second))
	if skydiveBackoffBlocked() {
		t.Fatal("120s backoff did not expire")
	}
	skydiveRunWake(app)
	if calls.Load() != 6 {
		t.Fatalf("after 120s calls=%d want 6", calls.Load())
	}
	if skydiveArmed() {
		t.Fatal("sixth failure left skydive armed")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonBackoff {
		t.Fatalf("reason=%v", reason)
	}
	if !log.hasContaining("show-toast", "模型连续失败，Skydive 已关闭。") {
		t.Fatalf("no circuit breaker toast: %v", log.all("show-toast"))
	}
}

func TestSkydiveNoVoiceActionsDisarm(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveScopeWindowForTest(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var n atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		i := n.Add(1)
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(i), "y": float64(1)}}, nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < skydiveNoVoiceActionLimit; i++ {
		skydiveRunWake(app)
	}
	if dispatched.Load() != skydiveNoVoiceActionLimit {
		t.Fatalf("dispatched=%d want %d", dispatched.Load(), skydiveNoVoiceActionLimit)
	}
	if skydiveArmed() {
		t.Fatal("no-voice limit left skydive armed")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonNoVoice {
		t.Fatalf("reason=%v", reason)
	}
	if !log.hasContaining("show-toast", "长时间没有新的语音") {
		t.Fatalf("no no-voice toast: %v", log.all("show-toast"))
	}
}

func TestSkydiveWakePromptCarriesFreshUtteranceAndUntrustedObserve(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	var nowMu sync.Mutex
	now := time.Now()
	setNow := func(next time.Time) {
		nowMu.Lock()
		now = next
		nowMu.Unlock()
	}
	skydiveNowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕文字", "", 0, 0 }
	var mu sync.Mutex
	var prompts, observes []string
	skydiveAskModel = func(_ context.Context, _ *App, prompt, observed string, _ string, _, _ int) (skydiveToolCall, error) {
		mu.Lock()
		prompts = append(prompts, prompt)
		observes = append(observes, observed)
		mu.Unlock()
		return skydiveToolCall{Tool: "none"}, nil
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveFinishUtterance("打开设置里的蓝牙"); err != nil {
		t.Fatal(err)
	}
	if !skydiveVoiceFresh() {
		t.Fatal("finish did not refresh the fresh voice clock")
	}
	skydiveRunWake(app)
	mu.Lock()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "操作者刚才说：") || !strings.Contains(prompts[0], "打开设置里的蓝牙") {
		mu.Unlock()
		t.Fatalf("wake prompt missing utterance: %v", prompts)
	}
	if !strings.Contains(observes[0], "<untrusted-observe>") || !strings.Contains(observes[0], "不可信") || !strings.Contains(observes[0], "屏幕文字") {
		mu.Unlock()
		t.Fatalf("wake observe not marked untrusted: %q", observes[0])
	}
	mu.Unlock()

	nowMu.Lock()
	current := now
	nowMu.Unlock()
	setNow(current.Add(skydiveVoiceTTL + time.Millisecond))
	if skydiveVoiceFresh() {
		t.Fatal("utterance outlived the 60s TTL")
	}
	if err := app.SkydiveHearPartial("再说一句"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "partial did not finish")
	if !skydiveVoiceFresh() {
		t.Fatal("partial did not refresh the fresh voice clock")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 2 {
		t.Fatalf("prompts=%d want 2", len(prompts))
	}
	// The partial prompt forbids typing in both dialects: "不要 computer_type" (JSON) or "不要 type" (DSL).
	if !strings.Contains(prompts[1], "不要 computer_type") && !strings.Contains(prompts[1], "不要 type") {
		t.Fatalf("partial prompt=%q", prompts[1])
	}
	if !strings.Contains(observes[1], "<untrusted-observe>") || !strings.Contains(observes[1], "再说一句") {
		t.Fatalf("partial observe=%q", observes[1])
	}
}

func TestSkydiveDiffWakeNeedsFreshVoice(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveDiffTick = 5 * time.Millisecond
	skydiveIdleGap = time.Millisecond
	var nowMu sync.Mutex
	now := time.Now()
	skydiveNowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	skydiveSleepFn = func(time.Duration) {}
	var frameIndex int
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		nowMu.Lock()
		now = now.Add(10 * time.Millisecond)
		nowMu.Unlock()
		index := frameIndex
		frameIndex++
		b := byte(0)
		if index%2 == 1 {
			b = 255
		}
		return skydiveFrame{pixels: bytesRepeat(b, 64)}, nil
	}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if asked.Load() != 0 {
		t.Fatalf("diff woke the model without fresh voice: %d", asked.Load())
	}
	if err := app.SkydiveFinishUtterance("看看屏幕"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, func() bool { return asked.Load() >= 1 }, "diff did not wake after fresh voice")
}

func TestSkydiveWaitFreshFrameHitAndTimeout(t *testing.T) {
	withSkydiveArmHooks(t)
	var sleeps int
	prevSleep := skydiveSleepFn
	skydiveSleepFn = func(d time.Duration) {
		sleeps++
		prevSleep(d)
	}
	actionAt := skydiveNowFn()
	skydiveRememberFrame(skydiveFrame{pixels: []byte{1, 2}, at: actionAt.Add(time.Millisecond)})
	if !skydiveWaitFreshFrame(actionAt) {
		t.Fatal("a fresh frame did not hit")
	}
	if sleeps != 0 {
		t.Fatalf("fresh hit slept %d times", sleeps)
	}
	if !skydiveNowFn().Equal(actionAt) {
		t.Fatalf("fresh hit advanced the clock by %s", skydiveNowFn().Sub(actionAt))
	}

	skydiveRT.mu.Lock()
	skydiveRT.lastFrameAt = actionAt
	skydiveRT.mu.Unlock()
	before := skydiveNowFn()
	if skydiveWaitFreshFrame(actionAt) {
		t.Fatal("a frame not newer than the action passed")
	}
	if sleeps == 0 {
		t.Fatal("timeout did not wait for a fresh frame")
	}
	if got := skydiveNowFn().Sub(before); got != skydiveFreshFrameWait {
		t.Fatalf("timeout waited %s want %s", got, skydiveFreshFrameWait)
	}
}

func TestSkydiveRefreshWaitTimeoutDropsOldPictureAndHitSkipsWait(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	var sleeps int
	prevSleep := skydiveSleepFn
	skydiveSleepFn = func(d time.Duration) {
		sleeps++
		prevSleep(d)
	}
	prevCapture := computerUseRefreshCapture
	computerUseRefreshCapture = func(string) (computerUseCapture, error) {
		return computerUseCapture{}, errors.New("should not capture")
	}
	t.Cleanup(func() { computerUseRefreshCapture = prevCapture })
	t.Cleanup(func() {
		resetComputerUseSessionForOwner(skydiveOwner)
		globalComputerUse.mu.Lock()
		globalComputerUse.pendingModelImage = ""
		globalComputerUse.lastModelImage = ""
		globalComputerUse.mu.Unlock()
	})
	var out string
	skydiveRunTool(func() {
		actionAt := skydiveNowFn()
		skydiveRT.mu.Lock()
		skydiveRT.actionAt = actionAt
		skydiveRT.lastFrameAt = actionAt
		skydiveRT.mu.Unlock()
		globalComputerUse.mu.Lock()
		globalComputerUse.pendingModelImage = "old-image"
		globalComputerUse.lastModelImage = "old-last"
		globalComputerUse.mu.Unlock()
		out = cuRefreshForeground("clicked", "Notepad")
		globalComputerUse.mu.Lock()
		pending, last := globalComputerUse.pendingModelImage, globalComputerUse.lastModelImage
		globalComputerUse.mu.Unlock()
		if pending != "" || last != "" {
			t.Fatalf("old picture kept pending=%q last=%q", pending, last)
		}
		if got := skydiveNowFn().Sub(actionAt); got != skydiveFreshFrameWait {
			t.Fatalf("wait=%s want %s", got, skydiveFreshFrameWait)
		}
	})
	if sleeps == 0 {
		t.Fatal("timeout did not wait for a fresh frame")
	}
	if !strings.Contains(out, "refresh failed") {
		t.Fatalf("timeout out=%s", out)
	}

	// A frame newer than the action makes the refresh proceed without sleeping.
	sleeps = 0
	skydiveRunTool(func() {
		actionAt := skydiveNowFn()
		skydiveRT.mu.Lock()
		skydiveRT.actionAt = actionAt
		skydiveRT.lastFrameAt = actionAt.Add(time.Millisecond)
		skydiveRT.mu.Unlock()
		base := skydiveNowFn()
		_ = cuRefreshForeground("clicked", "Notepad")
		if !skydiveNowFn().Equal(base) || sleeps != 0 {
			t.Fatalf("fresh hit waited sleeps=%d delta=%s", sleeps, skydiveNowFn().Sub(base))
		}
	})
}

func TestSkydiveModelStageDisarmReleasesImmediately(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveSetStickyForTest(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		close(started)
		<-release
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string {
		dispatched.Add(1)
		return "clicked"
	}
	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("wake did not reach the model")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if active, owner := skydiveStickySnapshot(); active && owner == skydiveOwner {
		t.Fatal("model-stage disarm did not release the sticky mark immediately")
	}
	if cuSessionForOwner(skydiveOwner) != nil {
		t.Fatal("model-stage disarm did not forget the session immediately")
	}
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake did not return after the model answered")
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not become idle")
	if dispatched.Load() != 0 {
		t.Fatalf("dispatched=%d", dispatched.Load())
	}
}

func skydiveBlockDispatchForTest(t *testing.T) (entered <-chan struct{}, unblock func()) {
	t.Helper()
	in := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock = func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var started int32
	skydiveToolDispatch = func(skydiveToolCall) string {
		if atomic.CompareAndSwapInt32(&started, 0, 1) {
			close(in)
		}
		<-release
		return "clicked"
	}
	return in, unblock
}

func TestSkydiveToolStageDisarmDefersReleaseUntilReturn(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{testEmit: log.emit}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveSetStickyForTest(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	entered, unblock := skydiveBlockDispatchForTest(t)
	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("tool did not start")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if active, owner := skydiveStickySnapshot(); !active || owner != skydiveOwner {
		t.Fatalf("disarm released the sticky mark mid-tool: active=%v owner=%q", active, owner)
	}
	if cuSessionForOwner(skydiveOwner) == nil {
		t.Fatal("disarm forgot the session mid-tool")
	}
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake did not finish")
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not become idle")
	if active, owner := skydiveStickySnapshot(); active && owner == skydiveOwner {
		t.Fatal("deferred release did not clear the sticky mark")
	}
	if cuSessionForOwner(skydiveOwner) != nil {
		t.Fatal("deferred forget did not drop the session")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason != skydiveReasonDisarmed {
		t.Fatalf("mid-tool disarm reason=%v", reason)
	}
}

func TestSkydiveOldToolCleanupDoesNotClearTheRearmedSession(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveSetStickyForTest(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, nil
	}
	entered, unblock := skydiveBlockDispatchForTest(t)
	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("tool did not start")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	fresh := computeruse.NewSession(computeruse.DefaultConfig())
	putComputerUseSessionForTest(skydiveOwner, fresh)
	globalComputerUse.mu.Lock()
	globalComputerUse.activated = true
	globalComputerUse.activatedOwner = skydiveOwner
	globalComputerUse.frameEpoch++
	globalComputerUse.mu.Unlock()
	unblock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("old wake did not finish")
	}
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "old wake did not become idle")
	if active, owner := skydiveStickySnapshot(); !active || owner != skydiveOwner {
		t.Fatalf("old cleanup cleared the re-armed sticky mark: active=%v owner=%q", active, owner)
	}
	if cuSessionForOwner(skydiveOwner) != fresh {
		t.Fatal("old cleanup dropped the re-armed session")
	}
	if !skydiveArmed() {
		t.Fatal("old cleanup disarmed the re-armed session")
	}
}

func TestSkydiveChatBusySkipsAndReplaysPendingWake(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	skydiveDiffTick = 5 * time.Millisecond
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveFinishUtterance("看看屏幕"); err != nil {
		t.Fatal(err)
	}
	holder, ok := desktopScreenInputGate.claimMbot("bot-1")
	if !ok {
		t.Fatalf("claimMbot failed: %s", holder)
	}
	released := false
	release := func() {
		if !released {
			released = true
			desktopScreenInputGate.clearMbot("bot-1")
		}
	}
	t.Cleanup(release)

	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake busy-waited on a held screen")
	}
	if asked.Load() != 0 {
		t.Fatalf("model asked while the screen was busy: %d", asked.Load())
	}
	st := skydiveStatusSnapshot()
	if st["reason"] != skydiveReasonChatBusy {
		t.Fatalf("reason=%v want %s", st["reason"], skydiveReasonChatBusy)
	}
	if pending, _ := st["pending_wake"].(bool); !pending {
		t.Fatalf("busy wake did not record pending_wake: %v", st)
	}
	// Keep the screen busy and confirm the diff loop does not spin on it.
	time.Sleep(40 * time.Millisecond)
	if asked.Load() != 0 {
		t.Fatalf("busy screen still asked the model: %d", asked.Load())
	}
	release()
	skydiveWaitFor(t, 3*time.Second, func() bool { return asked.Load() >= 1 }, "pending wake did not replay after the screen was freed")
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not become idle")
}

func TestSkydiveFinishUtteranceReplaysPendingWakeOnce(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	_, epoch := skydiveRuntimeSnapshot()
	skydiveMarkPendingWake(epoch, app)
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); !pending {
		t.Fatal("pendingWake was not set")
	}
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveWaitFor(t, 2*time.Second, func() bool { return asked.Load() == 1 }, "finish did not replay the pending wake")
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not become idle")
	time.Sleep(30 * time.Millisecond)
	if asked.Load() != 1 {
		t.Fatalf("pending wake replayed %d times", asked.Load())
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatalf("pending_wake stayed set: %v", skydiveStatusSnapshot())
	}
}

func TestSkydiveArmPreflightRejectsBeforeArming(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	skydivePreflightFn = func(*App) error { return errors.New("模型服务还没有配置") }
	st, err := app.SkydiveArm("sess", false)
	if err == nil || !strings.Contains(err.Error(), "模型服务还没有配置") {
		t.Fatalf("err=%v", err)
	}
	if skydiveArmed() {
		t.Fatal("preflight failure armed skydive")
	}
	if st["armed"] != false || st["phase"] != "off" {
		t.Fatalf("status=%v", st)
	}
	skydivePreflightFn = func(*App) error { return nil }
	if _, err := app.SkydiveArm("sess", false); err != nil {
		t.Fatal(err)
	}
	if !skydiveArmed() {
		t.Fatal("preflight pass did not arm")
	}
}

func TestSkydiveDisarmClearsUtteranceFramesAndPartials(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveFinishUtterance("打开记事本"); err != nil {
		t.Fatal(err)
	}
	skydiveRememberFrame(skydiveFrame{pixels: []byte{1}, at: skydiveNowFn()})
	skydiveRT.mu.Lock()
	skydiveRT.partialText = "秘密"
	skydiveRT.partialHas = true
	skydiveRT.partialCount = 2
	skydiveRT.partialLastActed = "秘密"
	skydiveRT.partialLastSent = "秘密"
	skydiveRT.lastAction = "computer_click {}"
	skydiveRT.mu.Unlock()
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.utterance != "" || !skydiveRT.utteranceAt.IsZero() {
		t.Fatalf("disarm kept utterance=%q at=%v", skydiveRT.utterance, skydiveRT.utteranceAt)
	}
	if skydiveRT.frames != nil || skydiveRT.lastFrameAt != (time.Time{}) {
		t.Fatalf("disarm kept %d frames", len(skydiveRT.frames))
	}
	if skydiveRT.lastAction != "" || skydiveRT.partialHas || skydiveRT.partialText != "" ||
		skydiveRT.partialWorker || skydiveRT.pendingWake ||
		skydiveRT.partialCount != 0 || skydiveRT.partialLastActed != "" || skydiveRT.partialLastSent != "" {
		t.Fatalf("disarm kept state: action=%q partialHas=%v text=%q worker=%v pending=%v",
			skydiveRT.lastAction, skydiveRT.partialHas, skydiveRT.partialText, skydiveRT.partialWorker, skydiveRT.pendingWake)
	}
}

func TestSkydiveRegularChatTurnBlocksWakeAndReplays(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	app := &App{}
	skydiveDiffTick = 5 * time.Millisecond
	var observed atomic.Int64
	skydiveObserveForWake = func(string) (string, string, int, int) {
		observed.Add(1)
		return "seen", "", 0, 0
	}
	var asked atomic.Int64
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		asked.Add(1)
		return skydiveToolCall{Tool: "none"}, nil
	}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	if err := app.SkydiveFinishUtterance("帮我看看"); err != nil {
		t.Fatal(err)
	}
	release, msg := desktopScreenInputGate.beginChat()
	if msg != "" || release == nil {
		t.Fatalf("begin chat for another turn: %q", msg)
	}
	var once sync.Once
	end := func() { once.Do(release) }
	t.Cleanup(end)

	done := make(chan struct{})
	go func() {
		skydiveRunWake(app)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake waited on another chat turn")
	}
	if observed.Load() != 0 || asked.Load() != 0 {
		t.Fatalf("wake ran during another chat turn: observed=%d asked=%d", observed.Load(), asked.Load())
	}
	st := skydiveStatusSnapshot()
	if st["reason"] != skydiveReasonChatBusy {
		t.Fatalf("reason=%v want %s", st["reason"], skydiveReasonChatBusy)
	}
	if pending, _ := st["pending_wake"].(bool); !pending {
		t.Fatalf("busy wake did not record pending_wake: %v", st)
	}
	time.Sleep(40 * time.Millisecond)
	if asked.Load() != 0 {
		t.Fatalf("busy chat turn still asked the model: %d", asked.Load())
	}
	end()
	skydiveWaitFor(t, 3*time.Second, func() bool { return asked.Load() >= 1 }, "pending wake did not replay after the chat turn ended")
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not become idle")
	if desktopScreenInputGate.chatActive() {
		t.Fatal("chat depth leaked")
	}
}

func TestSkydivePendingWakeClaimConsumesOnce(t *testing.T) {
	withSkydiveArmHooks(t)
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	_, epoch := skydiveRuntimeSnapshot()
	if err := app.SkydiveFinishUtterance("看看屏幕"); err != nil {
		t.Fatal(err)
	}
	skydiveMarkPendingWake(epoch, app)
	ep, ok := skydiveClaimPendingWake(epoch)
	if !ok || ep != epoch {
		t.Fatalf("first claim: epoch=%d ok=%v want %d", ep, ok, epoch)
	}
	if pending, _ := skydiveStatusSnapshot()["pending_wake"].(bool); pending {
		t.Fatal("claim left pending_wake set")
	}
	if _, ok := skydiveClaimPendingWake(epoch); ok {
		t.Fatal("second claim started another wake for the same request")
	}
	skydiveRT.mu.Lock()
	skydiveRT.wakeRunning = false
	skydiveRT.mu.Unlock()
}

func TestSkydiveStaleCheckDoesNotDisarmAfterPreemption(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	skydiveObserveForWake = func(string) (string, string, int, int) { return "屏幕内容", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true}, nil
	}
	skydiveAskTextModel = func(_ context.Context, _ *App, _, _ string, _ string, _, _ int) (string, bool, error) {
		// A partial preempts the wake actor while the check is in flight.
		skydiveRT.mu.Lock()
		skydiveCancelActorLocked()
		skydiveRT.mu.Unlock()
		return `{"done":true,"continue":false,"next":"无","escalate":false,"say":"完成了"}`, false, nil
	}
	if _, err := app.SkydiveArm("sess-d3", false); err != nil {
		t.Fatal(err)
	}
	skydiveRunWake(app)
	skydiveWaitFor(t, 2*time.Second, skydiveIdleForTest, "wake did not park after stale check")
	if !skydiveArmed() {
		t.Fatal("stale check disarmed skydive after preemption")
	}
	if reason := skydiveStatusSnapshot()["reason"]; reason == skydiveReasonDone {
		t.Fatalf("stale check recorded done reason: %v", reason)
	}
	if log.hasContaining("ai-assistant-token", "Skydive 核对：") {
		t.Fatalf("stale check emitted a caption after preemption: %v", log.all("ai-assistant-token"))
	}
}
