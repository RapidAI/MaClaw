package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

const principalLLMConfigPath = "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config"
const ownerLLMTestEndpoint = "https://hub.example/api/llm/v1"

// ownerLLMRecorder stands in for MaClawSrv and keeps every admin config write.
type ownerLLMRecorder struct {
	mu      sync.Mutex
	configs []map[string]any
}

// handler serves just enough of the MaClawSrv admin surface for an LLM push.
// The GET answers with a config the operator could really be holding: one they
// filled in themselves, so anything this service restores or clears has to
// survive that round trip unchanged.
func (r *ownerLLMRecorder) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == principalLLMConfigPath:
			_, _ = w.Write([]byte(`{"app_config":{"language":"zh","maclaw_llm_protocol":"anthropic","bot_display_name":"duty"}}`))
		case req.Method == http.MethodPut && req.URL.Path == principalLLMConfigPath:
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("config body: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			r.mu.Lock()
			r.configs = append(r.configs, body.AppConfig)
			r.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, req)
		}
	}
}

func (r *ownerLLMRecorder) last(t *testing.T) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.configs) == 0 {
		t.Fatal("no MaClawSrv config write reached the service")
	}
	return r.configs[len(r.configs)-1]
}

func (r *ownerLLMRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.configs)
}

func (r *ownerLLMRecorder) snapshot() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]map[string]any, len(r.configs))
	copy(out, r.configs)
	return out
}

func newPrincipalLLMFixture(t *testing.T, issuer OwnerLLMIssuer, rec record) (*Service, *ownerLLMRecorder) {
	t.Helper()
	recorder := &ownerLLMRecorder{}
	srv := httptest.NewServer(recorder.serve(t))
	t.Cleanup(srv.Close)
	rec.BaseURL = srv.URL
	rec.AdminSecret = "admin-secret"
	if rec.Principals == nil {
		rec.Principals = []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
		}}
	}
	if rec.Bots == nil {
		rec.Bots = []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}}
	}
	if rec.Grants == nil {
		rec.Grants = []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	useDirectNodeDial(svc)
	svc.Now = func() time.Time { return time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC) }
	svc.OwnerLLM = issuer
	return svc, recorder
}

func ownerLLMProviderEntry(t *testing.T, cfg map[string]any, name string) (map[string]any, bool) {
	t.Helper()
	entries, _ := cfg["maclaw_llm_providers"].([]any)
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		got, _ := item["name"].(string)
		if ok && strings.EqualFold(strings.TrimSpace(got), name) {
			return item, true
		}
	}
	return nil, false
}

func ownerLLMTestRecordWithAdminDefault() record {
	return record{
		LLM: llmSettings{
			Current: "lp_admin0000000001",
			Providers: []llmProvider{{
				ID: "lp_admin0000000001", Name: "Admin Pick", Protocol: "anthropic",
				URL: "https://api.anthropic.com", Key: "sk-ant-admin", Model: "claude-sonnet-4-5",
			}},
		},
	}
}

func ownerLLMTestCustomInput(key string) PrincipalLLMInput {
	return PrincipalLLMInput{
		Mode: "custom", Name: "MyProv", URL: "https://api.mine.example/v1/",
		Key: key, Model: "mine-large", Protocol: "openai", WireAPI: "responses",
	}
}

func TestOwnerLLMOverrideRoundTripRestoresSystemFreeDefault(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()

	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "custom" || !view.KeySet || view.Model != "mine-large" {
		t.Fatalf("view after custom = %#v", view)
	}
	applied := recorder.last(t)
	// The flat route is the owner's own model. Every path that does not
	// resolve a role reads it, and the official service must not be part of
	// an owner whose models are all third-party. A role left unset still
	// follows the service.
	if applied["maclaw_llm_url"] != "https://api.mine.example/v1" ||
		applied["maclaw_llm_key"] != "sk-mine-secret" ||
		applied["maclaw_llm_model"] != "mine-large" ||
		applied["maclaw_llm_current_provider"] != "MyProv" {
		t.Fatalf("owner route = %#v", applied)
	}
	if applied["maclaw_llm_protocol"] != "openai" {
		t.Fatalf("owner route protocol = %#v", applied["maclaw_llm_protocol"])
	}
	// The provider has to exist by name in the same array, otherwise
	// current_provider dangles and MaClawSrv refuses the instance.
	entry, ok := ownerLLMProviderEntry(t, applied, "MyProv")
	if !ok {
		t.Fatalf("override missing from providers = %#v", applied["maclaw_llm_providers"])
	}
	// The wire travels only inside the provider entry, so a provider that needs
	// the responses API is broken on the bot side without it.
	if entry["wire_api"] != "responses" {
		t.Fatalf("override entry lost wire_api = %#v", entry)
	}
	if applied["maclaw_bot_llm_mode"] != corelib.MaclawGoLLMModeCustom {
		t.Fatalf("custom mode = %#v", applied["maclaw_bot_llm_mode"])
	}
	assertSameRolePin(t, applied, "foreground", "MyProv", "mine-large")
	assertSameRolePin(t, applied, "background", "MyProv", "mine-large")
	assertSameRolePin(t, applied, "computer_use", "MyProv", "mine-large")
	if profiles, _ := applied["maclaw_llm_profiles"].(map[string]any); profiles["grounder"] != nil {
		t.Fatalf("migrated single provider enabled grounder = %#v", profiles["grounder"])
	}
	if applied["language"] != "zh" || applied["bot_display_name"] != "duty" {
		t.Fatalf("unrelated config changed = %#v", applied)
	}

	restored, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if restored.Mode != "default" || restored.KeySet || restored.Model != "" {
		t.Fatalf("view after restore = %#v", restored)
	}
	back := recorder.last(t)
	// The flat fields return to the Hub owner route and the custom protocol is
	// cleared rather than left pointing at a provider that is no longer there.
	if _, ok := back["maclaw_llm_protocol"]; ok {
		t.Fatalf("restore left maclaw_llm_protocol = %#v", back["maclaw_llm_protocol"])
	}
	if back["maclaw_llm_url"] != ownerLLMTestEndpoint ||
		back["maclaw_llm_key"] != "viewer-token-1" ||
		back["maclaw_llm_model"] != botLLMModel ||
		back["maclaw_llm_current_provider"] != botLLMProviderName {
		t.Fatalf("restored config = %#v", back)
	}
	if providers, _ := back["maclaw_llm_providers"].([]any); len(providers) != 1 {
		t.Fatalf("restored providers = %#v", back["maclaw_llm_providers"])
	}
	if back["maclaw_bot_llm_mode"] != corelib.MaclawGoLLMModeDefault {
		t.Fatalf("restored mode = %#v", back["maclaw_bot_llm_mode"])
	}
	if _, ok := back["maclaw_llm_profiles"]; ok {
		t.Fatalf("default left role pins %#v", back["maclaw_llm_profiles"])
	}
	if back["language"] != "zh" || back["bot_display_name"] != "duty" {
		t.Fatalf("restore changed unrelated config = %#v", back)
	}

	// Nothing left to reconcile: another push must not rewrite again.
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	before := recorder.count()
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", rec, "alice", false); err != nil {
		t.Fatal(err)
	}
	if recorder.count() != before {
		t.Fatalf("restored default rewrote config %d extra times", recorder.count()-before)
	}
}

