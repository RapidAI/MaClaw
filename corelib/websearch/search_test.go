package websearch

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib"
)

// disableBingBaidu mocks Bing and Baidu endpoints to return 503 so tests can
// exercise the remaining DuckDuckGo fallback path deterministically.
// Returns a cleanup function that restores the original URLs.
func disableBingBaidu(t *testing.T) func() {
	t.Helper()
	origBing := defaultBingSearchURL
	origBaidu := defaultBaiduSearchURL
	origBaiduMobile := baiduMobileSearchURL
	origLastGood := lastGoodEndpointName

	unavailableServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable in test", http.StatusServiceUnavailable)
	}))
	defaultBingSearchURL = unavailableServer.URL
	defaultBaiduSearchURL = unavailableServer.URL
	baiduMobileSearchURL = unavailableServer.URL
	lastGoodEndpointMu.Lock()
	lastGoodEndpointName = ""
	lastGoodEndpointMu.Unlock()

	return func() {
		defaultBingSearchURL = origBing
		defaultBaiduSearchURL = origBaidu
		baiduMobileSearchURL = origBaiduMobile
		lastGoodEndpointMu.Lock()
		lastGoodEndpointName = origLastGood
		lastGoodEndpointMu.Unlock()
		unavailableServer.Close()
	}
}

func TestSearchWithProvider_Brave(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Subscription-Token"); got != "brave-key" {
			t.Fatalf("X-Subscription-Token = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"web":{"results":[{"title":"Brave Result","url":"https://example.com/brave","description":"brave snippet"}]}}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "brave", Key: "brave-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Brave Result" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchWithProvider_BravePreservesBaseURLQueryParameters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("region"); got != "cn" {
			t.Errorf("region = %q, want cn", got)
		}
		if got := r.URL.Query().Get("q"); got != "golang search" {
			t.Errorf("q = %q, want golang search", got)
		}
		if got := r.URL.Query().Get("count"); got != "5" {
			t.Errorf("count = %q, want 5", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"web":{"results":[{"title":"Result","url":"https://example.com","description":"ok"}]}}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang search", 5, corelib.WebSearchProvider{
		Type: "brave", Key: "brave-key", BaseURL: server.URL + "/search?region=cn",
	})
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %#v, error = %v", results, err)
	}
}

func TestSearchWithProvider_TinyFishPreservesBaseURLQueryParameters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("region"); got != "cn" {
			t.Errorf("region = %q, want cn", got)
		}
		if got := r.URL.Query().Get("query"); got != "golang search" {
			t.Errorf("query = %q, want golang search", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Result","url":"https://example.com","snippet":"ok"}]}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang search", 5, corelib.WebSearchProvider{
		Type: "tinyfish", Key: "tinyfish-key", BaseURL: server.URL + "/search?region=cn",
	})
	if err != nil || len(results) != 1 {
		t.Fatalf("results = %#v, error = %v", results, err)
	}
}

func TestDeriveTinyFishFetchURLDoesNotRewriteQueryValues(t *testing.T) {
	got := deriveTinyFishFetchURL("https://proxy.example/search?route=search-v1")
	want := "https://proxy.example/fetch?route=search-v1"
	if got != want {
		t.Fatalf("deriveTinyFishFetchURL() = %q, want %q", got, want)
	}
}

func TestTestProvider_BraveRejectsBadKeyWithoutFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Subscription-Token"); got != "bad-key" {
			t.Fatalf("X-Subscription-Token = %q, want bad-key", got)
		}
		http.Error(w, "invalid subscription token", http.StatusUnauthorized)
	}))
	defer server.Close()

	err := TestProvider(context.Background(), corelib.WebSearchProvider{Type: "brave", Key: "bad-key", BaseURL: server.URL})
	if err == nil {
		t.Fatal("TestProvider() error = nil, want failure")
	}
	if !strings.Contains(err.Error(), "Brave returned HTTP 401") {
		t.Fatalf("TestProvider() error = %v, want Brave HTTP 401", err)
	}
}

func TestTestProvider_DuckDuckGoHTTP202ChallengeFailsClearly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`<html><body><div class="anomaly-modal__title">Unfortunately, bots use DuckDuckGo too.</div><form id="challenge-form"></form></body></html>`))
	}))
	defer server.Close()

	err := TestProvider(context.Background(), corelib.WebSearchProvider{Type: "duckduckgo", BaseURL: server.URL})
	if err == nil {
		t.Fatal("TestProvider() error = nil, want challenge failure")
	}
	// The anti-bot chain must surface the challenge clearly (and escalate
	// through browser headers / fingerprint before giving up) rather than
	// returning the anomaly page as if it were search results.
	if !strings.Contains(err.Error(), "challenge") {
		t.Fatalf("TestProvider() error = %v, want challenge error", err)
	}
}

