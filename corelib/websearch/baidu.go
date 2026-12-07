package websearch

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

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
// mobile agent and a Baidu cookie. The desktop page is not an option: it
// answers a desktop agent with a security check page.
func SearchBaiduMobile(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	return searchBaiduMobilePage(ctx, query, maxResults, baiduMobileSearchURL)
}

// searchBaiduMobilePage fetches Baidu's result page from one base URL with a
// mobile agent and a Baidu cookie, and parses the result markup.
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
		"Cookie":     acquireBaiduCookieForAgent(ctx, BaiduMobileUserAgent),
	})
	if err != nil {
		return nil, err
	}
	results := parseBaiduResults(html, maxResults)
	if len(results) == 0 {
		return nil, fmt.Errorf("Baidu returned no parseable results (possibly captcha page)")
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

// baiduCookieEntry is one cached Baidu cookie.
type baiduCookieEntry struct {
	value string
	at    time.Time
}

var (
	baiduCookieMu    sync.Mutex
	baiduCookieCache = map[string]baiduCookieEntry{}
)

// acquireBaiduCookieForAgent returns a cached or freshly obtained Baidu
// cookie string for one agent. The cookie is cached per agent: the mobile
// page and the desktop page answer to different agents, and one agent's
// cookie is not the other's.
func acquireBaiduCookieForAgent(ctx context.Context, agent string) string {
	const fallbackCookie = "BAIDUID=0000000000000000:FG=1"

	agent = strings.TrimSpace(agent)
	if agent == "" {
		agent = pickUserAgent()
	}

	baiduCookieMu.Lock()
	if entry, ok := baiduCookieCache[agent]; ok && entry.value != "" && time.Since(entry.at) < baiduCookieTTL {
		cached := entry.value
		baiduCookieMu.Unlock()
		return cached
	}
	// Hold lock during fetch to prevent concurrent duplicate requests.
	// The fetch has its own 3s timeout so it won't block long.
	defer baiduCookieMu.Unlock()

	// If the parent context has very little time left, use fallback immediately.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < time.Second {
		return fallbackCookie
	}

	// Fetch homepage to get Set-Cookie headers
	cookieCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(cookieCtx, http.MethodGet, "https://www.baidu.com/", nil)
	if err != nil {
		return fallbackCookie
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := httpClient().Do(req)
	if err != nil {
		return fallbackCookie
	}
	defer resp.Body.Close()
	// Drain body to allow connection reuse
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))

	// Extract all Set-Cookie values and build a cookie header
	var cookies []string
	for _, setCookie := range resp.Header["Set-Cookie"] {
		// Take just the name=value part (before the first ';')
		parts := strings.SplitN(setCookie, ";", 2)
		if len(parts) > 0 && strings.Contains(parts[0], "=") {
			cookies = append(cookies, strings.TrimSpace(parts[0]))
		}
	}

	cookie := strings.Join(cookies, "; ")
	if cookie == "" {
		cookie = fallbackCookie
	}

	baiduCookieCache[agent] = baiduCookieEntry{value: cookie, at: time.Now()}
	return cookie
}