// TestOwnerLLMOverrideRestoresAdministratorDefault covers the second default:
// the provider an administrator selected for the tenant.
func TestOwnerLLMOverrideRestoresAdministratorDefault(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, ownerLLMTestRecordWithAdminDefault())
	ctx := context.Background()

	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	custom := recorder.last(t)
	assertSameRolePin(t, custom, "foreground", "MyProv", "mine-large")
	// The flat route follows the owner's own model: the paths that do not
	// resolve a role must not run on the administrator's provider while the
	// owner chose one of their own.
	if custom["maclaw_llm_current_provider"] != "MyProv" || custom["maclaw_llm_key"] != "sk-mine-secret" {
		t.Fatalf("owner route = %#v", custom)
	}

	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	back := recorder.last(t)
	if back["maclaw_llm_current_provider"] != "Admin Pick" ||
		back["maclaw_llm_key"] != "sk-ant-admin" ||
		back["maclaw_llm_model"] != "claude-sonnet-4-5" ||
		back["maclaw_llm_protocol"] != "anthropic" ||
		back["maclaw_llm_url"] != "https://api.anthropic.com" {
		t.Fatalf("restore did not return to administrator default = %#v", back)
	}
	if _, ok := ownerLLMProviderEntry(t, back, "MyProv"); ok {
		t.Fatalf("override provider survived restore = %#v", back["maclaw_llm_providers"])
	}
}

// TestOwnerLLMOverrideRestoresAfterAdministratorChangesDefault is why nothing
// snapshots the previous values. An administrator switching the tenant default
// while an override is live has to carry through; going back to an earlier
// capture would leave the owner on a provider nobody chose.
func TestOwnerLLMOverrideRestoresAfterAdministratorChangesDefault(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, ownerLLMTestRecordWithAdminDefault())
	ctx := context.Background()

	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveLLMSettings(ctx, "tenant-a", "lp_newcom000000001", []LLMProviderInput{
		{ID: "lp_admin0000000001", Name: "Admin Pick", Protocol: "anthropic", URL: "https://api.anthropic.com", Model: "claude-sonnet-4-5"},
		{ID: "lp_newcom000000001", Name: "Newcomer", Protocol: "openai", URL: "https://api.new.example/v1", Key: "sk-new", Model: "new-1"},
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	back := recorder.last(t)
	if back["maclaw_llm_current_provider"] != "Newcomer" || back["maclaw_llm_key"] != "sk-new" {
		t.Fatalf("restore ignored the new administrator default = %#v", back)
	}
}

// TestOwnerLLMOverrideRestoreUsesLiveToken pins down why a restore has to be
// recomputed rather than replayed. The viewer token rotates, so a value
// captured when the override was installed would be expired by now.
func TestOwnerLLMOverrideRestoreUsesLiveToken(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()

	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	// Outlive the viewer-token reuse window so the next write has to mint a
	// replacement, exactly as a long-running deployment would.
	svc.Now = func() time.Time { return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC) }
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	if got := recorder.last(t)["maclaw_llm_key"]; got != "viewer-token-2" {
		t.Fatalf("restore wrote %v, expected the re-issued token", got)
	}
}

func TestOwnerLLMOverrideRejectsReservedNames(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		input PrincipalLLMInput
	}{
		{name: "hub reserved", input: PrincipalLLMInput{Mode: "custom", Name: botLLMProviderName, URL: "https://x.example/v1", Key: "k", Model: "m"}},
		{name: "official group reserved", input: PrincipalLLMInput{Mode: "custom", Name: llmDefaultServiceGroup, URL: "https://x.example/v1", Key: "k", Model: "m"}},
		{name: "system-free reserved", input: PrincipalLLMInput{Mode: "custom", Name: legacyBotServiceGroupID, URL: "https://x.example/v1", Key: "k", Model: "m"}},
		{name: "missing key", input: PrincipalLLMInput{Mode: "custom", Name: "MyProv", URL: "https://x.example/v1", Model: "m"}},
		{name: "bad url", input: PrincipalLLMInput{Mode: "custom", Name: "MyProv", URL: "not-a-url", Key: "k", Model: "m"}},
		{name: "bad protocol", input: PrincipalLLMInput{Mode: "custom", Name: "MyProv", URL: "https://x.example/v1", Key: "k", Model: "m", Protocol: "gemini"}},
		{name: "bad wire api", input: PrincipalLLMInput{Mode: "custom", Name: "MyProv", URL: "https://x.example/v1", Key: "k", Model: "m", WireAPI: "streaming"}},
		{name: "unknown mode", input: PrincipalLLMInput{Mode: "sometimes", Name: "MyProv", URL: "https://x.example/v1", Key: "k", Model: "m"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, ownerLLMTestRecordWithAdminDefault())
			_, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", tc.input)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want invalid input", err)
			}
			if recorder.count() != 0 {
				t.Fatalf("rejected save still pushed %d writes to MaClawSrv", recorder.count())
			}
		})
	}
}

