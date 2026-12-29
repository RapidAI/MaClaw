package hubs

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func TestSiblingClusterRegistrationPreservesSecretAndRejectsHijack(t *testing.T) {
	ctx := context.Background()
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	clk := wire.NewFakeClock(1_700_000_000_000)

	cs, err := hubcluster.NewStore(ctx, provider.Write, provider.Read, clk)
	if err != nil {
		t.Fatalf("new hubcluster store: %v", err)
	}
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	svc.SetClusterStore(cs)

	// 1. Node 1 registers fresh Hub cluster with canonical URL + 2 domains.
	res1, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID:     "inst-node-1",
		OwnerEmail:         "owner@corp.example.com",
		Name:               "Corp Hub Cluster",
		BaseURL:            "https://hub1.corp.example.com",
		Host:               "hub1.corp.example.com",
		Port:               443,
		Visibility:         "private",
		EnrollmentMode:     "open",
		ClusterID:          "cls-corp-prod",
		NodeID:             "hub-s0-n1",
		ShardID:            "shard-0",
		NodeFQDN:           "hub1.corp.example.com",
		NodeRole:           "active",
		CanonicalPublicURL: "https://hub.corp.example.com",
		ClusterDomains:     []string{"https://hub1.corp.example.com", "https://hub2.corp.example.com"},
	})
	if err != nil {
		t.Fatalf("node 1 register failed: %v", err)
	}
	if !res1.PendingConfirmation {
		t.Fatalf("expected initial registration pending confirmation")
	}
	tok := tokenFromURL(mailer.lastConfirmURL)
	if tok == "" {
		t.Fatalf("expected confirmation token in email URL %q", mailer.lastConfirmURL)
	}
	if err := svc.ConfirmRegistration(ctx, tok); err != nil {
		t.Fatalf("confirm node 1 registration: %v", err)
	}

	// 2. Sibling Node 2 joins the same cluster_id with the shared RecoverySecret.
	res2, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID:     "inst-node-2",
		OwnerEmail:         "owner@corp.example.com",
		RecoverySecret:     res1.HubSecret,
		Name:               "Corp Hub Cluster",
		BaseURL:            "https://hub2.corp.example.com",
		Host:               "hub2.corp.example.com",
		Port:               443,
		Visibility:         "private",
		EnrollmentMode:     "open",
		ClusterID:          "cls-corp-prod",
		NodeID:             "hub-s0-n2",
		ShardID:            "shard-0",
		NodeFQDN:           "hub2.corp.example.com",
		NodeRole:           "active",
		CanonicalPublicURL: "https://hub.corp.example.com",
		ClusterDomains:     []string{"https://hub1.corp.example.com", "https://hub2.corp.example.com"},
	})
	if err != nil {
		t.Fatalf("node 2 sibling register failed: %v", err)
	}
	if res2.HubID != res1.HubID {
		t.Fatalf("expected sibling node 2 to bind to logical hub_id %q, got %q", res1.HubID, res2.HubID)
	}
	if res2.HubSecret != res1.HubSecret {
		t.Fatalf("sibling node 2 join must NOT rotate cluster hub_secret (would break node 1)")
	}
	if res2.PendingConfirmation {
		t.Fatalf("confirmed cluster sibling join must not revert to pending confirmation")
	}

	// Verify Node 1's original secret STILL authenticates AND hub_instances.BaseURL/InstallationID were preserved!
	if err := svc.VerifyHubSecret(ctx, res1.HubID, res1.HubSecret); err != nil {
		t.Fatalf("node 1 secret invalidated after node 2 join: %v", err)
	}
	hubRow, err := st.Hubs.GetByID(ctx, res1.HubID)
	if err != nil || hubRow == nil {
		t.Fatalf("load hub instance: %v", err)
	}
	if hubRow.BaseURL != "https://hub1.corp.example.com" || hubRow.InstallationID != "inst-node-1" {
		t.Fatalf("sibling join overwrote primary hub metadata: base_url=%q inst=%q", hubRow.BaseURL, hubRow.InstallationID)
	}
	eps, err := cs.ListEndpoints(ctx, res1.HubID)
	if err != nil || len(eps) != 2 {
		t.Fatalf("expected 2 bound endpoints under %s, got %+v err=%v", res1.HubID, eps, err)
	}

	// 3. Cross-owner attempt to attach to an existing cluster_id MUST be rejected!
	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst-attacker",
		OwnerEmail:     "attacker@evil.example.com",
		RecoverySecret: res1.HubSecret,
		Name:           "Evil Node",
		BaseURL:        "https://evil.example.com",
		ClusterID:      "cls-corp-prod",
		NodeID:         "evil-n1",
	}); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("expected ErrHubUnauthorized for cross-owner cluster_id hijack, got %v", err)
	}

	// 4. Same-owner attempt with wrong RecoverySecret MUST be rejected!
	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst-node-3",
		OwnerEmail:     "owner@corp.example.com",
		RecoverySecret: "wrong-secret",
		Name:           "Corp Hub Cluster",
		BaseURL:        "https://hub3.corp.example.com",
		ClusterID:      "cls-corp-prod",
		NodeID:         "hub-s0-n3",
	}); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("expected ErrHubUnauthorized for bad recovery secret, got %v", err)
	}

	// 5. Multi-domain OriginIsRegisteredHub must trust primary, canonical, and secondary cluster domains
	// while rejecting scheme/port spoofing and unregistered origins.
	for _, tc := range []struct {
		origin string
		want   bool
	}{
		{"https://hub1.corp.example.com", true},
		{"https://hub2.corp.example.com", true},
		{"https://hub.corp.example.com:443", true},
		{"http://hub2.corp.example.com:9999", false},
		{"https://unregistered.corp.example.com", false},
	} {
		got, err := svc.OriginIsRegisteredHub(ctx, tc.origin)
		if err != nil || got != tc.want {
			t.Fatalf("OriginIsRegisteredHub(%q) = (%v, %v), want (%v, nil)", tc.origin, got, err, tc.want)
		}
	}
}
