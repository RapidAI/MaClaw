package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCursorChatIsRefusedBeforeTheRequestLeaves(t *testing.T) {
	hit := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	messages := []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}
	named := corelib.MaclawLLMConfig{
		ProviderName: "Cursor",
		URL:          server.URL,
		Model:        "default",
		Key:          "access-token",
		Protocol:     "cursor",
	}
	want := "自己的接口"
	if _, err := DoOpenAIRequest(context.Background(), named, messages, nil, server.Client()); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("openai chat err = %v", err)
	}
	if _, _, _, err := NewResponsesAPIRequest(context.Background(), named, messages, ResponsesAPIRequestOptions{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("responses err = %v", err)
	}
	if _, _, err := BuildAnthropicMessagesRequestData(named, messages, AnthropicMessagesRequestOptions{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("anthropic err = %v", err)
	}
	if _, _, err := BuildGoogleGenerateContentRequestData(named, messages, GoogleGenerateRequestOptions{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("google err = %v", err)
	}

	byHost := corelib.MaclawLLMConfig{URL: "https://api2.cursor.sh", Model: "default", Key: "access-token", Protocol: "openai"}
	if _, _, err := BuildOpenAIChatRequestData(byHost, messages, OpenAIChatRequestOptions{}); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("host err = %v", err)
	}
	if hit {
		t.Fatal("cursor chat left this process")
	}
}