// TestOwnerLLMCustomNameMayMatchTenantProvider is the desktop GUI case: the
// owner picks a provider that happens to share a name with one the tenant
// already published. The dialog keeps that name. The bot config gets a
// separate row so the role runs on the owner's key.
func TestOwnerLLMCustomNameMayMatchTenantProvider(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, ownerLLMTestRecordWithAdminDefault())
	ctx := context.Background()
	in := ownerLLMTestCustomInput("sk-mine")
	in.Name = "Admin Pick"
	in.URL = "https://api.mine.example/v1"
	in.Model = "mine-flash"
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "Admin Pick" || view.URL != "https://api.mine.example/v1" || view.Model != "mine-flash" || !view.KeySet {
		t.Fatalf("view = %#v", view)
	}
	pushed := recorder.last(t)
	admin, ok := ownerLLMProviderEntry(t, pushed, "Admin Pick")
	if !ok || admin["key"] != "sk-ant-admin" || admin["url"] != "https://api.anthropic.com" {
		t.Fatalf("tenant row = %#v", admin)
	}
	const wire = "Admin Pick · owner"
	owner, ok := ownerLLMProviderEntry(t, pushed, wire)
	if !ok || owner["key"] != "sk-mine" || owner["url"] != "https://api.mine.example/v1" || owner["model"] != "mine-flash" {
		t.Fatalf("owner row = %#v", owner)
	}
	assertSameRolePin(t, pushed, "foreground", wire, "mine-flash")
	assertSameRolePin(t, pushed, "background", wire, "mine-flash")
	assertSameRolePin(t, pushed, "computer_use", wire, "mine-flash")
	if pinID := corelib.MaclawLLMLegacyProviderID(wire); pinID == corelib.MaclawLLMLegacyProviderID("Admin Pick") || pinID == "lp_admin0000000001" {
		t.Fatalf("owner pin still names the tenant provider: %s", pinID)
	}
	// The flat route runs on the owner's own row, under the name it was
	// written with, so the credential is the owner's and not the tenant's.
	if pushed["maclaw_llm_current_provider"] != wire || pushed["maclaw_llm_key"] != "sk-mine" {
		t.Fatalf("owner route = %#v", pushed)
	}
	resolved := resolvePushedRole(t, pushed, "foreground")
	if resolved.Key != "sk-mine" || resolved.Model != "mine-flash" || resolved.URL != "https://api.mine.example/v1" {
		t.Fatalf("foreground resolved to the tenant provider: %#v", resolved)
	}
}

// A TUI alias of a tenant provider is the same row to MaClawSrv. The owner's
// copy still has to win the role, because lookup returns the first match.
func TestOwnerLLMCustomAliasDoesNotUseTenantKey(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Providers[0].Name = corelib.ZhipuCodingProviderName
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	in := ownerLLMTestCustomInput("sk-mine")
	in.Name = "Zhipu GLM Coding"
	in.URL = "https://api.mine.example/v1"
	in.Model = "mine-flash"
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "Zhipu GLM Coding" {
		t.Fatalf("view name = %q", view.Name)
	}
	pushed := recorder.last(t)
	const wire = "Zhipu GLM Coding · owner"
	owner, ok := ownerLLMProviderEntry(t, pushed, wire)
	if !ok || owner["key"] != "sk-mine" {
		t.Fatalf("owner row = %#v", owner)
	}
	resolved := resolvePushedRole(t, pushed, "foreground")
	if resolved.Key != "sk-mine" || resolved.URL != "https://api.mine.example/v1" {
		t.Fatalf("alias resolved to the tenant provider: %#v", resolved)
	}
}

func TestOwnerLLMCustomNameSkipsATakenSuffix(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Providers = append(rec.LLM.Providers, llmProvider{
		ID: "lp_ownername000001", Name: "Admin Pick · owner", Protocol: "openai",
		URL: "https://api.other.example/v1", Key: "sk-other", Model: "other",
	})
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	in := ownerLLMTestCustomInput("sk-mine")
	in.Name = "Admin Pick"
	in.URL = "https://api.mine.example/v1"
	in.Model = "mine-flash"
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in); err != nil {
		t.Fatal(err)
	}
	pushed := recorder.last(t)
	const wire = "Admin Pick · owner 2"
	owner, ok := ownerLLMProviderEntry(t, pushed, wire)
	if !ok || owner["key"] != "sk-mine" {
		t.Fatalf("owner row = %#v", owner)
	}
	resolved := resolvePushedRole(t, pushed, "background")
	if resolved.Key != "sk-mine" {
		t.Fatalf("background key = %q", resolved.Key)
	}
}

