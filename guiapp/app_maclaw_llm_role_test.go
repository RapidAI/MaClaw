package guiapp

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

func newRoleTestApp(t *testing.T, cfg corelib.AppConfig) *App {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	app := &App{testHomeDir: tmp}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return app
}

func roleTestProviders() []corelib.MaclawLLMProvider {
	return []corelib.MaclawLLMProvider{
		{
			ID: "hub", Name: hubServiceProviderName, IsHubService: true,
			URL: "https://hub.example/api/llm/v1", Key: "viewer", Model: "auto",
			Protocol: "openai", ConnectionTestPassed: true,
			VisionModels: []string{"vision-model"},
		},
		{
			ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key",
			Model: "assistant-model", Protocol: "openai", ConnectionTestPassed: true,
			SupportsVision: true, VisionModels: []string{"vision-model"},
		},
	}
}

func TestResolveMaclawLLMRoleForegroundFollowsThirdPartyAssistant(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground:  "auto",
			Background:  "worker-model",
			ComputerUse: "auto",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})

	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "assistant-model" || fg.ProviderID != "local" || fg.Profile != maclawLLMRoleForeground || fg.URL != "https://local.example/v1" {
		t.Fatalf("foreground should follow the switched assistant, got %+v", fg)
	}
	bg, err := app.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil {
		t.Fatal(err)
	}
	// An empty background role follows the person's current model.
	if bg.Model != "assistant-model" || bg.ProviderID != "local" || bg.Profile != maclawLLMRoleBackground {
		t.Fatalf("background = %+v", bg)
	}
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil {
		t.Fatal(err)
	}
	// The assistant sees images, so an empty computer-use role follows it.
	if cu.Model != "assistant-model" || !cu.SupportsVision || cu.Profile != maclawLLMRoleComputerUse {
		t.Fatalf("computer_use = model %q vision %v profile %q", cu.Model, cu.SupportsVision, cu.Profile)
	}
	hub, err := app.ResolveHubLLMRole(maclawLLMRoleForeground)
	if err != nil || hub.ProviderID != "hub" || hub.Model != "auto" {
		t.Fatalf("hub foreground = %+v err %v", hub, err)
	}
}

// A text-only third-party assistant keeps an inherited computer-use role. Its
// desktop work runs text-primary (OmniParser + OCR), and the Hub snapshot must
// not move a background desktop task to another provider.
func TestResolveMaclawLLMRoleTextAssistantKeepsComputerUseOnItsProvider(t *testing.T) {
	providers := roleTestProviders()
	providers[1].SupportsVision = false
	providers[1].VisionModels = nil
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: "Local",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "auto", Background: "auto", ComputerUse: "auto"},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil || cu.ProviderID != "local" || cu.Model != "assistant-model" {
		t.Fatalf("computer_use must stay on the configured provider: %+v err %v", cu, err)
	}
	if cu.SupportsVision {
		t.Fatalf("a text-only model must not claim screenshots: %+v", cu)
	}
	if cu.Profile != maclawLLMRoleComputerUse {
		t.Fatalf("computer_use profile = %q", cu.Profile)
	}
	bg, err := app.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil || bg.ProviderID != "local" {
		t.Fatalf("background = %+v err %v", bg, err)
	}
}

// Whatever the official assistant is, computer use is that too: an explicit
// assistant model keeps its band on the same provider instead of the snapshot.
func TestResolveMaclawLLMRoleOfficialAssistantComputerUseFollowsTheAssistant(t *testing.T) {
	providers := roleTestProviders()
	providers[0].VisionModels = []string{"other-vision"}
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{ComputerUse: "auto"},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "text-only-official"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil || cu.ProviderID != "hub" || cu.Model != "text-only-official" {
		t.Fatalf("official computer_use = %+v err %v", cu, err)
	}

	// Official auto has no model of its own, so the Hub band decides — still
	// the official provider, never a different vendor.
	autoApp := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{ComputerUse: "official-high"},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	autoCU, err := autoApp.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil || autoCU.ProviderID != "hub" || autoCU.Model != "official-high" {
		t.Fatalf("official auto computer_use = %+v err %v", autoCU, err)
	}
}

