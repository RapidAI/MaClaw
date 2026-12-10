package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

// observedCallCallbacks is a host that knows one tool call only looked at
// the world.
type observedCallCallbacks struct {
	mockCallbacks
}

func (o *observedCallCallbacks) IdenticalSuccessIsPollArgs(name, argsJSON string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "desktop")
}

// Bot 5 (2026-12-06): the bot re-read the same page with the same call
// and got the same summary back, and the drift guard ended the whole turn
// with "相同参数已经执行成功，停止重复。要改结果，请换参数。" — a run whose three
// posts were already published was reported as a failure. An observation
// the host classified as such gets a note, not the end of the turn.
func TestRunLoopObservedRepeatDoesNotEndTheTurn(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var respData map[string]interface{}
		if callCount <= 4 {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   fmt.Sprintf("call_%d", callCount),
									"type": "function",
									"function": map[string]interface{}{
										"name":      "desktop",
										"arguments": `{"action":"navigate","url":"https://creator.xiaohongshu.com/new/note-manager"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "三个平台都发出去了。"},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respData)
	}))
	defer server.Close()

	cb := &observedCallCallbacks{mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    20,
		sysPrompt:  "test",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("desktop", "cloud desktop", map[string]interface{}{"type": "object"})},
		toolResult: "opened in a new tab",
	}}

	result := RunLoop(cb, "发到知乎、CSDN和小红书", nil, nil)
	if result.Error != "" {
		t.Fatalf("an identical observation must not end the turn: %q", result.Error)
	}
	if result.HardExit {
		t.Fatal("an identical observation must not be a hard exit")
	}
	injected := false
	for _, e := range result.HistoryDelta {
		if e.Role != "user" {
			continue
		}
		if s, ok := e.Content.(string); ok && strings.Contains(s, "你已经用相同的参数做了同一个读取") {
			injected = true
			break
		}
	}
	if !injected {
		t.Fatal("the observation note was never injected")
	}
}

// A truncated preview is not the observation: two cuts of a growing page
// share the marker, and comparing it would stop a read whose page is
// still changing.
func TestObservedTruncatedResultIsNotARepeat(t *testing.T) {
	cut := "line\n\n... (已截断，共 20000 字节) ...\n\nline"
	calls := repeatToolCalls("desktop", `{"action":"probe"}`, cut, true, true, 3)
	for i := range calls {
		calls[i].observed = true
	}
	if _, seen := repeatedObservedCall(calls); seen != 1 {
		t.Fatalf("a truncated preview must not count as the same observation, seen=%d", seen)
	}
}

// A call the host classified as an observation is not a stalled continuous
// call: the same summary is not the same state.
func TestObservedCallIsNotAStalledContinuousCall(t *testing.T) {
	stalled := repeatToolCalls("desktop", `{"action":"navigate","url":"https://creator.xiaohongshu.com/new/note-manager"}`, "opened in a new tab", true, true, 3)
	if _, seen := repeatedStalledContinuousCall(stalled); seen != 3 {
		t.Fatalf("without the host's answer the repeat must still look stalled, seen=%d", seen)
	}
	for i := range stalled {
		stalled[i].observed = true
	}
	if _, seen := repeatedStalledContinuousCall(stalled); seen != 0 {
		t.Fatalf("an observation must not look stalled, seen=%d", seen)
	}
	id, seen := repeatedObservedCall(stalled)
	if seen != 3 || id == "" {
		t.Fatalf("identical observation seen=%d id=%q", seen, id)
	}
}

// classifiedSSHCallbacks has an answer for ssh, and that answer is a change.
type classifiedSSHCallbacks struct {
	mockCallbacks
}

func (c *classifiedSSHCallbacks) IdenticalSuccessIsPollArgs(string, string) bool {
	return false
}

func (c *classifiedSSHCallbacks) IdenticalSuccessClassified(name, _ string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "ssh")
}

func TestRepeatClassUnclassifiedContinuousPollIsAnObservation(t *testing.T) {
	record := toolCallRecord{name: "ssh", args: `{"command":"hostname"}`, result: "web-1\n", success: true, poll: true}
	classifyCallObservation(&mockCallbacks{}, &record)
	if !record.observed || !record.poll {
		t.Fatalf("unclassified ssh = %+v, want an observation that is still a poll", record)
	}
}

func TestRepeatClassClassifiedChangeStaysACommit(t *testing.T) {
	record := toolCallRecord{name: "ssh", args: `{"command":"rm /tmp/x"}`, result: "removed", success: true, poll: true}
	classifyCallObservation(&classifiedSSHCallbacks{}, &record)
	if record.observed {
		t.Fatal("a classified change must stay on the stalled-commit stop")
	}
}

func TestRepeatClassByArgsWithoutAClassStaysACommit(t *testing.T) {
	// A host that implements ByArgs and not Class keeps today's contract:
	// false is a change. Only a host that can say "unclassified" opens
	// the observation path.
	change := toolCallRecord{name: "ssh", args: `{"command":"hostname"}`, success: true, poll: true}
	classifyCallObservation(&observedCallCallbacks{}, &change)
	if change.observed {
		t.Fatal("a ByArgs false answer without Class must stay a change")
	}
	look := toolCallRecord{name: "desktop", args: `{"action":"navigate"}`, success: true, poll: true}
	classifyCallObservation(&observedCallCallbacks{}, &look)
	if !look.observed {
		t.Fatal("a ByArgs look stays an observation")
	}
}

func TestRepeatClassNameLevelCommitAndLocalPollStayPut(t *testing.T) {
	office := toolCallRecord{name: "office", args: `{"path":"a.pptx"}`, success: true, poll: false}
	classifyCallObservation(&mockCallbacks{}, &office)
	if office.observed || office.poll {
		t.Fatalf("a name-level commit must stay a commit: %+v", office)
	}
	page := toolCallRecord{name: "read_tool_result", args: `{"id":"h1","offset":0}`, success: true, poll: true}
	classifyCallObservation(&mockCallbacks{}, &page)
	if page.poll || page.observed {
		t.Fatalf("a spilled page stays a commit: %+v", page)
	}
	skipped := toolCallRecord{name: "ssh", args: `{"command":"hostname"}`, success: true, poll: false, skipped: true}
	classifyCallObservation(&mockCallbacks{}, &skipped)
	if skipped.observed || skipped.poll {
		t.Fatalf("a skipped landed commit stays a commit: %+v", skipped)
	}
	bash := toolCallRecord{name: "bash", args: `{"command":"echo test"}`, success: true, poll: true}
	classifyCallObservation(&mockCallbacks{}, &bash)
	if bash.observed {
		t.Fatal("a local poll is not owned by the continuous-tool detector")
	}
}

func TestRepeatClassFailedContinuousCallStaysAFailure(t *testing.T) {
	failed := toolCallRecord{name: "ssh", args: `{"command":"hostname"}`, result: "connection refused", success: false, poll: true}
	classifyCallObservation(&mockCallbacks{}, &failed)
	if failed.observed {
		t.Fatal("a failed remote command is not a measurement")
	}
	tail := repeatToolCalls("ssh", failed.args, failed.result, false, true, 4)
	for i := range tail {
		classifyCallObservation(&mockCallbacks{}, &tail[i])
	}
	if !driftFailureHint(tail) {
		t.Fatal("an identical failed remote command must still say the call did not succeed")
	}
	look := toolCallRecord{name: "desktop", args: `{"action":"navigate"}`, result: "timeout", success: false, poll: true}
	classifyCallObservation(&observedCallCallbacks{}, &look)
	if look.observed {
		t.Fatal("a failed look is not an observation")
	}
	page := toolCallRecord{name: "read_tool_result", args: `{"id":"h1","offset":0}`, success: false, poll: true}
	classifyCallObservation(&mockCallbacks{}, &page)
	if page.poll || page.observed {
		t.Fatalf("a failed spilled page stays a commit: %+v", page)
	}
}

func repeatSSHMeasurementServer(roundsBeforeAnswer int) (*httptest.Server, *int) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var respData map[string]interface{}
		if callCount <= roundsBeforeAnswer {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   fmt.Sprintf("call_%d", callCount),
									"type": "function",
									"function": map[string]interface{}{
										"name":      "ssh",
										"arguments": `{"command":"./bench --isa msa"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "同一组参数测得 12.4 ms，这一步可以交。"},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respData)
	}))
	return server, &callCount
}

