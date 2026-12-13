package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// mbotOverviewRouter wires the robot list aggregate and the shared journal
// on one service, the way the hub does.
func mbotOverviewRouter(t *testing.T, settings *convSettings, auth convAuth) *http.ServeMux {
	t.Helper()
	svc := botmgmt.NewService(settings)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots/overview", BotOverviewHandler(svc, auth))
	mux.HandleFunc("GET /api/v1/bots/conversation", BotConversationHandler(svc, auth))
	mux.HandleFunc("POST /api/v1/bots/conversation", BotConversationHandler(svc, auth))
	return mux
}

func mbotOverviewCall(t *testing.T, mux *http.ServeMux, method, target, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Machine-ID", "m1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func mbotOverviewSettings() *convSettings {
	return &convSettings{m: map[string]string{
		botmgmt.SettingsKey: `{"bots":[{"id":"bot_a","name":"阿凡提","instance_id":"ia","owner_user_id":"alice"},{"id":"bot_b","name":"手机","instance_id":"ib","owner_user_id":"alice"}],"grants":[{"id":"g","scope":"user","target_id":"alice"},{"id":"g2","scope":"user","target_id":"bob"}]}`,
	}}
}

// The robot list reads one aggregate instead of one transcript per robot:
// the last line of every robot, so a robot the person has not opened can
// still say that it spoke.
func TestBotOverviewRouteListsTheLastLineOfEveryRobot(t *testing.T) {
	mux := mbotOverviewRouter(t, mbotOverviewSettings(), convAuth{"tok-alice": "alice", "tok-bob": "bob"})
	write := func(token, botID, id, role, content string) {
		code, out := mbotOverviewCall(t, mux, http.MethodPost, "/api/v1/bots/conversation", token, map[string]any{
			"client_id": "client-A",
			"entries":   []map[string]any{{"bot_id": botID, "id": id, "kind": "message", "data": map[string]any{"role": role, "content": content}}},
		})
		if code != http.StatusOK {
			t.Fatalf("write %d %v", code, out)
		}
	}
	write("tok-alice", "bot_a", "m-1", "user", "帮我看下这个")
	write("tok-alice", "bot_a", "m-2", "assistant", "好的，我来处理")
	write("tok-alice", "bot_b", "m-3", "assistant", "手机这边没有异常")

	code, out := mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after=0", "tok-alice", nil)
	if code != http.StatusOK {
		t.Fatalf("overview %d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("overview items %v", out)
	}
	first, _ := items[0].(map[string]any)
	second, _ := items[1].(map[string]any)
	if first["bot_id"] != "bot_a" || first["text"] != "好的，我来处理" || first["role"] != "assistant" {
		t.Fatalf("bot_a line %v", first)
	}
	if first["seq"] != float64(2) {
		t.Fatalf("bot_a seq %v", first["seq"])
	}
	if second["bot_id"] != "bot_b" || second["text"] != "手机这边没有异常" {
		t.Fatalf("bot_b line %v", second)
	}
	if out["head"] != float64(3) {
		t.Fatalf("head %v", out["head"])
	}

	// Another person's journal is not visible here.
	code, out = mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after=0", "tok-bob", nil)
	items, _ = out["items"].([]any)
	if code != http.StatusOK || len(items) != 0 {
		t.Fatalf("bob overview %d %v", code, out)
	}

	// A cursor this journal does not have means the hub lost it: the client
	// is told to start over instead of waiting for a head that never comes.
	code, out = mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after=99", "tok-alice", nil)
	if code != http.StatusOK || out["reset"] != true {
		t.Fatalf("stale cursor %d %v", code, out)
	}
	items, _ = out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("stale cursor items %v", out)
	}
}

// The list does not spin: with a cursor the hub already knows about, the
// request waits for a new message instead of coming back empty right away.
func TestBotOverviewRouteWaitsForANewMessage(t *testing.T) {
	mux := mbotOverviewRouter(t, mbotOverviewSettings(), convAuth{"tok-alice": "alice"})
	code, out := mbotOverviewCall(t, mux, http.MethodPost, "/api/v1/bots/conversation", "tok-alice", map[string]any{
		"client_id": "client-A",
		"entries":   []map[string]any{{"bot_id": "bot_a", "id": "m-1", "kind": "message", "data": map[string]any{"role": "user", "content": "在的"}}},
	})
	if code != http.StatusOK {
		t.Fatalf("write %d %v", code, out)
	}
	head, _ := out["head"].(float64)
	start := time.Now()
	code, out = mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after="+strconv.FormatInt(int64(head), 10)+"&wait=1", "tok-alice", nil)
	waited := time.Since(start)
	if code != http.StatusOK {
		t.Fatalf("overview %d %v", code, out)
	}
	if waited < 900*time.Millisecond {
		t.Fatalf("the request did not wait for a new message (%v)", waited)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("the held request lost the list %v", out)
	}
}

// An edited message keeps its place in the list and shows its new text.
func TestBotOverviewRouteFollowsAnEdit(t *testing.T) {
	mux := mbotOverviewRouter(t, mbotOverviewSettings(), convAuth{"tok-alice": "alice"})
	write := func(content string) {
		code, out := mbotOverviewCall(t, mux, http.MethodPost, "/api/v1/bots/conversation", "tok-alice", map[string]any{
			"client_id": "client-A",
			"entries":   []map[string]any{{"bot_id": "bot_a", "id": "m-1", "kind": "message", "data": map[string]any{"role": "user", "content": content}}},
		})
		if code != http.StatusOK {
			t.Fatalf("write %d %v", code, out)
		}
	}
	write("写错了")
	write("改过来了")
	code, out := mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after=0", "tok-alice", nil)
	if code != http.StatusOK {
		t.Fatalf("overview %d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("overview items %v", out)
	}
	item, _ := items[0].(map[string]any)
	if item["text"] != "改过来了" {
		t.Fatalf("edited text %v", item)
	}
	if item["seq"] != float64(1) {
		t.Fatalf("the edit moved the line in the list %v", item["seq"])
	}
}

// A tool row is not a line of the conversation and must not become the
// preview of a robot.
func TestBotOverviewRouteSkipsToolRows(t *testing.T) {
	mux := mbotOverviewRouter(t, mbotOverviewSettings(), convAuth{"tok-alice": "alice"})
	code, out := mbotOverviewCall(t, mux, http.MethodPost, "/api/v1/bots/conversation", "tok-alice", map[string]any{
		"client_id": "client-A",
		"entries": []map[string]any{
			{"bot_id": "bot_a", "id": "m-1", "kind": "message", "data": map[string]any{"role": "assistant", "content": "真正的回复"}},
			{"bot_id": "bot_a", "id": "t-1", "kind": "message", "data": map[string]any{"role": "tool", "content": "工具输出"}},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("write %d %v", code, out)
	}
	code, out = mbotOverviewCall(t, mux, http.MethodGet, "/api/v1/bots/overview?after=0", "tok-alice", nil)
	if code != http.StatusOK {
		t.Fatalf("overview %d %v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("overview items %v", out)
	}
	item, _ := items[0].(map[string]any)
	if item["text"] != "真正的回复" {
		t.Fatalf("the tool row became the preview %v", item)
	}
}