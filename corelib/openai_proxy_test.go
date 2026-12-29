package corelib

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNeedsOpenAIProxy(t *testing.T) {
	tests := []struct {
		name        string
		requiredEnv []string
		extraEnv    map[string]string
		want        bool
	}{
		{
			name:        "required_env contains OPENAI_API_KEY, no extra_env",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{},
			want:        true,
		},
		{
			name:        "required_env contains OPENAI_API_KEY among others, no extra_env",
			requiredEnv: []string{"OTHER_VAR", "OPENAI_API_KEY", "ANOTHER_VAR"},
			extraEnv:    map[string]string{},
			want:        true,
		},
		{
			name:        "required_env does not contain OPENAI_API_KEY",
			requiredEnv: []string{"OTHER_VAR", "SOME_KEY"},
			extraEnv:    map[string]string{},
			want:        false,
		},
		{
			name:        "empty required_env",
			requiredEnv: []string{},
			extraEnv:    map[string]string{},
			want:        false,
		},
		{
			name:        "nil required_env",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			want:        false,
		},
		{
			name:        "user provides OPENAI_API_KEY in extra_env",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_API_KEY": "sk-user-key"},
			want:        false,
		},
		{
			name:        "base url alone does not satisfy required OPENAI_API_KEY",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_BASE_URL": "https://api.example.com/v1"},
			want:        true,
		},
		{
			name:        "user provides both OPENAI_API_KEY and OPENAI_BASE_URL",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_API_KEY": "sk-user", "OPENAI_BASE_URL": "https://api.example.com"},
			want:        false,
		},
		{
			name:        "extra_env has OPENAI_API_KEY with empty value",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_API_KEY": ""},
			want:        true,
		},
		{
			name:        "extra_env has OPENAI_BASE_URL with empty value",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_BASE_URL": ""},
			want:        true,
		},
		{
			name:        "nil extra_env map",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    nil,
			want:        true,
		},
		{
			name:        "lowercase openai_api_key is matched",
			requiredEnv: []string{"openai_api_key"},
			extraEnv:    map[string]string{},
			want:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NeedsOpenAIProxy(tt.requiredEnv, tt.extraEnv)
			if got != tt.want {
				t.Errorf("NeedsOpenAIProxy(%v, %v) = %v, want %v",
					tt.requiredEnv, tt.extraEnv, got, tt.want)
			}
		})
	}
}

func TestValidateOpenAIProxyUpstreamConfigRequiresRemoteAuth(t *testing.T) {
	tests := []struct {
		name    string
		cfg     OpenAIProxyConfig
		wantErr bool
	}{
		{
			name:    "missing url model",
			cfg:     OpenAIProxyConfig{URL: "", Model: ""},
			wantErr: true,
		},
		{
			name:    "oauth remote without key",
			cfg:     OpenAIProxyConfig{URL: "https://chatgpt.com/backend-api/codex", Model: "gpt-5.4", AuthType: "oauth"},
			wantErr: true,
		},
		{
			name:    "remote unknown auth without key",
			cfg:     OpenAIProxyConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
			wantErr: true,
		},
		{
			name:    "remote with key",
			cfg:     OpenAIProxyConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-chat", Key: "sk-test"},
			wantErr: false,
		},
		{
			name:    "explicit no auth remote",
			cfg:     OpenAIProxyConfig{URL: "https://gateway.example/v1", Model: "local", AuthType: "none"},
			wantErr: false,
		},
		{
			name:    "loopback without key",
			cfg:     OpenAIProxyConfig{URL: "http://127.0.0.1:11434/v1", Model: "local"},
			wantErr: false,
		},
		{
			name: "upstream snapshot supplies url and key",
			cfg: OpenAIProxyConfig{Upstream: MaclawLLMConfig{
				URL: "https://api.deepseek.com/v1", Model: "deepseek-chat", Key: "sk-test",
			}},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateOpenAIProxyUpstreamConfig(tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateOpenAIProxyUpstreamConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestNeedsOpenAIProxyAuto(t *testing.T) {
	// Create a temp dir with a Python script that references OPENAI_API_KEY
	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "translate.py"), []byte(`
import os
api_key = os.environ.get("OPENAI_API_KEY", "")
base_url = os.environ.get("OPENAI_BASE_URL", "")
`), 0644)

	// Create another temp dir with a script that does NOT reference OpenAI vars
	tmpDirNoRef := t.TempDir()
	os.WriteFile(filepath.Join(tmpDirNoRef, "helper.py"), []byte(`
import os
print("hello world")
`), 0644)

	tests := []struct {
		name        string
		requiredEnv []string
		extraEnv    map[string]string
		steps       []NLSkillStep
		skillDir    string
		noLLMAPI    bool
		want        bool
	}{
		{
			name:        "default-on: no env and no declaration starts proxy",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "",
			want:        true,
		},
		{
			name:        "explicit RequiredEnv starts proxy",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "",
			want:        true,
		},
		{
			name:        "explicit OPENAI_BASE_URL starts proxy",
			requiredEnv: []string{"OPENAI_BASE_URL"},
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "",
			want:        true,
		},
		{
			name:        "no_llm_api skips proxy",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "",
			noLLMAPI:    true,
			want:        false,
		},
		{
			name:        "no_llm_api skips proxy even with explicit RequiredEnv",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "",
			noLLMAPI:    true,
			want:        false,
		},
		{
			name:        "no_llm_api skips proxy even when scripts reference OpenAI",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    tmpDir,
			noLLMAPI:    true,
			want:        false,
		},
		{
			name:        "user provided api key skips proxy",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"OPENAI_API_KEY": "sk-user"},
			steps:       nil,
			skillDir:    "",
			want:        false,
		},
		{
			name:        "user provided key skip is case-insensitive",
			requiredEnv: []string{"OPENAI_API_KEY"},
			extraEnv:    map[string]string{"openai_api_key": "sk-user"},
			steps:       nil,
			skillDir:    "",
			want:        false,
		},
		{
			name:        "user provided base url skips proxy",
			requiredEnv: []string{"OPENAI_BASE_URL"},
			extraEnv:    map[string]string{"OPENAI_BASE_URL": "https://api.example.com/v1"},
			steps:       nil,
			skillDir:    "",
			want:        false,
		},
		{
			name:        "user provided credentials win over no_llm_api absence",
			requiredEnv: nil,
			extraEnv: map[string]string{
				"OPENAI_API_KEY":  "sk-user",
				"OPENAI_BASE_URL": "https://api.example.com/v1",
			},
			steps:    nil,
			skillDir: "",
			want:     false,
		},
		{
			name:        "step-level required_env starts proxy",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps: []NLSkillStep{{
				Action: "bash",
				Params: map[string]interface{}{"required_env": "OPENAI_API_KEY"},
			}},
			skillDir: "",
			want:     true,
		},
		{
			name:        "step command reference starts proxy",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps: []NLSkillStep{
				{Action: "bash", Params: map[string]interface{}{"command": `python translate.py --key "$OPENAI_API_KEY"`}},
			},
			skillDir: "",
			want:     true,
		},
		{
			name:        "non-bash step without reference still starts proxy (default-on)",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps: []NLSkillStep{
				{Action: "craft_tool", Params: map[string]interface{}{"command": `OPENAI_API_KEY is needed`}},
			},
			skillDir: "",
			want:     true,
		},
		{
			name:        "script files referencing OpenAI start proxy",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    tmpDir,
			want:        true,
		},
		{
			name:        "scripts without OpenAI reference still start proxy (default-on)",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    tmpDirNoRef,
			want:        true,
		},
		{
			name:        "nonexistent skillDir still starts proxy (default-on)",
			requiredEnv: nil,
			extraEnv:    map[string]string{},
			steps:       nil,
			skillDir:    "/nonexistent/path/12345",
			want:        true,
		},
		{
			name:        "user provided key skips proxy despite script references",
			requiredEnv: nil,
			extraEnv:    map[string]string{"OPENAI_API_KEY": "sk-user"},
			steps:       nil,
			skillDir:    tmpDir,
			want:        false,
		},
		{
			name:        "user provided base url skips proxy despite script references",
			requiredEnv: nil,
			extraEnv:    map[string]string{"OPENAI_BASE_URL": "https://api.example.com"},
			steps:       nil,
			skillDir:    tmpDir,
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clear process-level OpenAI env to avoid interference.
			prev, had := os.LookupEnv("OPENAI_API_KEY")
			os.Unsetenv("OPENAI_API_KEY")
			prevBaseURL, hadBaseURL := os.LookupEnv("OPENAI_BASE_URL")
			os.Unsetenv("OPENAI_BASE_URL")
			defer func() {
				if had {
					os.Setenv("OPENAI_API_KEY", prev)
				}
				if hadBaseURL {
					os.Setenv("OPENAI_BASE_URL", prevBaseURL)
				}
			}()

			got := NeedsOpenAIProxyAuto(tt.requiredEnv, tt.extraEnv, tt.steps, tt.skillDir, tt.noLLMAPI)
			if got != tt.want {
				t.Errorf("NeedsOpenAIProxyAuto() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNeedsOpenAIProxyAuto_ProcessEnvOverride(t *testing.T) {
	// When OPENAI_API_KEY is set in process env, the proxy should not start
	// (user key wins) even though the default is on.
	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "script.py"), []byte(`os.environ["OPENAI_API_KEY"]`), 0644)

	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Setenv("OPENAI_API_KEY", "sk-from-process-env")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		} else {
			os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	got := NeedsOpenAIProxyAuto(nil, map[string]string{}, nil, tmpDir, false)
	if got != false {
		t.Errorf("NeedsOpenAIProxyAuto() = true, want false when OPENAI_API_KEY is in process env")
	}
}

func TestNeedsOpenAIProxyAuto_SubdirScan(t *testing.T) {
	// Script in scripts/ subdirectory references OPENAI_API_KEY. Under the
	// default-on policy the proxy starts regardless of scan results; this
	// case pins the behavior for hub-style skills without declarations.
	tmpDir := t.TempDir()
	scriptsDir := filepath.Join(tmpDir, "scripts")
	os.Mkdir(scriptsDir, 0755)
	os.WriteFile(filepath.Join(scriptsDir, "api_call.py"), []byte(`
api_key = os.environ.get("OPENAI_API_KEY")
`), 0644)

	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Unsetenv("OPENAI_API_KEY")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		}
	}()

	got := NeedsOpenAIProxyAuto(nil, map[string]string{}, nil, tmpDir, false)
	if got != true {
		t.Errorf("NeedsOpenAIProxyAuto() = false, want true for hub-style skill without declaration")
	}
}

func TestNeedsOpenAIProxyAuto_NilExtraEnv(t *testing.T) {
	// nil extraEnv should not panic (app_nl_skills.go passes nil)
	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Unsetenv("OPENAI_API_KEY")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		}
	}()

	got := NeedsOpenAIProxyAuto([]string{"OPENAI_API_KEY"}, nil, nil, "", false)
	if got != true {
		t.Errorf("NeedsOpenAIProxyAuto() = false, want true with nil extraEnv and explicit RequiredEnv")
	}
}

func TestNeedsOpenAIProxyAuto_StaleProxyKey(t *testing.T) {
	// When process env has the stale maclaw proxy sentinel key
	// ("sk-maclaw-local-proxy") and the skill explicitly requires
	// OPENAI_API_KEY, the proxy should still start (return true).
	// This prevents the bug where a previous proxy session's os.Setenv
	// leaks and blocks subsequent proxy startups.
	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Setenv("OPENAI_API_KEY", "sk-maclaw-local-proxy")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		} else {
			os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	// Explicit RequiredEnv + stale proxy key → should start proxy
	got := NeedsOpenAIProxyAuto([]string{"OPENAI_API_KEY"}, map[string]string{}, nil, "", false)
	if got != true {
		t.Errorf("NeedsOpenAIProxyAuto() = false, want true when process env has stale proxy key and skill explicitly requires OPENAI_API_KEY")
	}
}

