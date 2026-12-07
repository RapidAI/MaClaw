package websearch

import (
	"strings"
	"testing"
)

func TestSearchPageURLsUseTheRuntimeEndpoints(t *testing.T) {
	bing, err := BingSearchURL("golang", 5)
	if err != nil {
		t.Fatalf("BingSearchURL: %v", err)
	}
	if !strings.HasPrefix(bing, defaultBingSearchURL) || !strings.Contains(bing, "q=golang") {
		t.Fatalf("bing url = %q", bing)
	}
	baidu, err := BaiduSearchURL("golang", 5)
	if err != nil {
		t.Fatalf("BaiduSearchURL: %v", err)
	}
	if !strings.HasPrefix(baidu, defaultBaiduSearchURL) || !strings.Contains(baidu, "wd=golang") {
		t.Fatalf("baidu url = %q", baidu)
	}
	ddg, err := DuckDuckGoSearchURL("golang", 5)
	if err != nil {
		t.Fatalf("DuckDuckGoSearchURL: %v", err)
	}
	if !strings.Contains(ddg, "duckduckgo.com/html/") || !strings.Contains(ddg, "q=golang") {
		t.Fatalf("ddg url = %q", ddg)
	}
	for _, bad := range []string{"", "   ", "a\nb"} {
		if _, err := BingSearchURL(bad, 5); err == nil {
			t.Fatalf("query %q must be refused", bad)
		}
	}
}

func TestSearchPageURLEscapesTheQuery(t *testing.T) {
	bing, err := BingSearchURL("golang generics", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bing, "q=golang+generics") {
		t.Fatalf("bing url = %q", bing)
	}
	bing, err = BingSearchURL("百度 测试", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bing, "q=%E7%99%BE%E5%BA%A6+%E6%B5%8B%E8%AF%95") {
		t.Fatalf("bing url = %q", bing)
	}
	baidu, err := BaiduSearchURL("golang generics", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(baidu, "wd=golang+generics") {
		t.Fatalf("baidu url = %q", baidu)
	}
}

func TestSearchPageQueryRefusesBadQueries(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"line\nbreak",
		"nul\x00byte",
		strings.Repeat("x", 501),
	}
	for _, query := range bad {
		if _, err := SearchPageQuery(query); err == nil {
			t.Fatalf("query %q must be refused", query)
		}
	}
	// A query at the cap is still accepted.
	if _, err := SearchPageQuery(strings.Repeat("x", 500)); err != nil {
		t.Fatalf("a query at the cap must be accepted: %v", err)
	}
}

func TestBrowserHeaderLinesCarryABrowserAgent(t *testing.T) {
	lines := BrowserHeaderLines()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)") {
		t.Fatalf("the agent is not a browser one: %q", joined)
	}
	if !strings.Contains(joined, "Accept-Language:") {
		t.Fatalf("the fetch has no language header: %q", joined)
	}
	if len(lines) != len(browserLikeHeaders()) {
		t.Fatalf("lines = %d, headers = %d", len(lines), len(browserLikeHeaders()))
	}
	if again := BrowserHeaderLines(); strings.Join(again, "\n") != joined {
		t.Fatal("the header order must be stable")
	}
}

func TestParseResultsHTMLReadTheEnginePages(t *testing.T) {
	bing := `<ol id="b_results"><li class="b_algo"><h2><a href="https://go.dev/">The Go Programming Language</a></h2><div class="b_caption"><p>Go is a language</p></div></li></ol>`
	hits := ParseBingResultsHTML(bing, 5)
	if len(hits) != 1 || hits[0].URL != "https://go.dev/" {
		t.Fatalf("bing hits = %#v", hits)
	}
	baidu := `<div class="result c-container" mu="https://go.dev/"><h3 class="t"><a href="/link?url=x">Go</a></h3></div>`
	hits = ParseBaiduResultsHTML(baidu, 5)
	if len(hits) != 1 || hits[0].URL != "https://go.dev/" {
		t.Fatalf("baidu hits = %#v", hits)
	}
	ddg := `<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2F&amp;rut=1">Go <b>site</b></a>`
	hits = ParseDuckDuckGoResultsHTML(ddg, 5)
	if len(hits) != 1 || hits[0].URL != "https://go.dev/" {
		t.Fatalf("ddg hits = %#v", hits)
	}
}

func TestBodyContainsAntiBotMarkerFindsTheSecurityCheck(t *testing.T) {
	if !BodyContainsAntiBotMarker([]byte("<title>百度安全验证</title>")) {
		t.Fatal("the baidu security page must be recognized")
	}
	if BodyContainsAntiBotMarker([]byte(`<ol id="b_results"></ol>`)) {
		t.Fatal("a result page is not a challenge")
	}
}
