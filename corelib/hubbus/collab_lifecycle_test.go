package hubbus

import (
	"testing"
	"time"
)

func TestCollabScopeLifecycleExactBotAndUnidirectionalDelegate(t *testing.T) {
	now := time.Now().UTC()
	pe := NewPolicyEngine("hub_a")
	policies := []PolicyRule{
		{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true},
		{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true},
	}

	// 1. Invite with default permissions (send + delegate).
	invEnv := BusEnvelope{
		Topic:     TopicCollab,
		Kind:      KindCollabInvite,
		ScopeID:   "collab_1",
		From:      BusAddress{HubID: "hub_a", UserID: "alice"},
		To:        BusAddress{HubID: "hub_b", UserID: "bob"},
		CreatedAt: now,
		Payload:   CollabMsgPayload{CollabAction: "invite", Permissions: "send,delegate"},
	}
	sc, members, ok := ApplyCollabScopeLifecycle(invEnv, nil, now)
	if !ok || sc.Status != ScopeStatusPending || len(members) != 2 {
		t.Fatalf("unexpected invite lifecycle: ok=%v sc=%+v members=%+v", ok, sc, members)
	}

	// 2. Accept with 2 shared bots and send+delegate.
	accEnv := BusEnvelope{
		Topic:     TopicCollab,
		Kind:      KindCollabInviteRespond,
		ScopeID:   "collab_1",
		From:      BusAddress{HubID: "hub_b", UserID: "bob"},
		To:        BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt: now,
		Payload: CollabMsgPayload{
			CollabAction: "respond",
			Decision:     "accept",
			Permissions:  "send,delegate",
			SharedBots: []CollabBotMeta{
				{BotID: "bot_shared_1", Name: "Helper 1"},
				{BotID: "bot_shared_2", Name: "Helper 2"},
			},
		},
	}
	sc, members, ok = ApplyCollabScopeLifecycle(accEnv, members, now)
	if !ok || sc.Status != ScopeStatusAccepted {
		t.Fatalf("unexpected accept lifecycle: ok=%v sc=%+v", ok, sc)
	}
	pe.Swap(BuildPolicySnapshot(1, 2, policies, []ScopeRecord{sc}, members))

	// Inviter -> shared bot message: ALLOWED.
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabMessage, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:   BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_1"}, CreatedAt: now,
	}, now); !d.Allowed {
		t.Fatalf("expected inviter->shared message allowed, got %+v", d)
	}

	// Inviter -> unshared private bot message: DENIED (D2 fix).
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabMessage, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:   BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_private"}, CreatedAt: now,
	}, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected private bot denied, got %+v", d)
	}

	// Inviter -> shared bot delegate: ALLOWED.
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabDelegate, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:   BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_1"}, CreatedAt: now,
	}, now); !d.Allowed {
		t.Fatalf("expected inviter->shared delegate allowed, got %+v", d)
	}

	// Reverse shared bot -> inviter delegate: DENIED (D3 fix).
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabDelegate, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_1"},
		To:   BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"}, CreatedAt: now,
	}, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected reverse delegate denied, got %+v", d)
	}

	// Reverse shared bot -> inviter report: ALLOWED.
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabReport, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_1"},
		To:   BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"}, CreatedAt: now,
	}, now); !d.Allowed {
		t.Fatalf("expected reverse report allowed, got %+v", d)
	}

	// Invitee user-level bot_updated (remove bot_shared_2 & drop delegate): ALLOWED (D4/D5 fix).
	updEnv := BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabBotUpdated, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_b", UserID: "bob"},
		To:   BusAddress{HubID: "hub_a", UserID: "alice"}, CreatedAt: now,
		Payload: CollabMsgPayload{
			Permissions: "send",
			SharedBots:  []CollabBotMeta{{BotID: "bot_shared_1", Name: "Helper 1"}},
		},
	}
	if d := pe.Check(updEnv, now); !d.Allowed {
		t.Fatalf("expected user-level bot_updated allowed, got %+v", d)
	}
	sc, members, ok = ApplyCollabScopeLifecycle(updEnv, members, now)
	if !ok {
		t.Fatalf("expected ApplyCollabScopeLifecycle bot_updated ok")
	}
	pe.Swap(BuildPolicySnapshot(2, 3, policies, []ScopeRecord{sc}, members))

	// Delegate now denied after unchecking delegate.
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabDelegate, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:   BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_1"}, CreatedAt: now,
	}, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected delegate denied after downgrade, got %+v", d)
	}

	// Removed bot_shared_2 now denied.
	if d := pe.Check(BusEnvelope{
		Topic: TopicCollab, Kind: KindCollabMessage, ScopeID: "collab_1",
		From: BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:   BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_shared_2"}, CreatedAt: now,
	}, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected removed bot denied, got %+v", d)
	}

	// Missing "send" permission rejected.
	if _, ok := NormalizeCollabPermissions("delegate"); ok {
		t.Fatalf("expected delegate-only permissions to be rejected because send is mandatory")
	}
}
