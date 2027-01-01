package agentshare

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "modernc.org/sqlite"
)

type stubUsers struct {
	byContact map[string]*UserInfo
	byID      map[string]*UserInfo
}

func (u *stubUsers) LookupByContact(_ context.Context, _, contact string) (*UserInfo, error) {
	if info, ok := u.byContact[contact]; ok {
		return info, nil
	}
	return nil, ErrUserNotFound
}

func (u *stubUsers) LookupByID(_ context.Context, _, userID string) (*UserInfo, error) {
	if info, ok := u.byID[userID]; ok {
		return info, nil
	}
	return nil, ErrUserNotFound
}

type stubNotifier struct {
	requests []string
	settled  []string
	results  []string
	revoked  []string
}

func (n *stubNotifier) NotifyRequest(_ context.Context, rel *Relation) {
	n.requests = append(n.requests, rel.ID)
}
func (n *stubNotifier) SettleRequest(_ context.Context, rel *Relation) {
	n.settled = append(n.settled, rel.ID)
}
func (n *stubNotifier) NotifyResult(_ context.Context, rel *Relation, action string) {
	n.results = append(n.results, rel.ID+":"+action)
}
func (n *stubNotifier) NotifyRevoked(_ context.Context, rel *Relation) {
	n.revoked = append(n.revoked, rel.ID)
}

type stubBroadcast struct {
	events []string
}

func (b *stubBroadcast) BroadcastToUser(_ context.Context, userID, msgType string, _ any) {
	b.events = append(b.events, userID+":"+msgType)
}

func newTestService(t *testing.T) (*Service, *stubNotifier, *stubBroadcast) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, "test-secret-key")
	if err := st.InitSchema(context.Background()); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	users := &stubUsers{
		byContact: map[string]*UserInfo{
			"alice@example.com": {UserID: "u-alice", Contact: "alice@example.com", Name: "Alice"},
			"13800138000":       {UserID: "u-bob", Contact: "13800138000", Name: "Bob"},
		},
		byID: map[string]*UserInfo{
			"u-alice": {UserID: "u-alice", Contact: "alice@example.com", Name: "Alice"},
			"u-bob":   {UserID: "u-bob", Contact: "13800138000", Name: "Bob"},
		},
	}
	notif := &stubNotifier{}
	bc := &stubBroadcast{}
	return NewService(st, users, notif, bc), notif, bc
}

func TestAgentShareFullLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, notif, bc := newTestService(t)

	// Self-share rejected.
	if _, err := svc.CreateRequest(ctx, "t1", "u-alice", "alice@example.com", ""); !errors.Is(err, ErrSelfShare) {
		t.Fatalf("expected ErrSelfShare, got %v", err)
	}

	// Alice requests Bob by phone number.
	rel, err := svc.CreateRequest(ctx, "t1", "u-alice", "13800138000", "需要用一下大模型")
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if rel.Status != StatusPending || len(notif.requests) != 1 {
		t.Fatalf("unexpected pending state: status=%s requests=%d", rel.Status, len(notif.requests))
	}

	// Bob accepts.
	rel, err = svc.RespondRequest(ctx, "t1", "u-bob", "m-bob-1", rel.ID, "accept")
	if err != nil {
		t.Fatalf("RespondRequest accept: %v", err)
	}
	if rel.Status != StatusActive || rel.TokenHash == "" || rel.TokenCiphertext == "" {
		t.Fatalf("expected active relation with encrypted token")
	}

	// Alice reconciles consumed list and receives decrypted token.
	consumed, err := svc.ListConsumerRelations(ctx, "t1", "u-alice")
	if err != nil || len(consumed) != 1 || consumed[0].Token == "" {
		t.Fatalf("expected 1 consumed share with token, got len=%d err=%v", len(consumed), err)
	}
	rawTok := consumed[0].Token

	// Token authentication succeeds.
	authRel, err := svc.AuthenticateShareToken(ctx, rawTok)
	if err != nil || authRel.ID != rel.ID {
		t.Fatalf("AuthenticateShareToken failed: %v", err)
	}

	// Bob syncs exposed models (multi-provider aggregated, with default, ordering, context & max output limits).
	synced, err := svc.SyncExposedModels(ctx, "t1", "u-bob", "m-bob-1", rel.ID, []ExposedModel{
		{ExposedModelID: "claude-sonnet", IsDefault: true, SortOrder: 0, Enabled: true, SupportsVision: true, ContextLength: 200000, MaxOutputTokens: 16384},
		{ExposedModelID: "deepseek-v3", IsDefault: false, SortOrder: 1, Enabled: true, ContextLength: 128000, MaxOutputTokens: 8192},
	})
	if err != nil {
		t.Fatalf("SyncExposedModels: %v", err)
	}
	if len(synced.Models) != 2 || synced.Models[0].ContextLength != 200000 || synced.Models[0].MaxOutputTokens != 16384 || synced.Models[1].ContextLength != 128000 || synced.Models[1].MaxOutputTokens != 8192 {
		t.Fatalf("expected context_length and max_output_tokens persisted, got %+v", synced.Models)
	}
	consumedWithModels, err := svc.ListConsumerRelations(ctx, "t1", "u-alice")
	if err != nil || len(consumedWithModels) != 1 || len(consumedWithModels[0].Models) != 2 {
		t.Fatalf("ListConsumerRelations with models: err=%v items=%+v", err, consumedWithModels)
	}
	if consumedWithModels[0].Models[0].ContextLength != 200000 || consumedWithModels[0].Models[0].MaxOutputTokens != 16384 {
		t.Fatalf("consumer batch query lost limits: %+v", consumedWithModels[0].Models[0])
	}

	// Bob pauses -> status becomes paused.
	paused, err := svc.PauseGrant(ctx, "t1", "u-bob", rel.ID)
	if err != nil || paused.Status != StatusPaused {
		t.Fatalf("PauseGrant: status=%v err=%v", paused, err)
	}

	// Bob resumes -> status becomes active.
	resumed, err := svc.ResumeGrant(ctx, "t1", "u-bob", "m-bob-1", rel.ID)
	if err != nil || resumed.Status != StatusActive {
		t.Fatalf("ResumeGrant: status=%v err=%v", resumed, err)
	}

	// Bob deletes -> token wiped, revoked notification sent, consumer list empty.
	if _, err := svc.DeleteGrant(ctx, "t1", "u-bob", rel.ID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if len(notif.revoked) != 1 || notif.revoked[0] != rel.ID {
		t.Fatalf("expected revoked notification, got %v", notif.revoked)
	}
	if _, err := svc.AuthenticateShareToken(ctx, rawTok); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected revoked token to fail auth, got %v", err)
	}
	consumed, _ = svc.ListConsumerRelations(ctx, "t1", "u-alice")
	if len(consumed) != 0 {
		t.Fatalf("expected 0 consumed shares after delete, got %d", len(consumed))
	}
	if len(bc.events) == 0 {
		t.Fatalf("expected WS broadcast events")
	}
}