func TestResolveMaclawLLMRoleProxyAutoIsNotOfficial(t *testing.T) {
	providers := append(roleTestProviders(), corelib.MaclawLLMProvider{
		ID: "proxy", Name: "Proxy", URL: "https://proxy.example/api/llm/v1", Key: "key",
		Model: "auto", Protocol: "openai", ConnectionTestPassed: true,
	})
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: "Proxy",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "proxy", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.ProviderID != "proxy" || fg.Model != "auto" || fg.URL != "https://proxy.example/api/llm/v1" || fg.SupportsVision {
		t.Fatalf("proxy auto must stay on that provider without Hub vision, got %+v", fg)
	}
}

func TestResolveMaclawLLMRoleProxyAutoWithoutSnapshotStaysText(t *testing.T) {
	providers := []corelib.MaclawLLMProvider{
		{
			ID: "hub", Name: hubServiceProviderName, IsHubService: true,
			URL: "https://hub.example/api/llm/v1", Key: "viewer", Model: "auto",
			Protocol: "openai", ConnectionTestPassed: true,
		},
		{
			ID: "proxy", Name: "Proxy", URL: "https://proxy.example/api/llm/v1", Key: "key",
			Model: "auto", Protocol: "openai", ConnectionTestPassed: true,
		},
	}
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: "Proxy",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "proxy", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	for _, role := range []string{maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse} {
		resolved, err := app.ResolveMaclawLLMRole(role)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.ProviderID != "proxy" || resolved.Model != "auto" || resolved.SupportsVision {
			t.Fatalf("%s fallback borrowed Hub vision: %+v", role, resolved)
		}
	}
}

func TestResolveMaclawLLMRoleOfficialAutoWithoutSnapshotKeepsVision(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.ProviderID != "hub" || fg.Model != "auto" || !fg.SupportsVision {
		t.Fatalf("official auto without a snapshot should still send images, got %+v", fg)
	}
}

func TestResolveMaclawLLMRolePinnedProxyAutoWithoutHubStaysText(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "proxy", Name: "Proxy", URL: "https://proxy.example/api/llm/v1", Key: "key",
			Model: "auto", Protocol: "openai", ConnectionTestPassed: true,
		}},
		MaclawLLMCurrentProvider: "Proxy",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:    maclawLLMProfilesVersion,
			Assistant:  corelib.MaclawLLMProfile{ProviderID: "proxy", Model: "assistant-model"},
			Coding:     corelib.MaclawLLMProfile{InheritAssistant: true},
			Foreground: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), Model: "auto"},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.ProviderID != "proxy" || fg.Model != "auto" || fg.SupportsVision {
		t.Fatalf("pinned proxy auto = %+v", fg)
	}
}

func TestResolveMaclawLLMRoleOfficialAssistantKeepsHubSnapshot(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "official-high" || fg.ProviderID != "hub" {
		t.Fatalf("official auto should keep the Hub foreground band, got %+v", fg)
	}
}

