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
