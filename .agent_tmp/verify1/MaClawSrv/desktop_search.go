package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// desktopUserSearchStrategy reads the owner's stored web-search strategy.
// The Hub writes it into the account configuration, so a bot searches the
// same way on the cloud and on this computer. A nil reader (a runtime
// without the account store, or a test) keeps the legacy search path.
var desktopUserSearchStrategy func(tenantID, userID string) (corelib.WebSearchStrategy, bool)

// desktopSearchMaxResults is how many hits one engine may contribute.
const desktopSearchMaxResults = 8

// desktopAPIEngineSearch is the paid-engine call. It is a variable so a
// test can answer without reaching a provider.
var desktopAPIEngineSearch = desktopSearchWithAPIEngine

// desktopSearchEngine is one engine the bot may search with.
type desktopSearchEngine struct {
	id        string
	name      string
	transport string
	apiKey    string
	baseURL   string
}

// desktopSearch runs the owner's configured engines in order. The free HTML
// engines are fetched through the desktop network — the bot's own network,
// the one its proxy mode shapes — while a paid engine is called directly
// with the owner's API key.
//
// The first engine that answers wins: a paid engine that the owner paid
// for must not sit behind a free engine that already returned hits.
func desktopSearch(ctx context.Context, tenantID, userID, query string) (string, error) {
	engines := desktopSearchEngines(tenantID, userID)
	tried := make(map[string]bool, len(engines))
	status := 0
	for _, engine := range engines {
		tried[engine.id] = true
		hits, source, engineStatus, err := desktopSearchWithEngine(ctx, tenantID, userID, query, engine)
		if engineStatus > 0 {
			status = engineStatus
		}
		if err != nil || len(hits) == 0 {
			continue
		}
		return formatDesktopSearchResults(query, hits, source), nil
	}
	// The legacy path stays the last resort, so a search never gets worse
	// than it was before the search engines could be configured.
	if !tried["duckduckgo"] {
		engine := desktopSearchEngine{id: "duckduckgo", name: "DuckDuckGo", transport: corelib.WebSearchTransportHTTPHTML}
		hits, source, engineStatus, err := desktopSearchWithEngine(ctx, tenantID, userID, query, engine)
		if engineStatus > 0 {
			status = engineStatus
		}
		if err == nil && len(hits) > 0 {
			return formatDesktopSearchResults(query, hits, source), nil
		}
	}
	if status > 0 {
		return fmt.Sprintf("Search %q returned no results from this desktop's network (HTTP %d).", query, status), nil
	}
	return fmt.Sprintf("Search %q returned no results from this desktop's network.", query), nil
}

// desktopSearchEngines is the engine list of one bot turn. A stored strategy
// wins; without one the free engines answer over the desktop network.
func desktopSearchEngines(tenantID, userID string) []desktopSearchEngine {
	if desktopUserSearchStrategy != nil {
		if strategy, ok := desktopUserSearchStrategy(tenantID, userID); ok {
			engines := make([]desktopSearchEngine, 0, len(strategy.Engines))
			for _, engine := range strategy.Engines {
				if !engine.Enabled {
					continue
				}
				switch engine.Transport {
				case corelib.WebSearchTransportAPI:
					// An API engine without a key can only be skipped.
					if strings.TrimSpace(engine.APIKey) == "" {
						continue
					}
				case corelib.WebSearchTransportHTTPHTML:
				default:
					// The runtime drives no browser, so a browser engine
					// has no path here.
					continue
				}
				engines = append(engines, desktopSearchEngine{
					id:        engine.ID,
					name:      desktopSearchEngineName(engine.ID),
					transport: engine.Transport,
					apiKey:    engine.APIKey,
					baseURL:   engine.BaseURL,
				})
			}
			if len(engines) > 0 {
				return engines
			}
		}
	}
	// The default free engines: Bing and 百度 first, DuckDuckGo as the net.
	return []desktopSearchEngine{
		{id: "bing_cn", name: "Bing", transport: corelib.WebSearchTransportHTTPHTML},
		{id: "baidu", name: "百度", transport: corelib.WebSearchTransportHTTPHTML},
		{id: "duckduckgo", name: "DuckDuckGo", transport: corelib.WebSearchTransportHTTPHTML},
	}
}

