package cloudagent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// The thinking level is owner preference state that rides the provision and
// the custom-LLM save. Without it maclawCfg builds an auto (empty) config,
// the request body carries no reasoning field, and cloud turns show no 思考
// while the same provider locally does.
func TestThinkingLevelFlowsToMaclawCfg(t *testing.T) {
	rt := openRuntime(t)
	// The official branch needs the same-origin hub env the other tests set.
	t.Setenv("MACLAW_HUB_URL", "https://hub.example")
	spec := putSession(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	// No level — auto: the request stays provider-default, exactly like a
	// desktop running with the global level unset.
	cfg := rt.maclawCfg(inst)
	if cfg.ThinkingMode != "" || cfg.ReasoningEffort != "" {
		t.Fatalf("auto cfg thinking=%q effort=%q, want empty", cfg.ThinkingMode, cfg.ReasoningEffort)
	}

	inst.meta.LLMThinkingMode = "junk"
	if got := normalizeThinkingLevel(inst.meta.LLMThinkingMode); got != "" {
		t.Fatalf("junk level normalized to %q, want auto", got)
	}
	inst.meta.LLMThinkingMode = "high"
	cfg = rt.maclawCfg(inst)
	if cfg.ThinkingMode != "enabled" || cfg.ReasoningEffort != "high" {
		t.Fatalf("high cfg thinking=%q effort=%q, want enabled/high", cfg.ThinkingMode, cfg.ReasoningEffort)
	}

	inst.meta.LLMThinkingMode = "none"
	cfg = rt.maclawCfg(inst)
	if cfg.ThinkingMode != "disabled" || cfg.ReasoningEffort != "" {
		t.Fatalf("none cfg thinking=%q effort=%q, want disabled/empty", cfg.ThinkingMode, cfg.ReasoningEffort)
	}
}

func TestSaveLLMMirrorsThinkingLevel(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://api.example.com", Key: "k", Model: "m",
		ThinkingMode: "Weird",
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	// "Weird" is not a level: normalization empties it and the save keeps
	// the previous (empty) value instead of storing garbage.
	if got := inst.meta.LLMThinkingMode; got != "" {
		t.Fatalf("junk level mirrored as %q, want empty", got)
	}
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://api.example.com", Key: "k", Model: "m",
		ThinkingMode: "low",
	}); err != nil {
		t.Fatal(err)
	}
	if got := inst.meta.LLMThinkingMode; got != "low" {
		t.Fatalf("spec level=%q, want low", got)
	}
	appCfg, err := rt.llmConfig(inst)
	if err != nil {
		t.Fatal(err)
	}
	if got := appCfg.MaclawLLMThinkingMode; got != "low" {
		t.Fatalf("llmConfig thinking mode=%q, want low", got)
	}
}

// A managed Kimi Code login is only admitted by the provider's coding
// gateway when the request keeps the approved client identity. The custom
// LLM path must carry auth_type through so corelib/llm stamps the Kimi CLI
// headers a plain key would not get.
func TestCustomLLMKimiCodeKeepsOAuthIdentity(t *testing.T) {
	rt := openRuntime(t)
	t.Setenv("KIMI_CODE_DEVICE_ID_FILE", t.TempDir()+"/device-id")
	t.Setenv("KIMI_CODE_OAUTH_PLATFORM", "")
	spec := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://api.kimi.com/coding/v1", Key: "token-1", Model: "kimi-for-coding",
		Label: "Kimi Code", Protocol: "openai", AuthType: "oauth",
		RefreshToken: "refresh-1", TokenExpiresAt: time.Now().Add(time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := rt.maclawCfg(inst)
	if cfg.AuthType != "oauth" || cfg.ProviderName != "Kimi Code" {
		t.Fatalf("cfg auth=%q provider=%q, want oauth/Kimi Code", cfg.AuthType, cfg.ProviderName)
	}
	req, _, _, err := llm.NewOpenAIChatRequest(context.Background(), cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "hi"},
	}, llm.OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer token-1" {
		t.Fatalf("authorization = %q", got)
	}
	if got := req.Header.Get("X-Msh-Platform"); got != "kimi_cli" {
		t.Fatalf("platform = %q, want kimi_cli", got)
	}
	if got := req.Header.Get("User-Agent"); !strings.HasPrefix(got, "KimiCLI/") {
		t.Fatalf("user agent = %q, want KimiCLI/<version>", got)
	}
	if got := req.Header.Get("X-Msh-Device-Id"); got == "" {
		t.Fatal("device id header missing")
	}
}

