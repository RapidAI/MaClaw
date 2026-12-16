package guiapp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
)

type digestModelStub struct {
	calls int
	facts []string
	reply func(call int, fact string) (string, error)
}

func stubBubaoDigestModel(t *testing.T, reply func(call int, fact string) (string, error)) *digestModelStub {
	t.Helper()
	stub := &digestModelStub{reply: reply}
	oldConfig, oldFallback, oldAsk, oldTaskNames := bubaoDigestLLMConfig, bubaoDigestFallbackLLMConfig, bubaoDigestAskLLM, bubaoDigestTaskNamesFn
	bubaoDigestLLMConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1/digest-test", Model: "digest-test-model"}, true
	}
	bubaoDigestFallbackLLMConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	bubaoDigestAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
		stub.calls++
		fact := ""
		for _, message := range messages {
			if m, ok := message.(map[string]string); ok && m["role"] == "user" {
				fact = m["content"]
			}
		}
		stub.facts = append(stub.facts, fact)
		return stub.reply(stub.calls, fact)
	}
	bubaoDigestTaskNamesFn = func(a *App) []string {
		return []string{"贪吃蛇", "周报任务"}
	}
	t.Cleanup(func() {
		bubaoDigestLLMConfig = oldConfig
		bubaoDigestFallbackLLMConfig = oldFallback
		bubaoDigestAskLLM = oldAsk
		bubaoDigestTaskNamesFn = oldTaskNames
	})
	return stub
}

func digestSectionsRunes(sections BubaoChatDigestSections) int {
	total := 0
	for _, list := range [][]string{
		sections.Decisions, sections.Preferences, sections.OpenQuestions,
		sections.Files, sections.TaskNames,
	} {
		for _, item := range list {
			total += utf8.RuneCountInString(item)
		}
	}
	return total
}

func containsDigestItem(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestBubaoChatDigestIncrementalMergeAndRev(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stub := stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		switch call {
		case 1:
			if !strings.Contains(fact, "最终输出必须是中文") {
				t.Fatalf("first digest input missing new message: %s", fact)
			}
			if !strings.Contains(fact, "report.pdf") {
				t.Fatalf("first digest input missing attachment name: %s", fact)
			}
			return `{"sections":{"decisions":["最终输出必须是中文"],"preferences":[],"open_questions":["报告交付格式待定"],"files":["report.pdf"],"task_names":["贪吃蛇"]}}`, nil
		case 2:
			if !strings.Contains(fact, "最终输出必须是中文") {
				t.Fatalf("second digest input missing previous digest: %s", fact)
			}
			if !strings.Contains(fact, "模板用蓝色") || !strings.Contains(fact, "（#4）") {
				t.Fatalf("second digest input missing new segment: %s", fact)
			}
			return `{"sections":{"decisions":["最终输出必须是中文","模板用蓝色"],"preferences":["报告文件名 report.pdf"],"open_questions":[],"files":["report.pdf"],"task_names":["贪吃蛇"]}}`, nil
		}
		t.Fatalf("unexpected digest model call %d", call)
		return "", nil
	})

	first := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "请写一份报告，最终输出必须是中文。"},
			{ID: 2, Role: "assistant", Text: "好，交给任务去做了。", Report: &BubaoChatReportRow{
				Key:         "run1|started",
				Name:        "贪吃蛇",
				Attachments: []BubaoAttachmentRow{{Name: "report.pdf", Path: filepath.Join(t.TempDir(), "report.pdf")}},
			}},
		},
	})
	if first.Rev != 1 || first.FromID != 1 || first.ToID != 2 {
		t.Fatalf("first digest = %+v", first)
	}
	if first.PromptVersion != bubaoChatDigestPromptVersion || first.UpdatedAt == "" {
		t.Fatalf("first digest metadata = %+v", first)
	}
	if !containsDigestItem(first.Sections.Decisions, "最终输出必须是中文") {
		t.Fatalf("first digest decisions = %#v", first.Sections.Decisions)
	}
	if !containsDigestItem(first.Sections.Files, "report.pdf") || !containsDigestItem(first.Sections.TaskNames, "贪吃蛇") {
		t.Fatalf("first digest grounded fields = %+v", first.Sections)
	}

	second := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 1,
		Messages: []BubaoChatMessageRow{
			// 前端可以把带重叠的片段都送来：后端只取 to_id 之后的新增。
			{ID: 1, Role: "user", Text: "请写一份报告，最终输出必须是中文。"},
			{ID: 2, Role: "assistant", Text: "好，交给任务去做了。"},
			{ID: 3, Role: "user", Text: "模板用蓝色吧"},
			{ID: 4, Role: "assistant", Text: "好，任务按蓝色模板做。"},
		},
	})
	if second.Rev != 2 || second.FromID != 1 || second.ToID != 4 {
		t.Fatalf("second digest = %+v", second)
	}
	if !containsDigestItem(second.Sections.Decisions, "最终输出必须是中文") ||
		!containsDigestItem(second.Sections.Decisions, "模板用蓝色") {
		t.Fatalf("second digest decisions = %#v", second.Sections.Decisions)
	}

	// 旧 rev：不调用模型，也不覆盖新摘要。
	callsBefore := stub.calls
	stale := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages:    []BubaoChatMessageRow{{ID: 9, Role: "user", Text: "旧版本的更新"}},
	})
	if stale.Rev != 2 || stub.calls != callsBefore {
		t.Fatalf("stale rev update changed digest: %+v calls=%d->%d", stale, callsBefore, stub.calls)
	}

	// 重复的旧片段：to_id 之后没有新内容，不调用模型。
	behind := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 2,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "请写一份报告，最终输出必须是中文。"},
			{ID: 2, Role: "assistant", Text: "好，交给任务去做了。"},
			{ID: 3, Role: "user", Text: "模板用蓝色吧"},
			{ID: 4, Role: "assistant", Text: "好，任务按蓝色模板做。"},
		},
	})
	if behind.Rev != 2 || stub.calls != callsBefore {
		t.Fatalf("behind to_id update changed digest: %+v calls=%d->%d", behind, callsBefore, stub.calls)
	}

	// 模型在飞期间别处先提交了：旧 expectedRev 的提交必须丢弃，不覆盖新摘要。
	discarded, applied := app.bubaoChatDigestCommit("current", 0, 5, 6, BubaoChatDigestSections{
		Decisions: []string{"不应该出现"},
	})
	if applied || discarded.Rev != 2 || containsDigestItem(discarded.Sections.Decisions, "不应该出现") {
		t.Fatalf("stale commit was applied: applied=%v digest=%+v", applied, discarded)
	}

	got := app.BubaoChatDigestGet("")
	if got.Rev != 2 || got.ToID != 4 || got.SessionID != bubaoChatDigestCurrentSessionID {
		t.Fatalf("Get('') = %+v", got)
	}
}

