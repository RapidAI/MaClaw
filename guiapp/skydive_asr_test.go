package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

func TestSkydivePartialConfigDefaults(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_FULL", "")
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_WINDOW", "")
	t.Setenv("MACLAW_SKYDIVE_EARLY_ASR", "")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 2 {
		t.Fatalf("window_seconds=%v want 2 (A3 default)", cfg["window_seconds"])
	}
	if cfg["early_asr"] != true {
		t.Fatalf("early_asr=%v want true", cfg["early_asr"])
	}
	if cfg["merge_ms"] != 150 {
		t.Fatalf("merge_ms=%v want 150", cfg["merge_ms"])
	}
}

func TestSkydivePartialConfigRollbackSwitches(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_WINDOW", "6")
	t.Setenv("MACLAW_SKYDIVE_EARLY_ASR", "off")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "0")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 6 || cfg["early_asr"] != false || cfg["merge_ms"] != 0 {
		t.Fatalf("rollback config=%v want window 6, early off, merge 0", cfg)
	}
}

func TestSkydivePartialConfigFullPathKeepsMerge(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_PARTIAL_FULL", "1")
	t.Setenv("MACLAW_SKYDIVE_MERGE", "250")
	cfg := (&App{}).SkydivePartialConfig()
	if cfg["window_seconds"] != 0 || cfg["use_pcm"] != false || cfg["early_asr"] != false || cfg["merge_ms"] != 250 {
		t.Fatalf("full-path config=%v", cfg)
	}
}

// withSkydiveASRTestApp isolates the config store and the local models dir
// for one test and returns the app plus the models directory path.
func withSkydiveASRTestApp(t *testing.T) (*App, string) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	configDir := filepath.Join(tmpHome, ".maclaw")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("MkdirAll config dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatalf("Write config.json: %v", err)
	}
	prevBase := embedding.BaseDirFunc.Load()
	embedding.BaseDirFunc.Store(func() string { return tmpHome })
	t.Cleanup(func() { embedding.BaseDirFunc.Store(prevBase) })
	return &App{testHomeDir: tmpHome}, filepath.Join(tmpHome, "models")
}

// writeFakeASRModel drops a file with the GGUF magic so CheckASRModel
// reports the model as present without loading real weights.
func writeFakeASRModel(t *testing.T, modelsDir string) {
	t.Helper()
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll models dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, asrModelFilename), []byte("GGUF"), 0o644); err != nil {
		t.Fatalf("Write fake model: %v", err)
	}
}

// The reported defect: the operator enabled Skydive and got「语音识别还没准
// 备好」. Skydive is voice-driven, so the arm must ESTABLISH its ASR
// prerequisite — turn the global ASR switch back on (the operator's newest,
// most specific decision outranks it) instead of refusing on a dead-end
// readiness message. These tests pin that mechanism per branch.

func TestSkydiveEnsureASRTurnsTheSwitchBackOn(t *testing.T) {
	app, modelsDir := withSkydiveASRTestApp(t)
	writeFakeASRModel(t, modelsDir)
	if _, err := app.PatchConfigFields(map[string]interface{}{"asr_enabled": false}); err != nil {
		t.Fatalf("seed asr_enabled=false: %v", err)
	}

	prevDownload := skydiveDownloadASRModelFn
	skydiveDownloadASRModelFn = func(*App, context.Context) error {
		return errors.New("download must not run when the model is already on disk")
	}
	t.Cleanup(func() { skydiveDownloadASRModelFn = prevDownload })

	if err := app.ensureSkydiveASR(); err != nil {
		t.Fatalf("ensureSkydiveASR() error = %v", err)
	}
	if !app.GetASREnabled() {
		t.Fatal("arming a voice-driven feature must turn the ASR switch back on")
	}
	if !app.IsASRReady() {
		t.Fatal("ASR should be ready once the switch is on and the model exists")
	}
}

func TestSkydiveEnsureASRDownloadsAMissingModel(t *testing.T) {
	app, modelsDir := withSkydiveASRTestApp(t)

	prevDownload := skydiveDownloadASRModelFn
	skydiveDownloadASRModelFn = func(*App, context.Context) error {
		writeFakeASRModel(t, modelsDir)
		return nil
	}
	t.Cleanup(func() { skydiveDownloadASRModelFn = prevDownload })

	if err := app.ensureSkydiveASR(); err != nil {
		t.Fatalf("ensureSkydiveASR() error = %v", err)
	}
	if !app.IsASRReady() {
		t.Fatal("ASR should be ready after the download landed the model")
	}
	if !app.GetASREnabled() {
		t.Fatal("asr_enabled should stay on after provisioning the model")
	}
}

