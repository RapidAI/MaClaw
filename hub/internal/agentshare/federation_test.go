package agentshare

import (
	"context"
	"errors"
	"testing"
)

func TestAgentShareCrossHubFederationLifecycle(t *testing.T) {
	ctx := context.Background()
	consumerHub, cNotif, _ := newTestService(t) // simulates hub.mypapers.top
	providerHub, pNotif, _ := newTestService(t) // simulates hub.maclaw.top

	const secret = "fed-secret-0123456789abcdef0123456789abcdef"

	// 1. User on hub.mypapers.top sends request to user on hub.maclaw.top.
	outRel, err := consumerHub.CreateFederatedRequestOut(
		ctx, "t-paper", "u-alice", "bob@maclaw.top", "请共享一下 Claude",
		"https://hub.mypapers.top", "https://hub.maclaw.top", "t-maclaw", secret,
	)
	if err != nil {
		t.Fatalf("CreateFederatedRequestOut: %v", err)
	}
	if outRel.Status != StatusPending || outRel.ProviderHubURL != "https://hub.maclaw.top" {
		t.Fatalf("unexpected outRel: %+v", outRel)
	}

	// 2. hub.maclaw.top receives the federated request and notifies Bob.
	inRel, err := providerHub.ReceiveFederatedRequest(ctx, Relation{
		ID:               outRel.ID,
		TenantID:         "t-maclaw",
		ConsumerUserID:   outRel.ConsumerUserID,
		ConsumerContact:  outRel.ConsumerContact,
		ConsumerName:     outRel.ConsumerName,
		ProviderUserID:   "u-bob",
		ProviderContact:  "bob@maclaw.top",
		ProviderName:     "Bob",
		Note:             outRel.Note,
		ConsumerHubURL:   "https://hub.mypapers.top",
		ProviderHubURL:   "https://hub.maclaw.top",
		FederationSecret: secret,
	})
	if err != nil {
		t.Fatalf("ReceiveFederatedRequest: %v", err)
	}
	if len(pNotif.requests) != 1 || pNotif.requests[0] != outRel.ID {
		t.Fatalf("expected provider notification on hub.maclaw.top, got %v", pNotif.requests)
	}

	// 3. Bob accepts on hub.maclaw.top -> token is minted and relayed to hub.mypapers.top.
	accepted, err := providerHub.RespondRequest(ctx, "t-maclaw", "u-bob", "m-bob-1", inRel.ID, "accept")
	if err != nil {
		t.Fatalf("RespondRequest accept: %v", err)
	}
	rawTok := providerHub.DecryptRelationToken(accepted)
	if rawTok == "" {
		t.Fatalf("expected decrypted token on provider hub")
	}
	if _, err := consumerHub.ApplyFederatedEvent(ctx, outRel.ID, "accept", accepted.ProviderUserID, accepted.ProviderName, accepted.ProviderContact, rawTok, nil); err != nil {
		t.Fatalf("ApplyFederatedEvent accept: %v", err)
	}
	if len(cNotif.results) != 1 {
		t.Fatalf("expected accept result notification on hub.mypapers.top")
	}
	// Both hubs authenticate the exact same bearer token.
	if _, err := consumerHub.AuthenticateShareToken(ctx, rawTok); err != nil {
		t.Fatalf("consumerHub AuthenticateShareToken: %v", err)
	}
	if _, err := providerHub.AuthenticateShareToken(ctx, rawTok); err != nil {
		t.Fatalf("providerHub AuthenticateShareToken: %v", err)
	}

	// 4. Models synced from hub.maclaw.top -> hub.mypapers.top.
	models := []ExposedModel{{ExposedModelID: "claude-sonnet", IsDefault: true, Enabled: true}}
	if _, err := consumerHub.ApplyFederatedEvent(ctx, outRel.ID, "models_updated", "", "", "", "", models); err != nil {
		t.Fatalf("ApplyFederatedEvent models_updated: %v", err)
	}
	got, _ := consumerHub.GetRelation(ctx, outRel.ID)
	if got == nil || len(got.Models) != 1 || got.Models[0].ExposedModelID != "claude-sonnet" {
		t.Fatalf("expected synced model on consumerHub, got %+v", got)
	}

	// 5. Pause -> Resume -> Revoke propagated to hub.mypapers.top.
	if _, err := consumerHub.ApplyFederatedEvent(ctx, outRel.ID, "pause", "", "", "", "", nil); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if rel, _ := consumerHub.GetRelation(ctx, outRel.ID); rel.Status != StatusPaused {
		t.Fatalf("expected paused, got %s", rel.Status)
	}
	if _, err := consumerHub.ApplyFederatedEvent(ctx, outRel.ID, "resume", "", "", "", "", nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := consumerHub.ApplyFederatedEvent(ctx, outRel.ID, "revoke", "", "", "", "", nil); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if len(cNotif.revoked) != 1 {
		t.Fatalf("expected revoked notification on consumerHub")
	}
	if _, err := consumerHub.AuthenticateShareToken(ctx, rawTok); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected revoked token rejected on consumerHub, got %v", err)
	}
}
