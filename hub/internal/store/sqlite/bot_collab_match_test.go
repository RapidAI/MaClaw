package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestBotCollabMatchSQLiteRepository(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider(Config{DSN: filepath.Join(t.TempDir(), "hub.db"), WAL: true})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer p.Close()
	if err := RunMigrations(p.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	st := NewStore(p)
	provider, ok := st.System.(store.BotCollabMatchRepositoryProvider)
	if !ok {
		t.Fatalf("systemRepo does not implement BotCollabMatchRepositoryProvider")
	}
	repo := provider.BotCollabMatchRepository()
	if repo == nil {
		t.Fatalf("BotCollabMatchRepository returned nil")
	}

	now := time.Now().UTC().Unix()
	if err := repo.UpsertCapabilityProfile(ctx, store.BotCapabilityProfileRow{
		TenantID: "t1", BotID: "bot_phone", OwnerUserID: "alice", ScopeKind: "own_cloud",
		OSFamily: "android", FormFactor: "phone", DesktopMode: "isolated", DesktopType: "android_phone",
		HasGUI: true, HasBrowser: true, Online: true, HealthState: "healthy", UpdatedAt: now,
	}); err != nil {
		t.Fatalf("UpsertCapabilityProfile: %v", err)
	}
	profiles, err := repo.ListCapabilityProfiles(ctx, "t1", "alice")
	if err != nil || len(profiles) != 1 || profiles[0].FormFactor != "phone" {
		t.Fatalf("ListCapabilityProfiles: len=%d err=%v", len(profiles), err)
	}

	// Owner-private auth_scope vs collab-visible runtime tag.
	if err := repo.UpsertCapabilityTag(ctx, store.BotCapabilityTagRow{
		TenantID: "t1", BotID: "bot_phone", TagKind: "auth_scope", TagName: "github", TagScope: "repo,workflow", Visibility: "owner", VerifiedAt: now,
	}); err != nil {
		t.Fatalf("UpsertCapabilityTag owner: %v", err)
	}
	if err := repo.UpsertCapabilityTag(ctx, store.BotCapabilityTagRow{
		TenantID: "t1", BotID: "bot_phone", TagKind: "runtime", TagName: "flutter", TagScope: "3.24", Visibility: "collab", VerifiedAt: now,
	}); err != nil {
		t.Fatalf("UpsertCapabilityTag collab: %v", err)
	}
	allTags, err := repo.ListCapabilityTags(ctx, "t1", []string{"bot_phone"}, true)
	if err != nil || len(allTags) != 2 {
		t.Fatalf("ListCapabilityTags(includeOwner=true): %d err=%v", len(allTags), err)
	}
	collabTags, err := repo.ListCapabilityTags(ctx, "t1", []string{"bot_phone"}, false)
	if err != nil || len(collabTags) != 1 || collabTags[0].TagName != "flutter" {
		t.Fatalf("ListCapabilityTags(includeOwner=false): %+v err=%v", collabTags, err)
	}

	// Delegation match idempotency + chain.
	if err := repo.RecordDelegationMatch(ctx, store.BotDelegationMatchRow{
		NoteID: "note_1", TenantID: "t1", ParentRunID: "run_1", ReqFingerprint: "fp_abc",
		FromBotID: "bot_a", MatchedBotID: "bot_phone", HopCount: 1, MatchLevel: "compatible",
		CompatPolicy: "compatible_auto", RequestedOS: "android", RequestedForm: "tablet",
		MatchedOS: "android", MatchedForm: "phone", SubstitutionSummary: "form_factor:tablet->phone", CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordDelegationMatch: %v", err)
	}
	found, ok, err := repo.FindDelegationMatchByIdempotency(ctx, "t1", "run_1", "fp_abc")
	if err != nil || !ok || found.MatchedBotID != "bot_phone" {
		t.Fatalf("FindDelegationMatchByIdempotency: ok=%v found=%+v err=%v", ok, found, err)
	}
	_ = repo.AppendDelegationChain(ctx, "note_1", 0, "bot_a")
	_ = repo.AppendDelegationChain(ctx, "note_1", 1, "bot_phone")
	chain, err := repo.ListDelegationChain(ctx, "note_1")
	if err != nil || len(chain) != 2 || chain[0] != "bot_a" || chain[1] != "bot_phone" {
		t.Fatalf("ListDelegationChain: %v err=%v", chain, err)
	}

	// Collab offer CAS single-winner + expiry.
	if err := repo.CreateCollabOffer(ctx, store.CollabOfferRow{
		OfferID: "offer_1", TenantID: "t1", OwnerUserID: "alice", FromBotID: "bot_a",
		Status: "open", MaxCandidates: 2, ExpiresAt: now + 30, CreatedAt: now,
	}, []string{"bot_b", "bot_c"}); err != nil {
		t.Fatalf("CreateCollabOffer: %v", err)
	}
	won1, err := repo.AwardCollabOfferCAS(ctx, "offer_1", "bot_b", now+1)
	if err != nil || !won1 {
		t.Fatalf("first CAS award: won=%v err=%v", won1, err)
	}
	won2, err := repo.AwardCollabOfferCAS(ctx, "offer_1", "bot_c", now+2)
	if err != nil || won2 {
		t.Fatalf("second CAS award must fail: won=%v err=%v", won2, err)
	}
	bids, err := repo.ListCollabOfferBids(ctx, "offer_1")
	if err != nil || len(bids) != 2 {
		t.Fatalf("ListCollabOfferBids: %+v err=%v", bids, err)
	}
	for _, b := range bids {
		if b.CandidateBotID == "bot_c" && b.Decision != "cancelled" {
			t.Fatalf("losing candidate bid should be cancelled, got %q", b.Decision)
		}
	}
}
