package hubbus

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	_ "modernc.org/sqlite"
)

func newTestCenterService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	// Seed existing hub_user_links table so ResolveDirectory can be tested.
	if _, err := db.Exec(`CREATE TABLE hub_user_links (
		id TEXT PRIMARY KEY, hub_id TEXT NOT NULL, tenant_id TEXT DEFAULT '', email TEXT NOT NULL, is_default INTEGER DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	st := NewStore(db, db)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, nil)
	return svc, db
}

func TestSendBatchPartialRejectionAndStrictOrdering(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)

	// Allow hub_a <-> hub_b for collab.
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true})
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true})
	_ = svc.UpsertScope(ctx,
		cb.ScopeRecord{ScopeID: "c1", Topic: cb.TopicCollab, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted},
		[]cb.ScopeMember{
			{ScopeID: "c1", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "send", Status: cb.MemberActive},
			{ScopeID: "c1", HubID: "hub_b", UserID: "bob", Role: "invitee", Permissions: "send", Status: cb.MemberActive},
		},
	)

	now := time.Now().UTC()
	envs := []cb.BusEnvelope{
		{EnvelopeID: "e1", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c1", OrderingKey: "c1", From: cb.BusAddress{HubID: "spoof", UserID: "alice"}, To: cb.BusAddress{HubID: "hub_b", UserID: "bob"}, CreatedAt: now, Payload: cb.CollabMsgPayload{Text: "first"}},
		{EnvelopeID: "e_bad", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c1", OrderingKey: "c1", From: cb.BusAddress{HubID: "hub_a", UserID: "alice"}, To: cb.BusAddress{HubID: "hub_b", UserID: "intruder"}, CreatedAt: now.Add(time.Millisecond), Payload: cb.CollabMsgPayload{Text: "blocked"}},
		{EnvelopeID: "e2", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c1", OrderingKey: "c1", From: cb.BusAddress{HubID: "hub_a", UserID: "alice"}, To: cb.BusAddress{HubID: "hub_b", UserID: "bob"}, CreatedAt: now.Add(2 * time.Millisecond), Payload: cb.CollabMsgPayload{Text: "second"}},
	}
	res, err := svc.SendBatch(ctx, "hub_a", envs)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != "accepted" || res[1].Status != "denied" || res[1].ErrorCode != cb.ErrCodeScopeDenied || res[2].Status != "accepted" {
		t.Fatalf("unexpected batch results: %+v", res)
	}

	// First pull MUST return only e1 (head-of-line ordering for ordering_key=c1).
	p1, _, err := svc.Pull(ctx, "hub_b", "node-1", 10, 50*time.Millisecond)
	if err != nil || len(p1) != 1 || p1[0].EnvelopeID != "e1" || p1[0].From.HubID != "hub_a" {
		t.Fatalf("expected only e1 with verified hub_a origin, got %+v err=%v", p1, err)
	}
	// While e1 is inflight, second pull must NOT leapfrog e2.
	p2, _, err := svc.Pull(ctx, "hub_b", "node-1", 10, 50*time.Millisecond)
	if err != nil || len(p2) != 0 {
		t.Fatalf("expected e2 blocked behind inflight e1, got %+v err=%v", p2, err)
	}
	// Ack e1 delivered -> e2 becomes deliverable.
	if err := svc.AckBatch(ctx, "hub_b", []cb.AckItem{{EnvelopeID: "e1", Status: "delivered"}}); err != nil {
		t.Fatal(err)
	}
	p3, _, err := svc.Pull(ctx, "hub_b", "node-1", 10, 50*time.Millisecond)
	if err != nil || len(p3) != 1 || p3[0].EnvelopeID != "e2" {
		t.Fatalf("expected e2 after e1 ack, got %+v err=%v", p3, err)
	}
}

func TestAckRejectedEmitsDeliveryFailedToSource(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "*", DstHubID: "*", Topic: "collab", Enabled: true, RequireMutualTrust: false})
	_ = svc.UpsertScope(ctx,
		cb.ScopeRecord{ScopeID: "c1", Topic: cb.TopicCollab, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted},
		[]cb.ScopeMember{
			{ScopeID: "c1", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "send", Status: cb.MemberActive},
			{ScopeID: "c1", HubID: "hub_b", UserID: "bob", Role: "invitee", Permissions: "send", Status: cb.MemberActive},
		},
	)
	_, err := svc.SendBatch(ctx, "hub_a", []cb.BusEnvelope{{
		EnvelopeID: "e_rej", Topic: cb.TopicCollab, Kind: cb.KindCollabMessage, ScopeID: "c1",
		From: cb.BusAddress{HubID: "hub_a", UserID: "alice"}, To: cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		Payload: cb.CollabMsgPayload{Text: "hi"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Pull(ctx, "hub_b", "n1", 5, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := svc.AckBatch(ctx, "hub_b", []cb.AckItem{{EnvelopeID: "e_rej", Status: "rejected", ErrorCode: cb.ErrCodeScopeRevoked, ErrorMsg: "revoked"}}); err != nil {
		t.Fatal(err)
	}
	notices, _, err := svc.Pull(ctx, "hub_a", "n1", 5, 50*time.Millisecond)
	if err != nil || len(notices) != 1 || notices[0].Kind != cb.KindDeliveryFailed {
		t.Fatalf("expected bus.delivery_failed back to hub_a, got %+v err=%v", notices, err)
	}
}

func TestResolveDirectoryReusesHubUserLinks(t *testing.T) {
	ctx := context.Background()
	svc, db := newTestCenterService(t)
	_, _ = db.Exec(`INSERT INTO hub_user_links (id, hub_id, tenant_id, email, is_default) VALUES ('1','hub_a','t1','znsoft@163.com',0), ('2','hub_b','t2','znsoft@163.com',1)`)

	resp, err := svc.Request(ctx, "hub_a", cb.BusEnvelope{
		Topic:   cb.TopicDirectory,
		Kind:    cb.KindDirectoryResolve,
		From:    cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		To:      cb.BusAddress{HubID: cb.HubCenterID},
		Payload: cb.DirectoryResolvePayload{Contact: "ZNSOFT@163.COM"},
	}, 2*time.Second)
	if err != nil || !resp.OK {
		t.Fatalf("directory resolve failed: %+v err=%v", resp, err)
	}
	dp := resp.Payload.(cb.DirectoryResolvePayload)
	if len(dp.Candidates) != 2 || dp.Candidates[0].Address.HubID != "hub_b" {
		t.Fatalf("expected 2 candidates ordered by is_default DESC, got %+v", dp.Candidates)
	}
}

func TestRelayStreamSingleUseUploadToken(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)

	sess, err := svc.OpenRelayStream(ctx, "hub_b", "grant_1", "hub_a", "", "/api/v1/hub-bus/data/grant_1/upload")
	if err != nil {
		t.Fatal(err)
	}
	defer svc.closeRelayStream(sess)

	// Reused token must be rejected.
	got, err := svc.ConsumeUploadStream(sess.streamSessionID, "grant_1", "hub_a", sess.uploadToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConsumeUploadStream(sess.streamSessionID, "grant_1", "hub_a", sess.uploadToken); cb.ErrorCodeOf(err) != cb.ErrCodeAuthzDenied {
		t.Fatalf("expected second consume rejected, got %v", err)
	}

	go func() {
		_, _ = io.Copy(got.pw, strings.NewReader("streaming-knowledge-pack"))
		_ = got.pw.Close()
	}()
	data, err := io.ReadAll(sess.pr)
	if err != nil || string(data) != "streaming-knowledge-pack" {
		t.Fatalf("unexpected relay data=%q err=%v", string(data), err)
	}
}

func TestSeedDefaultPoliciesIdempotentAndPreservesOperatorDisable(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)

	// 1. Fresh DB seeds default wildcard rules for standard topics including remote_control.
	n, err := svc.SeedDefaultPolicies(ctx)
	if err != nil {
		t.Fatalf("SeedDefaultPolicies failed: %v", err)
	}
	if n != len(DefaultWildcardTopics) {
		t.Fatalf("expected %d seeded rules, got %d", len(DefaultWildcardTopics), n)
	}
	v1 := svc.PolicyEngine().Snapshot().PolicyVersion
	if v1 == 0 {
		t.Fatalf("expected policy_version bumped after seed")
	}

	// Cross-hub rc.invite between arbitrary hubs is now allowed.
	d := svc.PolicyEngine().Check(cb.BusEnvelope{
		Topic:     cb.TopicRemoteControl,
		Kind:      cb.KindRCInvite,
		ScopeID:   "grant_rc_seed_1",
		From:      cb.BusAddress{HubID: "hub_1777086271755815602", UserID: "alice"},
		To:        cb.BusAddress{HubID: "hub_1797405181199056904_e4a09e11504d24ac", UserID: "bob"},
		CreatedAt: time.Now().UTC(),
	}, time.Now().UTC())
	if !d.Allowed {
		t.Fatalf("expected seeded policy to allow remote_control invite, got %+v", d)
	}

	// 2. Re-running is a no-op and does not bump policy_version.
	n2, err := svc.SeedDefaultPolicies(ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("expected idempotent 0 inserted, got n=%d err=%v", n2, err)
	}
	if v2 := svc.PolicyEngine().Snapshot().PolicyVersion; v2 != v1 {
		t.Fatalf("expected policy_version unchanged (%d), got %d", v1, v2)
	}

	// 3. Operator disabling (*, *, remote_control) survives a restart seed.
	if err := svc.UpsertPolicy(ctx, cb.PolicyRule{
		SrcHubID:           "*",
		DstHubID:           "*",
		Topic:              string(cb.TopicRemoteControl),
		Enabled:            false,
		RequireMutualTrust: false,
	}); err != nil {
		t.Fatal(err)
	}
	if n3, err := svc.SeedDefaultPolicies(ctx); err != nil || n3 != 0 {
		t.Fatalf("expected 0 inserted after operator disable, got n=%d err=%v", n3, err)
	}
	d2 := svc.PolicyEngine().Check(cb.BusEnvelope{
		Topic:     cb.TopicRemoteControl,
		Kind:      cb.KindRCInvite,
		ScopeID:   "grant_rc_seed_2",
		From:      cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		To:        cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		CreatedAt: time.Now().UTC(),
	}, time.Now().UTC())
	if d2.Allowed || d2.ErrorCode != cb.ErrCodePolicyDenied {
		t.Fatalf("expected operator-disabled rule preserved, got %+v", d2)
	}
}
