package desktop

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// The engine page parsers live in corelib/websearch now. The runtime and the
// desktop container must read an engine page with the same parser: two
// parsers drifted apart before, and the bot reported "no results" on a page
// that carried results.

// TestTheContainerPageAndTheSharedParserAgree keeps the desktop side of that
// contract: the page the container asks for is the page the shared parser
// reads, and the fetch carries the headers that page needs.
func TestTheContainerPageAndTheSharedParserAgree(t *testing.T) {
	page, err := websearch.BingSearchURL("golang generics", 8)
	if err != nil {
		t.Fatalf("BingSearchURL: %v", err)
	}
	if !strings.Contains(page, "q=golang+generics") {
		t.Fatalf("page = %q", page)
	}
	args, err := CurlGetArgs("maclaw-desktop-1", page, 100)
	if err != nil {
		t.Fatalf("CurlGetArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)") {
		t.Fatalf("the fetch is not a browser one: %v", args)
	}
	if !strings.Contains(joined, "Accept-Language:") {
		t.Fatalf("the fetch carries no language header: %v", args)
	}
	html := `<ol id="b_results"><li class="b_algo"><h2><a href="https://example.com/one">First Result</a></h2></li></ol>`
	hits := websearch.ParseBingResultsHTML(html, 8)
	if len(hits) != 1 || hits[0].URL != "https://example.com/one" || hits[0].Title != "First Result" {
		t.Fatalf("hits = %#v", hits)
	}
}
