package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	envGitHubSkillsIndexURL    = "MACLAW_GITHUB_SKILLS_INDEX_URL"
	envGitHubMCPIndexURL       = "MACLAW_GITHUB_MCP_INDEX_URL"
	staticIndexCacheTTL        = 15 * time.Minute
	staticIndexFailureTTL      = 3 * time.Minute
	maxStaticIndexCacheEntries = 32
)

// StaticGitHubIndexDocument is the static JSON index produced by CI
// (.github/workflows/sync-github-skills-index.yml) and hosted on CDN/R2 so
// clients can search community GitHub Skills/MCP repos without calling
// api.github.com.
type StaticGitHubIndexDocument struct {
	SchemaVersion int                     `json:"schema_version"`
	GeneratedAt   string                  `json:"generated_at"`
	Items         []StaticGitHubIndexItem `json:"items"`
}

type StaticGitHubIndexItem struct {
	RepoFullName   string   `json:"repo_full_name"`
	Name           string   `json:"name,omitempty"`
	RepoURL        string   `json:"repo_url"`
	Description    string   `json:"description,omitempty"`
	Author         string   `json:"author,omitempty"`
	Stars          int      `json:"stars,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	FilePath       string   `json:"file_path,omitempty"`
	RawURL         string   `json:"raw_url,omitempty"`
	DefinitionType string   `json:"definition_type,omitempty"`
	Topics         []string `json:"topics,omitempty"`
}

type cachedStaticIndex struct {
	url       string
	etag      string
	fetchedAt time.Time
	failedAt  time.Time
	items     []StaticGitHubIndexItem
}

var (
	staticIndexMu    sync.RWMutex
	staticIndexCache = map[string]*cachedStaticIndex{}
)

func storeStaticIndexCache(indexURL string, entry *cachedStaticIndex) {
	staticIndexMu.Lock()
	defer staticIndexMu.Unlock()
	if len(staticIndexCache) >= maxStaticIndexCacheEntries {
		if _, exists := staticIndexCache[indexURL]; !exists {
			staticIndexCache = map[string]*cachedStaticIndex{}
		}
	}
	staticIndexCache[indexURL] = entry
}

func loadStaticGitHubIndex(ctx context.Context, client *http.Client, indexURL, userAgent string) ([]StaticGitHubIndexItem, bool) {
	indexURL = strings.TrimSpace(indexURL)
	if indexURL == "" {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	now := time.Now()
	staticIndexMu.RLock()
	cached := staticIndexCache[indexURL]
	if cached != nil {
		if !cached.fetchedAt.IsZero() && now.Sub(cached.fetchedAt) < staticIndexCacheTTL {
			items := cached.items
			staticIndexMu.RUnlock()
			return items, true
		}
		if !cached.failedAt.IsZero() && now.Sub(cached.failedAt) < staticIndexFailureTTL {
			items := cached.items
			hasItems := len(items) > 0
			staticIndexMu.RUnlock()
			if hasItems {
				return items, true
			}
			return nil, false
		}
	}
	var prevETag string
	var prevFetchedAt time.Time
	var prevItems []StaticGitHubIndexItem
	if cached != nil {
		prevETag = cached.etag
		prevFetchedAt = cached.fetchedAt
		prevItems = cached.items
	}
	staticIndexMu.RUnlock()

	recordFailure := func() ([]StaticGitHubIndexItem, bool) {
		if len(prevItems) > 0 {
			storeStaticIndexCache(indexURL, &cachedStaticIndex{
				url:       indexURL,
				etag:      prevETag,
				fetchedAt: prevFetchedAt,
				failedAt:  now,
				items:     prevItems,
			})
			return prevItems, true
		}
		storeStaticIndexCache(indexURL, &cachedStaticIndex{url: indexURL, failedAt: now})
		return nil, false
	}

	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return recordFailure()
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	req.Header.Set("Accept", "application/json")
	if prevETag != "" {
		req.Header.Set("If-None-Match", prevETag)
	}

	resp, err := client.Do(req)
	if err != nil {
		return recordFailure()
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && len(prevItems) > 0 {
		storeStaticIndexCache(indexURL, &cachedStaticIndex{
			url:       indexURL,
			etag:      prevETag,
			fetchedAt: now,
			items:     prevItems,
		})
		return prevItems, true
	}
	if resp.StatusCode != http.StatusOK {
		return recordFailure()
	}

	body, err := ReadLimitedHTTPBody(resp.Body, resp.ContentLength, MaxSkillHubSearchJSONBytes)
	if err != nil {
		return recordFailure()
	}
	var doc StaticGitHubIndexDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return recordFailure()
	}

	storeStaticIndexCache(indexURL, &cachedStaticIndex{
		url:       indexURL,
		etag:      strings.TrimSpace(resp.Header.Get("ETag")),
		fetchedAt: now,
		items:     doc.Items,
	})
	return doc.Items, true
}

func scoreStaticIndexItem(item StaticGitHubIndexItem, tokens []string) int {
	if len(tokens) == 0 {
		return 0
	}
	repoLower := strings.ToLower(item.RepoFullName)
	nameLower := strings.ToLower(item.Name)
	descLower := strings.ToLower(item.Description)
	topicsLower := strings.ToLower(strings.Join(item.Topics, " "))

	score := 0
	for _, tok := range tokens {
		matched := false
		if strings.Contains(nameLower, tok) || strings.Contains(repoLower, tok) {
			score += 6
			matched = true
		}
		if strings.Contains(topicsLower, tok) {
			score += 4
			matched = true
		}
		if strings.Contains(descLower, tok) {
			score += 2
			matched = true
		}
		if !matched {
			return 0
		}
	}
	return score
}

func rankStaticIndexItems(items []StaticGitHubIndexItem, query string, limit int) []StaticGitHubIndexItem {
	tokens := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(query)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(tokens) == 0 || len(items) == 0 {
		return nil
	}
	type scored struct {
		item  StaticGitHubIndexItem
		score int
	}
	var hits []scored
	for _, it := range items {
		if s := scoreStaticIndexItem(it, tokens); s > 0 {
			hits = append(hits, scored{item: it, score: s})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].item.Stars > hits[j].item.Stars
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]StaticGitHubIndexItem, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.item)
	}
	return out
}

func searchGitHubStaticSkillsIndex(client *http.Client, query string) ([]GitHubSkillCandidate, bool) {
	indexURL := strings.TrimSpace(os.Getenv(envGitHubSkillsIndexURL))
	if indexURL == "" {
		return nil, false
	}
	items, ok := loadStaticGitHubIndex(context.Background(), client, indexURL, "MaClaw-SkillSearcher/1.0")
	if !ok {
		return nil, false
	}
	matched := rankStaticIndexItems(items, query, 10)
	if len(matched) == 0 {
		return nil, true
	}
	out := make([]GitHubSkillCandidate, 0, len(matched))
	for _, it := range matched {
		branch := strings.TrimSpace(it.Branch)
		if branch == "" {
			branch = "main"
		}
		filePath := strings.TrimSpace(it.FilePath)
		if filePath == "" {
			filePath = "SKILL.md"
		}
		rawURL := strings.TrimSpace(it.RawURL)
		if rawURL == "" && it.RepoFullName != "" {
			rawURL = fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", it.RepoFullName, branch, filePath)
		}
		defType := strings.TrimSpace(it.DefinitionType)
		if defType == "" {
			defType = definitionTypeForPath(filePath, githubDefinitionSkillMD)
		}
		out = append(out, GitHubSkillCandidate{
			RepoFullName:   it.RepoFullName,
			RepoURL:        it.RepoURL,
			Description:    it.Description,
			Stars:          it.Stars,
			FilePath:       filePath,
			RawURL:         rawURL,
			Branch:         branch,
			DefinitionType: defType,
		})
	}
	return out, true
}

func searchGitHubStaticMCPIndex(ctx context.Context, client *http.Client, userAgent, query string) ([]HubSearchResult, bool) {
	indexURL := strings.TrimSpace(os.Getenv(envGitHubMCPIndexURL))
	if indexURL == "" {
		return nil, false
	}
	items, ok := loadStaticGitHubIndex(ctx, client, indexURL, userAgent)
	if !ok {
		return nil, false
	}
	matched := rankStaticIndexItems(items, query, 10)
	if len(matched) == 0 {
		return nil, true
	}
	out := make([]HubSearchResult, 0, len(matched))
	for _, it := range matched {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			if idx := strings.LastIndex(it.RepoFullName, "/"); idx >= 0 {
				name = it.RepoFullName[idx+1:]
			} else {
				name = it.RepoFullName
			}
		}
		author := strings.TrimSpace(it.Author)
		if author == "" {
			if idx := strings.Index(it.RepoFullName, "/"); idx > 0 {
				author = it.RepoFullName[:idx]
			}
		}
		out = append(out, HubSearchResult{
			ID:             it.RepoFullName,
			Name:           name,
			Description:    it.Description,
			Author:         author,
			Source:         "github",
			CapabilityType: "mcp",
			RepoURL:        it.RepoURL,
			InstallRef:     it.RepoFullName,
		})
	}
	return out, true
}
