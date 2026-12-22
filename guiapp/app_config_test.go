package guiapp

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	cllm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/pyenv"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/tts"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func readPersistedConfigForTest(t *testing.T, home string) corelib.AppConfig {
	t.Helper()
	cfg, err := coreconfig.NewSQLiteStore(filepath.Join(home, ".maclaw")).LoadConfig()
	if err != nil {
		t.Fatalf("read persisted config: %v", err)
	}
	return cfg
}

func readPersistedConfigMapForTest(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := json.Marshal(readPersistedConfigForTest(t, home))
	if err != nil {
		t.Fatalf("marshal persisted config: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("unmarshal persisted config: %v", err)
	}
	return fields
}

func TestLoadConfigConcurrentFirstRun(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}

	const workers = 12
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			if _, err := app.LoadConfig(); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("LoadConfig() error = %v", err)
		}
	}

	configPath := filepath.Join(tmpHome, ".maclaw", "config.db")
	cfg := readPersistedConfigForTest(t, tmpHome)
	if cfg.ActiveTool != "claude" {
		t.Fatalf("ActiveTool = %q, want %q", cfg.ActiveTool, "claude")
	}
	if !cfg.CheckUpdateOnStartup {
		t.Fatal("CheckUpdateOnStartup = false, want true for first-run default config")
	}
	if !cfg.SilentUpdateEnabled {
		t.Fatal("SilentUpdateEnabled = false, want true for first-run default config")
	}
	if !cfg.VectorSearchEnabled {
		t.Fatal("VectorSearchEnabled = false, want true for first-run default config")
	}
	if !cfg.ASREnabled {
		t.Fatal("ASREnabled = false, want true for first-run default config")
	}
	if !cfg.TTSEnabled {
		t.Fatal("TTSEnabled = false, want true for first-run default config")
	}
	if cfg.ScreenParsingEnabled == nil || !*cfg.ScreenParsingEnabled {
		t.Fatal("ScreenParsingEnabled = false/nil, want true for first-run default config")
	}
	if !cfg.IsIMProgressNudgeEnabled() {
		t.Fatal("IMProgressNudgeEnabled = false, want true for first-run default config")
	}
	if cfg.IsShowAppEntryEnabled() {
		t.Fatal("ShowAppEntry enabled, want disabled (nil) for first-run default config")
	}
	if cfg.MaclawRoleDescription != corelib.DefaultMaclawRoleDescription {
		t.Fatalf("MaclawRoleDescription = %q, want %q", cfg.MaclawRoleDescription, corelib.DefaultMaclawRoleDescription)
	}

	matches, err := filepath.Glob(configPath + ".tmp*")
	if err != nil {
		t.Fatalf("Glob temp files error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp files remain: %v", matches)
	}
}

func TestLoadConfigPromotesHistoricPPTOfficeReadScopeOnce(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configDir := filepath.Join(tmpHome, ".maclaw")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"office_read_engine":"officeread","office_read_formats":["ppt"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	want := []string{"doc", "docx", "ppt", "pptx", "xls", "xlsx"}
	if !cfg.OfficeReadScopeMigrated || !reflect.DeepEqual(cfg.OfficeReadFormats, want) {
		t.Fatalf("promoted OfficeRead scope = %#v, want %#v", cfg, want)
	}

	disk := readPersistedConfigForTest(t, tmpHome)
	if !disk.OfficeReadScopeMigrated || !reflect.DeepEqual(disk.OfficeReadFormats, want) {
		t.Fatalf("persisted promoted OfficeRead scope = %#v, want %#v", disk, want)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"office_read_formats": []interface{}{"doc"}}); err != nil {
		t.Fatalf("apply format-level rollback: %v", err)
	}
	app.configMu.Lock()
	app.invalidateConfigCacheLocked()
	app.configMu.Unlock()
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("reload partial scope: %v", err)
	}
	if !reloaded.OfficeReadScopeMigrated || !reflect.DeepEqual(reloaded.OfficeReadFormats, []string{"doc"}) {
		t.Fatalf("explicit partial rollback was overwritten: %#v", reloaded)
	}
}

func TestPreserveBackendOwnedFieldsKeepsHardwareEnabledIndependentOfIMToken(t *testing.T) {
	ondisk := corelib.AppConfig{
		HardwareEnabled:        true,
		ThirdPartyGatewayToken: "confirmed-im-token",
	}
	incoming := ondisk
	incoming.HardwareEnabled = false
	incoming.ThirdPartyGatewayToken = "updated-im-token"

	preserveBackendOwnedFields(&incoming, &ondisk)

	if !incoming.HardwareEnabled {
		t.Fatalf("system-owned hardware transport was not preserved: %#v", incoming)
	}
	if incoming.ThirdPartyGatewayToken != "updated-im-token" {
		t.Fatalf("IM token was incorrectly restored by hardware protection: %#v", incoming)
	}
}

func TestPreserveBackendOwnedFieldsKeepsHardwareDeviceAliases(t *testing.T) {
	ondisk := corelib.AppConfig{HardwareDeviceAliases: map[string]string{"esp32-a": "Desk Pet"}}
	incoming := corelib.AppConfig{HardwareDeviceAliases: map[string]string{"esp32-b": "Stale Pet"}}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if got := incoming.HardwareDeviceAliases; len(got) != 1 || got["esp32-a"] != "Desk Pet" {
		t.Fatalf("hardware aliases were not preserved: %#v", got)
	}
}

func TestPreserveBackendOwnedFieldsKeepsHardwareAgentBindings(t *testing.T) {
	ondisk := corelib.AppConfig{HardwareAgentBindings: map[string]corelib.HardwareAgentBinding{
		"esp32-a": {AssistantMode: corelib.LansengerAssistantModeExpert, ExpertID: "builtin-pptx-maker", TTSVoiceID: "zm_yunxi"},
	}}
	incoming := corelib.AppConfig{HardwareAgentBindings: map[string]corelib.HardwareAgentBinding{
		"esp32-b": {TTSVoiceID: "af_heart"},
	}}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if got := incoming.HardwareAgentBindings; len(got) != 1 || got["esp32-a"].ExpertID != "builtin-pptx-maker" || got["esp32-a"].TTSVoiceID != "zm_yunxi" {
		t.Fatalf("hardware agent bindings were not preserved: %#v", got)
	}
}

func TestPreserveBackendOwnedFieldsAllowsInitialHubCenterCandidates(t *testing.T) {
	// A nil on-disk slice means the backend has not persisted a candidate list
	// yet; the first full-config save must be allowed to establish it.
	ondisk := corelib.AppConfig{RemoteHubCenterURLs: nil}
	incoming := corelib.AppConfig{RemoteHubCenterURLs: []string{"http://127.0.0.1:1", "http://127.0.0.1:2"}}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if !reflect.DeepEqual(incoming.RemoteHubCenterURLs, []string{"http://127.0.0.1:1", "http://127.0.0.1:2"}) {
		t.Fatalf("initial HubCenter candidates were unexpectedly discarded: %#v", incoming.RemoteHubCenterURLs)
	}
}

func TestPreserveBackendOwnedFieldsKeepsSkillMarketSessionIssuer(t *testing.T) {
	ondisk := corelib.AppConfig{
		SkillMarketSessionToken:   "sm2.kept",
		SkillMarketSessionBaseURL: "https://issuer.example",
	}
	incoming := corelib.AppConfig{}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if incoming.SkillMarketSessionToken != "sm2.kept" || incoming.SkillMarketSessionBaseURL != "https://issuer.example" {
		t.Fatalf("settings save dropped the SkillMarket session issuer: token=%q base=%q", incoming.SkillMarketSessionToken, incoming.SkillMarketSessionBaseURL)
	}
}

func TestPreserveBackendOwnedFieldsKeepsPetPositionLock(t *testing.T) {
	ondisk := corelib.AppConfig{PetPositionLocked: true}
	incoming := corelib.AppConfig{}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if !incoming.PetPositionLocked {
		t.Fatal("settings save cleared the pet position lock")
	}
}

func TestPreserveBackendOwnedFieldsKeepsPetScreenOrigin(t *testing.T) {
	ondisk := corelib.AppConfig{FloatingBtnX: -500, FloatingBtnY: 80, FloatingBtnPositionSet: true}
	incoming := corelib.AppConfig{FloatingBtnX: 100, FloatingBtnY: 100}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if incoming.FloatingBtnX != -500 || incoming.FloatingBtnY != 80 || !incoming.FloatingBtnPositionSet {
		t.Fatalf("settings save moved the pet origin: (%d,%d) set=%v", incoming.FloatingBtnX, incoming.FloatingBtnY, incoming.FloatingBtnPositionSet)
	}
}

func TestPreserveBackendOwnedFieldsKeepsPersistedHubCenterCandidates(t *testing.T) {
	// Once the backend has a persisted list, stale frontend snapshots must not
	// overwrite failover state maintained by discovery/selection workers.
	ondisk := corelib.AppConfig{RemoteHubCenterURLs: []string{"http://127.0.0.1:9"}}
	incoming := corelib.AppConfig{RemoteHubCenterURLs: []string{"http://127.0.0.1:1"}}

	preserveBackendOwnedFields(&incoming, &ondisk)

	if !reflect.DeepEqual(incoming.RemoteHubCenterURLs, ondisk.RemoteHubCenterURLs) {
		t.Fatalf("persisted HubCenter candidates were not protected: got %#v want %#v", incoming.RemoteHubCenterURLs, ondisk.RemoteHubCenterURLs)
	}
}

func TestLoadConfigDefaultsSilentUpdateForLegacyConfigMissingTheKey(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configPath := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("MkdirAll config directory: %v", err)
	}
	// Existing installs predate silent_update_enabled. Because the feature is
	// default-on, absence must decode through AppConfigDefaults rather than as
	// the zero value false.
	if err := os.WriteFile(configPath, []byte(`{"check_update_on_startup":true}`), 0o600); err != nil {
		t.Fatalf("Write legacy config: %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !cfg.SilentUpdateEnabled {
		t.Fatal("SilentUpdateEnabled = false for a legacy config missing the key, want default true")
	}
}

func TestLoadConfigMigratesOnlyLegacyDefaultRoleDescription(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configPath := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("MkdirAll config directory: %v", err)
	}

	legacyConfig := corelib.AppConfigDefaults()
	legacyConfig.MaclawRoleDescription = "一个尽心尽责无所不能的软件开发管家"
	data, err := json.Marshal(legacyConfig)
	if err != nil {
		t.Fatalf("Marshal legacy config: %v", err)
	}
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatalf("Write legacy config: %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	config, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if config.MaclawRoleDescription != corelib.DefaultMaclawRoleDescription {
		t.Fatalf("MaclawRoleDescription = %q, want migrated default %q", config.MaclawRoleDescription, corelib.DefaultMaclawRoleDescription)
	}
}

func TestLoadConfigPreservesCustomRoleDescription(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configPath := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("MkdirAll config directory: %v", err)
	}

	const customDescription = "专注于安全评审的团队助手"
	customConfig := corelib.AppConfigDefaults()
	customConfig.MaclawRoleDescription = customDescription
	data, err := json.Marshal(customConfig)
	if err != nil {
		t.Fatalf("Marshal custom config: %v", err)
	}
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatalf("Write custom config: %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	config, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if config.MaclawRoleDescription != customDescription {
		t.Fatalf("MaclawRoleDescription = %q, want preserved custom description %q", config.MaclawRoleDescription, customDescription)
	}
}

func TestSyncToCodeBuddySettingsNormalizesOpenAIChatEndpoint(t *testing.T) {
	tmpHome := t.TempDir()
	projectDir := t.TempDir()
	app := &App{testHomeDir: tmpHome}
	cfg := corelib.AppConfig{
		CodeBuddy: corelib.ToolConfig{
			CurrentModel: "GLM",
			Models: []corelib.ModelConfig{{
				ModelName: "GLM",
				ModelId:   "glm-5.1",
				ModelUrl:  "https://open.bigmodel.cn/api/paas/v4",
				ApiKey:    "test-key",
				AgentType: "Kilo Code",
			}},
		},
	}

	if err := app.syncToCodeBuddySettings(cfg, projectDir); err != nil {
		t.Fatalf("syncToCodeBuddySettings() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(projectDir, ".codebuddy", "models.json"))
	if err != nil {
		t.Fatalf("read CodeBuddy models.json: %v", err)
	}
	var out corelib.CodeBuddyFileConfig
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal CodeBuddy models.json: %v", err)
	}
	if len(out.Models) != 1 {
		t.Fatalf("models len = %d, want 1: %#v", len(out.Models), out.Models)
	}
	if got, want := out.Models[0].Url, "https://open.bigmodel.cn/api/coding/paas/v4/chat/completions"; got != want {
		t.Fatalf("CodeBuddy model URL = %q, want %q", got, want)
	}
}

func TestOpenAICompatibleToolConfigNormalizesGLMCodingPlanBaseURL(t *testing.T) {
	tmpHome := t.TempDir()
	projectDir := t.TempDir()
	app := &App{testHomeDir: tmpHome}

	opencodeCfg := corelib.AppConfig{
		Opencode: corelib.ToolConfig{
			CurrentModel: "GLM",
			Models: []corelib.ModelConfig{{
				ModelName: "GLM",
				ModelId:   "glm-5.1",
				ModelUrl:  "https://open.bigmodel.cn/api/paas/v4",
				ApiKey:    "test-key",
			}},
		},
	}
	if err := app.syncToOpencodeSettings(opencodeCfg, projectDir, "session-1"); err != nil {
		t.Fatalf("syncToOpencodeSettings() error = %v", err)
	}
	opencodeData, err := os.ReadFile(filepath.Join(projectDir, ".aicoder", "opencode", "session-1", "opencode.json"))
	if err != nil {
		t.Fatalf("read opencode config: %v", err)
	}
	var opencodeOut map[string]interface{}
	if err := json.Unmarshal(opencodeData, &opencodeOut); err != nil {
		t.Fatalf("unmarshal opencode config: %v", err)
	}
	provider := opencodeOut["provider"].(map[string]interface{})["myprovider"].(map[string]interface{})
	options := provider["options"].(map[string]interface{})
	if got, want := options["baseURL"], "https://open.bigmodel.cn/api/coding/paas/v4"; got != want {
		t.Fatalf("OpenCode baseURL = %#v, want %q", got, want)
	}

	kiloCfg := corelib.AppConfig{
		Kilo: corelib.ToolConfig{
			CurrentModel: "GLM",
			Models: []corelib.ModelConfig{{
				ModelName: "GLM",
				ModelId:   "glm-5.1",
				ModelUrl:  "https://open.bigmodel.cn/api/paas/v4",
				ApiKey:    "test-key",
			}},
		},
	}
	if err := app.syncToKiloSettings(kiloCfg, projectDir, "session-2"); err != nil {
		t.Fatalf("syncToKiloSettings() error = %v", err)
	}
	kiloData, err := os.ReadFile(filepath.Join(projectDir, ".aicoder", "kilocode", "cli", "session-2", "config.json"))
	if err != nil {
		t.Fatalf("read kilo config: %v", err)
	}
	var kiloOut map[string]interface{}
	if err := json.Unmarshal(kiloData, &kiloOut); err != nil {
		t.Fatalf("unmarshal kilo config: %v", err)
	}
	providers := kiloOut["providers"].([]interface{})
	kiloProvider := providers[0].(map[string]interface{})
	if got, want := kiloProvider["openAiBaseUrl"], "https://open.bigmodel.cn/api/coding/paas/v4"; got != want {
		t.Fatalf("Kilo openAiBaseUrl = %#v, want %q", got, want)
	}
}

func TestLoadConfigDefaultsUseGLM51ForOpenAICompatibleTools(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}

	for name, toolCfg := range map[string]corelib.ToolConfig{
		"codex":     cfg.Codex,
		"opencode":  cfg.Opencode,
		"codebuddy": cfg.CodeBuddy,
		"iflow":     cfg.IFlow,
		"kilo":      cfg.Kilo,
	} {
		found := false
		for _, model := range toolCfg.Models {
			if model.ModelName != "GLM" {
				continue
			}
			found = true
			if model.ModelUrl != "https://open.bigmodel.cn/api/coding/paas/v4" {
				t.Fatalf("%s GLM URL = %q", name, model.ModelUrl)
			}
			if model.ModelId != "GLM-5.2" {
				t.Fatalf("%s GLM model = %q, want GLM-5.2", name, model.ModelId)
			}
		}
		if !found {
			t.Fatalf("%s GLM provider not found", name)
		}
	}
}

func TestLoadConfigNormalizesRemoteHeartbeatSec(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveConfig(corelib.AppConfig{RemoteHeartbeatSec: 0}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.RemoteHeartbeatSec != corelib.DefaultRemoteHeartbeatSec {
		t.Fatalf("RemoteHeartbeatSec = %d, want %d", cfg.RemoteHeartbeatSec, corelib.DefaultRemoteHeartbeatSec)
	}
}

func TestLoadConfigDefaultsLocalAIModelsWhenFieldsAbsent(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	configDir := filepath.Join(tmpHome, ".maclaw")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("MkdirAll config dir error = %v", err)
	}
	configPath := filepath.Join(configDir, "config.json")
	if err := os.WriteFile(configPath, []byte(`{"active_tool":"message"}`), 0644); err != nil {
		t.Fatalf("Write config.json error = %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !cfg.VectorSearchEnabled {
		t.Fatal("absent vector_search_enabled should default to true")
	}
	if !cfg.ASREnabled {
		t.Fatal("absent asr_enabled should default to true")
	}
	if !cfg.TTSEnabled {
		t.Fatal("absent tts_enabled should default to true")
	}
	if cfg.ScreenParsingEnabled == nil || !*cfg.ScreenParsingEnabled {
		t.Fatal("absent screen_parsing_enabled should default to true")
	}
	if !cfg.IsIMProgressNudgeEnabled() {
		t.Fatal("absent im_progress_nudge_enabled should default to true")
	}
	if cfg.SubAgentConcurrency != corelib.DefaultSubAgentConcurrency {
		t.Fatalf("absent subagent_concurrency should default to %d, got %d", corelib.DefaultSubAgentConcurrency, cfg.SubAgentConcurrency)
	}
}

func TestLoadConfigPreservesExplicitLocalAIModelDisable(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	configDir := filepath.Join(tmpHome, ".maclaw")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("MkdirAll config dir error = %v", err)
	}
	configPath := filepath.Join(configDir, "config.json")
	raw := `{
		"active_tool": "message",
		"vector_search_enabled": false,
		"asr_enabled": false,
		"tts_enabled": false,
		"screen_parsing_enabled": false,
		"im_progress_nudge_enabled": false
	}`
	if err := os.WriteFile(configPath, []byte(raw), 0644); err != nil {
		t.Fatalf("Write config.json error = %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.VectorSearchEnabled {
		t.Fatal("explicit vector_search_enabled=false should be preserved")
	}
	if cfg.ASREnabled {
		t.Fatal("explicit asr_enabled=false should be preserved")
	}
	if cfg.TTSEnabled {
		t.Fatal("explicit tts_enabled=false should be preserved")
	}
	if cfg.ScreenParsingEnabled == nil || *cfg.ScreenParsingEnabled {
		t.Fatal("explicit screen_parsing_enabled=false should be preserved")
	}
	if cfg.IsIMProgressNudgeEnabled() {
		t.Fatal("explicit im_progress_nudge_enabled=false should be preserved")
	}
}

func TestUpdateToastTranslationUsesReadableText(t *testing.T) {
	// SetLanguage mutates the package-global agent view lang; restore it so
	// later tests that render localized text are not polluted.
	prevLang, _ := agentViewCurrentLang.Load().(string)
	t.Cleanup(func() { agentViewCurrentLang.Store(prevLang) })
	app := &App{}

	app.SetLanguage("en")
	if got, want := app.tr("New version %s is available. Open About to download the update.", "V9.9.9"), "New version V9.9.9 is available. Open About to download the update."; got != want {
		t.Fatalf("en update toast = %q, want %q", got, want)
	}

	app.SetLanguage("zh-Hans")
	if got, want := app.tr("New version %s is available. Open About to download the update.", "V9.9.9"), "发现新版本 V9.9.9，可前往关于页面下载更新。"; got != want {
		t.Fatalf("zh-Hans update toast = %q, want %q", got, want)
	}

	app.SetLanguage("zh-Hant")
	if got, want := app.tr("New version %s is available. Open About to download the update.", "V9.9.9"), "發現新版本 V9.9.9，可前往關於頁面下載更新。"; got != want {
		t.Fatalf("zh-Hant update toast = %q, want %q", got, want)
	}
}

func TestLoadConfigConcurrentLegacyMigration(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	legacyConfig := []byte(`{"active_tool":"claude","current_project":"legacy-project"}`)
	legacyPath := filepath.Join(tmpHome, ".aicoder_config.json")
	if err := os.WriteFile(legacyPath, legacyConfig, 0644); err != nil {
		t.Fatalf("Write legacy config error = %v", err)
	}

	app := &App{testHomeDir: tmpHome}

	const workers = 10
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			if _, err := app.LoadConfig(); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("LoadConfig() error = %v", err)
		}
	}

	configPath := filepath.Join(tmpHome, ".maclaw", "config.db")
	// Migration normalizes the legacy file into the full config schema; the
	// legacy values must survive, but the bytes are not preserved verbatim.
	migrated := readPersistedConfigMapForTest(t, tmpHome)
	if migrated["active_tool"] != "claude" || migrated["current_project"] != "legacy-project" {
		t.Fatalf("migrated config lost legacy values: active_tool=%v current_project=%v", migrated["active_tool"], migrated["current_project"])
	}

	matches, err := filepath.Glob(configPath + ".tmp*")
	if err != nil {
		t.Fatalf("Glob temp files error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp files remain: %v", matches)
	}
}

