package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The admin bound this account to a node with a maclawsrv. That binding is
// where the account's new bots run: the client has nothing to offer, so it
// does not get a say.
func TestBoundNodeHostsTheNewBots(t *testing.T) {
	publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeNodeStub(w, r, "public-token")
	}))
	defer publicSrv.Close()
	nodeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeNodeStub(w, r, "node-token")
	}))
	defer nodeSrv.Close()

	svc, settings := newStubService(publicSrv)
	useDirectNodeDial(svc)
	alice := ownerPrincipal{HubUserID: "alice", TenantID: "t1", UserID: "u-alice", APIKey: "ak-alice", APISecret: "sk-alice"}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL: publicSrv.URL, AccessToken: "public-access", AdminSecret: "public-admin",
		Grants:     []Grant{{ID: "g-a", Scope: ScopeUser, TargetID: "alice"}},
		Principals: []ownerPrincipal{alice},
		NodeLinks: []nodeLink{{
			NodeID: "node-1", BaseURL: nodeSrv.URL, AdminSecret: "node-admin",
			Principals: []ownerPrincipal{alice},
		}},
		OwnerNode: map[string]string{"alice": "node-1"},
	})
	ctx := context.Background()
	yes := true
	bound, err := svc.CreateBotForUserDesktop(ctx, "tenant-a", "alice", "bound bot", "", &yes)
	if err != nil {
		t.Fatal(err)
	}
	if bound.NodeID != "node-1" || bound.InstanceID != "inst-node-token" {
		t.Fatalf("bound bot = %+v", bound)
	}
	// A client with no node to offer sends no choice at all, so the
	// binding still decides.
	picked, err := svc.CreateBotForUserDesktopKindWithComputerChoice(ctx, "tenant-a", "alice", "no choice", "", &yes, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if picked.NodeID != "node-1" || picked.InstanceID != "inst-node-token" {
		t.Fatalf("no choice = %+v", picked)
	}
	// The public srv on purpose is the one thing that overrides the binding.
	cloud := ""
	public, err := svc.CreateBotForUserDesktopKindWithComputerChoice(ctx, "tenant-a", "alice", "cloud bot", "", &yes, &cloud, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if public.NodeID != "" || public.InstanceID != "inst-public-token" {
		t.Fatalf("cloud bot = %+v", public)
	}
}

// A bound node without a maclawsrv cannot host anything: the account keeps
// the public srv instead of losing the bot to a failed creation.
func TestBoundNodeWithoutSrvKeepsThePublicSrv(t *testing.T) {
	publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeNodeStub(w, r, "public-token")
	}))
	defer publicSrv.Close()

	svc, settings := newStubService(publicSrv)
	alice := ownerPrincipal{HubUserID: "alice", TenantID: "t1", UserID: "u-alice", APIKey: "ak-alice", APISecret: "sk-alice"}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL: publicSrv.URL, AccessToken: "public-access", AdminSecret: "public-admin",
		Grants:     []Grant{{ID: "g-a", Scope: ScopeUser, TargetID: "alice"}},
		Principals: []ownerPrincipal{alice},
		// The node is bound but the hub never learned its maclawsrv.
		OwnerNode: map[string]string{"alice": "node-1"},
	})
	ctx := context.Background()
	yes := true
	bot, err := svc.CreateBotForUserDesktop(ctx, "tenant-a", "alice", "fallback bot", "", &yes)
	if err != nil {
		t.Fatal(err)
	}
	if bot.NodeID != "" || bot.InstanceID != "inst-public-token" {
		t.Fatalf("bot = %+v", bot)
	}
}

// The quota tells the create-bot panel where a new bot will run.
func TestDesktopQuotaNamesTheDefaultNode(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeNodeStub(w, r, "public-token")
	}))
	defer stub.Close()
	svc, settings := newStubService(stub)
	svc.NodeDisplayName = func(context.Context, string, string) string { return "10.58.34.75" }
	alice := ownerPrincipal{HubUserID: "alice", TenantID: "t1", UserID: "u-alice", APIKey: "ak-alice", APISecret: "sk-alice"}
	seedRecord(t, settings, "tenant-a", record{
		BaseURL: "http://public.example", AccessToken: "public-access", AdminSecret: "public-admin",
		Grants:     []Grant{{ID: "g-a", Scope: ScopeUser, TargetID: "alice"}},
		Principals: []ownerPrincipal{alice},
		NodeLinks: []nodeLink{{
			NodeID: "node-1", BaseURL: "http://srv.node-1.example", AdminSecret: "node-admin",
			Principals: []ownerPrincipal{alice},
		}},
		OwnerNode: map[string]string{"alice": "node-1"},
	})
	quota, err := svc.DesktopQuotaForUser(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if quota.DefaultNodeID != "node-1" || quota.DefaultNodeName != "10.58.34.75" {
		t.Fatalf("quota = %+v", quota)
	}
}