func TestNeedsOpenAIProxyAuto_StaleProxyKeyAutoDetect(t *testing.T) {
	// When process env has the stale proxy key and the skill doesn't
	// explicitly declare RequiredEnv, the proxy should still start.
	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "script.py"), []byte(`os.environ["OPENAI_API_KEY"]`), 0644)

	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Setenv("OPENAI_API_KEY", "sk-maclaw-local-proxy")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		} else {
			os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	got := NeedsOpenAIProxyAuto(nil, map[string]string{}, nil, tmpDir, false)
	if got != true {
		t.Errorf("NeedsOpenAIProxyAuto() = false, want true when process env has stale proxy key and no credentials are provided")
	}
}

func TestNeedsOpenAIProxyAuto_NoLLMAPIWithStaleProxyKey(t *testing.T) {
	// no_llm_api still skips the proxy when the process env only carries the
	// stale sentinel key.
	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Setenv("OPENAI_API_KEY", "sk-maclaw-local-proxy")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		} else {
			os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	got := NeedsOpenAIProxyAuto(nil, map[string]string{}, nil, "", true)
	if got != false {
		t.Errorf("NeedsOpenAIProxyAuto() = true, want false when skill declares no_llm_api")
	}
}

func TestNeedsOpenAIProxyAuto_RealKeyInProcessEnv(t *testing.T) {
	// When process env has a real (non-proxy) OPENAI_API_KEY,
	// the proxy should NOT start even if skill explicitly requires it.
	prev, had := os.LookupEnv("OPENAI_API_KEY")
	os.Setenv("OPENAI_API_KEY", "sk-real-user-provided-key-12345")
	defer func() {
		if had {
			os.Setenv("OPENAI_API_KEY", prev)
		} else {
			os.Unsetenv("OPENAI_API_KEY")
		}
	}()

	got := NeedsOpenAIProxyAuto([]string{"OPENAI_API_KEY"}, map[string]string{}, nil, "", false)
	if got != false {
		t.Errorf("NeedsOpenAIProxyAuto() = true, want false when process env has real OPENAI_API_KEY")
	}
}

func TestRouteProtocol(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		wireAPI  string
		want     string
	}{
		{"empty config defaults to openai", "", "", "openai"},
		{"protocol openai", "openai", "", "openai"},
		{"protocol OPENAI case insensitive", "OPENAI", "", "openai"},
		{"protocol anthropic", "anthropic", "", "anthropic"},
		{"protocol Anthropic case insensitive", "Anthropic", "", "anthropic"},
		{"protocol ANTHROPIC uppercase", "ANTHROPIC", "", "anthropic"},
		{"wireAPI responses", "", "responses", "responses"},
		{"wireAPI responses-ws", "", "responses-ws", "responses"},
		{"wireAPI Responses with spaces", "", "  Responses  ", "responses"},
		{"wireAPI Responses-WS uppercase", "", "Responses-WS", "responses"},
		{"wireAPI chat defaults to openai", "", "chat", "openai"},
		{"anthropic protocol takes precedence over wireAPI", "anthropic", "responses", "anthropic"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewOpenAIProxy(OpenAIProxyConfig{
				Protocol: tt.protocol,
				WireAPI:  tt.wireAPI,
			})
			got := p.routeProtocol()
			if got != tt.want {
				t.Errorf("routeProtocol() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandleChatCompletions_PathValidation(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	// Test 404 for wrong path
	resp, err := http.Post(baseURL+"/v1/unknown", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 404 {
		t.Errorf("wrong path: got status %d, want 404", resp.StatusCode)
	}

	var errBody map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&errBody)
	errObj, _ := errBody["error"].(map[string]interface{})
	if errObj["message"] != "Not Found" {
		t.Errorf("wrong error message: %v", errObj["message"])
	}
	if errObj["type"] != "invalid_request_error" {
		t.Errorf("wrong error type: %v", errObj["type"])
	}
}

func TestHandleChatCompletions_ModelsCompatibility(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{Model: "glm-5.1"})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	resp, err := http.Get(baseURL + "/v1/models")
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("models status = %d, want 200", resp.StatusCode)
	}
	var list map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	if list["object"] != "list" {
		t.Fatalf("models object = %#v, want list", list["object"])
	}
	data := list["data"].([]interface{})
	model := data[0].(map[string]interface{})
	if model["id"] != "glm-5.1" || model["object"] != "model" {
		t.Fatalf("model object = %#v", model)
	}

	resp, err = http.Get(baseURL + "/v1/models/custom-model")
	if err != nil {
		t.Fatalf("request model error: %v", err)
	}
	defer resp.Body.Close()
	var single map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&single); err != nil {
		t.Fatalf("decode model: %v", err)
	}
	if single["id"] != "custom-model" || single["object"] != "model" {
		t.Fatalf("single model = %#v", single)
	}

	resp, err = http.Get(baseURL + "/models")
	if err != nil {
		t.Fatalf("request non-v1 models error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("non-v1 models status = %d, want 200", resp.StatusCode)
	}

	resp, err = http.Get(baseURL + "/models/alias-model")
	if err != nil {
		t.Fatalf("request non-v1 model error: %v", err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&single); err != nil {
		t.Fatalf("decode non-v1 model: %v", err)
	}
	if single["id"] != "alias-model" || single["object"] != "model" {
		t.Fatalf("non-v1 single model = %#v", single)
	}
}

func TestHandleChatCompletions_AcceptsNonV1ChatPath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("upstream path = %q, want /v1/chat/completions", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	p := NewOpenAIProxy(OpenAIProxyConfig{URL: upstream.URL, Key: "sk-test", Model: "test-model"})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	body := `{"model":"ignored","messages":[{"role":"user","content":"hello"}]}`
	resp, err := http.Post(baseURL+"/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("non-v1 chat status = %d body=%s", resp.StatusCode, data)
	}
}

func TestOpenAIProxyForwardsAssistantUpstreamIdentity(t *testing.T) {
	var gotModel, gotHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Assistant-Marker")
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream body: %v", err)
		}
		gotModel, _ = body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"assistant-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	cfg := OpenAIProxyConfigFromLLM(MaclawLLMConfig{
		URL:             upstream.URL,
		Key:             "sk-assistant",
		Model:           "assistant-model",
		Protocol:        "openai",
		ProviderName:    "Assistant Provider",
		AuthType:        "oauth",
		AgentType:       "opencode",
		TraeMachineID:   "machine-1",
		ThinkingMode:    "enabled",
		ReasoningEffort: "high",
	})
	cfg.DecorateUpstream = func(r *http.Request, c MaclawLLMConfig) {
		r.Header.Set("X-Assistant-Marker", c.ProviderName+"|"+c.TraeMachineID+"|"+c.AuthType)
	}
	p := NewOpenAIProxy(cfg)
	resolved := p.maclawLLMConfig()
	if resolved.ProviderName != "Assistant Provider" || resolved.TraeMachineID != "machine-1" || resolved.AuthType != "oauth" || resolved.AgentType != "opencode" || resolved.Model != "assistant-model" {
		t.Fatalf("resolved config = %+v", resolved)
	}
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", port), "application/json", strings.NewReader(`{"model":"caller-model","messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d body=%s", resp.StatusCode, data)
	}
	if gotModel != "assistant-model" {
		t.Fatalf("upstream model = %q, want assistant-model", gotModel)
	}
	if gotHeader != "Assistant Provider|machine-1|oauth" {
		t.Fatalf("assistant marker = %q", gotHeader)
	}
}

func TestOpenAIProxyHeaderTransportLeavesCallerRequestAlone(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Assistant-Marker") != "Assistant Provider" {
			t.Errorf("upstream marker = %q", r.Header.Get("X-Assistant-Marker"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	req, err := http.NewRequest(http.MethodGet, upstream.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	transport := openAIProxyHeaderTransport{
		cfg: MaclawLLMConfig{ProviderName: "Assistant Provider"},
		decorate: func(r *http.Request, c MaclawLLMConfig) {
			r.Header.Set("X-Assistant-Marker", c.ProviderName)
		},
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := req.Header.Get("X-Assistant-Marker"); got != "" {
		t.Fatalf("caller request marker = %q, want empty", got)
	}
}

func TestOpenAIProxyRouteFollowsUpstreamSnapshot(t *testing.T) {
	responses := NewOpenAIProxy(OpenAIProxyConfig{Upstream: MaclawLLMConfig{
		URL: "https://api.example/v1", Model: "assistant-model", Protocol: "openai", WireAPI: "responses",
	}})
	if got := responses.routeProtocol(); got != "responses" {
		t.Fatalf("route = %q, want responses from the upstream snapshot", got)
	}
	anthropic := NewOpenAIProxy(OpenAIProxyConfig{Upstream: MaclawLLMConfig{
		URL: "https://api.example", Model: "assistant-model", Protocol: "anthropic",
	}})
	if got := anthropic.routeProtocol(); got != "anthropic" {
		t.Fatalf("route = %q, want anthropic from the upstream snapshot", got)
	}
}

func TestOpenAIProxyOpenCodeUsesAssistantGateway(t *testing.T) {
	var gotURL, gotClient string
	body := `{"id":"chatcmpl-test","object":"chat.completion","model":"gpt-5","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
	p := NewOpenAIProxy(OpenAIProxyConfig{
		Upstream: MaclawLLMConfig{URL: "https://opencode.ai/zen/v1", Key: "sk-test", Model: "gpt-5"},
		BaseTransport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			gotClient = r.Header.Get("x-opencode-client")
			return &http.Response{
				StatusCode:    http.StatusOK,
				Status:        "200 OK",
				Proto:         "HTTP/1.1",
				ProtoMajor:    1,
				ProtoMinor:    1,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader(body)),
				ContentLength: int64(len(body)),
				Request:       r,
			}, nil
		}),
	})
	if _, _, err := p.forwardOpenAI(context.Background(), map[string]interface{}{
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}},
	}); err != nil {
		t.Fatal(err)
	}
	if gotURL != "https://opencode.ai/inference/go/openai/v1/chat/completions" {
		t.Fatalf("upstream url = %q", gotURL)
	}
	if gotClient != "cli" {
		t.Fatalf("x-opencode-client = %q", gotClient)
	}
	free := NewOpenAIProxy(OpenAIProxyConfig{Upstream: MaclawLLMConfig{
		URL: "https://opencode.ai/zen/go/v1", Key: "sk-test", Model: "glm-5.3-flash-free",
	}})
	if got := free.openAIWireConfig().URL; got != "https://opencode.ai/inference/openai/v1" {
		t.Fatalf("free gateway = %q", got)
	}
	plain := NewOpenAIProxy(OpenAIProxyConfig{URL: "https://api.deepseek.com/v1", Key: "sk-test", Model: "deepseek-chat"})
	if got := plain.openAIWireConfig().URL; got != "https://api.deepseek.com/v1" {
		t.Fatalf("non-opencode url = %q", got)
	}
}

func TestOpenAIProxyForwardStopsWhenCallerCancels(t *testing.T) {
	started := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
		case <-timer.C:
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"late"}}]}`)
	}))
	defer upstream.Close()

	p := NewOpenAIProxy(OpenAIProxyConfig{URL: upstream.URL, Key: "sk-test", Model: "test-model"})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	start := time.Now()
	_, _, err := p.forwardOpenAI(ctx, map[string]interface{}{
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}},
	})
	if err == nil {
		t.Fatal("cancelled caller returned a successful upstream response")
	}
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Fatalf("cancel took %s, upstream call kept running", elapsed)
	}
}

func TestHandleChatCompletions_ReportsUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18,"prompt_tokens_details":{"cached_tokens":3},"cache_creation_input_tokens":5}}`)
	}))
	defer upstream.Close()

	var got OpenAIProxyUsage
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:               upstream.URL,
		Key:               "sk-test",
		Model:             "test-model",
		UsageCallbackSync: true,
		UsageCallback: func(usage OpenAIProxyUsage) {
			got = usage
		},
	})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	body := `{"model":"ignored","messages":[{"role":"user","content":"hello"}]}`
	resp, err := http.Post(baseURL+"/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d body=%s", resp.StatusCode, data)
	}
	if got.InputTokens != 11 || got.OutputTokens != 7 || got.CachedInputTokens != 3 || got.CacheWriteTokens != 5 || got.Estimated {
		t.Fatalf("usage = %#v", got)
	}
}

func TestOpenAIProxyRecordUsageSyncRecoversPanic(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{
		UsageCallbackSync: true,
		UsageCallback: func(OpenAIProxyUsage) {
			panic("boom")
		},
	})

	p.recordUsage(
		map[string]interface{}{"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}},
		[]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`),
		http.StatusOK,
	)
}

