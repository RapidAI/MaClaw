package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// desktopTestStrategy builds a stored strategy for the bot turn.
func desktopTestStrategy(engines ...corelib.WebSearchEngineConfig) corelib.WebSearchStrategy {
	return corelib.WebSearchStrategy{
		Version:                 corelib.WebSearchStrategyVersion,
		Preset:                  corelib.WebSearchPresetCustom,
		Mode:                    corelib.WebSearchModePriority,
		Engines:                 engines,
		BrowserFallbackEnabled:  false,
		BrowserFallbackEngineID: "bing_cn",
		MinResultsBeforeHedge:   1,
	}
}

func TestDesktopSearchUsesTheStoredEngineOrder(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousAPI := desktopAPIEngineSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopAPIEngineSearch = previousAPI
	})

	var apiCalls []string
	var pageCalls []string
	desktopUserSearchStrategy = func(string, string) (corelib.WebSearchStrategy, bool) {
		return desktopTestStrategy(
			corelib.WebSearchEngineConfig{ID: "brave", Enabled: true, Priority: 1, Transport: corelib.WebSearchTransportAPI, APIKey: "paid-key"},
			corelib.WebSearchEngineConfig{ID: "bing_cn", Enabled: true, Priority: 2, Transport: corelib.WebSearchTransportHTTPHTML},
		), true
	}
	desktopAPIEngineSearch = func(_ context.Context, _ string, engine desktopSearchEngine) ([]desktop.SearchHit, error) {
		apiCalls = append(apiCalls, engine.id+":"+engine.apiKey)
		return []desktop.SearchHit{{Title: "Paid result", URL: "https://paid.example/1"}}, nil
	}
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		pageCalls = append(pageCalls, rawURL)
		return "<html></html>", 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if len(apiCalls) != 1 || apiCalls[0] != "brave:paid-key" {
		t.Fatalf("api calls = %#v", apiCalls)
	}
	if len(pageCalls) != 0 {
		t.Fatalf("the paid engine answered first, so no page fetch was expected: %#v", pageCalls)
	}
	if !strings.Contains(out, "Paid result") || !strings.Contains(out, "https://paid.example/1") {
		t.Fatalf("output = %q", out)
	}
}

func TestDesktopSearchSkipsEnginesTheRuntimeCannotRun(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousAPI := desktopAPIEngineSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopAPIEngineSearch = previousAPI
	})

	var pageCalls []string
	var apiCalls int
	desktopUserSearchStrategy = func(string, string) (corelib.WebSearchStrategy, bool) {
		return desktopTestStrategy(
			// A browser engine has no path in this runtime.
			corelib.WebSearchEngineConfig{ID: "google", Enabled: true, Priority: 1, Transport: corelib.WebSearchTransportBrowser},
			// An API engine without a key can only be skipped.
			corelib.WebSearchEngineConfig{ID: "tavily", Enabled: true, Priority: 2, Transport: corelib.WebSearchTransportAPI},
			corelib.WebSearchEngineConfig{ID: "baidu", Enabled: true, Priority: 3, Transport: corelib.WebSearchTransportHTTPHTML},
		), true
	}
	desktopAPIEngineSearch = func(context.Context, string, desktopSearchEngine) ([]desktop.SearchHit, error) {
		apiCalls++
		return nil, nil
	}
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		pageCalls = append(pageCalls, rawURL)
		return "<html></html>", 200, "text/html", nil
	}

	if _, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang"); err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("the key-less API engine was called %d times", apiCalls)
	}
	// The stored list held baidu only, and baidu is a runtime engine: the
	// desktop's network is asked for the DuckDuckGo net, the last resort
	// that still runs when the stored engine returns nothing.
	if len(pageCalls) != 1 || !strings.Contains(pageCalls[0], "duckduckgo.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
}