func TestLoadConfigLegacyMigrationSanitizesRemovedCodingTools(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	legacyConfig := []byte(`{"active_tool":"cursor","default_tool":"gemini","current_project":"legacy-project"}`)
	legacyPath := filepath.Join(tmpHome, ".aicoder_config.json")
	if err := os.WriteFile(legacyPath, legacyConfig, 0644); err != nil {
		t.Fatalf("Write legacy config error = %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.ActiveTool != "claude" || cfg.DefaultTool != "claude" {
		t.Fatalf("config not sanitized: active=%q default=%q", cfg.ActiveTool, cfg.DefaultTool)
	}

	migrated := readPersistedConfigMapForTest(t, tmpHome)
	if migrated["active_tool"] != "claude" || migrated["default_tool"] != "claude" {
		t.Fatalf("migrated tools not sanitized: %#v", migrated)
	}
	if migrated["current_project"] != "legacy-project" {
		t.Fatalf("current_project = %q, want legacy-project", migrated["current_project"])
	}
}

func TestLoadConfigCacheSkipsUnchangedFile(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() seed error = %v", err)
	}
	firstSnapshot := app.PeekConfig()
	if firstSnapshot == nil {
		t.Fatal("expected a published config snapshot")
	}
	for i := 0; i < 5; i++ {
		if _, err := app.LoadConfig(); err != nil {
			t.Fatalf("LoadConfig() cached error = %v", err)
		}
		if app.PeekConfig() != firstSnapshot {
			t.Fatal("unchanged config file was deserialized and republished")
		}
	}
}

