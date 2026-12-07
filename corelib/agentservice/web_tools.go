package agentservice

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// webDesktopFault is the tool text for a container fetch or search that
// failed. A stopped desktop becomes a system fault, not a question about
// whether to wake the computer.
func webDesktopFault(kind string, err error) string {
	if desktopbot.IsDesktopAsleep(err) {
		return "Error: " + desktopbot.AsWakeFault(err).Error()
	}
	// A fault that already is the wake system fault keeps its own text: it
	// says the step did not happen and that the person does not have to do
	// anything about it. "search failed" would hide both.
	if strings.Contains(err.Error(), desktopbot.WakeSystemFault) {
		return "Error: " + err.Error()
	}
	return fmt.Sprintf("Error: %s failed: %v", kind, err)
}

// executeWebSearch handles the web_search tool.
func (c *coreAgentCallbacks) executeWebSearch(args map[string]interface{}) string {
	query := stringArg(args, "query")
	if query == "" {
		return "Error: missing query parameter"
	}
	if c.botUsesContainer() {
		tenantID, userID, bound := c.desktopPersonAccount()
		if !bound {
			return "Error: this bot's desktop is the person's cloud desktop, and that account is not bound"
		}
		if DesktopWeb == nil {
			return "Error: this bot uses the desktop network, and that path is not connected"
		}
		text, err := DesktopWeb(c.parentContext(), tenantID, userID, "search", query, "", 0)
		if err != nil {
			return webDesktopFault("search", err)
		}
		return text
	}
	maxResults := intArg(args, "max_results", 8)
	if maxResults > 20 {
		maxResults = 20
	}

	strategy := c.webSearchStrategy()
	response, err := websearch.SearchWithStrategyCtx(c.parentContext(), query, maxResults, strategy)
	if err != nil {
		return fmt.Sprintf("Error: search failed: %v", err)
	}
	results := response.Results
	if len(results) == 0 {
		return "No results found."
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Search \"%s\" — %d results:\n\n", query, len(results)))
	sb.WriteString("Use these search results as web evidence. Cite title/URL/snippet, and call web_fetch on a result URL before making precise claims that require page-level verification.\n")
	if response.Degraded {
		sb.WriteString("Some search engines were unavailable; results include a browser fallback. If the target site is missing, open it with the browser tool.\n")
	}
	sb.WriteString("\n")
	for i, r := range results {
		sb.WriteString(fmt.Sprintf("%d. %s\n   %s\n", i+1, r.Title, r.URL))
		if r.Snippet != "" {
			sb.WriteString(fmt.Sprintf("   %s\n", r.Snippet))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// executeWebFetch handles the web_fetch tool.
func (c *coreAgentCallbacks) executeWebFetch(args map[string]interface{}) string {
	rawURL := stringArg(args, "url")
	if rawURL == "" {
		return "Error: missing url parameter"
	}

	offset := intArg(args, "offset", 0)
	maxChars := intArg(args, "max_chars", 16384)
	if maxChars <= 0 {
		maxChars = 16384
	}
	if c.botUsesContainer() {
		tenantID, userID, bound := c.desktopPersonAccount()
		if !bound {
			return "Error: this bot's desktop is the person's cloud desktop, and that account is not bound"
		}
		if DesktopWeb == nil {
			return "Error: this bot uses the desktop network, and that path is not connected"
		}
		text, err := DesktopWeb(c.parentContext(), tenantID, userID, "fetch", "", rawURL, maxChars)
		if err != nil {
			return webDesktopFault("fetch", err)
		}
		return text
	}

	opts := &websearch.FetchOptions{
		Offset:   offset,
		MaxChars: maxChars,
		MaxBytes: 2 * 1024 * 1024, // 2MB
		TimeoutS: corelib.NormalizeWebFetchTimeoutSec(intArg(args, "timeout", corelib.DefaultAgentTimeoutSec)),
	}

	result, err := websearch.FetchWithStrategyCtx(c.parentContext(), rawURL, opts, c.webSearchStrategy())
	if err != nil {
		return fmt.Sprintf("Error: fetch failed: %v", err)
	}

	return projectHostWebFetchRequested(result, offset, rawURL)
}

// projectHostWebFetch renders one fetched page. A page that already fits
// the tool-result budget keeps the requested offset in the Read line.
// A wider UTF-8 page is cut so next_offset is the first rune that did
// not fit, and the assembled text stays within that budget.
func projectHostWebFetch(result *websearch.FetchResult, offset int) string {
	return projectHostWebFetchRequested(result, offset, "")
}

func projectHostWebFetchRequested(result *websearch.FetchResult, offset int, requested string) string {
	if result == nil {
		return ""
	}
	text := formatHostWebFetch(result, offset, requested)
	if len(text) <= agent.WebFetchMaxToolResult {
		return text
	}
	page := *result
	return websearch.FitFetchPage(&page, agent.WebFetchMaxToolResult, func(page *websearch.FetchResult) string {
		return formatHostWebFetch(page, websearch.VisiblePageStart(page, offset), requested)
	})
}

func formatHostWebFetch(result *websearch.FetchResult, start int, requested string) string {
	if result == nil {
		return ""
	}
	if start < 0 {
		start = 0
	}
	end := start + utf8.RuneCountInString(result.Content)

	var sb strings.Builder
	sb.WriteString("Fetched web evidence. Cite the URL/title for any factual claim based on this content; if this page does not state the fact, say it is not confirmed by this source.\n")
	if result.Title != "" {
		sb.WriteString(fmt.Sprintf("Title: %s\n", result.Title))
	}
	sb.WriteString(fmt.Sprintf("URL: %s\n", result.URL))
	sb.WriteString(fmt.Sprintf("Type: %s | Size: %d bytes\n", result.ContentType, result.BytesRead))
	sb.WriteString(fmt.Sprintf("Read: %d-%d / %d chars\n", start, end, result.TotalChars))
	sb.WriteString(fmt.Sprintf("truncated: %t | has_more: %t | next_offset: %d\n\n", result.Truncated, result.HasMore, result.NextOffset))
	sb.WriteString(result.Content)
	if result.HasMore {
		sb.WriteString(fmt.Sprintf("\n\n--- Continuation ---\nhas_more: true\nnext_offset: %d\nPass offset=%d to continue reading.\n", result.NextOffset, result.NextOffset))
		// Own line, after the sentence, so the address is not part of
		// "to continue reading."
		if continueURL := websearch.ContinueFetchURL(requested, result.URL); continueURL != "" {
			sb.WriteString("url=" + continueURL + "\n")
		}
	} else if result.ResponseClipped {
		sb.WriteString("\n" + websearch.ResponseClippedNote)
	}
	return sb.String()
}

func (c *coreAgentCallbacks) webSearchStrategy() corelib.WebSearchStrategy {
	return websearch.ApplyConfigHubAuth(
		websearch.MigrateLegacyWebSearchStrategy(c.appCfg.WebSearchStrategy, c.appCfg.WebSearchProviders, c.appCfg.WebSearchCurrentProvider),
		c.appCfg,
	)
}

// resolveWebSearchProvider finds the configured web search provider from AppConfig.
func (c *coreAgentCallbacks) resolveWebSearchProvider() corelib.WebSearchProvider {
	current := strings.TrimSpace(c.appCfg.WebSearchCurrentProvider)
	if current == "" {
		// Default to first available provider or empty.
		if len(c.appCfg.WebSearchProviders) > 0 {
			return c.appCfg.WebSearchProviders[0]
		}
		return corelib.WebSearchProvider{Type: "searxng"}
	}
	for _, p := range c.appCfg.WebSearchProviders {
		if strings.EqualFold(strings.TrimSpace(p.Name), current) || strings.EqualFold(strings.TrimSpace(p.Type), current) {
			return p
		}
	}
	return corelib.WebSearchProvider{Type: current}
}