func TestOpenAIProxyUsageFromResponse_TotalOnlyDoesNotOvercount(t *testing.T) {
	got := openAIProxyUsageFromResponse(
		map[string]interface{}{"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}},
		[]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"total_tokens":18}}`),
	)
	if got.InputTokens != 18 || got.OutputTokens != 0 || got.Estimated {
		t.Fatalf("usage = %#v", got)
	}
}

func TestOpenAIProxyFlattenText_FallsBackToJSONForSchemas(t *testing.T) {
	text := openAIProxyFlattenText(map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"city": map[string]interface{}{"type": "string", "description": "city name"},
		},
		"required": []interface{}{"city"},
	})
	if !strings.Contains(text, "properties") || !strings.Contains(text, "city") {
		t.Fatalf("flattened schema = %q", text)
	}
}

func TestOpenAIProxyUsageFromResponse_FoldsSeparateReasoningTokens(t *testing.T) {
	got := openAIProxyUsageFromResponse(
		map[string]interface{}{"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}},
		[]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":100,"completion_tokens":50,"total_tokens":550,"completion_tokens_details":{"reasoning_tokens":400}}}`),
	)
	if got.InputTokens != 100 || got.OutputTokens != 450 || got.Estimated {
		t.Fatalf("usage = %#v, want 100/450 without estimate", got)
	}
}

func TestOpenAIProxyUsageFromResponse_PromptDetailsCacheWrite(t *testing.T) {
	got := openAIProxyUsageFromResponse(
		map[string]interface{}{"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}},
		[]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cache_creation_tokens":4}}}`),
	)
	if got.CacheWriteTokens != 4 {
		t.Fatalf("cache write tokens = %d, want 4; usage=%#v", got.CacheWriteTokens, got)
	}
}

func TestHandleResponses_ConvertsToChatAndBack(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("upstream path = %q, want /v1/chat/completions", r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode upstream request: %v", err)
		}
		if _, ok := body["input"]; ok {
			t.Fatalf("responses input leaked to chat upstream: %#v", body)
		}
		if _, ok := body["messages"]; !ok {
			t.Fatalf("chat messages missing: %#v", body)
		}
		if body["max_tokens"] != float64(77) {
			t.Fatalf("max_tokens = %#v, want 77", body["max_tokens"])
		}
		tools := body["tools"].([]interface{})
		fn := tools[0].(map[string]interface{})["function"].(map[string]interface{})
		if fn["name"] != "get_ticket" {
			t.Fatalf("tool function = %#v", fn)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"checking","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_ticket","arguments":"{\"id\":\"T-1\"}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer upstream.Close()

	p := NewOpenAIProxy(OpenAIProxyConfig{URL: upstream.URL, Key: "sk-test", Model: "test-model"})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	body := `{"model":"test-model","input":"call get_ticket","tools":[{"type":"function","name":"get_ticket","parameters":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}],"tool_choice":{"type":"function","name":"get_ticket"},"max_tokens":77}`
	resp, err := http.Post(baseURL+"/responses", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("responses status = %d body=%s", resp.StatusCode, data)
	}
	var got map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode responses body: %v", err)
	}
	if got["object"] != "response" || got["status"] != "completed" {
		t.Fatalf("responses envelope = %#v", got)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output len = %d, want text + function_call: %#v", len(output), output)
	}
	call := output[1].(map[string]interface{})
	if call["type"] != "function_call" || call["name"] != "get_ticket" || call["arguments"] != `{"id":"T-1"}` {
		t.Fatalf("function_call output = %#v", call)
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsReasoning(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-think","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"北京今天晴","reasoning_content":"先核对天气接口"},"finish_reason":"stop"}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output = %#v, want reasoning then message", output)
	}
	reasoning := output[0].(map[string]interface{})
	if reasoning["type"] != "reasoning" {
		t.Fatalf("first output = %#v, want reasoning", reasoning)
	}
	summary := reasoning["summary"].([]interface{})[0].(map[string]interface{})
	if summary["type"] != "summary_text" || summary["text"] != "先核对天气接口" {
		t.Fatalf("summary = %#v", summary)
	}
	message := output[1].(map[string]interface{})
	if message["type"] != "message" {
		t.Fatalf("second output = %#v, want message", message)
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsStructuredReasoning(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "thinking parts",
			raw:  `{"id":"chatcmpl-parts","choices":[{"message":{"role":"assistant","content":"正文","reasoning_content":[{"type":"thinking","thinking":"先看接口"},{"type":"summary_text","text":"再写正文"}]}}]}`,
			want: "先看接口再写正文",
		},
		{
			name: "nested summary",
			raw:  `{"id":"chatcmpl-summary","choices":[{"message":{"role":"assistant","content":"正文","reasoning":{"summary":[{"type":"summary_text","text":"嵌套摘要"}]}}}]}`,
			want: "嵌套摘要",
		},
		{
			name: "content string",
			raw:  `{"id":"chatcmpl-content","choices":[{"message":{"role":"assistant","content":"正文","thinking":{"content":"纯字符串"}}}]}`,
			want: "纯字符串",
		},
		{
			name: "nested thinking parts",
			raw:  `{"id":"chatcmpl-deep","choices":[{"message":{"role":"assistant","content":"正文","reasoning_content":{"type":"thinking","thinking":[{"type":"text","text":"深层思考"}]}}}]}`,
			want: "深层思考",
		},
		{
			name: "summary parts win over a sibling control string",
			raw:  `{"id":"chatcmpl-sibling","choices":[{"message":{"role":"assistant","content":"正文","reasoning_content":{"reasoning":"auto","summary":[{"type":"summary_text","text":"实际思考"}]}}}]}`,
			want: "实际思考",
		},
		{
			name: "thought beside effort",
			raw:  `{"id":"chatcmpl-effort","choices":[{"message":{"role":"assistant","content":"正文","reasoning":{"effort":"high","summary":"auto","thinking":"仍要保留"}}}]}`,
			want: "仍要保留",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			respBody, err := OpenAICompatChatResponseToResponses([]byte(tc.raw), "test-model")
			if err != nil {
				t.Fatalf("convert response: %v", err)
			}
			var got map[string]interface{}
			if err := json.Unmarshal(respBody, &got); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			output := got["output"].([]interface{})
			if len(output) != 2 {
				t.Fatalf("output = %#v, want reasoning then message", output)
			}
			reasoning := output[0].(map[string]interface{})
			summary := reasoning["summary"].([]interface{})[0].(map[string]interface{})
			if reasoning["type"] != "reasoning" || summary["text"] != tc.want {
				t.Fatalf("reasoning = %#v, want %q", reasoning, tc.want)
			}
			if output[1].(map[string]interface{})["type"] != "message" {
				t.Fatalf("second output = %#v, want message", output[1])
			}
		})
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsContentThinking(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-parts","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":"先看接口"}]},{"type":"text","text":"北京今天晴"}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output = %#v, want reasoning then message", output)
	}
	reasoning := output[0].(map[string]interface{})
	summary := reasoning["summary"].([]interface{})[0].(map[string]interface{})
	if reasoning["type"] != "reasoning" || summary["text"] != "先看接口" {
		t.Fatalf("reasoning = %#v", reasoning)
	}
	message := output[1].(map[string]interface{})
	parts := message["content"].([]interface{})
	text := parts[0].(map[string]interface{})["text"]
	if message["type"] != "message" || text != "北京今天晴" {
		t.Fatalf("message = %#v, want the answer without the thought", message)
	}
}

func TestOpenAICompatChatResponseToResponsesJoinsThinkingFragments(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-fragments","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":"T1"},{"type":"text","text":"T2"}]},{"type":"text","text":"OK"}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output = %#v, want reasoning then message", output)
	}
	summary := output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "T1\nT2" {
		t.Fatalf("summary = %#v, want the fragments on separate lines", summary)
	}
	text := output[1].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})["text"]
	if text != "OK" {
		t.Fatalf("answer = %#v", output[1])
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsNestedThinkingFragment(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-nested-frag","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":[{"thinking":"深层"}]},{"type":"text","text":"正文"}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	summary := output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "深层" {
		t.Fatalf("summary = %#v, want the nested fragment", summary)
	}
	fallback := []byte(`{"id":"chatcmpl-fallback","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","text":"先看接口","thinking":[{"type":"image"}]},{"type":"text","text":"正文"}]}}]}`)
	respBody, err = OpenAICompatChatResponseToResponses(fallback, "test-model")
	if err != nil {
		t.Fatalf("convert fallback: %v", err)
	}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode fallback: %v", err)
	}
	output = got["output"].([]interface{})
	summary = output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "先看接口" {
		t.Fatalf("summary = %#v, want the part text when the array has none", summary)
	}
	answer := output[1].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})["text"]
	if answer != "正文" {
		t.Fatalf("answer = %#v", output[1])
	}
}

func TestOpenAICompatChatResponseToResponsesMergesDistinctThoughts(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-merge","choices":[{"message":{"role":"assistant","reasoning_content":"先核对接口","content":[{"type":"thinking","thinking":[{"type":"text","text":"再看边界"}]},{"type":"text","text":"正文"}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	summary := output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "先核对接口\n再看边界" {
		t.Fatalf("summary = %#v, want both thoughts", summary)
	}
	text := output[1].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})["text"]
	if text != "正文" {
		t.Fatalf("answer = %#v", output[1])
	}

	repeat := []byte(`{"id":"chatcmpl-repeat","choices":[{"message":{"role":"assistant","reasoning_content":"先核对接口","content":[{"type":"thinking","text":"核对"},{"type":"text","text":"正文"}]}}]}`)
	respBody, err = OpenAICompatChatResponseToResponses(repeat, "test-model")
	if err != nil {
		t.Fatalf("convert repeat: %v", err)
	}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode repeat: %v", err)
	}
	output = got["output"].([]interface{})
	summary = output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "先核对接口" {
		t.Fatalf("summary = %#v, want the field thought once", summary)
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsAnswerBesideContentThinking(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-beside","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","text":"先看接口","thinking":[{"type":"text","text":"先看接口"}]},{"type":"text","text":"北京今天晴"},{"type":"refusal","text":"补充一句"}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output = %#v, want reasoning then message", output)
	}
	summary := output[0].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})
	if summary["text"] != "先看接口" {
		t.Fatalf("summary = %#v", summary)
	}
	message := output[1].(map[string]interface{})
	text := message["content"].([]interface{})[0].(map[string]interface{})["text"]
	if text != "北京今天晴\n补充一句" {
		t.Fatalf("answer = %#v, want both remaining parts", message)
	}
}

func TestOpenAICompatChatResponseToResponsesOmitsAnswerForThinkingOnly(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-thinkonly","choices":[{"message":{"role":"assistant","content":[{"type":"thinking","text":"只思考","thinking":[{"type":"text","text":"只思考"}]}],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.py\"}"}}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	if strings.Contains(string(respBody), `"text":"[]"`) {
		t.Fatalf("thinking-only content became an answer: %s", respBody)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 2 {
		t.Fatalf("output = %#v, want reasoning then function_call", output)
	}
	reasoning := output[0].(map[string]interface{})
	summary := reasoning["summary"].([]interface{})[0].(map[string]interface{})
	if reasoning["type"] != "reasoning" || summary["text"] != "只思考" {
		t.Fatalf("reasoning = %#v", reasoning)
	}
	call := output[1].(map[string]interface{})
	if call["type"] != "function_call" || call["name"] != "read_file" {
		t.Fatalf("function_call = %#v", call)
	}
	for _, item := range output {
		if item.(map[string]interface{})["type"] == "message" {
			t.Fatalf("thinking-only turn invented a message: %#v", output)
		}
	}
}