// The desktop pushes an access token that lapses after ~15 minutes; a cloud
// turn can outlive it. The srv refreshes with the pushed refresh token and
// persists the rotated pair so the next turn does not refresh again.
// resetCustomLLMRotationsForTest clears the in-process rotation ledger so a
// suite run cannot adopt another test's cached pair.
func resetCustomLLMRotationsForTest() {
	customLLMRefreshMu.Lock()
	defer customLLMRefreshMu.Unlock()
	customLLMRotations = map[string]customLLMRotation{}
}

func TestCustomLLMKimiCodeRefreshesExpiredToken(t *testing.T) {
	rt := openRuntime(t)
	resetCustomLLMRotationsForTest()
	t.Setenv("KIMI_CODE_DEVICE_ID_FILE", t.TempDir()+"/device-id")
	var mu sync.Mutex
	var calls int
	var lastForm url.Values
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/oauth/token" {
			t.Errorf("path = %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		mu.Lock()
		calls++
		lastForm = form
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh-token","refresh_token":"rotated-refresh","expires_in":900}`))
	}))
	defer auth.Close()
	t.Setenv("KIMI_CODE_OAUTH_HOST", auth.URL)

	spec := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://api.kimi.com/coding/v1", Key: "expired-token", Model: "kimi-for-coding",
		Label: "Kimi Code", Protocol: "openai", AuthType: "oauth",
		RefreshToken: "refresh-1", TokenExpiresAt: time.Now().Add(-time.Minute).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	appCfg, err := rt.llmConfig(inst)
	if err != nil {
		t.Fatal(err)
	}
	provider := appCfg.MaclawLLMProviders[0]
	if provider.Key != "fresh-token" || provider.AuthType != "oauth" {
		t.Fatalf("provider key=%q auth=%q, want fresh-token/oauth", provider.Key, provider.AuthType)
	}
	mu.Lock()
	gotCalls, gotForm := calls, lastForm
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("refresh calls = %d, want 1", gotCalls)
	}
	if gotForm.Get("grant_type") != "refresh_token" || gotForm.Get("refresh_token") != "refresh-1" {
		t.Fatalf("refresh form = %v", gotForm)
	}
	saved, err := readLLM(inst.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Key != "fresh-token" || saved.RefreshToken != "rotated-refresh" {
		t.Fatalf("saved key=%q refresh=%q", saved.Key, saved.RefreshToken)
	}
	if saved.TokenExpiresAt <= time.Now().Unix() {
		t.Fatalf("saved expiry = %d, want a future deadline", saved.TokenExpiresAt)
	}
	// The rotated token is fresh: a second turn must not refresh again.
	if _, err := rt.llmConfig(inst); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotCalls = calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("refresh calls after second read = %d, want 1", gotCalls)
	}
}