func TestSkillProxyUsesAIAssistantUpstream(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})

	profile := app.GetMaclawLLMConfig()
	if profile.Model != "auto" {
		t.Fatalf("assistant profile model = %q, want auto", profile.Model)
	}
	proxyCfg := app.skillOpenAIProxyConfig(false)
	if proxyCfg.Model != "official-high" || proxyCfg.URL != "https://hub.example/api/llm/v1" || proxyCfg.Key != "viewer" {
		t.Fatalf("proxy scalars = url %q model %q key %q", proxyCfg.URL, proxyCfg.Model, proxyCfg.Key)
	}
	if proxyCfg.Upstream.Model != "official-high" || proxyCfg.Upstream.ProviderName != hubServiceProviderName || proxyCfg.Upstream.ProviderID != "hub" {
		t.Fatalf("proxy upstream = %+v", proxyCfg.Upstream)
	}
	if proxyCfg.DecorateUpstream == nil {
		t.Fatal("proxy is missing the assistant header decorator")
	}
	if proxyCfg.BaseTransport != skillProxyUpstreamTransport {
		t.Fatal("proxy is not using the shared assistant proxy transport")
	}

	thirdParty := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	localCfg := thirdParty.skillOpenAIProxyConfig(false)
	if localCfg.Model != "assistant-model" || localCfg.Upstream.ProviderName != "Local" || localCfg.Upstream.Key != "key" || localCfg.URL != "https://local.example/v1" {
		t.Fatalf("third-party proxy = url %q model %q upstream %+v", localCfg.URL, localCfg.Model, localCfg.Upstream)
	}

	req, err := http.NewRequest(http.MethodPost, "https://api.x.ai/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	decorateSkillProxyLikeAssistant(req, corelib.MaclawLLMConfig{ProviderName: "xAI-Grok", AuthType: "oauth"})
	if got := req.Header.Get("X-XAI-Token-Auth"); got != "xai-grok-cli" {
		t.Fatalf("X-XAI-Token-Auth = %q, want the assistant OAuth marker", got)
	}

	profileWB := workbuddy.ChinaProfile()
	workBuddy := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "wb", Name: profileWB.Name, URL: profileWB.ChatURL, Key: "wb-token",
			Model: profileWB.DefaultModel, Protocol: "openai", AuthType: "oauth",
			ConnectionTestPassed: true,
		}},
		MaclawLLMCurrentProvider: profileWB.Name,
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "wb", Model: profileWB.DefaultModel},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	wbCfg := workBuddy.skillOpenAIProxyConfig(false)
	wbTransport, ok := wbCfg.BaseTransport.(*workbuddy.Transport)
	if !ok || wbTransport == nil || wbTransport.Base != skillProxyUpstreamTransport {
		t.Fatalf("WorkBuddy proxy transport = %#v, want the assistant rewrite on the shared pool", wbCfg.BaseTransport)
	}
}

func TestResolveMaclawLLMRoleOfficialBandAliasMatchesSnapshot(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "high"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "official-high" || fg.ProviderID != "hub" {
		t.Fatalf("short band high is the official-high snapshot, got %+v", fg)
	}
}

func TestResolveMaclawLLMRoleOfficialShortBandOverridesAuto(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "auto",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "mid"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "mid" || fg.ProviderID != "hub" {
		t.Fatalf("short band mid should replace auto, got %+v", fg)
	}
}

func TestResolveMaclawLLMRoleOfficialModelSwitchWins(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: hubServiceProviderName,
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "auto",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "official-mid"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "official-mid" || fg.ProviderID != "hub" {
		t.Fatalf("explicit official model should replace the Hub band, got %+v", fg)
	}
}

func TestResolveMaclawLLMRoleLocalPinAndSingleModelFallback(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:     maclawLLMProfilesVersion,
			Assistant:   corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:      corelib.MaclawLLMProfile{InheritAssistant: true},
			Background:  corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), Model: "pinned-worker"},
			ComputerUse: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), Model: "vision-model"},
		},
	})

	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "assistant-model" || fg.ProviderID != "local" || fg.Profile != maclawLLMRoleForeground {
		t.Fatalf("missing hub snapshot should follow assistant, got %+v", fg)
	}
	bg, err := app.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil {
		t.Fatal(err)
	}
	if bg.Model != "pinned-worker" || bg.ProviderID != "hub" {
		t.Fatalf("local pin should use the hub provider, got %+v", bg)
	}
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil {
		t.Fatal(err)
	}
	if cu.Model != "vision-model" || !cu.SupportsVision {
		t.Fatalf("pinned vision model = %+v", cu)
	}
}

func TestResolveMaclawLLMRolePinnedNonVisionStaysTextPrimary(t *testing.T) {
	providers := roleTestProviders()
	providers[0].VisionModels = []string{"other-vision"}
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       providers,
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:     maclawLLMProfilesVersion,
			Assistant:   corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:      corelib.MaclawLLMProfile{InheritAssistant: true},
			ComputerUse: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), Model: "text-only"},
		},
	})
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil {
		t.Fatal(err)
	}
	if cu.SupportsVision {
		t.Fatalf("pinned non-vision model should stay text-primary: %+v", cu)
	}
}

