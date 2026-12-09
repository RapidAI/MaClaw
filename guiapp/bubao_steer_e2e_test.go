package guiapp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// 布宝插需求：端到端那一条。
//
// 前面那份单测（bubao_steer_test.go）钉的是队列这一层：排进去了、落地了、
// 没在跑就不收。这里钉的是整条链路 ——
//
//	App 的公开方法 → 注入队列 → 正在跑的那一轮 → 模型真的收到这句补充
//
// 跑的是真的循环（corelib 的 RunLoop + 生产回调 sharedAgentLoopCallbacks），
// 模型是假的（httptest）。没有真机时，这是能钉到的最远：
// 「模型照着补充改了做法」那一段只能对着真模型验，那是计划 §5 里留给真机
// 的那一项 —— 这里不冒充它。

// bubaoSteerE2EMessage 是发给假模型的一次请求里的一条消息。
type bubaoSteerE2EMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// bubaoSteerE2ERequest 是发给假模型的一次请求。
type bubaoSteerE2ERequest struct {
	Messages []bubaoSteerE2EMessage `json:"messages"`
}

// bubaoSteerE2EHasUserMessage 说这次请求里有没有一条**用户角色**的话，
// 内容里带着 needle。
//
// 必须是用户角色：补充落成系统背景的话，模型会把它当说明而不是指令 ——
// 那样「收到了」是假的。
func bubaoSteerE2EHasUserMessage(body, needle string) bool {
	var request bubaoSteerE2ERequest
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		return false
	}
	for _, message := range request.Messages {
		if message.Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(message.Content, &text); err != nil {
			continue
		}
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// 一件活在跑的时候，用户补一句；补充要落在**同一轮**的下一个迭代里，
// run id 不变，模型以用户角色的身份收到这句补充。
func TestBubaoSteerTaskReachesTheRunningLoopWithoutRestartingTheRun(t *testing.T) {
	path := "C:/tasks/steer-e2e"
	supplement := "顺便把海报也做出来"

	app := &App{}
	handler := &IMMessageHandler{}
	handler.app = app
	app.imHandler = handler
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "写周报",
		Status:      mcpStatusRunning,
		RunID:       "run-e2e",
		RequestID:   "req-e2e",
	})
	userID := desktopAIAssistantUserIDForProjectPath(path)

	var mu sync.Mutex
	var bodies []string
	var steerResult map[string]any
	var steerErr error

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		call := len(bodies)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			// 用户在这件活正跑的时候补一句 —— 走的是 App 的公开方法，
			// 和板面上那个「补充需求」按钮是同一条路。
			mu.Lock()
			steerResult, steerErr = app.BubaoSteerTask(path, supplement)
			mu.Unlock()
			// 这一轮的回答被截断：生产代码走的是「输出被切」那条恢复路，
			// 循环会带着上下文再问一次 —— 补充就该落在这一次里。
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"好，海报也一并做了"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &sharedAgentLoopCallbacks{
		handler:      handler,
		userID:       userID,
		loopCtx:      NewLoopContext(userID, 5, nil),
		llmCfg:       corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Key: "k"},
		maxIter:      5,
		systemPrompt: "你是布宝，按用户的交待做事。",
	}
	result := agent.RunLoop(cb, "写一份周报", nil, server.Client(), cb)

	mu.Lock()
	defer mu.Unlock()

	if steerErr != nil {
		t.Fatalf("the supplement was refused: %v", steerErr)
	}
	if steerResult["accepted"] != true {
		t.Fatalf("the supplement was not queued: %+v", steerResult)
	}
	if steerResult["run_id"] != "run-e2e" {
		t.Fatalf("run id = %v, want the running one", steerResult["run_id"])
	}

	// 活没被重开：run id 与状态都还在原处（插需求不是打断重开）。
	view, ok := app.mcpViewFromRegistry(path)
	if !ok {
		t.Fatal("the task disappeared")
	}
	if view.RunID != "run-e2e" || view.Status != mcpStatusRunning {
		t.Fatalf("the running task was disturbed: %+v", view)
	}

	if result.Error != "" {
		t.Fatalf("loop error: %s", result.Error)
	}
	if len(bodies) < 2 {
		t.Fatalf("requests = %d, want the loop to ask again after the cut-off reply", len(bodies))
	}
	// 模型真的收到了这句补充 —— 在下一次请求里，以用户角色的身份。
	if !bubaoSteerE2EHasUserMessage(bodies[1], supplement) {
		t.Fatalf("the model never saw the supplement as a user message: %s", bodies[1])
	}
}

// 补充没被这一轮读到时，用户必须知道它没算进这一轮的工作。
// 这里钉的是端到端那一半：这一轮直接答完了（没到下一个迭代边界），
// 补充就留在队列里 —— 用户看到的话是「还没生效」，不是「已加入」。
func TestBubaoSteerTaskKeepsAnUnreadSupplementForTheNextRound(t *testing.T) {
	path := "C:/tasks/steer-e2e-pending"
	supplement := "这句还没生效"

	app := &App{}
	handler := &IMMessageHandler{}
	handler.app = app
	app.imHandler = handler
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "写周报",
		Status:      mcpStatusRunning,
		RunID:       "run-e2e-pending",
	})
	userID := desktopAIAssistantUserIDForProjectPath(path)

	var mu sync.Mutex
	var bodies []string
	var steerErr error

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		call := len(bodies)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			// 用户在这件活正跑的时候补了一句 —— 走 App 的公开方法。
			mu.Lock()
			_, steerErr = app.BubaoSteerTask(path, supplement)
			mu.Unlock()
			// 这一轮直接答完了：循环不会再问第二次 —— 补充没赶上这一轮。
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"周报写好了"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"好"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &sharedAgentLoopCallbacks{
		handler:      handler,
		userID:       userID,
		loopCtx:      NewLoopContext(userID, 5, nil),
		llmCfg:       corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Key: "k"},
		maxIter:      5,
		systemPrompt: "你是布宝，按用户的交待做事。",
	}
	agent.RunLoop(cb, "写一份周报", nil, server.Client(), cb)

	mu.Lock()
	defer mu.Unlock()

	if steerErr != nil {
		t.Fatalf("the supplement was refused: %v", steerErr)
	}
	if len(bodies) != 1 {
		t.Fatalf("requests = %d, want this round to answer once", len(bodies))
	}
	// 这一轮模型没吃到这句补充 —— 它排在了这一轮之外。
	if bubaoSteerE2EHasUserMessage(bodies[0], supplement) {
		t.Fatalf("the supplement was applied to the round that never read it: %s", bodies[0])
	}

	// 队列里的补充活过了这一轮：用户必须知道它没算进这一轮的工作。
	note, err := app.BubaoSteerPendingNote(path)
	if err != nil {
		t.Fatalf("BubaoSteerPendingNote: %v", err)
	}
	if note == "" {
		t.Fatal("an unread supplement must be reported")
	}
	if !strings.Contains(note, supplement) {
		t.Fatalf("the note lost the user's words: %q", note)
	}
}
