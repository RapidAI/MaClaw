package websearch

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrSearchPageBlocked is a search page that answered with a security check
// instead of results. The engine did not answer: the caller goes on with the
// next engine instead of treating one blocked page as a failed search.
var ErrSearchPageBlocked = errors.New("the engine answered with a security check instead of results")

// Baidu answers a desktop agent with a security check page: the result page
// itself comes back as 百度安全验证, with no result in it. Its old mobile
// page answers a mobile agent with real results, and it carries the same
// result markup as the desktop page, so the same parser reads both.
//
// BaiduMobileUserAgent is the agent that page answers.
const BaiduMobileUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"

// baiduMobileSearchURL is Baidu's old mobile search page. It is a variable
// so a test can point it at a server that does not answer.
var baiduMobileSearchURL = "https://www.baidu.com/baidu"

// BaiduMobileSearchURL builds Baidu's old mobile search page URL. The page
// carries the same result markup as the desktop page.
func BaiduMobileSearchURL(query string, maxResults int) (string, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return "", err
	}
	return appendSearchURLQuery(baiduMobileSearchURL, url.Values{
		"wd": {q},
		"rn": {fmt.Sprintf("%d", searchPageResultCount(maxResults))},
	})
}

// SearchBaiduMobile fetches Baidu's results from its old mobile page, with a
// mobile agent. The desktop page is not an option: it answers a desktop
// agent with a security check page.
func SearchBaiduMobile(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	return searchBaiduMobilePage(ctx, query, maxResults, baiduMobileSearchURL)
}

// searchBaiduMobilePage fetches Baidu's result page from one base URL with a
// mobile agent, and parses the result markup.
//
// The page needs no cookie. A mobile agent without one still answers with
// results (measured 2026-12-07: five result blocks, no verification page);
// the desktop page needed a BAIDUID cookie and this one does not. So one
// search costs one request and keeps no cookie state.
func searchBaiduMobilePage(ctx context.Context, query string, maxResults int, baseURL string) ([]SearchResult, error) {
	q, err := SearchPageQuery(query)
	if err != nil {
		return nil, err
	}
	searchURL, err := appendSearchURLQuery(baseURL, url.Values{
		"wd": {q},
		"rn": {fmt.Sprintf("%d", searchPageResultCount(maxResults))},
	})
	if err != nil {
		return nil, err
	}
	html, err := fetchRawHTMLWithChain(ctx, searchURL, map[string]string{
		"User-Agent": BaiduMobileUserAgent,
	})
	if err != nil {
		return nil, err
	}
	results := parseBaiduResults(html, maxResults)
	if len(results) == 0 {
		// The page answered with a security check, not with results. The
		// engine did not answer, so the caller goes on with the next engine
		// instead of failing the whole search on one blocked page.
		return nil, fmt.Errorf("%w: Baidu returned no parseable results (possibly captcha page)", ErrSearchPageBlocked)
	}
	return results, nil
}

// SearchEnginePage fetches one free engine's result page from the runtime
// and parses it. It is the route for the engines that answer a desktop
// agent with a security check: their page has to be asked for with the
// agent they answer.
func SearchEnginePage(ctx context.Context, engineID, query string, maxResults int) ([]SearchResult, error) {
	switch strings.ToLower(strings.TrimSpace(engineID)) {
	case "baidu":
		return SearchBaiduMobile(ctx, query, maxResults)
	default:
		return nil, fmt.Errorf("search engine %s has no runtime page", engineID)
	}
}

// baiduStrategyBaseURL picks the page Baidu is asked for. The catalog's
// desktop page answers a desktop agent with a security check, so the old
// mobile page is the one that answers. Another endpoint (a mirror, a test
// server) is asked as it is.
func baiduStrategyBaseURL(configured string) string {
	configured = strings.TrimRight(strings.TrimSpace(configured), "/")
	if configured == "" || configured == strings.TrimRight(defaultBaiduSearchURL, "/") {
		return baiduMobileSearchURL
	}
	return configured
}
