package cloudagent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

const (
	cloudProfileFetchTimeout   = 3 * time.Second
	cloudProfileCacheTTL       = 5 * time.Minute
	cloudProfileAbsentCacheTTL = 1 * time.Minute
	cloudProfileMaxBodyBytes   = 256 * 1024
	cloudProfileCacheMaxItems  = 512
)

type cloudProfileCacheEntry struct {
	prompt    string
	expiresAt time.Time
}

var (
	cloudProfileCacheMu sync.Mutex
	cloudProfileCache   = map[string]cloudProfileCacheEntry{}
	cloudProfileClient  = &http.Client{Timeout: cloudProfileFetchTimeout}
)

func putCloudProfileCache(key string, entry cloudProfileCacheEntry) {
	now := time.Now()
	cloudProfileCacheMu.Lock()
	defer cloudProfileCacheMu.Unlock()
	for k, v := range cloudProfileCache {
		if !now.Before(v.expiresAt) {
			delete(cloudProfileCache, k)
		}
	}
	for len(cloudProfileCache) >= cloudProfileCacheMaxItems {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range cloudProfileCache {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(cloudProfileCache, oldestKey)
	}
	cloudProfileCache[key] = entry
}

func clearCloudProfileCache() {
	cloudProfileCacheMu.Lock()
	cloudProfileCache = map[string]cloudProfileCacheEntry{}
	cloudProfileCacheMu.Unlock()
}

// fetchHubUserProfilePrompt fetches the cloud agent owner's synced user
// profile from Hub and renders it as a system-prompt section when profile
// injection is enabled (`MACLAW_PROFILE=on`). Failures and missing
// profiles soft-degrade to an empty string so cloud turns are never blocked.
func fetchHubUserProfilePrompt(ctx context.Context, rt *Runtime, inst *instance) string {
	if !user.ProfileModeInjects() {
		return ""
	}
	if rt == nil || inst == nil || !hubCallable(inst.meta) || strings.TrimSpace(rt.adminSecret) == "" {
		return ""
	}
	id := strings.TrimSpace(inst.meta.ID)
	base := strings.TrimRight(strings.TrimSpace(inst.meta.HubLoopback), "/")
	if id == "" || base == "" {
		return ""
	}

	now := time.Now()
	cacheKey := base + "|" + id
	cloudProfileCacheMu.Lock()
	if entry, ok := cloudProfileCache[cacheKey]; ok && now.Before(entry.expiresAt) {
		cloudProfileCacheMu.Unlock()
		return entry.prompt
	}
	cloudProfileCacheMu.Unlock()

	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(reqCtx, cloudProfileFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/api/internal/cloud-agents/profile?scope=desktop-user", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("X-MaClaw-Cloud-Agent", id)
	req.Header.Set("X-MaClaw-Admin-Secret", rt.adminSecret)

	resp, err := cloudProfileClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		putCloudProfileCache(cacheKey, cloudProfileCacheEntry{prompt: "", expiresAt: time.Now().Add(cloudProfileAbsentCacheTTL)})
		return ""
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, cloudProfileMaxBodyBytes))
	if err != nil || len(raw) == 0 {
		return ""
	}
	profile, err := user.ParseProfileSyncDocument(raw)
	if err != nil {
		return ""
	}
	// Same Chinese human-layer clauses as Hub mobile/web injection so cloud
	// turns and phone turns share one voice for the person.
	prompt := strings.TrimSpace(user.FormatHumanLayerFromProfile(profile))
	putCloudProfileCache(cacheKey, cloudProfileCacheEntry{prompt: prompt, expiresAt: time.Now().Add(cloudProfileCacheTTL)})
	return prompt
}
