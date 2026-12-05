package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// contOwnTurn: a turn whose person answered in their own words — the text
// they typed, or the card option they picked.
func contOwnTurn(user, own string) agentruntime.TurnRequest {
	var req agentservice.ExecuteRequest
	req.Message.Content = own
	req.RawUserContent = own
	req.ResolvedUserContent = own
	req.Message.Metadata = map[string]string{"bot_id": "bot_x"}
	return agentruntime.TurnRequest{Scope: agentruntime.Scope{TenantID: "t", UserID: user}, Input: req}
}

// contWrapperTurn: a turn with no answer of the person's own — the host
// wrote the message (a resumed task, a wakeup).
func contWrapperTurn(user, wrapper string) agentruntime.TurnRequest {
	var req agentservice.ExecuteRequest
	req.Message.Content = wrapper
	req.Message.Metadata = map[string]string{"bot_id": "bot_x"}
	return agentruntime.TurnRequest{Scope: agentruntime.Scope{TenantID: "t", UserID: user}, Input: req}
}

func TestDesktopPublishConfirmationPhraseApproves(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	for _, answer := range []string{
		"A. 确认发布",
		"确认发布",
		"确认发表吧",
		"同意发布",
		"可以发布了",
		"好的，发到 CSDN",
	} {
		if !desktopTurnPublishApproved(contOwnTurn("u_ok", answer)) {
			t.Fatalf("%q must approve the publish", answer)
		}
	}
}

func TestDesktopPublishConfirmationRefusalDoesNotApprove(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	for _, answer := range []string{
		"不要确认发布",
		"先别发",
		"暂时不要发布",
		"不同意发布",
		"不发",
		"确认发布结果",
		"确认",
	} {
		if desktopTurnPublishApproved(contOwnTurn("u_no", answer)) {
			t.Fatalf("%q must not approve the publish", answer)
		}
	}
}

func TestDesktopPublishApprovalNeedsThePersonsOwnWords(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	// A wrapper the host wrote carries no approval, even when it names
	// the publish.
	if desktopTurnPublishApproved(contWrapperTurn("u_wrap", "确认发布")) {
		t.Fatal("host-authored text must not approve a publish")
	}
	// The person's own words still approve.
	if !desktopTurnPublishApproved(contOwnTurn("u_wrap2", "确认发布")) {
		t.Fatal("the person's own confirmation must approve the publish")
	}
}