func TestSkydiveEnsureASRPropagatesTheDownloadReason(t *testing.T) {
	app, _ := withSkydiveASRTestApp(t)

	prevDownload := skydiveDownloadASRModelFn
	skydiveDownloadASRModelFn = func(*App, context.Context) error {
		return errors.New("默认下载地址不可用，且 Hub URL 未配置")
	}
	t.Cleanup(func() { skydiveDownloadASRModelFn = prevDownload })

	err := app.ensureSkydiveASR()
	if err == nil {
		t.Fatal("a failed download must surface, not pretend readiness")
	}
	if !strings.Contains(err.Error(), "语音识别模型下载失败") || !strings.Contains(err.Error(), "Hub URL 未配置") {
		t.Fatalf("error = %v, want the actionable download reason", err)
	}
	// The switch decision stands: the preload loop keeps retrying a
	// configured-enabled model in the background, so the next arm (or the
	// next app start) finds the model once the network recovers.
	if !app.GetASREnabled() {
		t.Fatal("asr_enabled should stay on after a failed download")
	}
}

func TestSkydiveEnsureASRGivesUpAfterTheDeadline(t *testing.T) {
	app, _ := withSkydiveASRTestApp(t)

	prevDownload := skydiveDownloadASRModelFn
	skydiveDownloadASRModelFn = func(*App, context.Context) error { return nil } // concurrent fetch keeps "running"
	t.Cleanup(func() { skydiveDownloadASRModelFn = prevDownload })

	prevWait := skydiveASRProvisionWait
	skydiveASRProvisionWait = 6 * time.Second
	t.Cleanup(func() { skydiveASRProvisionWait = prevWait })

	// Fake clock: every 2s wait advances it, so the bounded loop terminates.
	prevNow, prevSleep := skydiveNowFn, skydiveSleepFn
	now := time.Unix(1797853000, 0)
	skydiveNowFn = func() time.Time { return now }
	skydiveSleepFn = func(d time.Duration) {
		if d > 0 {
			now = now.Add(d)
		}
	}
	t.Cleanup(func() { skydiveNowFn, skydiveSleepFn = prevNow, prevSleep })

	err := app.ensureSkydiveASR()
	if err == nil {
		t.Fatal("a never-landing download must hit the deadline instead of hanging the arm")
	}
	if !strings.Contains(err.Error(), "还在下载") {
		t.Fatalf("error = %v, want the still-downloading deadline message", err)
	}
}

func TestSkydivePreflightEstablishesASRBeforeArming(t *testing.T) {
	app, modelsDir := withSkydiveASRTestApp(t)
	writeFakeASRModel(t, modelsDir)
	if _, err := app.PatchConfigFields(map[string]interface{}{"asr_enabled": false}); err != nil {
		t.Fatalf("seed asr_enabled=false: %v", err)
	}

	prevLLM := skydiveLLMConfig
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{URL: "https://llm.example", Model: "demo"}
	}
	t.Cleanup(func() { skydiveLLMConfig = prevLLM })

	if err := skydivePreflightDefault(app); err != nil {
		t.Fatalf("preflight error = %v, want the ASR prerequisite established", err)
	}
	if !app.GetASREnabled() {
		t.Fatal("the preflight must turn the ASR switch on, not refuse the arm")
	}
	if !app.IsASRReady() {
		t.Fatal("the preflight must leave ASR ready to transcribe")
	}
}

// Operator-fixable checks come first: an arm that is going to be refused on
// the model service must not persist a side effect (the ASR switch flip) or
// start provisioning (a 254MB download) it would then never use.
func TestSkydivePreflightRefusesAMissingModelServiceBeforeProvisioningASR(t *testing.T) {
	app, _ := withSkydiveASRTestApp(t)
	if _, err := app.PatchConfigFields(map[string]interface{}{"asr_enabled": false}); err != nil {
		t.Fatalf("seed asr_enabled=false: %v", err)
	}

	prevLLM := skydiveLLMConfig
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig {
		return corelib.MaclawLLMConfig{} // nothing configured
	}
	t.Cleanup(func() { skydiveLLMConfig = prevLLM })

	prevDownload := skydiveDownloadASRModelFn
	skydiveDownloadASRModelFn = func(*App, context.Context) error {
		t.Error("ASR provisioning must not start for an arm the model service already refuses")
		return nil
	}
	t.Cleanup(func() { skydiveDownloadASRModelFn = prevDownload })

	err := skydivePreflightDefault(app)
	if err == nil || !strings.Contains(err.Error(), "模型服务还没有配置") {
		t.Fatalf("preflight error = %v, want the model-service refusal", err)
	}
	if app.GetASREnabled() {
		t.Fatal("a refused arm must not flip the ASR switch as a side effect")
	}
}
