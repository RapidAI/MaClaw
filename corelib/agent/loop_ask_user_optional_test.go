package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

type askUserOptionalCallbacks struct {
	mockCallbacks
	req *AskUserRequest
}

func (m *askUserOptionalCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("ask_user", "ask user", map[string]interface{}{"type": "object"})}
}

func (m *askUserOptionalCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: AskUserResultMarker(m.req), Outcome: ToolExecutionOutcomeOK}
}

func optionalAskLoopClient(t *testing.T, first, second string, requests *atomic.Int32, sawMarker, sawNote *atomic.Bool) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		var req struct {
			Messages []map[string]interface{}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if strings.Contains(content, "__ASK_USER__") {
				sawMarker.Store(true)
			}
			if strings.Contains(content, "无需等待回复") {
				sawNote.Store(true)
			}
		}
		body := first
		if n > 1 && second != "" {
			body = second
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
}

func TestRunLoop_AskUserOptionalNoticeDoesNotPause(t *testing.T) {
	cb := &askUserOptionalCallbacks{
		req: &AskUserRequest{Question: "我先按默认路径继续处理。", InputType: "text", Requirement: AskUserRequirementOptional},
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
			maxIter:   3,
			sysPrompt: "sys",
		},
	}
	first := "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"\",\"tool_calls\":[{\"id\":\"call_ask\",\"type\":\"function\",\"function\":{\"name\":\"ask_user\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}"
	second := "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"已按默认路径继续处理完成\"},\"finish_reason\":\"stop\"}]}"
	var requests atomic.Int32
	var sawMarker, sawNote atomic.Bool
	hook := &askUserDeferHook{}
	result := RunLoop(cb, "整理一下目录", nil, optionalAskLoopClient(t, first, second, &requests, &sawMarker, &sawNote), hook)
	if result.Error != "" || result.HardExit {
		t.Fatalf("RunLoop error = %+v", result)
	}
	if result.AskUser != nil {
		t.Fatalf("optional notice paused the loop: %+v", result.AskUser)
	}
	if !strings.Contains(result.Text, "我先按这个方向继续处理") || !strings.Contains(result.Text, "已按默认路径继续处理完成") {
		t.Fatalf("result text = %q, want notice plus final answer", result.Text)
	}
	if noticeAt, answerAt := strings.Index(result.Text, "我先按这个方向继续处理"), strings.Index(result.Text, "已按默认路径继续处理完成"); noticeAt < 0 || answerAt < noticeAt {
		t.Fatalf("result text = %q, want the notice before the final answer", result.Text)
	}
	if sawMarker.Load() {
		t.Fatal("the optional ask marker was still sent back to the model")
	}
	if !sawNote.Load() {
		t.Fatal("the optional tool note was not sent back to the model")
	}
	if requests.Load() < 2 {
		t.Fatalf("loop did not continue to a new model request, got %d request(s)", requests.Load())
	}
}

func TestRunLoop_UnsafeOptionalAskStillPauses(t *testing.T) {
	cb := &askUserOptionalCallbacks{
		req: &AskUserRequest{Question: "现在支付吗？", Options: []string{"支付", "先看看"}, InputType: "choice", Requirement: AskUserRequirementOptional},
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
			maxIter:   3,
			sysPrompt: "sys",
		},
	}
	first := "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"\",\"tool_calls\":[{\"id\":\"call_ask\",\"type\":\"function\",\"function\":{\"name\":\"ask_user\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}"
	var requests atomic.Int32
	var sawMarker, sawNote atomic.Bool
	hook := &askUserDeferHook{}
	result := RunLoop(cb, "现在支付吗", nil, optionalAskLoopClient(t, first, "", &requests, &sawMarker, &sawNote), hook)
	if result.Error != "" || result.HardExit {
		t.Fatalf("RunLoop error = %+v", result)
	}
	if result.AskUser == nil {
		t.Fatal("an unsafe optional ask must still pause for the person")
	}
	if !strings.Contains(result.Text, "现在支付吗？") {
		t.Fatalf("result text = %q, want the payment question", result.Text)
	}
	if requests.Load() != 1 {
		t.Fatalf("unsafe optional ask made %d request(s), want to pause after the first", requests.Load())
	}
}