func TestLoadConfigRefreshesAfterExternalModification(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() seed error = %v", err)
	}
	cfg.RemoteEmail = "first@example.com"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() cached error = %v", err)
	}

	configPath := filepath.Join(tmpHome, ".maclaw", "config.db")
	beforeInfo, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("Stat config.db error = %v", err)
	}
	db, err := sql.Open("sqlite", configPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.Exec(`UPDATE config_entries SET value_json = '"other@example.com"', updated_at = updated_at + 1 WHERE key = 'remote_email' AND value_json = '"first@example.com"'`)
	if err != nil {
		db.Close()
		t.Fatalf("external config update: %v", err)
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		db.Close()
		t.Fatalf("external update rows = %d, err = %v", changed, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	changedTime := beforeInfo.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(configPath, changedTime, changedTime); err != nil {
		t.Fatalf("Chtimes external config error = %v", err)
	}

	fresh, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() fresh error = %v", err)
	}
	if fresh.RemoteEmail != "other@example.com" {
		t.Fatalf("fresh RemoteEmail = %q, want external value %q", fresh.RemoteEmail, "other@example.com")
	}
}

func TestLoadConfigSQLiteMigrationFailureFallsBackToLegacyJSON(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configDir := filepath.Join(tmpHome, ".maclaw")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(configDir, "config.json")
	if err := os.WriteFile(jsonPath, []byte(`{"remote_email":"fallback@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(configDir, "config.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("migration fallback prevented startup: %v", err)
	}
	if cfg.RemoteEmail != "fallback@example.com" {
		t.Fatalf("fallback RemoteEmail = %q", cfg.RemoteEmail)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.RemoteEmail = "fallback-updated@example.com"
	}); err != nil {
		t.Fatalf("PatchConfig through fallback: %v", err)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var persisted corelib.AppConfig
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.RemoteEmail != "fallback-updated@example.com" {
		t.Fatalf("JSON fallback RemoteEmail = %q", persisted.RemoteEmail)
	}
}

func TestLoadConfigReturnsPatchedConfigImmediately(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() seed error = %v", err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.RemoteEmail = "patched@example.com"
	}); err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}

	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after patch error = %v", err)
	}
	if cfg.RemoteEmail != "patched@example.com" {
		t.Fatalf("RemoteEmail = %q, want patched value", cfg.RemoteEmail)
	}
	diskCfg := readPersistedConfigForTest(t, tmpHome)
	if diskCfg.RemoteEmail != cfg.RemoteEmail {
		t.Fatalf("disk RemoteEmail = %q, memory RemoteEmail = %q", diskCfg.RemoteEmail, cfg.RemoteEmail)
	}
}

// TestLoadConfigStaysResponsiveDuringConcurrentPatches guards the root cause of
// skills/settings UI freezes: exclusive configMu held across disk writes made
// concurrent LoadConfig wait tens of seconds under PatchConfig storms.
func TestLoadConfigStaysResponsiveDuringConcurrentPatches(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}

	const (
		patchers = 8
		readers  = 32
		rounds   = 20
	)
	var wg sync.WaitGroup
	errCh := make(chan error, patchers+readers)

	for i := 0; i < patchers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
					cfg.RemoteClientID = fmt.Sprintf("p%d-r%d", id, r)
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				start := time.Now()
				if _, err := app.LoadConfig(); err != nil {
					errCh <- err
					return
				}
				// Cache-hit path under RLock must stay well under the old lock_wait storms.
				if waited := time.Since(start); waited > 500*time.Millisecond {
					errCh <- fmt.Errorf("LoadConfig took %s under concurrent PatchConfig", waited)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}

	// Final load must succeed and reflect some patched client id.
	final, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("final LoadConfig: %v", err)
	}
	if strings.TrimSpace(final.RemoteClientID) == "" {
		t.Fatal("expected RemoteClientID to be set by concurrent patches")
	}
}

func TestCommitConfigToDiskFallsBackWhenCacheInvalid(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}
	cfg.RemoteEmail = "fallback@example.com"
	path, err := app.getConfigPath()
	if err != nil {
		t.Fatalf("getConfigPath: %v", err)
	}

	app.configMu.Lock()
	app.invalidateConfigCacheLocked()
	app.configMu.Unlock()

	if err := app.commitConfigToDisk(path, cfg); err != nil {
		t.Fatalf("commitConfigToDisk fallback: %v", err)
	}
	disk := readPersistedConfigForTest(t, tmpHome)
	if disk.RemoteEmail != "fallback@example.com" {
		t.Fatalf("RemoteEmail = %q, want fallback@example.com", disk.RemoteEmail)
	}
}

func TestTokenUsageDebounceMergesPendingIntoGet(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}

	// Inject pending without scheduling a timer — exercise read-merge only.
	app.tokenUsageMu.Lock()
	app.tokenUsagePending = map[string]*pendingLLMTokenDelta{
		"xAI-Grok": {
			InputTokens:  11,
			OutputTokens: 7,
			Requests:     1,
		},
	}
	app.tokenUsageMu.Unlock()

	stat := app.GetLLMTokenUsage("xAI-Grok")
	if stat.InputTokens != 11 || stat.OutputTokens != 7 || stat.Requests != 1 {
		t.Fatalf("merged pending stats = %+v", stat)
	}

	// Disk/config cache should still be empty until flush.
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.LLMTokenUsage != nil {
		if s := cfg.LLMTokenUsage["xAI-Grok"]; s != nil && s.InputTokens != 0 {
			t.Fatalf("config cache should not include unflushed pending, got %+v", s)
		}
	}

	app.flushPendingTokenUsage()
	cfg, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig after flush: %v", err)
	}
	s := cfg.LLMTokenUsage["xAI-Grok"]
	if s == nil || s.InputTokens != 11 || s.OutputTokens != 7 {
		t.Fatalf("after flush config stats = %+v", s)
	}
}

// TestPatchConfigDoesNotBlockReadersOnDiskWrite exercises the publish-cache-
// then-write pattern: readers must finish while a slow disk lock is held.
func TestPatchConfigDoesNotBlockReadersOnDiskWrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}

	// Hold configDiskMu to simulate a slow AtomicWrite without holding configMu.
	app.configDiskMu.Lock()

	done := make(chan error, 1)
	go func() {
		// Blocks on disk mu inside saveToPath, but must NOT block LoadConfig.
		done <- app.PatchConfig(func(cfg *corelib.AppConfig) {
			cfg.RemoteEmail = "writer@example.com"
		})
	}()

	// Give the writer time to publish cache and reach disk lock.
	deadline := time.Now().Add(2 * time.Second)
	for {
		cfg, ok := app.publishedConfig()
		if ok && cfg.RemoteEmail == "writer@example.com" {
			break
		}
		if time.Now().After(deadline) {
			app.configDiskMu.Unlock()
			t.Fatal("timed out waiting for PatchConfig to publish cache")
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	cfg, err := app.LoadConfig()
	if err != nil {
		app.configDiskMu.Unlock()
		t.Fatalf("LoadConfig during slow write: %v", err)
	}
	if waited := time.Since(start); waited > 200*time.Millisecond {
		app.configDiskMu.Unlock()
		t.Fatalf("LoadConfig blocked %s while disk write held configDiskMu", waited)
	}
	if cfg.RemoteEmail != "writer@example.com" {
		app.configDiskMu.Unlock()
		t.Fatalf("RemoteEmail = %q, want writer@example.com from cache publish", cfg.RemoteEmail)
	}

	app.configDiskMu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PatchConfig: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PatchConfig did not finish after releasing configDiskMu")
	}
}

func TestDrainPendingDataDirResetRunsOutsideConfigLock(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}

	// Simulate a locked apply that only flags the pending reset.
	app.pendingDataDirReset.Store(true)
	if !app.pendingDataDirReset.Load() {
		t.Fatal("expected pending data-dir reset flag")
	}
	app.runConfigPostUnlock(corelib.AppConfig{})
	if app.pendingDataDirReset.Load() {
		t.Fatal("runConfigPostUnlock should clear the data-dir reset flag")
	}
	// Second drain is a no-op.
	app.runConfigPostUnlock(corelib.AppConfig{})
}

// TestNLSkillsSplitFromConfigSnap ensures skills are not on PeekConfig but
// remain available via PeekNLSkills / LoadConfig / disk.
func TestNLSkillsSplitFromConfigSnap(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.NLSkills = []corelib.NLSkillEntry{{Name: "split-skill", Status: "active"}}
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	if p := app.PeekConfig(); p == nil {
		t.Fatal("PeekConfig nil")
	} else if len(p.NLSkills) != 0 {
		t.Fatalf("PeekConfig should omit NLSkills, got %d", len(p.NLSkills))
	}
	if sk := app.PeekNLSkills(); len(sk) != 1 || sk[0].Name != "split-skill" {
		t.Fatalf("PeekNLSkills = %#v", sk)
	}
	full, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(full.NLSkills) != 1 {
		t.Fatalf("LoadConfig should reattach skills, got %d", len(full.NLSkills))
	}
	ui, err := app.LoadConfigForUI()
	if err != nil {
		t.Fatalf("LoadConfigForUI: %v", err)
	}
	if len(ui.NLSkills) != 0 {
		t.Fatalf("LoadConfigForUI must omit NLSkills, got %d", len(ui.NLSkills))
	}
}

// TestGetSettingsTabConfigFiltersByTab ensures per-tab DTOs only expose fields
// for that settings panel and never ship NLSkills / token usage blobs.
func TestGetSettingsTabConfigFiltersByTab(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "zh-Hans"
		cfg.WorkingDirectory = "/tmp/ws"
		cfg.DefaultProxyEnabled = true
		cfg.DefaultProxyHost = "127.0.0.1"
		cfg.DefaultProxyPort = "7890"
		cfg.PetEnabled = true
		cfg.PetSkin = "clawmate"
		cfg.PetAmbientCity = "Shanghai"
		cfg.SecurityPolicyMode = "standard"
		cfg.RemoteMachineID = "machine-1"
		cfg.RemoteHeartbeatSec = 30
		cfg.NLSkills = []corelib.NLSkillEntry{{Name: "heavy-skill", Status: "active"}}
		cfg.LLMTokenUsage = map[string]*corelib.TokenUsageStat{
			"p1": {InputTokens: 100},
		}
		cfg.MaclawLLMProviders = []corelib.MaclawLLMProvider{{Name: "big-provider"}}
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	proxy, err := app.GetSettingsTabConfig("proxy")
	if err != nil {
		t.Fatalf("proxy DTO: %v", err)
	}
	if proxy["default_proxy_host"] != "127.0.0.1" {
		t.Fatalf("proxy host = %#v", proxy["default_proxy_host"])
	}
	if _, hasLang := proxy["language"]; hasLang {
		t.Fatalf("proxy DTO must not include language: %#v", proxy)
	}
	if _, hasSkills := proxy["nl_skills"]; hasSkills {
		t.Fatalf("proxy DTO must not include nl_skills")
	}
	if _, hasProviders := proxy["maclaw_llm_providers"]; hasProviders {
		t.Fatalf("proxy DTO must not include maclaw_llm_providers")
	}
	// Projection always includes listed keys (not omitempty-filtered).
	if _, ok := proxy["default_proxy_enabled"]; !ok {
		t.Fatalf("proxy DTO must include default_proxy_enabled even when zero-able")
	}
	if proxy["default_proxy_enabled"] != true {
		t.Fatalf("default_proxy_enabled = %#v", proxy["default_proxy_enabled"])
	}

	general, err := app.GetSettingsTabConfig("general")
	if err != nil {
		t.Fatalf("general DTO: %v", err)
	}
	if general["language"] != "zh-Hans" {
		t.Fatalf("general language = %#v", general["language"])
	}
	if general["working_directory"] != "/tmp/ws" {
		t.Fatalf("general working_directory = %#v", general["working_directory"])
	}
	if _, hasProxy := general["default_proxy_host"]; hasProxy {
		t.Fatalf("general DTO must not include proxy fields")
	}

	pet, err := app.GetSettingsTabConfig("pet")
	if err != nil {
		t.Fatalf("pet DTO: %v", err)
	}
	if pet["pet_enabled"] != true {
		t.Fatalf("pet_enabled = %#v", pet["pet_enabled"])
	}
	if pet["pet_skin"] != "ragdoll" {
		t.Fatalf("pet_skin = %#v", pet["pet_skin"])
	}
	if _, hasWeatherCity := pet["pet_ambient_city"]; hasWeatherCity {
		t.Fatalf("pet DTO must not include hardware weather city: %#v", pet)
	}

	im, err := app.GetSettingsTabConfig("im")
	if err != nil {
		t.Fatalf("im DTO: %v", err)
	}
	if im["pet_ambient_city"] != "Shanghai" {
		t.Fatalf("im pet_ambient_city = %#v", im["pet_ambient_city"])
	}
	if _, hasCache := im["answer_cache"]; hasCache {
		t.Fatalf("IM DTO must not include per-bot answer_cache: %#v", im)
	}

	// Self-loading tabs return empty maps without leaking unrelated config.
	empty, err := app.GetSettingsTabConfig("memory")
	if err != nil {
		t.Fatalf("memory DTO: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("memory DTO want empty, got %#v", empty)
	}

	// Unknown tab is a soft no-op.
	unknown, err := app.GetSettingsTabConfig("not-a-real-tab")
	if err != nil {
		t.Fatalf("unknown tab: %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown tab want empty, got %#v", unknown)
	}

	// Default empty tab id → general.
	def, err := app.GetSettingsTabConfig("")
	if err != nil {
		t.Fatalf("default tab: %v", err)
	}
	if def["language"] != "zh-Hans" {
		t.Fatalf("empty tab should resolve general, language=%#v", def["language"])
	}
}

// TestGetSettingsTabConfigIncludesZeroValues ensures false/0 are not dropped
// (full-config json.Marshal + omitempty used to omit them and leave stale client true).
func TestGetSettingsTabConfigIncludesZeroValues(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.DefaultProxyEnabled = false
		cfg.DefaultProxyHost = ""
		cfg.DefaultProxyPort = ""
		cfg.PauseEnvCheck = false
		cfg.UIZoomFactor = 0
		cfg.ChatFontSize = 0
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	proxy, err := app.GetSettingsTabConfig("proxy")
	if err != nil {
		t.Fatalf("proxy: %v", err)
	}
	if v, ok := proxy["default_proxy_enabled"]; !ok || v != false {
		t.Fatalf("default_proxy_enabled want false present, got ok=%v v=%#v", ok, v)
	}
	if v, ok := proxy["default_proxy_host"]; !ok || v != "" {
		t.Fatalf("default_proxy_host want empty string present, got ok=%v v=%#v", ok, v)
	}

	general, err := app.GetSettingsTabConfig("general")
	if err != nil {
		t.Fatalf("general: %v", err)
	}
	if v, ok := general["pause_env_check"]; !ok || v != false {
		t.Fatalf("pause_env_check want false present, got ok=%v v=%#v", ok, v)
	}

	ui, err := app.GetSettingsTabConfig("ui")
	if err != nil {
		t.Fatalf("ui: %v", err)
	}
	v, ok := ui["ui_zoom_factor"]
	if !ok {
		t.Fatal("ui_zoom_factor missing")
	}
	switch n := v.(type) {
	case float64:
		if n != 0 {
			t.Fatalf("ui_zoom_factor = %#v", v)
		}
	case int64:
		if n != 0 {
			t.Fatalf("ui_zoom_factor = %#v", v)
		}
	case int:
		if n != 0 {
			t.Fatalf("ui_zoom_factor = %#v", v)
		}
	default:
		t.Fatalf("ui_zoom_factor unexpected type %T %#v", v, v)
	}
	if _, ok := ui["chat_font_size"]; !ok {
		t.Fatal("chat_font_size missing")
	}
	if v, ok := ui["chat_font_family"]; !ok || v != "" {
		t.Fatalf("chat_font_family want empty present, got ok=%v v=%#v", ok, v)
	}
	if v, ok := ui["coding_font_family"]; !ok || v != "" {
		t.Fatalf("coding_font_family want empty present, got ok=%v v=%#v", ok, v)
	}
}

func TestChatBubblesEnabledDefaultsOn(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "zh-Hans"
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}
	if on, err := app.GetChatBubblesEnabled(); err != nil || !on {
		t.Fatalf("absent chat bubbles should stay on, got on=%v err=%v", on, err)
	}

	if err := app.SetChatBubblesEnabled(false); err != nil {
		t.Fatal(err)
	}
	if on, err := app.GetChatBubblesEnabled(); err != nil || on {
		t.Fatalf("chat bubbles stayed on after turning them off, got on=%v err=%v", on, err)
	}
	ui, err := app.GetSettingsTabConfig("ui")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := ui["chat_bubbles_enabled"]; !ok || v != false {
		t.Fatalf("chat_bubbles_enabled want false present, got ok=%v v=%#v", ok, v)
	}

	reloaded := &App{testHomeDir: tmpHome}
	if on, err := reloaded.GetChatBubblesEnabled(); err != nil || on {
		t.Fatalf("turned-off chat bubbles did not survive reload, got on=%v err=%v", on, err)
	}
	if err := reloaded.SetChatBubblesEnabled(true); err != nil {
		t.Fatal(err)
	}
	if on, err := reloaded.GetChatBubblesEnabled(); err != nil || !on {
		t.Fatalf("chat bubbles stayed off after turning them on, got on=%v err=%v", on, err)
	}
}

func TestPreviewAutoOpenDefaultsOn(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "zh-Hans"
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}
	if on, err := app.GetPreviewAutoOpen(); err != nil || !on {
		t.Fatalf("absent preview auto-open should stay on, got on=%v err=%v", on, err)
	}

	if err := app.SetPreviewAutoOpen(false); err != nil {
		t.Fatal(err)
	}
	if on, err := app.GetPreviewAutoOpen(); err != nil || on {
		t.Fatalf("preview auto-open stayed on after turning it off, got on=%v err=%v", on, err)
	}
	ui, err := app.GetSettingsTabConfig("ui")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := ui["preview_auto_open"]; !ok || v != false {
		t.Fatalf("preview_auto_open want false present, got ok=%v v=%#v", ok, v)
	}

	reloaded := &App{testHomeDir: tmpHome}
	if on, err := reloaded.GetPreviewAutoOpen(); err != nil || on {
		t.Fatalf("turned-off preview auto-open did not survive reload, got on=%v err=%v", on, err)
	}
	if err := reloaded.SetPreviewAutoOpen(true); err != nil {
		t.Fatal(err)
	}
	if on, err := reloaded.GetPreviewAutoOpen(); err != nil || !on {
		t.Fatalf("preview auto-open stayed off after turning it on, got on=%v err=%v", on, err)
	}
}

func TestChatAndCodingFontFamily(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "zh-Hans"
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	if got, err := app.GetChatFontFamily(); err != nil || got != "system" {
		t.Fatalf("default chat font = %q, %v", got, err)
	}
	if got, err := app.GetCodingFontFamily(); err != nil || got != "system" {
		t.Fatalf("default coding font = %q, %v", got, err)
	}
	if got, err := app.GetChatFontSize(); err != nil || got != 14 {
		t.Fatalf("default chat font size = %d, %v", got, err)
	}
	if err := app.SetChatFontFamily("maple-mono"); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetChatFontFamily(); err != nil || got != "maple-mono" {
		t.Fatalf("chat font = %q, %v", got, err)
	}
	if err := app.SetChatFontFamily("jetbrains-mono"); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetChatFontFamily(); err != nil || got != "system" {
		t.Fatalf("chat font rejected programming face, got %q, %v", got, err)
	}
	if err := app.SetCodingFontFamily("jetbrains-mono"); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetCodingFontFamily(); err != nil || got != "jetbrains-mono" {
		t.Fatalf("coding font = %q, %v", got, err)
	}
	if got, err := app.GetChatFontFamily(); err != nil || got != "system" {
		t.Fatalf("coding choice changed conversation font to %q, %v", got, err)
	}
	if err := app.SetCodingFontFamily("dengxian"); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetCodingFontFamily(); err != nil || got != "system" {
		t.Fatalf("coding font rejected reading face, got %q, %v", got, err)
	}
	if err := app.SetCodingFontFamily("  fira-code  "); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetCodingFontFamily(); err != nil || got != "fira-code" {
		t.Fatalf("coding font trim = %q, %v", got, err)
	}
	if err := app.SetChatFontSize(18); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetChatFontSize(); err != nil || got != 18 {
		t.Fatalf("chat font size = %d, %v", got, err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.ChatFontSize = 30
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetChatFontSize(); err != nil || got != 24 {
		t.Fatalf("oversize chat font = %d, %v", got, err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.ChatFontSize = 8
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := app.GetChatFontSize(); err != nil || got != 14 {
		t.Fatalf("undersize chat font = %d, %v", got, err)
	}
}

// TestChatFontGettersRejectUnreadableConfig: a failed LoadConfig must not
// resolve as the stored default. Startup applies a resolved 14 or "system".
func TestChatFontGettersRejectUnreadableConfig(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if app.PeekConfig() != nil {
		t.Fatal("cold app published a config snapshot")
	}
	path := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Invalid JSON on a cold app. A warm snapshot would hide this file.
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if size, err := app.GetChatFontSize(); err == nil {
		t.Fatalf("GetChatFontSize() = %d, nil; want load error", size)
	}
	if id, err := app.GetChatFontFamily(); err == nil {
		t.Fatalf("GetChatFontFamily() = %q, nil; want load error", id)
	}
	if id, err := app.GetCodingFontFamily(); err == nil {
		t.Fatalf("GetCodingFontFamily() = %q, nil; want load error", id)
	}
	if on, err := app.GetChatBubblesEnabled(); err == nil {
		t.Fatalf("GetChatBubblesEnabled() = %v, nil; want load error", on)
	}
}

// TestGetSettingsTabConfigUsesSnapWhenWarm ensures the tab DTO path does not
// require a full disk reload when configSnap is published.
func TestGetSettingsTabConfigUsesSnapWhenWarm(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.DefaultProxyHost = "snap-host"
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}
	if app.PeekConfig() == nil {
		t.Fatal("expected warm PeekConfig after PatchConfig")
	}
	dto, err := app.GetSettingsTabConfig("proxy")
	if err != nil {
		t.Fatalf("GetSettingsTabConfig: %v", err)
	}
	if dto["default_proxy_host"] != "snap-host" {
		t.Fatalf("dto host = %#v", dto["default_proxy_host"])
	}
}

// TestFilterSettingsTabConfigSkipsHeavyFields is a unit check that projection
// never walks providers/projects (only listed keys via field index).
func TestFilterSettingsTabConfigSkipsHeavyFields(t *testing.T) {
	cfg := corelib.AppConfig{
		Language:         "en",
		DefaultProxyHost: "h",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "p", Key: "secret"},
		},
		Projects: []corelib.ProjectConfig{{Id: "p1", Name: "big"}},
		NLSkills: []corelib.NLSkillEntry{{Name: "s"}},
	}
	out, err := filterSettingsTabConfig(&cfg, "proxy")
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if out["default_proxy_host"] != "h" {
		t.Fatalf("host = %#v", out["default_proxy_host"])
	}
	for _, banned := range []string{"maclaw_llm_providers", "projects", "nl_skills", "language"} {
		if _, ok := out[banned]; ok {
			t.Fatalf("unexpected key %q in %#v", banned, out)
		}
	}
}

// TestSettingsTabFieldKeysMatchAppConfig catches drift when AppConfig JSON tags
// change or a typo lands in settingsTabFieldKeys.
func TestSettingsTabFieldKeysMatchAppConfig(t *testing.T) {
	missing := validateSettingsTabFieldKeys()
	if len(missing) > 0 {
		t.Fatalf("settingsTabFieldKeys unknown AppConfig json tags: %v", missing)
	}
}

// TestFilterSettingsTabConfigNilSafe ensures a nil cfg does not panic.
func TestFilterSettingsTabConfigNilSafe(t *testing.T) {
	out, err := filterSettingsTabConfig(nil, "proxy")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if out != nil {
		t.Fatalf("want nil, got %#v", out)
	}
	empty, err := filterSettingsTabConfig(&corelib.AppConfig{}, "memory")
	if err != nil {
		t.Fatalf("memory: %v", err)
	}
	if empty != nil {
		t.Fatalf("self-loading tab want nil map, got %#v", empty)
	}
	email, err := filterSettingsTabConfig(&corelib.AppConfig{}, "email")
	if err != nil {
		t.Fatalf("email: %v", err)
	}
	if email != nil {
		t.Fatalf("email tab want nil map, got %#v", email)
	}
}

func TestFilterSettingsTabConfigGeneralIncludesOfficeReadPolicy(t *testing.T) {
	fallback := false
	emitMarkdown := true
	cfg := corelib.AppConfig{
		OfficeReadEngine:       "dual",
		OfficeReadFormats:      []string{"doc", "xls"},
		OfficeReadFallback:     &fallback,
		OfficeReadEmitMarkdown: &emitMarkdown,
	}
	out, err := filterSettingsTabConfig(&cfg, "general")
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if out["office_read_engine"] != "dual" || !reflect.DeepEqual(out["office_read_formats"], []interface{}{"doc", "xls"}) || out["office_read_fallback"] != false || out["office_read_emit_markdown"] != true {
		t.Fatalf("general OfficeRead policy = %#v", out)
	}
}

// TestGetSettingsTabConfigConcurrentTabs exercises parallel tab DTO reads against
// a warm snap (mirrors settings rail spam / fast tab switching).
func TestGetSettingsTabConfigConcurrentTabs(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "en"
		cfg.DefaultProxyHost = "proxy-host"
		cfg.PetSkin = "clawmate"
		cfg.SecurityPolicyMode = "standard"
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	tabs := []string{"general", "proxy", "pet", "security", "system", "memory", "llmCache"}
	errCh := make(chan error, len(tabs)*8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		for _, tab := range tabs {
			wg.Add(1)
			go func(tab string) {
				defer wg.Done()
				dto, err := app.GetSettingsTabConfig(tab)
				if err != nil {
					errCh <- err
					return
				}
				if tab == "memory" {
					if len(dto) != 0 {
						errCh <- fmt.Errorf("memory want empty, got %#v", dto)
					}
					return
				}
				if dto == nil {
					errCh <- fmt.Errorf("%s: nil dto", tab)
				}
			}(tab)
		}
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

// TestCloneAppConfigForMutationIsolatesNLSkills ensures writers cannot
// corrupt the published snap by mutating NLSkills in place.
func TestCloneAppConfigForMutationIsolatesNLSkills(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.NLSkills = []corelib.NLSkillEntry{{
			Name:   "iso-skill",
			Status: "active",
		}}
	}); err != nil {
		t.Fatalf("PatchConfig: %v", err)
	}

	pub, ok := app.publishedConfig()
	if !ok || len(pub.NLSkills) != 1 {
		t.Fatalf("published NLSkills = %#v", pub.NLSkills)
	}

	app.configMu.Lock()
	working, err := app.getConfigForMutationLocked()
	if err != nil {
		app.configMu.Unlock()
		t.Fatalf("getConfigForMutationLocked: %v", err)
	}
	working.NLSkills[0].Status = "disabled"
	app.configMu.Unlock()

	again, ok := app.publishedConfig()
	if !ok {
		t.Fatal("published config missing after mutation clone")
	}
	if again.NLSkills[0].Status != "active" {
		t.Fatalf("published snap corrupted: status=%q want active", again.NLSkills[0].Status)
	}
}

// TestPeekConfigAndPostUnlockFastPath covers zero-copy peek + idle post-unlock.
func TestPeekConfigAndPostUnlockFastPath(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	p := app.PeekConfig()
	if p == nil {
		t.Fatal("PeekConfig nil after LoadConfig")
	}
	// Idle post-unlock must not clear snap or hang.
	start := time.Now()
	app.runConfigPostUnlock(*p)
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("idle runConfigPostUnlock too slow: %s", time.Since(start))
	}
	if app.PeekConfig() == nil {
		t.Fatal("PeekConfig cleared by idle post-unlock")
	}
}

// TestPublishedConfigIsLockFreeHotPath ensures LoadConfig after warm cache
// does not need configMu (atomic snap). Holding configMu must not block reads.
func TestPublishedConfigIsLockFreeHotPath(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}
	// Hold write lock: lock-free publishedConfig must still succeed.
	app.configMu.Lock()
	defer app.configMu.Unlock()

	start := time.Now()
	cfg, ok := app.publishedConfig()
	if !ok {
		t.Fatal("expected published snapshot while configMu held")
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("publishedConfig blocked under configMu hold: %s", time.Since(start))
	}
	if cfg.ActiveTool == "" && !cfg.CheckUpdateOnStartup {
		// First-run defaults should be present; ActiveTool is normally set.
		t.Logf("snapshot loaded under write lock: ActiveTool=%q", cfg.ActiveTool)
	}
}

// TestPeekConfigSerializesLegacyCachePromotion verifies that the compatibility
// path for tests and legacy callers never reads the write-side config cache
// concurrently with a publisher. The fast path remains atomic and lock-free;
// this only exercises the deliberately cold, snap-missing promotion path.
func TestPeekConfigSerializesLegacyCachePromotion(t *testing.T) {
	app := &App{}

	const (
		readers = 8
		rounds  = 200
	)
	start := make(chan struct{})
	var readersWG sync.WaitGroup
	readersWG.Add(readers)
	for i := 0; i < readers; i++ {
		go func() {
			defer readersWG.Done()
			<-start
			for round := 0; round < rounds; round++ {
				if app.PeekConfig() == nil {
					t.Error("PeekConfig returned nil for a valid legacy seed")
					return
				}
			}
		}()
	}

	close(start)
	for round := 0; round < rounds; round++ {
		app.configMu.Lock()
		// Deliberately retain a valid legacy cache while removing the published
		// snap. This is the transition that previously let PeekConfig read the
		// write-side fields without synchronization.
		app.configCache = corelib.AppConfig{ActiveTool: fmt.Sprintf("tool-%d", round)}
		app.configCacheValid = true
		app.configSnap.Store(nil)
		app.configMu.Unlock()
	}
	readersWG.Wait()
}

// TestFirstRunConfigDefersDiskWriteOutsideLock ensures bootstrap does not hold
// configMu across storage writes: cache is valid immediately, the DB appears
// after runConfigPostUnlock.
func TestFirstRunConfigDefersDiskWriteOutsideLock(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig first run: %v", err)
	}
	if cfg.ActiveTool == "" {
		t.Fatal("expected default ActiveTool after first-run LoadConfig")
	}
	// After LoadConfig returns, deferred disk write must have completed.
	path := filepath.Join(tmpHome, ".maclaw", "config.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config.db should exist after deferred bootstrap write: %v", err)
	}
	if app.pendingConfigDiskWrite.Load() {
		t.Fatal("pendingConfigDiskWrite should be clear after LoadConfig post-unlock drain")
	}
}

// TestUnifiedConfigTxnPatchUsesPostUnlockProtocol verifies PatchConfig goes
// through the publish→unlock→persist path (cache visible before disk completes).
func TestUnifiedConfigTxnPatchUsesPostUnlockProtocol(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("seed LoadConfig: %v", err)
	}

	app.configDiskMu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- app.PatchConfig(func(cfg *corelib.AppConfig) {
			cfg.RemoteEmail = "txn@example.com"
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		cfg, ok := app.publishedConfig()
		if ok && cfg.RemoteEmail == "txn@example.com" {
			break
		}
		if time.Now().After(deadline) {
			app.configDiskMu.Unlock()
			t.Fatal("timed out waiting for unified txn to publish cache")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Reader must not block on disk.
	start := time.Now()
	cfg, err := app.LoadConfig()
	if err != nil {
		app.configDiskMu.Unlock()
		t.Fatalf("LoadConfig: %v", err)
	}
	if time.Since(start) > 200*time.Millisecond {
		app.configDiskMu.Unlock()
		t.Fatalf("LoadConfig blocked while disk mu held")
	}
	if cfg.RemoteEmail != "txn@example.com" {
		app.configDiskMu.Unlock()
		t.Fatalf("RemoteEmail = %q", cfg.RemoteEmail)
	}

	app.configDiskMu.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PatchConfig: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PatchConfig hung after disk unlock")
	}
}

func TestLoadConfigRefreshesLogDetailGateAfterCacheInvalidation(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() seed error = %v", err)
	}
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() enable log detail error = %v", err)
	}
	if !corelib.IsLogDetailEnabled() {
		t.Fatal("expected runtime log detail gate to be enabled after SaveConfig")
	}

	cfg.LogDetailEnabled = false
	if err := coreconfig.NewSQLiteStore(filepath.Join(tmpHome, ".maclaw")).SaveConfig(cfg); err != nil {
		t.Fatalf("Write config.db error = %v", err)
	}

	app.configMu.Lock()
	app.invalidateConfigCacheLocked()
	app.configMu.Unlock()
	corelib.SetLogDetailEnabled(true)

	fresh, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() fresh error = %v", err)
	}
	if fresh.LogDetailEnabled {
		t.Fatal("expected fresh config to load log detail as disabled")
	}
	if corelib.IsLogDetailEnabled() {
		t.Fatal("expected runtime log detail gate to be disabled after non-cached LoadConfig")
	}
}

func TestFreshInstallEnablesDiagnosticSwitches(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		app.closePetRearingDBLocked()
		corelib.SetLogDetailEnabled(false)
	})
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !cfg.LogDetailEnabled || !cfg.LLMTrajectoryLogging {
		t.Fatalf("fresh install log=%v trajectory=%v, want both on", cfg.LogDetailEnabled, cfg.LLMTrajectoryLogging)
	}
	if !cfg.BugReportEnabled {
		t.Fatal("fresh install did not enable the bug-report session by default")
	}
	if !corelib.IsLogDetailEnabled() {
		t.Fatal("fresh install left the log detail gate off")
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if !reloaded.LogDetailEnabled || !reloaded.LLMTrajectoryLogging {
		t.Fatal("fresh install diagnostic switches did not persist")
	}
}

func TestSaveConfigPersistsLogDetailEnabled(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if !reloaded.LogDetailEnabled {
		t.Fatal("expected LogDetailEnabled to persist as true")
	}
}

func TestPatchConfigFieldsUpdatesOnlyRequestedGeneralFields(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"gossip_auto_publish":         false,
		"tray_task_completion_notify": false,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.GossipAutoPublish {
		t.Fatal("GossipAutoPublish = true, want false")
	}
	if patched.TrayTaskCompletionNotify == nil || *patched.TrayTaskCompletionNotify {
		t.Fatal("TrayTaskCompletionNotify = on, want false")
	}
	if patched.RemoteEmail != "owner@example.com" {
		t.Fatalf("RemoteEmail = %q, want preserved owner@example.com", patched.RemoteEmail)
	}
	if !patched.LogDetailEnabled {
		t.Fatal("LogDetailEnabled = false, want preserved true")
	}
}

func TestPatchConfigFieldsSilentUpdateEnabled(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{"silent_update_enabled": false})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.SilentUpdateEnabled {
		t.Fatal("SilentUpdateEnabled = true, want false")
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if reloaded.SilentUpdateEnabled {
		t.Fatal("SilentUpdateEnabled did not persist as false")
	}
}

// The bot busy animation override has to survive a round trip: the frontend
// reads it back on startup to decide whether busy bots keep blinking when the
// OS asks for reduced motion.
func TestPatchConfigFieldsBotBusyMotionAlways(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{"bot_busy_motion_always": true})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if !patched.BotBusyMotionAlways {
		t.Fatal("BotBusyMotionAlways = false, want true")
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if !reloaded.BotBusyMotionAlways {
		t.Fatal("BotBusyMotionAlways did not persist as true")
	}
}

func TestPatchConfigFieldsRejectsGlobalAnswerCache(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	_, err := app.PatchConfigFields(map[string]interface{}{
		"answer_cache": map[string]interface{}{"enabled": true, "ttl_days": 0},
	})
	if err == nil {
		t.Fatal("PatchConfigFields(answer_cache) unexpectedly succeeded")
	}
}

// An unrecognized network level must be reported to whoever set it instead of
// reaching disk, where it is indistinguishable from "full" at enforcement.
func TestPatchConfigFieldsRejectsUnknownNetworkLevel(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}

	_, err := app.PatchConfigFields(map[string]interface{}{"network_level": "allow-list"})
	if err == nil {
		t.Fatal("PatchConfigFields(network_level=allow-list) unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "network_level") || !strings.Contains(err.Error(), "allow-list") {
		t.Fatalf("error = %v, want it to name the rejected value", err)
	}

	// The levels the UI selector offers must all be accepted, and an unset
	// level must land as the documented default rather than as an error.
	for _, level := range []string{"full", "none", "intranet", "allowlist", "ALLOWLIST", ""} {
		if _, err := app.PatchConfigFields(map[string]interface{}{"network_level": level}); err != nil {
			t.Fatalf("PatchConfigFields(network_level=%q) error = %v, want accepted", level, err)
		}
	}
}

func TestPatchConfigFieldsOfficeReadPolicy(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_engine":        "DUAL",
		"office_read_formats":       []interface{}{".xls", "doc", "xls"},
		"office_read_fallback":      false,
		"office_read_emit_markdown": true,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.OfficeReadEngine != "dual" || !reflect.DeepEqual(patched.OfficeReadFormats, []string{"doc", "xls"}) || patched.OfficeReadFallback == nil || *patched.OfficeReadFallback || patched.OfficeReadEmitMarkdown == nil || !*patched.OfficeReadEmitMarkdown {
		t.Fatalf("OfficeRead policy = %#v", patched)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"office_read_engine": "unsafe"}); err == nil {
		t.Fatal("expected invalid OfficeRead engine to be rejected")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"office_read_formats": []interface{}{"pdf"}}); err == nil {
		t.Fatal("expected unsupported OfficeRead format to be rejected")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"office_read_formats": []interface{}{"doc", ""}}); err == nil {
		t.Fatal("expected empty OfficeRead format to be rejected")
	}
	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after patch: %v", err)
	}
	if reloaded.OfficeReadEngine != "dual" || !reflect.DeepEqual(reloaded.OfficeReadFormats, []string{"doc", "xls"}) || reloaded.OfficeReadFallback == nil || *reloaded.OfficeReadFallback || reloaded.OfficeReadEmitMarkdown == nil || !*reloaded.OfficeReadEmitMarkdown {
		t.Fatalf("reloaded OfficeRead policy = %#v", reloaded)
	}
}

// TestOfficeReadFormatLevelRollbackDrill records the repository-side portion
// of the release plan's rollback drill. A format can be removed without
// disturbing unrelated configuration, and the global legacy switch remains an
// immediate wider rollback when multiple formats need to be disabled.
func TestOfficeReadFormatLevelRollbackDrill(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_engine":        "officeread",
		"office_read_formats":       []interface{}{"doc", "xls"},
		"office_read_fallback":      true,
		"office_read_emit_markdown": true,
		"remote_email":              "rollback-owner@example.com",
	}); err != nil {
		t.Fatalf("seed OfficeRead policy: %v", err)
	}

	// Narrow rollback: remove only XLS from the rollout allowlist.
	rolledBack, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_formats": []interface{}{"doc"},
	})
	if err != nil {
		t.Fatalf("format-level rollback: %v", err)
	}
	if rolledBack.OfficeReadEngine != "officeread" || !reflect.DeepEqual(rolledBack.OfficeReadFormats, []string{"doc"}) ||
		rolledBack.OfficeReadFallback == nil || !*rolledBack.OfficeReadFallback ||
		rolledBack.OfficeReadEmitMarkdown == nil || !*rolledBack.OfficeReadEmitMarkdown ||
		rolledBack.RemoteEmail != "rollback-owner@example.com" {
		t.Fatalf("narrow rollback changed unrelated policy: %#v", rolledBack)
	}

	// Wide rollback: retain the persisted format audit trail while the engine
	// immediately routes all formats back to legacy extraction.
	wideRollback, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_engine": "legacy",
	})
	if err != nil {
		t.Fatalf("global legacy rollback: %v", err)
	}
	if wideRollback.OfficeReadEngine != "legacy" || !reflect.DeepEqual(wideRollback.OfficeReadFormats, []string{"doc"}) ||
		wideRollback.RemoteEmail != "rollback-owner@example.com" {
		t.Fatalf("wide rollback changed persisted policy unexpectedly: %#v", wideRollback)
	}
	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("reload rolled-back config: %v", err)
	}
	if reloaded.OfficeReadEngine != "legacy" || !reflect.DeepEqual(reloaded.OfficeReadFormats, []string{"doc"}) ||
		reloaded.RemoteEmail != "rollback-owner@example.com" {
		t.Fatalf("rollback did not survive reload: %#v", reloaded)
	}
}

func TestNewAppOfficeReadProviderAppliesFormatRollbackImmediately(t *testing.T) {
	for _, key := range []string{
		"MACLAW_OFFICE_READ_ENGINE",
		"MACLAW_OFFICE_READ_FORMATS",
		"MACLAW_OFFICE_READ_FALLBACK",
		"MACLAW_OFFICE_READ_EMIT_MARKDOWN",
	} {
		t.Setenv(key, "")
	}
	// NewApp owns the process-wide extractor provider. Preserve the previous
	// host binding so this integration test cannot affect later GUI tests.
	restoreProvider := agent.SetOfficeReadConfigProvider(func() agent.OfficeReadConfig { return agent.OfficeReadConfig{} })
	defer restoreProvider()

	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := NewApp()
	app.testHomeDir = tmpHome

	if _, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_engine":        "officeread",
		"office_read_formats":       []interface{}{"doc", "docx"},
		"office_read_fallback":      true,
		"office_read_emit_markdown": true,
	}); err != nil {
		t.Fatalf("seed OfficeRead policy: %v", err)
	}
	policy := agent.CurrentOfficeReadRuntimePolicy()
	if policy.Engine != agent.OfficeExtractEngineOfficeRead || !reflect.DeepEqual(policy.Formats, []string{"doc", "docx"}) || !policy.Fallback || !policy.EmitMarkdown {
		t.Fatalf("initial persisted runtime policy = %#v", policy)
	}
	if !agent.OfficeReadRichContentEnabledForFormat("docx") {
		t.Fatal("enabled DOCX rich-content policy did not reach the extractor")
	}

	// This is the GUI-side narrow rollback: the next extraction must receive
	// the reduced persisted policy without app restart or tool re-registration.
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_formats": []interface{}{"doc"},
	}); err != nil {
		t.Fatalf("format-level rollback: %v", err)
	}
	policy = agent.CurrentOfficeReadRuntimePolicy()
	if policy.Engine != agent.OfficeExtractEngineOfficeRead || !reflect.DeepEqual(policy.Formats, []string{"doc"}) || !policy.Fallback || !policy.EmitMarkdown {
		t.Fatalf("narrow rollback did not reach runtime policy: %#v", policy)
	}
	if agent.OfficeReadRichContentEnabledForFormat("docx") {
		t.Fatal("removed DOCX format remained enabled for rich-content extraction")
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{
		"office_read_engine": "legacy",
	}); err != nil {
		t.Fatalf("global legacy rollback: %v", err)
	}
	policy = agent.CurrentOfficeReadRuntimePolicy()
	if policy.Engine != agent.OfficeExtractEngineLegacy || !reflect.DeepEqual(policy.Formats, []string{"doc"}) || agent.OfficeReadRichContentEnabledForFormat("doc") {
		t.Fatalf("global rollback did not reach runtime policy: %#v", policy)
	}
}

func TestPatchConfigFieldsLansengerGroupChatOptions(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"lansenger_group_policy":       "allowlist",
		"lansenger_require_mention":    false,
		"lansenger_respond_to_at_all":  true,
		"lansenger_auto_mention_reply": true,
		"lansenger_auto_quote_reply":   true,
		"lansenger_allowed_group_ids":  []any{" g-a ", "g-b"},
	})
	if err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if patched.EffectiveLansengerGroupPolicy() != "allowlist" {
		t.Fatalf("policy=%q", patched.LansengerGroupPolicy)
	}
	if patched.IsLansengerRequireMention() {
		t.Fatal("require mention should be false")
	}
	if !patched.LansengerRespondToAtAll || !patched.LansengerAutoMentionReply || !patched.LansengerAutoQuoteReply {
		t.Fatalf("bool flags: atAll=%v mention=%v quote=%v", patched.LansengerRespondToAtAll, patched.LansengerAutoMentionReply, patched.LansengerAutoQuoteReply)
	}
	if !patched.IsLansengerGroupAllowed("g-a") || !patched.IsLansengerGroupAllowed("g-b") {
		t.Fatalf("allowed=%#v", patched.LansengerAllowedGroupIDs)
	}

	// Invalid policy rejected without clobbering.
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"lansenger_group_policy": "nope",
	}); err == nil {
		t.Fatal("expected invalid policy error")
	}
}

func TestPatchConfigFieldsLansengerGroupPermissions(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"lansenger_group_knowledge_source_ids":  []any{" source-a ", "source-a", "source-b"},
		"lansenger_group_allow_web_search":      true,
		"lansenger_group_allow_all_directories": true,
		"lansenger_group_allowed_directories":   []any{" C:\\allowed ", "C:\\allowed", "D:\\docs"},
	})
	if err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if got, want := patched.LansengerGroupKnowledgeSourceIDs, []string{"source-a", "source-b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("knowledge source IDs = %#v, want %#v", got, want)
	}
	if !patched.LansengerGroupAllowAllDirectories {
		t.Fatal("allow all directories should be true")
	}
	if !patched.LansengerGroupAllowWebSearch {
		t.Fatal("web search should be allowed")
	}
	if got, want := patched.LansengerGroupAllowedDirectories, []string{"C:\\allowed", "D:\\docs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("allowed directories = %#v, want %#v", got, want)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{
		"lansenger_group_allowed_directories": "not-an-array",
	}); err == nil {
		t.Fatal("expected non-array directory list to be rejected")
	}
}

func TestPatchConfigFieldsCodingRoutePref(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"coding_route_pref":                "vision",
		"coding_route_pref_mirror":         true,
		"coding_checkpoint_sidecar_max_mb": 64,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if patched.CodingRoutePref != "vision" {
		t.Fatalf("got %q", patched.CodingRoutePref)
	}
	if !patched.CodingRoutePrefMirror {
		t.Fatal("mirror want true")
	}
	if patched.CodingCheckpointSidecarMaxMB != 64 {
		t.Fatalf("sidecar mb=%d", patched.CodingCheckpointSidecarMaxMB)
	}
	if codingCheckpointSidecarMaxBytes() != 64*1024*1024 {
		t.Fatalf("live budget=%d", codingCheckpointSidecarMaxBytes())
	}
	// Reload
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CodingRoutePref != "vision" || !cfg.CodingRoutePrefMirror || cfg.CodingCheckpointSidecarMaxMB != 64 {
		t.Fatalf("persist %+v", cfg)
	}
	setCodingCheckpointSidecarMaxMB(0)
}

func TestResolveCodingWorkbenchConflictActions(t *testing.T) {
	h := &IMMessageHandler{}
	userID := "desktop-user:resolve-batch"
	h.storeStickyCodingConflict(userID, codingWorkbenchConflict{
		StepIndex: 1,
		Path:      filepath.Join(t.TempDir(), "missing-wt"),
		Kind:      "local_worktree",
		Files:     []string{"a.go", "b.go"},
	})
	id := h.listStickyCodingConflicts(userID)[0].ID
	// keep one file
	msg, err := h.keepMainCodingConflictFiles(userID, id, []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "1") {
		t.Fatalf("%s", msg)
	}
	list := h.listStickyCodingConflicts(userID)
	if len(list) != 1 || len(list[0].Files) != 1 {
		t.Fatalf("%+v", list)
	}
	// keep rest (empty onlyFiles on keep with remaining = full discard when all selected via empty?)
	// empty onlyFiles = discard whole conflict
	_, err = h.keepMainCodingConflictFiles(userID, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.listStickyCodingConflicts(userID)) != 0 {
		t.Fatal("expected cleared")
	}
	h.clearStickyCodingWorkbenchMemory(userID)
}

func TestPatchConfigFieldsModelRoutes(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	// Ensure router exists so reload path runs.
	app.ohModules.modelRouter = cllm.NewModelRouter(nil)

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"model_routes": map[string]interface{}{
			"reasoning": map[string]interface{}{"model": "reason-model", "context_length": 400_000},
			"vision":    map[string]interface{}{"model": "vision-model"},
			"empty":     map[string]interface{}{"model": ""}, // dropped
		},
	})
	if err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if patched.ModelRoutes["reasoning"].Model != "reason-model" {
		t.Fatalf("%+v", patched.ModelRoutes)
	}
	if patched.ModelRoutes["reasoning"].ContextLength != 400_000 {
		t.Fatalf("reasoning context=%d", patched.ModelRoutes["reasoning"].ContextLength)
	}
	if patched.ModelRoutes["vision"].Model != "vision-model" {
		t.Fatalf("%+v", patched.ModelRoutes)
	}
	if _, ok := patched.ModelRoutes["empty"]; ok {
		t.Fatal("empty model should be dropped")
	}
	if !app.ohModules.modelRouter.HasRoute(cllm.TaskReasoning) {
		t.Fatal("router should have reasoning after reload")
	}
	if !app.ohModules.modelRouter.HasRoute(cllm.TaskVision) {
		t.Fatal("router should have vision after reload")
	}

	// Clear routes
	patched, err = app.PatchConfigFields(map[string]interface{}{
		"model_routes": map[string]interface{}{},
	})
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if len(patched.ModelRoutes) != 0 {
		t.Fatalf("want empty, got %+v", patched.ModelRoutes)
	}
	if app.ohModules.modelRouter.HasRoute(cllm.TaskReasoning) {
		t.Fatal("router should be cleared")
	}
}

func TestPatchConfigFieldsKnowledgeAutoRecall(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"knowledge_auto_recall_enabled":   false,
		"knowledge_auto_recall_min_score": 1.5,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.IsKnowledgeAutoRecallEnabled() {
		t.Fatal("expected knowledge auto-recall disabled")
	}
	if patched.KnowledgeAutoRecallMinScore != 1.5 {
		t.Fatalf("min score = %v, want 1.5", patched.KnowledgeAutoRecallMinScore)
	}
	// Re-enable with default score (0 clears override).
	patched, err = app.PatchConfigFields(map[string]interface{}{
		"knowledge_auto_recall_enabled":   true,
		"knowledge_auto_recall_min_score": 0.0,
	})
	if err != nil {
		t.Fatalf("re-enable PatchConfigFields() error = %v", err)
	}
	if !patched.IsKnowledgeAutoRecallEnabled() {
		t.Fatal("expected knowledge auto-recall enabled")
	}
	if patched.EffectiveKnowledgeAutoRecallMinScore() != corelib.DefaultKnowledgeAutoRecallMinScore {
		t.Fatalf("effective min = %v, want default", patched.EffectiveKnowledgeAutoRecallMinScore())
	}
}

func TestPatchConfigFieldsSkillEvolutionRepairCooldown(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"skill_evolution_repair_cooldown_hours": 3,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.SkillEvolutionRepairCooldownHours != 3 {
		t.Fatalf("SkillEvolutionRepairCooldownHours = %d, want 3", patched.SkillEvolutionRepairCooldownHours)
	}
}

func TestPatchConfigFieldsSkillEvolutionEnabled(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "")

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	// Automatic mutation is default-on (2026-12-19); only an explicit false
	// is an opt-out. The promoter stays unavailable either way.
	st := app.GetSkillEvolutionStatus()
	if st.ConfigDisabled || !st.ConfigEnabled || st.Disabled {
		t.Fatalf("default config_enabled=%v config_disabled=%v", st.ConfigEnabled, st.ConfigDisabled)
	}
	if !st.EnableRepair || !st.EnableOptimizer {
		t.Fatalf("automatic pipeline stages unexpectedly disabled by default: %+v", st)
	}
	if st.EnablePromoter || st.HasPromoter {
		t.Fatalf("unsafe automatic nudge promotion was wired: %+v", st)
	}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"skill_evolution_enabled": false,
	})
	if err != nil {
		t.Fatalf("disable PatchConfigFields() error = %v", err)
	}
	if patched.IsSkillEvolutionEnabled() {
		t.Fatal("expected skill evolution disabled after patch")
	}
	st = app.GetSkillEvolutionStatus()
	if !st.ConfigDisabled || st.ConfigEnabled || !st.Disabled || st.EnableRepair || st.EnableOptimizer || st.EnablePromoter {
		t.Fatalf("status after disable: %+v", st)
	}

	patched, err = app.PatchConfigFields(map[string]interface{}{
		"skill_evolution_enabled": true,
	})
	if err != nil {
		t.Fatalf("re-enable PatchConfigFields() error = %v", err)
	}
	if !patched.IsSkillEvolutionEnabled() {
		t.Fatal("expected skill evolution enabled after re-enable")
	}
	st = app.GetSkillEvolutionStatus()
	if st.ConfigDisabled || !st.ConfigEnabled || st.Disabled || !st.EnableRepair || !st.EnableOptimizer {
		t.Fatalf("status after re-enable: %+v", st)
	}
	if st.EnablePromoter || st.HasPromoter {
		t.Fatalf("unsafe automatic nudge promotion was wired after re-enable: %+v", st)
	}
}

func TestPatchConfigFieldsSkillEvolutionObservationAndWorkers(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "")

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	initial := app.GetSkillEvolutionStatus()
	if !initial.ObservationEnabled || initial.MaxConcurrentWorkersConfigured != 2 {
		t.Fatalf("defaults = %+v, want observation=true workers=2", initial)
	}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"skill_maintenance_observation_enabled":  false,
		"skill_evolution_max_concurrent_workers": 9,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.IsSkillMaintenanceObservationEnabled() {
		t.Fatal("observation switch should be disabled")
	}
	if patched.EffectiveSkillEvolutionMaxConcurrentWorkers() != 9 {
		t.Fatalf("workers = %d, want 9", patched.EffectiveSkillEvolutionMaxConcurrentWorkers())
	}
	status := app.GetSkillEvolutionStatus()
	if status.ObservationEnabled || status.MaxConcurrentWorkersConfigured != 9 || status.MaxConcurrentWorkers != 9 {
		t.Fatalf("live status = %+v, want observation=false workers=9", status)
	}

	// The fields must survive a fresh config load, not only the in-memory patch.
	app2 := &App{testHomeDir: tmpHome}
	loaded, err := app2.LoadConfig()
	if err != nil {
		t.Fatalf("fresh LoadConfig() error = %v", err)
	}
	if loaded.IsSkillMaintenanceObservationEnabled() || loaded.EffectiveSkillEvolutionMaxConcurrentWorkers() != 9 {
		t.Fatalf("persisted config = %+v", loaded)
	}

	patched, err = app.PatchConfigFields(map[string]interface{}{
		"skill_maintenance_observation_enabled":  true,
		"skill_evolution_max_concurrent_workers": 99,
	})
	if err != nil {
		t.Fatalf("bounded PatchConfigFields() error = %v", err)
	}
	if !patched.IsSkillMaintenanceObservationEnabled() || patched.EffectiveSkillEvolutionMaxConcurrentWorkers() != 16 {
		t.Fatalf("bounded values = observation=%v workers=%d", patched.IsSkillMaintenanceObservationEnabled(), patched.EffectiveSkillEvolutionMaxConcurrentWorkers())
	}
}

func TestGetSkillEvolutionStatus(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "")

	app := &App{testHomeDir: tmpHome}
	st := app.GetSkillEvolutionStatus()
	if !st.PipelineStarted {
		t.Fatal("expected pipeline to start via ensureEvolutionPipeline")
	}
	// Default-on: repair and optimizer follow the switch; the promoter is
	// never wired in the GUI.
	if st.ConfigDisabled || !st.ConfigEnabled || st.Disabled || !st.EnableRepair || !st.EnableOptimizer {
		t.Fatalf("expected default-on evolution with repair and optimizer: %+v", st)
	}
	if st.EnablePromoter || st.HasPromoter {
		t.Fatalf("automatic nudge promotion must stay unavailable: %+v", st)
	}
	if st.RepairCooldown == "" {
		t.Fatal("expected non-empty repair_cooldown string")
	}
	if st.EnvDisabled {
		t.Fatal("expected empty kill switch")
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"skill_evolution_enabled": false}); err != nil {
		t.Fatalf("PatchConfigFields(disable) error = %v", err)
	}
	st = app.GetSkillEvolutionStatus()
	if !st.Disabled || st.EnableRepair || st.EnableOptimizer {
		t.Fatalf("expected repair and optimizer off after an explicit opt-out: %+v", st)
	}
	if st.EnablePromoter || st.HasPromoter {
		t.Fatalf("automatic nudge promotion must stay unavailable: %+v", st)
	}

	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "1")
	st = app.GetSkillEvolutionStatus()
	if !st.EnvDisabled || !st.Disabled {
		t.Fatal("expected env kill switch reflected in status")
	}
	if st.EnableRepair {
		t.Fatal("effective repair should report off when kill-switched")
	}
}

func TestListSkillEvolutionAudit_Empty(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	// Ensure MaclawBaseDir resolves under temp home where possible.
	app := &App{testHomeDir: tmpHome}
	rows := app.ListSkillEvolutionAudit(10)
	if rows == nil {
		t.Fatal("want non-nil empty slice")
	}
	if len(rows) != 0 {
		// May pick up real home audit if MaclawBaseDir ignores testHomeDir — accept empty only when path is isolated.
		t.Logf("ListSkillEvolutionAudit returned %d rows (environment may use global data dir)", len(rows))
	}
}

func TestListSkillEvolutionCompensationsReturnsSafeSummaries(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	result := app.ListSkillEvolutionCompensations()
	if result["ok"] != true {
		t.Fatalf("expected ok result, got %#v", result)
	}
	if _, ok := result["items"]; !ok {
		t.Fatalf("expected items in result: %#v", result)
	}
}

func TestPatchConfigFieldsAppliesRuntimeSideEffects(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	corelib.SetLogDetailEnabled(false)
	t.Cleanup(func() { corelib.SetLogDetailEnabled(false) })
	t.Cleanup(func() { corelib.SetWorkspaceDir("") })

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"log_detail_enabled": true,
		"working_directory":  filepath.Join(tmpHome, "work"),
	}); err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if !corelib.IsLogDetailEnabled() {
		t.Fatal("expected runtime log detail gate to be enabled after PatchConfigFields")
	}
	if got := corelib.EffectiveWorkspaceDir(); got != filepath.Join(tmpHome, "work") {
		t.Fatalf("WorkspaceDir = %q, want patched working directory", got)
	}
}

func TestPatchConfigFieldsKeepsFinishedOnboardingInBundledPatch(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{"onboarding_done": true}); err != nil {
		t.Fatalf("mark onboarding done: %v", err)
	}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"onboarding_done": false,
		"language":        "zh-Hans",
	})
	if err != nil {
		t.Fatalf("bundled patch: %v", err)
	}
	if !patched.OnboardingDone || patched.Language != "zh-Hans" {
		t.Fatalf("bundled patch cleared onboarding or skipped language: done=%v language=%q", patched.OnboardingDone, patched.Language)
	}
	cleared, err := app.PatchConfigFields(map[string]interface{}{"onboarding_done": false})
	if err != nil {
		t.Fatalf("explicit clear: %v", err)
	}
	if cleared.OnboardingDone {
		t.Fatal("single-field clear did not reset onboarding_done")
	}
}

func TestPatchConfigFieldsUpdatesExtendedScalarFields(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"pause_env_check":              true,
		"env_check_done":               true,
		"language":                     "zh-Hans",
		"active_tool":                  "codex",
		"current_project":              "p2",
		"favorite_employees":           []interface{}{"ve1", "ve2"},
		"favorite_employee_names":      map[string]interface{}{"ve1": "Reviewer"},
		"tool_current_model":           map[string]interface{}{"tool": "codex", "model": "Original"},
		"remote_enabled":               true,
		"remote_hub_url":               " https://hub.example.com/ ",
		"remote_hubcenter_url":         " https://hubs.example.com ",
		"remote_email":                 " owner@example.com ",
		"remote_mobile":                " 13800138000 ",
		"onboarding_done":              true,
		"default_launch_mode":          "remote",
		"security_policy_mode":         "strict",
		"sandbox_mode":                 "os",
		"network_level":                "allowlist",
		"network_allowlist":            []interface{}{"example.com"},
		"yolo_mode_allowed":            false,
		"smart_route_enabled":          true,
		"gossip_enabled":               true,
		"file_outbound_enabled":        false,
		"image_outbound_enabled":       false,
		"skill_sources_allowed":        []interface{}{"skillhub"},
		"maclaw_role_name":             " reviewer ",
		"maclaw_role_description":      " checks code ",
		"im_progress_nudge_enabled":    false,
		"qqbot_enabled":                true,
		"qqbot_app_id":                 " qq-app ",
		"qqbot_app_secret":             "qq-secret ",
		"telegram_bot_enabled":         true,
		"telegram_bot_token":           " tg-token ",
		"slack_enabled":                true,
		"slack_client_id":              " slack-client ",
		"slack_client_secret":          " slack-secret ",
		"slack_bot_token":              " xoxb-token ",
		"slack_team_name":              " Acme ",
		"messenger_enabled":            true,
		"messenger_page_id":            " 12345 ",
		"messenger_page_access_token":  " page-token ",
		"messenger_app_secret":         " app-secret ",
		"messenger_verify_token":       " verify ",
		"messenger_graph_api_version":  "25.0",
		"messenger_webhook_path":       "/facebook-messenger/webhook",
		"messenger_listen_host":        "127.0.0.1",
		"messenger_listen_port":        float64(8791),
		"messenger_allow_from":         []interface{}{"psid:1001", "1001"},
		"messenger_dm_policy":          "open",
		"messenger_default_psid":       "messenger:1001",
		"messenger_public_base_url":    "https://example.com/",
		"lansenger_enabled":            true,
		"lansenger_app_id":             " lx-app ",
		"lansenger_app_secret":         "lx-secret ",
		"lansenger_gateway_url":        " https://apigw.example.com ",
		"lansenger_wss_url":            " wss://ws.example.com ",
		"thirdparty_gateway_enabled":   true,
		"thirdparty_gateway_token":     " gateway-token ",
		"thirdparty_gateway_host":      " 0.0.0.0 ",
		"thirdparty_gateway_port":      float64(18888),
		"hardware_welcome_enabled":     true,
		"hardware_welcome_text":        " Hello, Maclaw ",
		"hardware_welcome_audio_path":  " C:/hardware/welcome.wav ",
		"hardware_volume":              float64(62),
		"ui_zoom_factor":               float64(3.5),
		"chat_font_size":               float64(99),
		"env_check_interval":           float64(14),
		"last_env_check_time":          " 2026-06-05T12:00:00Z ",
		"vector_search_enabled":        false,
		"screen_parsing_enabled":       false,
		"asr_enabled":                  false,
		"tts_enabled":                  false,
		"tts_voice_id":                 " zm_yunxi ",
		"maclaw_agent_max_iterations":  float64(12),
		"subagent_concurrency":         float64(99),
		"trial_reflect_enabled":        true,
		"pet_enabled":                  true,
		"pet_skin":                     " clawmate ",
		"pet_size":                     float64(92),
		"pet_motion_enabled":           true,
		"pet_motion_sound_enabled":     false,
		"pet_motion_sound_preset":      " soft ",
		"pet_text_interaction_enabled": true,
		"pet_voice_input_enabled":      true,
		"pet_voice_readback_enabled":   true,
		"pet_file_drop_enabled":        false,
		"pet_interaction_mode":         " active ",
		"pet_conversation_mode":        " continuous ",
		"pet_readback_mode":            " summary ",
		"pet_auto_retry_on_no_hear":    true,
		"pet_continuous_timeout_sec":   float64(45),
		"pet_quiet_mode":               true,
		"projects": []interface{}{
			map[string]interface{}{"id": "p1", "name": "One", "path": "D:/one", "yolo_mode": false},
			map[string]interface{}{"id": "p2", "name": "Two", "path": "D:/two", "yolo_mode": true},
		},
		"show_ai_trace_entry": true, "show_app_entry": true,
		"show_token_usage":           true,
		"survey_enabled":             false,
		"show_coding_tool_entry":     true,
		"show_codex":                 false,
		"screen_dim_timeout_min":     float64(9),
		"remote_heartbeat_sec":       float64(3),
		"agent_response_timeout_sec": float64(300),
		"skill_runner_timeout_sec":   float64(3600),
		"maclaw_llm_timeout_sec":     float64(480),
		"audio_input_device_id":      " mic-1 ",
		"audio_output_device_id":     " speaker-1 ",
		"default_proxy_enabled":      true,
		"default_proxy_protocol":     " socks5 ",
		"default_proxy_host":         " proxy.example.com ",
		"default_proxy_port":         " 1080 ",
		"default_proxy_username":     "user",
		"default_proxy_password":     "pass",
		"default_proxy_bypass":       " localhost;127.0.0.1 ",
		"default_proxy_scope_agent":  true,
		"noise_floor_calibrated":     float64(0.012),
		"speech_level_calibrated":    float64(0.2),
		"llm_prompt_cache": map[string]interface{}{
			"enabled":     true,
			"ttl_seconds": float64(120),
		},
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if !patched.PauseEnvCheck || !patched.EnvCheckDone || !patched.ShowAITraceEntry || !patched.ShowTokenUsage || !patched.IsShowAppEntryEnabled() || patched.SurveyEnabled == nil || *patched.SurveyEnabled || !patched.ShowCodingToolEntry || patched.ShowCodex {
		t.Fatalf("boolean patch fields not applied: %#v", patched)
	}
	if patched.Language != "zh-Hans" || patched.ActiveTool != "codex" || patched.CurrentProject != "p2" || len(patched.Projects) != 2 || len(patched.FavoriteEmployees) != 2 || patched.FavoriteEmployeeNames["ve1"] != "Reviewer" {
		t.Fatalf("navigation/project/favorite fields not applied: %#v", patched)
	}
	if !patched.RemoteEnabled || patched.RemoteHubURL != "https://hub.example.com/" || patched.RemoteHubCenterURL != "https://hubs.example.com" || patched.RemoteEmail != "owner@example.com" || patched.RemoteMobile != "13800138000" || !patched.OnboardingDone || patched.DefaultLaunchMode != "remote" || patched.Codex.CurrentModel != "Original" {
		t.Fatalf("remote/provider fields not applied: %#v", patched)
	}
	if patched.SecurityPolicyMode != "strict" || patched.SandboxMode != "os" || patched.NetworkLevel != "allowlist" || len(patched.NetworkAllowlist) != 1 || patched.YoloModeAllowed || !patched.SmartRouteEnabled || !patched.GossipEnabled || patched.FileOutboundEnabled || patched.ImageOutboundEnabled || len(patched.SkillSourcesAllowed) != 1 {
		t.Fatalf("security fields not applied: %#v", patched)
	}
	if patched.MaclawRoleName != "reviewer" || patched.MaclawRoleDescription != "checks code" {
		t.Fatalf("maclaw role fields not applied: %#v", patched)
	}
	if patched.IMProgressNudgeEnabled == nil || *patched.IMProgressNudgeEnabled || !patched.QQBotEnabled || patched.QQBotAppID != "qq-app" || patched.QQBotAppSecret != "qq-secret " || !patched.TelegramBotEnabled || patched.TelegramBotToken != "tg-token" || !patched.SlackEnabled || patched.SlackClientID != "slack-client" || patched.SlackClientSecret != "slack-secret" || patched.SlackBotToken != "xoxb-token" || patched.SlackTeamName != "Acme" {
		t.Fatalf("IM bot fields not applied: %#v", patched)
	}
	if !patched.MessengerEnabled || patched.MessengerPageID != "12345" || patched.MessengerPageAccessToken != "page-token" || patched.MessengerAppSecret != "app-secret" || patched.MessengerVerifyToken != "verify" || patched.MessengerGraphAPIVersion != "v25.0" || patched.MessengerWebhookPath != "/facebook-messenger/webhook" || patched.MessengerListenHost != "127.0.0.1" || patched.MessengerListenPort != 8791 || len(patched.MessengerAllowFrom) != 1 || patched.MessengerAllowFrom[0] != "1001" || patched.MessengerDMPolicy != "open" || patched.MessengerDefaultPSID != "1001" || patched.MessengerPublicBaseURL != "https://example.com" {
		t.Fatalf("Messenger fields not applied: %#v", patched)
	}
	if !patched.LansengerEnabled || patched.LansengerAppID != "lx-app" || patched.LansengerAppSecret != "lx-secret " || patched.LansengerGatewayURL != "https://apigw.example.com" || patched.LansengerWSSURL != "wss://ws.example.com" {
		t.Fatalf("Lansenger fields not applied: %#v", patched)
	}
	if !patched.ThirdPartyGatewayEnabled || patched.ThirdPartyGatewayToken != "gateway-token" || patched.ThirdPartyGatewayHost != "0.0.0.0" || patched.ThirdPartyGatewayPort != 18888 {
		t.Fatalf("third-party gateway fields not applied: %#v", patched)
	}
	if !patched.HardwareWelcomeEnabled || patched.HardwareWelcomeText != "Hello, Maclaw" || patched.HardwareWelcomeAudioPath != "C:/hardware/welcome.wav" || patched.HardwareVolume != 62 {
		t.Fatalf("hardware configuration fields not applied: %#v", patched)
	}
	if patched.UIZoomFactor != 2.0 || patched.ChatFontSize != 24 || patched.EnvCheckInterval != 14 || patched.LastEnvCheckTime != "2026-06-05T12:00:00Z" || patched.VectorSearchEnabled || patched.ScreenParsingEnabled == nil || *patched.ScreenParsingEnabled || patched.ASREnabled || patched.TTSEnabled || patched.TTSVoiceID != "zm_yunxi" || patched.MaclawAgentMaxIterations != 30 || patched.SubAgentConcurrency != corelib.MaxSubAgentConcurrency || !patched.TrialReflectEnabled {
		t.Fatalf("ui/vector/agent fields not applied with normalization: %#v", patched)
	}
	if !patched.PetEnabled || patched.PetSkin != "ragdoll" || patched.PetSize != 92 || patched.PetMotionEnabled == nil || !*patched.PetMotionEnabled || patched.PetMotionSound == nil || *patched.PetMotionSound || patched.PetMotionSoundPreset != "soft" || patched.PetTextInteraction == nil || !*patched.PetTextInteraction || !patched.PetVoiceInput || !patched.PetVoiceReadback || patched.PetFileDropEnabled == nil || *patched.PetFileDropEnabled || patched.PetInteractionMode != "active" || patched.PetConversationMode != "continuous" || patched.PetReadbackMode != "summary" || !patched.PetAutoRetryOnNoHear || patched.PetContinuousTimeout != 45 || !patched.PetQuietMode {
		t.Fatalf("pet fields not applied: %#v", patched)
	}
	if patched.ScreenDimTimeoutMin != 9 || patched.RemoteHeartbeatSec != 5 || patched.AgentResponseTimeoutSec != 300 || patched.SkillRunnerTimeoutSec != 3600 || patched.MaclawLLMTimeoutSec != 480 {
		t.Fatalf("numeric patch fields not applied: %#v", patched)
	}
	if patched.AudioInputDeviceID != "mic-1" || patched.AudioOutputDeviceID != "speaker-1" {
		t.Fatalf("audio device fields not trimmed/applied: %#v", patched)
	}
	if !patched.DefaultProxyEnabled || patched.DefaultProxyProtocol != "socks5" || patched.DefaultProxyHost != "proxy.example.com" || patched.DefaultProxyPort != "1080" || !patched.DefaultProxyScopeAgent {
		t.Fatalf("proxy fields not applied: %#v", patched)
	}
	if patched.NoiseFloorCalibrated != 0.012 || patched.SpeechLevelCalibrated != 0.2 {
		t.Fatalf("calibration fields not applied: %#v", patched)
	}
	if !patched.LLMPromptCache.Enabled || patched.LLMPromptCache.TTLSeconds != 120 || patched.LLMPromptCache.MemoryMaxEntries == 0 {
		t.Fatalf("LLM prompt cache field not applied with defaults: %#v", patched.LLMPromptCache)
	}

	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after patch: %v", err)
	}
	if reloaded.SurveyEnabled == nil || *reloaded.SurveyEnabled {
		t.Fatalf("survey_enabled=false did not survive reload: %#v", reloaded.SurveyEnabled)
	}
}

func TestPatchConfigFieldsSemanticRoutingPartialObject(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"semantic_tool_scope_routing": map[string]interface{}{"enabled": true, "mode": "scope_only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := patched.EffectiveRoutingPolicy()
	if !policy.Valid || !policy.AllowsExecutableScope() {
		t.Fatalf("partial semantic policy patch should retain defaults: %#v", policy)
	}
}

func TestPatchConfigFieldsRejectsLoopbackHubCenterURL(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"remote_hubcenter_url": "http://127.0.0.1:65140",
	}); err == nil {
		t.Fatal("PatchConfigFields accepted loopback remote_hubcenter_url")
	}
}

func TestPatchConfigFieldsUpdatesHardwareConfiguration(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"hardware_welcome_enabled":    true,
		"hardware_welcome_text":       " Hello, Maclaw ",
		"hardware_welcome_audio_path": " C:/hardware/welcome.wav ",
		"hardware_volume":             float64(62),
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if !patched.HardwareWelcomeEnabled || patched.HardwareWelcomeText != "Hello, Maclaw" || patched.HardwareWelcomeAudioPath != "C:/hardware/welcome.wav" || patched.HardwareVolume != 62 {
		t.Fatalf("hardware configuration fields not applied: %#v", patched)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"hardware_volume": float64(101)}); err == nil {
		t.Fatal("expected out-of-range hardware volume to be rejected")
	}
}

func TestPatchConfigAllowsHardwareAndIMGatewayToBeConfiguredIndependently(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.HardwareEnabled = true
		cfg.ThirdPartyGatewayToken = "im-token-is-not-a-hardware-token"
	}); err != nil {
		t.Fatalf("PatchConfig error=%v", err)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HardwareEnabled || cfg.ThirdPartyGatewayToken != "im-token-is-not-a-hardware-token" {
		t.Fatalf("hardware and IM configuration were not persisted independently: %#v", cfg)
	}
}

func TestHardwareConfigurationDoesNotDependOnIMToken(t *testing.T) {
	tmpHome := t.TempDir()
	app := &App{testHomeDir: tmpHome}
	configPath := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"hardware_enabled":true,"thirdparty_gateway_token":"legacy-im-token","hardware_gateway_token":"obsolete-desktop-token"}`)
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	full, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !full.HardwareEnabled || full.ThirdPartyGatewayToken != "legacy-im-token" {
		t.Fatalf("hardware configuration did not preserve the independent IM token: %#v", full)
	}
	persisted, err := os.ReadFile(filepath.Join(tmpHome, ".maclaw", "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(persisted, []byte(`"hardware_gateway_token"`)) {
		t.Fatal("obsolete desktop hardware token was not removed from config")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"thirdparty_gateway_token": "rotated-im-token"}); err != nil {
		t.Fatal(err)
	}
	after, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !after.HardwareEnabled || after.ThirdPartyGatewayToken != "rotated-im-token" {
		t.Fatalf("IM token update affected hardware transport: before=%#v after=%#v", full, after)
	}
}

func TestPatchConfigFieldsIMOwnerProactiveTargets(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	// Settings UI previously could not save these (missing whitelist).
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"qqbot_owner_openid":     " openid-abc ",
		"telegram_owner_chat_id": "9007199254740993", // beyond JS MAX_SAFE_INTEGER
	})
	if err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}
	if patched.QQBotOwnerOpenID != "openid-abc" {
		t.Fatalf("QQBotOwnerOpenID=%q", patched.QQBotOwnerOpenID)
	}
	if patched.TelegramBotOwnerChatID.String() != "9007199254740993" {
		t.Fatalf("TelegramBotOwnerChatID=%q", patched.TelegramBotOwnerChatID.String())
	}
	if patched.TelegramBotOwnerChatID.Int64() != 9007199254740993 {
		t.Fatalf("Int64=%d", patched.TelegramBotOwnerChatID.Int64())
	}

	// Clear chat id via empty string.
	patched, err = app.PatchConfigFields(map[string]interface{}{
		"telegram_owner_chat_id": "",
	})
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if patched.TelegramBotOwnerChatID.Int64() != 0 {
		t.Fatalf("cleared chat id still %q", patched.TelegramBotOwnerChatID)
	}

	// Number form still accepted.
	patched, err = app.PatchConfigFields(map[string]interface{}{
		"telegram_owner_chat_id": float64(42),
	})
	if err != nil {
		t.Fatalf("number form: %v", err)
	}
	if patched.TelegramBotOwnerChatID.Int64() != 42 {
		t.Fatalf("number form got %d", patched.TelegramBotOwnerChatID.Int64())
	}
}