func TestDesktopSearchWithoutAStoredStrategyUsesBingFirst(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousRuntime := desktopRuntimeSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopRuntimeSearch = previousRuntime
	})

	var pageCalls []string
	var runtimeCalls []string
	desktopUserSearchStrategy = nil
	desktopRuntimeSearch = func(_ context.Context, _ string, engine desktopSearchEngine) ([]desktop.SearchHit, error) {
		runtimeCalls = append(runtimeCalls, engine.id)
		return []desktop.SearchHit{{Title: "Baidu result", URL: "https://baidu.example/1"}}, nil
	}
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		pageCalls = append(pageCalls, rawURL)
		return `<ol id="b_results"><li class="b_algo"><h2><a href="https://go.dev/">The Go Programming Language</a></h2></li></ol>`, 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	// Bing answers through the desktop's network, so the person’s own
	// network and proxy shape the answer and the runtime is not asked.
	if len(pageCalls) != 1 || !strings.Contains(pageCalls[0], "cn.bing.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
	if len(runtimeCalls) != 0 {
		t.Fatalf("runtime calls = %#v", runtimeCalls)
	}
	if !strings.Contains(out, "https://go.dev/") {
		t.Fatalf("output = %q", out)
	}
	// The answer came from the desktop's network, and the text must say so.
	if !strings.Contains(out, "results from this desktop's network") {
		t.Fatalf("output = %q", out)
	}
}

func TestDesktopSearchFallsBackToBaiduWhenBingIsBlocked(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousRuntime := desktopRuntimeSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopRuntimeSearch = previousRuntime
	})

	var pageCalls []string
	var runtimeCalls []string
	desktopUserSearchStrategy = nil
	desktopRuntimeSearch = func(_ context.Context, _ string, engine desktopSearchEngine) ([]desktop.SearchHit, error) {
		runtimeCalls = append(runtimeCalls, engine.id)
		return []desktop.SearchHit{{Title: "Baidu result", URL: "https://baidu.example/1"}}, nil
	}
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		pageCalls = append(pageCalls, rawURL)
		if strings.Contains(rawURL, "bing.com") {
			return "<html><head><title>Just a moment...</title></head><body>captcha</body></html>", 200, "text/html", nil
		}
		return "<html></html>", 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "https://baidu.example/1") {
		t.Fatalf("output = %q", out)
	}
	// The desktop’s network was blocked, so the runtime asked 百度 for
	// the answer instead, and the text must not read it as the desktop's
	// network.
	if len(runtimeCalls) != 1 || runtimeCalls[0] != "baidu" {
		t.Fatalf("runtime calls = %#v", runtimeCalls)
	}
	if !strings.Contains(out, "results from 百度 via the runtime") {
		t.Fatalf("output = %q", out)
	}
	if strings.Contains(out, "via 百度 via") {
		t.Fatalf("the source must be named once: %q", out)
	}
	if len(pageCalls) != 1 || !strings.Contains(pageCalls[0], "cn.bing.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
}

// A search that found nothing must say what it tried: the engines and
// where each one ran.
func TestDesktopSearchNamesWhatItAskedWhenNothingWasFound(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousRuntime := desktopRuntimeSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopRuntimeSearch = previousRuntime
	})

	desktopUserSearchStrategy = nil
	// The desktop's network answers with a page that carries no result,
	// and the runtime answers with nothing either.
	desktopRemoteHTTP = func(context.Context, string, string, string) (string, int, string, error) {
		return "<html></html>", 200, "text/html", nil
	}
	desktopRuntimeSearch = func(context.Context, string, desktopSearchEngine) ([]desktop.SearchHit, error) {
		return nil, nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "Bing via this desktop's network") {
		t.Fatalf("output = %q", out)
	}
	if !strings.Contains(out, "百度 via the runtime") {
		t.Fatalf("output = %q", out)
	}
}

func TestDesktopSearchNamesTheRuntimeWhenTheRuntimeEngineFails(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousRuntime := desktopRuntimeSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopRuntimeSearch = previousRuntime
	})

	desktopUserSearchStrategy = nil
	// The desktop’s network answers, but its pages carry no result.
	desktopRemoteHTTP = func(context.Context, string, string, string) (string, int, string, error) {
		return "<html></html>", 200, "text/html", nil
	}
	desktopRuntimeSearch = func(context.Context, string, desktopSearchEngine) ([]desktop.SearchHit, error) {
		return nil, fmt.Errorf("Baidu returned no parseable results (possibly captcha page)")
	}

	_, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err == nil {
		t.Fatal("a search that could not run must be an error, not an empty result set")
	}
	if !strings.Contains(err.Error(), "the runtime") {
		t.Fatalf("the error must name the runtime that ran the search: %v", err)
	}
	if strings.Contains(err.Error(), "this desktop's network") {
		t.Fatalf("the error must not blame the desktop’s network for a runtime failure: %v", err)
	}
}