func TestOpenAICompatChatResponseToResponsesOmitsAnswerForEmptyContentArray(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-empty","choices":[{"message":{"role":"assistant","content":[],"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	if strings.Contains(string(respBody), `"text":"[]"`) {
		t.Fatalf("empty content array became an answer: %s", respBody)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 1 {
		t.Fatalf("output = %#v, want the function_call only", output)
	}
	call := output[0].(map[string]interface{})
	if call["type"] != "function_call" || call["name"] != "read_file" {
		t.Fatalf("function_call = %#v", call)
	}
}

func TestOpenAICompatChatResponseToResponsesWithoutThinkingDropsOnlyThinkingParts(t *testing.T) {
	thinking := map[string]any{"type": "thinking", "text": "只思考"}
	text := map[string]any{"type": "text", "text": "正文"}
	if got := openAIChatWithoutThinking([]any{thinking}); got != nil {
		t.Fatalf("[]any thinking-only = %#v, want nil", got)
	}
	if got := openAIChatWithoutThinking([]map[string]any{thinking}); got != nil {
		t.Fatalf("[]map thinking-only = %#v, want nil", got)
	}
	if got := openAIChatWithoutThinking(thinking); got != nil {
		t.Fatalf("thinking map = %#v, want nil", got)
	}
	if got := openAIChatWithoutThinking([]any{}); got != nil {
		t.Fatalf("empty []any = %#v, want nil", got)
	}
	if got := openAIChatWithoutThinking([]map[string]any{}); got != nil {
		t.Fatalf("empty []map = %#v, want nil", got)
	}
	original := []any{text, thinking}
	kept, ok := openAIChatWithoutThinking(original).([]any)
	if !ok || len(kept) != 1 || kept[0].(map[string]any)["text"] != "正文" {
		t.Fatalf("mixed = %#v, want the text part", kept)
	}
	if openAIChatWithoutThinking("正文") != "正文" || openAIChatWithoutThinking("[]") != "[]" {
		t.Fatal("a string answer must stay a string")
	}
}

func TestOpenAICompatChatResponseToResponsesKeepsNarrationInAnswer(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-narration","choices":[{"message":{"role":"assistant","content":"我来帮你查北京天气，并写成 PDF。"}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 1 || output[0].(map[string]interface{})["type"] != "message" {
		t.Fatalf("output = %#v, want the narration as the answer", output)
	}
}

func TestOpenAICompatChatResponseToResponsesSkipsReasoningControl(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-control","choices":[{"message":{"role":"assistant","content":"正文","reasoning":{"effort":"high","summary":"auto"}}}]}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 1 || output[0].(map[string]interface{})["type"] != "message" {
		t.Fatalf("output = %#v, want the answer only", output)
	}
}

func TestOpenAICompatChatResponseToResponsesConvertsLegacyFunctionCall(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-legacy","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"","function_call":{"name":"get_ticket","arguments":"{\"id\":\"T-1\"}"}},"finish_reason":"function_call"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`)
	respBody, err := OpenAICompatChatResponseToResponses(body, "test-model")
	if err != nil {
		t.Fatalf("convert response: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	output := got["output"].([]interface{})
	if len(output) != 1 {
		t.Fatalf("output = %#v, want one function_call", output)
	}
	call := output[0].(map[string]interface{})
	if call["type"] != "function_call" || call["name"] != "get_ticket" || call["arguments"] != `{"id":"T-1"}` {
		t.Fatalf("function_call output = %#v", call)
	}
	if got["created_at"] == nil {
		t.Fatalf("created_at missing from responses body: %#v", got)
	}
	usage := got["usage"].(map[string]interface{})
	if usage["input_tokens"] != float64(2) || usage["output_tokens"] != float64(3) || usage["total_tokens"] != float64(5) {
		t.Fatalf("usage = %#v, want responses token fields", usage)
	}
}

func TestOpenAICompatResponsesRequestToChatAcceptsNestedFunctionToolChoice(t *testing.T) {
	body := map[string]interface{}{
		"model": "test-model",
		"input": "call tool",
		"tools": []interface{}{map[string]interface{}{
			"type":        "function",
			"name":        "get_ticket",
			"description": "get ticket",
			"parameters":  map[string]interface{}{"type": "object"},
		}},
		"tool_choice": map[string]interface{}{
			"type":     "function",
			"function": map[string]interface{}{"name": "get_ticket"},
		},
	}
	chat, _, err := OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	toolChoice := chat["tool_choice"].(map[string]interface{})
	fn := toolChoice["function"].(map[string]interface{})
	if toolChoice["type"] != "function" || fn["name"] != "get_ticket" {
		t.Fatalf("tool_choice = %#v, want nested function get_ticket", toolChoice)
	}
}

func TestOpenAICompatResponsesRequestToChatPreservesStrictJSONSchemaContract(t *testing.T) {
	body := map[string]interface{}{
		"model": "test-model",
		"input": "classify this request",
		"text": map[string]interface{}{
			"format": map[string]interface{}{
				"type":   "json_schema",
				"name":   "intent_tree",
				"strict": true,
				"schema": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"top": map[string]interface{}{"type": "array"},
					},
				},
			},
		},
	}

	chat, _, err := OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	format, ok := chat["response_format"].(map[string]interface{})
	if !ok || format["type"] != "json_schema" {
		t.Fatalf("response_format = %#v, want json_schema", chat["response_format"])
	}
	jsonSchema, ok := format["json_schema"].(map[string]interface{})
	if !ok || jsonSchema["name"] != "intent_tree" || jsonSchema["strict"] != true {
		t.Fatalf("json_schema = %#v, want preserved strict contract", format["json_schema"])
	}
}

func TestOpenAICompatResponsesRequestToChatDropsResponsesOnlyFields(t *testing.T) {
	body := map[string]interface{}{
		"model":                "test-model",
		"input":                "hello",
		"metadata":             map[string]interface{}{"trace": "x"},
		"store":                true,
		"parallel_tool_calls":  true,
		"previous_response_id": "resp_prev",
		"temperature":          0.2,
	}
	chat, _, err := OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	for _, key := range []string{"metadata", "store", "parallel_tool_calls", "previous_response_id"} {
		if _, ok := chat[key]; ok {
			t.Fatalf("%s leaked to chat request: %#v", key, chat)
		}
	}
	if chat["temperature"] != 0.2 {
		t.Fatalf("temperature = %#v, want passthrough", chat["temperature"])
	}
}

func TestOpenAICompatResponsesRequestToChatHandlesSingleContentBlockObject(t *testing.T) {
	body := map[string]interface{}{
		"model": "test-model",
		"input": []interface{}{map[string]interface{}{
			"type": "message",
			"role": "user",
			"content": map[string]interface{}{
				"type": "input_text",
				"text": "single block",
			},
		}},
	}
	chat, _, err := OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	messages := chat["messages"].([]interface{})
	user := messages[0].(map[string]interface{})
	content := user["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("content = %#v, want one text block", content)
	}
	block := content[0].(map[string]interface{})
	if block["type"] != "text" || block["text"] != "single block" {
		t.Fatalf("content block = %#v, want text single block", block)
	}
}

func TestOpenAICompatResponsesRequestToChatHandlesSingleImageBlockObject(t *testing.T) {
	body := map[string]interface{}{
		"model": "test-model",
		"input": []interface{}{map[string]interface{}{
			"type": "message",
			"role": "user",
			"content": map[string]interface{}{
				"type":      "input_image",
				"image_url": "data:image/png;base64,xx",
				"detail":    "low",
			},
		}},
	}
	chat, _, err := OpenAICompatResponsesRequestToChat(body)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	messages := chat["messages"].([]interface{})
	user := messages[0].(map[string]interface{})
	content := user["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("content = %#v, want one image block", content)
	}
	block := content[0].(map[string]interface{})
	image := block["image_url"].(map[string]interface{})
	if block["type"] != "image_url" || image["url"] != "data:image/png;base64,xx" || image["detail"] != "low" {
		t.Fatalf("image block = %#v", block)
	}
}

func TestHandleResponses_PreservesUserContentBlocksForChatUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode upstream request: %v", err)
		}
		messages := body["messages"].([]interface{})
		user := messages[0].(map[string]interface{})
		content := user["content"].([]interface{})
		if len(content) != 2 {
			t.Fatalf("content blocks = %#v, want text + image", content)
		}
		text := content[0].(map[string]interface{})
		if text["type"] != "text" || text["text"] != "look" {
			t.Fatalf("text block = %#v", text)
		}
		image := content[1].(map[string]interface{})
		if image["type"] != "image_url" {
			t.Fatalf("image block = %#v", image)
		}
		imageURL := image["image_url"].(map[string]interface{})
		if imageURL["url"] != "data:image/png;base64,xx" || imageURL["detail"] != "low" {
			t.Fatalf("image_url = %#v", imageURL)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"test-model","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	p := NewOpenAIProxy(OpenAIProxyConfig{URL: upstream.URL, Key: "sk-test", Model: "test-model"})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	body := `{"model":"test-model","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"data:image/png;base64,xx","detail":"low"}]}]}`
	resp, err := http.Post(baseURL+"/v1/responses", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("responses status = %d body=%s", resp.StatusCode, data)
	}
}

func TestHandleChatCompletions_MethodValidation(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	// Test 405 for GET method
	resp, err := http.Get(baseURL + "/v1/chat/completions")
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 405 {
		t.Errorf("wrong method: got status %d, want 405", resp.StatusCode)
	}

	var errBody map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&errBody)
	errObj, _ := errBody["error"].(map[string]interface{})
	if errObj["message"] != "Method Not Allowed" {
		t.Errorf("wrong error message: %v", errObj["message"])
	}
	if errObj["type"] != "invalid_request_error" {
		t.Errorf("wrong error type: %v", errObj["type"])
	}
}

func TestHandleChatCompletions_InvalidJSON(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	// Test 400 for invalid JSON
	resp, err := http.Post(baseURL+"/v1/chat/completions", "application/json", strings.NewReader(`{not valid json`))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 400 {
		t.Errorf("invalid JSON: got status %d, want 400", resp.StatusCode)
	}

	var errBody map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&errBody)
	errObj, _ := errBody["error"].(map[string]interface{})
	msg, _ := errObj["message"].(string)
	if !strings.HasPrefix(msg, "invalid JSON:") {
		t.Errorf("error message should start with 'invalid JSON:', got %q", msg)
	}
	if errObj["type"] != "invalid_request_error" {
		t.Errorf("wrong error type: %v", errObj["type"])
	}
}

func TestHandleChatCompletions_RoutesToForward(t *testing.T) {
	// Test that valid request routes to forwardOpenAI and returns 502 when upstream is unreachable
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:   "http://localhost:9999",
		Model: "test-model",
	})
	port, err := p.Start()
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	defer p.Stop()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	body := `{"model": "gpt-4", "messages": [{"role": "user", "content": "hello"}]}`
	resp, err := http.Post(baseURL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()

	// forwardOpenAI returns error when upstream is unreachable, handler wraps in 502
	if resp.StatusCode != 502 {
		t.Errorf("unreachable upstream: got status %d, want 502", resp.StatusCode)
	}

	var respBody map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&respBody)
	errObj, _ := respBody["error"].(map[string]interface{})
	msg, _ := errObj["message"].(string)
	if !strings.HasPrefix(msg, "upstream provider unreachable:") {
		t.Errorf("error message should start with 'upstream provider unreachable:', got %q", msg)
	}
	if errObj["type"] != "server_error" {
		t.Errorf("wrong error type: %v", errObj["type"])
	}
}