func TestTestProvider_DuckDuckGoUnparseablePageFailsClearly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body>unexpected response</body></html>`))
	}))
	defer server.Close()

	err := TestProvider(context.Background(), corelib.WebSearchProvider{Type: "duckduckgo", BaseURL: server.URL})
	if err == nil || !strings.Contains(err.Error(), "no parseable results") {
		t.Fatalf("TestProvider() error = %v, want unparseable-result error", err)
	}
}

func TestSearchWithProvider_Serper(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-KEY"); got != "serper-key" {
			t.Fatalf("X-API-KEY = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"organic":[{"title":"Serper Result","link":"https://example.com/serper","snippet":"serper snippet"}]}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "serper", Key: "serper-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Serper Result" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchWithProvider_SerperKeepsDirectAnswerAheadOfOrganic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answerBox": {
				"title": "Beijing",
				"temperature": 18,
				"unit": "Celsius",
				"humidity": "40%",
				"wind": "12 km/h",
				"weather": "Clear",
				"air_quality": {"text": "Good"},
				"link": "https://weather.example/beijing",
				"thumbnail": "https://example.com/thumb.png"
			},
			"knowledgeGraph": {
				"title": "Beijing",
				"description": "Beijing is a city.",
				"descriptionLink": "https://example.com/baike",
				"attributes": {"Population": "21 million"}
			},
			"organic": [
				{"title": "北京百科", "link": "https://example.com/baike", "snippet": "北京是首都"}
			]
		}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("北京天气", 5, corelib.WebSearchProvider{Type: "serper", Key: "serper-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want the direct answer and the attribute card", results)
	}
	first := results[0]
	if first.URL != "https://weather.example/beijing" {
		t.Fatalf("direct answer URL = %q", first.URL)
	}
	for _, want := range []string{"temperature: 18", "wind: 12 km/h", "humidity: 40%", "air_quality.text: Good"} {
		if !strings.Contains(first.Snippet, want) {
			t.Fatalf("direct answer snippet %q missing %q", first.Snippet, want)
		}
	}
	if strings.Contains(first.Snippet, "thumb.png") {
		t.Fatalf("direct answer kept a thumbnail: %q", first.Snippet)
	}
	if !strings.Contains(results[1].Snippet, "attributes.Population: 21 million") || strings.Contains(results[1].Snippet, "Beijing is a city.") {
		t.Fatalf("knowledge graph = %+v", results[1])
	}
	// The organic page shares the knowledge-graph descriptionLink. A second
	// row would be dropped by canonical-URL merge, so the page fact stays on
	// the earlier result and the encyclopedia description stays out.
	if results[1].URL != "https://example.com/baike" || !strings.Contains(results[1].Snippet, "北京是首都") {
		t.Fatalf("same-URL organic fact = %+v", results[1])
	}
	for _, result := range results {
		if result.Title == "北京百科" {
			t.Fatalf("organic row stayed separate: %+v", results)
		}
	}
}

func TestSearchWithProvider_SerperFoldsOrganicSnippetOntoSameCanonicalURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answerBox": {"title":"Forecast","snippet":"forecast page","link":"https://weather.example/beijing/"},
			"organic": [
				{"title":"北京天气预报","link":"https://weather.example/beijing","snippet":"小雨 13/2℃"},
				{"title":"重复","link":"https://weather.example/beijing?utm_source=x","snippet":"forecast page"},
				{"title":"Other","link":"https://example.com/other","snippet":"unrelated"}
			]
		}`))
	}))
	defer server.Close()

	provider := corelib.WebSearchProvider{Type: "serper", Key: "serper-key", BaseURL: server.URL}
	results, err := SearchWithProvider("forecast", 5, provider)
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want the folded page and the other hit", results)
	}
	if results[0].URL != "https://weather.example/beijing/" || results[0].Title != "Forecast" {
		t.Fatalf("direct answer identity = %+v", results[0])
	}
	if !strings.Contains(results[0].Snippet, "forecast page") || !strings.Contains(results[0].Snippet, "小雨 13/2℃") {
		t.Fatalf("folded snippet = %q", results[0].Snippet)
	}
	if strings.Count(results[0].Snippet, "forecast page") != 1 {
		t.Fatalf("folded snippet repeated the answer box: %q", results[0].Snippet)
	}
	if results[1].URL != "https://example.com/other" || results[1].Snippet != "unrelated" {
		t.Fatalf("other page = %+v", results[1])
	}

	capped, err := SearchWithProvider("forecast", 1, provider)
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(capped) != 1 || !strings.Contains(capped[0].Snippet, "小雨 13/2℃") {
		t.Fatalf("row budget dropped the same-URL fact: %+v", capped)
	}
}

