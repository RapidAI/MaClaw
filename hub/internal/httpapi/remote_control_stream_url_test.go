package httpapi

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
)

func TestBuildRemoteControlStreamURL(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1735600000, 0)

	viewPayload, err := BuildRemoteControlStreamURL(secret, "https://hub.example", remotecontrol.Grant{
		ID:              "g-view",
		TenantID:        "t1",
		TargetUserID:    "bob",
		TargetMachineID: "m-bob",
		Permission:      remotecontrol.PermView,
	}, now)
	if err != nil {
		t.Fatalf("view BuildRemoteControlStreamURL: %v", err)
	}
	if viewPayload["view_only"] != true || !strings.Contains(viewPayload["url"].(string), "proto=mrdp2&view_only=1") {
		t.Fatalf("unexpected view payload: %+v", viewPayload)
	}
	tok, err := mrdp.VerifyTicket(secret, viewPayload["ticket"].(string), now.Add(time.Minute))
	if err != nil || tok.Role != mrdp.RoleObserver || tok.DisplayID != "m-bob" {
		t.Fatalf("unexpected verified view ticket: tok=%+v err=%v", tok, err)
	}
	if _, err := mrdp.VerifyTicket(secret, viewPayload["ticket"].(string), now.Add(6*time.Minute)); err == nil {
		t.Fatal("expected ticket to expire after 5 minutes")
	}

	opPayload, err := BuildRemoteControlStreamURL(secret, "https://hub.example", remotecontrol.Grant{
		ID:              "g-op",
		TenantID:        "t1",
		TargetUserID:    "bob",
		TargetMachineID: "m-bob",
		Permission:      remotecontrol.PermOperate,
	}, now)
	if err != nil {
		t.Fatalf("operate BuildRemoteControlStreamURL: %v", err)
	}
	if opPayload["view_only"] != false || !strings.Contains(opPayload["url"].(string), "proto=mrdp2&view_only=0") {
		t.Fatalf("unexpected operate payload: %+v", opPayload)
	}
}
