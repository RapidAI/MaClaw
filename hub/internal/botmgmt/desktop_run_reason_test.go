package botmgmt

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A stop request is not the end of the run. Marking it done here swallowed
// the real result: the ledger claimed the run was finished and delivered
// while it was still going, and the outcome never reached anybody
// (2026-12-07, review of the cancel fix).
func TestCancelDesktopRunKeepsTheRunAlive(t *testing.T) {
	var mu sync.Mutex
	cancelBody := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			cancelBody = string(raw)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"run_x","status":"cancelled"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = map[string]*desktopAdmitState{}
	}
	key := desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_x")
	svc.desktopAdmits[key] = &desktopAdmitState{
		userID:     "alice",
		botID:      "bot_alice",
		runID:      "run_x",
		instanceID: "inst_alice",
	}

	if err := svc.CancelDesktopRunWithReason(context.Background(), "tenant-a", "alice", "bot_alice", "run_x", DesktopRunStopReason); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	body := cancelBody
	mu.Unlock()
	if !strings.Contains(body, DesktopRunStopReason) {
		t.Fatalf("the reason was not sent to MaClawSrv: %q", body)
	}
	state := svc.desktopAdmits[key]
	if state == nil {
		t.Fatal("the ledger entry is gone")
	}
	state.mu.Lock()
	done, delivered, reason := state.done, state.delivered, state.err
	state.mu.Unlock()
	if done {
		t.Fatal("the cancel request ended the run: its result can no longer be delivered")
	}
	if delivered {
		t.Fatal("the cancel request marked the run delivered")
	}
	if reason == nil || !strings.Contains(reason.Error(), DesktopRunStopReason) {
		t.Fatalf("the reason was not kept on the ledger: %v", reason)
	}
}

// The reason a stopped run is reported with: what this Hub knows wins when
// the run's own error says nothing more than "it stopped", and both are kept
// when the run's own error says more.
func TestDesktopRunEffectiveReason(t *testing.T) {
	cases := []struct {
		recorded string
		own      string
		want     string
	}{
		{recorded: "", own: "desktop screenshot timed out after 90s", want: "desktop screenshot timed out after 90s"},
		{recorded: DesktopRunStopReason, own: "run cancelled", want: DesktopRunStopReason},
		{recorded: DesktopRunStopReason, own: "run cancelled: " + DesktopRunStopReason, want: DesktopRunStopReason},
		{recorded: "暂停超时：这轮任务暂停后没有恢复，已结束", own: "run cancelled: 暂停超时：这轮任务暂停后没有恢复，已结束", want: "暂停超时：这轮任务暂停后没有恢复，已结束"},
		{recorded: DesktopRunStopReason, own: "desktop screenshot timed out after 90s", want: "desktop screenshot timed out after 90s：" + DesktopRunStopReason},
	}
	for _, tc := range cases {
		if got := desktopRunEffectiveReason(tc.recorded, tc.own); got != tc.want {
			t.Fatalf("desktopRunEffectiveReason(%q, %q) = %q, want %q", tc.recorded, tc.own, got, tc.want)
		}
	}
}

