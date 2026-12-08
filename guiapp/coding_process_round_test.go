package guiapp

import (
	"strings"
	"testing"
	"time"
)

// codingRoundTestCallbacks builds callbacks that collect the events of one
// coding turn.
func codingRoundTestCallbacks(t *testing.T, events *[]CodingAgentEvent) *codingSubAgentCallbacks {
	t.Helper()
	return &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			onProgress: func(text string) {
				event, ok := parseCodingAgentEventText(text)
				if !ok {
					t.Fatalf("the trail event must be a coding event, got %q", text)
				}
				*events = append(*events, event)
			},
		},
		task: &TaskItem{Index: 1, Title: "性能优化调查"},
	}
}

// The model states its purpose for the round before it calls a tool. That
// line is the white narration the trail shows above the round's rows.
func TestOnAssistantResponseEmitsTheRoundPurpose(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.OnAssistantResponse("我先摸清仓库结构和技术栈，再定位性能热点。", true, 0)
	if len(events) != 1 {
		t.Fatalf("expected one purpose line, got %d", len(events))
	}
	event := events[0]
	if event.Event != codingAgentEventKindAssistantNote.String() {
		t.Fatalf("expected an assistant_note, got %q", event.Event)
	}
	if event.Detail != "我先摸清仓库结构和技术栈，再定位性能热点。" {
		t.Fatalf("unexpected purpose line %q", event.Detail)
	}
	if event.Round != 1 {
		t.Fatalf("the first model round is round 1, got %d", event.Round)
	}

	// The final answer is not a purpose line: it has no tool calls and it
	// belongs to the answer bubble.
	events = nil
	cb.OnAssistantResponse("已经改好了。", false, 1)
	if len(events) != 0 {
		t.Fatalf("the final answer must not become a purpose line, got %v", events)
	}
}

// The round number counts the model's answers. It must NOT follow the
// loop's iteration: the loop rewinds its iteration when it replans or a
// guard refuses an answer, and two rounds with the same number would be
// merged by the trail.
func TestOnAssistantResponseCountsRoundsNotIterations(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.OnAssistantResponse("先跑一遍基线。", true, 0)
	// The loop replayed the same iteration after a replan.
	cb.OnAssistantResponse("再看一眼渲染入口。", true, 0)
	if len(events) != 2 {
		t.Fatalf("expected two purpose lines, got %d", len(events))
	}
	if events[0].Round != 1 || events[1].Round != 2 {
		t.Fatalf("rounds = (%d, %d), want (1, 2)", events[0].Round, events[1].Round)
	}
}

// A consultation that answered nothing bought no advice: the trail must not
// name a model for it.
func TestAdvisorModelIsDroppedWhenTheConsultationFails(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.codingAdvisorRecordModel("MiniMax-M4")
	if got := cb.codingAdvisorEventModel(); got != "MiniMax-M4" {
		t.Fatalf("the recorded model = %q, want MiniMax-M4", got)
	}
	cb.codingAdvisorForgetModel()
	if got := cb.codingAdvisorEventModel(); got != "" {
		t.Fatalf("a failed consultation must not name a model, got %q", got)
	}
	cb.emitToolFinishedEventWithExecutionResult(
		codingAdvisorToolName,
		`{"question":"这个改动够不够?"}`,
		codingToolExecutionResult{Text: "顾问未复核", Outcome: codingToolOutcomeFailed},
		time.Second,
	)
	if len(events) != 1 || events[0].Model != "" {
		t.Fatalf("the failed advisor row must not name a model, got %v", events)
	}
}

// A tool row belongs to the round that was running when it was called.
func TestToolFinishedEventCarriesTheRound(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.codingSetCurrentRound(2)
	cb.emitToolFinishedEventWithExecutionResult(
		"bash",
		`{"command":"go test ./..."}`,
		codingToolExecutionResult{Text: "ok", Outcome: codingToolOutcomeSuccess},
		time.Second,
	)
	if len(events) != 1 {
		t.Fatalf("expected one tool event, got %d", len(events))
	}
	if events[0].Round != 2 {
		t.Fatalf("the tool row must carry round 2, got %d", events[0].Round)
	}
	if events[0].Event != codingAgentEventKindToolFinished.String() {
		t.Fatalf("expected a tool_finished, got %q", events[0].Event)
	}
}

// The advisor marker names the model the advice came from.
func TestAdvisorToolEventCarriesTheAdvisorModel(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.codingAdvisorRecordModel("MiniMax-M4")
	cb.emitToolFinishedEventWithExecutionResult(
		codingAdvisorToolName,
		`{"question":"这个改动够不够?"}`,
		codingToolExecutionResult{Text: "先划边界", Outcome: codingToolOutcomeSuccess},
		time.Second,
	)
	if len(events) != 1 {
		t.Fatalf("expected one tool event, got %d", len(events))
	}
	if events[0].Model != "MiniMax-M4" {
		t.Fatalf("the advisor row must name the advisor model, got %q", events[0].Model)
	}

	// An ordinary tool names no model: the marker is the advisor's alone.
	events = nil
	cb.emitToolFinishedEventWithExecutionResult(
		"bash",
		`{"command":"go build ./..."}`,
		codingToolExecutionResult{Text: "ok", Outcome: codingToolOutcomeSuccess},
		time.Second,
	)
	if len(events) != 1 || events[0].Model != "" {
		t.Fatalf("an ordinary tool must not name a model, got %v", events)
	}
}