func TestAgentShareIgnoreAndReaccept(t *testing.T) {
	ctx := context.Background()
	svc, notif, _ := newTestService(t)

	rel, err := svc.CreateRequest(ctx, "t1", "u-alice", "13800138000", "")
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	// Bob ignores -> settled, no result notification to Alice.
	rel, err = svc.RespondRequest(ctx, "t1", "u-bob", "", rel.ID, "ignore")
	if err != nil || rel.Status != StatusIgnored {
		t.Fatalf("RespondRequest ignore: %v", err)
	}
	if len(notif.results) != 0 {
		t.Fatalf("ignore should not notify consumer, got %v", notif.results)
	}
	// Bob can later accept an ignored request from the Agent Share tab.
	rel, err = svc.RespondRequest(ctx, "t1", "u-bob", "m-bob-1", rel.ID, "accept")
	if err != nil || rel.Status != StatusActive {
		t.Fatalf("RespondRequest accept from ignored: %v", err)
	}
	if len(notif.results) != 1 {
		t.Fatalf("expected accept notification, got %v", notif.results)
	}
}

func TestAgentShareSameAccountMultiInstance(t *testing.T) {
	ctx := context.Background()
	svc, notif, _ := newTestService(t)

	// Same account without machine ID is still rejected (legacy caller).
	if _, err := svc.CreateRequestFromMachine(ctx, "t1", "u-alice", "", "alice@example.com", ""); !errors.Is(err, ErrSelfShare) {
		t.Fatalf("expected ErrSelfShare without machineID, got %v", err)
	}

	// Machine B requests from its own account (to be served by Machine A).
	rel, err := svc.CreateRequestFromMachine(ctx, "t1", "u-alice", "m-home", "alice@example.com", "家里用公司电脑的模型")
	if err != nil {
		t.Fatalf("CreateRequestFromMachine same-account: %v", err)
	}
	if rel.ConsumerMachineID != "m-home" || len(notif.requests) != 1 {
		t.Fatalf("unexpected rel=%+v notif=%v", rel, notif.requests)
	}

	// Same-instance self-share accept is allowed (e.g. exposing an intranet API
	// through Hub/localrelay for Cloud Agent and MBot).
	selfRel, err := svc.RespondRequest(ctx, "t1", "u-alice", "m-home", rel.ID, "accept")
	if err != nil {
		t.Fatalf("RespondRequest same-machine accept failed: %v", err)
	}
	if selfRel.Status != StatusActive || selfRel.ProviderMachineID != "m-home" || selfRel.ConsumerMachineID != "m-home" {
		t.Fatalf("unexpected self-share accepted state: %+v", selfRel)
	}
	if selfRel.TokenHash == "" || selfRel.TokenCiphertext == "" {
		t.Fatalf("expected token generated for self-share accept, got %+v", selfRel)
	}

	// Repeating the request from the same consumer machine (m-home) must NOT create a duplicate.
	if dup, err := svc.CreateRequestFromMachine(ctx, "t1", "u-alice", "m-home", "alice@example.com", "again"); !errors.Is(err, ErrAlreadyExists) || dup == nil || dup.ID != rel.ID {
		t.Fatalf("expected ErrAlreadyExists for same machine m-home, got dup=%+v err=%v", dup, err)
	}

	// A different consumer machine (m-laptop) of the same account can still request its own share
	// and be accepted by another instance (m-office).
	rel2, err := svc.CreateRequestFromMachine(ctx, "t1", "u-alice", "m-laptop", "alice@example.com", "laptop")
	if err != nil {
		t.Fatalf("CreateRequestFromMachine from m-laptop: %v", err)
	}
	if rel2.ID == rel.ID || rel2.ConsumerMachineID != "m-laptop" {
		t.Fatalf("expected distinct relation for m-laptop, got %+v", rel2)
	}
	// Repeating a pending request from m-laptop reuses the existing pending relation.
	rel2Again, err := svc.CreateRequestFromMachine(ctx, "t1", "u-alice", "m-laptop", "alice@example.com", "laptop retry")
	if err != nil || rel2Again.ID != rel2.ID {
		t.Fatalf("expected pending reuse for m-laptop, got rel=%+v err=%v", rel2Again, err)
	}
	accepted, err := svc.RespondRequest(ctx, "t1", "u-alice", "m-office", rel2.ID, "accept")
	if err != nil {
		t.Fatalf("RespondRequest from m-office: %v", err)
	}
	if accepted.Status != StatusActive || accepted.ProviderMachineID != "m-office" || accepted.ConsumerMachineID != "m-laptop" {
		t.Fatalf("unexpected accepted state: %+v", accepted)
	}
}