// Two cloud instances pushed from the same desktop share one Kimi Code
// login (and therefore one refresh token). Rotating it twice would invalidate
// the pair, so the second instance must adopt the first rotation.
func TestCustomLLMKimiCodeSharesRotationAcrossInstances(t *testing.T) {
	rt := openRuntime(t)
	resetCustomLLMRotationsForTest()
	t.Setenv("KIMI_CODE_DEVICE_ID_FILE", t.TempDir()+"/device-id")
	var mu sync.Mutex
	calls := 0
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh-token-` + strconv.Itoa(n) + `","refresh_token":"rotated-refresh-` + strconv.Itoa(n) + `","expires_in":900}`))
	}))
	defer auth.Close()
	t.Setenv("KIMI_CODE_OAUTH_HOST", auth.URL)

	expired := time.Now().Add(-time.Minute).Unix()
	first := putSession(t, rt, "http://127.0.0.1:9")
	second := putSession(t, rt, "http://127.0.0.1:9")
	for _, id := range []string{first.ID, second.ID} {
		if err := rt.SaveLLM(id, CustomLLM{
			URL: "https://api.kimi.com/coding/v1", Key: "expired-token", Model: "kimi-for-coding",
			Label: "Kimi Code", Protocol: "openai", AuthType: "oauth",
			RefreshToken: "shared-refresh", TokenExpiresAt: expired,
		}); err != nil {
			t.Fatal(err)
		}
	}
	firstInst, err := rt.instance(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	secondInst, err := rt.instance(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	firstCfg, err := rt.llmConfig(firstInst)
	if err != nil {
		t.Fatal(err)
	}
	secondCfg, err := rt.llmConfig(secondInst)
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]corelib.AppConfig{"first": firstCfg, "second": secondCfg} {
		provider := cfg.MaclawLLMProviders[0]
		if provider.Key != "fresh-token-1" || provider.AuthType != "oauth" {
			t.Fatalf("%s key=%q auth=%q, want the shared rotation", name, provider.Key, provider.AuthType)
		}
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("refresh calls = %d, want 1", gotCalls)
	}
	saved, err := readLLM(secondInst.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Key != "fresh-token-1" || saved.RefreshToken != "rotated-refresh-1" {
		t.Fatalf("second instance pair = %q/%q, want the adopted rotation", saved.Key, saved.RefreshToken)
	}
}

// The desktop owns the rotating login and delivers fresh pairs. The token
// endpoint must touch only the token fields: the instance's provider/model
// choice survives a refresh push.
func TestSaveLLMTokenUpdatesOnlyTheLogin(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://api.kimi.com/coding/v1", Key: "old-token", Model: "kimi-for-coding",
		Label: "Kimi Code", Protocol: "openai", AuthType: "oauth",
		RefreshToken: "old-refresh", TokenExpiresAt: time.Now().Add(time.Minute).Unix(),
		AgentType: "custom-identity", ContextLength: 110000,
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour).Unix()
	if err := rt.SaveLLMToken(spec.ID, CustomLLMToken{
		Key: "new-token", RefreshToken: "new-refresh", TokenExpiresAt: expires,
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := readLLM(inst.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Key != "new-token" || saved.RefreshToken != "new-refresh" || saved.TokenExpiresAt != expires {
		t.Fatalf("token = %q/%q/%d", saved.Key, saved.RefreshToken, saved.TokenExpiresAt)
	}
	if saved.Model != "kimi-for-coding" || saved.Protocol != "openai" ||
		saved.AgentType != "custom-identity" || saved.ContextLength != 110000 || saved.Label != "Kimi Code" {
		t.Fatalf("provider settings changed: %#v", saved)
	}
	// A non-Kimi instance rejects the delivery instead of overwriting its key.
	other := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(other.ID, CustomLLM{URL: "https://llm.example/v1", Key: "api-key", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := rt.SaveLLMToken(other.ID, CustomLLMToken{Key: "new-token"}); err == nil {
		t.Fatal("token delivery must not overwrite a non-Kimi provider")
	}
}

func TestSaveLLMTokenUpdatesMiniMaxAccessOnly(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL: "https://agent.minimax.cn/mavis/api/v1/llm", Key: "old-token", Model: "MiniMax-M2.7",
		Label: "MiniMax Code", Protocol: "anthropic", AuthType: "oauth",
		RefreshToken: "mmort_should_clear", TokenExpiresAt: time.Now().Add(time.Minute).Unix(),
		ContextLength: 200000,
	}); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour).Unix()
	if err := rt.SaveLLMToken(spec.ID, CustomLLMToken{
		Key: "mmoat_next", RefreshToken: "mmort_leaked", TokenExpiresAt: expires,
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := readLLM(inst.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Key != "mmoat_next" || saved.RefreshToken != "" || saved.TokenExpiresAt != expires {
		t.Fatalf("token = %q/%q/%d", saved.Key, saved.RefreshToken, saved.TokenExpiresAt)
	}
	if saved.Model != "MiniMax-M2.7" || saved.Protocol != "anthropic" || saved.Label != "MiniMax Code" || saved.ContextLength != 200000 {
		t.Fatalf("provider settings changed: %#v", saved)
	}
}

func TestPutPreservesThinkingLevel(t *testing.T) {
	rt := openRuntime(t)
	spec := putSession(t, rt, "http://127.0.0.1:9")
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	inst.meta.LLMThinkingMode = "high"
	// A re-provision from an older Hub carries no level: the saved one wins.
	fresh := spec
	fresh.LLMThinkingMode = ""
	if err := rt.Put(fresh); err != nil {
		t.Fatal(err)
	}
	inst, err = rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := inst.meta.LLMThinkingMode; got != "high" {
		t.Fatalf("level after re-provision=%q, want high", got)
	}
	// An explicit level updates it.
	fresh.LLMThinkingMode = "none"
	if err := rt.Put(fresh); err != nil {
		t.Fatal(err)
	}
	inst, _ = rt.instance(spec.ID)
	if got := inst.meta.LLMThinkingMode; got != "none" {
		t.Fatalf("level after explicit re-provision=%q, want none", got)
	}
}
