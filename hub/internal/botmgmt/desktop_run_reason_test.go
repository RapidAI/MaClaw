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

	if err := svc.CancelDesktopRunWithReason(context.Background(), "tenant-a", "alice", "bot_alice", "run_x", desktopRunStopReason); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	body := cancelBody
	mu.Unlock()
	if !strings.Contains(body, desktopRunStopReason) {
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
	if reason == nil || !strings.Contains(reason.Error(), desktopRunStopReason) {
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
		{recorded: desktopRunStopReason, own: "run cancelled", want: desktopRunStopReason},
		{recorded: desktopRunStopReason, own: "run cancelled: " + desktopRunStopReason, want: desktopRunStopReason},
		{recorded: "暂停超时：这轮任务暂停后没有恢复，已结束", own: "run cancelled: 暂停超时：这轮任务暂停后没有恢复，已结束", want: "暂停超时：这轮任务暂停后没有恢复，已结束"},
		{recorded: desktopRunStopReason, own: "desktop screenshot timed out after 90s", want: "desktop screenshot timed out after 90s：" + desktopRunStopReason},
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
	if reason == nil || !strings.Contains(reason.Error(), desktopRunStopReason) {
		t.Fatalf("the reason was not kept: %v", reason)
	}
}

// The reason a run carries is what the ledger answers with after the run is
// gone: the reader must not be told a bare "run cancelled".
func TestDesktopRunRecordedReasonIsReadFromTheLedger(t *testing.T) {
	svc := &Service{desktopAdmits: map[string]*desktopAdmitState{}}
	key := desktopAdmitKey("t", "u", "bot_1", "run_1")
	svc.desktopAdmits[key] = &desktopAdmitState{}
	svc.noteDesktopRunReason("t", "u", "bot_1", "run_1", desktopRunStopReason)
	if got := svc.desktopRunRecordedReason("t", "u", "bot_1", "run_1"); got != desktopRunStopReason {
		t.Fatalf("recorded reason = %q, want %q", got, desktopRunStopReason)
	}
	if got := svc.desktopRunRecordedReason("t", "u", "bot_1", "run_2"); got != "" {
		t.Fatalf("an unknown run has a reason: %q", got)
	}
}
