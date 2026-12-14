package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// withRemoteCodingReadySeams installs the readiness test seams and restores
// them when the test ends.
func withRemoteCodingReadySeams(t *testing.T, alive, transport bool) {
	t.Helper()
	oldAlive := remoteCodingSessionAliveFunc
	oldTransport := remoteCodingTransportLiveFunc
	oldProbe := remoteCodingReadyProbeFunc
	remoteCodingSessionAliveFunc = func(string) bool { return alive }
	remoteCodingTransportLiveFunc = func(string) bool { return transport }
	remoteCodingReadyProbeFunc = func(string) error { return nil }
	t.Cleanup(func() {
		remoteCodingSessionAliveFunc = oldAlive
		remoteCodingTransportLiveFunc = oldTransport
		remoteCodingReadyProbeFunc = oldProbe
	})
}

func TestRemoteCodingReadyStateNeedsASession(t *testing.T) {
	withRemoteCodingReadySeams(t, true, true)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	state := h.remoteCodingReadyState(userID)
	if state.Ready {
		t.Fatal("a task without an SSH session must not be ready")
	}
	if !state.NeedsReconnect {
		t.Fatalf("state = %+v, want a reconnect", state)
	}
	if state.Message == "" {
		t.Fatal("a not-ready state must explain itself")
	}
}

func TestRemoteCodingReadyStateNeedsALiveTransport(t *testing.T) {
	withRemoteCodingReadySeams(t, true, false)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-1",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	})
	state := h.remoteCodingReadyState(userID)
	if state.Ready {
		t.Fatal("a session whose transport does not answer must not be ready")
	}
	if !state.NeedsReconnect {
		t.Fatalf("state = %+v, want a reconnect", state)
	}
}

func TestRemoteCodingReadyStateIsReadyOnALiveConnection(t *testing.T) {
	withRemoteCodingReadySeams(t, true, true)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-1",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	})
	state := h.remoteCodingReadyState(userID)
	if !state.Ready {
		t.Fatalf("state = %+v, want ready", state)
	}
	if !state.Armed {
		t.Fatal("an armed remote task must report the pending engine")
	}
	if state.SessionID != "ssh-1" {
		t.Fatalf("session = %q, want ssh-1", state.SessionID)
	}
}

func TestRemoteCodingEngineIsRearmedOnALiveSession(t *testing.T) {
	withRemoteCodingReadySeams(t, true, true)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.bindStickyRemoteCodingContext(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-1",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	}, "example.test", "root", 22)
	// The engine was dropped between the task creation and its first turn.
	if h.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("precondition: the remote engine must be dropped")
	}
	if !h.rearmRemoteCodingEngine(userID) {
		t.Fatal("a live session must re-arm the remote engine")
	}
	if !h.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("the remote engine must be pending again")
	}
}

func TestRemoteCodingEngineStaysUnarmedOnADeadSession(t *testing.T) {
	withRemoteCodingReadySeams(t, false, false)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.bindStickyRemoteCodingContext(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-dead",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	}, "example.test", "root", 22)
	if h.rearmRemoteCodingEngine(userID) {
		t.Fatal("a dead session must not re-arm the remote engine")
	}
	if h.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("the remote engine must stay unarmed")
	}
}

func TestRemoteCodingReadyFailsFastOnADeadSession(t *testing.T) {
	withRemoteCodingReadySeams(t, false, false)
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-dead",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	})
	started := time.Now()
	err := h.waitRemoteCodingReadyWithRebuild(userID, nil, 5*time.Second)
	if err == nil {
		t.Fatal("a dead session must not pass the readiness gate")
	}
	if !strings.Contains(err.Error(), "SSH 会话已经断开") {
		t.Fatalf("error = %q, want the dead-session reason", err.Error())
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("a dead session must fail fast, waited %s", elapsed)
	}
}

func TestRemoteCodingReadyRebuildsTheConnection(t *testing.T) {
	alive := false
	oldAlive := remoteCodingSessionAliveFunc
	oldTransport := remoteCodingTransportLiveFunc
	oldProbe := remoteCodingReadyProbeFunc
	remoteCodingSessionAliveFunc = func(string) bool { return alive }
	remoteCodingTransportLiveFunc = func(string) bool { return true }
	remoteCodingReadyProbeFunc = func(string) error { return nil }
	t.Cleanup(func() {
		remoteCodingSessionAliveFunc = oldAlive
		remoteCodingTransportLiveFunc = oldTransport
		remoteCodingReadyProbeFunc = oldProbe
	})

	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-dead",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	})
	rebuilds := 0
	err := h.waitRemoteCodingReadyWithRebuild(userID, func() error {
		rebuilds++
		alive = true
		h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
			SessionID:  "ssh-fresh",
			WorkDir:    "/srv/app",
			ProjectDir: "/srv/app",
		})
		return nil
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("readiness gate failed after a rebuild: %v", err)
	}
	if rebuilds != 1 {
		t.Fatalf("rebuilds = %d, want 1", rebuilds)
	}
}