func TestResolveMaclawLLMRolePinUsesAssistantProviderWithoutHub(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key",
			Model: "assistant-model", Protocol: "openai", ConnectionTestPassed: true,
		}},
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:    maclawLLMProfilesVersion,
			Assistant:  corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:     corelib.MaclawLLMProfile{InheritAssistant: true},
			Foreground: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), Model: "pinned-fg"},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if fg.Model != "pinned-fg" || fg.ProviderID != "local" {
		t.Fatalf("pin without hub = %+v", fg)
	}
}

func TestResolveMaclawLLMRolePinHonorsProviderID(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:    maclawLLMProfilesVersion,
			Assistant:  corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:     corelib.MaclawLLMProfile{InheritAssistant: true},
			Foreground: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), ProviderID: "local", Model: "vision-model"},
			Background: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), ProviderID: "hub", Model: "high"},
		},
	})

	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	// A provider pin wins over the Hub provider a legacy pin would have used.
	if fg.Model != "vision-model" || fg.ProviderID != "local" || fg.URL != "https://local.example/v1" {
		t.Fatalf("provider-pinned foreground = %+v", fg)
	}
	if !fg.SupportsVision {
		t.Fatalf("vision-model on local should be vision-capable: %+v", fg)
	}
	bg, err := app.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil {
		t.Fatal(err)
	}
	if bg.ProviderID != "hub" || bg.Model != "high" {
		t.Fatalf("hub-pinned background = %+v", bg)
	}
}

func TestResolveMaclawLLMRolePinRejectsUnknownProvider(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:    maclawLLMProfilesVersion,
			Assistant:  corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:     corelib.MaclawLLMProfile{InheritAssistant: true},
			Foreground: corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false), ProviderID: "gone", Model: "x"},
		},
	})
	if _, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground); err == nil {
		t.Fatal("expected a pin referencing a missing provider to fail")
	}
}

func TestResolveMaclawLLMRoleAssistantSwitchWinsOverCachedBotRole(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "WorkBuddy",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "auto", Background: "auto", ComputerUse: "auto",
		},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "wb", Name: "WorkBuddy", URL: "https://copilot.example/v2", Key: "wb-key", Model: "hy4flash-free", Protocol: "openai", SupportsVision: true, VisionModels: []string{"hy4flash-free"}},
			{ID: "zp", Name: "智谱编程", URL: "https://open.bigmodel.cn/api/anthropic", Key: "zp-key", Model: "glm-5.3-flash", Protocol: "anthropic", VisionModels: []string{"glm-5.3-flash"}},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "wb", Model: "hy4flash-free"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground:  DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
			Background:  DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
			ComputerUse: DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
			Grounder:    DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
		},
	})
	for _, role := range []string{maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse} {
		got, err := app.ResolveMaclawLLMRole(role)
		if err != nil || got.Model != "hy4flash-free" || got.ProviderName != "WorkBuddy" || got.URL != "https://copilot.example/v2" {
			t.Fatalf("%s = %+v err=%v", role, got, err)
		}
	}
	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Foreground.Model != "hy4flash-free" || state.Foreground.ProviderName != "WorkBuddy" {
		t.Fatalf("status foreground = %+v", state.Foreground)
	}
	if state.Background.Model != "hy4flash-free" || state.Background.ProviderName != "WorkBuddy" {
		t.Fatalf("status background = %+v", state.Background)
	}
}

