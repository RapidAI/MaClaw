package agentservice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The srv bot must be the kind of host the loop asks for its reads.
var _ agent.ContentRetrievalHostRunner = (*coreAgentCallbacks)(nil)

// A bot's entry reads its own library before the model answers, and the
// read reaches the model as a tool message rather than as prompt text.

func botLibraryCallbacks(store KnowledgeStore, botID, userText string) *coreAgentCallbacks {
	return &coreAgentCallbacks{
		botID:          botID,
		userText:       userText,
		principal:      Principal{TenantID: "tenant-a", UserID: "user-a"},
		knowledgeStore: store,
	}
}

func libraryStore() *stubKnowledgeStore {
	return &stubKnowledgeStore{results: []knowledge.SearchResult{{
		Source:  knowledge.Source{ID: "src-1", Title: "运维手册"},
		Snippet: "重启服务前先看这一页。",
		Score:   3.2,
	}}}
}

func TestBotTurnReadsItsOwnLibraryByDefault(t *testing.T) {
	cb := botLibraryCallbacks(libraryStore(), "bot-a", "重启服务前要做什么")
	name, args, result, ok := cb.RunContentRetrievalStep()
	if !ok || name != "knowledge_search" {
		t.Fatalf("step name=%q ok=%v", name, ok)
	}
	if !strings.Contains(args, "重启服务前要做什么") {
		t.Fatalf("the step did not search with the person's own words: %q", args)
	}
	if !strings.Contains(result, "重启服务前先看这一页") {
		t.Fatalf("the library body did not reach the model: %q", result)
	}
	// The loop asks the host before every model request, so one turn reads
	// the library once.
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("the library was searched twice in one turn")
	}
}

func TestBotTurnDoesNotReadAnEmptyLibrary(t *testing.T) {
	cb := botLibraryCallbacks(&stubKnowledgeStore{}, "bot-a", "今天天气怎么样")
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("an empty library handed the model a body")
	}
}

func TestAssistantTurnKeepsTheLibraryOnTheModel(t *testing.T) {
	cb := botLibraryCallbacks(libraryStore(), "", "重启服务前要做什么")
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("an assistant conversation read the library by itself")
	}
}

func TestBotSaveRequestDoesNotReadTheLibrary(t *testing.T) {
	cb := botLibraryCallbacks(libraryStore(), "bot-a", "把这份运维手册保存到知识库")
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("a save request read the library instead of writing to it")
	}
}

func TestBotTurnWithoutALibraryReadsNothing(t *testing.T) {
	cb := botLibraryCallbacks(nil, "bot-a", "重启服务前要做什么")
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("a bot without a library read one")
	}
}

// A read that failed is not an empty library. The bot has to be able to
// tell the difference, or a store that is down looks like a library with
// nothing in it.
func TestBotTurnTellsTheModelWhenTheLibraryReadFailed(t *testing.T) {
	cb := botLibraryCallbacks(failingKnowledgeStore{err: errors.New("store is down")}, "bot-a", "重启服务前要做什么")
	name, _, result, ok := cb.RunContentRetrievalStep()
	if !ok || name != "knowledge_search" {
		t.Fatalf("a failed read was hidden from the model: name=%q ok=%v", name, ok)
	}
	if !strings.Contains(result, "store is down") {
		t.Fatalf("the failure did not reach the model: %q", result)
	}
}

// The library is the store OR the enterprise rows under the data dir.
func TestBotTurnReadsTheLibraryThatExists(t *testing.T) {
	cb := botLibraryCallbacks(nil, "bot-a", "重启服务前要做什么")
	if cb.contentRetrievalOwned() {
		t.Fatal("a bot with no library at all claimed one")
	}
	cb.dataDir = t.TempDir()
	if !cb.contentRetrievalOwned() {
		t.Fatal("a bot with an enterprise library refused to read it")
	}
}

// failingKnowledgeStore is a store that cannot be read.
type failingKnowledgeStore struct {
	stubKnowledgeStore
	err error
}

func (s failingKnowledgeStore) Search(context.Context, knowledge.SearchOptions) ([]knowledge.SearchResult, error) {
	return nil, s.err
}

func TestBotTurnReachesTheModelWithItsOwnLibrary(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	executor := &CoreAgentExecutor{HTTPClient: server.Client()}
	defer func() { _ = executor.Close() }()
	executor.SetKnowledgeStore(libraryStore())
	if _, err := executor.Execute(context.Background(), ExecuteRequest{
		Config:    corelib.AppConfig{MaclawLLMUrl: server.URL, MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"},
		Principal: Principal{TenantID: "tenant-a", UserID: "user-a"},
		DataDir:   t.TempDir(),
		Instance:  Instance{Workspace: t.TempDir(), Metadata: map[string]string{"hub_bot": "1"}},
		Session:   Session{ID: "session-a", AgentID: "agent-a"},
		Message:   Message{ID: "message-a", Content: "重启服务前要做什么", Metadata: map[string]string{"bot_id": "bot-a"}},
	}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(body, "重启服务前先看这一页") {
		t.Fatalf("the library body did not reach the model: %s", body)
	}
	// The read is a tool result, not prompt text: the bot's system prompt
	// stays free of library bodies.
	if strings.Contains(body, "知识库参考（自动检索）") {
		t.Fatalf("the library body was injected as prompt text: %s", body)
	}
}