func TestForwardOpenAI_Success(t *testing.T) {
	// Create a mock upstream server
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request method and path
		if r.Method != "POST" {
			t.Errorf("upstream got method %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("upstream got path %s, want /v1/chat/completions", r.URL.Path)
		}

		// Verify headers
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("upstream got Content-Type %q, want application/json", r.Header.Get("Content-Type"))
		}
		if r.Header.Get("Authorization") != "Bearer test-key-123" {
			t.Errorf("upstream got Authorization %q, want 'Bearer test-key-123'", r.Header.Get("Authorization"))
		}

		// Verify body: model should be replaced, stream should be false
		var body map[string]interface{}
		json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "configured-model" {
			t.Errorf("upstream got model %v, want 'configured-model'", body["model"])
		}
		if body["stream"] != false {
			t.Errorf("upstream got stream %v, want false", body["stream"])
		}
		// messages should be preserved
		msgs, _ := body["messages"].([]interface{})
		if len(msgs) != 1 {
			t.Errorf("upstream got %d messages, want 1", len(msgs))
		}

		// Return a mock response
		w.WriteHeader(200)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":     "chatcmpl-123",
			"object": "chat.completion",
			"model":  "configured-model",
			"choices": []map[string]interface{}{
				{
					"index":         0,
					"message":       map[string]interface{}{"role": "assistant", "content": "Hello!"},
					"finish_reason": "stop",
				},
			},
		})
	})

	mockServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen error: %v", err)
	}
	go mockServer.Serve(listener)
	defer mockServer.Close()

	mockPort := listener.Addr().(*net.TCPAddr).Port
	mockURL := fmt.Sprintf("http://127.0.0.1:%d", mockPort)

	// Create proxy pointing to mock upstream
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:   mockURL,
		Key:   "test-key-123",
		Model: "configured-model",
	})

	// Call forwardOpenAI directly
	body := map[string]interface{}{
		"model":    "gpt-4",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"stream":   true,
	}

	respBody, statusCode, err := p.forwardOpenAI(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardOpenAI error: %v", err)
	}
	if statusCode != 200 {
		t.Errorf("got status %d, want 200", statusCode)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(respBody, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp["id"] != "chatcmpl-123" {
		t.Errorf("got id %v, want chatcmpl-123", resp["id"])
	}
}

func TestForwardOpenAI_DropsStreamOptionsWhenForcingNonStream(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:   "https://api.example.test/v1",
		Key:   "test-key",
		Model: "configured-model",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl-test","choices":[]}`)),
			Request:    r,
		}, nil
	})}

	_, statusCode, err := p.forwardOpenAI(context.Background(), map[string]interface{}{
		"model":          "gpt-4",
		"messages":       []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"stream":         true,
		"stream_options": map[string]interface{}{"include_usage": true},
	})
	if err != nil {
		t.Fatalf("forwardOpenAI: %v", err)
	}
	if statusCode != http.StatusOK {
		t.Fatalf("statusCode = %d, want %d", statusCode, http.StatusOK)
	}
	if got["stream"] != false {
		t.Fatalf("stream = %#v, want false", got["stream"])
	}
	if _, ok := got["stream_options"]; ok {
		t.Fatalf("stream_options leaked into forced non-stream proxy request: %#v", got)
	}
}

func TestForwardOpenAI_NormalizesCodeGenAutoModelAndSanitizesTools(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:   "https://codegen.qianxin-inc.cn/api/v1",
		Key:   "test-key",
		Model: "auto",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://codegen.qianxin-inc.cn/api/v1/chat/completions" {
			t.Fatalf("upstream URL = %s", r.URL.String())
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl-test","choices":[]}`)),
			Request:    r,
		}, nil
	})}

	body := map[string]interface{}{
		"model": "gpt-4",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
		},
		"tools": []interface{}{map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":   "strict_tool",
				"strict": true,
				"parameters": map[string]interface{}{
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"values": map[string]interface{}{
							"type":     "array",
							"nullable": true,
						},
					},
				},
			},
		}},
	}

	_, statusCode, err := p.forwardOpenAI(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardOpenAI: %v", err)
	}
	if statusCode != http.StatusOK {
		t.Fatalf("statusCode = %d, want 200", statusCode)
	}
	if got["model"] != CodeGenDefaultModelID {
		t.Fatalf("model = %#v, want %q", got["model"], CodeGenDefaultModelID)
	}
	tool := got["tools"].([]interface{})[0].(map[string]interface{})
	fn := tool["function"].(map[string]interface{})
	if _, ok := fn["strict"]; ok {
		t.Fatalf("strict leaked: %#v", fn)
	}
	params := fn["parameters"].(map[string]interface{})
	if _, ok := params["additionalProperties"]; ok {
		t.Fatalf("additionalProperties=false leaked: %#v", params)
	}
	values := params["properties"].(map[string]interface{})["values"].(map[string]interface{})
	if _, ok := values["nullable"]; ok {
		t.Fatalf("nullable leaked: %#v", values)
	}
	if gotType := values["items"].(map[string]interface{})["type"]; gotType != "string" {
		t.Fatalf("array items type = %#v, want string", gotType)
	}
}

func TestForwardOpenAI_NormalizesGLMCodingPlanEndpointAndMessages(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:       "https://open.bigmodel.cn/api/paas/v4",
		Key:       "test-key",
		Model:     "glm-5.1",
		AgentType: "Kilo Code",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://open.bigmodel.cn/api/coding/paas/v4/chat/completions" {
			t.Fatalf("upstream URL = %s", r.URL.String())
		}
		if r.Header.Get("User-Agent") != "Kilo Code" {
			t.Fatalf("User-Agent = %q, want Kilo Code", r.Header.Get("User-Agent"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl-test","choices":[]}`)),
			Request:    r,
		}, nil
	})}

	_, statusCode, err := p.forwardOpenAI(context.Background(), map[string]interface{}{
		"model": "glm-5.1",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": []interface{}{
				map[string]interface{}{"type": "text", "text": "look"},
				map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,xx"}},
			}},
			map[string]interface{}{"role": "user", "content": ""},
		},
	})
	if err != nil {
		t.Fatalf("forwardOpenAI: %v", err)
	}
	if statusCode != http.StatusOK {
		t.Fatalf("statusCode = %d, want 200", statusCode)
	}
	messages := got["messages"].([]interface{})
	blocks, ok := messages[0].(map[string]interface{})["content"].([]interface{})
	if !ok || len(blocks) != 2 {
		t.Fatalf("content = %#v, want text + image_url blocks", messages[0].(map[string]interface{})["content"])
	}
	if got := blocks[0].(map[string]interface{})["text"]; got != "look" {
		t.Fatalf("first text block = %#v, want look", got)
	}
	if got := blocks[1].(map[string]interface{})["type"]; got != "image_url" {
		t.Fatalf("second block = %#v, want image_url", got)
	}
	if content := messages[1].(map[string]interface{})["content"]; content != "[No user content provided]" {
		t.Fatalf("empty content = %#v", content)
	}
}

type openAIProxyRoundTripFunc func(*http.Request) (*http.Response, error)

func (f openAIProxyRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestForwardOpenAI_UpstreamError(t *testing.T) {
	// Mock upstream that returns 429
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"message": "Rate limit exceeded",
				"type":    "rate_limit_error",
			},
		})
	})

	mockServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen error: %v", err)
	}
	go mockServer.Serve(listener)
	defer mockServer.Close()

	mockPort := listener.Addr().(*net.TCPAddr).Port
	mockURL := fmt.Sprintf("http://127.0.0.1:%d", mockPort)

	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:   mockURL,
		Key:   "test-key",
		Model: "test-model",
	})

	body := map[string]interface{}{
		"model":    "gpt-4",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	}

	respBody, statusCode, err := p.forwardOpenAI(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardOpenAI should not return error for 4xx/5xx, got: %v", err)
	}
	// Should forward 429 status code as-is (Req 3.5)
	if statusCode != 429 {
		t.Errorf("got status %d, want 429", statusCode)
	}

	var resp map[string]interface{}
	json.Unmarshal(respBody, &resp)
	errObj, _ := resp["error"].(map[string]interface{})
	if errObj["message"] != "Rate limit exceeded" {
		t.Errorf("got error message %v, want 'Rate limit exceeded'", errObj["message"])
	}
}

func TestForwardOpenAI_URLConstruction(t *testing.T) {
	// Test that trailing slash in config URL is handled correctly
	tests := []struct {
		name    string
		baseURL string
		wantURL string
	}{
		{"no trailing slash", "https://api.example.com", "https://api.example.com/v1/chat/completions"},
		{"with trailing slash", "https://api.example.com/", "https://api.example.com/v1/chat/completions"},
		{"with path", "https://api.example.com/api", "https://api.example.com/api/v1/chat/completions"},
		{"with path and trailing slash", "https://api.example.com/api/", "https://api.example.com/api/v1/chat/completions"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotURL string
			upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotURL = "http://" + r.Host + r.URL.Path
				w.WriteHeader(200)
				w.Write([]byte(`{"ok":true}`))
			})

			mockServer := &http.Server{Handler: upstream}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen error: %v", err)
			}
			go mockServer.Serve(listener)
			defer mockServer.Close()

			mockPort := listener.Addr().(*net.TCPAddr).Port
			// Override the base URL to point to our mock but keep the path structure
			mockBaseURL := fmt.Sprintf("http://127.0.0.1:%d", mockPort)

			p := NewOpenAIProxy(OpenAIProxyConfig{
				URL:   mockBaseURL + "/",
				Key:   "key",
				Model: "model",
			})

			body := map[string]interface{}{"model": "x", "messages": []interface{}{}}
			_, _, err = p.forwardOpenAI(context.Background(), body)
			if err != nil {
				t.Fatalf("forwardOpenAI error: %v", err)
			}

			expectedPath := "/v1/chat/completions"
			if !strings.HasSuffix(gotURL, expectedPath) {
				t.Errorf("got URL %q, want suffix %q", gotURL, expectedPath)
			}
		})
	}
}

func TestOpenaiToResponses(t *testing.T) {
	tests := []struct {
		name     string
		body     map[string]interface{}
		model    string
		wantKeys []string
	}{
		{
			name: "basic conversion with messages",
			body: map[string]interface{}{
				"model": "gpt-4",
				"messages": []interface{}{
					map[string]interface{}{"role": "system", "content": "You are helpful."},
					map[string]interface{}{"role": "user", "content": "Hello"},
				},
				"stream": true,
			},
			model:    "gpt-5.4",
			wantKeys: []string{"model", "input", "stream"},
		},
		{
			name:     "nil messages",
			body:     map[string]interface{}{"model": "gpt-4"},
			model:    "test-model",
			wantKeys: []string{"model", "input", "stream"},
		},
		{
			name: "empty messages array",
			body: map[string]interface{}{
				"model":    "gpt-4",
				"messages": []interface{}{},
			},
			model:    "test-model",
			wantKeys: []string{"model", "input", "stream"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := openaiToResponses(tt.body, tt.model)

			// Verify model is set from parameter
			if result["model"] != tt.model {
				t.Errorf("model = %v, want %v", result["model"], tt.model)
			}

			// Verify stream is false
			if result["stream"] != false {
				t.Errorf("stream = %v, want false", result["stream"])
			}

			// Verify input field exists
			input, ok := result["input"]
			if !ok {
				t.Fatal("input field missing")
			}

			// Verify messages are converted to Responses input items. System
			// messages move to instructions and are not counted as input items.
			if tt.body["messages"] != nil {
				msgs := tt.body["messages"].([]interface{})
				inputArr := input.([]interface{})
				wantInput := 0
				for _, raw := range msgs {
					msg := raw.(map[string]interface{})
					if msg["role"] != "system" {
						wantInput++
					}
				}
				if len(inputArr) != wantInput {
					t.Errorf("input length = %d, want %d", len(inputArr), wantInput)
				}
				if tt.name == "basic conversion with messages" {
					if result["instructions"] != "You are helpful." {
						t.Errorf("instructions = %v", result["instructions"])
					}
					first := inputArr[0].(map[string]interface{})
					if first["type"] != "message" || first["role"] != "user" {
						t.Errorf("first input = %#v", first)
					}
				}
			} else {
				inputArr := input.([]interface{})
				if len(inputArr) != 0 {
					t.Errorf("input length = %d, want 0 for nil messages", len(inputArr))
				}
			}
		})
	}
}