func TestResolveMaclawLLMRoleOfficialAutoOwnsOverCachedBotRole(t *testing.T) {
	providers := []corelib.MaclawLLMProvider{
		{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
		{ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai"},
	}
	bot := DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground:  DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
			Background:  DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
			ComputerUse: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	}
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "auto", Background: "auto", ComputerUse: "auto"},
		MaclawLLMProviders:       providers,
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", bot)
	for _, role := range []string{maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse} {
		got, err := app.ResolveMaclawLLMRole(role)
		if err != nil || got.Model != "auto" || got.ProviderName != "MaClaw官方" || got.URL != "https://hub.example/v1" || !got.SupportsVision {
			t.Fatalf("%s = %+v err=%v", role, got, err)
		}
	}
	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Foreground.Model != "auto" || state.Foreground.ProviderName != "MaClaw官方" {
		t.Fatalf("status foreground = %+v", state.Foreground)
	}

	// The Hub band is the model. The cached bot is not the service.
	banded := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high", Background: "worker-model", ComputerUse: "official-low",
		},
		MaclawLLMProviders: providers,
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	banded.rememberDesktopBotLLM("alice", bot)
	fg, err := banded.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil || fg.Model != "official-high" || fg.ProviderName != "MaClaw官方" || fg.URL != "https://hub.example/v1" {
		t.Fatalf("foreground band = %+v err=%v", fg, err)
	}
	bg, err := banded.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil || bg.Model != "worker-model" || bg.ProviderName != "MaClaw官方" {
		t.Fatalf("background band = %+v err=%v", bg, err)
	}
	cu, err := banded.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil || cu.Model != "official-low" || cu.ProviderName != "MaClaw官方" {
		t.Fatalf("computer_use band = %+v err=%v", cu, err)
	}
}

func TestResolveMaclawLLMRoleOfficialSameBandOwnsOverCachedBotRole(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "official-high"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "high"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil || fg.Model != "official-high" || fg.ProviderName != "MaClaw官方" || fg.URL != "https://hub.example/v1" {
		t.Fatalf("foreground = %+v err=%v", fg, err)
	}
}

func TestResolveMaclawLLMRoleThirdPartyAutoKeepsItsOwnModelOverHubSnapshot(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "Proxy",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground: "official-high", Background: "worker-model", ComputerUse: "official-low",
		},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "proxy", Name: "Proxy", URL: "https://proxy.example/api/llm/v1", Key: "key", Model: "auto", Protocol: "openai", ConnectionTestPassed: true, VisionModels: []string{"other-model"}},
			{ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "proxy", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground:  DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
			Background:  DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
			ComputerUse: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	})
	for _, role := range []string{maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse} {
		got, err := app.ResolveMaclawLLMRole(role)
		if err != nil || got.ProviderID != "proxy" || got.Model != "auto" || got.URL != "https://proxy.example/api/llm/v1" || got.SupportsVision {
			t.Fatalf("%s = %+v err=%v", role, got, err)
		}
	}
}

func TestResolveMaclawLLMRoleOfficialAutoCanonicalizesAShortSnapshot(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "high"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil || fg.Model != "official-high" || fg.ProviderName != "MaClaw官方" || fg.URL != "https://hub.example/v1" {
		t.Fatalf("foreground = %+v err=%v", fg, err)
	}
}

func TestResolveMaclawLLMRoleBotChoiceUsesLoadedProviders(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "auto"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version: maclawLLMProfilesVersion,
			// No assistant model: this test resolves the bot role. A saved
			// MaClaw 官方 · auto owns the call and never reaches that role.
			Coding: corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	})
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	loaded.MaclawLLMProviders = append(loaded.MaclawLLMProviders, corelib.MaclawLLMProvider{
		ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai",
	})
	state := app.maclawLLMProvidersFromConfig(&loaded)
	fg, err := app.resolveLoopRole(maclawLLMRoleForeground, loaded, state.Providers, state.Current)
	if err != nil || fg.Model != "qwen-turbo" || fg.ProviderName != "Qwen" || fg.ProviderID != "qwen" {
		t.Fatalf("foreground = %+v err=%v", fg, err)
	}
}

