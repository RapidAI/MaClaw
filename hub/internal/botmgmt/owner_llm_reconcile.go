package botmgmt

import (
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	// ownerLLMReconcileEvery is how often the Hub compares the model config
	// it would write for an owner with the one that owner's MaClawSrv runs.
	ownerLLMReconcileEvery = 10 * time.Minute
	// ownerLLMReconcileFirstDelay lets the Hub finish booting first: the
	// MaClawSrv connection is not ready yet, and a push that fails is
	// simply tried again on the next tick.
	ownerLLMReconcileFirstDelay = 90 * time.Second
	// ownerLLMReconcileTimeout bounds one pass over the owners. Every owner
	// is one remote write, so a hub with many owners needs the room.
	ownerLLMReconcileTimeout = 5 * time.Minute
)

// StartOwnerLLMReconcile keeps every owner's model config on their
// MaClawSrv in step with what the Hub would write for them.
//
// The config is written when the owner picks a model, when a bot is opened
// and when a message arrives. A bot that runs on its own schedule - a
// wakeup, a desktop task - never passes through those paths, so a Hub that
// changed what it writes left that MaClawSrv on the old config until the
// owner happened to talk to the Hub again. An owner whose models are all
// their own kept running the official service on every path that reads the
// flat route (assistant turn, intent tree, reply rewrite) for as long as
// that stayed true.
//
// The stamp decides: the Hub records what it wrote, and the same derivation
// produces the same stamp. A stamp that moved means the config on that
// MaClawSrv is stale and is written again. An owner whose stamp still
// matches is left alone, so a healthy MaClawSrv is never rewritten.
func (s *Service) StartOwnerLLMReconcile() {
	if s == nil || s.OwnerLLM == nil {
		return
	}
	// A test binary must not run a loop that rewrites a settings store
	// ninety seconds into the run.
	if testing.Testing() {
		return
	}
	s.ownerLLMReconcileOnce.Do(func() {
		go s.ownerLLMReconcileLoop()
	})
}

func (s *Service) ownerLLMReconcileLoop() {
	time.Sleep(ownerLLMReconcileFirstDelay)
	t := time.NewTicker(ownerLLMReconcileEvery)
	defer t.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), ownerLLMReconcileTimeout)
		s.reconcileOwnerLLMOnce(ctx)
		cancel()
		<-t.C
	}
}

// reconcileOwnerLLMOnce is one pass over every tenant this Hub knows.
func (s *Service) reconcileOwnerLLMOnce(ctx context.Context) {
	if s == nil || s.OwnerLLM == nil {
		return
	}
	for _, tenantID := range s.ownerLLMReconcileTenants(ctx) {
		s.reconcileOwnerLLMTenant(ctx, tenantID)
	}
}

// reconcileOwnerLLMTenant rewrites the owner configs of one tenant whose
// stamp no longer matches what the Hub would write today.
func (s *Service) reconcileOwnerLLMTenant(ctx context.Context, tenantID string) {
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return
	}
	for _, principal := range rec.Principals {
		s.reconcileOwnerLLMPush(ctx, tenantID, rec, strings.TrimSpace(principal.HubUserID), "", principal)
	}
	for _, link := range rec.NodeLinks {
		view, ok := nodeView(rec, link.NodeID)
		if !ok {
			continue
		}
		for _, principal := range link.Principals {
			s.reconcileOwnerLLMPush(ctx, tenantID, view, strings.TrimSpace(principal.HubUserID), link.NodeID, principal)
		}
	}
}

