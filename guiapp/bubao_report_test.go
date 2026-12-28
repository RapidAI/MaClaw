package guiapp

import (
	"fmt"
	"strings"
	"testing"
)

// 布宝的任务完成报告：结论、完整回答、产出物。
//
// 这几件事各自有边界，测试把它们钉住：完整回答必须是任务最后那一条
// 自己的回复（不是视图里的短摘要），产出物必须来自这一轮真正交付的
// 文件，结论必须是一段人话而不是 Markdown。

func TestBubaoReportBodyTakesTheCompleteAnswer(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "把周报整理出来"},
		{Role: "assistant", Content: "我先看看数据目录。"},
		{Role: "assistant", Content: "周报已经写好，放在 D:\\out\\report.docx。"},
	}
	view := mcpTaskView{Text: "短摘要"}
	body := bubaoReportBody(items, view, bubaoReasonCompleted)
	if body != "周报已经写好，放在 D:\\out\\report.docx。" {
		t.Fatalf("body = %q, want the last assistant answer", body)
	}
}

func TestBubaoReportBodyFallsBackToTheView(t *testing.T) {
	view := mcpTaskView{Text: "任务视图里的结果"}
	if body := bubaoReportBody(nil, view, bubaoReasonCompleted); body != "任务视图里的结果" {
		t.Fatalf("body = %q, want the view text", body)
	}
}

func TestBubaoReportBodySkipsTheUserRows(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "用户说的话不是任务的结果"},
	}
	if body := bubaoReportBody(items, mcpTaskView{}, bubaoReasonCompleted); body != "" {
		t.Fatalf("body = %q, want empty", body)
	}
}

// A round that broke is described by its error: that is what the user has to
// act on, not the last thing the task said before it died.
func TestBubaoReportBodyUsesTheErrorForABrokenRound(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", Content: "我先看看数据目录。"},
	}
	view := mcpTaskView{Text: "短摘要", Error: "编译失败"}
	if body := bubaoReportBody(items, view, bubaoReasonFailed); body != "编译失败" {
		t.Fatalf("body = %q, want the error", body)
	}
	if body := bubaoReportBody(items, view, bubaoReasonStalled); body != "编译失败" {
		t.Fatalf("body = %q, want the error for a stalled round", body)
	}
}

func TestBubaoReportAttachmentsListsDeliveredFiles(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/report.pdf", "D:/out/report.pdf"}},
		{Role: "assistant", LocalFilePaths: []string{"D:\\out\\notes.md"}},
		{Role: "user", LocalFilePaths: []string{"D:/out/not-delivered.txt"}},
	}
	got, total := bubaoReportAttachments(items, false)
	if len(got) != 2 {
		t.Fatalf("attachments = %#v, want two files", got)
	}
	// 用户自己交进去的文件不算产出：总数也不算。
	if total != 2 {
		t.Fatalf("total = %d, want 2", total)
	}
	if got[0]["name"] != "report.pdf" {
		t.Fatalf("first name = %v, want report.pdf", got[0]["name"])
	}
	if got[1]["name"] != "notes.md" {
		t.Fatalf("second name = %v, want notes.md", got[1]["name"])
	}
	if _, marked := got[0]["remote"]; marked {
		t.Fatalf("a local file must not be marked remote: %#v", got[0])
	}
}

func TestBubaoReportAttachmentsMarksRemoteFiles(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/report.pdf"}},
	}
	got, total := bubaoReportAttachments(items, true)
	if len(got) != 1 {
		t.Fatalf("attachments = %#v, want one file", got)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
	if got[0]["remote"] != true {
		t.Fatalf("a remote file must be marked: %#v", got[0])
	}
}

