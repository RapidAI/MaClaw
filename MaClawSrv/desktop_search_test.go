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
	// The stored list held baidu only; the DuckDuckGo net is the last
	// resort, so it still runs when the stored engine returns nothing.
	if len(pageCalls) != 2 || !strings.Contains(pageCalls[0], "baidu.com") || !strings.Contains(pageCalls[1], "duckduckgo.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
}

func TestDesktopSearchWithoutAStoredStrategyUsesBingFirst(t *testing.T) {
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
		return "<html></html>", 200, "text/html", nil
	}

	if _, err := desktopSearch(context.Background(), "tenant-a", "alice", "golang"); err != nil {
		t.Fatalf("desktopSearch: %v", err)
	}
	if len(pageCalls) != 3 {
		t.Fatalf("page calls = %#v, want bing, baidu and the duckduckgo net", pageCalls)
	}
	if !strings.Contains(pageCalls[0], "bing.com") || !strings.Contains(pageCalls[1], "baidu.com") {
		t.Fatalf("page calls = %#v", pageCalls)
	}
}

func TestDesktopSearchReadsTheRuntimeEnginePage(t *testing.T) {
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
	previousStrategy := desktopUserSearchStrategy
	previousHTTP := desktopRemoteHTTP
	t.Cleanup(func() {
		desktopUserSearchStrategy = previousStrategy
		desktopRemoteHTTP = previousHTTP
	})

	desktopUserSearchStrategy = nil
	desktopRemoteHTTP = func(_ context.Context, _, _, rawURL string) (string, int, string, error) {
		if strings.Contains(rawURL, "baidu.com") {
			return "<html><head><title>百度安全验证</title></head><body>captcha</body></html>", 200, "text/html", nil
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