func TestResponsesToOpenAI(t *testing.T) {
	tests := []struct {
		name        string
		resp        map[string]interface{}
		model       string
		wantContent string
		wantID      string
		wantPrompt  float64
		wantCompl   float64
	}{
		{
			name: "single message with single output_text",
			resp: map[string]interface{}{
				"id": "resp_123",
				"output": []interface{}{
					map[string]interface{}{
						"type": "message",
						"role": "assistant",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "Hello! How can I help?",
							},
						},
					},
				},
				"usage": map[string]interface{}{
					"input_tokens":  float64(25),
					"output_tokens": float64(15),
				},
			},
			model:       "gpt-5.4",
			wantContent: "Hello! How can I help?",
			wantID:      "resp_123",
			wantPrompt:  25,
			wantCompl:   15,
		},
		{
			name: "multiple output_text blocks concatenated",
			resp: map[string]interface{}{
				"id": "resp_456",
				"output": []interface{}{
					map[string]interface{}{
						"type": "message",
						"role": "assistant",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "Part 1. ",
							},
							map[string]interface{}{
								"type": "output_text",
								"text": "Part 2.",
							},
						},
					},
				},
				"usage": map[string]interface{}{
					"input_tokens":  float64(10),
					"output_tokens": float64(20),
				},
			},
			model:       "model-x",
			wantContent: "Part 1. Part 2.",
			wantID:      "resp_456",
			wantPrompt:  10,
			wantCompl:   20,
		},
		{
			name: "multiple message items concatenated (Req 8.4)",
			resp: map[string]interface{}{
				"id": "resp_789",
				"output": []interface{}{
					map[string]interface{}{
						"type": "message",
						"role": "assistant",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "First message. ",
							},
						},
					},
					map[string]interface{}{
						"type": "message",
						"role": "assistant",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "Second message.",
							},
						},
					},
				},
				"usage": map[string]interface{}{
					"input_tokens":  float64(5),
					"output_tokens": float64(30),
				},
			},
			model:       "model-y",
			wantContent: "First message. Second message.",
			wantID:      "resp_789",
			wantPrompt:  5,
			wantCompl:   30,
		},
		{
			name: "empty output array",
			resp: map[string]interface{}{
				"id":     "resp_empty",
				"output": []interface{}{},
			},
			model:       "model-z",
			wantContent: "",
			wantID:      "resp_empty",
			wantPrompt:  0,
			wantCompl:   0,
		},
		{
			name: "nil usage",
			resp: map[string]interface{}{
				"id": "resp_no_usage",
				"output": []interface{}{
					map[string]interface{}{
						"type": "message",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "text",
							},
						},
					},
				},
			},
			model:       "model-a",
			wantContent: "text",
			wantID:      "resp_no_usage",
			wantPrompt:  0,
			wantCompl:   0,
		},
		{
			name:        "empty id defaults to chatcmpl-proxy",
			resp:        map[string]interface{}{},
			model:       "model-b",
			wantContent: "",
			wantID:      "chatcmpl-proxy",
			wantPrompt:  0,
			wantCompl:   0,
		},
		{
			name: "non-message output items are skipped",
			resp: map[string]interface{}{
				"id": "resp_mixed",
				"output": []interface{}{
					map[string]interface{}{
						"type": "function_call",
						"name": "get_weather",
					},
					map[string]interface{}{
						"type": "message",
						"content": []interface{}{
							map[string]interface{}{
								"type": "output_text",
								"text": "Only this.",
							},
						},
					},
				},
			},
			model:       "model-c",
			wantContent: "Only this.",
			wantID:      "resp_mixed",
			wantPrompt:  0,
			wantCompl:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := responsesToOpenAI(tt.resp, tt.model)

			// Verify structural fields
			if result["id"] != tt.wantID {
				t.Errorf("id = %v, want %v", result["id"], tt.wantID)
			}
			if result["object"] != "chat.completion" {
				t.Errorf("object = %v, want chat.completion", result["object"])
			}
			if result["model"] != tt.model {
				t.Errorf("model = %v, want %v", result["model"], tt.model)
			}

			// Verify choices
			choices, ok := result["choices"].([]interface{})
			if !ok || len(choices) != 1 {
				t.Fatalf("choices should have 1 item, got %v", result["choices"])
			}
			choice := choices[0].(map[string]interface{})
			if choice["index"] != 0 {
				t.Errorf("choice index = %v, want 0", choice["index"])
			}
			if choice["finish_reason"] != "stop" {
				t.Errorf("finish_reason = %v, want stop", choice["finish_reason"])
			}
			msg := choice["message"].(map[string]interface{})
			if msg["role"] != "assistant" {
				t.Errorf("message role = %v, want assistant", msg["role"])
			}
			if msg["content"] != tt.wantContent {
				t.Errorf("message content = %q, want %q", msg["content"], tt.wantContent)
			}

			// Verify usage
			usage := result["usage"].(map[string]interface{})
			if usage["prompt_tokens"] != tt.wantPrompt {
				t.Errorf("prompt_tokens = %v, want %v", usage["prompt_tokens"], tt.wantPrompt)
			}
			if usage["completion_tokens"] != tt.wantCompl {
				t.Errorf("completion_tokens = %v, want %v", usage["completion_tokens"], tt.wantCompl)
			}
			expectedTotal := tt.wantPrompt + tt.wantCompl
			if usage["total_tokens"] != expectedTotal {
				t.Errorf("total_tokens = %v, want %v", usage["total_tokens"], expectedTotal)
			}
		})
	}
}

func TestResponsesToOpenAIConvertsTypedSDKOutput(t *testing.T) {
	type responseContentBlock struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	}
	type responseOutputItem struct {
		Type      string                 `json:"type"`
		ID        string                 `json:"id,omitempty"`
		CallID    string                 `json:"call_id,omitempty"`
		Name      string                 `json:"name,omitempty"`
		Arguments string                 `json:"arguments,omitempty"`
		Content   []responseContentBlock `json:"content,omitempty"`
	}

	result := responsesToOpenAI(map[string]interface{}{
		"id": "resp_typed",
		"output": []responseOutputItem{
			{
				Type: "message",
				Content: []responseContentBlock{
					{Type: "output_text", Text: "typed text"},
				},
			},
			{
				Type:      "function_call",
				CallID:    "call_typed",
				Name:      "run_command",
				Arguments: `{"cmd":"pwd"}`,
			},
		},
	}, "gpt-compat")

	choices := result["choices"].([]interface{})
	choice := choices[0].(map[string]interface{})
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason = %v, want tool_calls", choice["finish_reason"])
	}
	message := choice["message"].(map[string]interface{})
	if message["content"] != "typed text" {
		t.Fatalf("content = %q, want typed text", message["content"])
	}
	calls := message["tool_calls"].([]interface{})
	call := calls[0].(map[string]interface{})
	if call["id"] != "call_typed" {
		t.Fatalf("tool call id = %v", call["id"])
	}
	fn := call["function"].(map[string]interface{})
	if fn["name"] != "run_command" || fn["arguments"] != `{"cmd":"pwd"}` {
		t.Fatalf("function = %#v", fn)
	}
}

func TestResponsesToOpenAIConvertsTypedSDKUsage(t *testing.T) {
	type responseUsage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	}

	result := responsesToOpenAI(map[string]interface{}{
		"id": "resp_typed_usage",
		"output": []interface{}{map[string]interface{}{
			"type": "message",
			"content": []interface{}{map[string]interface{}{
				"type": "output_text",
				"text": "ok",
			}},
		}},
		"usage": responseUsage{InputTokens: 11, OutputTokens: 7},
	}, "gpt-compat")

	usage := result["usage"].(map[string]interface{})
	if usage["prompt_tokens"] != float64(11) || usage["completion_tokens"] != float64(7) || usage["total_tokens"] != float64(18) {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestAnthropicToOpenAIConvertsTypedSDKContent(t *testing.T) {
	type anthropicContentBlock struct {
		Type  string         `json:"type"`
		Text  string         `json:"text,omitempty"`
		ID    string         `json:"id,omitempty"`
		Name  string         `json:"name,omitempty"`
		Input map[string]any `json:"input,omitempty"`
	}

	result := anthropicToOpenAI(map[string]interface{}{
		"id":          "msg_typed",
		"stop_reason": "tool_use",
		"content": []anthropicContentBlock{
			{Type: "text", Text: "need tool"},
			{Type: "tool_use", ID: "toolu_typed", Name: "run_command", Input: map[string]any{"cmd": "pwd"}},
		},
	}, "claude-compat")

	choices := result["choices"].([]interface{})
	choice := choices[0].(map[string]interface{})
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason = %v, want tool_calls", choice["finish_reason"])
	}
	message := choice["message"].(map[string]interface{})
	if message["content"] != "need tool" {
		t.Fatalf("content = %q, want need tool", message["content"])
	}
	calls := message["tool_calls"].([]interface{})
	call := calls[0].(map[string]interface{})
	if call["id"] != "toolu_typed" {
		t.Fatalf("tool call id = %v", call["id"])
	}
	fn := call["function"].(map[string]interface{})
	if fn["name"] != "run_command" || fn["arguments"] != `{"cmd":"pwd"}` {
		t.Fatalf("function = %#v", fn)
	}
}

func TestAnthropicToOpenAIConvertsTypedSDKUsage(t *testing.T) {
	type anthropicUsage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	}

	result := anthropicToOpenAI(map[string]interface{}{
		"id":          "msg_usage",
		"stop_reason": "end_turn",
		"content": []interface{}{map[string]interface{}{
			"type": "text",
			"text": "ok",
		}},
		"usage": anthropicUsage{InputTokens: 13, OutputTokens: 5},
	}, "claude-compat")

	usage := result["usage"].(map[string]interface{})
	if usage["prompt_tokens"] != float64(13) || usage["completion_tokens"] != float64(5) || usage["total_tokens"] != float64(18) {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestOpenAIToAnthropicNormalizesMissingToolCallLinkage(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
			map[string]interface{}{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []interface{}{map[string]interface{}{
					"function": map[string]interface{}{
						"name":      "run_command",
						"arguments": map[string]interface{}{"cmd": "pwd"},
					},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "", "content": map[string]interface{}{"ok": true}},
		},
	}, "claude-compat")

	messages := req["messages"].([]interface{})
	if len(messages) != 3 {
		t.Fatalf("messages len = %d, want 3: %#v", len(messages), messages)
	}
	assistant := messages[1].(map[string]interface{})
	assistantBlocks := assistant["content"].([]interface{})
	toolUse := assistantBlocks[0].(map[string]interface{})
	callID, _ := toolUse["id"].(string)
	if !strings.HasPrefix(callID, "call_") {
		t.Fatalf("tool_use id = %#v, want generated call_ id", toolUse["id"])
	}
	if toolUse["name"] != "run_command" {
		t.Fatalf("tool_use name = %#v", toolUse["name"])
	}
	input := toolUse["input"].(map[string]interface{})
	if input["cmd"] != "pwd" {
		t.Fatalf("tool_use input = %#v", input)
	}

	toolResultMsg := messages[2].(map[string]interface{})
	toolResultBlocks := toolResultMsg["content"].([]interface{})
	toolResult := toolResultBlocks[0].(map[string]interface{})
	if toolResult["tool_use_id"] != callID {
		t.Fatalf("tool_result tool_use_id = %#v, want %q", toolResult["tool_use_id"], callID)
	}
	if _, hasID := toolResult["id"]; hasID {
		t.Fatalf("tool_result must not carry non-schema id field: %#v", toolResult)
	}
	if toolResult["content"] != `{"ok":true}` {
		t.Fatalf("tool_result content = %#v", toolResult["content"])
	}
}

