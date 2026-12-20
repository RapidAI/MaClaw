package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
)

// cloudAgentModelChoiceTestApp builds an App pointed at a stub Hub with a
// usable provider catalog (prov-review / prov-impl).
func cloudAgentModelChoiceTestApp(t *testing.T, server *httptest.Server, profiles *corelib.MaclawLLMProfiles, pins map[string]corelib.CloudAgentModelPin) *App {
	t.Helper()
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubURL: server.URL, RemoteViewerToken: "viewer-token", RemoteMachineToken: "machine-token", RemoteMachineID: "machine-test",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "prov-review", Name: "DeepSeek", URL: "https://api.deepseek.com", Key: "sk-review", Model: "deepseek-chat", Protocol: "openai", AgentType: "openclaw", ContextLength: 128000, TimeoutSec: 300, MaxOutputTokens: 8192},
			{ID: "prov-impl", Name: "Qwen", URL: "https://dashscope.example", Key: "sk-impl", Model: "qwen-coder", Protocol: "openai"},
		},
		MaclawLLMProfiles:   profiles,
		CloudAgentModelPins: pins,
	}); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestSwitchCloudAgentModelSessionPushesFullSetAndPins(t *testing.T) {
	var llmBody map[string]any
	llmCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag1":
			_, _ = w.Write([]byte(`{"id":"cag1","name":"聊天","kind":"session","status":"idle","llm_mode":"official"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			llmCalled = true
			if err := json.NewDecoder(r.Body).Decode(&llmBody); err != nil {
				t.Fatalf("decode llm body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag1","kind":"session","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-v3"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, nil)
	choice, err := app.SwitchCloudAgentModel("cag1", "", "prov-review", "deepseek-v3")
	if err != nil {
		t.Fatal(err)
	}
	if !llmCalled {
		t.Fatalf("model switch did not reach the hub")
	}
	if got := llmBody["url"]; got != "https://api.deepseek.com" {
		t.Fatalf("llm url=%v", got)
	}
	if got := llmBody["key"]; got != "sk-review" {
		t.Fatalf("llm key=%v", got)
	}
	if got := llmBody["model"]; got != "deepseek-v3" {
		t.Fatalf("llm model=%v", got)
	}
	if got := llmBody["label"]; got != "DeepSeek" {
		t.Fatalf("llm label=%v", got)
	}
	if got := llmBody["protocol"]; got != "openai" {
		t.Fatalf("llm protocol=%v", got)
	}
	if _, rides := llmBody["coding_implement"]; rides {
		t.Fatalf("session push must not carry a coding split")
	}
	if !choice.Pinned || choice.Official {
		t.Fatalf("choice pinned/official=%v/%v, want true/false", choice.Pinned, choice.Official)
	}
	if choice.ProviderID != "prov-review" || choice.Model != "deepseek-v3" {
		t.Fatalf("choice pair=%q/%q", choice.ProviderID, choice.Model)
	}
	// The pin must be on disk: it is what the chip reads back and what a
	// later partial re-push rebuilds the other slot from.
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pin, ok := cfg.CloudAgentModelPins["cag1"]
	if !ok || pin.ProviderID != "prov-review" || pin.Model != "deepseek-v3" || pin.Official {
		t.Fatalf("stored pin=%+v", pin)
	}
}

func TestSwitchCloudAgentModelCodingReviewKeepsImplementFromPin(t *testing.T) {
	var llmBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag_code":
			_, _ = w.Write([]byte(`{"id":"cag_code","name":"编程","kind":"coding","status":"idle","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-chat"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			if err := json.NewDecoder(r.Body).Decode(&llmBody); err != nil {
				t.Fatalf("decode llm body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag_code","kind":"coding","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-v3"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag_code": {ProviderID: "prov-review", ProviderName: "DeepSeek", Model: "deepseek-chat", CodingProviderID: "prov-impl", CodingProviderName: "Qwen", CodingModel: "qwen-coder"},
	})
	choice, err := app.SwitchCloudAgentModel("cag_code", "review", "prov-review", "deepseek-v3")
	if err != nil {
		t.Fatal(err)
	}
	impl, ok := llmBody["coding_implement"].(map[string]any)
	if !ok {
		t.Fatalf("coding push lost the implement split: %v", llmBody)
	}
	if got := impl["model"]; got != "qwen-coder" {
		t.Fatalf("implement model=%v, want the pinned qwen-coder", got)
	}
	if got := llmBody["model"]; got != "deepseek-v3" {
		t.Fatalf("review model=%v", got)
	}
	if choice.CodingModel != "qwen-coder" || choice.Model != "deepseek-v3" {
		t.Fatalf("choice pairs=%q/%q", choice.Model, choice.CodingModel)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pin := cfg.CloudAgentModelPins["cag_code"]
	if pin.Model != "deepseek-v3" || pin.CodingModel != "qwen-coder" {
		t.Fatalf("stored pin=%+v", pin)
	}
}

func TestSwitchCloudAgentModelCodingImplementRebuildsReviewFromPin(t *testing.T) {
	var llmBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag_code":
			_, _ = w.Write([]byte(`{"id":"cag_code","name":"编程","kind":"coding","status":"idle","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-chat"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			if err := json.NewDecoder(r.Body).Decode(&llmBody); err != nil {
				t.Fatalf("decode llm body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag_code","kind":"coding","llm_mode":"custom"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag_code": {ProviderID: "prov-review", ProviderName: "DeepSeek", Model: "deepseek-chat", CodingProviderID: "prov-impl", CodingProviderName: "Qwen", CodingModel: "qwen-coder"},
	})
	if _, err := app.SwitchCloudAgentModel("cag_code", "implement", "prov-impl", "qwen-coder-max"); err != nil {
		t.Fatal(err)
	}
	// The switched implement pair rides the nested set; the outer review set
	// is rebuilt from the pin so one write keeps the whole split.
	if got := llmBody["model"]; got != "deepseek-chat" {
		t.Fatalf("outer review model=%v, want the pinned deepseek-chat", got)
	}
	impl, ok := llmBody["coding_implement"].(map[string]any)
	if !ok {
		t.Fatalf("coding push lost the implement split: %v", llmBody)
	}
	if got := impl["model"]; got != "qwen-coder-max" {
		t.Fatalf("implement model=%v", got)
	}
}

func TestSwitchCloudAgentModelCodingImplementTakesOverWithoutReview(t *testing.T) {
	var llmBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag_code":
			_, _ = w.Write([]byte(`{"id":"cag_code","name":"编程","kind":"coding","status":"idle","llm_mode":"official"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			if err := json.NewDecoder(r.Body).Decode(&llmBody); err != nil {
				t.Fatalf("decode llm body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag_code","kind":"coding","llm_mode":"custom"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// No cloud rows and no assistant assignment: neither the pin nor the
	// default can rebuild a review pair. The srv serves the outer set for
	// every phase, so the new model takes over the whole instance and the
	// pin records it on both slots.
	app := cloudAgentModelChoiceTestApp(t, server, &corelib.MaclawLLMProfiles{Version: maclawLLMProfilesVersion}, nil)
	choice, err := app.SwitchCloudAgentModel("cag_code", "implement", "prov-impl", "qwen-coder")
	if err != nil {
		t.Fatal(err)
	}
	if got := llmBody["model"]; got != "qwen-coder" {
		t.Fatalf("outer model=%v", got)
	}
	if _, rides := llmBody["coding_implement"]; rides {
		t.Fatalf("no review pair to rebuild: the push must stay single-set")
	}
	if choice.Model != "qwen-coder" || choice.CodingModel != "qwen-coder" {
		t.Fatalf("choice pairs=%q/%q, want the takeover on both slots", choice.Model, choice.CodingModel)
	}
}

func TestResetCloudAgentModelChoicePinsOfficial(t *testing.T) {
	var patchBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/cloud-agents/cag1":
			if err := json.NewDecoder(r.Body).Decode(&patchBody); err != nil {
				t.Fatalf("decode patch body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag1","kind":"session","llm_mode":"official"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag1": {ProviderID: "prov-review", Model: "deepseek-v3"},
	})
	choice, err := app.ResetCloudAgentModelChoice("cag1")
	if err != nil {
		t.Fatal(err)
	}
	if got := patchBody["llm_mode"]; got != "official" {
		t.Fatalf("patch llm_mode=%v", got)
	}
	if !choice.Official || !choice.Pinned {
		t.Fatalf("choice official/pinned=%v/%v", choice.Official, choice.Pinned)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pin := cfg.CloudAgentModelPins["cag1"]
	if !pin.Official || pin.ProviderID != "" {
		t.Fatalf("stored pin=%+v, want the official pin", pin)
	}

	// The chip read-back reports the official pin, not the stale provider.
	read := app.cloudAgentModelPin("cag1")
	if !read.Official {
		t.Fatalf("read-back pin=%+v", read)
	}
}

func TestGetCloudAgentModelChoiceFallsBackToHubRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag1" {
			_, _ = w.Write([]byte(`{"id":"cag1","name":"聊天","kind":"session","status":"idle","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-chat"}`))
			return
		}
		t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, nil)
	choice, err := app.GetCloudAgentModelChoice("cag1")
	if err != nil {
		t.Fatal(err)
	}
	if choice.Pinned {
		t.Fatalf("unpinned instance reported pinned")
	}
	if choice.Official {
		t.Fatalf("custom-mode instance reported official")
	}
	if choice.ProviderName != "DeepSeek" || choice.Model != "deepseek-chat" {
		t.Fatalf("choice=%+v", choice)
	}
}

func TestGetCloudAgentModelChoiceOfficialRowIgnoresStaleDisplay(t *testing.T) {
	// The Hub keeps the previous llm_label/llm_model after a reset to
	// official; the switcher must not show that stale name on an official
	// row.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag1" {
			_, _ = w.Write([]byte(`{"id":"cag1","name":"聊天","kind":"session","status":"idle","llm_mode":"official","llm_label":"OldProvider","llm_model":"old-model"}`))
			return
		}
		t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, nil)
	choice, err := app.GetCloudAgentModelChoice("cag1")
	if err != nil {
		t.Fatal(err)
	}
	if !choice.Official || choice.Model != "" || choice.ProviderName != "" || choice.CodingModel != "" {
		t.Fatalf("choice=%+v, want official with no stale display fields", choice)
	}
}

func TestCloudAgentFanOutSkipsPinnedInstances(t *testing.T) {
	pushed := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents":
			_, _ = w.Write([]byte(`{"enabled":true,"instances":[` +
				`{"id":"cag_pinned","name":"钉住","kind":"session","status":"idle","llm_mode":"custom","llm_label":"Old","llm_model":"old"},` +
				`{"id":"cag_free","name":"自由","kind":"session","status":"idle","llm_mode":"custom","llm_label":"Old","llm_model":"old"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			pushed[r.URL.Path] = true
			_, _ = w.Write([]byte(`{"id":"x","kind":"session","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-chat"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, &corelib.MaclawLLMProfiles{
		Version:   maclawLLMProfilesVersion,
		Assistant: corelib.MaclawLLMProfile{ProviderID: "prov-review", Model: "deepseek-chat"},
	}, map[string]corelib.CloudAgentModelPin{
		"cag_pinned": {ProviderID: "prov-impl", Model: "qwen-coder"},
	})
	applyCloudAgentLLMDefaultAfterProfilesChangeFn(app)
	if pushed["/api/v1/cloud-agents/cag_pinned/llm"] {
		t.Fatalf("pinned instance got a default push: %v", pushed)
	}
	if !pushed["/api/v1/cloud-agents/cag_free/llm"] {
		t.Fatalf("unpinned instance lost its default push: %v", pushed)
	}
}

func TestCloudAgentFanOutStillAppliesToUnpinnedInstances(t *testing.T) {
	pushed := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents":
			_, _ = w.Write([]byte(`{"enabled":true,"instances":[{"id":"cag_free","name":"自由","kind":"session","status":"idle","llm_mode":"custom","llm_label":"Old","llm_model":"old"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			pushed[r.URL.Path] = true
			_, _ = w.Write([]byte(`{"id":"cag_free","kind":"session","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-chat"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, &corelib.MaclawLLMProfiles{
		Version:   maclawLLMProfilesVersion,
		Assistant: corelib.MaclawLLMProfile{ProviderID: "prov-review", Model: "deepseek-chat"},
	}, nil)
	applyCloudAgentLLMDefaultAfterProfilesChangeFn(app)
	if len(pushed) != 1 {
		t.Fatalf("unpinned instance pushes=%v, want exactly one", pushed)
	}
}

func TestSwitchCloudAgentModelRejectsUnusableProviders(t *testing.T) {
	hubCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag1" {
			hubCalls++
			_, _ = w.Write([]byte(`{"id":"cag1","kind":"session","status":"idle","llm_mode":"official"}`))
			return
		}
		t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubURL: server.URL, RemoteViewerToken: "viewer-token", RemoteMachineToken: "machine-token", RemoteMachineID: "machine-test",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "hub-row", Name: "Hub 内置服务", URL: "https://hub.example", Key: "k", Model: "m", IsHubService: true},
			{ID: "keyless", Name: "NoKey", URL: "https://api.example.com", Key: "", Model: "m"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SwitchCloudAgentModel("cag1", "", "hub-row", "m"); err == nil || !strings.Contains(err.Error(), "不能用于云端实例") {
		t.Fatalf("hub-service provider err=%v", err)
	}
	if _, err := app.SwitchCloudAgentModel("cag1", "", "keyless", "m"); err == nil || !strings.Contains(err.Error(), "不能用于云端实例") {
		t.Fatalf("keyless provider err=%v", err)
	}
	if _, err := app.SwitchCloudAgentModel("cag1", "", "missing", "m"); err == nil || !strings.Contains(err.Error(), "找不到该服务商") {
		t.Fatalf("unknown provider err=%v", err)
	}
	if _, err := app.SwitchCloudAgentModel("cag1", "implement", "hub-row", "m"); err == nil || !strings.Contains(err.Error(), "会话实例没有编码模型") {
		t.Fatalf("implement slot on a session instance err=%v", err)
	}
	if hubCalls != 4 {
		t.Fatalf("hub calls=%d, want only the four row reads", hubCalls)
	}
}

func TestApplyCloudAgentModelPinsPatchDropsEmptyEntries(t *testing.T) {
	cfg := corelib.AppConfig{}
	if err := applyCloudAgentModelPinsPatch(&cfg, map[string]any{
		"cag_a": map[string]any{"provider_id": "prov-1", "model": "m1"},
		"cag_b": map[string]any{},
		"cag_c": map[string]any{"official": true},
	}); err != nil {
		t.Fatal(err)
	}
	if len(cfg.CloudAgentModelPins) != 2 {
		t.Fatalf("pins=%+v", cfg.CloudAgentModelPins)
	}
	if cfg.CloudAgentModelPins["cag_a"].Model != "m1" || !cfg.CloudAgentModelPins["cag_c"].Official {
		t.Fatalf("pins=%+v", cfg.CloudAgentModelPins)
	}
	if _, rode := cfg.CloudAgentModelPins["cag_b"]; rode {
		t.Fatalf("empty entry survived: %+v", cfg.CloudAgentModelPins)
	}
	if err := applyCloudAgentModelPinsPatch(&cfg, nil); err != nil {
		t.Fatal(err)
	}
	if cfg.CloudAgentModelPins != nil {
		t.Fatalf("nil value must clear the field: %+v", cfg.CloudAgentModelPins)
	}
}

// 结构化显式 case 与 schemaConfigStructuredSwitchKeys 成对存在，字段归属
// 桌面端（MaClawSrv / user-web 都不暴露这个切换芯片的状态）。
func TestCloudAgentModelPinsSchemaRegistration(t *testing.T) {
	meta, ok := bubaoConfigSchemaFieldMap()["cloud_agent_model_pins"]
	if !ok {
		t.Fatal("cloud_agent_model_pins missing from reflected schema")
	}
	if meta.Type != "object" || !meta.Mutable || meta.Secret || meta.RestartRequired {
		t.Fatalf("schema metadata = %+v", meta)
	}
	if meta.Scope != coreconfig.AppConfigScopeGUIOnly || meta.Title == "" || meta.Description == "" || meta.HeadlessSupport || meta.UserWebVisible {
		t.Fatalf("schema ownership/labels = %+v", meta)
	}
	if !bubaoConfigFieldPatchable("cloud_agent_model_pins") || !schemaConfigStructuredSwitchKeys["cloud_agent_model_pins"] {
		t.Fatal("structured switch registration and patchable flag must be paired")
	}
}

func TestCloudAgentModelClearCodingSlotDropsImplement(t *testing.T) {
	var llmBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag_code":
			_, _ = w.Write([]byte(`{"id":"cag_code","name":"编程","kind":"coding","status":"idle","llm_mode":"custom","llm_label":"DeepSeek","llm_model":"deepseek-v3"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/llm"):
			if err := json.NewDecoder(r.Body).Decode(&llmBody); err != nil {
				t.Fatalf("decode llm body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":"cag_code","kind":"coding","llm_mode":"custom"}`))
		default:
			t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag_code": {ProviderID: "prov-review", ProviderName: "DeepSeek", Model: "deepseek-v3", CodingProviderID: "prov-impl", CodingProviderName: "Qwen", CodingModel: "qwen-coder"},
	})
	choice, err := app.ClearCloudAgentCodingModel("cag_code")
	if err != nil {
		t.Fatal(err)
	}
	// The review model serves every phase again: a single-set push.
	if got := llmBody["model"]; got != "deepseek-v3" {
		t.Fatalf("outer model=%v", got)
	}
	if _, rides := llmBody["coding_implement"]; rides {
		t.Fatalf("clear must drop the coding split: %v", llmBody)
	}
	if !choice.Pinned || choice.Official || choice.Model != "deepseek-v3" {
		t.Fatalf("choice=%+v", choice)
	}
	// Single-set coding instance: the coding display mirrors the review pair.
	if choice.CodingProviderID != "prov-review" || choice.CodingModel != "deepseek-v3" {
		t.Fatalf("choice coding display=%+v, want the review pair mirrored", choice)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pin := cfg.CloudAgentModelPins["cag_code"]
	if pin.Model != "deepseek-v3" || pin.CodingProviderID != "" || pin.CodingModel != "" {
		t.Fatalf("stored pin=%+v, want only the review pair", pin)
	}
}

func TestGetCloudAgentModelChoicePinWinsOverHubRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/cloud-agents/cag_code" {
			// The hub row still shows the pre-switch default; the pin is
			// the operator's newer explicit choice and must win.
			_, _ = w.Write([]byte(`{"id":"cag_code","name":"编程","kind":"coding","status":"idle","llm_mode":"custom","llm_label":"Stale","llm_model":"stale-model"}`))
			return
		}
		t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag_code": {ProviderID: "prov-review", ProviderName: "DeepSeek", Model: "deepseek-v3", CodingProviderID: "prov-impl", CodingProviderName: "Qwen", CodingModel: "qwen-coder"},
	})
	choice, err := app.GetCloudAgentModelChoice("cag_code")
	if err != nil {
		t.Fatal(err)
	}
	if !choice.Pinned || choice.Official || choice.Kind != "coding" {
		t.Fatalf("choice=%+v", choice)
	}
	if choice.ProviderID != "prov-review" || choice.Model != "deepseek-v3" ||
		choice.CodingProviderID != "prov-impl" || choice.CodingModel != "qwen-coder" {
		t.Fatalf("choice=%+v, want the pinned pairs", choice)
	}
}

func TestCloudAgentModelDeleteClearsPin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v1/cloud-agents/cag_gone" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		t.Errorf("unexpected hub call %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()

	app := cloudAgentModelChoiceTestApp(t, server, nil, map[string]corelib.CloudAgentModelPin{
		"cag_gone": {ProviderID: "prov-review", ProviderName: "DeepSeek", Model: "deepseek-v3"},
		"cag_kept": {ProviderID: "prov-impl", ProviderName: "Qwen", Model: "qwen-coder"},
	})
	if err := app.DeleteCloudAgent("cag_gone"); err != nil {
		t.Fatal(err)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, gone := cfg.CloudAgentModelPins["cag_gone"]; gone {
		t.Fatalf("deleted instance kept its pin: %+v", cfg.CloudAgentModelPins)
	}
	if kept := cfg.CloudAgentModelPins["cag_kept"]; kept.ProviderID != "prov-impl" {
		t.Fatalf("unrelated pin was disturbed: %+v", cfg.CloudAgentModelPins)
	}
}