func TestSearchWithProvider_SerperFeaturedSnippetIsADirectAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answerBox":{"title":"Capital","snippet":"Beijing is the capital.","link":"https://example.com/wiki"}}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("capital", 5, corelib.WebSearchProvider{Type: "serper", Key: "serper-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Capital" || results[0].Snippet != "Beijing is the capital." || results[0].URL != "https://example.com/wiki" {
		t.Fatalf("featured snippet = %+v", results)
	}
}

func TestJoinSearchSnippetsKeepsShortFactWhenLeadFillsTheCap(t *testing.T) {
	lead := strings.Repeat("甲", serperSnippetLimit)
	got := joinSearchSnippets(lead, "小雨 13/2℃")
	if !strings.Contains(got, "小雨 13/2℃") {
		t.Fatalf("folded fact was cut: %q", got)
	}
	if len([]rune(got)) > serperSnippetLimit {
		t.Fatalf("joined len = %d", len([]rune(got)))
	}

	page := strings.Repeat("乙", serperSnippetLimit)
	kept := joinSearchSnippets("temperature: 18", page)
	if !strings.Contains(kept, "temperature: 18") || !strings.Contains(kept, "乙") {
		t.Fatalf("short direct answer was replaced by the page: %q", kept)
	}
	if len([]rune(kept)) > serperSnippetLimit {
		t.Fatalf("joined len = %d", len([]rune(kept)))
	}
}

func TestSearchWithProvider_SerperFoldsAttributeCardOntoSameCanonicalURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answerBox": {"title":"Forecast","snippet":"forecast page","link":"https://weather.example/beijing"},
			"knowledgeGraph": {
				"title":"Beijing",
				"description":"Beijing is a city.",
				"descriptionLink":"https://weather.example/beijing/",
				"attributes":{"Wind":"3 m/s"}
			},
			"organic": [
				{"title":"百科","link":"https://weather.example/beijing?utm_source=s","snippet":"小雨 13/2℃"}
			]
		}`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("forecast", 5, corelib.WebSearchProvider{Type: "serper", Key: "serper-key", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v, want one row for the shared page", results)
	}
	snippet := results[0].Snippet
	for _, want := range []string{"forecast page", "attributes.Wind: 3 m/s", "小雨 13/2℃"} {
		if !strings.Contains(snippet, want) {
			t.Fatalf("snippet %q missing %q", snippet, want)
		}
	}
	if strings.Contains(snippet, "Beijing is a city.") {
		t.Fatalf("encyclopedia description was projected: %q", snippet)
	}
}

func TestMergeKeepsDirectAnswerWithoutURL(t *testing.T) {
	got := mergeSearchResultsPrefer(nil, []SearchResult{
		{Title: "Direct answer", Snippet: "temperature: 18; wind: 3 m/s"},
		{Title: "百科", URL: "https://example.com/baike", Snippet: "北京是首都"},
		{Title: "Unsafe", URL: "javascript:alert(1)", Snippet: "bad"},
	}, 5, "")
	if len(got) != 2 {
		t.Fatalf("merged = %+v, want the urlless fact and the organic page", got)
	}
	if got[0].Snippet != "temperature: 18; wind: 3 m/s" || got[1].URL != "https://example.com/baike" {
		t.Fatalf("merged = %+v", got)
	}
}

func TestMergeKeepsFirstSnippetForSameCanonicalURL(t *testing.T) {
	got := mergeSearchResultsPrefer(nil, []SearchResult{
		{Title: "Direct", URL: "https://weather.example/beijing/", Snippet: "forecast page"},
		{Title: "Organic", URL: "https://weather.example/beijing", Snippet: "小雨 13/2℃"},
	}, 5, "")
	if len(got) != 1 || got[0].Snippet != "forecast page" {
		t.Fatalf("merged = %+v, want the first row only", got)
	}
}

func TestSearchWithProvider_DuckDuckGo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/ddg">Duck Result</a><a class="result__snippet">duck snippet</a></body></html>`))
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "duckduckgo", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Duck Result" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchWithProvider_FallbackOnMissingKey(t *testing.T) {
	cleanup := disableBingBaidu(t)
	defer cleanup()
	legacyURL := defaultLegacySearchURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/fallback">Fallback Result</a><a class="result__snippet">fallback snippet</a></body></html>`))
	}))
	defaultLegacySearchURL = server.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		server.Close()
	}()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "brave"})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Fallback Result" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchWithProvider_ProviderErrorFallsBackToDirectSearch(t *testing.T) {
	cleanup := disableBingBaidu(t)
	defer cleanup()
	legacyURL := defaultLegacySearchURL
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/direct-fallback">Direct Fallback</a><a class="result__snippet">direct fallback snippet</a></body></html>`))
	}))
	defaultLegacySearchURL = legacyServer.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		legacyServer.Close()
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key", http.StatusUnauthorized)
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "serper", Key: "bad", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Direct Fallback" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchWithProvider_DirectFallbackUsesAlternateFailureDomain(t *testing.T) {
	cleanup := disableBingBaidu(t)
	defer cleanup()
	legacyURL := defaultLegacySearchURL
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/alternate">Alternate Direct</a></body></html>`))
	}))
	defaultLegacySearchURL = legacyServer.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		legacyServer.Close()
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key", http.StatusUnauthorized)
	}))
	defer server.Close()

	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "serper", Key: "bad", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if len(results) != 1 || results[0].Title != "Alternate Direct" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestDirectFallbackChainTimesOutSlowFinalEndpoint(t *testing.T) {
	cleanup := disableBingBaidu(t)
	defer cleanup()
	legacyURL := defaultLegacySearchURL
	oldDirectEndpointTimeout := directEndpointSearchTimeout
	directEndpointSearchTimeout = 20 * time.Millisecond

	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/slow">Slow Direct</a></body></html>`))
	}))
	defaultLegacySearchURL = legacyServer.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		directEndpointSearchTimeout = oldDirectEndpointTimeout
		legacyServer.Close()
	}()

	start := time.Now()
	_, err := Search("golang", 5)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("Search() error = %v, want final endpoint timeout", err)
	}
	if elapsed >= 80*time.Millisecond {
		t.Fatalf("Search() took %s, want bounded endpoint timeout", elapsed)
	}
}