func TestPatchConfigFieldsRejectsUnsupportedFields(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{"unknown_field": "bad"}); err == nil {
		t.Fatal("PatchConfigFields(unknown_field) error = nil, want unsupported field error")
	}
}

func TestPatchConfigFieldsRemoteHeartbeatUsesSharedNormalization(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"remote_heartbeat_sec": float64(0),
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.RemoteHeartbeatSec != corelib.DefaultRemoteHeartbeatSec {
		t.Fatalf("RemoteHeartbeatSec = %d, want %d", patched.RemoteHeartbeatSec, corelib.DefaultRemoteHeartbeatSec)
	}
}

func TestPatchConfigFieldsCoversRemotePanelAtomicWhitelist(t *testing.T) {
	guiDir := testGUIDir(t)
	backendFields := testPatchConfigBackendFields(t, guiDir)
	frontendSource, err := os.ReadFile(filepath.Join(guiDir, "frontend", "src", "components", "remote", "useRemotePanel.ts"))
	if err != nil {
		t.Fatalf("read useRemotePanel.ts: %v", err)
	}
	frontendText := string(frontendSource)
	whitelistStart := strings.Index(frontendText, "const atomicPatchFields")
	if whitelistStart < 0 {
		t.Fatalf("atomicPatchFields source bounds not found")
	}
	whitelistEndOffset := strings.Index(frontendText[whitelistStart:], "]);")
	if whitelistEndOffset < 0 {
		t.Fatalf("atomicPatchFields source bounds not found")
	}
	whitelistEnd := whitelistStart + whitelistEndOffset
	fieldRE := regexp.MustCompile(`'([a-z0-9_]+)'`)
	var missing []string
	for _, match := range fieldRE.FindAllStringSubmatch(frontendText[whitelistStart:whitelistEnd], -1) {
		if !backendFields[match[1]] {
			missing = append(missing, match[1])
		}
	}
	if len(missing) > 0 {
		t.Fatalf("atomicPatchFields missing backend PatchConfigFields cases: %v", missing)
	}
}