func TestAgentShareCreateSelfShareNoApproval(t *testing.T) {
	ctx := context.Background()
	svc, notif, _ := newTestService(t)

	// Missing machine ID is still rejected.
	if _, err := svc.CreateSelfShare(ctx, "t1", "u-alice", "", "intranet"); !errors.Is(err, ErrSelfShare) {
		t.Fatalf("expected ErrSelfShare without machineID, got %v", err)
	}

	// Creates directly as active with token and no approval notification noise.
	rel, err := svc.CreateSelfShare(ctx, "t1", "u-alice", "m-office", "Cloud Agent intranet API")
	if err != nil {
		t.Fatalf("CreateSelfShare: %v", err)
	}
	if rel.Status != StatusActive || rel.ConsumerMachineID != "m-office" || rel.ProviderMachineID != "m-office" {
		t.Fatalf("unexpected self-share relation: %+v", rel)
	}
	if rel.Token == "" || rel.TokenHash == "" || rel.TokenCiphertext == "" {
		t.Fatalf("expected token populated on CreateSelfShare: %+v", rel)
	}
	if len(notif.requests) != 0 || len(notif.results) != 0 {
		t.Fatalf("expected no bell notifications for self-share, got req=%v res=%v", notif.requests, notif.results)
	}

	// Repeating CreateSelfShare on the same machine idempotently returns the same active relation + token.
	relAgain, err := svc.CreateSelfShare(ctx, "t1", "u-alice", "m-office", "retry")
	if err != nil {
		t.Fatalf("CreateSelfShare idempotent retry: %v", err)
	}
	if relAgain.ID != rel.ID || relAgain.Token != rel.Token {
		t.Fatalf("expected same active self-share on retry, got %+v vs %+v", relAgain, rel)
	}
}

func TestAgentShareTokenCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t)

	rel, err := svc.CreateRequest(ctx, "t1", "u-alice", "13800138000", "")
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if _, err := svc.RespondRequest(ctx, "t1", "u-bob", "m-bob-1", rel.ID, "accept"); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	consumed, err := svc.ListConsumerRelations(ctx, "t1", "u-alice")
	if err != nil || len(consumed) != 1 {
		t.Fatalf("ListConsumerRelations: len=%d err=%v", len(consumed), err)
	}
	tok := consumed[0].Token

	// Populate cache via Lite auth.
	got, err := svc.AuthenticateShareTokenLite(ctx, tok)
	if err != nil || got.Status != StatusActive {
		t.Fatalf("expected active from lite auth, got %+v err=%v", got, err)
	}

	// Pause must immediately invalidate cache.
	if _, err := svc.PauseGrant(ctx, "t1", "u-bob", rel.ID); err != nil {
		t.Fatalf("PauseGrant: %v", err)
	}
	got, err = svc.AuthenticateShareTokenLite(ctx, tok)
	if err != nil || got.Status != StatusPaused {
		t.Fatalf("expected paused immediately after PauseGrant, got %+v err=%v", got, err)
	}

	// Resume must immediately invalidate cache.
	if _, err := svc.ResumeGrant(ctx, "t1", "u-bob", "m-bob-1", rel.ID); err != nil {
		t.Fatalf("ResumeGrant: %v", err)
	}
	got, err = svc.AuthenticateShareTokenLite(ctx, tok)
	if err != nil || got.Status != StatusActive {
		t.Fatalf("expected active immediately after ResumeGrant, got %+v err=%v", got, err)
	}

	// Delete must immediately invalidate cache and reject token.
	if _, err := svc.DeleteGrant(ctx, "t1", "u-bob", rel.ID); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if _, err := svc.AuthenticateShareTokenLite(ctx, tok); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound immediately after DeleteGrant, got %v", err)
	}
}