// The list is capped, the count is not: a report that quietly drops files
// reads as "these are all of them", and that is a lie.
func TestBubaoReportAttachmentsCountsBeyondTheCap(t *testing.T) {
	var files []string
	for i := 0; i < bubaoReportMaxAttachments+3; i++ {
		files = append(files, fmt.Sprintf("D:/out/file-%d.bin", i))
	}
	items := []ProjectConversationHistoryItem{{Role: "assistant", LocalFilePaths: files}}
	got, total := bubaoReportAttachments(items, false)
	if len(got) != bubaoReportMaxAttachments {
		t.Fatalf("listed = %d, want the cap %d", len(got), bubaoReportMaxAttachments)
	}
	if total != bubaoReportMaxAttachments+3 {
		t.Fatalf("total = %d, want %d", total, bubaoReportMaxAttachments+3)
	}
}

// 主产物排第一：任务先写每页的配图，最后才把成品组装出来；照对话顺序
// 列，成品落在最后。同一档保持对话顺序 —— 配图仍按写出的先后排。后缀
// 大小写不参与判断（.PPTX 与 .pptx 同样算成品）。
func TestBubaoReportAttachmentsListsTheMainDeliverableFirst(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/slide_001.png", "D:/out/slide_002.png"}},
		{Role: "assistant", LocalFilePaths: []string{"D:\\out\\北京建成1000年.PPTX"}},
	}
	got, total := bubaoReportAttachments(items, false)
	if total != 3 {
		t.Fatalf("total = %d, want 3", total)
	}
	if got[0]["name"] != "北京建成1000年.PPTX" {
		t.Fatalf("first name = %v, want the assembled PPT first", got[0]["name"])
	}
	if got[1]["name"] != "slide_001.png" || got[2]["name"] != "slide_002.png" {
		t.Fatalf("intermediates = %v, %v, want them after the main file in written order", got[1]["name"], got[2]["name"])
	}
}

// .md 常常是工作笔记而不是成品：它不算主产物。海报任务真正交出来的那
// 张图仍在最前，笔记跟在后面；成件只有 md 的清单保持原顺序。
func TestBubaoReportAttachmentsDoesNotRankMarkdownAboveTheDeliverable(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/poster.png", "D:/out/说明.md"}},
	}
	got, _ := bubaoReportAttachments(items, false)
	if got[0]["name"] != "poster.png" {
		t.Fatalf("first name = %v, want the delivered image first", got[0]["name"])
	}
	if got[1]["name"] != "说明.md" {
		t.Fatalf("second name = %v, want the note after it", got[1]["name"])
	}
}

// 没有成品时顺序不许动：过程文件仍按对话顺序列，排序只是把成品提前，
// 不能把没有成品的清单重排一遍。
func TestBubaoReportAttachmentsKeepsTheOrderWithoutAMainDeliverable(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", LocalFilePaths: []string{"D:/out/log.txt", "D:/out/render.png", "D:/out/data.json"}},
	}
	got, _ := bubaoReportAttachments(items, false)
	for i, want := range []string{"log.txt", "render.png", "data.json"} {
		if got[i]["name"] != want {
			t.Fatalf("position %d = %v, want %v", i, got[i]["name"], want)
		}
	}
}

// 成品列得晚也得在榜上：14 个产物里成品最后写出，上限照搬对话顺序的
// 话成品整个被截掉，卡片上就只剩配图了。
func TestBubaoReportAttachmentsCapKeepsTheMainDeliverable(t *testing.T) {
	var files []string
	for i := 0; i < bubaoReportMaxAttachments+2; i++ {
		files = append(files, fmt.Sprintf("D:/out/slide_%03d.png", i))
	}
	files = append(files, "D:/out/北京建成1000年.pptx")
	items := []ProjectConversationHistoryItem{{Role: "assistant", LocalFilePaths: files}}
	got, total := bubaoReportAttachments(items, false)
	if total != bubaoReportMaxAttachments+3 {
		t.Fatalf("total = %d, want %d", total, bubaoReportMaxAttachments+3)
	}
	if len(got) != bubaoReportMaxAttachments {
		t.Fatalf("listed = %d, want the cap %d", len(got), bubaoReportMaxAttachments)
	}
	if got[0]["name"] != "北京建成1000年.pptx" {
		t.Fatalf("first name = %v, want the assembled PPT inside the cap", got[0]["name"])
	}
}