func TestUniqueOwnerProviderNameStaysDistinct(t *testing.T) {
	have := []string{"Admin Pick", "Admin Pick · owner", corelib.ZhipuCodingProviderName}
	if got := uniqueOwnerProviderName("Admin Pick", have); got != "Admin Pick · owner 2" {
		t.Fatalf("taken suffix = %q", got)
	}
	if got := uniqueOwnerProviderName("Zhipu GLM Coding", have); got != "Zhipu GLM Coding · owner" {
		t.Fatalf("alias = %q", got)
	}
	if got := uniqueOwnerProviderName("DeepSeek", have); got != "DeepSeek" {
		t.Fatalf("free name = %q", got)
	}
	long := strings.Repeat("名", ownerProviderNameMaxRunes)
	got := uniqueOwnerProviderName(long, []string{long})
	if utf8.RuneCountInString(got) > ownerProviderNameMaxRunes || providerNameTaken(got, []string{long}) {
		t.Fatalf("long wire = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}

// Every numbered suffix can be occupied. The hash fallback still has to miss
// have, or the push skips the owner row and the pin binds the earlier key.
func TestUniqueOwnerProviderNameHashMissesTakenSuffixes(t *testing.T) {
	const name = "DeepSeek"
	have := []string{name}
	for n := 1; n < ownerProviderNameMaxRunes; n++ {
		have = append(have, fitOwnerProviderName(name, ownerProviderSuffix(n)))
	}
	got := uniqueOwnerProviderName(name, have)
	if providerNameTaken(got, have) || got == name || utf8.RuneCountInString(got) > ownerProviderNameMaxRunes {
		t.Fatalf("hash fallback = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if again := uniqueOwnerProviderName(name, have); again != got {
		t.Fatalf("hash fallback not stable: %q vs %q", again, got)
	}
	have = append(have, got)
	next := uniqueOwnerProviderName(name, have)
	if next == got || providerNameTaken(next, have) || utf8.RuneCountInString(next) > ownerProviderNameMaxRunes {
		t.Fatalf("second hash fallback = %q", next)
	}
}

func resolvePushedRole(t *testing.T, pushed map[string]any, role string) corelib.MaclawLLMConfig {
	t.Helper()
	raw, err := json.Marshal(pushed)
	if err != nil {
		t.Fatal(err)
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	got, err := agentservice.ResolveLLMRole(cfg, role)
	if err != nil {
		t.Fatalf("resolve %s: %v", role, err)
	}
	return got
}

func TestOwnerLLMOverrideCarriesResponsesWebsocketWire(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, ownerLLMTestRecordWithAdminDefault())
	ctx := context.Background()
	// The OpenAI codex preset ships wire_api "responses-ws". A provider chosen
	// from the desktop list has to reach MaClawSrv carrying it unchanged, or the
	// bot would talk chat-completions to an endpoint that answers neither.
	in := ownerLLMTestCustomInput("sk-oauth")
	in.Name = "OpenAI"
	in.URL = "https://chatgpt.com/backend-api/codex"
	in.Model = "gpt-5-codex"
	in.WireAPI = "responses-ws"
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in); err != nil {
		t.Fatal(err)
	}
	pushed := recorder.last(t)
	entry, ok := ownerLLMProviderEntry(t, pushed, "OpenAI")
	if !ok {
		t.Fatalf("override provider missing = %#v", pushed["maclaw_llm_providers"])
	}
	if entry["wire_api"] != "responses-ws" {
		t.Fatalf("wire_api = %#v, want responses-ws", entry["wire_api"])
	}
}

func TestOwnerLLMOverrideKeepsStoredKeyWhenBlank(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	next := ownerLLMTestCustomInput("")
	next.Model = "mine-larger"
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", next)
	if err != nil {
		t.Fatal(err)
	}
	if !view.KeySet || view.Model != "mine-larger" {
		t.Fatalf("view = %#v", view)
	}
	entry, ok := ownerLLMProviderEntry(t, recorder.last(t), "MyProv")
	if !ok || entry["key"] != "sk-mine-secret" {
		t.Fatalf("blank key did not keep the stored one: %#v", entry)
	}
}

func TestPushBotOwnerLLMWritesRoleProviderNamesWithoutKeys(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Roles = LLMRoles{
		Background:  LLMRoleAssignment{Mode: "pin", Provider: "lp_admin0000000001"},
		ComputerUse: LLMRoleAssignment{Mode: "pin", Provider: "maclaw_official_group"},
		Grounder:    LLMRoleAssignment{Mode: "inherit"},
	}
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	loaded, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", loaded, "alice", true); err != nil {
		t.Fatal(err)
	}
	cfg := recorder.last(t)
	raw, err := json.Marshal(cfg["maclaw_hub_bot_roles"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-ant") || strings.Contains(string(raw), "lp_admin") {
		t.Fatalf("roles payload leaked a key or stored provider id: %s", raw)
	}
	roles, _ := cfg["maclaw_hub_bot_roles"].(map[string]any)
	if roles == nil {
		t.Fatal("expected maclaw_hub_bot_roles to be written")
	}
	bg, _ := roles["background"].(map[string]any)
	cu, _ := roles["computer_use"].(map[string]any)
	gr, _ := roles["grounder"].(map[string]any)
	fg, _ := roles["foreground"].(map[string]any)
	if bg["mode"] != "pin" || bg["provider"] != "Admin Pick" {
		t.Fatalf("background role = %#v", bg)
	}
	if cu["mode"] != "pin" || cu["provider"] != "hub-llm" {
		t.Fatalf("computer_use role = %#v", cu)
	}
	if gr["mode"] != "inherit" || gr["provider"] != nil {
		t.Fatalf("grounder role = %#v", gr)
	}
	if fg["mode"] != "inherit" {
		t.Fatalf("foreground role = %#v", fg)
	}

	if _, err := svc.SaveLLMSettings(ctx, "tenant-a", "lp_admin0000000001", []LLMProviderInput{{
		ID: "lp_admin0000000001", Name: "Admin Pick", Protocol: "anthropic",
		URL: "https://api.anthropic.com", Model: "claude-sonnet-4-5",
	}}, nil, &LLMRoles{}); err != nil {
		t.Fatal(err)
	}
	loaded, err = svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", loaded, "alice", true); err != nil {
		t.Fatal(err)
	}
	back := recorder.last(t)
	if _, ok := back["maclaw_hub_bot_roles"]; ok {
		t.Fatalf("default roles should remove maclaw_hub_bot_roles, got %#v", back["maclaw_hub_bot_roles"])
	}
}

func assertSameRolePin(t *testing.T, cfg map[string]any, role, provider, model string) {
	t.Helper()
	profiles, _ := cfg["maclaw_llm_profiles"].(map[string]any)
	pin, _ := profiles[role].(map[string]any)
	if pin == nil {
		t.Fatalf("role %s pin missing in %#v", role, profiles)
	}
	if pin["inherit_hub"] != false || pin["model"] != model || pin["provider_id"] != corelib.MaclawLLMLegacyProviderID(provider) {
		t.Fatalf("role %s pin = %#v", role, pin)
	}
}

func TestOwnerLLMOverrideMigratesIntoRoleRows(t *testing.T) {
	rec := record{OwnerLLMOverrides: map[string]*ownerLLMOverride{
		"alice": {Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine-secret", Model: "mine-large", Protocol: "openai"},
	}}
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	view, err := svc.GetPrincipalLLM(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "custom" || view.Name != "MyProv" || view.Model != "mine-large" || !view.KeySet {
		t.Fatalf("legacy view = %#v", view)
	}
	if view.Roles == nil || view.Roles.Foreground.Model != "mine-large" || view.Roles.Background.Name != "MyProv" || view.Roles.ComputerUse.Model != "mine-large" || !view.Roles.Grounder.Unused {
		t.Fatalf("migrated roles = %#v", view.Roles)
	}
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if stored.OwnerLLMOverrides != nil {
		t.Fatalf("legacy override survived migration: %#v", stored.OwnerLLMOverrides)
	}
	if stored.OwnerBotLLMs["alice"] == nil || stored.OwnerBotLLMs["alice"].Mode != "custom" || stored.OwnerBotLLMs["alice"].Grounder != nil {
		t.Fatalf("stored choice = %#v", stored.OwnerBotLLMs["alice"])
	}
	// A second read must not invent a different choice.
	again, err := svc.GetPrincipalLLM(ctx, "tenant-a", "alice")
	if err != nil || again.Model != view.Model || again.Roles.Background.Model != "mine-large" {
		t.Fatalf("second read = %#v err=%v", again, err)
	}
}

func TestOwnerBotRolesKeepExistingRowsOverLegacyOverride(t *testing.T) {
	rec := record{
		OwnerLLMOverrides: map[string]*ownerLLMOverride{
			"alice": {Name: "Old", URL: "https://old.example/v1", Key: "sk-old", Model: "old-model", Protocol: "openai"},
		},
		OwnerBotLLMs: map[string]*ownerBotLLM{
			"alice": {
				Mode:        "custom",
				Foreground:  &ownerLLMOverride{Name: "Kept", URL: "https://kept.example/v1", Key: "sk-kept", Model: "kept-fg", Protocol: "openai"},
				Background:  &ownerLLMOverride{Name: "Kept", URL: "https://kept.example/v1", Key: "sk-kept", Model: "kept-bg", Protocol: "openai"},
				ComputerUse: &ownerLLMOverride{Name: "Kept", URL: "https://kept.example/v1", Key: "sk-kept", Model: "kept-cu", Protocol: "openai"},
			},
		},
	}
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	view, err := svc.GetPrincipalLLM(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "Kept" || view.Roles.Foreground.Model != "kept-fg" || view.Roles.Background.Model != "kept-bg" || view.Roles.ComputerUse.Model != "kept-cu" {
		t.Fatalf("role rows were replaced by the legacy override: %#v", view)
	}
	stored, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if stored.OwnerLLMOverrides != nil {
		t.Fatalf("legacy override kept beside role rows: %#v", stored.OwnerLLMOverrides)
	}
}

func TestSavePrincipalLLMRolesAreTheOnlySrvSource(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Roles = LLMRoles{
		Background: LLMRoleAssignment{Mode: "pin", Provider: "lp_admin0000000001"},
	}
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	in := PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-fg", Protocol: "openai"},
			Background:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-bg"},
			ComputerUse: PrincipalLLMRoleInput{Official: true, Model: "official-mid"},
			Grounder:    PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-ground"},
		},
	}
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "custom" || view.Name != "MyProv" || view.Model != "mine-fg" || !view.Roles.ComputerUse.Official || view.Roles.Grounder.Model != "mine-ground" {
		t.Fatalf("view = %#v", view)
	}
	pushed := recorder.last(t)
	if pushed["maclaw_bot_llm_mode"] != "custom" || pushed["maclaw_llm_current_provider"] != "MyProv" {
		t.Fatalf("flat custom config = %#v", pushed)
	}
	if _, ok := pushed["maclaw_hub_bot_roles"]; !ok {
		t.Fatal("custom mode removed administrator role pins")
	}
	assertSameRolePin(t, pushed, "foreground", "MyProv", "mine-fg")
	assertSameRolePin(t, pushed, "background", "MyProv", "mine-bg")
	assertSameRolePin(t, pushed, "computer_use", "hub-llm", "official-mid")
	assertSameRolePin(t, pushed, "grounder", "MyProv", "mine-ground")

	raw, err := json.Marshal(pushed)
	if err != nil {
		t.Fatal(err)
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	fg, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleForeground)
	if err != nil || fg.Model != "mine-fg" || fg.ProviderName != "MyProv" || fg.Key != "sk-mine" {
		t.Fatalf("foreground resolve = %+v err=%v", fg, err)
	}
	bg, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleBackground)
	if err != nil || bg.Model != "mine-bg" || bg.ProviderName != "MyProv" {
		t.Fatalf("background resolve = %+v err=%v", bg, err)
	}
	cu, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleComputerUse)
	if err != nil || cu.Model != "official-mid" || cu.ProviderName != "hub-llm" {
		t.Fatalf("computer use resolve = %+v err=%v", cu, err)
	}
	gr, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleGrounder)
	if err != nil || gr.Model != "mine-ground" {
		t.Fatalf("grounder resolve = %+v err=%v", gr, err)
	}
}