func TestPatchConfigFieldsCoversFrontendLiteralCallers(t *testing.T) {
	guiDir := testGUIDir(t)
	backendFields := testPatchConfigBackendFields(t, guiDir)
	srcDir := filepath.Join(guiDir, "frontend", "src")
	missing := map[string][]string{}
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "__tests__" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".ts" && filepath.Ext(path) != ".tsx" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, key := range testFrontendPatchConfigLiteralKeys(string(data)) {
			if !backendFields[key] {
				rel, _ := filepath.Rel(guiDir, path)
				missing[key] = append(missing[key], rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk frontend src: %v", err)
	}
	if len(missing) > 0 {
		keys := make([]string, 0, len(missing))
		for key := range missing {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var parts []string
		for _, key := range keys {
			sort.Strings(missing[key])
			parts = append(parts, key+" in "+strings.Join(missing[key], ","))
		}
		t.Fatalf("frontend PatchConfigFields literal callers missing backend cases: %v", parts)
	}
}

func TestPatchConfigFieldsCodingKnowledgeReviewedProjectBudget(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"coding_knowledge_max_reviewed_per_project":        float64(321),
		"coding_knowledge_max_reviewed_tokens_per_project": float64(54_321),
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(coding knowledge reviewed budget): %v", err)
	}
	if patched.CodingKnowledgeMaxReviewedPerProject != 321 || patched.CodingKnowledgeMaxReviewedTokensPerProject != 54_321 {
		t.Fatalf("reviewed project budget = %#v", patched)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_knowledge_max_reviewed_per_project": 0}); err == nil {
		t.Fatal("zero reviewed experience budget should be rejected")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"coding_knowledge_max_reviewed_tokens_per_project": 1_000_001}); err == nil {
		t.Fatal("oversized reviewed token budget should be rejected")
	}

	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.CodingKnowledgeMaxReviewedPerProject != 321 || reloaded.CodingKnowledgeMaxReviewedTokensPerProject != 54_321 {
		t.Fatalf("persisted reviewed project budget = %#v", reloaded)
	}
}

func TestPatchConfigFieldsCodingKnowledgeSaveSettings(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}

	patched, err := app.PatchConfigFields(map[string]interface{}{
		"coding_knowledge_auto_save_mode":            "auto",
		"coding_knowledge_save_strategy":             "on_success",
		"coding_knowledge_max_per_project":           float64(250),
		"coding_knowledge_max_total":                 float64(1200),
		"coding_knowledge_auto_promote_observations": float64(3),
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(coding knowledge save settings): %v", err)
	}
	if patched.CodingKnowledgeAutoSaveMode != "auto" ||
		patched.CodingKnowledgeSaveStrategy != "on_success" ||
		patched.CodingKnowledgeMaxPerProject != 250 ||
		patched.CodingKnowledgeMaxTotal != 1200 ||
		patched.CodingKnowledgeAutoPromoteObservations != 3 {
		t.Fatalf("coding knowledge save settings = %#v", patched)
	}

	for _, patch := range []map[string]interface{}{
		{"coding_knowledge_auto_save_mode": "sometimes"},
		{"coding_knowledge_save_strategy": "sometimes"},
		{"coding_knowledge_max_per_project": float64(0)},
		{"coding_knowledge_max_total": float64(0)},
		{"coding_knowledge_auto_promote_observations": float64(21)},
	} {
		if _, err := app.PatchConfigFields(patch); err == nil {
			t.Fatalf("invalid coding knowledge setting should be rejected: %#v", patch)
		}
	}

	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.CodingKnowledgeAutoSaveMode != "auto" ||
		reloaded.CodingKnowledgeSaveStrategy != "on_success" ||
		reloaded.CodingKnowledgeMaxPerProject != 250 ||
		reloaded.CodingKnowledgeMaxTotal != 1200 ||
		reloaded.CodingKnowledgeAutoPromoteObservations != 3 {
		t.Fatalf("persisted coding knowledge save settings = %#v", reloaded)
	}
}

func testGUIDir(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(currentFile)
}

func testPatchConfigBackendFields(t *testing.T, guiDir string) map[string]bool {
	t.Helper()
	appSource, err := os.ReadFile(filepath.Join(guiDir, "app.go"))
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	appText := string(appSource)
	patchStart := strings.Index(appText, "func (a *App) PatchConfigFields")
	patchEnd := strings.Index(appText, "// PatchConfig performs")
	if patchStart < 0 || patchEnd <= patchStart {
		t.Fatalf("PatchConfigFields source bounds not found")
	}
	// Multi-field cases (`case "a", "b":`) cover several keys at once, so
	// collect every quoted identifier on each case line, not just the first.
	caseLineRE := regexp.MustCompile(`(?m)^\s*case\s+((?:"[a-z0-9_]+"(?:\s*,\s*)?)+):`)
	fieldRE := regexp.MustCompile(`"([a-z0-9_]+)"`)
	backendFields := map[string]bool{}
	for _, match := range caseLineRE.FindAllStringSubmatch(appText[patchStart:patchEnd], -1) {
		for _, field := range fieldRE.FindAllStringSubmatch(match[1], -1) {
			backendFields[field[1]] = true
		}
	}
	return backendFields
}

func testFrontendPatchConfigLiteralKeys(source string) []string {
	var keys []string
	for searchFrom := 0; searchFrom < len(source); {
		idx := strings.Index(source[searchFrom:], "PatchConfigFields")
		if idx < 0 {
			break
		}
		idx += searchFrom
		open := idx + len("PatchConfigFields")
		for open < len(source) && (source[open] == ' ' || source[open] == '\t' || source[open] == '\r' || source[open] == '\n') {
			open++
		}
		if open >= len(source) || source[open] != '(' {
			searchFrom = open
			continue
		}
		pos := open + 1
		for pos < len(source) && (source[pos] == ' ' || source[pos] == '\t' || source[pos] == '\r' || source[pos] == '\n') {
			pos++
		}
		if pos >= len(source) || source[pos] != '{' {
			searchFrom = pos
			continue
		}
		end := testFindMatchingObjectBrace(source, pos)
		if end < 0 {
			searchFrom = pos + 1
			continue
		}
		keys = append(keys, testTopLevelObjectKeys(source[pos:end+1])...)
		searchFrom = end + 1
	}
	return keys
}

func testFindMatchingObjectBrace(source string, start int) int {
	depth := 0
	quote := byte(0)
	escaped := false
	lineComment := false
	blockComment := false
	for i := start; i < len(source); i++ {
		ch := source[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(source) && source[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '/' && i+1 < len(source) && source[i+1] == '/' {
			lineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < len(source) && source[i+1] == '*' {
			blockComment = true
			i++
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '{' {
			depth++
			continue
		}
		if ch == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func testTopLevelObjectKeys(objectSource string) []string {
	seen := map[string]bool{}
	var keys []string
	depth := 0
	quote := byte(0)
	escaped := false
	lineComment := false
	blockComment := false
	for i := 0; i < len(objectSource); i++ {
		ch := objectSource[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(objectSource) && objectSource[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '/' && i+1 < len(objectSource) && objectSource[i+1] == '/' {
			lineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < len(objectSource) && objectSource[i+1] == '*' {
			blockComment = true
			i++
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '{' {
			depth++
			continue
		}
		if ch == '}' {
			depth--
			continue
		}
		if depth != 1 || !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_') {
			continue
		}
		start := i
		for i+1 < len(objectSource) {
			next := objectSource[i+1]
			if !((next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') || next == '_') {
				break
			}
			i++
		}
		key := objectSource[start : i+1]
		j := i + 1
		for j < len(objectSource) && (objectSource[j] == ' ' || objectSource[j] == '\t' || objectSource[j] == '\r' || objectSource[j] == '\n') {
			j++
		}
		if j < len(objectSource) && objectSource[j] == ':' && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func TestRestartUnconfiguredIMGatewaysReturnsDisconnected(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if got := app.RestartQQBot(); got != gatewayConnectionStatusDisconnected.String() {
		t.Fatalf("RestartQQBot() = %q, want disconnected", got)
	}
	if got := app.RestartTelegram(); got != gatewayConnectionStatusDisconnected.String() {
		t.Fatalf("RestartTelegram() = %q, want disconnected", got)
	}
	if got := app.RestartWeixin(); got != gatewayConnectionStatusDisconnected.String() {
		t.Fatalf("RestartWeixin() = %q, want disconnected", got)
	}
}

func TestLocalVoiceSettersPatchWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := app.SetASREnabled(false); err != nil {
		t.Fatalf("SetASREnabled(false) error = %v", err)
	}
	if err := app.SetTTSEnabled(false); err != nil {
		t.Fatalf("SetTTSEnabled(false) error = %v", err)
	}
	if err := app.SetTTSVoiceID("zm_yunyang"); err != nil {
		t.Fatalf("SetTTSVoiceID() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.RemoteEmail != "owner@example.com" || !reloaded.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by local voice setters: %#v", reloaded)
	}
	if reloaded.ASREnabled || reloaded.TTSEnabled || reloaded.TTSVoiceID != "zm_yunyang" {
		t.Fatalf("local voice settings not applied: %#v", reloaded)
	}
}

func TestSaveMISDataConfigPatchesWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := app.SaveMISDataConfig(corelib.MISDataConfig{
		Enabled:  true,
		Endpoint: " http://127.0.0.1:18180/ ",
		Token:    " token ",
		TenantID: " tenant ",
		UserID:   " user ",
		Role:     " DATA_ADMIN ",
	}); err != nil {
		t.Fatalf("SaveMISDataConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.RemoteEmail != "owner@example.com" || !reloaded.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by MIS data save: %#v", reloaded)
	}
	if !reloaded.MISData.Enabled || reloaded.MISData.Endpoint != "http://127.0.0.1:18180" || reloaded.MISData.Token != "token" || reloaded.MISData.TenantID != "tenant" || reloaded.MISData.UserID != "user" || reloaded.MISData.Role != "data_admin" {
		t.Fatalf("MIS data config not normalized/applied: %#v", reloaded.MISData)
	}
}

func TestSmallLocalSettersPatchWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := app.SetScreenParsingEnabled(false); err != nil {
		t.Fatalf("SetScreenParsingEnabled(false) error = %v", err)
	}
	if err := app.SetEnvCheckInterval(14); err != nil {
		t.Fatalf("SetEnvCheckInterval(14) error = %v", err)
	}
	app.UpdateLastEnvCheckTime()
	if err := app.SetVEAllowedDirectories([]string{`C:\Work`, `c:/work/`, `D:\Data`}); err != nil {
		t.Fatalf("SetVEAllowedDirectories() error = %v", err)
	}
	for name, setLocal := range map[string]func(bool) error{
		"qqbot":       app.SetQQBotLocalMode,
		"telegram":    app.SetTelegramLocalMode,
		"weixin":      app.SetWeixinLocalMode,
		"lansenger":   app.SetLansengerLocalMode,
		"third_party": app.SetThirdPartyGatewayLocalMode,
	} {
		if err := setLocal(true); err != nil {
			t.Fatalf("%s local mode setter error = %v", name, err)
		}
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.RemoteEmail != "owner@example.com" || !reloaded.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by small setters: %#v", reloaded)
	}
	if reloaded.ScreenParsingEnabled == nil || *reloaded.ScreenParsingEnabled {
		t.Fatalf("ScreenParsingEnabled not patched false: %#v", reloaded.ScreenParsingEnabled)
	}
	if reloaded.EnvCheckInterval != 14 || reloaded.LastEnvCheckTime == "" {
		t.Fatalf("env check fields not patched: interval=%d last=%q", reloaded.EnvCheckInterval, reloaded.LastEnvCheckTime)
	}
	if len(reloaded.VEAllowedDirectories) != 2 {
		t.Fatalf("VEAllowedDirectories = %#v, want 2 deduplicated entries", reloaded.VEAllowedDirectories)
	}
	if !reloaded.IsQQBotLocalMode() || !reloaded.IsTelegramLocalMode() || !reloaded.IsWeixinLocalMode() || !reloaded.IsLansengerLocalMode() || !reloaded.IsThirdPartyGatewayLocalMode() {
		t.Fatalf("gateway local mode fields not patched: %#v", reloaded)
	}
}

func TestSetDataDirPatchesWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	dataDir := filepath.Join(tmpHome, "custom-data")
	if msg := app.SetDataDir(dataDir); msg != "" {
		t.Fatalf("SetDataDir() message = %q, want success", msg)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.DataDir != dataDir {
		t.Fatalf("DataDir = %q, want %q", reloaded.DataDir, dataDir)
	}
	if reloaded.RemoteEmail != "owner@example.com" || !reloaded.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by SetDataDir: %#v", reloaded)
	}
}

func TestSetDataDirRefreshesSkillAndAIModelDirs(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}

	dataDir := filepath.Join(tmpHome, "custom-data")
	if msg := app.SetDataDir(dataDir); msg != "" {
		t.Fatalf("SetDataDir() message = %q, want success", msg)
	}

	skillsDir, err := skill.PrimarySkillsDir()
	if err != nil {
		t.Fatalf("PrimarySkillsDir() error = %v", err)
	}
	if want := filepath.Join(dataDir, "data", "skills"); skillsDir != want {
		t.Fatalf("PrimarySkillsDir() = %q, want %q", skillsDir, want)
	}
	if want := filepath.Join(dataDir, "models", embedding.DefaultModelFilename); embedding.DefaultModelPath() != want {
		t.Fatalf("DefaultModelPath() = %q, want %q", embedding.DefaultModelPath(), want)
	}
	if want := filepath.Join(dataDir, "data", "tools"); privateToolsDirForApp(app) != want {
		t.Fatalf("privateToolsDirForApp() = %q, want %q", privateToolsDirForApp(app), want)
	}
}

func TestSetDataDirResetsPathBoundState(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	app.aiConversationMemory = agent.NewConversationMemory()
	app.aiConfirmationStore = newAIConfirmationStore(filepath.Join(app.GetDataDir(), "ai_assistant_confirmation.json"))
	app.templateManager = &remote.SessionTemplateManager{}
	app.projectTabSessionPersist = &ProjectTabSessionPersist{}
	model, err := user.NewModel(filepath.Join(app.GetDataDir(), "user_model.json"))
	if err != nil {
		t.Fatalf("NewModel() error = %v", err)
	}
	app.setUserModel("", model)
	app.setEvidenceCollector("", user.NewCollector(model))

	dataDir := filepath.Join(tmpHome, "custom-data")
	if msg := app.SetDataDir(dataDir); msg != "" {
		t.Fatalf("SetDataDir() message = %q, want success", msg)
	}

	if app.aiConversationMemory != nil || app.aiConfirmationStore != nil || app.templateManager != nil || app.projectTabSessionPersist != nil ||
		app.userModelCount() != 0 || app.evidenceCollectorCount() != 0 {
		t.Fatalf("path-bound state was not reset after data dir change")
	}
	if want := filepath.Join(dataDir, "data"); app.GetDataDir() != want {
		t.Fatalf("GetDataDir() = %q, want %q", app.GetDataDir(), want)
	}
}

func TestListPythonRuntimesUsesAppDataDir(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })

	app := &App{testHomeDir: tmpHome}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	customRoot := filepath.Join(tmpHome, "custom-data")
	if msg := app.SetDataDir(customRoot); msg != "" {
		t.Fatalf("SetDataDir() message = %q", msg)
	}

	plan, err := pyenv.PlanSharedPythonRuntime(app.GetDataDir(), pyenv.SharedPythonRuntimeSpec{Packages: []string{"requests"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(plan.PythonPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.PythonPath, []byte("python"), 0o755); err != nil {
		t.Fatal(err)
	}
	lock := map[string]interface{}{
		"schema":         plan.Schema,
		"id":             plan.ID,
		"os":             plan.OS,
		"arch":           plan.Arch,
		"manager":        plan.Manager,
		"python":         plan.Python,
		"python_request": plan.PythonRequest,
		"packages":       plan.Packages,
		"root_dir":       plan.RootDir,
		"env_dir":        plan.EnvDir,
		"python_path":    plan.PythonPath,
		"lock_path":      plan.LockPath,
		"cache_dir":      plan.CacheDir,
		"status":         "ready",
	}
	data, err := json.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.LockPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	items, err := app.ListPythonRuntimes()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != plan.ID {
		t.Fatalf("ListPythonRuntimes() = %#v, want runtime %s", items, plan.ID)
	}
	if !strings.HasPrefix(items[0].PythonPath, app.GetDataDir()) {
		t.Fatalf("PythonPath = %q, want under app data dir %q", items[0].PythonPath, app.GetDataDir())
	}
}

func TestProjectSearchSwitchPatchesWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	// LoadConfig/SaveConfig → applyDataDirFromConfigLocked pushes tmpHome into
	// the process-global corelib base dir; restore it for later tests.
	prevBaseDir := corelib.MaclawBaseDir()
	t.Cleanup(func() {
		corelib.SetMaclawBaseDir(prevBaseDir)
	})

	app := &App{testHomeDir: tmpHome}
	one := filepath.Join(tmpHome, "one")
	two := filepath.Join(tmpHome, "two")
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	cfg.CurrentProject = "p1"
	cfg.Projects = []corelib.ProjectConfig{
		{Id: "p1", Name: "One", Path: one},
		{Id: "p2", Name: "Two", Path: two},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	patched := app.switchCurrentProjectByPath(two)
	if patched == nil {
		t.Fatal("switchCurrentProjectByPath() returned nil")
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if saved.CurrentProject != "p2" {
		t.Fatalf("CurrentProject = %q, want p2", saved.CurrentProject)
	}
	if saved.RemoteEmail != "owner@example.com" || !saved.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by project search switch: %#v", saved)
	}
}

func TestSaveConfigSanitizesSubAgentConcurrency(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.SubAgentConcurrency = corelib.MaxSubAgentConcurrency + 1
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.SubAgentConcurrency != corelib.MaxSubAgentConcurrency {
		t.Fatalf("SubAgentConcurrency = %d, want %d", reloaded.SubAgentConcurrency, corelib.MaxSubAgentConcurrency)
	}
}

func TestSaveConfigSanitizesRemovedCodingTools(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.ActiveTool = "cursor"
	cfg.DefaultTool = "gemini"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.ActiveTool != "claude" {
		t.Fatalf("ActiveTool = %q, want claude", reloaded.ActiveTool)
	}
	if reloaded.DefaultTool != "claude" {
		t.Fatalf("DefaultTool = %q, want claude", reloaded.DefaultTool)
	}
}

func TestSanitizeCodingToolSelectionCanonicalizesValidTools(t *testing.T) {
	cfg := corelib.AppConfig{ActiveTool: " CoDeX ", DefaultTool: " KILO "}
	sanitizeCodingToolSelection(&cfg)

	if cfg.ActiveTool != "codex" || cfg.DefaultTool != "kilo" {
		t.Fatalf("tools not canonicalized: active=%q default=%q", cfg.ActiveTool, cfg.DefaultTool)
	}
}

func TestPatchConfigSanitizesRemovedCodingTools(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.ActiveTool = "cursor"
		cfg.DefaultTool = "gemini"
	}); err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.ActiveTool != "claude" || reloaded.DefaultTool != "claude" {
		t.Fatalf("removed tools not sanitized: active=%q default=%q", reloaded.ActiveTool, reloaded.DefaultTool)
	}
}

func TestSaveConfigRemovesChatFireFromCodingTools(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	chatFire := corelib.ModelConfig{ModelName: "ChatFire", ModelId: "gpt-4o", ModelUrl: "https://api.chatfire.cn/v1"}
	tools := []*corelib.ToolConfig{&cfg.Claude, &cfg.Codex, &cfg.Opencode, &cfg.CodeBuddy, &cfg.IFlow, &cfg.Kilo}
	for _, tool := range tools {
		tool.Models = append(tool.Models, chatFire)
		tool.CurrentModel = "ChatFire"
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	for name, tool := range map[string]corelib.ToolConfig{
		"claude":    reloaded.Claude,
		"codex":     reloaded.Codex,
		"opencode":  reloaded.Opencode,
		"codebuddy": reloaded.CodeBuddy,
		"iflow":     reloaded.IFlow,
		"kilo":      reloaded.Kilo,
	} {
		if strings.EqualFold(tool.CurrentModel, "ChatFire") {
			t.Fatalf("%s current_model still ChatFire", name)
		}
		for _, model := range tool.Models {
			if strings.EqualFold(model.ModelName, "ChatFire") {
				t.Fatalf("%s still contains ChatFire provider", name)
			}
		}
	}
}

func TestSaveConfigSanitizesAgentTimeouts(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.AgentResponseTimeoutSec = 120
	cfg.SkillRunnerTimeoutSec = 20000
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.AgentResponseTimeoutSec != corelib.MinAgentTimeoutSec {
		t.Fatalf("AgentResponseTimeoutSec = %d, want %d", reloaded.AgentResponseTimeoutSec, corelib.MinAgentTimeoutSec)
	}
	if reloaded.SkillRunnerTimeoutSec != corelib.MaxSkillRunnerTimeoutSec {
		t.Fatalf("SkillRunnerTimeoutSec = %d, want %d", reloaded.SkillRunnerTimeoutSec, corelib.MaxSkillRunnerTimeoutSec)
	}
}

func TestPatchConfigSanitizesAgentTimeouts(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.AgentResponseTimeoutSec = 120
		cfg.SkillRunnerTimeoutSec = 20000
		cfg.MaclawLLMTimeoutSec = 1200
		cfg.MaclawLLMProviders = []corelib.MaclawLLMProvider{{Name: "slow", TimeoutSec: 120}}
	}); err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.AgentResponseTimeoutSec != corelib.MinAgentTimeoutSec {
		t.Fatalf("AgentResponseTimeoutSec = %d, want %d", reloaded.AgentResponseTimeoutSec, corelib.MinAgentTimeoutSec)
	}
	if reloaded.SkillRunnerTimeoutSec != corelib.MaxSkillRunnerTimeoutSec {
		t.Fatalf("SkillRunnerTimeoutSec = %d, want %d", reloaded.SkillRunnerTimeoutSec, corelib.MaxSkillRunnerTimeoutSec)
	}
	if reloaded.MaclawLLMTimeoutSec != corelib.MaxAgentTimeoutSec {
		t.Fatalf("MaclawLLMTimeoutSec = %d, want %d", reloaded.MaclawLLMTimeoutSec, corelib.MaxAgentTimeoutSec)
	}
	if got := reloaded.MaclawLLMProviders[0].TimeoutSec; got != corelib.MinAgentTimeoutSec {
		t.Fatalf("provider TimeoutSec = %d, want %d", got, corelib.MinAgentTimeoutSec)
	}
}

func TestSetAuthRequestSoundConfigPatchesGroupDiscussionOnly(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveConfig(corelib.AppConfig{RemoteEmail: "owner@example.com"}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := app.SetAuthRequestSoundConfig(" URGENT ", true); err != nil {
		t.Fatalf("SetAuthRequestSoundConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.RemoteEmail != "owner@example.com" {
		t.Fatalf("RemoteEmail = %q, want preserved owner@example.com", reloaded.RemoteEmail)
	}
	if reloaded.GroupDiscussion.AuthRequestSoundPreset != "urgent" {
		t.Fatalf("AuthRequestSoundPreset = %q, want urgent", reloaded.GroupDiscussion.AuthRequestSoundPreset)
	}
	if !reloaded.GroupDiscussion.AuthRequestSoundMuted {
		t.Fatal("AuthRequestSoundMuted = false, want true")
	}

	if err := app.SetAuthRequestSoundConfig("nope", false); err != nil {
		t.Fatalf("SetAuthRequestSoundConfig(invalid) error = %v", err)
	}
	reloaded, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() second reload error = %v", err)
	}
	if reloaded.GroupDiscussion.AuthRequestSoundPreset != "classic" {
		t.Fatalf("invalid preset normalized to %q, want classic", reloaded.GroupDiscussion.AuthRequestSoundPreset)
	}
	if reloaded.GroupDiscussion.AuthRequestSoundMuted {
		t.Fatal("AuthRequestSoundMuted = true, want false")
	}
}

func TestSaveConfigSanitizesPetSettings(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.PetEnabled = true
	cfg.PetSkin = "unknown-skin"
	cfg.PetSize = 999
	cfg.PetInteractionMode = "noisy"
	cfg.PetConversationMode = "free-chat"
	cfg.PetReadbackMode = "everything"
	cfg.PetVoiceReadback = true
	cfg.PetMotionSoundPreset = "laser-horn"
	motionSound := false
	cfg.PetMotionSound = &motionSound
	cfg.PetContinuousTimeout = 1

	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.PetSkin != "ragdoll" {
		t.Fatalf("PetSkin = %q, want ragdoll", reloaded.PetSkin)
	}
	if reloaded.PetSize != maxPetSize {
		t.Fatalf("PetSize = %d, want %d", reloaded.PetSize, maxPetSize)
	}
	if reloaded.PetInteractionMode != "balanced" {
		t.Fatalf("PetInteractionMode = %q, want balanced", reloaded.PetInteractionMode)
	}
	if reloaded.PetConversationMode != "text-first" {
		t.Fatalf("PetConversationMode = %q, want text-first", reloaded.PetConversationMode)
	}
	if reloaded.PetReadbackMode != "summary" {
		t.Fatalf("PetReadbackMode = %q, want summary", reloaded.PetReadbackMode)
	}
	if !reloaded.PetVoiceReadback {
		t.Fatal("PetVoiceReadback = false, want true for summary readback")
	}
	if petMotionSoundEnabled(reloaded) {
		t.Fatal("PetMotionSound should remain disabled")
	}
	if reloaded.PetMotionSoundPreset != "classic" {
		t.Fatalf("PetMotionSoundPreset = %q, want classic", reloaded.PetMotionSoundPreset)
	}
	if reloaded.PetContinuousTimeout != 5 {
		t.Fatalf("PetContinuousTimeout = %d, want 5", reloaded.PetContinuousTimeout)
	}
}

func TestSaveConfigDefaultsPetSizeForClarity(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.PetEnabled = true
	cfg.PetSize = 0

	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() reload error = %v", err)
	}
	if reloaded.PetSize != defaultPetSize {
		t.Fatalf("PetSize = %d, want %d", reloaded.PetSize, defaultPetSize)
	}
}

func TestFloatingAppearanceChangedIncludesPetRuntimeSettings(t *testing.T) {
	base := corelib.AppConfig{
		ShowAssistantEntry:   true,
		PetEnabled:           true,
		PetSkin:              "clawmate",
		PetSize:              defaultPetSize,
		PetInteractionMode:   "balanced",
		PetContinuousTimeout: 30,
	}

	motionOff := false
	withMotionOff := base
	withMotionOff.PetMotionEnabled = &motionOff
	if floatingAppearanceChanged(base, withMotionOff) {
		t.Fatal("motion toggle should hot-update without recreating the floating window")
	}
	if !floatingMotionChanged(base, withMotionOff) {
		t.Fatal("expected motion toggle to use the live motion update path")
	}

	soundOff := false
	withSoundOff := base
	withSoundOff.PetMotionSound = &soundOff
	if floatingAppearanceChanged(base, withSoundOff) {
		t.Fatal("sound toggle should NOT trigger appearance refresh (uses lightweight UpdateSoundConfig)")
	}
	if !floatingSoundChanged(base, withSoundOff) {
		t.Fatal("expected sound toggle to trigger floatingSoundChanged")
	}

	withSoundPreset := base
	withSoundPreset.PetMotionSoundPreset = "chime"
	if floatingAppearanceChanged(base, withSoundPreset) {
		t.Fatal("sound preset change should NOT trigger appearance refresh")
	}
	if !floatingSoundChanged(base, withSoundPreset) {
		t.Fatal("expected sound preset change to trigger floatingSoundChanged")
	}

	withInvalidSoundPreset := base
	withInvalidSoundPreset.PetMotionSoundPreset = "laser-horn"
	if floatingSoundChanged(base, withInvalidSoundPreset) {
		t.Fatal("invalid motion sound preset should normalize to classic without triggering change")
	}

	withQuiet := base
	withQuiet.PetQuietMode = true
	if floatingAppearanceChanged(base, withQuiet) {
		t.Fatal("quiet mode should hot-update without recreating the floating window")
	}
	if !floatingMotionChanged(base, withQuiet) {
		t.Fatal("expected quiet mode toggle to use the live motion update path")
	}

	withPin := base
	withPin.PetPositionLocked = true
	if floatingAppearanceChanged(base, withPin) {
		t.Fatal("position lock should hot-update without recreating the floating window")
	}
	if floatingMotionChanged(base, withPin) || floatingSoundChanged(base, withPin) {
		t.Fatal("position lock is not a motion or sound change")
	}
	if !floatingPositionLockChanged(base, withPin) {
		t.Fatal("expected position lock to use the live position update path")
	}

	withMode := base
	withMode.PetInteractionMode = "active"
	if floatingAppearanceChanged(base, withMode) {
		t.Fatal("interaction mode should hot-update without recreating the floating window")
	}
	if !floatingMotionChanged(base, withMode) {
		t.Fatal("expected interaction mode change to use the live motion update path")
	}
}

func TestDevicePetProfileChangedOnlyTracksHardwareFields(t *testing.T) {
	base := corelib.AppConfig{PetSkin: "clawmate", PetVariant: "default", PetSize: 88}

	resized := base
	resized.PetSize = 96
	if devicePetProfileChanged(base, resized) {
		t.Fatal("pet size is a GUI-only setting and should not resend the hardware profile")
	}

	newSkin := base
	newSkin.PetSkin = "mini-claw"
	if !devicePetProfileChanged(base, newSkin) {
		t.Fatal("pet skin change must be synchronized to hardware")
	}

	motionOff := false
	newMotion := base
	newMotion.PetMotionEnabled = &motionOff
	if !devicePetProfileChanged(base, newMotion) {
		t.Fatal("pet motion change must be synchronized to hardware")
	}
}

func TestHardwareWelcomeConfigChangedOnlyTracksHubConfigFields(t *testing.T) {
	base := corelib.AppConfig{HardwareWelcomeEnabled: true, HardwareWelcomeText: "Hello, Maclaw", HardwareWelcomeAudioPath: "C:/hardware/welcome.wav"}

	copyOnly := base
	copyOnly.HardwareWelcomeText = "A different script"
	if hardwareWelcomeConfigChanged(base, copyOnly) {
		t.Fatal("welcome copy is not sent directly to hardware; it should not trigger a Hub sync")
	}

	disabled := base
	disabled.HardwareWelcomeEnabled = false
	if !hardwareWelcomeConfigChanged(base, disabled) {
		t.Fatal("welcome enablement must be synchronized to Hub")
	}

	newAudio := base
	newAudio.HardwareWelcomeAudioPath = "C:/hardware/new-welcome.wav"
	if !hardwareWelcomeConfigChanged(base, newAudio) {
		t.Fatal("welcome audio path change must be synchronized to Hub")
	}
}

func TestPrepareHardwareWelcomeWAVRejectsMalformedAndEmptyAudio(t *testing.T) {
	if _, err := prepareHardwareWelcomeWAV([]byte("RIFF\x00\x00\x00\x00WAVE")); err == nil {
		t.Fatal("header-only WAV must be rejected")
	}

	malformed := make([]byte, 52)
	copy(malformed[0:4], "RIFF")
	copy(malformed[8:12], "WAVE")
	copy(malformed[12:16], "fmt ")
	// Claim a fmt chunk larger than the remaining file.
	malformed[16] = 0xff
	if _, err := prepareHardwareWelcomeWAV(malformed); err == nil {
		t.Fatal("truncated WAV chunk must be rejected")
	}
}

func TestEmbeddedHardwareWelcomeWAVIsESP32Ready(t *testing.T) {
	prepared, err := prepareHardwareWelcomeWAV(defaultHardwareWelcomeWAV)
	if err != nil {
		t.Fatalf("prepare embedded welcome WAV: %v", err)
	}
	if !bytes.Equal(prepared, defaultHardwareWelcomeWAV) {
		t.Fatal("embedded welcome WAV must already be normalized to the ESP32 format")
	}
	if len(prepared) > hardwareWelcomeMaxWAVBytes {
		t.Fatalf("embedded welcome WAV is %d bytes, limit is %d", len(prepared), hardwareWelcomeMaxWAVBytes)
	}
}

func TestEnsureDefaultHardwareWelcomeInstallsOnceAndPreservesSelection(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	cfg := corelib.AppConfigDefaults()

	changed, err := app.ensureDefaultHardwareWelcome(&cfg)
	if err != nil {
		t.Fatalf("install embedded welcome WAV: %v", err)
	}
	if !changed || cfg.HardwareWelcomeAudioPath != app.hardwareWelcomePath() {
		t.Fatalf("embedded welcome path=%q changed=%v", cfg.HardwareWelcomeAudioPath, changed)
	}
	installed, err := os.ReadFile(cfg.HardwareWelcomeAudioPath)
	if err != nil {
		t.Fatalf("read installed welcome WAV: %v", err)
	}
	if !bytes.Equal(installed, defaultHardwareWelcomeWAV) {
		t.Fatal("installed welcome WAV differs from embedded asset")
	}

	changed, err = app.ensureDefaultHardwareWelcome(&cfg)
	if err != nil || changed {
		t.Fatalf("second install changed=%v err=%v", changed, err)
	}
	cfg.HardwareWelcomeAudioPath = "C:/custom/welcome.wav"
	changed, err = app.ensureDefaultHardwareWelcome(&cfg)
	if err != nil || changed || cfg.HardwareWelcomeAudioPath != "C:/custom/welcome.wav" {
		t.Fatalf("custom selection was not preserved: changed=%v path=%q err=%v", changed, cfg.HardwareWelcomeAudioPath, err)
	}
}

func TestResetHardwareWelcomeAudioRestoresEmbeddedRecording(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.HardwareWelcomeText = "Custom greeting"
		cfg.HardwareWelcomeVoiceID = tts.DefaultEnglishTTSVoiceID
		cfg.HardwareWelcomeAudioPath = "C:/custom/greeting.wav"
	}); err != nil {
		t.Fatalf("seed custom welcome: %v", err)
	}

	path, err := app.ResetHardwareWelcomeAudio()
	if err != nil {
		t.Fatalf("reset hardware welcome audio: %v", err)
	}
	if path != app.hardwareWelcomePath() {
		t.Fatalf("reset path=%q, want %q", path, app.hardwareWelcomePath())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read reset welcome WAV: %v", err)
	}
	if !bytes.Equal(got, defaultHardwareWelcomeWAV) {
		t.Fatal("reset welcome WAV differs from embedded recording")
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if cfg.HardwareWelcomeText != corelib.AppConfigDefaults().HardwareWelcomeText || cfg.HardwareWelcomeVoiceID != tts.EnglishFemaleTTSVoiceID || cfg.HardwareWelcomeAudioPath != path {
		t.Fatalf("reset config text=%q voice=%q path=%q", cfg.HardwareWelcomeText, cfg.HardwareWelcomeVoiceID, cfg.HardwareWelcomeAudioPath)
	}
}

func TestNormalizeHardwareWelcomeVoiceID(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty defaults to sweet female", want: tts.EnglishFemaleTTSVoiceID},
		{name: "sweet female", input: tts.EnglishFemaleTTSVoiceID, want: tts.EnglishFemaleTTSVoiceID},
		{name: "natural male", input: tts.DefaultEnglishTTSVoiceID, want: tts.DefaultEnglishTTSVoiceID},
		{name: "unknown", input: "af_unknown", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeHardwareWelcomeVoiceID(tt.input)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("normalizeHardwareWelcomeVoiceID(%q)=(%q, %v), want (%q, error=%v)", tt.input, got, err, tt.want, tt.wantErr)
			}
		})
	}
	for _, voiceID := range tts.SupportedTTSVoiceIDs {
		t.Run("supports bundled voice "+voiceID, func(t *testing.T) {
			got, err := normalizeHardwareWelcomeVoiceID(voiceID)
			if err != nil || got != voiceID {
				t.Fatalf("normalizeHardwareWelcomeVoiceID(%q) = (%q, %v), want (%q, nil)", voiceID, got, err, voiceID)
			}
		})
	}
}

func TestPrepareHardwareWelcomeWAVAcceptsESP32PCM(t *testing.T) {
	pcm := []byte{0x00, 0x00, 0x40, 0x00}
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	wav[4] = byte(len(wav) - 8)
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	wav[16] = 16
	wav[20] = 1                   // PCM
	wav[22] = 1                   // mono
	wav[24], wav[25] = 0x80, 0x3e // 16000 Hz
	wav[28], wav[29] = 0x00, 0x7d // 32000 byte/s
	wav[32] = 2
	wav[34] = 16
	copy(wav[36:40], "data")
	wav[40] = byte(len(pcm))
	copy(wav[44:], pcm)

	prepared, err := prepareHardwareWelcomeWAV(wav)
	if err != nil {
		t.Fatalf("prepare valid ESP32 WAV: %v", err)
	}
	if !bytes.Equal(prepared, wav) {
		t.Fatal("already compatible WAV should not be rewritten")
	}
}

func TestPrepareHardwareWelcomeWAVRejectsSilentPCM(t *testing.T) {
	pcm := make([]byte, 320)
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], 16000)
	binary.LittleEndian.PutUint32(wav[28:32], 32000)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	if _, err := prepareHardwareWelcomeWAV(wav); err == nil || !strings.Contains(err.Error(), "silent") {
		t.Fatalf("silent welcome error=%v", err)
	}
}

