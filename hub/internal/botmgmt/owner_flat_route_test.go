package botmgmt

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// The flat route is what every path that does not resolve a role reads: the
// assistant turn, the intent tree, the reply rewrite. An owner whose models
// are all third-party must not have those paths run on the MaClaw official
// service, so the flat route follows the owner's own provider.
func TestOwnerFlatRouteRunsOnTheOwnersOwnModel(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground: PrincipalLLMRoleInput{
				Name: "MyProv", URL: "https://api.mine.example/v1",
				Key: "sk-mine", Model: "mine-large", Protocol: "openai",
			},
			Decision: PrincipalLLMRoleInput{
				Name: "Fast", URL: "https://api.fast.example/v1",
				Key: "sk-fast", Model: "fast-small", Protocol: "openai",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	applied := recorder.last(t)
	if applied["maclaw_llm_url"] != "https://api.mine.example/v1" ||
		applied["maclaw_llm_key"] != "sk-mine" ||
		applied["maclaw_llm_model"] != "mine-large" ||
		applied["maclaw_llm_current_provider"] != "MyProv" {
		t.Fatalf("owner flat route = %#v", applied)
	}
	// The Hub route stays registered, so an owner who wants the official
	// service back can pick it.
	entry, ok := ownerLLMProviderEntry(t, applied, botLLMProviderName)
	if !ok || entry["url"] != ownerLLMTestEndpoint {
		t.Fatalf("hub route missing = %#v", applied["maclaw_llm_providers"])
	}
	// The owner's own rows are written with their own key, not the tenant
	// key: the flat route runs on the owner's credential.
	own, ok := ownerLLMProviderEntry(t, applied, "MyProv")
	if !ok || own["key"] != "sk-mine" {
		t.Fatalf("owner row = %#v", own)
	}
}

// An owner who chose the official route for the foreground keeps the Hub
// route: the official service is part of their deal.
func TestOwnerFlatRouteStaysOnTheServiceWhenTheOwnerChoseTheOfficialRoute(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground: PrincipalLLMRoleInput{Official: true, Model: botLLMModel},
		},
	}); err != nil {
		t.Fatal(err)
	}
	applied := recorder.last(t)
	if applied["maclaw_llm_url"] != ownerLLMTestEndpoint ||
		applied["maclaw_llm_key"] != "viewer-token-1" ||
		applied["maclaw_llm_model"] != botLLMModel ||
		applied["maclaw_llm_current_provider"] != botLLMProviderName {
		t.Fatalf("service route = %#v", applied)
	}
}

// An owner who never chose a model of their own follows the service.
func TestOwnerFlatRouteFollowsTheServiceInDefaultMode(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	applied := recorder.last(t)
	if applied["maclaw_llm_url"] != ownerLLMTestEndpoint ||
		applied["maclaw_llm_key"] != "viewer-token-1" ||
		applied["maclaw_llm_model"] != botLLMModel ||
		applied["maclaw_llm_current_provider"] != botLLMProviderName {
		t.Fatalf("service route = %#v", applied)
	}
	if applied["maclaw_bot_llm_mode"] != corelib.MaclawGoLLMModeDefault {
		t.Fatalf("mode = %#v", applied["maclaw_bot_llm_mode"])
	}
}

// An owner whose models are all their own does not get the official row at
// all. A failed model call fails over to the next configured provider, and
// the official service is not part of this owner's deal: a failover onto it
// would call the service and get a quota refusal back.
func TestOwnerProviderListDropsTheOfficialRowForAThirdPartyOwner(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	own := PrincipalLLMRoleInput{
		Name: "MyProv", URL: "https://api.mine.example/v1",
		Key: "sk-mine", Model: "mine-large", Protocol: "openai",
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  own,
			Background:  own,
			ComputerUse: own,
		},
	}); err != nil {
		t.Fatal(err)
	}
	applied := recorder.last(t)
	if entry, ok := ownerLLMProviderEntry(t, applied, botLLMProviderName); ok {
		t.Fatalf("official row present = %#v", entry)
	}
	own2, ok := ownerLLMProviderEntry(t, applied, "MyProv")
	if !ok || own2["key"] != "sk-mine" {
		t.Fatalf("owner row = %#v", own2)
	}
}

// A role the owner left unset follows the service, so the official row has
// to stay: without it that role has no route at all.
func TestOwnerProviderListKeepsTheOfficialRowWhenARoleFollowsTheService(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground: PrincipalLLMRoleInput{
				Name: "MyProv", URL: "https://api.mine.example/v1",
				Key: "sk-mine", Model: "mine-large", Protocol: "openai",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	applied := recorder.last(t)
	entry, ok := ownerLLMProviderEntry(t, applied, botLLMProviderName)
	if !ok || entry["url"] != ownerLLMTestEndpoint {
		t.Fatalf("official row = %#v", applied["maclaw_llm_providers"])
	}
}
