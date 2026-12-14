package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// A pin that names a provider this push did not write cannot be resolved on
// that MaClawSrv. The official row is gone for an owner whose models are all
// their own, so a pin that still names it is dropped instead of failing the
// profile that holds it.
func TestOwnerPushDropsPinsThatNameAProviderItDidNotWrite(t *testing.T) {
	officialID := corelib.MaclawLLMLegacyProviderID(botLLMProviderName)
	var (
		mu      sync.Mutex
		configs []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"app_config":{"maclaw_llm_profiles":{"coding":{"provider_id":"` + officialID + `","model":"auto"},"assistant":{"provider_id":"` + officialID + `","model":"auto"}}}}`))
		case r.Method == http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("config body: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			configs = append(configs, body.AppConfig)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL: srv.URL, AccessToken: "secret-token", AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Now = func() time.Time { return now }
	svc.OwnerLLM = &countingOwnerLLM{url: "https://hub.example/api/llm/v1"}

	own := PrincipalLLMRoleInput{
		Name: "MyProv", URL: "https://api.mine.example/v1",
		Key: "sk-mine", Model: "mine-large", Protocol: "openai",
	}
	if _, err := svc.SavePrincipalLLM(context.Background(), "tenant-a", "alice", PrincipalLLMInput{
		Mode:  "custom",
		Roles: &PrincipalLLMRolesInput{Foreground: own, Background: own, ComputerUse: own},
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	applied := configs[len(configs)-1]
	mu.Unlock()
	profiles, _ := applied["maclaw_llm_profiles"].(map[string]any)
	if profiles["coding"] != nil {
		t.Fatalf("coding pin survived = %#v", profiles["coding"])
	}
	if profiles["assistant"] != nil {
		t.Fatalf("assistant pin survived = %#v", profiles["assistant"])
	}
	// The owner's own pins stay: that provider is in the list.
	if profiles["foreground"] == nil {
		t.Fatalf("foreground pin missing = %#v", profiles)
	}
}