func TestFallbackDirectSearchRespectsParentContextAfterProviderError(t *testing.T) {
	legacyURL := defaultLegacySearchURL
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/canceled-context">Canceled Context</a><a class="result__snippet">canceled context snippet</a></body></html>`))
	}))
	defaultLegacySearchURL = legacyServer.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		legacyServer.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := fallbackDirectSearch(ctx, ctx, "golang", 5, corelib.WebSearchProvider{Type: "serper"}, context.Canceled, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("err = %v, want context canceled", err)
	}
}

func TestSearchWithProvider_ProviderTimeoutStillFallsBackWithinGlobalBudget(t *testing.T) {
	cleanup := disableBingBaidu(t)
	defer cleanup()
	legacyURL := defaultLegacySearchURL
	oldSearchTimeout := searchTimeout
	oldProviderSearchTimeout := providerSearchTimeout
	oldFallbackSearchTimeout := fallbackSearchTimeout

	searchTimeout = 250 * time.Millisecond
	providerSearchTimeout = 20 * time.Millisecond
	fallbackSearchTimeout = 150 * time.Millisecond

	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/timeout-direct">Timeout Direct</a><a class="result__snippet">timeout direct snippet</a></body></html>`))
	}))
	defaultLegacySearchURL = legacyServer.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		searchTimeout = oldSearchTimeout
		providerSearchTimeout = oldProviderSearchTimeout
		fallbackSearchTimeout = oldFallbackSearchTimeout
		legacyServer.Close()
	}()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"organic":[{"title":"Slow Result","link":"https://example.com/slow","snippet":"slow snippet"}]}`))
	}))
	defer server.Close()

	start := time.Now()
	results, err := SearchWithProvider("golang", 5, corelib.WebSearchProvider{Type: "serper", Key: "slow", BaseURL: server.URL})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("SearchWithProvider() error = %v", err)
	}
	if elapsed >= 80*time.Millisecond {
		t.Fatalf("SearchWithProvider() took %s, want provider timeout plus quick fallback", elapsed)
	}
	if len(results) != 1 || results[0].Title != "Timeout Direct" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestSearchRejectsEmptyQuery(t *testing.T) {
	_, err := SearchWithProvider("   ", 5, corelib.WebSearchProvider{Type: "duckduckgo"})
	if err == nil || err.Error() != "query is empty" {
		t.Fatalf("err = %v, want query is empty", err)
	}
}

func TestSearchDirectLegacy_UsesOverrideURL(t *testing.T) {
	legacyURL := defaultLegacySearchURL
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><a class="result__a" href="https://example.com/direct">Direct Result</a><a class="result__snippet">direct snippet</a></body></html>`))
	}))
	defaultLegacySearchURL = server.URL
	defer func() {
		defaultLegacySearchURL = legacyURL
		server.Close()
	}()

	results, err := searchDirectLegacy(context.Background(), "golang", 5)
	if err != nil {
		t.Fatalf("searchDirectLegacy() error = %v", err)
	}
	if len(results) != 1 || results[0].URL != "https://example.com/direct" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestExtractAttrRequiresAttributeBoundary(t *testing.T) {
	anchor := `<a data-href="https://example.com/wrong" href="https://example.com/right">Result</a>`
	if got := extractAttr(anchor, "href"); got != "https://example.com/right" {
		t.Fatalf("extractAttr() = %q, want right href", got)
	}
}

