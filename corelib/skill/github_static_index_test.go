package skill

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestResolveGitHubTokenAlwaysEmpty(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_should_not_be_injected")
	RegisterGitHubTokenProvider(func() string { return "gho_should_not_be_injected" })
	if got := ResolveGitHubToken(); got != "" {
		t.Fatalf("ResolveGitHubToken() = %q, want empty", got)
	}
	gs := NewGitHubSearcher("")
	if gs.token != "" {
		t.Fatalf("NewGitHubSearcher(\"\").token = %q, want empty", gs.token)
	}
}

func TestImportFromRepoURLUsesZipArchiveWithoutAPICalls(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("skills-main/browser/skill.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("# Browser Archive Skill\n\nLoaded directly from zip archive."))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := buf.Bytes()

	apiCalls := 0
	archiveCalls := 0
	gs := NewGitHubSearcher("")
	gs.client = fakeHTTPClient(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "github.com":
			archiveCalls++
			return newHTTPResponse(200, zipBytes, nil), nil
		case "api.github.com":
			apiCalls++
			return newHTTPResponse(500, []byte("should not hit api.github.com"), nil), nil
		default:
			return newHTTPResponse(404, nil, nil), nil
		}
	})

	skills, err := gs.ImportFromRepoURL("https://github.com/octo/skills")
	if err != nil {
		t.Fatalf("ImportFromRepoURL error: %v", err)
	}
	if archiveCalls != 1 || apiCalls != 0 {
		t.Fatalf("archiveCalls=%d apiCalls=%d, want 1 and 0", archiveCalls, apiCalls)
	}
	if len(skills) != 1 || skills[0].Name != "Browser Archive Skill" {
		t.Fatalf("unexpected skills: %+v", skills)
	}
}

func TestSearchGitHubStaticIndexBypassesGitHubAPI(t *testing.T) {
	doc := StaticGitHubIndexDocument{
		SchemaVersion: 1,
		GeneratedAt:   "2026-12-29T00:00:00Z",
		Items: []StaticGitHubIndexItem{
			{
				RepoFullName: "octo/skills",
				Name:         "skills",
				RepoURL:      "https://github.com/octo/skills",
				Description:  "Convert and inspect PDF documents",
				Author:       "octo",
				Stars:        120,
				Branch:       "main",
				Topics:       []string{"skill", "pdf"},
			},
		},
	}
	raw, _ := json.Marshal(doc)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	t.Setenv(envGitHubSkillsIndexURL, srv.URL)
	t.Setenv(envGitHubMCPIndexURL, srv.URL)

	gs := NewGitHubSearcher("")
	gs.client = srv.Client()
	skills, err := gs.SearchGitHub("pdf")
	if err != nil {
		t.Fatalf("SearchGitHub static index error: %v", err)
	}
	if len(skills) != 1 || skills[0].RepoFullName != "octo/skills" {
		t.Fatalf("unexpected static skill hits: %+v", skills)
	}

	hc := &HubClient{httpClient: srv.Client(), userAgent: "test/1.0"}
	mcps := hc.SearchMCPGitHub(context.Background(), "pdf, documents")
	if len(mcps) != 1 || mcps[0].ID != "octo/skills" {
		t.Fatalf("unexpected static MCP hits for punctuated query: %+v", mcps)
	}
	mcps = hc.SearchMCPGitHub(context.Background(), "pdf-documents")
	if len(mcps) != 1 || mcps[0].ID != "octo/skills" {
		t.Fatalf("unexpected static MCP hits for hyphenated query: %+v", mcps)
	}
}

func TestStaticIndexFailureBackoffAvoidsRepeatedRequests(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// 1. Cold cache failure enters backoff window.
	if _, ok := loadStaticGitHubIndex(context.Background(), srv.Client(), srv.URL, "test/1.0"); ok {
		t.Fatal("expected cold-cache error to return ok=false")
	}
	if _, ok := loadStaticGitHubIndex(context.Background(), srv.Client(), srv.URL, "test/1.0"); ok {
		t.Fatal("expected backoff error to return ok=false")
	}
	if hits != 1 {
		t.Fatalf("cold-cache failure hits = %d, want 1", hits)
	}

	// 2. Stale cache refresh failure serves stale items and backs off without repeated upstream hits.
	staleURL := srv.URL + "/stale"
	storeStaticIndexCache(staleURL, &cachedStaticIndex{
		url:       staleURL,
		etag:      `"v0"`,
		fetchedAt: time.Now().Add(-2 * staticIndexCacheTTL),
		items: []StaticGitHubIndexItem{
			{RepoFullName: "octo/skills", Name: "skills"},
		},
	})
	items, ok := loadStaticGitHubIndex(context.Background(), srv.Client(), staleURL, "test/1.0")
	if !ok || len(items) != 1 || items[0].RepoFullName != "octo/skills" {
		t.Fatalf("first stale refresh got ok=%v items=%+v", ok, items)
	}
	items, ok = loadStaticGitHubIndex(context.Background(), srv.Client(), staleURL, "test/1.0")
	if !ok || len(items) != 1 || items[0].RepoFullName != "octo/skills" {
		t.Fatalf("second stale refresh during backoff got ok=%v items=%+v", ok, items)
	}
	if hits != 2 {
		t.Fatalf("total upstream hits = %d, want 2 (1 cold + 1 stale refresh)", hits)
	}
}
