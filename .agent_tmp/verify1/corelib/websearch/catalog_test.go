package websearch

import (
	"reflect"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestEngineCatalogKeepsMainlandOrder(t *testing.T) {
	catalog := EngineCatalog()
	if len(catalog) != len(builtinWebSearchEngines) {
		t.Fatalf("catalog has %d engines, builtin catalog has %d", len(catalog), len(builtinWebSearchEngines))
	}
	want := []string{
		"bing_cn", "baidu", "duckduckgo", "google", "yuanbao",
		"brave", "serper", "tinyfish", "tavily", WebSearchEngineMaclawHub,
	}
	got := make([]string, 0, len(catalog))
	for _, info := range catalog {
		got = append(got, info.ID)
		if info.Name == "" || info.Transport == "" {
			t.Fatalf("engine %s is incomplete: %#v", info.ID, info)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog order = %v, want %v", got, want)
	}
}

func TestEngineInfoForIsCaseInsensitive(t *testing.T) {
	info, ok := EngineInfoFor("  BRAVE ")
	if !ok {
		t.Fatal("EngineInfoFor(BRAVE) is unknown")
	}
	if info.ID != "brave" || info.Name != "Brave Search API" || !info.NeedsKey {
		t.Fatalf("EngineInfoFor(BRAVE) = %#v", info)
	}
	if info.Transport != corelib.WebSearchTransportAPI {
		t.Fatalf("brave transport = %q", info.Transport)
	}
	if _, ok := EngineInfoFor("nope"); ok {
		t.Fatal("EngineInfoFor(nope) must be unknown")
	}
}

func TestEngineNeedsAPIKey(t *testing.T) {
	for _, id := range []string{"brave", "serper", "tinyfish", "tavily", "yuanbao"} {
		if !EngineNeedsAPIKey(id) {
			t.Fatalf("EngineNeedsAPIKey(%s) = false", id)
		}
		if !EngineNeedsAPIKey(strings.ToUpper(id)) {
			t.Fatalf("EngineNeedsAPIKey(%s) = false", id)
		}
	}
	for _, id := range []string{"bing_cn", "baidu", "duckduckgo", "google", WebSearchEngineMaclawHub} {
		if EngineNeedsAPIKey(id) {
			t.Fatalf("EngineNeedsAPIKey(%s) = true", id)
		}
	}
	if EngineNeedsAPIKey("nope") {
		t.Fatal("EngineNeedsAPIKey(nope) = true")
	}
}

func TestMBotSearchEngineIDsExcludesMaclawHub(t *testing.T) {
	want := []string{
		"bing_cn", "baidu", "duckduckgo", "yuanbao",
		"brave", "serper", "tinyfish", "tavily",
	}
	got := MBotSearchEngineIDs()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MBotSearchEngineIDs() = %v, want %v", got, want)
	}
	for _, id := range got {
		if id == WebSearchEngineMaclawHub {
			t.Fatal("the hub engine authenticates with the signed-in account, not with a key")
		}
		// The bot runtime drives no browser, so a browser engine would be a
		// setting that cannot work.
		if info, ok := EngineInfoFor(id); ok && info.Transport == corelib.WebSearchTransportBrowser {
			t.Fatalf("browser engine %s must stay out of the MBot list", id)
		}
	}
}

func TestDefaultMBotSearchStrategyEnablesOnlyBingAndBaidu(t *testing.T) {
	strategy := DefaultMBotSearchStrategy()
	enabled := map[string]bool{}
	for _, engine := range strategy.Engines {
		enabled[engine.ID] = engine.Enabled
	}
	for _, id := range []string{"bing_cn", "baidu"} {
		if !enabled[id] {
			t.Fatalf("%s must be enabled by default", id)
		}
	}
	for _, id := range []string{
		"duckduckgo", "google", "yuanbao", "brave", "serper", "tinyfish", "tavily", WebSearchEngineMaclawHub,
	} {
		if enabled[id] {
			t.Fatalf("%s must be disabled by default", id)
		}
	}
	if strategy.BrowserFallbackEnabled {
		t.Fatal("the bot runtime has no browser provider")
	}
	if strategy.BrowserFallbackEngineID != "bing_cn" {
		t.Fatalf("browser fallback engine = %q, want bing_cn", strategy.BrowserFallbackEngineID)
	}
	if strategy.Mode != corelib.WebSearchModePriority {
		t.Fatalf("mode = %q, want priority", strategy.Mode)
	}
	if strategy.Preset != corelib.WebSearchPresetMainland {
		t.Fatalf("preset = %q, want mainland", strategy.Preset)
	}
	if strategy.HedgingDelayMS <= 0 || strategy.MinResultsBeforeHedge <= 0 {
		t.Fatalf("hedging defaults are missing: %#v", strategy)
	}
	if strategy.Version != corelib.WebSearchStrategyVersion {
		t.Fatalf("version = %d", strategy.Version)
	}
}

func TestDefaultMBotSearchStrategyNormalizesWithoutChange(t *testing.T) {
	strategy := DefaultMBotSearchStrategy()
	normalized, err := NormalizeWebSearchStrategy(strategy)
	if err != nil {
		t.Fatalf("NormalizeWebSearchStrategy() error = %v", err)
	}
	if len(normalized.Engines) != len(strategy.Engines) {
		t.Fatalf("normalized engines = %d, want %d", len(normalized.Engines), len(strategy.Engines))
	}
	for i, engine := range normalized.Engines {
		want := strategy.Engines[i]
		if engine.ID != want.ID || engine.Enabled != want.Enabled || engine.Transport != want.Transport {
			t.Fatalf("normalized engine %d = %#v, want %#v", i, engine, want)
		}
	}
	if normalized.BrowserFallbackEnabled || normalized.BrowserFallbackEngineID != "bing_cn" {
		t.Fatalf("normalized browser fallback = %#v", normalized)
	}
}