// The enriched report must land on the bubble the status already opened:
// same task, same run, same reason. A different run id there would say the
// same thing twice.
func TestBubaoReportPayloadCarriesTheResult(t *testing.T) {
	view := mcpTaskView{
		ProjectPath: "D:/work/tasks/kb",
		Name:        "知识库同步脚本",
		Status:      mcpStatusCompleted,
		Text:        "短摘要",
		RunID:       "run-1",
		FinishedAt:  "2026-12-06T08:00:00Z",
	}
	attachments := []map[string]any{{"name": "report.docx", "path": "D:/out/report.docx"}}
	payload := bubaoReportPayload(view, bubaoReasonCompleted, "知识库同步脚本", "D:/work/tasks/kb", "完整回答", "结论", attachments, 1, nil)
	if payload["body"] != "完整回答" {
		t.Fatalf("body = %v, want the complete answer", payload["body"])
	}
	if payload["conclusion"] != "结论" {
		t.Fatalf("conclusion = %v, want the conclusion", payload["conclusion"])
	}
	if payload["enriched"] != true {
		t.Fatalf("enriched = %v, want true", payload["enriched"])
	}
	if payload["run_id"] != "run-1" {
		t.Fatalf("run_id = %v, want the same run as the status", payload["run_id"])
	}
	if payload["reason"] != bubaoReasonCompleted {
		t.Fatalf("reason = %v, want the same reason as the status", payload["reason"])
	}
	if payload["project_path"] != "D:/work/tasks/kb" {
		t.Fatalf("project_path = %v", payload["project_path"])
	}
	files, ok := payload["attachments"].([]map[string]any)
	if !ok || len(files) != 1 {
		t.Fatalf("attachments = %#v", payload["attachments"])
	}
	if payload["attachments_total"] != 1 {
		t.Fatalf("attachments_total = %v, want 1", payload["attachments_total"])
	}
	if payload["attachments_truncated"] != false {
		t.Fatalf("attachments_truncated = %v, want false", payload["attachments_truncated"])
	}
}

func TestSanitizeBubaoReportConclusionKeepsTheWords(t *testing.T) {
	got := sanitizeBubaoReportConclusion("布宝：周报已经写好，放在 D:\\out\\report.docx。")
	if got != "周报已经写好，放在 D:\\out\\report.docx。" {
		t.Fatalf("conclusion = %q", got)
	}
}

func TestSanitizeBubaoReportConclusionRejectsMarkdown(t *testing.T) {
	if got := sanitizeBubaoReportConclusion("# 周报\n\n正文"); got != "" {
		t.Fatalf("conclusion = %q, want empty for a heading", got)
	}
	if got := sanitizeBubaoReportConclusion("正文\n\x60\x60\x60\n代码\n\x60\x60\x60"); got != "" {
		t.Fatalf("conclusion = %q, want empty for a code fence", got)
	}
}

func TestSanitizeBubaoReportConclusionFixesTheRetiredWord(t *testing.T) {
	got := sanitizeBubaoReportConclusion("这个事项已经处理完了。")
	if strings.Contains(got, "事项") {
		t.Fatalf("conclusion = %q, must not say 事项", got)
	}
	if !strings.Contains(got, "任务") {
		t.Fatalf("conclusion = %q, want 任务", got)
	}
}

func TestBubaoReportLanguageReadsTheTaskWords(t *testing.T) {
	if got := bubaoReportLanguage("帮我把周报整理出来", "en"); got != "zh-Hans" {
		t.Fatalf("language = %q, want zh-Hans", got)
	}
	if got := bubaoReportLanguage("幫我把週報整理出來", "en"); got != "zh-Hant" {
		t.Fatalf("language = %q, want zh-Hant", got)
	}
	if got := bubaoReportLanguage("write the weekly report", "en"); got != "en" {
		t.Fatalf("language = %q, want en", got)
	}
	if got := bubaoReportLanguage("write the weekly report", "zh"); got != "zh-Hans" {
		t.Fatalf("language = %q, want zh-Hans from the app setting", got)
	}
}