func TestResolveMaclawLLMRoleBotChoiceStaysOnCallerSnapshot(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "auto"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "zp", Name: "智谱编程", URL: "https://open.bigmodel.cn/api/anthropic", Key: "zp-key", Model: "glm-5.3-flash", Protocol: "anthropic"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version: maclawLLMProfilesVersion,
			// No assistant model: the caller snapshot is a bot role. Official
			// auto would own the provider and this comparison would not run.
			Coding: corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
		},
	})
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-turbo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DesktopBotLLMAccounts == nil {
		t.Fatal("disk bot choice missing")
	}
	// LoadConfig shares the account map with the stored config. Replace the
	// map and the provider slice so the caller snapshot cannot alias disk.
	accounts := make(map[string]corelib.DesktopBotLLMAccount, len(loaded.DesktopBotLLMAccounts))
	for id, account := range loaded.DesktopBotLLMAccounts {
		accounts[id] = account
	}
	account := accounts["alice"]
	account.ChoiceJSON = string(raw)
	accounts["alice"] = account
	loaded.DesktopBotLLMAccounts = accounts
	providers := append([]corelib.MaclawLLMProvider{}, loaded.MaclawLLMProviders...)
	loaded.MaclawLLMProviders = append(providers, corelib.MaclawLLMProvider{
		ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai",
	})
	state := app.maclawLLMProvidersFromConfig(&loaded)
	app.botLLMCacheMu.Lock()
	app.botLLMChoice = nil
	app.botLLMCacheMu.Unlock()
	fg, err := app.resolveLoopRole(maclawLLMRoleForeground, loaded, state.Providers, state.Current)
	if err != nil || fg.Model != "qwen-turbo" || fg.ProviderName != "Qwen" || fg.ProviderID != "qwen" {
		t.Fatalf("foreground = %+v err=%v, want the caller snapshot rather than the disk bot role", fg, err)
	}
	disk, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var stored DesktopBotLLM
	if err := json.Unmarshal([]byte(disk.DesktopBotLLMAccounts["alice"].ChoiceJSON), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Roles == nil || stored.Roles.Foreground.Model != "glm-5.3-flash" {
		t.Fatalf("cold read published the caller snapshot: %+v", stored.Roles)
	}
	app.botLLMCacheMu.Lock()
	app.botLLMChoice = nil
	app.botLLMCacheMu.Unlock()
	state = app.maclawLLMProvidersFromConfig(&disk)
	fg, err = app.resolveLoopRole(maclawLLMRoleForeground, disk, state.Providers, state.Current)
	if err != nil || fg.Model != "glm-5.3-flash" || fg.ProviderName != "智谱编程" {
		t.Fatalf("disk role after the read = %+v err=%v", fg, err)
	}
}

func TestGrounderSummaryUsesBotChoiceOnCallerSnapshot(t *testing.T) {
	inherit := false
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "MaClaw官方",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{Foreground: "auto"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key", Model: "stale-ground", Protocol: "openai"},
			{ID: "zp", Name: "智谱编程", URL: "https://open.bigmodel.cn/api/anthropic", Key: "zp-key", Model: "glm-5.3-flash", Protocol: "anthropic"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "hub", Model: "auto"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
			Grounder:  corelib.MaclawLLMRoleAssignment{InheritHub: &inherit, ProviderID: "local", Model: "stale-ground"},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Grounder: DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
		},
	})
	got, err := app.ResolveMaclawLLMGrounder()
	if err != nil || got.Model != "glm-5.3-flash" || got.ProviderName != "智谱编程" || !got.SupportsVision {
		t.Fatalf("grounder = %+v err=%v", got, err)
	}
	panel, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	if panel.Grounder.Model != got.Model || panel.Grounder.ProviderName != got.ProviderName || !panel.Grounder.Configured {
		t.Fatalf("summary = %+v, want the bot grounder", panel.Grounder)
	}

	app.botLLMCacheMu.Lock()
	app.botLLMChoice = nil
	app.botLLMCacheMu.Unlock()
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Grounder: DesktopBotLLMRole{Name: "Qwen", Model: "qwen-vl"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	accounts := make(map[string]corelib.DesktopBotLLMAccount, len(loaded.DesktopBotLLMAccounts))
	for id, account := range loaded.DesktopBotLLMAccounts {
		accounts[id] = account
	}
	account := accounts["alice"]
	account.ChoiceJSON = string(raw)
	accounts["alice"] = account
	loaded.DesktopBotLLMAccounts = accounts
	providers := append([]corelib.MaclawLLMProvider{}, loaded.MaclawLLMProviders...)
	loaded.MaclawLLMProviders = append(providers, corelib.MaclawLLMProvider{
		ID: "qwen", Name: "Qwen", URL: "https://dashscope.example/v1", Key: "sk-qwen", Model: "qwen-max", Protocol: "openai",
	})
	snap := app.maclawLLMProvidersFromConfig(&loaded)
	app.botLLMCacheMu.Lock()
	app.botLLMChoice = nil
	app.botLLMCacheMu.Unlock()
	snapGot, err := app.resolveGrounderRole(loaded, snap.Providers, snap.Current)
	if err != nil || snapGot.Model != "qwen-vl" || snapGot.ProviderName != "Qwen" || snapGot.ProviderID != "qwen" {
		t.Fatalf("snapshot grounder = %+v err=%v", snapGot, err)
	}
	disk, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var stored DesktopBotLLM
	if err := json.Unmarshal([]byte(disk.DesktopBotLLMAccounts["alice"].ChoiceJSON), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Roles == nil || stored.Roles.Grounder.Model != "glm-5.3-flash" {
		t.Fatalf("cold read published the caller snapshot: %+v", stored.Roles)
	}
}

func TestGrounderBotChoiceWithoutRoleLeavesLocalPinUnused(t *testing.T) {
	inherit := false
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key", Model: "stale-ground", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "stale-ground"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
			Grounder:  corelib.MaclawLLMRoleAssignment{InheritHub: &inherit, ProviderID: "local", Model: "stale-ground"},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground: DesktopBotLLMRole{Name: "Local", Model: "stale-ground"},
		},
	})
	_, err := app.ResolveMaclawLLMGrounder()
	if !errors.Is(err, errGrounderNotConfigured) {
		t.Fatalf("grounder err = %v, want not configured", err)
	}
	panel, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	if panel.Grounder.Configured || panel.Grounder.Model != "" {
		t.Fatalf("summary fell back to the local pin: %+v", panel.Grounder)
	}
}

