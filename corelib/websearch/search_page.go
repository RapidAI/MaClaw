package websearch

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// The free engines' HTML search pages, the parsers that read them, and the
// headers a search fetch must carry.
//
// The runtime and the desktop container must search through the same page
// and read it with the same parser. Bing serves a different SERP markup per
// host and per Accept-Language: www.bing.com answers a Chinese-language
// request with a page that carries no server-rendered results, while
// cn.bing.com always renders them. A container that fetched www.bing.com
// with a Chinese Accept-Language therefore got a page no parser could read,
// and the bot reported "no results from this desktop's network".

// SearchPageQuery checks one search query and returns the text that goes on
// the request line. An empty query, a line break or NUL byte, and a query
// past the length cap are refused. The query is not shortened into a
// different query to make it fit.
func SearchPageQuery(query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" || strings.ContainsAny(query, "\r\n\x00") || len(query) > 500 {
		return "", fmt.Errorf("search query is empty or too long")
	}
	return query, nil
}

// BingSearchURL builds the Bing HTML search page URL. It is the page the
// runtime searches, so both stacks read the same markup.
func BingSearchURL(query string, maxResults int) (string, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return "", err
	}
	return appendSearchURLQuery(defaultBingSearchURL, url.Values{
		"q":     {q},
		"count": {fmt.Sprintf("%d", searchPageResultCount(maxResults))},
	})
}

// BingIntlSearchURL builds Bing's international search page URL.
//
// The plain cn.bing.com entry answers a visitor outside China with the
// China edition: the request is redirected to www.bing.com and served as
// /search?…&mkt=zh-CN, and that page says 「没有与此相关的结果」 for every
// query. Measured 2026-12-14 on the hub3 node (exit IP outside China): the
// plain entry gave the empty China edition 3 times out of 3, while the same
// query reported 399,000 results on the global index. The international
// entry serves that global index from any exit IP: the same node read 10
// result blocks from it.
func BingIntlSearchURL(query string, maxResults int) (string, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return "", err
	}
	return appendSearchURLQuery(defaultBingSearchURL, url.Values{
		"q":        {q},
		"count":    {fmt.Sprintf("%d", searchPageResultCount(maxResults))},
		"ensearch": {"1"},
	})
}

// BingPageNeedsInternationalRetry reports whether a Bing page must be asked
// again from the international entry.
//
// A page that carries no result block at all is not an empty result set: it
// is the China edition's answer to a visitor outside China, and the parser
// reads nothing from it while the global index of the same query has
// results. Measured 2026-12-14 on the hub3 node: the plain entry answered
// 「没有与此相关的结果」 — no result block — for every query, and the
// international entry answered the same queries with 10 result blocks.
func BingPageNeedsInternationalRetry(page string) bool {
	return !strings.Contains(page, `class="b_algo"`)
}

// BingPageSaysNoResults reports whether a Bing page says outright that it has
// no result for the query. The China edition answers every query this way
// from an exit outside China, and that is an answer, not a page the parser
// could not read: reporting it as a layout change would send the reader to
// fix markup that is fine.
func BingPageSaysNoResults(page string) bool {
	return strings.Contains(page, `class="b_no"`)
}

// BaiduSearchURL builds the Baidu HTML search page URL.
func BaiduSearchURL(query string, maxResults int) (string, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return "", err
	}
	return appendSearchURLQuery(defaultBaiduSearchURL, url.Values{
		"wd": {q},
		"rn": {fmt.Sprintf("%d", searchPageResultCount(maxResults))},
	})
}

// DuckDuckGoSearchURL builds the DuckDuckGo HTML search page URL.
func DuckDuckGoSearchURL(query string, maxResults int) (string, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return "", err
	}
	return appendSearchURLQuery(defaultLegacySearchURL, url.Values{"q": {q}})
}

// searchPageResultCount keeps the page's result count inside the range the
// engines answer.
func searchPageResultCount(maxResults int) int {
	switch {
	case maxResults <= 0:
		return 8
	case maxResults > 20:
		return 20
	default:
		return maxResults
	}
}

// ParseBingResultsHTML reads the results of a fetched Bing page.
func ParseBingResultsHTML(html string, maxResults int) []SearchResult {
	return parseBingResults(html, maxResults)
}

// ParseBaiduResultsHTML reads the results of a fetched Baidu page.
func ParseBaiduResultsHTML(html string, maxResults int) []SearchResult {
	return parseBaiduResults(html, maxResults)
}

// ParseDuckDuckGoResultsHTML reads the results of a fetched DuckDuckGo page.
func ParseDuckDuckGoResultsHTML(html string, maxResults int) []SearchResult {
	return parseDDGResults(html, maxResults)
}

// BodyContainsAntiBotMarker reports whether a fetched page is an anti-bot
// challenge or a security check instead of a result page. Baidu answers a
// request without a valid cookie with 百度安全验证; that page carries no
// results, and calling it "no results" hides the block.
func BodyContainsAntiBotMarker(body []byte) bool {
	return bodyContainsAntiBotMarker(body)
}

// browserHeaderLines is the header set a fetch carries. It is built
// once: every container fetch asks for the same lines.
var browserHeaderLines = buildBrowserHeaderLines()

func buildBrowserHeaderLines() []string {
	headers := browserLikeHeaders()
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+": "+headers[key])
	}
	return lines
}

// BrowserHeaderLines returns the browser-like headers as "Key: Value"
// lines, for a client that carries a command line instead of a header map.
// The order is stable so two calls build the same command.
func BrowserHeaderLines() []string {
	lines := make([]string, len(browserHeaderLines))
	copy(lines, browserHeaderLines)
	return lines
}
