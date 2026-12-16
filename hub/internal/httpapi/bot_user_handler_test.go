package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestUserOwnsDesktopNodeRequiresARegisteredDesktop(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()

	code, err := reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "srv only")
	if err != nil {
		t.Fatal(err)
	}
	srvOnly, err := reg.Enroll(ctx, code.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := userOwnsDesktopNode(ctx, pool, reg, store.DefaultTenantID, "alice", srvOnly.NodeID); err == nil || !strings.Contains(err.Error(), "桌面服务") {
		t.Fatalf("srv-only node err = %v", err)
	}

	code, err = reg.IssueOwnedCode(ctx, store.DefaultTenantID, "alice", "desk")
	if err != nil {
		t.Fatal(err)
	}
	desk, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := userOwnsDesktopNode(ctx, pool, reg, store.DefaultTenantID, "alice", desk.NodeID); err == nil || !strings.Contains(err.Error(), "还没有登记") {
		t.Fatalf("unregistered desktop err = %v", err)
	}
	if _, err := pool.AttachOwnedServer(ctx, store.DefaultTenantID, "alice", desktoppool.Server{
		Name: "desk", BaseURL: desktoppool.NodeBaseURL(desk.NodeID), AccessToken: "desk-key", NodeID: desk.NodeID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := userOwnsDesktopNode(ctx, pool, reg, store.DefaultTenantID, "alice", desk.NodeID); err != nil {
		t.Fatalf("registered desktop err = %v", err)
	}
}

func TestBotAdmissionWireResponseStatusMatchesSettlementState(t *testing.T) {
	status, body := botAdmissionWireResponse(botmgmt.BotAdmission{
		Accepted: true,
		Settled:  true,
		Kind:     "reply",
		Ack:      "你好呀！",
		Reply:    botmgmt.Reply{Text: "你好呀！", SendToUser: "你好呀！"},
	})
	if status != http.StatusOK {
		t.Fatalf("settled reply status = %d, want 200", status)
	}
	if got := body["status"]; got != "settled" {
		t.Fatalf("settled reply wire status = %v, want settled (must not claim running)", got)
	}
	if got := body["send_to_user"]; got != "你好呀！" {
		t.Fatalf("settled reply send_to_user = %v, want 你好呀！", got)
	}

	status, body = botAdmissionWireResponse(botmgmt.BotAdmission{
		Settled: true,
		RunID:   "run_live",
		Kind:    "supplement",
		Ack:     "好的，已补充进去。",
		Reply:   botmgmt.Reply{Text: "好的，已补充进去。"},
	})
	if status != http.StatusOK || body["status"] != "settled" || body["send_to_user"] != "好的，已补充进去。" {
		t.Fatalf("settled supplement with run_id = (%d, %v), want (200, settled, send_to_user set)", status, body)
	}

	status, body = botAdmissionWireResponse(botmgmt.BotAdmission{
		Accepted: true,
		RunID:    "run_1",
		Kind:     "new",
		Ack:      "这就开始。",
	})
	if status != http.StatusAccepted || body["status"] != "running" {
		t.Fatalf("admitted run = (%d, %v), want (202, running)", status, body["status"])
	}

	status, body = botAdmissionWireResponse(botmgmt.BotAdmission{
		Accepted: true,
		Queued:   true,
		Kind:     "new",
		Position: 1,
	})
	if status != http.StatusAccepted || body["status"] != "queued" {
		t.Fatalf("queued run = (%d, %v), want (202, queued)", status, body["status"])
	}
}

func TestBotAdmissionWireResponseCarriesIntakeShadowFields(t *testing.T) {
	status, body := botAdmissionWireResponse(botmgmt.BotAdmission{
		Settled:   true,
		Kind:      "ask",
		Pace:      "ask",
		Phase:     "plan",
		Spec:      true,
		Undecided: true,
		Ack:       "发给谁？",
	})
	if status != http.StatusOK {
		t.Fatalf("settled ask status = %d, want 200", status)
	}
	if body["pace"] != "ask" || body["phase"] != "plan" || body["spec"] != true || body["undecided"] != true {
		t.Fatalf("shadow fields missing from wire body: %v", body)
	}
}
