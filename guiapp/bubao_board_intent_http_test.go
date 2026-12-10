package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// withBoardIntentEndpoint points the intent model at a local OpenAI-compatible
// endpoint. Only the endpoint is faked: the request builder, the wire format
// and the reader are the ones that ship.
func withBoardIntentEndpoint(t *testing.T, srv *httptest.Server) {
	t.Helper()
	orig := bubaoBoardIntentConfig
	t.Cleanup(func() { bubaoBoardIntentConfig = orig })
	bubaoBoardIntentConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{
			URL:      srv.URL,
			Key:      "test-key",
			Model:    "test-model",
			Protocol: "openai",
		}, true
	}
}

// boardIntentEndpoint serves one OpenAI-style chat completion and records what
// the app actually sent.
type boardIntentEndpoint struct {
	srv    *httptest.Server
	method string
	path   string
	auth   string
	body   string
}

func newBoardIntentEndpoint(t *testing.T, reply string, status int) *boardIntentEndpoint {
	t.Helper()
	endpoint := &boardIntentEndpoint{}
	endpoint.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint.method = r.Method
		endpoint.path = r.URL.Path
		endpoint.auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		endpoint.body = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			payload, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]string{"role": "assistant", "content": reply},
					"finish_reason": "stop",
				}},
			})
			_, _ = w.Write(payload)
			return
		}
		_, _ = w.Write([]byte(`{"error":{"message":"upstream is down"}}`))
	}))
	t.Cleanup(endpoint.srv.Close)
	return endpoint
}

// TestBubaoAnalyzeBoardIntentOverRealHTTP walks the whole path a model answer
// travels: BubaoAnalyzeBoardIntent → doSimpleLLMRequest → an OpenAI-compatible
// endpoint → the parsed reading. A stubbed model would prove nothing about the
// request the app really sends.
func TestBubaoAnalyzeBoardIntentOverRealHTTP(t *testing.T) {
	endpoint := newBoardIntentEndpoint(t, `{"facet":"done","topic":"天气","negated":true}`, http.StatusOK)
	withBoardIntentEndpoint(t, endpoint.srv)

	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "还有几个天气相关的没做完?", Lang: "zh-Hans"})
	if !result.Used {
		t.Fatalf("the model reading was not used: %+v", result)
	}
	if result.Facet != "done" || result.Topic != "天气" || !result.Negated {
		t.Fatalf("unexpected reading: %+v", result)
	}
	if endpoint.method != http.MethodPost {
		t.Fatalf("method = %q, want POST", endpoint.method)
	}
	if !strings.Contains(endpoint.path, "chat/completions") {
		t.Fatalf("path = %q, want the chat completions endpoint", endpoint.path)
	}
	if endpoint.auth == "" {
		t.Fatal("the request carried no authorization header")
	}
	if !strings.Contains(endpoint.body, "天气") {
		t.Fatalf("the request body lost the operator's sentence: %s", endpoint.body)
	}
	if !strings.Contains(endpoint.body, "布宝的板面问句判读器") {
		t.Fatalf("the request body lost the intent prompt: %s", endpoint.body)
	}
}

// TestBubaoAnalyzeBoardIntentOverRealHTTPCarriesTheBoardRows: the model can
// only judge which rows belong to the class if it sees them. The request has
// to carry the board's row names, and the rows it names back have to be rows
// that are really there.
func TestBubaoAnalyzeBoardIntentOverRealHTTPCarriesTheBoardRows(t *testing.T) {
	reply := "{\"facet\":\"total\",\"topic\":\"编程\",\"negated\":false,\"matched\":[\"开发一个贪吃蛇游戏，c++\",\"没听过的任务\"]}"
	endpoint := newBoardIntentEndpoint(t, reply, http.StatusOK)
	withBoardIntentEndpoint(t, endpoint.srv)

	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{
		Text: "有几个编程任务?",
		Lang: "zh-Hans",
		Rows: []string{"开发一个贪吃蛇游戏，c++", "北京天气", "北京天气，生成pdf"},
	})
	if !result.Used {
		t.Fatalf("the model reading was not used: %+v", result)
	}
	if !strings.Contains(endpoint.body, "开发一个贪吃蛇游戏，c++") {
		t.Fatalf("the request body did not carry the board's rows: %s", endpoint.body)
	}
	if len(result.Matched) != 1 || result.Matched[0] != "开发一个贪吃蛇游戏，c++" {
		t.Fatalf("matched = %#v, want only the row that is really on the board", result.Matched)
	}
}

// TestBubaoAnalyzeBoardIntentOverRealHTTPToleratesChattyModel: models wrap the
// object in prose. The reader has to survive that on the real path too.
func TestBubaoAnalyzeBoardIntentOverRealHTTPToleratesChattyModel(t *testing.T) {
	endpoint := newBoardIntentEndpoint(t, "好的，我读出来的是：\n```json\n{\"facet\":\"running\",\"topic\":\"龙芯开发\",\"negated\":false}\n```", http.StatusOK)
	withBoardIntentEndpoint(t, endpoint.srv)

	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "龙芯开发的任务有几个在跑?", Lang: "zh-Hans"})
	if !result.Used {
		t.Fatalf("the model reading was not used: %+v", result)
	}
	if result.Facet != "running" || result.Topic != "龙芯开发" || result.Negated {
		t.Fatalf("unexpected reading: %+v", result)
	}
}

// TestBubaoAnalyzeBoardIntentOverRealHTTPKeepsTheHostWhenTheEndpointFails: a
// broken upstream must not cost the user their answer — the host's own
// reading stands.
func TestBubaoAnalyzeBoardIntentOverRealHTTPKeepsTheHostWhenTheEndpointFails(t *testing.T) {
	endpoint := newBoardIntentEndpoint(t, "", http.StatusInternalServerError)
	withBoardIntentEndpoint(t, endpoint.srv)

	result := (&App{}).BubaoAnalyzeBoardIntent(BubaoBoardIntentRequest{Text: "有几个任务?", Lang: "zh-Hans"})
	if result.Used {
		t.Fatalf("a failing endpoint must not be used: %+v", result)
	}
	if result.Facet != "total" {
		t.Fatalf("unexpected facet: %+v", result)
	}
	if result.Reason == "" {
		t.Fatalf("a failing endpoint must be explained: %+v", result)
	}
}