func TestDefaultViewIncludesEffectiveRolesWithoutKeys(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Roles = LLMRoles{
		Background: LLMRoleAssignment{Mode: "pin", Provider: "lp_admin0000000001"},
		Grounder:   LLMRoleAssignment{Mode: "pin", Provider: "maclaw_official_group"},
	}
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	view, err := svc.GetPrincipalLLM(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "default" || view.Stored || view.Effective == nil {
		t.Fatalf("view = %#v", view)
	}
	if view.Effective.Foreground.Name != "Admin Pick" || view.Effective.Foreground.Model != "claude-sonnet-4-5" {
		t.Fatalf("foreground effective = %#v", view.Effective.Foreground)
	}
	if view.Effective.Background.Name != "Admin Pick" || view.Effective.Background.Model != "claude-sonnet-4-5" {
		t.Fatalf("background effective = %#v", view.Effective.Background)
	}
	if !view.Effective.Grounder.Official || view.Effective.Grounder.Model != "auto" {
		t.Fatalf("grounder effective = %#v", view.Effective.Grounder)
	}
	raw, err := json.Marshal(view.Effective)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-") || strings.Contains(string(raw), "key") {
		t.Fatalf("effective view leaked a key: %s", raw)
	}
}

func TestOfficialForegroundIsDefaultForTheOldDialog(t *testing.T) {
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	view, err := svc.SavePrincipalLLM(context.Background(), "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  PrincipalLLMRoleInput{Official: true, Model: "official-mid"},
			Background:  PrincipalLLMRoleInput{Inherit: true},
			ComputerUse: PrincipalLLMRoleInput{Inherit: true},
			Grounder:    PrincipalLLMRoleInput{Unused: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Choice != "custom" || view.Mode != "default" || view.Name != "" {
		t.Fatalf("old dialog would try to select hub-llm: %#v", view)
	}
}

func TestBlankKeyCanMoveAStoredProviderBetweenRoles(t *testing.T) {
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  PrincipalLLMRoleInput{Inherit: true},
			Background:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Model: "mine-large"},
			ComputerUse: PrincipalLLMRoleInput{Inherit: true},
			Grounder:    PrincipalLLMRoleInput{Unused: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !view.Roles.Background.KeySet || view.Roles.Background.Name != "MyProv" || !view.Roles.Foreground.Inherit {
		t.Fatalf("moved provider = %#v", view.Roles)
	}
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if stored.OwnerBotLLMs["alice"].Background.Key != "sk-mine-secret" {
		t.Fatalf("key was not reused: %#v", stored.OwnerBotLLMs["alice"].Background)
	}
}

func TestLegacyBotLLMEndpointMapsOntoRoleRows(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	// An older GUI still sends one provider and no roles object.
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", ownerLLMTestCustomInput("sk-mine-secret")); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	choice := stored.OwnerBotLLMs["alice"]
	if choice == nil || choice.Foreground.Model != "mine-large" || choice.Background.Model != "mine-large" || choice.ComputerUse.Model != "mine-large" || choice.Grounder != nil {
		t.Fatalf("legacy body did not fill the three roles: %#v", choice)
	}
	// Saving default from that GUI clears the roles again.
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	if recorder.last(t)["maclaw_bot_llm_mode"] != "default" {
		t.Fatalf("legacy default did not restore the service: %#v", recorder.last(t)["maclaw_bot_llm_mode"])
	}
}

func officialLocalStages() *PrincipalLLMRolesInput {
	role := PrincipalLLMRoleInput{Official: true, Model: "auto"}
	return &PrincipalLLMRolesInput{Foreground: role, Background: role, ComputerUse: role, Grounder: role}
}

func TestCloudDefaultLeavesLocalStagesInPlace(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{
		Mode: "default", LocalRoles: officialLocalStages(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "default" || view.LocalRoles == nil || !view.LocalRoles.Foreground.Official || view.LocalRoles.Grounder.Model != "auto" {
		t.Fatalf("view = %#v", view)
	}
	again, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "custom", Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-large", Protocol: "openai"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Mode != "custom" || again.LocalRoles == nil || !again.LocalRoles.ComputerUse.Official {
		t.Fatalf("cloud custom cleared local stages: %#v", again.LocalRoles)
	}
}

func TestLocalSrvPushUsesStageModelsNotTheAdminCatalog(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: officialLocalStages()}); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	choice := ownerBotLLMOf(stored, "alice")
	stored.DialNode = "node-1"
	principal := findPrincipal(stored.Principals, "alice")
	if principal == nil {
		t.Fatal("principal missing")
	}
	if err := svc.pushBotOwnerLLM(ctx, stored, *principal, ownerLLMTestEndpoint, "viewer-local", stored.LLM, choice); err != nil {
		t.Fatal(err)
	}
	pushed := recorder.last(t)
	raw, err := json.Marshal(pushed)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(body, "sk-ant-admin") || strings.Contains(body, "api.anthropic.com") {
		t.Fatalf("admin provider leaked onto the local srv: %s", body)
	}
	if pushed["maclaw_llm_url"] != ownerLLMTestEndpoint || pushed["maclaw_llm_key"] != "viewer-local" || pushed["maclaw_bot_llm_mode"] != "custom" {
		t.Fatalf("local push = %#v", pushed)
	}
	if _, ok := pushed["maclaw_hub_bot_roles"]; ok {
		t.Fatal("administrator role pins were copied to the local srv")
	}
	assertSameRolePin(t, pushed, "foreground", "hub-llm", "auto")
	assertSameRolePin(t, pushed, "grounder", "hub-llm", "auto")
}

func TestDropUnresolvedProfilesRemovesAdminPins(t *testing.T) {
	profiles := map[string]any{
		"assistant":  map[string]any{"provider_id": corelib.MaclawLLMLegacyProviderID("Admin Pick"), "model": "claude"},
		"foreground": map[string]any{"provider_id": corelib.MaclawLLMLegacyProviderID("hub-llm"), "model": "auto"},
		"note":       "keep",
	}
	got := dropUnresolvedProfiles(profiles, []map[string]any{{"name": "hub-llm"}})
	if _, ok := got["assistant"]; ok {
		t.Fatalf("admin pin kept: %#v", got)
	}
	if got["foreground"] == nil || got["note"] != "keep" {
		t.Fatalf("kept = %#v", got)
	}
}

func TestCloudUserDoesNotReuseANodeViewerToken(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	stored.NodeLinks = []nodeLink{{
		NodeID: "node-1", BaseURL: stored.BaseURL, AdminSecret: stored.AdminSecret,
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-node", APISecret: "sec-node",
			LLMViewerToken:    "viewer-from-node",
			LLMViewerIssuedAt: svc.Now().UTC().Format(time.RFC3339),
		}},
	}}
	if err := svc.save(ctx, "tenant-a", stored); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	writes := recorder.snapshot()
	if len(writes) != 2 {
		t.Fatalf("writes = %d, want cloud then node", len(writes))
	}
	for i, write := range writes {
		if write["maclaw_llm_key"] == "viewer-from-node" {
			t.Fatalf("write %d reused the node token: %#v", i, write["maclaw_llm_key"])
		}
	}
	stored, err = svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	pub := findPrincipal(stored.Principals, "alice")
	if pub == nil || pub.LLMViewerToken == "" || pub.LLMViewerToken == "viewer-from-node" {
		t.Fatalf("public token = %#v", pub)
	}
}