func TestPrepareSearchCapsMaxResults(t *testing.T) {
	query, maxResults, _, cancel, err := prepareSearch(context.Background(), "golang", 99)
	if err != nil {
		t.Fatalf("prepareSearch() error = %v", err)
	}
	defer cancel()
	if query != "golang" || maxResults != 20 {
		t.Fatalf("query=%q maxResults=%d", query, maxResults)
	}
}

func TestApplyContentWindowUsesRuneOffsets(t *testing.T) {
	result := &FetchResult{Content: "\u7532\u4e59\u4e19\u4e01\u620a"}
	applyContentWindow(result, 1, 2)
	if result.Content != "\u4e59\u4e19" {
		t.Fatalf("Content = %q", result.Content)
	}
	if result.TotalChars != 5 {
		t.Fatalf("TotalChars = %d", result.TotalChars)
	}
	if !result.Truncated || !result.HasMore {
		t.Fatalf("Truncated=%t HasMore=%t", result.Truncated, result.HasMore)
	}
	if result.NextOffset != 3 {
		t.Fatalf("NextOffset = %d", result.NextOffset)
	}
}

func TestApplyContentWindowFinishedReadEndsAtTotal(t *testing.T) {
	body := "abcde"
	full := &FetchResult{Content: body}
	applyContentWindow(full, 0, 0)
	if full.Truncated || full.HasMore || full.NextOffset != 5 || full.TotalChars != 5 || full.Content != "abcde" {
		t.Fatalf("full window = content %q truncated %t hasMore %t next %d total %d", full.Content, full.Truncated, full.HasMore, full.NextOffset, full.TotalChars)
	}
	if unsafe.StringData(full.Content) != unsafe.StringData(body) {
		t.Fatal("full window copied the text")
	}
	last := &FetchResult{Content: "abcde"}
	applyContentWindow(last, 3, 10)
	if last.Content != "de" || last.Truncated || last.HasMore || last.NextOffset != 5 || last.TotalChars != 5 {
		t.Fatalf("last window = content %q truncated %t hasMore %t next %d total %d", last.Content, last.Truncated, last.HasMore, last.NextOffset, last.TotalChars)
	}
	past := &FetchResult{Content: "abc"}
	applyContentWindow(past, 9, 4)
	if past.Content != "" || past.TotalChars != 3 || past.NextOffset != 3 || past.Truncated || past.HasMore {
		t.Fatalf("past end = content %q truncated %t hasMore %t next %d total %d", past.Content, past.Truncated, past.HasMore, past.NextOffset, past.TotalChars)
	}
}