// A stop that names its reason stays quiet on the reader's side — the person
// already knows — but the reason is kept, so the ledger can answer for it.
func TestDesktopRunResultKeepsTheReasonOfAQuietStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_stopped"):
			_, _ = w.Write([]byte(`{"id":"run_stopped","status":"cancelled","desktop_ready":true,"error":"run cancelled: 用户要求停止这轮任务","metadata":{"bot_task":"测一下这个游戏"},"message":{"content":""}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	if _, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_stopped"); err == nil {
		t.Fatal("a stop without a result is not a success")
	}
	pending, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("a stop the person asked for must stay quiet: %#v", pending)
	}
	svc.mu.Lock()
	state := svc.desktopAdmits[desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_stopped")]
	svc.mu.Unlock()
	if state == nil {
		t.Fatal("the ledger entry is gone: the next poll would read MaClawSrv again")
	}
	state.mu.Lock()
	reason := state.err
	state.mu.Unlock()
	if reason == nil || !strings.Contains(reason.Error(), DesktopRunStopReason) {
		t.Fatalf("the reason was not kept: %v", reason)
	}
}

// The reason a run carries is what the ledger answers with after the run is
// gone: the reader must not be told a bare "run cancelled".
func TestDesktopRunRecordedReasonIsReadFromTheLedger(t *testing.T) {
	svc := &Service{desktopAdmits: map[string]*desktopAdmitState{}}
	key := desktopAdmitKey("t", "u", "bot_1", "run_1")
	svc.desktopAdmits[key] = &desktopAdmitState{}
	svc.noteDesktopRunReason("t", "u", "bot_1", "run_1", DesktopRunStopReason)
	if got := svc.desktopRunRecordedReason("t", "u", "bot_1", "run_1"); got != DesktopRunStopReason {
		t.Fatalf("recorded reason = %q, want %q", got, DesktopRunStopReason)
	}
	if got := svc.desktopRunRecordedReason("t", "u", "bot_1", "run_2"); got != "" {
		t.Fatalf("an unknown run has a reason: %q", got)
	}
}

// The entry a failed settle leaves behind still carries the name of the run.
// An entry without a name cannot be matched by a status question — the very
// symptom the whole chain exists to remove (2026-12-07, Bot 9).
func TestDesktopRunResultKeepsTheNameOfAFailedRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_named"):
			_, _ = w.Write([]byte(`{"id":"run_named","status":"cancelled","desktop_ready":true,"error":"desktop screenshot timed out after 90s (hard step timeout)","metadata":{"bot_task":"测一下这个游戏"},"message":{"content":""}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	// The run ended without a result, but it says why: the reason is the
	// answer the reader gets.
	reply, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_named")
	if err != nil {
		t.Fatalf("the reason was not the answer: %v", err)
	}
	if !strings.Contains(reply.Text, "hard step timeout") {
		t.Fatalf("reply = %#v", reply)
	}
	svc.mu.Lock()
	state := svc.desktopAdmits[desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_named")]
	svc.mu.Unlock()
	if state == nil {
		t.Fatal("the ledger entry is gone")
	}
	state.mu.Lock()
	task, instanceID := state.task, state.instanceID
	state.mu.Unlock()
	if !strings.Contains(task, "测一下这个游戏") {
		t.Fatalf("the rebuilt entry has no name: %q", task)
	}
	if instanceID != "inst_alice" {
		t.Fatalf("the rebuilt entry has no instance: %q", instanceID)
	}
}

// A MaClawSrv that cannot be reached teaches this Hub nothing about the
// run. Those reads must not count against the read-back cap: five flaky
// reads would otherwise strand a run whose result was never looked at.
func TestDesktopRunResultDoesNotCountUnreachableReads(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_flaky"):
			mu.Lock()
			reads++
			count := reads
			mu.Unlock()
			if count <= 7 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"service unavailable"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"run_flaky","status":"succeeded","desktop_ready":true,"message":{"content":"做完了。","metadata":{"send_to_user":"做完了。"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	for i := 0; i < 7; i++ {
		if _, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_flaky"); err != nil {
			t.Fatalf("read %d: %v", i+1, err)
		}
	}
	reply, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_flaky")
	if err != nil {
		t.Fatalf("the result never arrived: %v", err)
	}
	if !strings.Contains(reply.Text, "做完了") {
		t.Fatalf("reply = %#v", reply)
	}
}

// The reason a terminal run is reported with. A recorded reason wins: the
// run ended without a result, and the reason is what the reader needs.
// A handoff is a result the person can act on, but it does not turn a
// failed run into a success — the settle keeps the handoff and reports
// the failure with it.
func TestDesktopTerminalMissUsesTheRecordedReason(t *testing.T) {
	if err := desktopTerminalMiss("run_1", "succeeded", "做完了。", "", false); err != nil {
		t.Fatalf("a finished run is not a miss: %v", err)
	}
	if err := desktopTerminalMiss("run_1", "cancelled", "", "", false); err == nil {
		t.Fatal("a cancelled run without a result is a miss")
	}
	if err := desktopTerminalMiss("run_1", "cancelled", "做完了。", "", false); err != nil {
		t.Fatalf("a run with a result is not a miss: %v", err)
	}
	if err := desktopTerminalMiss("run_1", "cancelled", "", "", true); err != nil {
		t.Fatalf("a handoff is a result: %v", err)
	}
	err := desktopTerminalMiss("run_1", "cancelled", "", DesktopRunStopReason, false)
	if err == nil || err.Error() != DesktopRunStopReason {
		t.Fatalf("the recorded reason must be the error: %v", err)
	}
}
