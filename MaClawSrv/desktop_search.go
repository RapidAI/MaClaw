package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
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

// desktopRuntimeSearch fetches one free engine's page from the runtime. It
// is a variable so a test can answer without reaching the network.
var desktopRuntimeSearch = desktopSearchWithRuntimeEngine

// desktopSearchEngine is one engine the bot may search with.
type desktopSearchEngine struct {
	id        string
	name      string
	transport string
	apiKey    string
	baseURL   string
	// runtimeFetch asks the runtime for the engine's page instead of the
	// desktop's network. Baidu is one: it answers a desktop agent with a
	// security check page, and only its old mobile page answers with
	// results. The container cannot present that agent, and the page is
	// larger than the container's fetch cap.
	runtimeFetch bool
}

// desktopSearchAttempt is what one engine answered. Telling "the page
// carried no results" apart from "the page could not be read" is the whole
// point of this struct: a bot that cannot tell them apart tells the person
// that the web has nothing about the question, even when the search never
// ran.
type desktopSearchAttempt struct {
	hits []desktop.SearchHit
	// source names the answer in the result text: the desktop's network,
	// or the engine the runtime asked for it.
	source string
	// where names where the search ran: this desktop's network, or the
	// runtime. The asked list and the failure text use it, so neither
	// claims a source the search did not use.
	where   string
	status  int
	blocked bool
	drift   bool
	err     error
}

// Where a desktop bot's search runs. The desktop's network is the person's
// own network and proxy; the runtime is the bot server.
const (
	desktopNetworkWhere = "this desktop's network"
	desktopRuntimeWhere = "the runtime"
)

// desktopSearchRun holds what the engines answered so far.
type desktopSearchRun struct {
	query      string
	status     int
	blocked    bool
	drift      bool
	engineName string
	lastErr    error
	// lastErrSource names where the failed search ran: this desktop's
	// network, or the runtime that asked an engine the desktop cannot.
	// The bot must not claim a source it did not use.
	lastErrSource string
	// asked lists the engines that were asked, with where each ran, so a
	// search that found nothing names what was actually tried.
	asked   []string
	// blockedWhere names where a security check answered: the desktop's
	// network or the runtime. A block on the runtime is not a block on the
	// person's own network.
	blockedWhere string
	wakeErr      error
}

// desktopSearch runs the owner's configured engines in order. The free HTML
// engines are fetched through the desktop network — the bot's own network,
// the one its proxy mode shapes — while a paid engine is called directly
// with the owner's API key.
//
// The first engine that answers wins: a paid engine that the owner paid
// for must not sit behind a free engine that already returned hits.
//
// A search that could not run is an error, not an empty result set.
func desktopSearch(ctx context.Context, tenantID, userID, query string) (string, error) {
	engines := desktopSearchEngines(tenantID, userID)
	run := &desktopSearchRun{query: query}
	tried := make(map[string]bool, len(engines))
	for _, engine := range engines {
		tried[engine.id] = true
		if text, done := run.record(engine, desktopSearchWithEngine(ctx, tenantID, userID, query, engine)); done {
			return text, nil
		}
	}
	// The legacy path stays the last resort, so a search never gets worse
	// than it was before the search engines could be configured.
	if !tried["duckduckgo"] {
		engine := desktopSearchEngine{id: "duckduckgo", name: "DuckDuckGo", transport: corelib.WebSearchTransportHTTPHTML}
		if text, done := run.record(engine, desktopSearchWithEngine(ctx, tenantID, userID, query, engine)); done {
			return text, nil
		}
	}
	// Every engine failed. Say why instead of reporting an empty result
	// set: "no results" reads as "the web has nothing about this", and the
	// bot then reports that to the person.
	if run.wakeErr != nil {
		return "", run.wakeErr
	}
	if run.lastErr != nil {
		source := run.lastErrSource
		if source == "" {
			source = desktopNetworkWhere
		}
		return "", fmt.Errorf("search failed on %s: %w", source, run.lastErr)
	}
	if run.blocked {
		// The check page came from one place: the desktop's network or the
		// runtime. Naming the wrong one sends the person to fix a route
		// that was never the one that answered.
		where := run.blockedWhere
		if where == "" {
			where = desktopNetworkWhere
		}
		// The engines that were asked are named too: a blocked engine is
		// only half of what happened, and the reader has to know whether
		// another engine had its turn.
		asked := ""
		if len(run.asked) > 1 {
			asked = fmt.Sprintf(" Asked: %s.", run.askedText())
		}
		if run.status > 0 {
			return fmt.Sprintf("Search %q was blocked by %s's security check on %s (HTTP %d). The engine answered with a check page, not with results.%s", run.query, run.engineName, where, run.status, asked), nil
		}
		return fmt.Sprintf("Search %q was blocked by %s's security check on %s. The engine answered with a check page, not with results.%s", run.query, run.engineName, where, asked), nil
	}
	if run.drift {
		return fmt.Sprintf("Search %q reached %s on this desktop's network (HTTP %d), but no result could be read from the page it returned. The engine's page layout changed, so this search cannot answer the question.", run.query, run.engineName, run.status), nil
	}
	if run.status > 0 {
		return fmt.Sprintf("Search %q returned no results from %s (HTTP %d).", run.query, run.askedText(), run.status), nil
	}
	return fmt.Sprintf("Search %q returned no results from %s.", run.query, run.askedText()), nil
}