// 规划回声只是工具轮的自言自语，不是给用户的回答。
func TestBubaoReportBodySkipsThePlanningEcho(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "assistant", Content: "周报已经写好。"},
		{Role: "assistant", Content: "（规划回声）", planningEcho: true},
	}
	if body := bubaoReportBody(items, mcpTaskView{}, bubaoReasonCompleted); body != "周报已经写好。" {
		t.Fatalf("body = %q, want the real answer", body)
	}
}

// 超过上限的文件不列，但总数要如实说：用户得知道还有几个没列出来。
func TestBubaoReportAttachmentsCountsTheFilesItDidNotList(t *testing.T) {
	var paths []string
	for i := 0; i < bubaoReportMaxAttachments+3; i++ {
		paths = append(paths, "D:/out/file"+string(rune('a'+i))+".txt")
	}
	items := []ProjectConversationHistoryItem{{Role: "assistant", LocalFilePaths: paths}}
	got, total := bubaoReportAttachments(items, false)
	if len(got) != bubaoReportMaxAttachments {
		t.Fatalf("listed = %d, want the cap %d", len(got), bubaoReportMaxAttachments)
	}
	if total != bubaoReportMaxAttachments+3 {
		t.Fatalf("total = %d, want %d", total, bubaoReportMaxAttachments+3)
	}
}

// 截断的时候必须说得清楚：卡片上写着几个，载荷里也得带着总数。
func TestBubaoReportPayloadSaysHowManyFilesWereLeftOut(t *testing.T) {
	attachments := []map[string]any{{"name": "a.txt", "path": "D:/out/a.txt"}}
	payload := bubaoReportPayload(mcpTaskView{}, bubaoReasonCompleted, "周报", "D:/work/tasks/kb", "完整回答", "结论", attachments, 9, nil)
	if payload["attachments_total"] != 9 {
		t.Fatalf("attachments_total = %v, want 9", payload["attachments_total"])
	}
	if payload["attachments_truncated"] != true {
		t.Fatalf("attachments_truncated = %v, want true", payload["attachments_truncated"])
	}
}

// 结论问什么，取决于这一轮怎么结束的：失败不能按成功问。
func TestBubaoReportConclusionBriefFollowsTheEnding(t *testing.T) {
	failed := bubaoReportConclusionBrief(bubaoReasonFailed)
	if failed == bubaoReportConclusionBrief(bubaoReasonCompleted) {
		t.Fatal("a failure must not be briefed like a success")
	}
	if !strings.Contains(failed, "没成") {
		t.Fatalf("failed brief = %q, want it to say it did not work out", failed)
	}
	completed := bubaoReportConclusionBrief(bubaoReasonCompleted)
	if !strings.Contains(completed, "做完了什么") {
		t.Fatalf("completed brief = %q", completed)
	}
	stalled := bubaoReportConclusionBrief(bubaoReasonStalled)
	if strings.Contains(stalled, "做完了什么") {
		t.Fatalf("stalled brief = %q, must not claim the task got done", stalled)
	}
}

func TestBubaoReportSystemPromptFollowsTheEnding(t *testing.T) {
	failed := bubaoReportSystemPrompt("zh-Hans", bubaoReasonFailed)
	completed := bubaoReportSystemPrompt("zh-Hans", bubaoReasonCompleted)
	if failed == completed {
		t.Fatal("the prompt must differ between a failure and a success")
	}
	if !strings.Contains(failed, bubaoReportConclusionBrief(bubaoReasonFailed)) {
		t.Fatalf("failed prompt = %q", failed)
	}
}

