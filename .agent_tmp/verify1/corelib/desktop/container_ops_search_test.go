package desktop

import (
	"strings"
	"testing"
)

func TestBingSearchURLBuildsEscapedQuery(t *testing.T) {
	got, err := BingSearchURL("golang generics")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://www.bing.com/search?q=golang+generics" {
		t.Fatalf("bing url = %q", got)
	}
	got, err = BingSearchURL("百度 测试")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://www.bing.com/search?q=%E7%99%BE%E5%BA%A6+%E6%B5%8B%E8%AF%95" {
		t.Fatalf("bing url = %q", got)
	}
}

func TestBaiduSearchURLBuildsEscapedQuery(t *testing.T) {
	got, err := BaiduSearchURL("golang generics")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://www.baidu.com/s?wd=golang+generics" {
		t.Fatalf("baidu url = %q", got)
	}
	got, err = BaiduSearchURL("百度 测试")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://www.baidu.com/s?wd=%E7%99%BE%E5%BA%A6+%E6%B5%8B%E8%AF%95" {
		t.Fatalf("baidu url = %q", got)
	}
}

func TestBingAndBaiduSearchURLRefuseBadQueries(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"line\nbreak",
		"nul\x00byte",
		strings.Repeat("x", 501),
	}
	for _, query := range bad {
		if _, err := BingSearchURL(query); err == nil {
			t.Fatalf("BingSearchURL(%q) must be refused", query)
		}
		if _, err := BaiduSearchURL(query); err == nil {
			t.Fatalf("BaiduSearchURL(%q) must be refused", query)
		}
	}
	// A query at the cap is still accepted.
	if _, err := BingSearchURL(strings.Repeat("x", 500)); err != nil {
		t.Fatalf("BingSearchURL(500 bytes) error = %v", err)
	}
	if _, err := BaiduSearchURL(strings.Repeat("x", 500)); err != nil {
		t.Fatalf("BaiduSearchURL(500 bytes) error = %v", err)
	}
}

func TestParseBingReadsResultLinks(t *testing.T) {
	page := `<html><body>
<li class="b_algo"><h2><a href="https://example.com/one" h="ID=SERP">First <b>Result</b></a></h2><p>Snippet</p></li>
<li class="b_algo"><h2><a href="/ck/a?u=1">Bing redirect</a></h2></li>
<li class="b_algo"><h2><a href="/relative/path">Relative Result</a></h2></li>
<li class="b_algo"><h2><a href="javascript:void(0)">Script Link</a></h2></li>
<li class="b_algo"><h2><a href="mailto:hi@example.com">Mail Link</a></h2></li>
<li class="b_algo"><h2><a href="https://example.com/one">Duplicate</a></h2></li>
<li class="b_algo"><h2><a href="https://www.bing.com/search?q=x">Bing search</a></h2></li>
</body></html>`
	hits := ParseBing(page)
	if len(hits) != 2 {
		t.Fatalf("hits = %#v", hits)
	}
	if hits[0].Title != "First Result" || hits[0].URL != "https://example.com/one" {
		t.Fatalf("first hit = %#v", hits[0])
	}
	if hits[1].Title != "Relative Result" || hits[1].URL != "https://www.bing.com/relative/path" {
		t.Fatalf("second hit = %#v", hits[1])
	}
}

func TestParseBingReadsAnchorWithoutHeading(t *testing.T) {
	page := `<li class="b_algo"><a href="https://example.com/plain">Plain <i>Title</i></a></li>`
	hits := ParseBing(page)
	if len(hits) != 1 {
		t.Fatalf("hits = %#v", hits)
	}
	if hits[0].Title != "Plain Title" || hits[0].URL != "https://example.com/plain" {
		t.Fatalf("hit = %#v", hits[0])
	}
}

func TestParseBingUnescapesTitleEntities(t *testing.T) {
	page := `<li class="b_algo"><h2><a href="https://example.com/a">A &amp; B</a></h2></li>`
	hits := ParseBing(page)
	if len(hits) != 1 || hits[0].Title != "A & B" {
		t.Fatalf("hits = %#v", hits)
	}
}

func TestParseBingCapsAtTwentyHits(t *testing.T) {
	page := ""
	for i := 0; i < 30; i++ {
		page += `<li class="b_algo"><h2><a href="https://example.com/p`
		page += string(rune('a' + i%26))
		page += string(rune('a' + i/26))
		page += `">Title</a></h2></li>`
	}
	hits := ParseBing(page)
	if len(hits) != 20 {
		t.Fatalf("hits = %d, want 20", len(hits))
	}
}

func TestParseBaiduReadsResultLinks(t *testing.T) {
	page := `<html><body>
<div class="result c-container"><h3 class="t c-gap-bottom-small"><a href="http://www.baidu.com/link?url=abc123">百度 <b>一下</b></a></h3><div class="c-abstract">snippet</div></div>
<div class="result c-container"><h3 class="t"><a href="http://www.baidu.com/link?url=abc123">Duplicate</a></h3></div>
<div class="result c-container"><h3 class="t"><a href="javascript:void(0)">Script Link</a></h3></div>
<h3 class="t"><a href="http://www.baidu.com/link?url=def456">Heading Result</a></h3>
</body></html>`
	hits := ParseBaidu(page)
	if len(hits) != 2 {
		t.Fatalf("hits = %#v", hits)
	}
	if hits[0].Title != "百度 一下" || hits[0].URL != "http://www.baidu.com/link?url=abc123" {
		t.Fatalf("first hit = %#v", hits[0])
	}
	if hits[1].Title != "Heading Result" || hits[1].URL != "http://www.baidu.com/link?url=def456" {
		t.Fatalf("second hit = %#v", hits[1])
	}
}

func TestParseBaiduKeepsRedirectLinkAsWritten(t *testing.T) {
	page := `<div class="result c-container"><h3 class="t"><a href="http://www.baidu.com/link?url=xyz&amp;type=0">Target</a></h3></div>`
	hits := ParseBaidu(page)
	if len(hits) != 1 {
		t.Fatalf("hits = %#v", hits)
	}
	if hits[0].URL != "http://www.baidu.com/link?url=xyz&type=0" {
		t.Fatalf("url = %q", hits[0].URL)
	}
}

func TestParseBingAndBaiduSurviveMalformedHTML(t *testing.T) {
	pages := []string{
		"",
		"<html",
		"<h2><a href=",
		"<li class=\"b_algo\">",
		"<h3 class=\"t\"><a href=",
		"<div class=\"result c-container\">",
	}
	for _, page := range pages {
		if hits := ParseBing(page); len(hits) != 0 {
			t.Fatalf("ParseBing(%q) = %#v", page, hits)
		}
		if hits := ParseBaidu(page); len(hits) != 0 {
			t.Fatalf("ParseBaidu(%q) = %#v", page, hits)
		}
	}
}
