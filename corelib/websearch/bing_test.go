package websearch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bingResultTestPage is one Bing page with a readable result.
const bingResultTestPage = `<ol id="b_results"><li class="b_algo"><h2><a href="https://go.dev/">The Go Programming Language</a></h2><div class="b_caption"><p>Build systems with Go.</p></div></li></ol>`

// bingEmptyTestPage is the page the plain entry answers an overseas visitor
// with: the results container is there, the result item is not.
const bingEmptyTestPage = `<ol id="b_results"></ol>`

// bingHomeTestPage is the other answer an overseas visitor gets from the
// plain entry, measured 2026-12-14 on the hub3 node: a 301 to the Bing home
// page, which keeps the query in the URL and carries no result block at all.
const bingHomeTestPage = `<!doctype html><html lang="zh"><head><title>搜索 - Microsoft 必应</title></head><body><form id="sb_form"><input id="sb_form_q"/></form></body></html>`

func TestBingIntlSearchURLAsksTheInternationalEntry(t *testing.T) {
	got, err := BingIntlSearchURL("golang generics", 8)
	if err != nil {
		t.Fatalf("BingIntlSearchURL: %v", err)
	}
	if !strings.Contains(got, "ensearch=1") {
		t.Fatalf("intl url = %q, want the international entry", got)
	}
	if !strings.Contains(got, "q=golang+generics") && !strings.Contains(got, "q=golang%20generics") {
		t.Fatalf("intl url = %q, want the query", got)
	}
	if !strings.Contains(got, "count=8") {
		t.Fatalf("intl url = %q, want the result count", got)
	}
}

func TestBingPageNeedsInternationalRetry(t *testing.T) {
	cases := []struct {
		name string
		page string
		want bool
	}{
		{"container without a result", bingEmptyTestPage, true},
		{"home page without a result", bingHomeTestPage, true},
		{"page with a result", bingResultTestPage, false},
	}
	for _, tc := range cases {
		if got := BingPageNeedsInternationalRetry(tc.page); got != tc.want {
			t.Fatalf("%s: BingPageNeedsInternationalRetry = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestBingPageSaysNoResults pins the difference between an engine that
// answered with nothing and a page the parser could not read. The China
// edition answers every query with the first one from an exit outside China.
func TestBingPageSaysNoResults(t *testing.T) {
	cases := []struct {
		name string
		page string
		want bool
	}{
		{"the China edition's empty answer", `<ol id="b_results"><li class="b_no"><h1>没有与此相关的结果</h1></li></ol>`, true},
		{"a page with a result", bingResultTestPage, false},
		{"the home page", bingHomeTestPage, false},
	}
	for _, tc := range cases {
		if got := BingPageSaysNoResults(tc.page); got != tc.want {
			t.Fatalf("%s: BingPageSaysNoResults = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestSearchBingDirectRefetchesTheInternationalEntry pins the retry the
// plain entry needs from an overseas exit IP: the first page carries the
// results container but no result item, the international entry answers
// with the result.
func TestSearchBingDirectRefetchesTheInternationalEntry(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		if r.URL.Query().Get("ensearch") == "1" {
			_, _ = w.Write([]byte(bingResultTestPage))
			return
		}
		_, _ = w.Write([]byte(bingEmptyTestPage))
	}))
	defer srv.Close()
	orig := defaultBingSearchURL
	defaultBingSearchURL = srv.URL + "/search"
	t.Cleanup(func() { defaultBingSearchURL = orig })

	results, err := searchBingDirectWithBaseURL(context.Background(), "golang", 8, defaultBingSearchURL)
	if err != nil {
		t.Fatalf("searchBingDirectWithBaseURL: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %#v, want the one result of the international entry", results)
	}
	if results[0].Title != "The Go Programming Language" || results[0].URL != "https://go.dev/" {
		t.Fatalf("result = %#v", results[0])
	}
	if len(asked) != 2 {
		t.Fatalf("asked = %#v, want the plain entry and the international entry", asked)
	}
}

// TestSearchBingDirectRefetchesTheInternationalEntryAfterTheHomePage pins
// the retry for the answer the plain entry gives an overseas visitor
// (measured 2026-12-14 on the hub3 node): a 301 to the Bing home page, which
// carries no result block at all, so the parser reads nothing from it.
func TestSearchBingDirectRefetchesTheInternationalEntryAfterTheHomePage(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		if r.URL.Query().Get("ensearch") == "1" {
			_, _ = w.Write([]byte(bingResultTestPage))
			return
		}
		_, _ = w.Write([]byte(bingHomeTestPage))
	}))
	defer srv.Close()
	orig := defaultBingSearchURL
	defaultBingSearchURL = srv.URL + "/search"
	t.Cleanup(func() { defaultBingSearchURL = orig })

	results, err := searchBingDirectWithBaseURL(context.Background(), "golang", 8, defaultBingSearchURL)
	if err != nil {
		t.Fatalf("searchBingDirectWithBaseURL: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %#v, want the one result of the international entry", results)
	}
	if len(asked) != 2 {
		t.Fatalf("asked = %#v, want the plain entry and the international entry", asked)
	}
}

// TestSearchBingDirectKeepsThePlainAnswer keeps the normal case cheap: a
// page with a readable result is answered by the first fetch.
func TestSearchBingDirectKeepsThePlainAnswer(t *testing.T) {
	var asked int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		_, _ = w.Write([]byte(bingResultTestPage))
	}))
	defer srv.Close()
	orig := defaultBingSearchURL
	defaultBingSearchURL = srv.URL + "/search"
	t.Cleanup(func() { defaultBingSearchURL = orig })

	results, err := searchBingDirectWithBaseURL(context.Background(), "golang", 8, defaultBingSearchURL)
	if err != nil {
		t.Fatalf("searchBingDirectWithBaseURL: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %#v", results)
	}
	if asked != 1 {
		t.Fatalf("asked = %d, want one fetch", asked)
	}
}
