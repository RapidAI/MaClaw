package websearch

import (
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

func TestSearchEnginePageKnowsBaiduOnly(t *testing.T) {
	if _, err := SearchEnginePage(t.Context(), "bing_cn", "golang", 8); err == nil {
		t.Fatal("Bing has no runtime page: it is read through the desktop's network")
	}
}
