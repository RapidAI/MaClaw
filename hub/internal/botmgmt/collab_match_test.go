package botmgmt

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

func setupCollabMatchTestService(t *testing.T, rec record) (*Service, store.BotCollabMatchRepository) {
	t.Helper()
	p, err := sqlite.NewProvider(sqlite.Config{DSN: filepath.Join(t.TempDir(), "hub.db"), WAL: true})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	if err := sqlite.RunMigrations(p.Write); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	st := sqlite.NewStore(p)
	svc := NewService(st.System)
	ctx := context.Background()
	if err := svc.save(ctx, "t1", rec); err != nil {
		t.Fatalf("save record: %v", err)
	}
	repo := svc.collabMatchRepo()
	if repo == nil {
		t.Fatal("collabMatchRepo returned nil")
	}
	return svc, repo
}

func TestMatchCollaboratorAndroidTabletDowngradesToPhoneWithSubstitution(t *testing.T) {
	rec := record{
		Bots: []Bot{
			{ID: "bot_a", Name: "DevBot", OwnerUserID: "alice", InstanceID: "inst_a", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_phone", Name: "PhoneBot", OwnerUserID: "alice", InstanceID: "inst_phone", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidPhone},
			{ID: "bot_linux", Name: "LinuxBot", OwnerUserID: "alice", InstanceID: "inst_linux", DesktopMode: desktop.BotDesktopModeIsolated},
		},
	}
	svc, _ := setupCollabMatchTestService(t, rec)
	ctx := context.Background()

	// 1. compatible_auto: prefers android_tablet, falls back to android_phone with explicit substitution.
	res, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustOS:           "android",
		PreferFormFactor: "tablet",
		CompatPolicy:     CompatPolicyCompatibleAuto,
	})
	if err != nil {
		t.Fatalf("MatchCollaborator: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].BotID != "bot_phone" {
		t.Fatalf("expected bot_phone fallback, got %+v", res.Candidates)
	}
	if res.Candidates[0].MatchLevel != MatchLevelCompatible || res.Candidates[0].Substitution != "form_factor:tablet->phone" {
		t.Fatalf("unexpected match metadata: %+v", res.Candidates[0])
	}

	// 2. strict policy refuses downgrade and surfaces alternatives + gap reason.
	strictRes, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustOS:           "android",
		PreferFormFactor: "tablet",
		CompatPolicy:     CompatPolicyStrict,
	})
	if err != nil {
		t.Fatalf("MatchCollaborator strict: %v", err)
	}
	if len(strictRes.Candidates) != 0 || len(strictRes.Alternatives) != 1 || strictRes.GapReason == "" {
		t.Fatalf("expected strict gap with 1 alternative, got %+v", strictRes)
	}

	// 3. compatible_confirm returns NeedsConfirm=true without auto-selecting.
	confirmRes, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustOS:           "android",
		PreferFormFactor: "tablet",
		CompatPolicy:     CompatPolicyCompatibleConfirm,
	})
	if err != nil {
		t.Fatalf("MatchCollaborator confirm: %v", err)
	}
	if !confirmRes.NeedsConfirm || len(confirmRes.Alternatives) != 1 {
		t.Fatalf("expected NeedsConfirm=true with alternative, got %+v", confirmRes)
	}
}