// askedText names the engines that were asked, with where each ran. A
// search that found nothing must say what it tried: "this desktop's
// network" alone hides that the runtime was asked too.
func (r *desktopSearchRun) askedText() string {
	if len(r.asked) == 0 {
		return desktopNetworkWhere
	}
	return strings.Join(r.asked, ", ")
}

// record folds one engine's answer into the run. It returns the result text
// when an engine answered with hits.
func (r *desktopSearchRun) record(engine desktopSearchEngine, attempt desktopSearchAttempt) (string, bool) {
	if attempt.status > 0 {
		r.status = attempt.status
	}
	// Every engine that was asked is named, with where it ran, so a search
	// that found nothing says what it tried.
	where := attempt.where
	if where == "" {
		where = attempt.source
	}
	r.asked = append(r.asked, engine.name+" via "+where)
	switch {
	case attempt.err != nil:
		// A sleeping desktop is a system fault, not a failed search. It
		// must reach the caller as an error so the fault text and the wake
		// hint survive.
		if desktopbot.IsDesktopAsleep(attempt.err) || desktopbot.IsWaking(attempt.err) ||
			strings.Contains(attempt.err.Error(), desktopbot.WakeSystemFault) {
			if r.wakeErr == nil {
				r.wakeErr = desktopbot.AsWakeFault(attempt.err)
			}
			return "", false
		}
		if r.lastErr == nil {
			r.lastErr = attempt.err
			r.lastErrSource = attempt.where
			if r.lastErrSource == "" {
				r.lastErrSource = attempt.source
			}
		}
		return "", false
	case attempt.blocked:
		r.blocked = true
		if r.engineName == "" {
			r.engineName = engine.name
		}
		if r.blockedWhere == "" {
			r.blockedWhere = where
		}
		return "", false
	case attempt.drift:
		r.drift = true
		if r.engineName == "" {
			r.engineName = engine.name
		}
		return "", false
	case len(attempt.hits) == 0:
		return "", false
	default:
		return formatDesktopSearchResults(r.query, attempt.hits, attempt.source), true
	}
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
					id:           engine.ID,
					name:         desktopSearchEngineName(engine.ID),
					transport:    engine.Transport,
					apiKey:       engine.APIKey,
					baseURL:      engine.BaseURL,
					runtimeFetch: desktopEngineRuntimeFetch(engine.ID),
				})
			}
			if len(engines) > 0 {
				return engines
			}
		}
	}
	// The default free engines: Bing first, 百度 second. Bing is asked
	// through the desktop's network, so the person's own network and proxy
	// shape the answer. 百度 answers a desktop agent with a security check
	// page, so the runtime asks its old mobile page for it instead.
	// DuckDuckGo is the net: it runs only when neither answered.
	return []desktopSearchEngine{
		{id: "bing_cn", name: "Bing", transport: corelib.WebSearchTransportHTTPHTML},
		{id: "baidu", name: "百度", transport: corelib.WebSearchTransportHTTPHTML, runtimeFetch: true},
	}
}