// Whatever the current assistant is, computer use is that too. A cached bot
// (agent) role naming another provider does not override the assistant the
// person is actually running: background did this before, computer use now
// does the same.
func TestResolveMaclawLLMRoleComputerUseFollowsAssistantOverBotPin(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "Local",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{ComputerUse: "auto"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key", Model: "text-model", Protocol: "openai"},
			{ID: "zp", Name: "智谱编程", URL: "https://open.bigmodel.cn/api/anthropic", Key: "zp-key", Model: "glm-5.3-flash", Protocol: "anthropic", VisionModels: []string{"glm-5.3-flash"}},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "text-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "custom", Choice: "custom", Stored: true,
		Roles: &DesktopBotLLMRoles{
			Foreground:  DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
			Background:  DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
			ComputerUse: DesktopBotLLMRole{Name: "智谱编程", Model: "glm-5.3-flash"},
		},
	})
	fg, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil || fg.Model != "text-model" || fg.ProviderName != "Local" {
		t.Fatalf("foreground = %+v err=%v", fg, err)
	}
	bg, err := app.ResolveMaclawLLMRole(maclawLLMRoleBackground)
	if err != nil || bg.Model != "text-model" || bg.ProviderName != "Local" {
		t.Fatalf("background = %+v err=%v", bg, err)
	}
	cu, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
	if err != nil || cu.Model != "text-model" || cu.ProviderName != "Local" || cu.SupportsVision {
		t.Fatalf("computer_use must follow the assistant: %+v err=%v", cu, err)
	}
}

// The cached bot view can carry Hub-resolved (administrator) roles instead of
// the person's own pins. A custom assistant still owns every role: the
// Hub-resolved official computer-use band must not move a desktop helper off
// the provider the agent is set to.
func TestResolveMaclawLLMRoleComputerUseIgnoresHubResolvedBotRole(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		RemoteUserID:             "alice",
		MaclawLLMCurrentProvider: "Local",
		HubRoleModels:            corelib.MaclawLLMHubRoleModels{ComputerUse: "auto"},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub", Name: "MaClaw官方", IsHubService: true, URL: "https://hub.example/v1", Key: "viewer", Model: "auto", Protocol: "openai"},
			{ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key", Model: "codegen-model", Protocol: "openai"},
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "codegen-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.rememberDesktopBotLLM("alice", DesktopBotLLM{
		Mode: "default", Choice: "default", Stored: true,
		Effective: &DesktopBotLLMRoles{
			Foreground:  DesktopBotLLMRole{Official: true, Model: "auto"},
			Background:  DesktopBotLLMRole{Official: true, Model: "auto"},
			ComputerUse: DesktopBotLLMRole{Official: true, Model: "auto"},
		},
	})
	for _, role := range []string{maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse} {
		got, err := app.ResolveMaclawLLMRole(role)
		if err != nil {
			t.Fatal(err)
		}
		if got.ProviderName != "Local" || got.Model != "codegen-model" {
			t.Fatalf("%s = %+v, want the configured provider", role, got)
		}
	}
}