func TestBubaoChatDigestFiltersNonFinalAndEmpty(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stub := stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		if call != 1 {
			t.Fatalf("unexpected digest model call %d", call)
		}
		return `{"sections":{"decisions":["只整理定稿后的消息"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
	})
	got := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "assistant", Briefing: &BubaoProfileBriefing{Key: "brief-1", Greeting: "早上好"}},
			{ID: 2, Role: "user", Text: "   "},
			{ID: 3, Role: "system", Text: "系统事件"},
			{ID: 4, Role: "assistant", Text: ""},
		},
	})
	if got.Rev != 0 || len(got.Sections.Decisions) != 0 || stub.calls != 0 {
		t.Fatalf("empty/non-final update = %+v calls=%d", got, stub.calls)
	}

	// 定稿后的用户 + 助手消息才触发一次更新。
	first := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 10, Role: "user", Text: "只整理这句话"},
			{ID: 11, Role: "assistant", Text: "好的"},
		},
	})
	if first.Rev != 1 || first.FromID != 10 || first.ToID != 11 || stub.calls != 1 {
		t.Fatalf("first update with real messages failed: %+v calls=%d", first, stub.calls)
	}
}

func TestBubaoChatDigestGroundingDropsInventedFilesAndTasks(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		return `{"sections":{"decisions":["改报告"],"preferences":[],"open_questions":[],"files":["report.pdf","草稿.docx","D:/tmp/fake.pdf","made-up.xlsx"],"task_names":["贪吃蛇","周报任务","编造任务"]}}`, nil
	})
	got := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "把 report.pdf 改一下，交给贪吃蛇那个任务"},
			{ID: 2, Role: "assistant", Text: "好，交出去了。", Report: &BubaoChatReportRow{
				Key:         "run9|started",
				Name:        "贪吃蛇",
				Attachments: []BubaoAttachmentRow{{Name: "草稿.docx"}},
			}},
		},
	})
	if got.Rev != 1 {
		t.Fatalf("grounded update failed: %+v", got)
	}
	if !containsDigestItem(got.Sections.Files, "report.pdf") || !containsDigestItem(got.Sections.Files, "草稿.docx") {
		t.Fatalf("valid files dropped: %#v", got.Sections.Files)
	}
	for _, bad := range []string{"D:/tmp/fake.pdf", "made-up.xlsx", "fake.pdf"} {
		if containsDigestItem(got.Sections.Files, bad) {
			t.Fatalf("invented/path file survived grounding: %#v", got.Sections.Files)
		}
	}
	if !containsDigestItem(got.Sections.TaskNames, "贪吃蛇") || !containsDigestItem(got.Sections.TaskNames, "周报任务") {
		t.Fatalf("valid task names dropped: %#v", got.Sections.TaskNames)
	}
	if containsDigestItem(got.Sections.TaskNames, "编造任务") {
		t.Fatalf("invented task name survived grounding: %#v", got.Sections.TaskNames)
	}
}

func TestBubaoChatDigestLengthCap400(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	manyDecisions := make([]string, 10)
	for i := range manyDecisions {
		manyDecisions[i] = strings.Repeat("决", 80-i)
	}
	// JSON 里用英文引号拼出来的模型输出：直接构造字符串。
	var b strings.Builder
	b.WriteString(`{"sections":{"decisions":[`)
	for i, item := range manyDecisions {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"` + item + `"`)
	}
	b.WriteString(`],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`)
	stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		return b.String(), nil
	})
	got := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "记一堆很长的决定"},
			{ID: 2, Role: "assistant", Text: "好的"},
		},
	})
	if got.Rev != 1 {
		t.Fatalf("long digest update failed: %+v", got)
	}
	total := digestSectionsRunes(got.Sections)
	if total == 0 || total > bubaoChatDigestBodyMaxRunes {
		t.Fatalf("digest body runes = %d, want 1..%d sections=%+v", total, bubaoChatDigestBodyMaxRunes, got.Sections)
	}
	if len(got.Sections.Decisions) == 0 {
		t.Fatalf("decisions lost in truncation: %+v", got.Sections)
	}
}