// reconcileOwnerLLMPush writes one owner's model config when the stamp says
// the MaClawSrv still runs an older one.
//
// The stamp is compared before anything is written, so a config that is
// already current costs one read and no write. That matters: a write
// rewrites the whole user config on that MaClawSrv and clears the dynamic
// capability contracts with it.
func (s *Service) reconcileOwnerLLMPush(ctx context.Context, tenantID string, rec record, hubUserID, nodeID string, principal ownerPrincipal) {
	if strings.TrimSpace(hubUserID) == "" {
		return
	}
	// A principal without a viewer token never had a config written: the
	// first bot open writes it, and there is nothing stale to repair.
	token := strings.TrimSpace(principal.LLMViewerToken)
	if token == "" {
		return
	}
	// A row that is not the provisioned row for that Hub user cannot carry
	// a config. Writing one for it would only make the next command miss
	// it and mint another token.
	if !ownerRowProvisioned(principal) {
		return
	}
	endpoint := strings.TrimSpace(s.OwnerLLM.PublicLLMBaseURL(ctx))
	if endpoint == "" {
		return
	}
	choice, _, err := s.persistedOwnerBotLLM(ctx, tenantID, hubUserID)
	if err != nil {
		return
	}
	stamp := ownerLLMStamp(s.llmSettingsSnapshot(ctx, tenantID), choice)
	if strings.TrimSpace(nodeID) != "" {
		stamp = localDesktopLLMStamp(choice)
	}
	if s.ownerLLMConfigCurrent(ctx, tenantID, hubUserID, nodeID, token, endpoint, stamp) {
		return
	}
	if err := s.writeBotOwnerLLM(ctx, tenantID, rec, hubUserID, false); err != nil {
		log.Printf("[owner-llm-reconcile] could not write the model config for owner=%s tenant=%s node=%s: %v", hubUserID, tenantID, nodeID, err)
		return
	}
	log.Printf("[owner-llm-reconcile] rewrote the model config for owner=%s tenant=%s node=%s", hubUserID, tenantID, nodeID)
}

// ownerRowProvisioned reports whether this row is the provisioned row for
// that Hub user. A stub that only shares the user id is not that row.
func ownerRowProvisioned(p ownerPrincipal) bool {
	return strings.TrimSpace(p.HubUserID) != "" &&
		strings.TrimSpace(p.TenantID) != "" &&
		strings.TrimSpace(p.UserID) != "" &&
		strings.TrimSpace(p.APIKey) != "" &&
		strings.TrimSpace(p.APISecret) != ""
}

// ownerLLMReconcileTenants lists the tenants to reconcile: the default one,
// every tenant this Hub knows about, and every tenant this Hub has loaded a
// bot record for.
//
// The known list matters on a hub with several tenants: a tenant whose
// owners never talk to the Hub still has bots that run on their own
// schedule, and their configs have to converge as well.
func (s *Service) ownerLLMReconcileTenants(ctx context.Context) []string {
	out := []string{store.DefaultTenantID}
	seen := map[string]bool{store.DefaultTenantID: true}
	add := func(tenantID string) {
		tenantID = store.NormalizeTenantID(tenantID)
		if tenantID == "" || seen[tenantID] {
			return
		}
		seen[tenantID] = true
		out = append(out, tenantID)
	}
	if s.Tenants != nil {
		if list, err := s.Tenants(ctx); err == nil {
			for _, tenantID := range list {
				add(tenantID)
			}
		}
	}
	s.ownerLLMTenantMu.Lock()
	defer s.ownerLLMTenantMu.Unlock()
	for tenantID := range s.ownerLLMTenants {
		add(tenantID)
	}
	return out
}

// noteOwnerLLMTenant records a tenant whose bot record this Hub touched, so
// a later reconcile pass looks at it even when the owner never talks to the
// Hub again.
func (s *Service) noteOwnerLLMTenant(tenantID string) {
	if s == nil {
		return
	}
	tenantID = store.NormalizeTenantID(tenantID)
	s.ownerLLMTenantMu.Lock()
	defer s.ownerLLMTenantMu.Unlock()
	if s.ownerLLMTenants == nil {
		s.ownerLLMTenants = map[string]bool{}
	}
	s.ownerLLMTenants[tenantID] = true
}
