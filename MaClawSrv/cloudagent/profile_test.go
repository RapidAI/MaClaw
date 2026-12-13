package cloudagent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestCloudAgentFetchesHubUserProfileAndInjectsIntoSystemPrompt(t *testing.T) {
	clearCloudProfileCache()
	t.Cleanup(clearCloudProfileCache)

	var hits atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/cloud-agents/profile" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-MaClaw-Cloud-Agent") != "cag_prof_1" || r.Header.Get("X-MaClaw-Admin-Secret") != "sec-cloud" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC().Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"scope":"desktop-user","dimensions":{"communication_style":{"value":"先给结论","confidence":0.9,"user_confirmed":true,"updated_at":"` + now + `"},"taboos":{"values":["不要输出 PDF"],"confidence":0.9,"user_confirmed":true,"updated_at":"` + now + `"}}}`))
	}))
	t.Cleanup(hub.Close)

	rt := &Runtime{adminSecret: "sec-cloud"}
	inst := &instance{
		dir:  t.TempDir(),
		meta: Spec{ID: "cag_prof_1", HubLoopback: hub.URL},
	}

	// Shadow mode must NOT fetch or inject the profile.
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeShadow)
	if got := fetchHubUserProfilePrompt(context.Background(), rt, inst); got != "" {
		t.Fatalf("shadow mode injected profile: %q", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("shadow mode hit Hub %d times, want 0", hits.Load())
	}

	// On mode fetches from Hub, injects into BuildSystemPrompt, and caches.
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	host := &agentHost{
		rt:   rt,
		inst: inst,
		turn: context.Background(),
	}
	prompt := host.BuildSystemPrompt("帮我整理进度", false)
	if !strings.Contains(prompt, "用户画像：") || !strings.Contains(prompt, "沟通方式") || !strings.Contains(prompt, "先给结论") || !strings.Contains(prompt, "雷区") || !strings.Contains(prompt, "不要输出 PDF") {
		t.Fatalf("BuildSystemPrompt did not include Hub user profile: %q", prompt)
	}
	if strings.Contains(prompt, "## User Profile") || strings.Contains(prompt, "Communication Style") {
		t.Fatalf("cloud profile should use Chinese human-layer, got: %q", prompt)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 Hub profile fetch, got %d", hits.Load())
	}

	// Second call hits the TTL cache.
	_ = host.BuildSystemPrompt("再看一眼", false)
	if hits.Load() != 1 {
		t.Fatalf("expected cached profile hit (1 Hub request), got %d", hits.Load())
	}
}

func TestCloudProfileCacheEvictsExpiredAndCapsSize(t *testing.T) {
	clearCloudProfileCache()
	t.Cleanup(clearCloudProfileCache)

	past := time.Now().Add(-time.Minute)
	putCloudProfileCache("expired-entry", cloudProfileCacheEntry{prompt: "old", expiresAt: past})
	for i := 0; i < cloudProfileCacheMaxItems+25; i++ {
		putCloudProfileCache("k-"+string(rune('a'+(i%26)))+"-"+time.Duration(i).String(), cloudProfileCacheEntry{
			prompt:    "p",
			expiresAt: time.Now().Add(time.Duration(i+1) * time.Second),
		})
	}
	cloudProfileCacheMu.Lock()
	defer cloudProfileCacheMu.Unlock()
	if _, ok := cloudProfileCache["expired-entry"]; ok {
		t.Fatal("expired entry was not pruned from cloudProfileCache")
	}
	if len(cloudProfileCache) > cloudProfileCacheMaxItems {
		t.Fatalf("cloudProfileCache size = %d, exceeds cap %d", len(cloudProfileCache), cloudProfileCacheMaxItems)
	}
}