// desktopSearchEngineName is the display name of one catalog engine.
func desktopSearchEngineName(engineID string) string {
	if info, ok := websearch.EngineInfoFor(engineID); ok && strings.TrimSpace(info.Name) != "" {
		return info.Name
	}
	return engineID
}

// desktopSearchWithEngine runs one engine. The source string names where the
// hits came from: the desktop network for a free engine, the engine itself
// for a paid API call.
func desktopSearchWithEngine(ctx context.Context, tenantID, userID, query string, engine desktopSearchEngine) ([]desktop.SearchHit, string, int, error) {
	if engine.transport == corelib.WebSearchTransportAPI {
		hits, err := desktopAPIEngineSearch(ctx, query, engine)
		return hits, engine.name, 0, err
	}
	link, err := desktopSearchPageURL(engine.id, query)
	if err != nil {
		return nil, engine.name, 0, err
	}
	body, status, _, err := desktopContainerHTTP(ctx, tenantID, userID, link)
	if err != nil {
		return nil, "this desktop's network", status, err
	}
	return desktopParseSearchPage(engine.id, body), "this desktop's network", status, nil
}

// desktopSearchPageURL is the HTML search page of one free engine.
func desktopSearchPageURL(engineID, query string) (string, error) {
	switch engineID {
	case "bing_cn":
		return desktop.BingSearchURL(query)
	case "baidu":
		return desktop.BaiduSearchURL(query)
	case "duckduckgo":
		return desktop.DuckDuckGoURL(query)
	default:
		return "", fmt.Errorf("search engine %s has no html search page", engineID)
	}
}

// desktopParseSearchPage reads the result links of one free engine page.
func desktopParseSearchPage(engineID, page string) []desktop.SearchHit {
	switch engineID {
	case "bing_cn":
		return desktop.ParseBing(page)
	case "baidu":
		return desktop.ParseBaidu(page)
	case "duckduckgo":
		return desktop.ParseDuckDuckGo(page)
	default:
		return nil
	}
}

// desktopSearchWithAPIEngine calls one paid engine with the owner's key.
// The request goes out from this runtime, not from the desktop container:
// a provider call carries the key in its request and needs no page.
func desktopSearchWithAPIEngine(ctx context.Context, query string, engine desktopSearchEngine) ([]desktop.SearchHit, error) {
	strategy := corelib.WebSearchStrategy{
		Version: corelib.WebSearchStrategyVersion,
		Preset:  corelib.WebSearchPresetCustom,
		Mode:    corelib.WebSearchModePriority,
		Engines: []corelib.WebSearchEngineConfig{{
			ID:        engine.id,
			Enabled:   true,
			Priority:  1,
			Transport: corelib.WebSearchTransportAPI,
			APIKey:    engine.apiKey,
			BaseURL:   engine.baseURL,
		}},
		BrowserFallbackEnabled:  false,
		BrowserFallbackEngineID: "bing_cn",
		HedgingDelayMS:          500,
		MinResultsBeforeHedge:   1,
	}
	response, err := websearch.SearchWithStrategyCtx(ctx, query, desktopSearchMaxResults, strategy)
	if err != nil {
		return nil, err
	}
	hits := make([]desktop.SearchHit, 0, len(response.Results))
	for _, result := range response.Results {
		hits = append(hits, desktop.SearchHit{Title: result.Title, URL: result.URL})
	}
	return hits, nil
}

// formatDesktopSearchResults renders the hits of the engine that answered.
func formatDesktopSearchResults(query string, hits []desktop.SearchHit, source string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Search %q — %d results from %s:\n\n", query, len(hits), source)
	for i, hit := range hits {
		fmt.Fprintf(&b, "%d. %s\n   %s\n\n", i+1, hit.Title, hit.URL)
	}
	return b.String()
}

// desktopStoredSearchStrategy reads the stored strategy of one account. A
// config without a strategy keeps the legacy search path, so an account
// that never opened the search settings searches as it always did.
func desktopStoredSearchStrategy(cfg corelib.AppConfig) (corelib.WebSearchStrategy, bool) {
	if cfg.WebSearchStrategy.Version <= 0 || len(cfg.WebSearchStrategy.Engines) == 0 {
		return corelib.WebSearchStrategy{}, false
	}
	strategy, err := websearch.NormalizeWebSearchStrategy(cfg.WebSearchStrategy)
	if err != nil {
		return corelib.WebSearchStrategy{}, false
	}
	return strategy, true
}