func sshMeasurementCallbacks(serverURL string, maxIter int) *mockCallbacks {
	return &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: serverURL, Model: "test", Key: "test-key"},
		maxIter:    maxIter,
		sysPrompt:  "test",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("ssh", "remote command", map[string]interface{}{"type": "object"})},
		toolResult: "median 12.4 ms",
	}
}

func historyHas(delta []ConversationEntry, needle string) bool {
	for _, e := range delta {
		if e.Role != "user" {
			continue
		}
		if s, ok := e.Content.(string); ok && strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// An identical measurement is not a second commit. The coding host does not
// classify ssh, so the same benchmark numbers used to hard-exit the turn and
// fail the open step. The turn stays open, the model is told it re-read the
// same result, and that note does not call the measurement a failure.
func TestRepeatClassUnclassifiedSuccessStaysOpen(t *testing.T) {
	server, calls := repeatSSHMeasurementServer(4)
	defer server.Close()
	result := RunLoop(sshMeasurementCallbacks(server.URL, 12), "测一下这组参数", nil, nil)
	if result.Error != "" || result.HardExit {
		t.Fatalf("an unclassified identical success must not end the turn: %+v", result)
	}
	if result.Text != "同一组参数测得 12.4 ms，这一步可以交。" {
		t.Fatalf("text=%q calls=%d", result.Text, *calls)
	}
	if !historyHas(result.HistoryDelta, "你已经用相同的参数做了同一个读取") {
		t.Fatal("the observation note was never injected")
	}
	if historyHas(result.HistoryDelta, "调用没有成功") {
		t.Fatal("a successful measurement was described as a failed call")
	}
	if historyHas(result.HistoryDelta, "停止重复") {
		t.Fatal("the turn stopped inside the observation bound")
	}
}

// The observation bound still ends a long chain. The sentence is the one
// the stop already uses.
func TestRepeatClassUnclassifiedSuccessStopsAtBound(t *testing.T) {
	server, calls := repeatSSHMeasurementServer(20)
	defer server.Close()
	result := RunLoop(sshMeasurementCallbacks(server.URL, 12), "测一下这组参数", nil, nil)
	const want = "相同参数之前执行过，结果没有变化，停止重复。要改结果，请换参数。"
	if !result.HardExit || result.Error != want || result.Text != want {
		t.Fatalf("result=%+v calls=%d, the sixth identical observation must still stop", result, *calls)
	}
	if *calls != observedRepeatLimit+1 {
		t.Fatalf("model calls=%d, want the stop on copy %d", *calls, observedRepeatLimit+1)
	}
}

// A host that classified the call as a change still stops on the third copy.
func TestRepeatClassClassifiedChangeStillStops(t *testing.T) {
	server, calls := repeatSSHMeasurementServer(20)
	defer server.Close()
	base := sshMeasurementCallbacks(server.URL, 8)
	cb := &classifiedSSHCallbacks{mockCallbacks: *base}
	result := RunLoop(cb, "再执行一次删除", nil, nil)
	const want = "相同参数之前执行过，结果没有变化，停止重复。要改结果，请换参数。"
	if !result.HardExit || result.Error != want || result.Text != want {
		t.Fatalf("result=%+v calls=%d, a classified change must still stop", result, *calls)
	}
	if *calls != 3 {
		t.Fatalf("model calls=%d, want the stalled-commit stop on the third copy", *calls)
	}
	if historyHas(result.HistoryDelta, "你已经用相同的参数做了同一个读取") {
		t.Fatal("a classified change was told it was a read")
	}
}