func TestBubaoChatDigestSensitiveRedactionAndOutputReject(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stub := stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		switch call {
		case 1:
			for _, secret := range []string{"sk-abcdefghijklmnop123456", "hunter2", "482913", "6222 0202 0000 1111"} {
				if strings.Contains(fact, secret) {
					t.Fatalf("sensitive text leaked to digest model: %q in %s", secret, fact)
				}
			}
			if !strings.Contains(fact, "[已脱敏]") {
				t.Fatalf("redaction marker missing from digest input: %s", fact)
			}
			return `{"sections":{"decisions":["记住约定"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		case 2:
			// 输出复核命中敏感内容：整条丢弃，保留上一版。
			return `{"sections":{"decisions":["报告用英文","密码是 secret123"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		case 3:
			return `{"sections":{"decisions":["sk-zyxwvutsrqponmlk987654"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		case 4:
			return "not json at all", nil
		}
		t.Fatalf("unexpected digest call %d", call)
		return "", nil
	})
	first := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "请记住我的 API Key 是 sk-abcdefghijklmnop123456，密码是 hunter2，验证码 482913，银行卡 6222 0202 0000 1111。"},
			{ID: 2, Role: "assistant", Text: "好的。"},
		},
	})
	if first.Rev != 1 || !containsDigestItem(first.Sections.Decisions, "记住约定") {
		t.Fatalf("first digest = %+v", first)
	}
	for i, nextID := range []int64{3, 5, 7} {
		next := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
			SessionID:   "current",
			ExpectedRev: 1,
			Messages: []BubaoChatMessageRow{
				{ID: nextID, Role: "user", Text: "新要求"},
				{ID: nextID + 1, Role: "assistant", Text: "好的"},
			},
		})
		if next.Rev != 1 || !containsDigestItem(next.Sections.Decisions, "记住约定") {
			t.Fatalf("rejected output %d changed digest: %+v", i+1, next)
		}
	}
	if stub.calls != 4 {
		t.Fatalf("model calls = %d, want 4", stub.calls)
	}
}

func TestBubaoChatDigestFailureKeepsPreviousAndRetriesFromToID(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stub := stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		switch call {
		case 1:
			return `{"sections":{"decisions":["第一轮定下的"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		case 2:
			return "", errors.New("digest model timeout")
		case 3:
			if strings.Contains(fact, "（#1）") || strings.Contains(fact, "（#2）") {
				t.Fatalf("retry rescanned already processed messages: %s", fact)
			}
			if !strings.Contains(fact, "（#3）") || !strings.Contains(fact, "（#6）") {
				t.Fatalf("retry input missing pending segment: %s", fact)
			}
			if !strings.Contains(fact, "第一轮定下的") {
				t.Fatalf("retry input missing previous digest: %s", fact)
			}
			return `{"sections":{"decisions":["第一轮定下的","第二轮补上的"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		}
		t.Fatalf("unexpected digest call %d", call)
		return "", nil
	})
	first := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "第一轮要求"},
			{ID: 2, Role: "assistant", Text: "第一轮答复"},
		},
	})
	if first.Rev != 1 || first.ToID != 2 {
		t.Fatalf("first digest = %+v", first)
	}
	failed := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 1,
		Messages: []BubaoChatMessageRow{
			{ID: 3, Role: "user", Text: "第二轮要求"},
			{ID: 4, Role: "assistant", Text: "第二轮答复"},
		},
	})
	if failed.Rev != 1 || failed.ToID != 2 || !containsDigestItem(failed.Sections.Decisions, "第一轮定下的") {
		t.Fatalf("failed update did not keep previous digest: %+v", failed)
	}
	retried := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 1,
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "第一轮要求"},
			{ID: 2, Role: "assistant", Text: "第一轮答复"},
			{ID: 3, Role: "user", Text: "第二轮要求"},
			{ID: 4, Role: "assistant", Text: "第二轮答复"},
			{ID: 5, Role: "user", Text: "第三轮要求"},
			{ID: 6, Role: "assistant", Text: "第三轮答复"},
		},
	})
	if retried.Rev != 2 || retried.FromID != 1 || retried.ToID != 6 {
		t.Fatalf("retried digest = %+v", retried)
	}
	if !containsDigestItem(retried.Sections.Decisions, "第二轮补上的") {
		t.Fatalf("retried decisions = %#v", retried.Sections.Decisions)
	}
	if stub.calls != 3 {
		t.Fatalf("model calls = %d, want 3", stub.calls)
	}
}

func TestBubaoChatDigestRotateResumeDeleteRoundtrip(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stub := stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		switch call {
		case 1:
			return `{"sections":{"decisions":["约定用中文"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		case 2:
			return `{"sections":{"decisions":["约定用中文","再加一条"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
		}
		t.Fatalf("unexpected digest call %d", call)
		return "", nil
	})
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "第一场的问题"},
			{ID: 2, Role: "assistant", Text: "第一场的回答"},
		},
		LastSeq: 2,
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("save state: %v", err)
	}
	first := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages:    state.Messages,
	})
	if first.Rev != 1 || !containsDigestItem(first.Sections.Decisions, "约定用中文") {
		t.Fatalf("first digest = %+v", first)
	}
	rotated, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "startup"})
	if err != nil || !rotated.Archived || rotated.SessionID == "" {
		t.Fatalf("rotate = %+v err=%v", rotated, err)
	}
	sessionX := rotated.SessionID
	// 快照后：当前场摘要被清掉，旧场摘要完整带进历史场次。
	if cleared := app.BubaoChatDigestGet("current"); cleared.Rev != 0 || bubaoChatDigestHasContent(cleared) {
		t.Fatalf("current digest not cleared after rotate: %+v", cleared)
	}
	archived := app.BubaoChatDigestGet(sessionX)
	if archived.Rev != 1 || archived.SessionID != sessionX || !containsDigestItem(archived.Sections.Decisions, "约定用中文") {
		t.Fatalf("archived digest = %+v", archived)
	}
	view, err := app.BubaoChatLoadSession(sessionX)
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if view.Digest == nil || !containsDigestItem(view.Digest.Sections.Decisions, "约定用中文") {
		t.Fatalf("session view digest = %+v", view.Digest)
	}

	// 「接着聊」：后端把旧场摘要复制为当前场次初始摘要，旧场保持只读。
	resumed := app.BubaoChatDigestResume(sessionX)
	if resumed.SessionID != "current" || resumed.Rev != 1 || !containsDigestItem(resumed.Sections.Decisions, "约定用中文") {
		t.Fatalf("resumed digest = %+v", resumed)
	}
	if current := app.BubaoChatDigestGet("current"); current.Rev != 1 || current.ToID != 2 {
		t.Fatalf("current digest after resume = %+v", current)
	}
	if source := app.BubaoChatDigestGet(sessionX); source.Rev != 1 || source.SessionID != sessionX {
		t.Fatalf("source digest mutated by resume: %+v", source)
	}

	// 续聊产生新摘要，然后「新开一场」：新快照带走新摘要，当前场清空。
	nextState := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 5, Role: "user", Text: "续聊的问题"},
			{ID: 6, Role: "assistant", Text: "续聊的回答"},
		},
		LastSeq: 6,
	}
	if err := app.SaveBubaoChatState(nextState); err != nil {
		t.Fatalf("save next state: %v", err)
	}
	second := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 1,
		Messages:    nextState.Messages,
	})
	if second.Rev != 2 || second.ToID != 6 || !containsDigestItem(second.Sections.Decisions, "再加一条") {
		t.Fatalf("second digest = %+v", second)
	}
	rotated2, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "new"})
	if err != nil || !rotated2.Archived || rotated2.SessionID == "" || rotated2.SessionID == sessionX {
		t.Fatalf("rotate new = %+v err=%v", rotated2, err)
	}
	sessionY := rotated2.SessionID
	if current := app.BubaoChatDigestGet("current"); current.Rev != 0 || bubaoChatDigestHasContent(current) {
		t.Fatalf("current digest not cleared after new: %+v", current)
	}
	if archivedY := app.BubaoChatDigestGet(sessionY); archivedY.Rev != 2 || !containsDigestItem(archivedY.Sections.Decisions, "再加一条") {
		t.Fatalf("archived new digest = %+v", archivedY)
	}
	if archivedX := app.BubaoChatDigestGet(sessionX); archivedX.Rev != 1 {
		t.Fatalf("older archived digest changed: %+v", archivedX)
	}

	if err := app.BubaoChatDeleteSession(sessionY); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if gone := app.BubaoChatDigestGet(sessionY); gone.Rev != 0 || bubaoChatDigestHasContent(gone) {
		t.Fatalf("deleted session digest survived: %+v", gone)
	}
	if stub.calls != 2 {
		t.Fatalf("model calls = %d, want 2", stub.calls)
	}
}

func TestBubaoChatDigestPrunedWithSession(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		return `{"sections":{"decisions":["这一场的约定"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
	})
	var firstSessionID string
	for i := 0; i < bubaoChatSessionKeep+1; i++ {
		id := int64(100 + i*2)
		state := BubaoChatState{
			Messages: []BubaoChatMessageRow{
				{ID: id, Role: "user", Text: "第 " + strings.Repeat("场", i+1) + " 个问题"},
				{ID: id + 1, Role: "assistant", Text: "第 " + strings.Repeat("场", i+1) + " 个回答"},
			},
			LastSeq: id + 1,
		}
		if err := app.SaveBubaoChatState(state); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		digest := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
			SessionID:   "current",
			ExpectedRev: 0,
			Messages:    state.Messages,
		})
		if digest.Rev != 1 {
			t.Fatalf("digest %d = %+v", i, digest)
		}
		rotated, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "new"})
		if err != nil || !rotated.Archived {
			t.Fatalf("rotate %d = %+v err=%v", i, rotated, err)
		}
		if i == 0 {
			firstSessionID = rotated.SessionID
		}
	}
	if sessions := app.BubaoChatListSessions(); len(sessions) != bubaoChatSessionKeep {
		t.Fatalf("kept sessions = %d, want %d", len(sessions), bubaoChatSessionKeep)
	}
	if gone := app.BubaoChatDigestGet(firstSessionID); gone.Rev != 0 || bubaoChatDigestHasContent(gone) {
		t.Fatalf("pruned session digest survived: %+v", gone)
	}
}

func TestBubaoChatDigestMigratesOldDatabase(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	dbPath := filepath.Join(home, ".maclaw", "data", "bubao_chat_state.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// 老库：没有 task_key / briefing_json 列，也没有 bubao_chat_digest 表。
	legacy := `
		CREATE TABLE bubao_chat_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');
		CREATE TABLE bubao_chat_messages (location INTEGER NOT NULL, position INTEGER NOT NULL, message_id INTEGER NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL DEFAULT '', report_json TEXT, PRIMARY KEY(location, position));
		INSERT INTO bubao_chat_messages(location, position, message_id, role, content) VALUES(0, 0, 7, 'user', '老库里的话');
	`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("create legacy db: %v", err)
	}
	stubBubaoDigestModel(t, func(call int, fact string) (string, error) {
		return `{"sections":{"decisions":["老库里的约定"],"preferences":[],"open_questions":[],"files":[],"task_names":[]}}`, nil
	})
	// 读空摘要不报错（表由 schema/迁移自动补建）。
	if empty := app.BubaoChatDigestGet("current"); empty.Rev != 0 || bubaoChatDigestHasContent(empty) {
		t.Fatalf("old db digest should start empty: %+v", empty)
	}
	updated := app.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{
		SessionID:   "current",
		ExpectedRev: 0,
		Messages: []BubaoChatMessageRow{
			{ID: 7, Role: "user", Text: "老库里的话"},
			{ID: 8, Role: "assistant", Text: "回答"},
		},
	})
	if updated.Rev != 1 || !containsDigestItem(updated.Sections.Decisions, "老库里的约定") {
		t.Fatalf("updated digest on migrated db = %+v", updated)
	}
	// 快照把摘要带进历史场次（迁移后的老库快照路径也一致）。
	rotated, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "startup"})
	if err != nil || !rotated.Archived || rotated.SessionID == "" {
		t.Fatalf("rotate on migrated db = %+v err=%v", rotated, err)
	}
	if archived := app.BubaoChatDigestGet(rotated.SessionID); archived.Rev != 1 {
		t.Fatalf("migrated db archived digest = %+v", archived)
	}
}

func TestBubaoChatDigestPromptInjectionInComposeReply(t *testing.T) {
	digest := &BubaoChatDigest{
		SessionID: "current",
		FromID:    1,
		ToID:      8,
		Rev:       2,
		Sections: BubaoChatDigestSections{
			Decisions:     []string{"最终输出必须是中文"},
			Preferences:   []string{"报告用蓝色模板"},
			OpenQuestions: []string{"交付格式待定"},
			Files:         []string{"report.pdf"},
			TaskNames:     []string{"贪吃蛇"},
		},
	}
	sheet := bubaoReplyFactSheet(BubaoComposeReplyRequest{
		UserText:   "刚才说过的要求是什么",
		Goal:       "刚才说过的要求是什么",
		Intent:     "create_task",
		Digest:     digest,
		RecentChat: []string{"最近一句原话", "更早一句原话"},
	}, "刚才说过的要求是什么")
	for _, want := range []string{
		"较早对话的摘要", "最终输出必须是中文", "报告用蓝色模板", "交付格式待定",
		"report.pdf", "贪吃蛇", "最近几句原文", "最近一句原话", "更早一句原话",
		"与用户当前这句话冲突时以当前这句话为准", "任务状态、进度、清单以本回合事实为准",
	} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("fact sheet missing %q:\n%s", want, sheet)
		}
	}
	prompt := bubaoReplySystemPrompt(BubaoComposeReplyRequest{Lang: "zh-Hans", Digest: digest})
	if !strings.Contains(prompt, "用户当前这句话永远优先于摘要") || !strings.Contains(prompt, "摘要不是事实源") {
		t.Fatalf("system prompt missing digest precedence rule: %s", prompt)
	}
	// 摘要为空 / 没有最近原文时不注入多余段落。
	plain := bubaoReplyFactSheet(BubaoComposeReplyRequest{UserText: "建个贪吃蛇任务", Goal: "建个贪吃蛇任务", Intent: "create_task"}, "建个贪吃蛇任务")
	if strings.Contains(plain, "较早对话的摘要") || strings.Contains(plain, "最近几句原文") {
		t.Fatalf("empty digest injected context: %s", plain)
	}
}

func TestBubaoChatDigestNilApp(t *testing.T) {
	var nilApp *App
	if got := nilApp.BubaoChatDigestGet("current"); got.Rev != 0 || bubaoChatDigestHasContent(got) {
		t.Fatalf("nil app Get = %+v", got)
	}
	if got := nilApp.BubaoChatDigestUpdate(BubaoChatDigestUpdateRequest{SessionID: "current", Messages: []BubaoChatMessageRow{{ID: 1, Role: "user", Text: "hi"}}}); got.Rev != 0 {
		t.Fatalf("nil app Update = %+v", got)
	}
	if got := nilApp.BubaoChatDigestResume("chat-x"); got.Rev != 0 || got.SessionID != "current" {
		t.Fatalf("nil app Resume = %+v", got)
	}
}