func TestMatchCollaboratorAuthScopeLoopGuardPrivacyAndHealth(t *testing.T) {
	rec := record{
		Bots: []Bot{
			{ID: "bot_a", Name: "BotA", OwnerUserID: "alice", InstanceID: "inst_a", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_b", Name: "BotB", OwnerUserID: "alice", InstanceID: "inst_b", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_c", Name: "BotC", OwnerUserID: "alice", InstanceID: "inst_c", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_guest", Name: "GuestTablet", OwnerUserID: "bob", InstanceID: "inst_g", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidTablet},
		},
		Collabs: []*CollabInvite{
			{
				ID: "collab_1", Status: CollabAccepted, FromUserID: "alice", ToUserID: "bob",
				SharedBotIDs: []string{"bot_guest"},
			},
		},
	}
	svc, repo := setupCollabMatchTestService(t, rec)
	ctx := context.Background()

	// bot_b has github:repo,workflow; bot_c only has github:repo.
	_ = svc.UpsertBotCapabilityTag(ctx, "t1", "", "bot_b", "auth_scope", "github", "repo,workflow", "owner")
	_ = svc.UpsertBotCapabilityTag(ctx, "t1", "", "bot_c", "auth_scope", "github", "repo", "owner")

	res, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustTags: []CollabTagReq{{Kind: "auth_scope", Name: "github", Scope: "workflow"}},
	})
	if err != nil {
		t.Fatalf("MatchCollaborator auth_scope: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].BotID != "bot_b" {
		t.Fatalf("expected only bot_b with github:workflow, got %+v", res.Candidates)
	}

	// Mark bot_b auth_blocked -> must be excluded.
	_ = svc.SetBotHealthState(ctx, "t1", "alice", "bot_b", HealthStateAuthBlocked)
	blockedRes, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustTags: []CollabTagReq{{Kind: "auth_scope", Name: "github", Scope: "workflow"}},
	})
	if err != nil || len(blockedRes.Candidates) != 0 {
		t.Fatalf("auth_blocked bot must not match, got %+v err=%v", blockedRes, err)
	}

	// Privacy boundary: collab_guest excluded when AllowCollabBots=false, included when true.
	noCollab, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustOS: "android", MustFormFactor: "tablet",
	})
	if err != nil || len(noCollab.Candidates) != 0 {
		t.Fatalf("expected collab guest excluded by default, got %+v err=%v", noCollab, err)
	}
	withCollab, err := svc.MatchCollaborator(ctx, "t1", "alice", "bot_a", "", CollabRequirements{
		MustOS: "android", MustFormFactor: "tablet", AllowCollabBots: true,
	})
	if err != nil || len(withCollab.Candidates) != 1 || withCollab.Candidates[0].BotID != "bot_guest" {
		t.Fatalf("expected collab guest tablet matched when allowed, got %+v err=%v", withCollab, err)
	}

	// botTeamMetadata must preserve collab guest real desktop_mode & desktop_type.
	meta := botTeamMetadata(&rec, "alice")
	if !strings.Contains(meta, "bot_guest\tGuestTablet#bob\tfalse\tcollab\tisolated\tandroid_tablet") {
		t.Fatalf("botTeamMetadata lost collab desktop kind: %q", meta)
	}

	// Delegation chain loop & max hops guard.
	_ = repo.AppendDelegationChain(ctx, "root_1", 0, "bot_a")
	_ = repo.AppendDelegationChain(ctx, "root_1", 1, "bot_b")
	_ = repo.AppendDelegationChain(ctx, "root_1", 2, "bot_c")
	_, loopErr := svc.MatchCollaborator(ctx, "t1", "alice", "bot_c", "root_1", CollabRequirements{MustOS: "linux"})
	if loopErr != ErrDelegationLoopDetected {
		t.Fatalf("expected ErrDelegationLoopDetected at hop limit, got %v", loopErr)
	}
}

func TestPhase2ControlledRFPOfferEarlyStopCASAndDirectorySyncPrivacy(t *testing.T) {
	rec := record{
		Bots: []Bot{
			{ID: "bot_a", Name: "BotA", OwnerUserID: "alice", InstanceID: "inst_a", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_b", Name: "BotB", OwnerUserID: "alice", InstanceID: "inst_b", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_c", Name: "BotC", OwnerUserID: "alice", InstanceID: "inst_c", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_d", Name: "BotD", OwnerUserID: "alice", InstanceID: "inst_d", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_e", Name: "BotE", OwnerUserID: "alice", InstanceID: "inst_e", DesktopMode: desktop.BotDesktopModeIsolated},
		},
	}
	svc, repo := setupCollabMatchTestService(t, rec)
	ctx := context.Background()

	offer, cands, err := svc.StartCollabOffer(ctx, "t1", "alice", "bot_a", "", "run_parent", CollabRequirements{
		MustOS:       "linux",
		DynamicCheck: "browser_logged_in_github",
	}, "push release", 30*time.Second)
	if err != nil {
		t.Fatalf("StartCollabOffer: %v", err)
	}
	// Hard guardrail: Top-K <= 3 even when 4 candidates exist.
	if len(cands) != 3 {
		t.Fatalf("expected Top-K capped at 3, got %d", len(cands))
	}

	// Concurrent bids: one high-confidence exact accept triggers early-stop + CAS single winner.
	var wg sync.WaitGroup
	var res1, res2 CollabOfferResolution
	wg.Add(2)
	go func() {
		defer wg.Done()
		res1, _ = svc.SubmitCollabOfferBid(ctx, offer.OfferID, cands[0].BotID, "accept", MatchLevelExact, 95, "")
	}()
	go func() {
		defer wg.Done()
		res2, _ = svc.SubmitCollabOfferBid(ctx, offer.OfferID, cands[1].BotID, "accept", MatchLevelExact, 90, "")
	}()
	wg.Wait()

	finalOffer, ok, err := repo.GetCollabOffer(ctx, offer.OfferID)
	if err != nil || !ok || finalOffer.Status != "awarded" || finalOffer.WinnerBotID == "" {
		t.Fatalf("expected single CAS awarded winner, got offer=%+v res1=%+v res2=%+v err=%v", finalOffer, res1, res2, err)
	}

	// Cross-Hub directory sync must drop private auth_scope tags and force visibility=collab.
	if err := svc.ApplyDirectoryCapabilitySync(ctx, "t1", "alice", "hub_remote_1", cb.DirectoryCapabilitySyncPayload{
		CollabID: "collab_x", BotID: "remote_bot_1", OSFamily: "android", FormFactor: "tablet",
		DesktopMode: "isolated", DesktopType: "android_tablet", HasGUI: true, HasBrowser: true, Online: true,
		Tags: []cb.CapabilityTagSummary{
			{Kind: "auth_scope", Name: "github", Scope: "repo,workflow"},
			{Kind: "runtime", Name: "flutter", Scope: "3.24"},
		},
	}); err != nil {
		t.Fatalf("ApplyDirectoryCapabilitySync: %v", err)
	}
	tags, err := repo.ListCapabilityTags(ctx, "t1", []string{"remote_bot_1"}, true)
	if err != nil || len(tags) != 1 || tags[0].TagKind != "runtime" || tags[0].Visibility != "collab" {
		t.Fatalf("expected auth_scope stripped and runtime visibility=collab, got %+v err=%v", tags, err)
	}
}