func TestNodeOnlySavePushesLocalStages(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	stored.Principals = nil
	stored.NodeLinks = []nodeLink{{
		NodeID: "node-1", BaseURL: stored.BaseURL, AdminSecret: stored.AdminSecret,
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-node", APISecret: "sec-node",
		}},
	}}
	if err := svc.save(ctx, "tenant-a", stored); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: officialLocalStages()}); err != nil {
		t.Fatal(err)
	}
	writes := recorder.snapshot()
	if len(writes) != 1 {
		t.Fatalf("writes = %d, want the node only", len(writes))
	}
	raw, err := json.Marshal(writes[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-ant-admin") || strings.Contains(string(raw), "api.anthropic.com") {
		t.Fatalf("node-only push leaked the admin catalog: %s", raw)
	}
	assertSameRolePin(t, writes[0], "grounder", "hub-llm", "auto")
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	if recorder.count() != 1 {
		t.Fatalf("unchanged resave rewrote the node, writes = %d", recorder.count())
	}
}

func TestCloudStampIgnoresLocalStages(t *testing.T) {
	plain := ownerBotLLM{Mode: corelib.MaclawGoLLMModeDefault}
	withLocal := plain
	withLocal.Local = &localStageLLM{
		Foreground:  &ownerLLMOverride{Official: true, Model: "auto"},
		Background:  &ownerLLMOverride{Official: true, Model: "worker"},
		ComputerUse: &ownerLLMOverride{Official: true, Model: "auto"},
		Grounder:    &ownerLLMOverride{Official: true, Model: "auto"},
	}
	if ownerBotLLMStamp(plain) != "" || ownerBotLLMStamp(withLocal) != "" {
		t.Fatalf("cloud stamp moved with local stages: %q %q", ownerBotLLMStamp(plain), ownerBotLLMStamp(withLocal))
	}
	if localDesktopLLMStamp(plain) == localDesktopLLMStamp(withLocal) {
		t.Fatal("local stamp ignored a stage model change")
	}
}