func TestOpenAIToAnthropicConvertsImageBlocks(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{"type": "text", "text": "look"},
					map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,aGVsbG8="}},
					map[string]interface{}{"type": "image_url", "image_url": "data:image/jpeg;base64,d29ybGQ="},
					map[string]interface{}{"type": "input_audio", "input_audio": map[string]interface{}{"data": "AA==", "format": "wav"}},
				},
			},
		},
	}, "claude-compat")

	messages := req["messages"].([]interface{})
	if len(messages) != 1 {
		t.Fatalf("messages len = %d, want 1", len(messages))
	}
	blocks, ok := messages[0].(map[string]interface{})["content"].([]interface{})
	if !ok || len(blocks) != 3 {
		t.Fatalf("content blocks = %#v, want text plus two images", messages[0])
	}
	textBlock := blocks[0].(map[string]interface{})
	if textBlock["type"] != "text" || textBlock["text"] != "look" {
		t.Fatalf("text block = %#v", textBlock)
	}
	for i, want := range []struct{ mime, data string }{{"image/png", "aGVsbG8="}, {"image/jpeg", "d29ybGQ="}} {
		image := blocks[i+1].(map[string]interface{})
		if image["type"] != "image" {
			t.Fatalf("image block %d = %#v, want Anthropic image block", i, image)
		}
		if _, leaked := image["image_url"]; leaked {
			t.Fatalf("image block %d leaked OpenAI image_url: %#v", i, image)
		}
		source := image["source"].(map[string]interface{})
		if source["type"] != "base64" || source["media_type"] != want.mime || source["data"] != want.data {
			t.Fatalf("image source %d = %#v", i, source)
		}
	}
}

func TestOpenAIToAnthropicUsesToolBudgetWhenMaxTokensMissing(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"tools": []interface{}{map[string]interface{}{
			"type":        "function",
			"name":        "run_command",
			"description": "run command",
			"parameters":  map[string]interface{}{"type": "object"},
		}},
	}, "claude-compat")

	if req["max_tokens"] != 8192 {
		t.Fatalf("max_tokens = %#v, want 8192 for tool request", req["max_tokens"])
	}
	tools := req["tools"].([]map[string]interface{})
	if len(tools) != 1 || tools[0]["name"] != "run_command" || tools[0]["description"] != "run command" {
		t.Fatalf("anthropic tools = %#v, want flat OpenAI tool converted", req["tools"])
	}
	if schema := tools[0]["input_schema"].(map[string]interface{}); schema["type"] != "object" {
		t.Fatalf("anthropic input_schema = %#v", schema)
	}

	req = openaiToAnthropic(map[string]interface{}{
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"tools":      []interface{}{map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": "run_command"}}},
		"max_tokens": float64(123),
	}, "claude-compat")
	if req["max_tokens"] != float64(123) {
		t.Fatalf("max_tokens override = %#v, want 123", req["max_tokens"])
	}

	req = openaiToAnthropic(map[string]interface{}{
		"messages":              []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"tools":                 []interface{}{map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": "run_command"}}},
		"max_completion_tokens": float64(128),
	}, "claude-compat")
	if req["max_tokens"] != float64(128) {
		t.Fatalf("max_completion_tokens fallback = %#v, want 128", req["max_tokens"])
	}

	req = openaiToAnthropic(map[string]interface{}{
		"messages":              []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"max_tokens":            float64(100),
		"max_completion_tokens": float64(50),
	}, "claude-compat")
	if req["max_tokens"] != float64(100) {
		t.Fatalf("anthropic kept the other field: %#v", req["max_tokens"])
	}
}

func TestOpenAIToAnthropicNormalizesToolInputAndSchema(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "assistant",
				"tool_calls": []interface{}{map[string]interface{}{
					"id":   "call_1",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "run_command",
						"arguments": `[1,2]`,
					},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": "ok"},
		},
		"tools": []interface{}{map[string]interface{}{
			"type":     "function",
			"function": map[string]interface{}{"name": "no_args"},
		}},
	}, "claude-compat")

	messages := req["messages"].([]interface{})
	blocks := messages[0].(map[string]interface{})["content"].([]interface{})
	toolUse := blocks[0].(map[string]interface{})
	input, ok := toolUse["input"].(map[string]interface{})
	if !ok || len(input) != 0 {
		t.Fatalf("tool_use input = %#v, want empty object", toolUse["input"])
	}
	tools := req["tools"].([]map[string]interface{})
	if len(tools) != 1 {
		t.Fatalf("tools = %#v, want one tool", tools)
	}
	schema, ok := tools[0]["input_schema"].(map[string]interface{})
	if !ok || schema["type"] != "object" {
		t.Fatalf("default input_schema = %#v, want object schema", tools[0]["input_schema"])
	}
}

func TestOpenAIToAnthropicPassesDeepSeekThinkingBack(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"model": "deepseek-v4-flash",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "read the file"},
			map[string]interface{}{
				"role":              "assistant",
				"content":           "",
				"reasoning_content": "Check the migration notes first.",
				"thought_signature": "sig-1",
				"tool_calls": []interface{}{map[string]interface{}{
					"id":   "call_1",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "read_file",
						"arguments": `{"path":"README.md"}`,
					},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": "34 tables"},
			map[string]interface{}{"role": "assistant", "content": "Noted.", "reasoning_content": ""},
		},
		"tools": []interface{}{map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":       "read_file",
				"parameters": map[string]interface{}{"type": "object"},
			},
		}},
	}, "deepseek/deepseek-v4-flash")

	messages := req["messages"].([]interface{})
	if len(messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(messages))
	}
	first := messages[1].(map[string]interface{})["content"].([]interface{})
	thinking := first[0].(map[string]interface{})
	if thinking["type"] != "thinking" || thinking["thinking"] != "Check the migration notes first." || thinking["signature"] != "sig-1" {
		t.Fatalf("first thinking block = %#v", thinking)
	}
	if _, ok := thinking["thinking"].(string); !ok {
		t.Fatal("thinking field missing")
	}
	toolUse := first[len(first)-1].(map[string]interface{})
	if toolUse["type"] != "tool_use" || toolUse["name"] != "read_file" {
		t.Fatalf("tool_use = %#v", toolUse)
	}
	second := messages[3].(map[string]interface{})["content"].([]interface{})
	empty := second[0].(map[string]interface{})
	if empty["type"] != "thinking" || empty["thinking"] != "" {
		t.Fatalf("empty thinking replay = %#v", empty)
	}
	if _, ok := messages[1].(map[string]interface{})["reasoning_content"]; ok {
		t.Fatal("anthropic message kept reasoning_content")
	}
}

func TestOpenAIToAnthropicDoesNotInventThinkingForClaude(t *testing.T) {
	req := openaiToAnthropic(map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role":              "assistant",
				"content":           "done",
				"reasoning_content": "hidden",
			},
		},
	}, "claude-sonnet-4-20250514")
	blocks := req["messages"].([]interface{})[0].(map[string]interface{})["content"].([]interface{})
	if len(blocks) != 1 || blocks[0].(map[string]interface{})["type"] != "text" {
		t.Fatalf("claude blocks = %#v, want text only", blocks)
	}
}

func TestAnthropicToOpenAIKeepsThinkingForReplay(t *testing.T) {
	result := anthropicToOpenAI(map[string]interface{}{
		"id":          "msg_think",
		"stop_reason": "tool_use",
		"content": []interface{}{
			map[string]interface{}{"type": "thinking", "thinking": "Look at the table count.", "signature": "sig-1"},
			map[string]interface{}{"type": "tool_use", "id": "call_1", "name": "read_file", "input": map[string]interface{}{"path": "README.md"}},
		},
	}, "deepseek-v4-flash")
	message := result["choices"].([]interface{})[0].(map[string]interface{})["message"].(map[string]interface{})
	if message["reasoning_content"] != "Look at the table count." {
		t.Fatalf("reasoning_content = %#v", message["reasoning_content"])
	}
	if message["thought_signature"] != "sig-1" {
		t.Fatalf("thought_signature = %#v", message["thought_signature"])
	}
	if message["content"] != "" {
		t.Fatalf("content = %#v, want thinking kept out of the reply", message["content"])
	}
}

func TestOpenAIToAnthropicKeepsJSONThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget any
		max    any
		want   int
	}{
		{name: "legal float budget stays", budget: float64(2000), max: float64(8000), want: 2000},
		{name: "oversized float budget clamps below max", budget: float64(9000), max: float64(8000), want: 7999},
		{name: "small budget still clamps when it meets max", budget: float64(800), max: float64(256), want: 255},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := openaiToAnthropic(map[string]interface{}{
				"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
				"max_tokens": tt.max,
				"thinking":   map[string]interface{}{"type": "enabled", "budget_tokens": tt.budget},
			}, "claude-compat")
			if req["max_tokens"] != tt.max {
				t.Fatalf("max_tokens = %#v", req["max_tokens"])
			}
			got, _ := req["thinking"].(map[string]interface{})
			if got["type"] != "enabled" || got["budget_tokens"] != tt.want {
				t.Fatalf("thinking = %#v, want budget %d", got, tt.want)
			}
		})
	}
}

func TestResponsesToOpenAIPreservesPromptCacheUsage(t *testing.T) {
	result := responsesToOpenAI(map[string]interface{}{
		"id": "resp_cache",
		"output": []interface{}{map[string]interface{}{
			"type": "message",
			"content": []interface{}{map[string]interface{}{
				"type": "output_text",
				"text": "cached reply",
			}},
		}},
		"usage": map[string]interface{}{
			"input_tokens":  float64(500),
			"output_tokens": float64(25),
			"input_tokens_details": map[string]interface{}{
				"cached_tokens":               float64(384),
				"cache_creation_input_tokens": float64(64),
			},
		},
	}, "model-cache")

	usage := result["usage"].(map[string]interface{})
	if usage["prompt_tokens"] != float64(500) || usage["completion_tokens"] != float64(25) || usage["total_tokens"] != float64(525) {
		t.Fatalf("usage tokens = %#v", usage)
	}
	if usage["cache_read_input_tokens"] != float64(384) || usage["cache_write_input_tokens"] != float64(64) {
		t.Fatalf("cache usage = %#v", usage)
	}
	details, ok := usage["prompt_tokens_details"].(map[string]interface{})
	if !ok {
		t.Fatalf("prompt_tokens_details missing: %#v", usage)
	}
	if details["cached_tokens"] != int64(384) || details["cache_creation_input_tokens"] != int64(64) {
		t.Fatalf("prompt_tokens_details = %#v", details)
	}

	stat := parseOpenAIUsageJSON(mustMarshalForTest(t, result))
	if stat.CachedInputTokens != 384 || stat.CacheWriteTokens != 64 || stat.CachedRequests != 1 {
		t.Fatalf("parsed stat = %+v", stat)
	}
}

func TestParseOpenAIUsageRejectsInvalidCacheCounts(t *testing.T) {
	stat := parseOpenAIUsageJSON(mustMarshalForTest(t, map[string]interface{}{
		"usage": map[string]interface{}{
			"prompt_tokens":           float64(10),
			"completion_tokens":       float64(2),
			"cache_read_input_tokens": "not-a-number",
			"cache_write_tokens":      float64(-1),
		},
	}))
	if stat.CachedInputTokens != 0 || stat.CacheWriteTokens != 0 || stat.CacheUsageSource != "unavailable" {
		t.Fatalf("invalid cache usage = %+v, want zero and unavailable source", stat)
	}
}