func TestDesktopSearchAsksTheSamePageTheRuntimeAsks(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	var pageCalls []string
	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		pageCalls = append(pageCalls, rawURL)
		if strings.Contains(rawURL, "bing.com") {
			return `<ol id="b_results"><li class="b_algo"><h2><a href="https://go.dev/">The Go Programming Language</a></h2></li></ol>`, 200, "text/html", nil
		}
		return "<html></html>", 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "https://go.dev/") {
		t.Fatalf("output = %q", out)
	}
	// The container must ask the page the runtime asks, so both stacks read
	// the same markup.
	if len(pageCalls) == 0 || !strings.Contains(pageCalls[0], "cn.bing.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
}

func TestDesktopSearchReportsAFailedSearch(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(context.Context, string, string, string) (string, int, string, error) {
		return "", 0, "", fmt.Errorf("proxy refused the connection")
	}

	_, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err == nil {
		t.Fatal("a search that could not run must be an error, not an empty result set")
	}
	if !strings.Contains(err.Error(), "proxy refused") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "no results") {
		t.Fatalf("a failed search must not read as an empty result set: %v", err)
	}
}

func TestDesktopSearchReportsAnEmptyPage(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(context.Context, string, string, string) (string, int, string, error) {
		return "", 200, "text/html", nil
	}

	_, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err == nil {
		t.Fatal("an empty page must be an error, not an empty result set")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "no results") {
		t.Fatalf("an empty page must not read as an empty result set: %v", err)
	}
}

func TestDesktopSearchSurfacesTheWakeFault(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(context.Context, string, string, string) (string, int, string, error) {
		return "", 0, "", desktopbot.AsleepError{}
	}

	_, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err == nil {
		t.Fatal("a sleeping desktop must be an error")
	}
	if !strings.Contains(err.Error(), "系统故障") {
		t.Fatalf("the wake fault must reach the caller: %v", err)
	}
	if strings.Contains(err.Error(), "no results") {
		t.Fatalf("a sleeping desktop must not read as an empty result set: %v", err)
	}
}

func TestDesktopSearchNamesTheSecurityCheck(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		if strings.Contains(rawURL, "bing.com") {
			return "<html><head><title>Just a moment...</title></head><body>captcha</body></html>", 200, "text/html", nil
		}
		return "<html></html>", 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "blocked") {
		t.Fatalf("output = %q", out)
	}
	if strings.Contains(out, "returned no results") {
		t.Fatalf("a blocked page must not read as an empty result set: %q", out)
	}
}

func TestDesktopSearchNamesALayoutDrift(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		if strings.Contains(rawURL, "bing.com") {
			return `<ol id="b_results"><li class="b_something_else"></li></ol>`, 200, "text/html", nil
		}
		return "<html></html>", 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "layout changed") {
		t.Fatalf("output = %q", out)
	}
	if strings.Contains(out, "returned no results") {
		t.Fatalf("a page that could not be read must not read as an empty result set: %q", out)
	}
}

// desktopTestNoRuntimeSearch keeps the runtime-side engine out of the
// network. A test that wants it stubs desktopRuntimeSearch itself.
func desktopTestNoRuntimeSearch() func() {
	previous := desktopRuntimeSearch
	desktopRuntimeSearch = func(context.Context, string, desktopSearchEngine) ([]desktop.SearchHit, error) {
		return nil, nil
	}
	return func() { desktopRuntimeSearch = previous }
}