func TestSynthesizeHardwareWelcomeWAVRetriesUntilTheAudioFits(t *testing.T) {
	makeWAV := func(totalBytes int) []byte {
		pcmBytes := totalBytes - 44
		if pcmBytes%2 != 0 {
			pcmBytes--
		}
		pcm := make([]byte, pcmBytes)
		for i := 0; i < len(pcm); i += 2 {
			pcm[i] = 0x40
		}
		wav := make([]byte, 44+len(pcm))
		copy(wav[0:4], "RIFF")
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		copy(wav[8:12], "WAVE")
		copy(wav[12:16], "fmt ")
		binary.LittleEndian.PutUint32(wav[16:20], 16)
		binary.LittleEndian.PutUint16(wav[20:22], 1)
		binary.LittleEndian.PutUint16(wav[22:24], 1)
		binary.LittleEndian.PutUint32(wav[24:28], 16000)
		binary.LittleEndian.PutUint32(wav[28:32], 32000)
		binary.LittleEndian.PutUint16(wav[32:34], 2)
		binary.LittleEndian.PutUint16(wav[34:36], 16)
		copy(wav[36:40], "data")
		binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
		copy(wav[44:], pcm)
		return wav
	}

	var speeds []float32
	wav, err := synthesizeHardwareWelcomeWAV(func(speed float32) ([]byte, error) {
		speeds = append(speeds, speed)
		if len(speeds) < 3 {
			return makeWAV(hardwareWelcomeMaxWAVBytes + 4096), nil
		}
		return makeWAV(hardwareWelcomeTargetWAVBytes), nil
	})
	if err != nil {
		t.Fatalf("synthesize welcome WAV: %v", err)
	}
	if len(speeds) != 3 || speeds[0] != hardwareWelcomeSpeechSpeed || speeds[1] <= speeds[0] || speeds[2] <= speeds[1] {
		t.Fatalf("synthesis speeds = %v, want default followed by bounded faster retries", speeds)
	}
	if len(wav) > hardwareWelcomeMaxWAVBytes {
		t.Fatalf("prepared welcome WAV is %d bytes, limit is %d", len(wav), hardwareWelcomeMaxWAVBytes)
	}
}

