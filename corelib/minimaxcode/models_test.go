package minimaxcode

import (
	"context"
	"net/http"
	"strings"
	"testing"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
