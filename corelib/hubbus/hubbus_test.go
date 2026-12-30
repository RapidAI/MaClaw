package hubbus

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPolicyEngine4DAndMutualTrust(t *testing.T) {
	pe := NewPolicyEngine("hub_a")
	now := time.Now().UTC()

	env := BusEnvelope{
		Topic:     TopicCollab,
		Kind:      KindCollabMessage,
		ScopeID:   "collab_1",
		From:      BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		To:        BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_b"},
		CreatedAt: now,
	}
	env.Normalize(now)

	// Default fail-closed: denied.
	if d := pe.Check(env, now); d.Allowed || d.ErrorCode != ErrCodePolicyDenied {
		t.Fatalf("expected default deny BUS_POLICY_DENIED, got %+v", d)
	}

	// One-way policy with RequireMutualTrust=true: still denied.
	pe.Swap(BuildPolicySnapshot(1, 1,
		[]PolicyRule{{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true}},
		[]ScopeRecord{{ScopeID: "collab_1", Topic: TopicCollab, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: ScopeStatusAccepted}},
		[]ScopeMember{
			{ScopeID: "collab_1", HubID: "hub_a", UserID: "alice", BotID: "bot_a", Role: "inviter", Permissions: "send", Status: MemberActive},
			{ScopeID: "collab_1", HubID: "hub_b", UserID: "bob", BotID: "bot_b", Role: "invitee", Permissions: "send", Status: MemberActive},
		},
	))
	if d := pe.Check(env, now); d.Allowed || d.ErrorCode != ErrCodePolicyDenied {
		t.Fatalf("expected missing mutual trust to deny, got %+v", d)
	}

	// Bidirectional policy + accepted scope + active members: allowed.
	pe.Swap(BuildPolicySnapshot(2, 1,
		[]PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true},
		},
		[]ScopeRecord{{ScopeID: "collab_1", Topic: TopicCollab, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: ScopeStatusAccepted}},
		[]ScopeMember{
			{ScopeID: "collab_1", HubID: "hub_a", UserID: "alice", BotID: "bot_a", Role: "inviter", Permissions: "send", Status: MemberActive},
			{ScopeID: "collab_1", HubID: "hub_b", UserID: "bob", BotID: "bot_b", Role: "invitee", Permissions: "send", Status: MemberActive},
		},
	))
	if d := pe.Check(env, now); !d.Allowed {
		t.Fatalf("expected mutual-trust accepted collab message to pass, got %+v", d)
	}

	// Missing permission (delegate requires "delegate", member only has "send").
	delEnv := env
	delEnv.Kind = KindCollabDelegate
	if d := pe.Check(delEnv, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected missing delegate permission to return BUS_AUTHZ_DENIED, got %+v", d)
	}

	// Recipient outside scope must be blocked.
	outsider := env
	outsider.To = BusAddress{HubID: "hub_b", UserID: "charlie", BotID: "bot_c"}
	if d := pe.Check(outsider, now); d.Allowed || d.ErrorCode != ErrCodeScopeDenied {
		t.Fatalf("expected outsider recipient denied, got %+v", d)
	}

	// Spoofed center_control from non-hubcenter origin must be blocked.
	spoof := BusEnvelope{
		Topic:     TopicCenterControl,
		Kind:      KindCenterUserExists,
		From:      BusAddress{HubID: "hub_a"},
		To:        BusAddress{HubID: "hub_b"},
		CreatedAt: now,
	}
	if d := pe.Check(spoof, now); d.Allowed || d.ErrorCode != ErrCodeAuthzDenied {
		t.Fatalf("expected spoofed center_control denied, got %+v", d)
	}
}

func TestSchemaNormalizedPayloadRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	if err := RunMigrations(ctx, db, HubLocalSchemaStatements()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	envs := []BusEnvelope{
		{
			EnvelopeID: "env_collab_1", Topic: TopicCollab, Kind: KindCollabMessage, ScopeID: "c1",
			From: BusAddress{HubID: "hub_a", UserID: "alice"}, To: BusAddress{HubID: "hub_b", UserID: "bob"},
			CreatedAt: now,
			Payload:   CollabMsgPayload{CollabAction: "say", Text: "hello cross hub", FromLabel: "alice@a"},
		},
		{
			EnvelopeID: "env_as_1", Topic: TopicAgentShare, Kind: KindAgentShareModelsSync, ScopeID: "s1",
			From: BusAddress{HubID: "hub_a", UserID: "alice"}, To: BusAddress{HubID: "hub_b", UserID: "bob"},
			CreatedAt: now,
			Payload: AgentShareEventPayload{
				ShareID: "s1", EventType: "models_sync", ProviderName: "OpenAI",
				Models: []AgentShareModel{{ModelID: "gpt-4o", DisplayName: "GPT-4o"}, {ModelID: "o3", DisplayName: "o3"}},
			},
		},
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range envs {
		if err := WriteEnvelopePayloadTx(ctx, tx, env); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	p1, err := ReadEnvelopePayload(ctx, db, "env_collab_1", TopicCollab, KindCollabMessage)
	if err != nil {
		t.Fatal(err)
	}
	cp, ok := p1.(CollabMsgPayload)
	if !ok || cp.Text != "hello cross hub" || cp.FromLabel != "alice@a" {
		t.Fatalf("collab payload round-trip mismatch: %#v", p1)
	}
	p2, err := ReadEnvelopePayload(ctx, db, "env_as_1", TopicAgentShare, KindAgentShareModelsSync)
	if err != nil {
		t.Fatal(err)
	}
	ap, ok := p2.(AgentShareEventPayload)
	if !ok || len(ap.Models) != 2 {
		t.Fatalf("agent_share payload round-trip mismatch: %#v", p2)
	}
}

func TestMarshalWireEnforcesPayloadLimit(t *testing.T) {
	big := make([]byte, MaxEnvelopePayloadBytes+10)
	for i := range big {
		big[i] = 'a'
	}
	env := BusEnvelope{
		EnvelopeID: "env_big",
		Topic:      TopicCollab,
		Kind:       KindCollabMessage,
		Payload:    CollabMsgPayload{Text: string(big)},
	}
	if _, err := MarshalWire(env); ErrorCodeOf(err) != ErrCodePayloadTooLarge {
		t.Fatalf("expected BUS_PAYLOAD_TOO_LARGE, got %v", err)
	}
}

func TestZstdCompressRoundTripAndThreshold(t *testing.T) {
	small := bytes.Repeat([]byte("a"), 256)
	out, compressed := MaybeCompressZstd(small)
	if compressed || !bytes.Equal(out, small) {
		t.Fatalf("expected small payload to skip compression, compressed=%v len=%d", compressed, len(out))
	}

	large := bytes.Repeat([]byte("hubbus-zstd-payload-"), 200)
	comp, ok := MaybeCompressZstd(large)
	if !ok || len(comp) >= len(large) {
		t.Fatalf("expected large repetitive payload to compress, ok=%v compLen=%d rawLen=%d", ok, len(comp), len(large))
	}

	dr, err := DecompressZstdReader(bytes.NewReader(comp))
	if err != nil {
		t.Fatalf("DecompressZstdReader error: %v", err)
	}
	got, err := io.ReadAll(dr)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	if !bytes.Equal(got, large) {
		t.Fatalf("decompressed mismatch: got %d bytes, want %d", len(got), len(large))
	}
}