// TestDesktopSearchRefetchesBingFromTheInternationalEntry pins the retry
// the plain Bing entry needs from an overseas exit IP: the first page
// carries the results container but no result item, and the international
// entry answers with the result.
func TestDesktopSearchRefetchesBingFromTheInternationalEntry(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = func(string, string) (corelib.WebSearchStrategy, bool) {
		return desktopTestStrategy(
			corelib.WebSearchEngineConfig{ID: "bing_cn", Enabled: true, Priority: 1, Transport: corelib.WebSearchTransportHTTPHTML},
		), true
	}
	var calls []string
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		calls = append(calls, rawURL)
		if strings.Contains(rawURL, "ensearch=1") {
			return `<ol id="b_results"><li class="b_algo"><h2><a href="https://go.dev/">The Go Programming Language</a></h2><div class="b_caption"><p>Build systems with Go.</p></div></li></ol>`, 200, "text/html", nil
		}
		// The plain entry answers an overseas visitor with the Bing home
		// page: the query stays in the URL, no search is run, and the
		// page carries no result block at all (measured 2026-12-14 on
		// the hub3 node).
		return `<!doctype html><html lang="zh"><head><title>搜索 - Microsoft 必应</title></head><body><form id="sb_form"></form></body></html>`, 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("page calls = %#v, want the plain entry and the international entry", calls)
	}
	if !strings.Contains(out, "The Go Programming Language") {
		t.Fatalf("output = %q", out)
	}
}

// TestDesktopSearchReadsAnEmptyAnswerAsNoResults keeps the China edition's
// 「没有与此相关的结果」 from being reported as a layout change: the engine
// answered, it just had nothing, and the run has to go on to the next engine.
func TestDesktopSearchReadsAnEmptyAnswerAsNoResults(t *testing.T) {
	t.Cleanup(desktopTestNoRuntimeSearch())
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = func(string, string) (corelib.WebSearchStrategy, bool) {
		return desktopTestStrategy(
			corelib.WebSearchEngineConfig{ID: "bing_cn", Enabled: true, Priority: 1, Transport: corelib.WebSearchTransportHTTPHTML},
		), true
	}
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		return `<ol id="b_results"><li class="b_no"><h1>没有与此相关的结果</h1></li></ol>`, 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if strings.Contains(out, "layout changed") {
		t.Fatalf("an engine that answered with no results must not read as a layout change: %q", out)
	}
	if !strings.Contains(out, "returned no results") {
		t.Fatalf("output = %q", out)
	}
}

// TestDesktopSearchGoesOnAfterABlockedRuntimePage keeps one blocked page
// from failing the whole search: the engine that answers with a security
// check did not answer, so the run goes on with the next engine.
func TestDesktopSearchGoesOnAfterABlockedRuntimePage(t *testing.T) {
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	previousRuntime := desktopRuntimeSearch
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
		desktopRuntimeSearch = previousRuntime
	})

	desktopUserSearchStrategy = func(string, string) (corelib.WebSearchStrategy, bool) {
		return desktopTestStrategy(
			corelib.WebSearchEngineConfig{ID: "baidu", Enabled: true, Priority: 1, Transport: corelib.WebSearchTransportHTTPHTML},
		), true
	}
	desktopRuntimeSearch = func(context.Context, string, desktopSearchEngine) ([]desktop.SearchHit, error) {
		return nil, fmt.Errorf("%w: Baidu returned no parseable results (possibly captcha page)", websearch.ErrSearchPageBlocked)
	}
	var calls []string
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		calls = append(calls, rawURL)
		return `<html><body><a class="result__a" href="https://example.com/ddg">Duck Result</a></body></html>`, 200, "text/html", nil
	}

	out, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang")
	if err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if !strings.Contains(out, "Duck Result") {
		t.Fatalf("output = %q", out)
	}
	if len(calls) != 1 || !strings.Contains(calls[0], "duckduckgo.com") {
		t.Fatalf("page calls = %#v, want the DuckDuckGo net", calls)
	}
}
func TestDesktopStoredSearchStrategyNeedsAStoredStrategy(t *testing.T) {
	if _, ok := desktopStoredSearchStrategy(corelib.AppConfig{}); ok {
		t.Fatal("an account without a strategy must keep the legacy search path")
	}
	strategy, ok := desktopStoredSearchStrategy(corelib.AppConfig{WebSearchStrategy: websearch.DefaultMBotSearchStrategy()})
	if !ok {
		t.Fatal("the MBot default strategy must be accepted")
	}
	if len(strategy.Engines) == 0 {
		t.Fatal("the stored strategy lost its engines")
	}
}