func TestLocalStageMayReuseATenantProviderName(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, _ := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	role := PrincipalLLMRoleInput{
		Name: "Admin Pick", URL: "https://api.mine.example/v1", Key: "sk-local", Model: "mine", Protocol: "anthropic",
	}
	stages := &PrincipalLLMRolesInput{Foreground: role, Background: role, ComputerUse: role, Grounder: role}
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: stages})
	if err != nil {
		t.Fatal(err)
	}
	if view.Mode != "default" || view.LocalRoles == nil || view.LocalRoles.Foreground.Name != "Admin Pick" || !view.LocalRoles.Foreground.KeySet {
		t.Fatalf("view = %#v", view)
	}
	role.Key = ""
	role.Model = "mine-2"
	stages = &PrincipalLLMRolesInput{Foreground: role, Background: role, ComputerUse: role, Grounder: role}
	again, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: stages})
	if err != nil {
		t.Fatal(err)
	}
	if again.LocalRoles == nil || again.LocalRoles.Grounder.Model != "mine-2" || !again.LocalRoles.Grounder.KeySet {
		t.Fatalf("blank key was not kept: %#v", again.LocalRoles)
	}
}

func TestSavePushesLocalStagesToTheNodeSeparately(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	stored.NodeLinks = []nodeLink{{
		NodeID: "node-1", BaseURL: stored.BaseURL, AdminSecret: stored.AdminSecret,
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-node", APISecret: "sec-node",
		}},
	}}
	if err := svc.save(ctx, "tenant-a", stored); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: officialLocalStages()}); err != nil {
		t.Fatal(err)
	}
	writes := recorder.snapshot()
	if len(writes) != 2 {
		t.Fatalf("writes = %d, want cloud then node", len(writes))
	}
	cloudRaw, _ := json.Marshal(writes[0])
	nodeRaw, _ := json.Marshal(writes[1])
	if !strings.Contains(string(cloudRaw), "sk-ant-admin") {
		t.Fatalf("cloud push dropped the admin catalog: %s", cloudRaw)
	}
	if strings.Contains(string(nodeRaw), "sk-ant-admin") || strings.Contains(string(nodeRaw), "api.anthropic.com") {
		t.Fatalf("node push leaked the admin catalog: %s", nodeRaw)
	}
	if writes[1]["maclaw_bot_llm_mode"] != "custom" || writes[1]["maclaw_llm_key"] != "viewer-token-1" {
		t.Fatalf("node push = %#v", writes[1])
	}
	assertSameRolePin(t, writes[1], "grounder", "hub-llm", "auto")

	stored, err = svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	pub := findPrincipal(stored.Principals, "alice")
	link := findNodeLink(stored.NodeLinks, "node-1")
	nodePrincipal := findPrincipal(link.Principals, "alice")
	if pub == nil || nodePrincipal == nil || pub.LLMConfigStamp == "" || pub.LLMConfigStamp == nodePrincipal.LLMConfigStamp {
		t.Fatalf("stamps public=%q node=%q", stampOf(pub), stampOf(nodePrincipal))
	}
	view, ok := nodeView(stored, "node-1")
	if !ok {
		t.Fatal("node view")
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", view, "alice", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", stored, "alice", false); err != nil {
		t.Fatal(err)
	}
	if recorder.count() != 2 {
		t.Fatalf("a current stamp was rewritten, writes = %d", recorder.count())
	}
	// Saving the same cloud choice again must not rewrite either srv.
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default"}); err != nil {
		t.Fatal(err)
	}
	if recorder.count() != 2 {
		t.Fatalf("unchanged cloud resave rewrote config, writes = %d", recorder.count())
	}
	changed := officialLocalStages()
	changed.Background.Model = "worker"
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", PrincipalLLMInput{Mode: "default", LocalRoles: changed}); err != nil {
		t.Fatal(err)
	}
	again := recorder.snapshot()
	if len(again) != 3 {
		t.Fatalf("local stage edit wrote %d configs, want one node write", len(again))
	}
	nodeAgain, err := json.Marshal(again[2])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(nodeAgain), "sk-ant-admin") {
		t.Fatalf("local stage edit rewrote the cloud catalog: %s", nodeAgain)
	}
	assertSameRolePin(t, again[2], "background", "hub-llm", "worker")
}

