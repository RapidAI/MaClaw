package websearch

import (
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// EngineInfo describes one catalog engine for settings surfaces. A settings
// panel reads it to show the engine name, the transport it uses, and whether
// the user has to supply a paid API key before the engine can be enabled.
type EngineInfo struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Transport              string `json:"transport"`
	NeedsKey               bool   `json:"needs_api_key"`
	OptIn                  bool   `json:"opt_in"`
	AllowEnabledWithoutKey bool   `json:"allow_enabled_without_key"`
}

// EngineCatalog returns every catalog engine in mainland order. The list is
// built from the same table the strategy code uses, so a settings panel and
// the runtime always agree about which engines exist.
func EngineCatalog() []EngineInfo {
	out := make([]EngineInfo, 0, len(builtinWebSearchEngines))
	seen := make(map[string]bool, len(builtinWebSearchEngines))
	appendEngine := func(id string) {
		meta, ok := builtinWebSearchEngines[id]
		if !ok || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, EngineInfo{
			ID:                     id,
			Name:                   meta.Name,
			Transport:              meta.Transport,
			NeedsKey:               meta.NeedsKey,
			OptIn:                  meta.OptIn,
			AllowEnabledWithoutKey: meta.AllowEnabledWithoutKey,
		})
	}
	for _, id := range mainlandWebSearchEngineOrder {
		appendEngine(id)
	}
	// An engine that is not in the display order still belongs to the
	// catalog. Append it instead of dropping it from the settings list.
	rest := make([]string, 0, len(builtinWebSearchEngines))
	for id := range builtinWebSearchEngines {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	for _, id := range rest {
		appendEngine(id)
	}
	return out
}

// EngineInfoFor returns the catalog entry of one engine id. The id is matched
// without regard to case or surrounding spaces. An unknown id reports false
// instead of an empty entry.
func EngineInfoFor(id string) (EngineInfo, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	meta, ok := builtinWebSearchEngines[id]
	if !ok {
		return EngineInfo{}, false
	}
	return EngineInfo{
		ID:                     id,
		Name:                   meta.Name,
		Transport:              meta.Transport,
		NeedsKey:               meta.NeedsKey,
		OptIn:                  meta.OptIn,
		AllowEnabledWithoutKey: meta.AllowEnabledWithoutKey,
	}, true
}

// EngineNeedsAPIKey reports whether the engine requires an API key. An
// unknown id reports false, so a settings panel never asks for a key for an
// engine it does not know.
func EngineNeedsAPIKey(id string) bool {
	info, ok := EngineInfoFor(id)
	return ok && info.NeedsKey
}

// MBotSearchEngineIDs returns the engine ids the MBot settings manage: the
// free page engines plus the paid ones. Two catalog engines stay out of the
// list. The hub engine authenticates with the signed-in Hub account instead
// of a key, and a browser engine needs a browser the bot runtime does not
// drive, so offering either would be a setting that cannot work.
func MBotSearchEngineIDs() []string {
	out := make([]string, 0, len(builtinWebSearchEngines))
	for _, info := range EngineCatalog() {
		if info.ID == WebSearchEngineMaclawHub || info.OptIn {
			continue
		}
		if info.Transport == corelib.WebSearchTransportBrowser {
			continue
		}
		out = append(out, info.ID)
	}
	return out
}

// DefaultMBotSearchStrategy returns the MBot default strategy: Bing and 百度
// are enabled, every other engine is off, and the browser fallback is off
// because the bot runtime has no browser provider.
func DefaultMBotSearchStrategy() corelib.WebSearchStrategy {
	strategy := DefaultWebSearchStrategy(corelib.WebSearchPresetMainland)
	for i := range strategy.Engines {
		if strategy.Engines[i].ID != "bing_cn" && strategy.Engines[i].ID != "baidu" {
			strategy.Engines[i].Enabled = false
		}
	}
	// The fallback engine id stays bing_cn because a strategy that names no
	// fallback engine is rejected by NormalizeWebSearchStrategy.
	strategy.BrowserFallbackEnabled = false
	strategy.BrowserFallbackEngineID = "bing_cn"
	return strategy
}