// desktopEngineRuntimeFetch reports whether an engine's page must be asked
// for by the runtime instead of the desktop's network.
func desktopEngineRuntimeFetch(engineID string) bool {
	return strings.EqualFold(strings.TrimSpace(engineID), "baidu")
}

// desktopSearchWithRuntimeEngine fetches one engine's page from the runtime.
func desktopSearchWithRuntimeEngine(ctx context.Context, query string, engine desktopSearchEngine) ([]desktop.SearchHit, error) {
	results, err := websearch.SearchEnginePage(ctx, engine.id, query, desktopSearchMaxResults)
	if err != nil {
		return nil, err
	}
	hits := make([]desktop.SearchHit, 0, len(results))
	for _, result := range results {
		hits = append(hits, desktop.SearchHit{Title: result.Title, URL: result.URL})
	}
	return hits, nil
}

// desktopRuntimeSource names where an engine's answer came from when the
// runtime asked for it. A runtime answer must not read as the desktop's
// network: the person's proxy and network did not shape it.
func desktopRuntimeSource(engineName string) string {
	return engineName + " via the runtime"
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
func desktopSearchWithEngine(ctx context.Context, tenantID, userID, query string, engine desktopSearchEngine) desktopSearchAttempt {
	if engine.runtimeFetch {
		hits, err := desktopRuntimeSearch(ctx, query, engine)
		if err != nil {
			if errors.Is(err, websearch.ErrSearchPageBlocked) {
				// The engine answered with a security check, not with
				// results. It did not answer, so the run goes on with the
				// next engine instead of failing the whole search on one
				// blocked page.
				return desktopSearchAttempt{blocked: true, where: desktopRuntimeWhere}
			}
			return desktopSearchAttempt{err: err, where: desktopRuntimeWhere}
		}
		return desktopSearchAttempt{hits: hits, source: desktopRuntimeSource(engine.name), where: desktopRuntimeWhere}
	}
	if engine.transport == corelib.WebSearchTransportAPI {
		hits, err := desktopAPIEngineSearch(ctx, query, engine)
		if err != nil {
			return desktopSearchAttempt{err: err, where: desktopRuntimeWhere}
		}
		return desktopSearchAttempt{hits: hits, source: desktopRuntimeSource(engine.name), where: desktopRuntimeWhere}
	}
	link, err := desktopSearchPageURL(engine.id, query)
	if err != nil {
		return desktopSearchAttempt{err: err, where: desktopNetworkWhere}
	}
	body, status, _, err := desktopContainerHTTP(ctx, tenantID, userID, link)
	if err != nil {
		return desktopSearchAttempt{status: status, err: err, where: desktopNetworkWhere}
	}
	if strings.TrimSpace(body) == "" {
		// The fetch answered, but no page came back. That is a failed
		// fetch, not a web with nothing to say.
		return desktopSearchAttempt{status: status, err: fmt.Errorf("the search page came back empty (HTTP %d)", status), where: desktopNetworkWhere}
	}
	if websearch.BodyContainsAntiBotMarker([]byte(body)) {
		return desktopSearchAttempt{status: status, blocked: true, source: desktopNetworkWhere, where: desktopNetworkWhere}
	}
	hits := desktopParseSearchPage(engine.id, body)
	if len(hits) == 0 && engine.id == "bing_cn" && websearch.BingPageNeedsInternationalRetry(body) {
		// cn.bing.com answers a visitor outside China with the China
		// edition, which carries no result block for the query, so the
		// engine would report "no results" where the global index has
		// results. The international entry serves that index from here.
		if intlHits, ok := desktopSearchBingInternational(ctx, tenantID, userID, query); ok {
			return desktopSearchAttempt{hits: intlHits, status: status, source: desktopNetworkWhere, where: desktopNetworkWhere}
		}
	}
	if len(hits) == 0 && engine.id == "bing_cn" && websearch.BingPageSaysNoResults(body) {
		// The engine answered that it has nothing for this query. That is
		// an empty result set, not a page the parser could not read, so
		// the run goes on to the next engine instead of reporting a
		// layout change.
		return desktopSearchAttempt{status: status, source: desktopNetworkWhere, where: desktopNetworkWhere}
	}
	if len(hits) == 0 && desktopSearchPageHasResults(engine.id, body) {
		// The page carried a result section, but no result could be read
		// from it. The engine's markup moved; the search did not run.
		return desktopSearchAttempt{status: status, drift: true, source: desktopNetworkWhere, where: desktopNetworkWhere}
	}
	return desktopSearchAttempt{hits: hits, status: status, source: desktopNetworkWhere, where: desktopNetworkWhere}
}

// desktopSearchBingInternational refetches one Bing query from Bing's
// international entry through the desktop's network. The plain entry
// answers a visitor outside China with the China edition, which carries no
// result block, so the engine would report "no results" where the global
// index has results.
func desktopSearchBingInternational(ctx context.Context, tenantID, userID, query string) ([]desktop.SearchHit, bool) {
	link, err := websearch.BingIntlSearchURL(query, desktopSearchMaxResults)
	if err != nil {
		return nil, false
	}
	body, _, _, err := desktopContainerHTTP(ctx, tenantID, userID, link)
	if err != nil {
		return nil, false
	}
	hits := desktopParseSearchPage("bing_cn", body)
	if len(hits) == 0 {
		return nil, false
	}
	return hits, true
}

// desktopSearchPageURL is the HTML search page of one free engine. It is the
// page the runtime searches, so both stacks read the same markup.
func desktopSearchPageURL(engineID, query string) (string, error) {
	switch engineID {
	case "bing_cn":
		return websearch.BingSearchURL(query, desktopSearchMaxResults)
	case "baidu":
		// 百度 never reaches this path: its desktop page answers a
		// desktop agent with a security check, so the runtime asks its
		// old mobile page for it (desktopEngineRuntimeFetch).
		return websearch.BaiduSearchURL(query, desktopSearchMaxResults)
	case "duckduckgo":
		return websearch.DuckDuckGoSearchURL(query, desktopSearchMaxResults)
	default:
		return "", fmt.Errorf("search engine %s has no html search page", engineID)
	}
}

// desktopParseSearchPage reads one engine page with the parser the runtime
// uses. The two parsers drifted apart before: the runtime read the engine's
// own result markup, the container read a different page with its own rules,
// and the bot reported "no results".
func desktopParseSearchPage(engineID, page string) []desktop.SearchHit {
	var results []websearch.SearchResult
	switch engineID {
	case "bing_cn":
		results = websearch.ParseBingResultsHTML(page, desktopSearchMaxResults)
	case "baidu":
		results = websearch.ParseBaiduResultsHTML(page, desktopSearchMaxResults)
	case "duckduckgo":
		results = websearch.ParseDuckDuckGoResultsHTML(page, desktopSearchMaxResults)
	default:
		return nil
	}
	hits := make([]desktop.SearchHit, 0, len(results))
	for _, result := range results {
		hits = append(hits, desktop.SearchHit{Title: result.Title, URL: result.URL})
	}
	return hits
}

// desktopSearchPageHasResults reports whether the page is a result page at
// all. A result page with no readable result means the engine's markup
// moved, not that the web has nothing about the query.
func desktopSearchPageHasResults(engineID, page string) bool {
	switch engineID {
	case "bing_cn":
		return strings.Contains(page, "id=\"b_results\"")
	case "baidu":
		return strings.Contains(page, "class=\"result")
	case "duckduckgo":
		return strings.Contains(page, "class=\"result__a\"") || strings.Contains(page, "result-link")
	default:
		return false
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