func stampOf(principal *ownerPrincipal) string {
	if principal == nil {
		return ""
	}
	return principal.LLMConfigStamp
}

func TestOwnerLLMOverrideCarriesOAuthGrantAndRotations(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	// The desktop hydrates the OAuth grant of a managed login before the save
	// leaves the machine, so the srv can refresh the grant itself near expiry.
	in := ownerLLMTestCustomInput("sk-oauth-access")
	in.Name = "xAI-Grok"
	in.URL = "https://api.x.ai/v1"
	in.Model = "grok-4.7"
	in.AuthType = "oauth"
	in.RefreshToken = "refresh-1"
	in.TokenExpiresAt = 1730000000
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := ownerLLMProviderEntry(t, recorder.last(t), "xAI-Grok")
	if !ok {
		t.Fatalf("override provider missing = %#v", recorder.last(t)["maclaw_llm_providers"])
	}
	if entry["auth_type"] != "oauth" || entry["refresh_token"] != "refresh-1" || entry["token_expires_at"] != float64(1730000000) {
		t.Fatalf("oauth grant missing from srv row: %#v", entry)
	}
	// The stored choice never reaches a view: the refresh token stays in the
	// settings record, next to the key.
	viewJSON, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(viewJSON), "refresh-1") {
		t.Fatalf("view leaked the refresh token: %s", viewJSON)
	}

	// A rotation-only save (new expiry, blank everything else) must still
	// rewrite the srv config: the stamp hashes the grant, so an unchanged
	// stamp would leave the srv on the token about to die.
	before := recorder.count()
	next := ownerLLMTestCustomInput("")
	next.Name = "xAI-Grok"
	next.URL = "https://api.x.ai/v1"
	next.Model = "grok-4.7"
	next.TokenExpiresAt = 1730003600
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", next); err != nil {
		t.Fatal(err)
	}
	if recorder.count() == before {
		t.Fatal("rotation-only save did not rewrite the srv config")
	}
	entry, _ = ownerLLMProviderEntry(t, recorder.last(t), "xAI-Grok")
	if entry["token_expires_at"] != float64(1730003600) {
		t.Fatalf("rotated expiry did not ride: %#v", entry)
	}
	if entry["refresh_token"] != "refresh-1" {
		t.Fatalf("blank refresh token did not keep the stored one: %#v", entry)
	}
}

func TestOwnerLLMRoleRowsCarryOAuthGrant(t *testing.T) {
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, record{})
	ctx := context.Background()
	in := PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground: PrincipalLLMRoleInput{
				Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "sk-oauth-access",
				Model: "grok-4.7", Protocol: "openai", WireAPI: "responses",
				AuthType: "oauth", RefreshToken: "refresh-1", TokenExpiresAt: 1730000000,
			},
			Background: PrincipalLLMRoleInput{Official: true, Model: "auto"},
		},
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in); err != nil {
		t.Fatal(err)
	}
	entry, ok := ownerLLMProviderEntry(t, recorder.last(t), "xAI-Grok")
	if !ok {
		t.Fatalf("role provider missing = %#v", recorder.last(t)["maclaw_llm_providers"])
	}
	if entry["auth_type"] != "oauth" || entry["refresh_token"] != "refresh-1" || entry["token_expires_at"] != float64(1730000000) {
		t.Fatalf("oauth grant missing from role row: %#v", entry)
	}
}