func TestApplyHubLLMServiceStatusStoresRoleModelsWithoutTouchingPins(t *testing.T) {
	inherit := false
	cfg := corelib.AppConfig{
		RemoteViewerToken: "viewer-token",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:    maclawLLMProfilesVersion,
			Assistant:  corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:     corelib.MaclawLLMProfile{InheritAssistant: true},
			Background: corelib.MaclawLLMRoleAssignment{InheritHub: &inherit, Model: "keep-me"},
		},
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key", Model: "assistant-model",
		}},
	}
	app := &App{}
	changed := app.applyHubLLMServiceStatusToConfig(&cfg, HubLLMServiceStatus{
		Active:        true,
		HubLLMBaseURL: "https://hub.example/api/llm/v1",
		RoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground:  "auto",
			Background:  "hub-worker",
			ComputerUse: "auto",
		},
	})
	if !changed {
		t.Fatal("expected hub role snapshot to change config")
	}
	if cfg.HubRoleModels.Background != "hub-worker" || cfg.HubRoleModels.Foreground != "auto" {
		t.Fatalf("snapshot = %+v", cfg.HubRoleModels)
	}
	if cfg.MaclawLLMProfiles.Background.InheritsHub() || cfg.MaclawLLMProfiles.Background.Model != "keep-me" {
		t.Fatalf("local pin changed: %+v", cfg.MaclawLLMProfiles.Background)
	}
}

func TestSaveMaclawLLMProfilesRejectsEmptyLocalRolePin(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "local", Name: "Local", URL: "https://local.example/v1", Key: "key",
			Model: "assistant-model", ConnectionTestPassed: true,
		}},
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	profiles := state.Profiles
	profiles.Foreground = corelib.MaclawLLMRoleAssignment{InheritHub: boolPtr(false)}
	if err := app.SaveMaclawLLMProfiles(profiles, state.Revision); err == nil {
		t.Fatal("expected empty local pin to be rejected")
	}
}

// The decision role is a role of its own. Reading it as the foreground one
// showed the conversation model on the decision row, so the model's own pin
// was invisible (review 2026-12-13).
func TestResolveMaclawLLMRoleDecisionReadsItsOwnPin(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Foreground: corelib.MaclawLLMRoleAssignment{
				ProviderID: "local", Model: "foreground-model", InheritHub: boolPtr(false),
			},
			Decision: corelib.MaclawLLMRoleAssignment{
				ProviderID: "local", Model: "decision-model", InheritHub: boolPtr(false),
			},
		},
	})
	got, err := app.ResolveMaclawLLMRole(maclawLLMRoleDecision)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "decision-model" {
		t.Fatalf("decision role = %q, want the model the owner pinned for it", got.Model)
	}
	foreground, err := app.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		t.Fatal(err)
	}
	if foreground.Model != "foreground-model" {
		t.Fatalf("foreground role = %q, want the foreground model", foreground.Model)
	}
}

// The settings panel reads the decision row back like every other role. An
// empty field there said the owner had no decision model even when they had
// pinned one (review 2026-12-13).
func TestMaclawLLMProfilePanelStateCarriesTheDecisionRow(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Decision: corelib.MaclawLLMRoleAssignment{
				ProviderID: "local", Model: "decision-model", InheritHub: boolPtr(false),
			},
		},
	})
	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	if state.Decision.Role != maclawLLMRoleDecision {
		t.Fatalf("decision row role = %q, want %q", state.Decision.Role, maclawLLMRoleDecision)
	}
	if state.Decision.Model != "decision-model" || !state.Decision.Configured {
		t.Fatalf("decision row = %+v, want the pinned decision model", state.Decision)
	}
}
