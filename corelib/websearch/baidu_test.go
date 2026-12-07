package websearch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBaiduMobileSearchURLCarriesTheQuery(t *testing.T) {
	got, err := BaiduMobileSearchURL("golang generics", 8)
	if err != nil {
		t.Fatalf("BaiduMobileSearchURL: %v", err)
	}
	if !strings.HasPrefix(got, baiduMobileSearchURL) || !strings.Contains(got, "wd=golang+generics") {
		t.Fatalf("url = %q", got)
	}
	if _, err := BaiduMobileSearchURL("line\nbreak", 8); err == nil {
		t.Fatal("a line break must be refused")
	}
}

func TestBaiduStrategyBaseURLUsesTheMobilePage(t *testing.T) {
	if got := baiduStrategyBaseURL(""); got != baiduMobileSearchURL {
		t.Fatalf("base URL = %q, want the mobile page", got)
	}
	if got := baiduStrategyBaseURL(defaultBaiduSearchURL); got != baiduMobileSearchURL {
		t.Fatalf("base URL = %q, want the mobile page", got)
	}
	if got := baiduStrategyBaseURL("https://baidu.example/s"); got != "https://baidu.example/s" {
		t.Fatalf("base URL = %q, want the configured endpoint", got)
	}
}

// The mobile page answers a mobile agent with results and needs no
// cookie, so one search costs one request and keeps no cookie state.
func TestBaiduMobilePageAsksWithTheMobileAgentAndNoCookie(t *testing.T) {
	var gotAgent, gotCookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAgent = r.Header.Get("User-Agent")
		gotCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<div class="result c-container" mu="http://go.dev/"><h3 class="t"><a href="http://go.dev/">The Go Programming Language</a></h3></div>`))
	}))
	t.Cleanup(srv.Close)

	results, err := searchBaiduMobilePage(context.Background(), "golang", 3, srv.URL)
	if err != nil {
		t.Fatalf("searchBaiduMobilePage: %v", err)
	}
	if len(results) != 1 || results[0].URL != "http://go.dev/" {
		t.Fatalf("results = %#v", results)
	}
	if gotAgent != BaiduMobileUserAgent {
		t.Fatalf("agent = %q, want the mobile agent", gotAgent)
	}
	if strings.Contains(gotCookie, "BAIDUID") {
		t.Fatalf("cookie = %q, want no Baidu cookie", gotCookie)
	}
}

func TestSearchEnginePageKnowsBaiduOnly(t *testing.T) {
	if _, err := SearchEnginePage(t.Context(), "bing_cn", "golang", 8); err == nil {
		t.Fatal("Bing has no runtime page: it is read through the desktop's network")
	}
}