// 事实单上那一行标签要跟着结局走：把失败叫「任务的结果」，模型就会写成功故事。
func TestBubaoReportFactSheetNamesTheBody(t *testing.T) {
	failed := bubaoReportFactSheet("周报", "整理周报", "编译失败", bubaoReasonFailed, nil)
	if !strings.Contains(failed, "失败的原因：编译失败") {
		t.Fatalf("fact sheet = %q", failed)
	}
	completed := bubaoReportFactSheet("周报", "整理周报", "周报写好了", bubaoReasonCompleted, nil)
	if !strings.Contains(completed, "任务的结果：周报写好了") {
		t.Fatalf("fact sheet = %q", completed)
	}
}

// 事实表要带上改进循环的细节：模型被要求说「差在哪」，却没拿到差在哪，
// 它就会自己编一个。
func TestBubaoReportFactSheetCarriesTheImprovementDetails(t *testing.T) {
	extra := map[string]any{
		"gap":       "12 条用例只落了 8 条",
		"next_step": "把漏掉的 4 条用例补上再跑一遍",
	}
	sheet := bubaoReportFactSheet("知识库同步脚本", "把 12 条验证用例都写进报告", "同步脚本跑完了", bubaoReasonImproving, extra)
	if !strings.Contains(sheet, "差在哪：12 条用例只落了 8 条") {
		t.Fatalf("fact sheet = %q", sheet)
	}
	if !strings.Contains(sheet, "布宝接下来让任务做什么：把漏掉的 4 条用例补上再跑一遍") {
		t.Fatalf("fact sheet = %q", sheet)
	}
	// 改完了的那一轮说的是「改了什么」，别和「差在哪」混成一句。
	changed := bubaoReportFactSheet("性能任务", "吞吐到 90%", "吞吐 93%", bubaoReasonImproved, map[string]any{"summary": "我把并发调大了"})
	if !strings.Contains(changed, "改了什么：我把并发调大了") {
		t.Fatalf("fact sheet = %q", changed)
	}
}

func TestBubaoReportClipRunesMarksTheCut(t *testing.T) {
	if got := bubaoReportClipRunes("一二三四五", 3); got != "一二三…" {
		t.Fatalf("clip = %q", got)
	}
	if got := bubaoReportClipRunes("一二三", 5); got != "一二三" {
		t.Fatalf("clip = %q", got)
	}
}

func TestBubaoReportAttachmentsOnlyListsCurrentRoundFiles(t *testing.T) {
	items := []ProjectConversationHistoryItem{
		{Role: "user", Content: "查个北京天气，生成pdf"},
		{Role: "assistant", LocalFilePaths: []string{"D:/out/北京天气查询报告.pdf"}},
		{Role: "user", Content: "改用 wttr.in 重新查询并重做报告"},
		{Role: "assistant", LocalFilePaths: []string{"D:/out/北京实时天气与预报报告.pdf"}},
	}
	got, total := bubaoReportAttachments(items, false)
	if total != 1 || len(got) != 1 {
		t.Fatalf("attachments = %#v (total=%d), want only the current round file", got, total)
	}
	if got[0]["name"] != "北京实时天气与预报报告.pdf" {
		t.Fatalf("name = %v, want 北京实时天气与预报报告.pdf", got[0]["name"])
	}
}

func TestBubaoReportNeedsConclusion(t *testing.T) {
	if bubaoReportNeedsConclusion(bubaoReasonImproving, map[string]any{"gap": "缺少实时数据"}) {
		t.Fatalf("improving with gap should skip duplicate conclusion")
	}
	if bubaoReportNeedsConclusion(bubaoReasonImproving, map[string]any{"next_step": "改用 wttr.in"}) {
		t.Fatalf("improving with next_step should skip duplicate conclusion")
	}
	if !bubaoReportNeedsConclusion(bubaoReasonImproving, nil) {
		t.Fatalf("improving without gap/next_step should still generate conclusion")
	}
	if !bubaoReportNeedsConclusion(bubaoReasonImproved, map[string]any{"summary": "改用 wttr.in"}) {
		t.Fatalf("improved should still generate conclusion")
	}
}