func TestApplyContentWindowKeepsValidBytesAndReplacesInvalid(t *testing.T) {
	body := "甲乙丙丁戊"
	partial := &FetchResult{Content: body}
	applyContentWindow(partial, 1, 2)
	if partial.Content != "乙丙" || partial.TotalChars != 5 || partial.NextOffset != 3 || !partial.Truncated || !partial.HasMore {
		t.Fatalf("partial = content %q total %d next %d truncated %t", partial.Content, partial.TotalChars, partial.NextOffset, partial.Truncated)
	}
	if unsafe.Pointer(unsafe.StringData(partial.Content)) != unsafe.Add(unsafe.Pointer(unsafe.StringData(body)), len("甲")) {
		t.Fatal("partial window copied the text")
	}

	raw := "a\xffb\xffc"
	invalid := &FetchResult{Content: raw}
	applyContentWindow(invalid, 1, 2)
	if invalid.Content != "\uFFFDb" || invalid.TotalChars != 5 || invalid.NextOffset != 3 || !invalid.Truncated || !invalid.HasMore {
		t.Fatalf("invalid = content %q total %d next %d truncated %t hasMore %t", invalid.Content, invalid.TotalChars, invalid.NextOffset, invalid.Truncated, invalid.HasMore)
	}
	whole := &FetchResult{Content: raw}
	applyContentWindow(whole, 0, 0)
	if whole.Content != string([]rune(raw)) || whole.TotalChars != 5 || whole.NextOffset != 5 || whole.Truncated || whole.HasMore {
		t.Fatalf("invalid full = content %q total %d next %d truncated %t", whole.Content, whole.TotalChars, whole.NextOffset, whole.Truncated)
	}
}

func TestApplyFetchWindowingUsesTheSharedRuneWindow(t *testing.T) {
	body := "甲乙丙丁戊"
	result := &FetchResult{Content: body}
	applyFetchWindowing(result, 1, 2)
	if result.Content != "乙丙" || result.NextOffset != 3 || result.TotalChars != 5 || !result.HasMore {
		t.Fatalf("%+v", result)
	}
	full := &FetchResult{Content: body}
	applyFetchWindowing(full, 0, 0)
	if full.Content != body || unsafe.StringData(full.Content) != unsafe.StringData(body) || full.NextOffset != 5 || full.HasMore {
		t.Fatalf("full %+v", full)
	}
}

func TestFetchFTPCtxReturnsCancelledBeforeDial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := fetchFTPCtx(ctx, "ftp://127.0.0.1/file.txt", &FetchOptions{TimeoutS: 30})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fetchFTPCtx error = %v, want context.Canceled", err)
	}
}

func TestFetchWithChromeCtxReturnsCancelledBeforeLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := fetchWithChromeCtx(ctx, "https://example.com", &FetchOptions{RenderJS: true, TimeoutS: 30})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fetchWithChromeCtx error = %v, want context.Canceled", err)
	}
}

func TestCloseConnOnContextDoneClosesConn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	left, right := net.Pipe()
	defer right.Close()

	stop := closeConnOnContextDone(ctx, left)
	cancel()
	buf := make([]byte, 1)
	_, err := left.Read(buf)
	stop()
	stop()
	if err == nil {
		t.Fatal("left.Read succeeded after context cancellation, want closed connection error")
	}
}

func TestFetchSupportsContentWindow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Long Page</title></head><body><main>ABCDEFGHIJ</main></body></html>`))
	}))
	defer server.Close()

	result, err := Fetch(server.URL, &FetchOptions{Offset: 2, MaxChars: 4})
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if result.Title != "Long Page" {
		t.Fatalf("Title = %q", result.Title)
	}
	if result.Content != "CDEF" {
		t.Fatalf("Content = %q", result.Content)
	}
	if result.TotalChars != 10 {
		t.Fatalf("TotalChars = %d", result.TotalChars)
	}
	if !result.Truncated || !result.HasMore {
		t.Fatalf("Truncated=%t HasMore=%t", result.Truncated, result.HasMore)
	}
	if result.NextOffset != 6 {
		t.Fatalf("NextOffset = %d", result.NextOffset)
	}
}

func TestFetchMarksABodyPastTheByteCap(t *testing.T) {
	const payload = "abcd中ef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	exact, err := Fetch(server.URL, &FetchOptions{MaxBytes: int64(len(payload)), MaxChars: 0})
	if err != nil {
		t.Fatal(err)
	}
	if exact.ResponseClipped || exact.Content != payload {
		t.Fatalf("exact cap content=%q clipped=%t", exact.Content, exact.ResponseClipped)
	}

	longer, err := Fetch(server.URL, &FetchOptions{MaxBytes: 6, MaxChars: 0})
	if err != nil {
		t.Fatal(err)
	}
	if !longer.ResponseClipped || longer.Content != "abcd" || longer.HasMore || longer.Truncated {
		t.Fatalf("clipped content=%q clipped=%t hasMore=%t truncated=%t total=%d", longer.Content, longer.ResponseClipped, longer.HasMore, longer.Truncated, longer.TotalChars)
	}
}