// The line window a read looked at. The trail shows it beside the file
// ("node.go (100~219)"), so the reader sees which part of the file the turn
// touched.
func TestCodingToolEventLineRange(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		args      string
		result    string
		wantStart int
		wantEnd   int
	}{
		{
			name:      "start line and length",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":100,"lines":120}`,
			wantStart: 100,
			wantEnd:   219,
		},
		{
			name:      "start and end line",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":10,"end_line":42}`,
			wantStart: 10,
			wantEnd:   42,
		},
		{
			name:      "the result window wins",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":100,"lines":120}`,
			result:    "body\n(lines 100-219 of 500)",
			wantStart: 100,
			wantEnd:   219,
		},
		{
			// The read tools write the whole window into the head:
			// "(lines 100-300 of 300)". The request asked for 500 lines, the
			// tool showed 300 — the trail must name the window the tool
			// really showed.
			name:      "the result range wins over the requested window",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":100,"lines":500}`,
			result:    "(lines 100-300 of 300)\nbody",
			wantStart: 100,
			wantEnd:   300,
		},
		{
			name:      "the showing marker wins",
			tool:      "ssh_read_file",
			args:      `{"path":"node.go","start_line":5}`,
			result:    "... showing 5-19. Next start_line=20",
			wantStart: 5,
			wantEnd:   19,
		},
		{
			// The read tools answer in the user's language. The Chinese
			// markers carry the same window as the English ones, so a
			// Chinese agent must not fall back to the requested window.
			name:      "the chinese result window wins",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":100,"lines":500}`,
			result:    "body\n... (共 500 行，显示第 100-300 行。下一段: start_line=301)",
			wantStart: 100,
			wantEnd:   300,
		},
		{
			name:      "the chinese whole file window wins",
			tool:      "read_file",
			args:      `{"path":"node.go","start_line":100}`,
			result:    "(第 100-219 行，共 219 行)\nbody",
			wantStart: 100,
			wantEnd:   219,
		},
		{
			// A tail read ("offset") has no start_line in the arguments:
			// the window is the end of the file.
			name:      "the chinese tail read names the window",
			tool:      "read_file",
			args:      `{"path":"node.go","offset":3}`,
			result:    "... (跳过前 7 行，显示最后 3 行，共 10 行)\nbody",
			wantStart: 8,
			wantEnd:   10,
		},
		{
			name:      "the english tail read names the window",
			tool:      "read_file",
			args:      `{"path":"node.go","offset":3}`,
			result:    "... (skipped first 7 lines, showing last 3 of 10 total)\nbody",
			wantStart: 8,
			wantEnd:   10,
		},
		{
			// The numbered read page (the OpenCode style) names the window
			// in its header: "Read file node.go, lines 100-219".
			name:      "the numbered page header names the window",
			tool:      "read_file",
			args:      `{"path":"node.go","line_numbers":true,"start_line":100}`,
			result:    "Read file node.go, lines 100-219\n100: body",
			wantStart: 100,
			wantEnd:   219,
		},
		{
			name: "a read without a window names none",
			tool: "read_file",
			args: `{"path":"node.go"}`,
		},
		{
			name: "another tool names none",
			tool: "bash",
			args: `{"command":"sed -n '1,20p' node.go"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end := codingToolEventLineRange(tc.tool, tc.args, tc.result)
			if start != tc.wantStart || end != tc.wantEnd {
				t.Fatalf("line range = (%d, %d), want (%d, %d)", start, end, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

// The read row of the trail carries the window it looked at.
func TestToolFinishedEventCarriesTheLineWindow(t *testing.T) {
	var events []CodingAgentEvent
	cb := codingRoundTestCallbacks(t, &events)

	cb.emitToolFinishedEventWithExecutionResult(
		"read_file",
		`{"path":"node.go","start_line":100,"lines":120}`,
		codingToolExecutionResult{Text: "body\n(lines 100-219 of 500)", Outcome: codingToolOutcomeSuccess},
		time.Second,
	)
	if len(events) != 1 {
		t.Fatalf("expected one tool event, got %d", len(events))
	}
	event := events[0]
	if event.StartLine != 100 || event.EndLine != 219 {
		t.Fatalf("line window = (%d, %d), want (100, 219)", event.StartLine, event.EndLine)
	}
	if len(event.Files) == 0 || !strings.Contains(event.Files[0], "node.go") {
		t.Fatalf("the read row must name the file, got %v", event.Files)
	}
}