func mustMarshalForTest(t *testing.T, value interface{}) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}
func TestForwardResponses_Success(t *testing.T) {
	// Create a mock upstream Responses API server
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request method and path
		if r.Method != "POST" {
			t.Errorf("upstream got method %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/responses" {
			t.Errorf("upstream got path %s, want /v1/responses", r.URL.Path)
		}

		// Verify headers
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("upstream got Content-Type %q, want application/json", r.Header.Get("Content-Type"))
		}
		if r.Header.Get("Authorization") != "Bearer resp-key-456" {
			t.Errorf("upstream got Authorization %q, want 'Bearer resp-key-456'", r.Header.Get("Authorization"))
		}

		// Verify body
		var body map[string]interface{}
		json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "resp-model" {
			t.Errorf("upstream got model %v, want 'resp-model'", body["model"])
		}
		if body["stream"] != false {
			t.Errorf("upstream got stream %v, want false", body["stream"])
		}
		// input should contain the messages
		input, _ := body["input"].([]interface{})
		if len(input) != 1 {
			t.Errorf("upstream got %d input items, want 1", len(input))
		}

		// Return a mock Responses API response
		w.WriteHeader(200)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "resp_abc",
			"output": []interface{}{
				map[string]interface{}{
					"type": "message",
					"role": "assistant",
					"content": []interface{}{
						map[string]interface{}{
							"type": "output_text",
							"text": "Hello from Responses API!",
						},
					},
				},
			},
			"usage": map[string]interface{}{
				"input_tokens":  float64(10),
				"output_tokens": float64(8),
			},
		})
	})

	mockServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen error: %v", err)
	}
	go mockServer.Serve(listener)
	defer mockServer.Close()

	mockPort := listener.Addr().(*net.TCPAddr).Port
	mockURL := fmt.Sprintf("http://127.0.0.1:%d", mockPort)

	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     mockURL,
		Key:     "resp-key-456",
		Model:   "resp-model",
		WireAPI: "responses",
	})

	body := map[string]interface{}{
		"model":    "gpt-4",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		"stream":   true,
	}

	respBody, statusCode, err := p.forwardResponses(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardResponses error: %v", err)
	}
	if statusCode != 200 {
		t.Errorf("got status %d, want 200", statusCode)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(respBody, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	// Verify converted OpenAI response
	if resp["id"] != "resp_abc" {
		t.Errorf("id = %v, want resp_abc", resp["id"])
	}
	if resp["object"] != "chat.completion" {
		t.Errorf("object = %v, want chat.completion", resp["object"])
	}
	if resp["model"] != "resp-model" {
		t.Errorf("model = %v, want resp-model", resp["model"])
	}

	choices := resp["choices"].([]interface{})
	choice := choices[0].(map[string]interface{})
	msg := choice["message"].(map[string]interface{})
	if msg["content"] != "Hello from Responses API!" {
		t.Errorf("content = %v, want 'Hello from Responses API!'", msg["content"])
	}

	usage := resp["usage"].(map[string]interface{})
	if usage["prompt_tokens"] != float64(10) {
		t.Errorf("prompt_tokens = %v, want 10", usage["prompt_tokens"])
	}
	if usage["completion_tokens"] != float64(8) {
		t.Errorf("completion_tokens = %v, want 8", usage["completion_tokens"])
	}
	if usage["total_tokens"] != float64(18) {
		t.Errorf("total_tokens = %v, want 18", usage["total_tokens"])
	}
}

func TestForwardResponses_NormalizesCodeGenAutoModelAndSanitizesTools(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     "https://codegen.qianxin-inc.cn/api/v1",
		Key:     "test-key",
		Model:   "auto",
		WireAPI: "responses",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://codegen.qianxin-inc.cn/api/v1/responses" {
			t.Fatalf("upstream URL = %s", r.URL.String())
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp-test","output":[]}`)),
			Request:    r,
		}, nil
	})}

	body := map[string]interface{}{
		"model": "gpt-4",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
		},
		"tools": []interface{}{map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":   "strict_tool",
				"strict": true,
				"parameters": map[string]interface{}{
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"values": map[string]interface{}{"type": "array"},
					},
				},
			},
		}},
	}

	_, statusCode, err := p.forwardResponses(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardResponses: %v", err)
	}
	if statusCode != http.StatusOK {
		t.Fatalf("statusCode = %d, want 200", statusCode)
	}
	if got["model"] != CodeGenDefaultModelID {
		t.Fatalf("model = %#v, want %q", got["model"], CodeGenDefaultModelID)
	}
	tool := got["tools"].([]interface{})[0].(map[string]interface{})
	if _, ok := tool["strict"]; ok {
		t.Fatalf("strict leaked: %#v", tool)
	}
	params := tool["parameters"].(map[string]interface{})
	if _, ok := params["additionalProperties"]; ok {
		t.Fatalf("additionalProperties=false leaked: %#v", params)
	}
	values := params["properties"].(map[string]interface{})["values"].(map[string]interface{})
	if gotType := values["items"].(map[string]interface{})["type"]; gotType != "string" {
		t.Fatalf("array items type = %#v, want string", gotType)
	}
}

func TestForwardResponses_SanitizesOpenAISDKFieldsAndKeepsToolOutput(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     "https://api.example.com/v1",
		Key:     "test-key",
		Model:   "gpt-test",
		WireAPI: "responses",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp-test","output":[]}`)),
			Request:    r,
		}, nil
	})}

	body := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi", "timestamp": "drop-me"},
			map[string]interface{}{"role": "tool", "tool_call_id": "call_1", "content": map[string]interface{}{"ok": true}, "extra": "drop-me"},
		},
		"stream_options": map[string]interface{}{"include_usage": true},
		"response_format": map[string]interface{}{
			"type": "json_schema",
			"json_schema": map[string]interface{}{
				"name":   "answer",
				"schema": map[string]interface{}{"type": "object"},
				"extra":  "drop-me",
			},
		},
	}

	_, statusCode, err := p.forwardResponses(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardResponses: %v", err)
	}
	if statusCode != http.StatusOK {
		t.Fatalf("statusCode = %d, want 200", statusCode)
	}
	input := got["input"].([]interface{})
	first := input[0].(map[string]interface{})
	content := first["content"].([]interface{})[0].(map[string]interface{})
	if gotText := content["text"]; gotText != "hi" {
		t.Fatalf("user text = %#v, want hi", gotText)
	}
	output := input[1].(map[string]interface{})
	if gotOutput := output["output"]; gotOutput != `{"ok":true}` {
		t.Fatalf("tool output = %#v, want JSON string", gotOutput)
	}
	text := got["text"].(map[string]interface{})
	format := text["format"].(map[string]interface{})
	if gotType := format["type"]; gotType != "json_schema" {
		t.Fatalf("responses text format type = %#v, want json_schema", gotType)
	}
	if _, ok := format["extra"]; ok {
		t.Fatalf("response_format extra leaked to responses request: %#v", got)
	}
	if _, ok := got["stream_options"]; ok {
		t.Fatalf("stream_options leaked to responses request: %#v", got)
	}
}

func TestForwardResponses_UpstreamError(t *testing.T) {
	// Mock upstream that returns 500
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte(`{"error": "internal server error"}`))
	})

	mockServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen error: %v", err)
	}
	go mockServer.Serve(listener)
	defer mockServer.Close()

	mockPort := listener.Addr().(*net.TCPAddr).Port
	mockURL := fmt.Sprintf("http://127.0.0.1:%d", mockPort)

	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     mockURL,
		Key:     "key",
		Model:   "model",
		WireAPI: "responses",
	})

	body := map[string]interface{}{
		"model":    "gpt-4",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	}

	respBody, statusCode, err := p.forwardResponses(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardResponses should not return error for upstream 5xx, got: %v", err)
	}
	if statusCode != 500 {
		t.Errorf("got status %d, want 500", statusCode)
	}

	var resp map[string]interface{}
	json.Unmarshal(respBody, &resp)
	errObj, _ := resp["error"].(map[string]interface{})
	msg, _ := errObj["message"].(string)
	if !strings.HasPrefix(msg, "upstream error (HTTP 500):") {
		t.Errorf("error message should start with 'upstream error (HTTP 500):', got %q", msg)
	}
	if errObj["type"] != "server_error" {
		t.Errorf("error type = %v, want server_error", errObj["type"])
	}
}

func TestForwardResponses_Unreachable(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     "http://127.0.0.1:1", // port 1 should be unreachable
		Key:     "key",
		Model:   "model",
		WireAPI: "responses",
	})

	body := map[string]interface{}{
		"model":    "gpt-4",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	}

	_, _, err := p.forwardResponses(context.Background(), body)
	if err == nil {
		t.Fatal("forwardResponses should return error when upstream is unreachable")
	}
}

func TestForwardResponses_URLConstruction(t *testing.T) {
	var gotPath string
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(200)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id":     "resp_url",
			"output": []interface{}{},
		})
	})

	mockServer := &http.Server{Handler: upstream}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen error: %v", err)
	}
	go mockServer.Serve(listener)
	defer mockServer.Close()

	mockPort := listener.Addr().(*net.TCPAddr).Port

	// Test with trailing slash
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL:     fmt.Sprintf("http://127.0.0.1:%d/", mockPort),
		Key:     "key",
		Model:   "model",
		WireAPI: "responses",
	})

	body := map[string]interface{}{"model": "x", "messages": []interface{}{}}
	_, _, err = p.forwardResponses(context.Background(), body)
	if err != nil {
		t.Fatalf("forwardResponses error: %v", err)
	}

	if gotPath != "/v1/responses" {
		t.Errorf("got path %q, want /v1/responses", gotPath)
	}
}

func TestForwardOpenAIResponsesRawRequestHonorsThinkingMode(t *testing.T) {
	var got map[string]interface{}
	client := &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp-test","output":[]}`)),
			Request:    r,
		}, nil
	})}

	_, status, err := ForwardOpenAIResponsesRawRequest(context.Background(), MaclawLLMConfig{
		URL: "https://api.deepseek.com/v1", Key: "test-key", Model: "deepseek-reasoner", ThinkingMode: "disabled",
	}, map[string]interface{}{
		"model":    "ignored",
		"input":    "hello",
		"thinking": map[string]interface{}{"type": "enabled"},
	}, client)
	if err != nil || status != http.StatusOK {
		t.Fatalf("ForwardOpenAIResponsesRawRequest() status=%d err=%v", status, err)
	}
	thinking, _ := got["thinking"].(map[string]interface{})
	if thinking["type"] != "disabled" {
		t.Fatalf("thinking = %#v, want disabled", got["thinking"])
	}
}

func TestOpenAIProxyConfigRetainsReasoningControls(t *testing.T) {
	p := NewOpenAIProxy(OpenAIProxyConfig{ThinkingMode: "enabled", ReasoningEffort: "high"})
	cfg := p.maclawLLMConfig()
	if cfg.ThinkingMode != "enabled" || cfg.ReasoningEffort != "high" {
		t.Fatalf("proxy config lost reasoning controls: %+v", cfg)
	}
}

func TestOpenAIProxyForwardResponsesHonorsThinkingMode(t *testing.T) {
	var got map[string]interface{}
	p := NewOpenAIProxy(OpenAIProxyConfig{
		URL: "https://api.deepseek.com/v1", Key: "test-key", Model: "deepseek-reasoner", WireAPI: "responses", ThinkingMode: "disabled",
	})
	p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp-test","output":[]}`)),
			Request:    r,
		}, nil
	})}

	_, status, err := p.forwardResponses(context.Background(), map[string]interface{}{
		"model":    "ignored",
		"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}},
		"thinking": map[string]interface{}{"type": "enabled"},
	})
	if err != nil || status != http.StatusOK {
		t.Fatalf("forwardResponses() status=%d err=%v", status, err)
	}
	thinking, _ := got["thinking"].(map[string]interface{})
	if thinking["type"] != "disabled" {
		t.Fatalf("thinking = %#v, want disabled", got["thinking"])
	}
}

func TestOpenAIProxyForwardAnthropicHonorsThinkingMode(t *testing.T) {
	tests := []struct {
		name string
		mode string
		want map[string]interface{}
	}{
		{
			name: "disabled removes caller thinking block",
			mode: "disabled",
			want: nil,
		},
		{
			name: "enabled replaces caller thinking block",
			mode: "enabled",
			// The converted request defaults to max_tokens=4096, and the
			// reasoning budget is deliberately kept strictly below that limit.
			want: map[string]interface{}{"type": "enabled", "budget_tokens": float64(4095)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got map[string]interface{}
			p := NewOpenAIProxy(OpenAIProxyConfig{
				URL: "https://api.anthropic.com", Key: "test-key", Model: "claude-test", Protocol: "anthropic", ThinkingMode: tt.mode,
			})
			p.client = &http.Client{Transport: openAIProxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg-test","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`)),
					Request:    r,
				}, nil
			})}

			_, status, err := p.forwardAnthropic(context.Background(), map[string]interface{}{
				"messages": []interface{}{map[string]interface{}{"role": "user", "content": "hello"}},
				"thinking": map[string]interface{}{"type": "enabled", "budget_tokens": 9999},
			})
			if err != nil || status != http.StatusOK {
				t.Fatalf("forwardAnthropic() status=%d err=%v", status, err)
			}
			thinking, _ := got["thinking"].(map[string]interface{})
			if !reflect.DeepEqual(thinking, tt.want) {
				t.Fatalf("thinking = %#v, want %#v", thinking, tt.want)
			}
		})
	}
}