func TestPostBotDelegateFromInstanceRequirementsAutoMatchAndIdempotency(t *testing.T) {
	rec := record{
		Bots: []Bot{
			{ID: "bot_dev", Name: "DevBot", OwnerUserID: "alice", InstanceID: "inst_dev", DesktopMode: desktop.BotDesktopModeIsolated},
			{ID: "bot_phone", Name: "PhoneBot", OwnerUserID: "alice", InstanceID: "inst_phone", DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktop.BotDesktopTypeAndroidPhone},
		},
	}
	svc, repo := setupCollabMatchTestService(t, rec)
	ctx := context.Background()

	req := &CollabRequirements{
		MustOS:           "android",
		PreferFormFactor: "tablet",
		CompatPolicy:     CompatPolicyCompatibleAuto,
	}
	note, err := svc.PostBotDelegateFromInstance(ctx, "t1", "alice", "inst_dev", BotCrossNote{
		Text:         "安装 APK 跑回归",
		Order:        "请安装 app-release.apk 并执行功能回归",
		ParentRunID:  "run_parent_1",
		Requirements: req,
	})
	if err != nil {
		t.Fatalf("PostBotDelegateFromInstance: %v", err)
	}
	if note.Target != "bot_phone" || note.TargetName != "PhoneBot" {
		t.Fatalf("expected auto-matched bot_phone/PhoneBot, got target=%q name=%q", note.Target, note.TargetName)
	}
	if note.MatchLevel != MatchLevelCompatible || note.Substitution != "form_factor:tablet->phone" {
		t.Fatalf("unexpected match metadata: level=%q sub=%q", note.MatchLevel, note.Substitution)
	}
	if !strings.Contains(note.Order, "[协作兼容降级声明]") || !strings.Contains(note.Order, "form_factor:tablet->phone") {
		t.Fatalf("expected substitution caveat injected in order, got %q", note.Order)
	}

	// Idempotent replay with same parent_run_id + requirements must return Duplicate=true.
	dup, err := svc.PostBotDelegateFromInstance(ctx, "t1", "alice", "inst_dev", BotCrossNote{
		Text:         "安装 APK 跑回归",
		Order:        "请安装 app-release.apk 并执行功能回归",
		ParentRunID:  "run_parent_1",
		Requirements: req,
	})
	if err != nil {
		t.Fatalf("PostBotDelegateFromInstance replay: %v", err)
	}
	if !dup.Duplicate || dup.ID != note.ID {
		t.Fatalf("expected idempotent duplicate for note %q, got %+v", note.ID, dup)
	}

	// Verify delegation chain persisted so second hop cannot route back to bot_dev.
	chain, err := repo.ListDelegationChain(ctx, note.ID)
	if err != nil || len(chain) != 2 || chain[0] != "bot_dev" || chain[1] != "bot_phone" {
		t.Fatalf("expected persisted delegation chain [bot_dev bot_phone], got %v err=%v", chain, err)
	}
}