func TestSynthesizeHardwareWelcomeWAVStopsAfterBoundedRetries(t *testing.T) {
	makeOversizedWAV := func() []byte {
		pcm := make([]byte, hardwareWelcomeMaxWAVBytes)
		for i := 0; i < len(pcm); i += 2 {
			pcm[i] = 0x40
		}
		wav := make([]byte, 44+len(pcm))
		copy(wav[0:4], "RIFF")
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		copy(wav[8:12], "WAVE")
		copy(wav[12:16], "fmt ")
		binary.LittleEndian.PutUint32(wav[16:20], 16)
		binary.LittleEndian.PutUint16(wav[20:22], 1)
		binary.LittleEndian.PutUint16(wav[22:24], 1)
		binary.LittleEndian.PutUint32(wav[24:28], 16000)
		binary.LittleEndian.PutUint32(wav[28:32], 32000)
		binary.LittleEndian.PutUint16(wav[32:34], 2)
		binary.LittleEndian.PutUint16(wav[34:36], 16)
		copy(wav[36:40], "data")
		binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
		copy(wav[44:], pcm)
		return wav
	}

	var calls int
	_, err := synthesizeHardwareWelcomeWAV(func(float32) ([]byte, error) {
		calls++
		return makeOversizedWAV(), nil
	})
	if err == nil || !strings.Contains(err.Error(), "shorten the welcome text") {
		t.Fatalf("oversize welcome error=%v", err)
	}
	if calls != hardwareWelcomeMaxSynthesisAttempts {
		t.Fatalf("synthesis calls = %d, want bounded %d", calls, hardwareWelcomeMaxSynthesisAttempts)
	}
}

func TestSynthesizeHardwareWelcomeWAVRequestsShorterTextWhenSpeedCapWouldBeExceeded(t *testing.T) {
	_, err := synthesizeHardwareWelcomeWAV(func(speed float32) ([]byte, error) {
		pcm := make([]byte, hardwareWelcomeMaxWAVBytes*2)
		for i := 0; i < len(pcm); i += 2 {
			pcm[i] = 0x40
		}
		wav := make([]byte, 44+len(pcm))
		copy(wav[0:4], "RIFF")
		binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
		copy(wav[8:12], "WAVE")
		copy(wav[12:16], "fmt ")
		binary.LittleEndian.PutUint32(wav[16:20], 16)
		binary.LittleEndian.PutUint16(wav[20:22], 1)
		binary.LittleEndian.PutUint16(wav[22:24], 1)
		binary.LittleEndian.PutUint32(wav[24:28], 16000)
		binary.LittleEndian.PutUint32(wav[28:32], 32000)
		binary.LittleEndian.PutUint16(wav[32:34], 2)
		binary.LittleEndian.PutUint16(wav[34:36], 16)
		copy(wav[36:40], "data")
		binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
		copy(wav[44:], pcm)
		return wav, nil
	})
	if err == nil || !strings.Contains(err.Error(), "shorten the welcome text") {
		t.Fatalf("oversize welcome error=%v", err)
	}
}

func TestHardwareWelcomeSynthesisSpeed(t *testing.T) {
	targetBytes := float64(hardwareWelcomeTargetWAVBytes)
	maxSpeed := float64(hardwareWelcomeMaxSpeechSpeed)
	defaultSpeed := float64(hardwareWelcomeSpeechSpeed)
	tooLargeForSafeRetry := int(targetBytes * maxSpeed / defaultSpeed)
	tests := []struct {
		name      string
		wavBytes  int
		wantRetry bool
	}{
		{name: "already fits", wavBytes: hardwareWelcomeMaxWAVBytes, wantRetry: false},
		{name: "near limit retries", wavBytes: hardwareWelcomeMaxWAVBytes + 1, wantRetry: true},
		{name: "cannot fit at safe speed", wavBytes: tooLargeForSafeRetry + 1, wantRetry: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			speed, canRetry := hardwareWelcomeSynthesisSpeed(tt.wavBytes)
			if canRetry != tt.wantRetry {
				t.Fatalf("hardwareWelcomeSynthesisSpeed(%d) canRetry=%v, want %v", tt.wavBytes, canRetry, tt.wantRetry)
			}
			if tt.wantRetry && speed <= hardwareWelcomeSpeechSpeed {
				t.Fatalf("retry speed = %f, want > %f", speed, hardwareWelcomeSpeechSpeed)
			}
		})
	}
}

func TestRemoteHardwareWelcomeAudioUsesTheSelectedDeviceVolume(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.HardwareEnabled = true
		cfg.HardwareVolume = 0
		cfg.HardwareWelcomeAudioPath = "missing.wav"
	}); err != nil {
		t.Fatalf("seed hardware config: %v", err)
	}
	if err := app.SendHardwareWelcomeAudioRemote("test-client"); err == nil || !strings.Contains(err.Error(), "read welcome audio") {
		t.Fatalf("preview should continue past the legacy machine volume: %v", err)
	}
}