func TestRemoteCodingReadyReportsAHostThatRunsNoCommand(t *testing.T) {
	oldAlive := remoteCodingSessionAliveFunc
	oldTransport := remoteCodingTransportLiveFunc
	oldProbe := remoteCodingReadyProbeFunc
	remoteCodingSessionAliveFunc = func(string) bool { return true }
	remoteCodingTransportLiveFunc = func(string) bool { return true }
	remoteCodingReadyProbeFunc = func(string) error { return errors.New("远程主机没有回显探针命令（退出码 1）") }
	t.Cleanup(func() {
		remoteCodingSessionAliveFunc = oldAlive
		remoteCodingTransportLiveFunc = oldTransport
		remoteCodingReadyProbeFunc = oldProbe
	})

	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  "ssh-1",
		WorkDir:    "/srv/app",
		ProjectDir: "/srv/app",
	})
	err := h.waitRemoteCodingReadyWithRebuild(userID, nil, 300*time.Millisecond)
	if err == nil {
		t.Fatal("a host that runs no command must not pass the readiness gate")
	}
	if !strings.Contains(err.Error(), "远程主机没有响应命令") {
		t.Fatalf("error = %q, want the command-probe reason", err.Error())
	}
}

func TestMCPStartPromptRefusesRemoteTaskWithoutAConnection(t *testing.T) {
	oldEnsure := remoteCodingReadyEnsureFunc
	remoteCodingReadyEnsureFunc = func(a *App, projectPath string, remote *RemoteTarget, timeout time.Duration) error {
		return errors.New("远程连接未就绪，任务没有开始：SSH 会话已经断开")
	}
	t.Cleanup(func() { remoteCodingReadyEnsureFunc = oldEnsure })

	app := &App{}
	view := mcpTaskView{
		ProjectPath:   t.TempDir(),
		Name:          "remote task",
		Mode:          taskRemoteCodingDevTag,
		RemoteHost:    "192.168.1.155",
		RemoteUser:    "znsoft",
		RemoteWorkDir: "/Users/znsoft/rf-malware-detect",
	}
	got, err := app.mcpStartPrompt(context.Background(), view, "do the work", false, true, nil)
	if err != nil {
		t.Fatalf("mcpStartPrompt error = %v, want a failed view", err)
	}
	if got.Status != mcpStatusFailed {
		t.Fatalf("status = %q, want %q", got.Status, mcpStatusFailed)
	}
	if !strings.Contains(got.Error, "远程连接未就绪") {
		t.Fatalf("error = %q, want the readiness reason", got.Error)
	}
	if got.ProjectPath != view.ProjectPath {
		t.Fatalf("project path = %q, want %q", got.ProjectPath, view.ProjectPath)
	}
}

func TestMCPCommandNeedsRemoteConnection(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    bool
	}{
		{name: "task text", command: "把这个仓库清点一下", want: true},
		{name: "plan approve", command: "/plan approve", want: true},
		{name: "continue", command: "继续", want: true},
		{name: "stop", command: "/stop", want: false},
		{name: "cancel", command: "/cancel", want: false},
		{name: "clear", command: "/clear", want: false},
		{name: "new", command: "/new", want: false},
		{name: "quit", command: "/quit", want: false},
		{name: "help", command: "/help", want: false},
		{name: "sessions", command: "/sessions", want: false},
		{name: "memory", command: "/memory", want: false},
		{name: "passthrough run", command: "/run build", want: false},
		{name: "passthrough exec", command: "/exec ls", want: false},
		{name: "fullwidth slash", command: "／stop", want: false},
	}
	for _, tc := range cases {
		if got := mcpCommandNeedsRemoteConnection(tc.command); got != tc.want {
			t.Fatalf("%s: mcpCommandNeedsRemoteConnection(%q) = %v, want %v", tc.name, tc.command, got, tc.want)
		}
	}
}

func TestMCPTaskIsRemoteCoding(t *testing.T) {
	cases := []struct {
		name string
		view mcpTaskView
		want bool
	}{
		{name: "remote mode", view: mcpTaskView{Mode: taskRemoteCodingDevTag}, want: true},
		{name: "remote host only", view: mcpTaskView{RemoteHost: "192.168.1.155"}, want: true},
		{name: "local chat", view: mcpTaskView{Mode: "chat"}, want: false},
		{name: "local coding", view: mcpTaskView{Mode: taskCodingDevTag}, want: false},
	}
	for _, tc := range cases {
		if got := mcpTaskIsRemoteCoding(tc.view); got != tc.want {
			t.Fatalf("%s: mcpTaskIsRemoteCoding = %v, want %v", tc.name, got, tc.want)
		}
	}
}
