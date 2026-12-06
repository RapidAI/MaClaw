package botmgmt

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopRunActivityKeepsOnlyAStepPhrase(t *testing.T) {
	if desktopRunActivityText("正在输入") != "正在输入" {
		t.Fatalf("kept = %q", desktopRunActivityText("正在输入"))
	}
	if desktopRunActivityText("正在切换窗口") != "正在切换窗口" {
		t.Fatal("a window change was dropped")
	}
	for _, raw := range []string{"正在输入 secret", "正在处理", "正在一点点推进", "正在询问", "tool"} {
		if got := desktopRunActivityText(raw); got != "" {
			t.Fatalf("%q kept as %q", raw, got)
		}
	}

	svc := &Service{desktopAdmits: map[string]*desktopAdmitState{}}
	state := &desktopAdmitState{}
	svc.desktopAdmits[desktopAdmitKey("t", "u", "b", "r")] = state
	svc.rememberDesktopRunActivity(state, "正在输入")
	if got := svc.DesktopRunActivity("t", "u", "b", "r"); got != "正在输入" {
		t.Fatalf("cached = %q", got)
	}
	svc.rememberDesktopRunActivity(state, "正在输入 secret")
	if got := svc.DesktopRunActivity("t", "u", "b", "r"); got != "" {
		t.Fatalf("invalid phrase left %q", got)
	}
	svc.rememberDesktopRunActivity(state, "正在点击")
	state.mu.Lock()
	state.done = true
	state.mu.Unlock()
	if got := svc.DesktopRunActivity("t", "u", "b", "r"); got != "" {
		t.Fatalf("finished run left %q", got)
	}
	if svc.DesktopRunActivity("t", "u", "b", "missing") != "" {
		t.Fatal("a missing run returned a phrase")
	}
}

func TestDesktopBotScanReturnsPendingPopup(t *testing.T) {
	svc := &Service{desktopAdmits: map[string]*desktopAdmitState{}}
	state := &desktopAdmitState{botID: "bot_1"}
	svc.desktopAdmits[desktopAdmitKey("t", "u", "bot_1", "run_1")] = state
	svc.rememberDesktopScan(state, "请扫登录码", "to_android")
	reason, direction := svc.DesktopBotScan("t", "u", "bot_1")
	if reason != "请扫登录码" || direction != "to_android" {
		t.Fatalf("scan %q %q", reason, direction)
	}
	svc.rememberDesktopScan(state, "请扫登录码", "sideways")
	if reason, direction = svc.DesktopBotScan("t", "u", "bot_1"); reason != "" || direction != "" {
		t.Fatalf("bad direction stayed %q %q", reason, direction)
	}
	svc.rememberDesktopScan(state, "请扫登录码", "to_android")
	svc.AckDesktopBotScan("t", "u", "bot_1")
	if reason, direction = svc.DesktopBotScan("t", "u", "bot_1"); reason != "" || direction != "" {
		t.Fatalf("acked scan stayed %q %q", reason, direction)
	}
}

func TestAckDesktopScanFillsInstanceFromTheBotRecord(t *testing.T) {
	settings := &screenIdentitySettings{}
	svc := NewService(settings)
	bot := Bot{
		ID: "bot_1", Name: "phone", InstanceID: "inst_1", OwnerUserID: "alice",
		DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidPhone,
	}
	if err := svc.save(context.Background(), "tenant", record{Bots: []Bot{bot}}); err != nil {
		t.Fatal(err)
	}
	state := &desktopAdmitState{botID: "bot_1", runID: "run_1"}
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant", "alice", "bot_1", "run_1"): state,
	}
	svc.ackDesktopScanOnSrv("tenant", "alice", state)
	if state.instanceID != "inst_1" {
		t.Fatalf("ack left the instance empty: %q", state.instanceID)
	}
}