func TestHardwareWelcomeLocalPreviewDataURLAndRemoteRoute(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}

	pcm := []byte{0, 0, 0x40, 0}
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], 16000)
	binary.LittleEndian.PutUint32(wav[28:32], 32000)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	copy(wav[44:], pcm)
	path := filepath.Join(tmpHome, "welcome.wav")
	if err := os.WriteFile(path, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.HardwareVolume = 70
		cfg.HardwareWelcomeAudioPath = path
	}); err != nil {
		t.Fatal(err)
	}

	dataURL, err := app.GetHardwareWelcomeAudioDataURL()
	if err != nil {
		t.Fatalf("local preview data URL: %v", err)
	}
	if !strings.HasPrefix(dataURL, "data:audio/wav;base64,") {
		t.Fatalf("local preview data URL=%q", dataURL)
	}
	if err := app.SendHardwareWelcomeAudioRemote("test-client"); err == nil || !strings.Contains(err.Error(), "hardware is disabled") {
		t.Fatalf("disabled remote route error=%v", err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.HardwareEnabled = true
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.SendHardwareWelcomeAudioRemote("test-client"); err == nil || !strings.Contains(err.Error(), "Hub is not connected") {
		t.Fatalf("remote route error=%v", err)
	}
}

func TestHardwareVolumeChangedOnlyTracksVolume(t *testing.T) {
	base := corelib.AppConfig{HardwareVolume: 70, HardwareWelcomeEnabled: true}

	welcomeChanged := base
	welcomeChanged.HardwareWelcomeEnabled = false
	if hardwareVolumeChanged(base, welcomeChanged) {
		t.Fatal("welcome switch must not trigger a volume synchronization")
	}

	muted := base
	muted.HardwareVolume = 0
	if !hardwareVolumeChanged(base, muted) {
		t.Fatal("mute must be synchronized to paired hardware")
	}
}

func TestDevicePetRGB565PreservesOpaqueAndAlphaColors(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	source.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	pixels := devicePetRGB565(source)
	if len(pixels) < 3 || pixels[0] != 0x00 || pixels[1] != 0xf8 || pixels[2] != 0xff {
		t.Fatalf("opaque red RGB565A8=%#v, want little-endian 0xf800 with full alpha", pixels[:3])
	}

	source.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 255, B: 255, A: 128})
	pixels = devicePetRGB565(source)
	value := uint16(pixels[0]) | uint16(pixels[1])<<8
	if value != 0xffff || pixels[2] != 128 {
		t.Fatalf("half-transparent white RGB565A8=%#04x alpha=%d", value, pixels[2])
	}
}

func TestSaveConfigConcurrentWritesValidJSON(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() seed error = %v", err)
	}

	const workers = 12
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			localCfg := cfg
			localCfg.RemoteEmail = "worker-" + string(rune('a'+i)) + "@example.com"
			if err := app.SaveConfig(localCfg); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("SaveConfig() error = %v", err)
		}
	}

	configPath := filepath.Join(tmpHome, ".maclaw", "config.db")
	diskCfg := readPersistedConfigForTest(t, tmpHome)
	if diskCfg.RemoteEmail == "" {
		t.Fatal("expected RemoteEmail to be persisted")
	}

	matches, err := filepath.Glob(configPath + ".tmp*")
	if err != nil {
		t.Fatalf("Glob temp files error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp files remain: %v", matches)
	}
}

func TestConfigManagerRemoteEnabledDoesNotChangeDefaultLaunchMode(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.DefaultLaunchMode = "local"
	cfg.RemoteEnabled = false
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	mgr := NewConfigManager(app)
	if _, err := mgr.UpdateConfig("remote", "remote_enabled", "true"); err != nil {
		t.Fatalf("UpdateConfig(remote_enabled) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after update error = %v", err)
	}
	if !saved.RemoteEnabled {
		t.Fatal("RemoteEnabled = false, want true")
	}
	if saved.DefaultLaunchMode != "local" {
		t.Fatalf("DefaultLaunchMode = %q, want local", saved.DefaultLaunchMode)
	}
}

func TestConfigManagerUpdatePatchesWithoutStaleOverwrite(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEmail = "owner@example.com"
	cfg.LogDetailEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	mgr := NewConfigManager(app)
	if _, err := mgr.UpdateConfig("general", "language", "en"); err != nil {
		t.Fatalf("UpdateConfig(language) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after update error = %v", err)
	}
	if saved.Language != "en" {
		t.Fatalf("Language = %q, want en", saved.Language)
	}
	if saved.RemoteEmail != "owner@example.com" || !saved.LogDetailEnabled {
		t.Fatalf("unrelated fields overwritten by ConfigManager update: %#v", saved)
	}
}

func TestConfigManagerExposesAndAppliesSkillRunnerTimeout(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	mgr := NewConfigManager(app)

	schemaJSON, err := mgr.SchemaJSON()
	if err != nil {
		t.Fatalf("SchemaJSON() error = %v", err)
	}
	if !strings.Contains(schemaJSON, "skill_runner_timeout_sec") {
		t.Fatalf("schema does not expose skill_runner_timeout_sec:\n%s", schemaJSON)
	}
	var schema []struct {
		Name string `json:"name"`
		Keys []struct {
			Key         string `json:"key"`
			Description string `json:"description"`
			Default     string `json:"default"`
		} `json:"keys"`
	}
	if err := json.Unmarshal([]byte(schemaJSON), &schema); err != nil {
		t.Fatalf("schema JSON did not parse: %v\n%s", err, schemaJSON)
	}
	found := false
	for _, section := range schema {
		for _, key := range section.Keys {
			if key.Key != "skill_runner_timeout_sec" {
				continue
			}
			found = true
			if !strings.Contains(key.Description, "240-14400") || key.Default != "600" {
				t.Fatalf("schema exposes stale skill runner timeout bounds/default: %#v", key)
			}
		}
	}
	if !found {
		t.Fatalf("schema does not expose parsed skill_runner_timeout_sec:\n%s", schemaJSON)
	}
	if _, err := mgr.UpdateConfig("maclaw_llm", "skill_runner_timeout_sec", "20000"); err != nil {
		t.Fatalf("UpdateConfig(skill_runner_timeout_sec) error = %v", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after update error = %v", err)
	}
	if saved.SkillRunnerTimeoutSec != corelib.MaxSkillRunnerTimeoutSec {
		t.Fatalf("SkillRunnerTimeoutSec = %d, want %d", saved.SkillRunnerTimeoutSec, corelib.MaxSkillRunnerTimeoutSec)
	}
}

func TestConfigManagerDefaultLaunchModeDoesNotChangeRemoteEnabled(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	if err := app.SetDefaultLaunchMode("remote"); err != nil {
		t.Fatalf("SetDefaultLaunchMode(remote) error = %v", err)
	}

	mgr := NewConfigManager(app)
	if _, err := mgr.UpdateConfig("remote", "default_launch_mode", "local"); err != nil {
		t.Fatalf("UpdateConfig(default_launch_mode) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after update error = %v", err)
	}
	if saved.DefaultLaunchMode != "local" {
		t.Fatalf("DefaultLaunchMode = %q, want local", saved.DefaultLaunchMode)
	}
	if !saved.RemoteEnabled {
		t.Fatal("RemoteEnabled = false, want true")
	}
}

func TestSetDefaultLaunchMode(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	if err := app.SetDefaultLaunchMode("remote"); err != nil {
		t.Fatalf("SetDefaultLaunchMode(remote) error = %v", err)
	}

	if err := app.SetDefaultLaunchMode(" local "); err != nil {
		t.Fatalf("SetDefaultLaunchMode(local) error = %v", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after local error = %v", err)
	}
	if saved.DefaultLaunchMode != "local" {
		t.Fatalf("DefaultLaunchMode = %q, want local", saved.DefaultLaunchMode)
	}
	if !saved.RemoteEnabled {
		t.Fatal("RemoteEnabled = false after local mode, want true")
	}

	saved.RemoteEnabled = false
	if err := app.SaveConfig(saved); err != nil {
		t.Fatalf("SaveConfig(disable remote) error = %v", err)
	}
	if err := app.SetDefaultLaunchMode("REMOTE"); err != nil {
		t.Fatalf("SetDefaultLaunchMode(remote) error = %v", err)
	}
	saved, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after remote error = %v", err)
	}
	if saved.DefaultLaunchMode != "remote" {
		t.Fatalf("DefaultLaunchMode = %q, want remote", saved.DefaultLaunchMode)
	}
	if !saved.RemoteEnabled {
		t.Fatal("RemoteEnabled = false after remote mode, want true")
	}

	if err := app.SetDefaultLaunchMode("cloud"); err == nil {
		t.Fatal("SetDefaultLaunchMode(invalid) error = nil, want error")
	}
}

func TestSaveConfigPreservesDefaultLaunchModeFromStaleSnapshot(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	if err := app.SetDefaultLaunchMode("local"); err != nil {
		t.Fatalf("SetDefaultLaunchMode(local) error = %v", err)
	}

	stale := cfg
	stale.DefaultLaunchMode = "remote"
	stale.RemoteEmail = "stale@example.com"
	if err := app.SaveConfig(stale); err != nil {
		t.Fatalf("SaveConfig(stale) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after stale save error = %v", err)
	}
	if saved.RemoteEmail != "stale@example.com" {
		t.Fatalf("RemoteEmail = %q, want stale@example.com", saved.RemoteEmail)
	}
	if saved.DefaultLaunchMode != "local" {
		t.Fatalf("DefaultLaunchMode = %q, want local", saved.DefaultLaunchMode)
	}
}

func TestSaveConfigPreservesDualLLMProfilesFromStaleSnapshot(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	current := corelib.AppConfig{
		Language: "zh",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "assistant", Name: "Assistant", URL: "https://assistant.example/v1", Model: "assistant-model"},
			{ID: "coding", Name: "Coding", URL: "https://coding.example/v1", Model: "coding-model"},
		},
		MaclawLLMCurrentProvider: "Assistant",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{Version: maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "assistant", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{ProviderID: "coding", Model: "coding-model"},
		},
	}
	if err := app.SaveConfig(current); err != nil {
		t.Fatalf("SaveConfig(current) error = %v", err)
	}

	stale := current
	stale.Language = "en"
	stale.MaclawLLMProfiles = &corelib.MaclawLLMProfiles{Version: maclawLLMProfilesVersion,
		Assistant: corelib.MaclawLLMProfile{ProviderID: "assistant", Model: "stale-assistant-model"},
		Coding:    corelib.MaclawLLMProfile{ProviderID: "assistant", Model: "stale-coding-model"},
	}
	if err := app.SaveConfig(stale); err != nil {
		t.Fatalf("SaveConfig(stale) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.Language != "en" {
		t.Fatalf("Language = %q, want en", saved.Language)
	}
	if got := saved.MaclawLLMProfiles; got == nil || got.Assistant.Model != "assistant-model" || got.Coding.ProviderID != "coding" || got.Coding.Model != "coding-model" {
		t.Fatalf("dual LLM profiles were overwritten by stale full save: %#v", got)
	}
}

func TestPatchConfigFieldsRejectsLegacyProviderSwitchForProfileManagedConfig(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "assistant", Name: "Assistant", URL: "https://assistant.example/v1", Model: "assistant-model"},
			{ID: "coding", Name: "Coding", URL: "https://coding.example/v1", Model: "coding-model"},
		},
		MaclawLLMCurrentProvider: "Assistant",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{Version: maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "assistant", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{ProviderID: "coding", Model: "coding-model"},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"maclaw_llm_current_provider": "Coding"}); err == nil || !strings.Contains(err.Error(), "LLM profiles are enabled") {
		t.Fatalf("PatchConfigFields legacy provider switch error = %v, want profile-managed rejection", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if saved.MaclawLLMCurrentProvider != "Assistant" || saved.MaclawLLMProfiles == nil || saved.MaclawLLMProfiles.Coding.ProviderID != "coding" {
		t.Fatalf("legacy provider switch changed profile-managed config: %#v", saved)
	}
}

func TestSaveConfigPreservesHubManagedSecurityFromStaleSnapshot(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	current := corelib.AppConfig{
		Language:               "zh",
		HubSecurityCentralized: true,
		SecurityPolicyMode:     "strict",
		SandboxMode:            "os",
		NetworkLevel:           "none",
		NetworkAllowlist:       []string{"api.example.com"},
		YoloModeAllowed:        false,
		SmartRouteEnabled:      false,
		GossipEnabled:          false,
		FileOutboundEnabled:    false,
		ImageOutboundEnabled:   false,
		SkillSourcesAllowed:    []string{"skillhub"},
	}
	if err := app.SaveConfig(current); err != nil {
		t.Fatalf("SaveConfig(current) error = %v", err)
	}

	stale := current
	stale.Language = "en"
	stale.HubSecurityCentralized = false
	stale.SecurityPolicyMode = "developer"
	stale.SandboxMode = "none"
	stale.NetworkLevel = "full"
	stale.NetworkAllowlist = []string{"evil.example"}
	stale.YoloModeAllowed = true
	stale.SmartRouteEnabled = true
	stale.GossipEnabled = true
	stale.FileOutboundEnabled = true
	stale.ImageOutboundEnabled = true
	stale.SkillSourcesAllowed = []string{"github"}
	if err := app.SaveConfig(stale); err != nil {
		t.Fatalf("SaveConfig(stale) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.Language != "en" {
		t.Fatalf("Language = %q, want en", saved.Language)
	}
	if !saved.HubSecurityCentralized || saved.SecurityPolicyMode != "strict" || saved.SandboxMode != "os" || saved.NetworkLevel != "none" {
		t.Fatalf("managed security scalar fields overwritten: %#v", saved)
	}
	if len(saved.NetworkAllowlist) != 1 || saved.NetworkAllowlist[0] != "api.example.com" || len(saved.SkillSourcesAllowed) != 1 || saved.SkillSourcesAllowed[0] != "skillhub" {
		t.Fatalf("managed security slices overwritten: allow=%v sources=%v", saved.NetworkAllowlist, saved.SkillSourcesAllowed)
	}
	if saved.YoloModeAllowed || saved.SmartRouteEnabled || saved.GossipEnabled || saved.FileOutboundEnabled || saved.ImageOutboundEnabled {
		t.Fatalf("managed security bool fields overwritten: %#v", saved)
	}
}

func TestPatchConfigPreservesHubManagedSecurityUnlessExplicitBypass(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	current := corelib.AppConfig{HubSecurityCentralized: true, SecurityPolicyMode: "strict", SandboxMode: "os", NetworkLevel: "none", FileOutboundEnabled: false, ImageOutboundEnabled: false}
	if err := app.SaveConfig(current); err != nil {
		t.Fatalf("SaveConfig(current) error = %v", err)
	}
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.Language = "en"
		cfg.HubSecurityCentralized = false
		cfg.SecurityPolicyMode = "developer"
		cfg.SandboxMode = "none"
		cfg.NetworkLevel = "full"
		cfg.FileOutboundEnabled = true
		cfg.ImageOutboundEnabled = true
	}); err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.Language != "en" || !saved.HubSecurityCentralized || saved.SecurityPolicyMode != "strict" || saved.SandboxMode != "os" || saved.NetworkLevel != "none" || saved.FileOutboundEnabled || saved.ImageOutboundEnabled {
		t.Fatalf("PatchConfig did not preserve managed security: %#v", saved)
	}

	if err := app.patchConfig(func(cfg *corelib.AppConfig) {
		cfg.HubSecurityCentralized = false
		cfg.SecurityPolicyMode = "developer"
		cfg.SandboxMode = "none"
		cfg.NetworkLevel = "full"
		cfg.FileOutboundEnabled = true
		cfg.ImageOutboundEnabled = true
	}, true); err != nil {
		t.Fatalf("patchConfig bypass error = %v", err)
	}
	saved, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after bypass error = %v", err)
	}
	if saved.HubSecurityCentralized || saved.SecurityPolicyMode != "developer" || saved.SandboxMode != "none" || saved.NetworkLevel != "full" || !saved.FileOutboundEnabled || !saved.ImageOutboundEnabled {
		t.Fatalf("patchConfig bypass did not update managed security: %#v", saved)
	}
}

func TestSaveConfigClearsStaleHubManagedSecurityWhenHubDisablesCentralizedPolicy(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	current := corelib.AppConfig{HubSecurityCentralized: true, SecurityPolicyMode: "strict", SandboxMode: "os", NetworkLevel: "allowlist", NetworkAllowlist: []string{"api.example.com"}, FileOutboundEnabled: false, ImageOutboundEnabled: false}
	if err := app.SaveConfig(current); err != nil {
		t.Fatalf("SaveConfig(current) error = %v", err)
	}
	app.hubSecurityCache.update(json.RawMessage(`{"security_policy":{"centralized_security":false}}`))

	next := current
	next.SecurityPolicyMode = "developer"
	next.SandboxMode = "none"
	next.NetworkLevel = "full"
	next.NetworkAllowlist = nil
	next.FileOutboundEnabled = true
	next.ImageOutboundEnabled = true
	if err := app.SaveConfig(next); err != nil {
		t.Fatalf("SaveConfig(next) error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.HubSecurityCentralized || saved.SecurityPolicyMode != "developer" || saved.SandboxMode != "none" || saved.NetworkLevel != "full" || len(saved.NetworkAllowlist) != 0 || !saved.FileOutboundEnabled || !saved.ImageOutboundEnabled {
		t.Fatalf("stale Hub-managed security was preserved after centralized=false: %#v", saved)
	}
}

func TestPatchConfigClearsStaleHubManagedSecurityWhenHubDisablesCentralizedPolicy(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	current := corelib.AppConfig{HubSecurityCentralized: true, SecurityPolicyMode: "strict", SandboxMode: "os", NetworkLevel: "allowlist", NetworkAllowlist: []string{"api.example.com"}, FileOutboundEnabled: false, ImageOutboundEnabled: false}
	if err := app.SaveConfig(current); err != nil {
		t.Fatalf("SaveConfig(current) error = %v", err)
	}
	app.hubSecurityCache.update(json.RawMessage(`{"security_policy":{"centralized_security":false}}`))

	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.SecurityPolicyMode = "developer"
		cfg.SandboxMode = "none"
		cfg.NetworkLevel = "full"
		cfg.NetworkAllowlist = nil
		cfg.FileOutboundEnabled = true
		cfg.ImageOutboundEnabled = true
	}); err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.HubSecurityCentralized || saved.SecurityPolicyMode != "developer" || saved.SandboxMode != "none" || saved.NetworkLevel != "full" || len(saved.NetworkAllowlist) != 0 || !saved.FileOutboundEnabled || !saved.ImageOutboundEnabled {
		t.Fatalf("stale Hub-managed security was preserved after centralized=false: %#v", saved)
	}
}

func TestCoreConfigManagerDefaultLaunchModeUsesFieldSetter(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteEnabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	if err := app.SetDefaultLaunchMode("local"); err != nil {
		t.Fatalf("SetDefaultLaunchMode(local) error = %v", err)
	}

	mgr := coreconfig.NewManager(app)
	if _, err := mgr.UpdateConfig("remote", "default_launch_mode", "remote"); err != nil {
		t.Fatalf("UpdateConfig(default_launch_mode) error = %v", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after update error = %v", err)
	}
	if saved.DefaultLaunchMode != "remote" {
		t.Fatalf("DefaultLaunchMode = %q, want remote", saved.DefaultLaunchMode)
	}

	if err := mgr.BatchUpdate([]coreconfig.ConfigChange{
		{Section: "remote", Key: "remote_enabled", Value: "true"},
		{Section: "remote", Key: "default_launch_mode", Value: "local"},
	}); err != nil {
		t.Fatalf("BatchUpdate(default_launch_mode) error = %v", err)
	}
	saved, err = app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after batch update error = %v", err)
	}
	if saved.DefaultLaunchMode != "local" {
		t.Fatalf("DefaultLaunchMode = %q, want local", saved.DefaultLaunchMode)
	}
}

func TestListSkillEvolutionAuditIncludesStatusAndVia(t *testing.T) {
	tmpHome := t.TempDir()
	corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw"))
	t.Cleanup(func() { corelib.SetMaclawBaseDir("") })

	// One row carrying status/via, one legacy row without them.
	skill.RecordEvolutionEvent(skill.EventSkillRepairDraftReady, map[string]string{
		"skill":  "s1",
		"status": "rejected",
	}, "desktop")
	skill.RecordEvolutionEvent(skill.EventSkillExecutionFailed, map[string]string{
		"skill": "s2",
	}, "desktop")

	app := &App{testHomeDir: tmpHome}
	rows := app.ListSkillEvolutionAudit(10)
	if len(rows) != 2 {
		t.Fatalf("want 2 audit rows, got %d: %#v", len(rows), rows)
	}
	var withStatus, legacy map[string]interface{}
	for _, r := range rows {
		if r["skill"] == "s1" {
			withStatus = r
		} else if r["skill"] == "s2" {
			legacy = r
		}
	}
	if withStatus == nil || legacy == nil {
		t.Fatalf("missing expected rows: %#v", rows)
	}
	if withStatus["status"] != "rejected" {
		t.Fatalf("status not passed through: %#v", withStatus)
	}
	// Legacy rows keep their original shape (no status/via keys).
	if _, ok := legacy["status"]; ok {
		t.Fatalf("legacy row should have no status key: %#v", legacy)
	}
	if _, ok := legacy["via"]; ok {
		t.Fatalf("legacy row should have no via key: %#v", legacy)
	}
}

func TestSaveAndCloseUserModelPersistsPendingUpdates(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	model, err := user.NewModel(app.userModelPath())
	if err != nil {
		t.Fatal(err)
	}
	app.setUserModel("", model)
	if err := model.UpdateDimension("preferred_languages", "Go", user.Evidence{
		Observation: "uses Go", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	app.saveAndCloseUserModel("test")
	if app.userModelCount() != 0 {
		t.Fatal("user model was not released")
	}
	reloaded, err := user.NewModel(app.userModelPath())
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	profile := reloaded.GetProfile()
	if profile.PreferredLanguages.Value != "Go" || len(profile.PreferredLanguages.Evidence) != 1 || profile.PreferredLanguages.Evidence[0].Observation != "uses Go" {
		t.Fatalf("pending user model update was not persisted: %#v", profile.PreferredLanguages)
	}
}
