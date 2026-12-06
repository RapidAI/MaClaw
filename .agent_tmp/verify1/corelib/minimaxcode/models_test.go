package minimaxcode

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestModelsEndpointStripsMessagesSuffix(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{APIBaseCN, "https://agent.minimax.cn/mavis/api/v1/models"},
		{APIBaseGlobal + "/", "https://agent.minimax.io/mavis/api/v1/models"},
		{APIBaseCN + "/v1/messages?limit=1000", "https://agent.minimax.cn/mavis/api/v1/models"},
		{"https://agent.minimax.cn/mavis/api/v1/llm/v1/models", "https://agent.minimax.cn/mavis/api/v1/models"},
		{"https://agent.minimax.cn/mavis/api/v1/models", "https://agent.minimax.cn/mavis/api/v1/models"},
		{"https://agent.minimax.cn/mavis/api/v1/llm/../llm", "https://agent.minimax.cn/mavis/api/v1/models"},
		{"https://agent.minimax.cn:443/mavis/api/v1/llm", "https://agent.minimax.cn/mavis/api/v1/models"},
		{"https://agent.minimax.cn:8443/mavis/api/v1/llm", "https://agent.minimax.cn/mavis/api/v1/models"},
	}
	for _, tc := range cases {
		got, err := ModelsEndpoint(tc.raw)
		if err != nil {
			t.Fatalf("ModelsEndpoint(%q) error = %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ModelsEndpoint(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if strings.Contains(got, "/llm/") || strings.Contains(got, "?") {
			t.Fatalf("endpoint kept a messages suffix or query: %s", got)
		}
	}
}

func TestModelsEndpointRejectsForeignTargets(t *testing.T) {
	for _, raw := range []string{
		"",
		"https://api.minimaxi.com/v1",
		"https://evil.example/mavis/api/v1/llm",
		"http://agent.minimax.cn/mavis/api/v1/llm",
		"https://user:secret@agent.minimax.cn/mavis/api/v1/llm",
		"https://agent.minimax.cn.evil.example/mavis/api/v1/llm",
		"https://agent.minimax.cn/mavis/api/v1/llm/../../../other",
		"https://agent.minimax.cn/mavis/api/v1/llm/%2e%2e/%2e%2e/%2e%2e/steal",
		"https://agent.minimax.cn/other/models",
	} {
		if _, err := ModelsEndpoint(raw); err == nil {
			t.Fatalf("ModelsEndpoint(%q) accepted", raw)
		}
	}
}

func TestListModelsDoesNotDialAForeignHost(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("catalog request left the machine")
		return nil, nil
	})}
	_, err := ListModels(context.Background(), "https://evil.example/llm", "mmoat_test", client)
	if err == nil {
		t.Fatal("foreign host accepted")
	}
}

func TestParseModelRosterKeepsMiniMaxIDs(t *testing.T) {
	body := []byte(`{"data":[],"models":[{"id":"MiniMax-M3.1-Flash","display_name":"Flash"},{"id":"MiniMax-M3"},{"id":"MiniMax-M3"},"not a model",{"id":"claude-sonnet"},{"id":"MiniMax-M2.7","display_name":"bad\nname"}]}`)
	models, err := parseModelRoster(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].ID != "MiniMax-M3.1-Flash" || models[0].Name != "Flash" || models[1].Name != "MiniMax-M3" || models[2].ID != "MiniMax-M2.7" || models[2].Name != "MiniMax-M2.7" {
		t.Fatalf("models = %#v", models)
	}
}

func TestParseModelRosterReadsTheOfficialSnapshot(t *testing.T) {
	body := []byte(`{"version":"1.0","ttlSeconds":300,"providers":[{"providerId":"minimax","config":{"name":"MiniMax","npm":"@ai-sdk/anthropic","models":{"MiniMax-M3":{"name":"M3"},"MiniMax-M3.1-Flash":{"name":"M3.1-Flash"},"MiniMax-M4":{"name":"M4"}},"model_order":["MiniMax-M4","MiniMax-M3.1-Flash","MiniMax-M3"],"whitelist":["MiniMax-M4","MiniMax-M3","MiniMax-M3.1-Flash"]}}]}`)
	models, err := parseModelRoster(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %#v", models)
	}
	if models[0].ID != "MiniMax-M4" || models[0].Name != "M4" || models[1].ID != "MiniMax-M3.1-Flash" || models[1].Name != "M3.1-Flash" || models[2].ID != "MiniMax-M3" || models[2].Name != "M3" {
		t.Fatalf("models = %#v", models)
	}
}

func TestParseModelRosterKeepsAShortSnapshotID(t *testing.T) {
	body := []byte(`{"providers":[{"providerId":"minimax","config":{"models":{"M4":{"name":"M4"},"MiniMax-M4":{"name":"MiniMax-M4"}},"model_order":["M4","MiniMax-M4"]}}]}`)
	models, err := parseModelRoster(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "M4" || models[1].ID != "MiniMax-M4" {
		t.Fatalf("models = %#v", models)
	}
}

func TestParseModelRosterSortsTheIDsTheOrderDoesNotMention(t *testing.T) {
	body := []byte(`{"providers":[{"providerId":"minimax","config":{"models":{"MiniMax-M3":{},"MiniMax-M2.7":{},"MiniMax-M4":{}},"model_order":["MiniMax-M4"]}}]}`)
	models, err := parseModelRoster(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].ID != "MiniMax-M4" || models[1].ID != "MiniMax-M2.7" || models[2].ID != "MiniMax-M3" {
		t.Fatalf("models = %#v", models)
	}
}

// The snapshot declares how long it stays current. A client that keeps
// it longer serves a roster the service has already replaced, so the
// declared lifetime has to survive the read.
func TestCatalogSnapshotTTLReadsTheDeclaredLifetime(t *testing.T) {
	snapshot := []byte(`{"version":"1.0","ttlSeconds":300,"providers":[{"providerId":"minimax","config":{"models":{"MiniMax-M4":{"name":"M4"}}}}]}`)
	if got := catalogSnapshotTTL(snapshot); got != 300*time.Second {
		t.Fatalf("ttl = %s, want the declared lifetime", got)
	}
	legacy := []byte(`{"data":[{"id":"MiniMax-M3"}]}`)
	if got := catalogSnapshotTTL(legacy); got != 0 {
		t.Fatalf("ttl = %s, want no declared lifetime", got)
	}
	zero := []byte(`{"ttlSeconds":0}`)
	if got := catalogSnapshotTTL(zero); got != 0 {
		t.Fatalf("ttl = %s, want no declared lifetime", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
