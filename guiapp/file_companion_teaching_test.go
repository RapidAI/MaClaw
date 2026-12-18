package guiapp

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestFileCompanionTeachingOutgoingKeepsVisibleTextAndDropsDraft(t *testing.T) {
	start := 3
	path := filepath.Join(t.TempDir(), "book.pdf")
	prompt, turn, selection, prefer := fileCompanionOutgoing(path, FileCompanionTurnRequest{
		Purpose:        fileCompanionPurposeQuizMidterm,
		Text:           "生成期中测试题\n范围：前半本（约前 50%）；题量：10 题；难度：标准",
		Selection:      "秘密选区",
		SelectionStart: &start,
	})
	if selection != "" || prefer != -1 {
		t.Fatalf("teaching selection = %q prefer = %d", selection, prefer)
	}
	if strings.Contains(turn, "秘密选区") {
		t.Fatal("teaching turn kept the selection")
	}
	if !strings.Contains(prompt, "已生成期中测试题") || !strings.Contains(prompt, "不要使用工具") {
		t.Fatalf("teaching prompt = %q", prompt)
	}
	if !strings.Contains(turn, fileCompanionQuizMidtermMarker) {
		t.Fatal("midterm marker missing")
	}
	if !strings.Contains(turn, "只覆盖前半本") || !strings.Contains(turn, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("midterm instruction missing:\n%s", turn)
	}
	visible := fileCompanionVisibleUserText(turn)
	if visible != "生成期中测试题\n范围：前半本（约前 50%）；题量：10 题；难度：标准" {
		t.Fatalf("visible = %q", visible)
	}
	if got := fileCompanionResultKindFromUserText(turn); got != "quiz-midterm" {
		t.Fatalf("kind = %q", got)
	}
}

func TestFileCompanionSplitQuizMarkdownSeparatesAnswers(t *testing.T) {
	markdown := "# 期中测试题\n\n## 一、选择题\n1. 题干\n\n" + fileCompanionQuizAnswerSeparator + "\n\n## 参考答案与解析\n1. A\n"
	student, full := fileCompanionSplitQuizMarkdown(markdown)
	if strings.Contains(student, "参考答案") || strings.Contains(student, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("student paper leaked answers: %q", student)
	}
	if !strings.Contains(full, "参考答案与解析") || strings.Contains(full, fileCompanionQuizAnswerSeparator) {
		t.Fatalf("full paper = %q", full)
	}
	if !strings.Contains(full, "---") {
		t.Fatalf("full paper lost the visible answer divider: %q", full)
	}
	if !strings.Contains(student, "一、选择题") {
		t.Fatalf("student paper lost questions: %q", student)
	}
	noMarkerStudent, _ := fileCompanionSplitQuizMarkdown("# 章节测试题\n\n1. 题干\n\n## 参考答案与解析\n1. A\n")
	if strings.Contains(noMarkerStudent, "参考答案") {
		t.Fatalf("heading fallback leaked answers: %q", noMarkerStudent)
	}
}

// The cover hero names the document (the old hero said only 「讲义」), and the
// kind drops to the subtitle line, so a reader can tell which tutorial the
// file belongs to without opening it.
func TestFileCompanionTeachingCoverNamesTheDocument(t *testing.T) {
	source := filepath.Join(t.TempDir(), "comp1001j textbook.pdf")
	items, variants := fileCompanionTeachingItems("handout", source, "## 本讲导读\n正文")
	if len(items) != 1 || len(variants) != 1 || variants[0] != "" {
		t.Fatalf("handout items = %+v variants = %v", items, variants)
	}
	if items[0].title != "comp1001j textbook" || items[0].subtitle != "讲义（自学版）" {
		t.Fatalf("handout cover = %q / %q", items[0].title, items[0].subtitle)
	}
	items, variants = fileCompanionTeachingItems("quiz-midterm", source, "1. 题")
	if len(items) != 2 || len(variants) != 2 {
		t.Fatalf("quiz items = %+v variants = %v", items, variants)
	}
	if items[0].title != "comp1001j textbook" || items[0].subtitle != "期中测试题（学生卷）" {
		t.Fatalf("student cover = %q / %q", items[0].title, items[0].subtitle)
	}
	if items[1].subtitle != "期中测试题（完整版）" {
		t.Fatalf("full cover subtitle = %q", items[1].subtitle)
	}
	// The extension never reaches the cover, and the on-disk name keeps the stem.
	if strings.Contains(items[0].title, ".pdf") {
		t.Fatalf("cover title carries the extension: %q", items[0].title)
	}
	if name := fileCompanionTeachingVersionName(source, "handout", "", 0); !strings.Contains(name, "comp1001j textbook-讲义.pdf") {
		t.Fatalf("file name = %q", name)
	}
	// A very long name is cut with an ellipsis instead of stopping mid-word,
	// and a stray dot before the extension does not reach the cover.
	long := ""
	for i := 0; i < 40; i++ {
		long += "章节"
	}
	cover := fileCompanionCoverSourceTitle(long + "教程..pdf")
	if cover != strings.Repeat("章节", 16)+"…" {
		t.Fatalf("long cover title = %q", cover)
	}
	if name := fileCompanionCoverSourceTitle("book..pdf"); name != "book" {
		t.Fatalf("dotted name = %q", name)
	}
	// The paper review cover carries the same hierarchy: hero = document,
	// subtitle = the bare 论文解读 label. The strip compares against the bare
	// name, the way fileCompanionWritePaperPDF passes it.
	const paperSource = "comp1001j textbook"
	if got := fileCompanionStripTeachingLabelHeading("paper", paperSource, "# 论文解读\n\n## 方法原理"); got != "## 方法原理" {
		t.Fatalf("paper label heading = %q", got)
	}
	if got := fileCompanionStripTeachingLabelHeading("paper", paperSource, "# comp1001j textbook 论文解读\n\n## 方法原理"); got != "## 方法原理" {
		t.Fatalf("paper named heading = %q", got)
	}
	if got := fileCompanionStripTeachingLabelHeading("paper", paperSource, "# 注意力机制综述\n\n## 方法原理"); got != "# 注意力机制综述\n\n## 方法原理" {
		t.Fatalf("paper real heading survived check = %q", got)
	}
}

// The cover hero prefers the title inside the document — the same extractor
// the library cards use — and falls back to the file stem when the document
// names itself nowhere or cannot be read.
func TestFileCompanionCoverPrefersTheDocumentTitle(t *testing.T) {
	dir := t.TempDir()
	named := filepath.Join(dir, "textbook.md")
	if err := os.WriteFile(named, []byte("# 计算机系统导论\n\n第一章……\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fileCompanionCoverSourceTitle(named); got != "计算机系统导论" {
		t.Fatalf("cover title = %q", got)
	}
	if got := fileCompanionCoverSourceName(named); got != "计算机系统导论" {
		t.Fatalf("cover source name = %q", got)
	}
	plain := filepath.Join(dir, "讲义底稿.md")
	if err := os.WriteFile(plain, []byte("正文，没有标题行。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fileCompanionCoverSourceTitle(plain); got != "讲义底稿" {
		t.Fatalf("stem fallback = %q", got)
	}
	if got := fileCompanionCoverSourceTitle(filepath.Join(dir, "missing.pdf")); got != "missing" {
		t.Fatalf("missing file fallback = %q", got)
	}
}

// A body heading may echo the document title now printed on the cover, not
// just the file stem — both are redundant and both are stripped. The echo is
// compared uncapped: the model read the document, so it writes the full title
// even when the cover shows a cut one.
func TestFileCompanionTeachingDropsHeadingThatEchoesTheDocumentTitle(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("材料科学与工程基础", 5) // 50 runes, past the cover cap
	source := filepath.Join(dir, "comp1001j textbook.pdf")
	pdf := "%PDF-1.4\n/Title (" + long + ") /Author (A) /Producer (Maclaw)\n%%EOF\n"
	if err := os.WriteFile(source, []byte(pdf), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fileCompanionCoverSourceName(source); got != long {
		t.Fatalf("document title = %q", got)
	}
	if got := fileCompanionCoverSourceTitle(source); got != strings.TrimRight(string([]rune(long)[:32]), " .")+"…" {
		t.Fatalf("capped hero = %q", got)
	}
	if after := fileCompanionStripCoverEchoHeadings("handout", source, "# "+long+"讲义\n\n## 本讲导读\n正文"); after != "## 本讲导读\n正文" {
		t.Fatalf("long title echo survived: %q", after)
	}
	if after := fileCompanionStripCoverEchoHeadings("handout", source, "# comp1001j textbook\n\n## 本讲导读\n正文"); after != "## 本讲导读\n正文" {
		t.Fatalf("stem echo survived: %q", after)
	}
	if after := fileCompanionStripCoverEchoHeadings("handout", source, "# "+long+"\n# 讲义\n\n## 本讲导读\n正文"); after != "## 本讲导读\n正文" {
		t.Fatalf("two echo lines survived: %q", after)
	}
	if after := fileCompanionStripCoverEchoHeadings("handout", source, "# 第3章 位错\n\n## 本讲导读\n正文"); after != "# 第3章 位错\n\n## 本讲导读\n正文" {
		t.Fatalf("real heading dropped: %q", after)
	}
}

// The output FILES carry the document title too — the 产出物 card shows this
// name. A dotted title must survive whole: the stem never passes through the
// path-oriented extension strippers.
func TestFileCompanionCoverFileStemPrefersTheDocumentTitle(t *testing.T) {
	dir := t.TempDir()
	named := filepath.Join(dir, "comp1001j textbook.pdf")
	pdf := "%PDF-1.4\n/Title (Introduction to Programming 1: Learning to Program in C) /Author (A) /Producer (Maclaw)\n%%EOF\n"
	if err := os.WriteFile(named, []byte(pdf), 0o644); err != nil {
		t.Fatal(err)
	}
	stem := fileCompanionCoverFileStem(named)
	if !strings.HasPrefix(stem, "Introduction to Programming 1") {
		t.Fatalf("file stem = %q", stem)
	}
	if strings.Contains(stem, ".pdf") {
		t.Fatalf("file stem kept a pseudo extension: %q", stem)
	}
	// A dotted title keeps its version number, and a title that only holds
	// illegal characters falls back to the file stem.
	dotted := filepath.Join(dir, "算法书.md")
	if err := os.WriteFile(dotted, []byte("# 算法导论 v3.0：课堂讲义?\n\n正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fileCompanionCoverFileStem(dotted); got != "算法导论 v3.0：课堂讲义" {
		t.Fatalf("dotted stem = %q", got)
	}
	if got := fileCompanionCoverFileStem(filepath.Join(dir, "missing.pdf")); got != "missing" {
		t.Fatalf("missing fallback = %q", got)
	}
	// The versioned handout name is built from the title stem.
	if name := fileCompanionTeachingStemVersionName(stem, "handout", "", 0); !strings.HasPrefix(name, "Introduction to Programming 1") || !strings.HasSuffix(name, "-讲义.pdf") {
		t.Fatalf("handout file name = %q", name)
	}
}

// A handout for a titled document lands in a file named by the title, so the
// 产出物 card shows the book, not the download name.
func TestFileCompanionTeachingPDFNamesCarryTheDocumentTitle(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	source := filepath.Join(dir, "comp1001j textbook.pdf")
	pdf := "%PDF-1.4\n/Title (Introduction to Programming 1) /Author (A) /Producer (Maclaw)\n%%EOF\n"
	if err := os.WriteFile(source, []byte(pdf), 0o644); err != nil {
		t.Fatal(err)
	}
	primary, _, err := app.fileCompanionWriteTeachingPDFs(source, "sess-title", "req-title", "handout", "## 本讲导读\n正文")
	if err != nil {
		t.Fatal(err)
	}
	if base := filepath.Base(primary); base != "Introduction to Programming 1-讲义.pdf" {
		t.Fatalf("primary = %q", base)
	}
}

// The old cover was titled 讲义, so docgen's duplicate-heading strip absorbed
// a leading "# 讲义". The cover now titles the document; a heading that only
// repeats it must be dropped by the host instead of surfacing on page 2.
func TestFileCompanionTeachingDropsHeadingThatRepeatsTheCover(t *testing.T) {
	source := "comp1001j textbook"
	cases := []struct {
		name  string
		kind  string
		in    string
		want  string
		strip bool
	}{
		{"讲义", "handout", "# 讲义\n\n## 本讲导读\n正文", "## 本讲导读\n正文", true},
		{"文档名讲义", "handout", "# comp1001j textbook 讲义\n\n## 本讲导读", "## 本讲导读", true},
		{"大小写不同", "handout", "# Comp1001J Textbook 讲义\n\n## 本讲导读", "## 本讲导读", true},
		{"自学版装饰", "handout", "# 讲义（自学版）\n\n## 本讲导读", "## 本讲导读", true},
		{"裸文档名", "handout", "# comp1001j textbook\n\n## 本讲导读", "## 本讲导读", true},
		{"章节标题保留", "handout", "# 第3章 群论\n\n## 本讲导读", "# 第3章 群论\n\n## 本讲导读", false},
		{"二级标题不动", "handout", "## 本讲导读\n正文", "## 本讲导读\n正文", false},
		{"学生卷装饰", "quiz-final", "# 期末测试题（学生卷）\n\n1. 题", "1. 题", true},
		{"真试卷标题保留", "quiz-final", "# 数据结构期末试卷\n\n1. 题", "# 数据结构期末试卷\n\n1. 题", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fileCompanionStripTeachingLabelHeading(tc.kind, source, tc.in)
			if got != tc.want {
				t.Fatalf("strip = %q, want %q", got, tc.want)
			}
			if got == tc.in && tc.strip {
				t.Fatalf("heading survived: %q", got)
			}
		})
	}
	// The BOM a model sometimes prefixes must not hide the heading from the strip.
	if got := fileCompanionStripTeachingLabelHeading("handout", source, "\ufeff# 讲义\n\n## 本讲导读"); got != "## 本讲导读" {
		t.Fatalf("bom markdown = %q", got)
	}
}

func TestFileCompanionTeachingPDFsProduceStudentAndAnswerFiles(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	source := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	markdown := "# 期中测试题\n\n1. 第一题\n\n" + fileCompanionQuizAnswerSeparator + "\n\n## 参考答案与解析\n1. A\n"
	primary, extra, err := app.fileCompanionWriteTeachingPDFs(source, "sess-teaching", "req-teaching", "quiz-midterm", markdown)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(primary, "期中测试题-完整版.pdf") {
		t.Fatalf("primary = %q", primary)
	}
	if len(extra) != 1 || !strings.Contains(extra[0].Path, "期中测试题-学生卷.pdf") {
		t.Fatalf("extra = %+v", extra)
	}
	fullRaw, readErr := os.ReadFile(primary)
	if readErr != nil || !strings.HasPrefix(string(fullRaw), "%PDF") {
		t.Fatalf("not a pdf: %s err=%v", primary, readErr)
	}
	// Teaching PDFs carry bookmarks so the reader's outline panel jumps
	// straight to a section — here, straight to the answer key. A bookmark
	// title is the only UTF-16 /Title string in the file. The student paper
	// may legitimately have no heading to bookmark.
	if !bytes.Contains(fullRaw, []byte("/Title <FEFF")) {
		t.Fatal("full paper carries no bookmarks")
	}
	studentRaw, err := os.ReadFile(extra[0].Path)
	if err != nil || !strings.HasPrefix(string(studentRaw), "%PDF") {
		t.Fatalf("not a pdf: %s err=%v", extra[0].Path, err)
	}
	latest, err := os.ReadFile(filepath.Join(app.GetDataDir(), "file-companion", "results", "sess-teaching", "latest-quiz-midterm.txt"))
	if err != nil || strings.TrimSpace(string(latest)) != primary {
		t.Fatalf("latest = %q err=%v", latest, err)
	}
	firstStudent, err := os.ReadFile(extra[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	second, secondExtra, err := app.fileCompanionWriteTeachingPDFs(source, "sess-teaching", "req-teaching-2", "quiz-midterm", markdown+"\n2. 第二题\n")
	if err != nil {
		t.Fatal(err)
	}
	if second == primary || len(secondExtra) != 1 || secondExtra[0].Path == extra[0].Path {
		t.Fatalf("regeneration reused the first files: %q %+v", second, secondExtra)
	}
	if !strings.Contains(second, "期中测试题-完整版-2.pdf") || !strings.Contains(secondExtra[0].Path, "期中测试题-学生卷-2.pdf") {
		t.Fatalf("versioned names = %q %+v", second, secondExtra)
	}
	kept, err := os.ReadFile(extra[0].Path)
	if err != nil || !bytes.Equal(kept, firstStudent) {
		t.Fatalf("first student paper changed: err=%v", err)
	}
	latest, err = os.ReadFile(filepath.Join(app.GetDataDir(), "file-companion", "results", "sess-teaching", "latest-quiz-midterm.txt"))
	if err != nil || strings.TrimSpace(string(latest)) != second {
		t.Fatalf("latest after second = %q err=%v", latest, err)
	}
}

func TestFileCompanionTeachingHistoryKeepsCardOnSuccessfulTurn(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	sessionID := "sess-teaching-history"
	userID := "file-companion:" + sessionID
	dir := filepath.Join(app.GetDataDir(), "file-companion", "results", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(dir, "notes-期中测试题-完整版.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest-quiz-midterm.txt"), []byte(pdf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest-turn-quiz-midterm.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	turn := fileCompanionTeachingUserTurn(`C:/notes.md`, "quiz-midterm", "生成期中测试题")
	mem := agent.NewConversationMemory()
	defer mem.Stop()
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: "你好"})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "普通回答"})
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: turn})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "已生成期中测试题"})
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: turn})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: ""})
	setFileCompanionTestHandler(app, &IMMessageHandler{app: app, memory: mem})
	got := app.fileCompanionHistory(sessionID)
	if len(got) < 4 {
		t.Fatalf("messages = %#v", got)
	}
	if got[1].ResultPath != "" || got[1].Text != "普通回答" {
		t.Fatalf("ordinary answer = %#v", got[1])
	}
	if got[3].Text != "已生成期中测试题" || got[3].ResultPath != pdf {
		t.Fatalf("successful teaching answer = %#v", got[3])
	}
	if got[len(got)-1].ResultPath != "" {
		t.Fatalf("failed press took the card: %#v", got[len(got)-1])
	}
}

func TestFileCompanionTeachingOrdinalIgnoresOrdinaryAnswers(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	sessionID := "sess-teaching-ordinal"
	userID := "file-companion:" + sessionID
	dir := filepath.Join(app.GetDataDir(), "file-companion", "results", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(dir, "notes-期中测试题-完整版-2.pdf")
	student := filepath.Join(dir, "notes-期中测试题-学生卷-2.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(student, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	turn := fileCompanionTeachingUserTurn(`C:/notes.md`, "quiz-midterm", "生成期中测试题")
	mem := agent.NewConversationMemory()
	defer mem.Stop()
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: "你好"})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "普通回答"})
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: turn})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "已生成期中测试题"})
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: "再解释一下"})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "第二次普通回答"})
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: turn})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "已生成期中测试题"})
	setFileCompanionTestHandler(app, &IMMessageHandler{app: app, memory: mem})

	if got := app.fileCompanionTeachingAnswerOrdinal(sessionID, "quiz-midterm"); got != 2 {
		t.Fatalf("kind ordinal = %d, want 2", got)
	}
	if got := app.fileCompanionTeachingFileOrdinal(sessionID); got != 4 {
		t.Fatalf("file ordinal = %d, want 4", got)
	}
	app.fileCompanionRecordTeachingTurn(sessionID, "quiz-midterm", 2)
	app.fileCompanionRecordGeneratedFile(sessionID, FileCompanionFile{Label: "学生卷", Path: student}, 4)
	if err := os.WriteFile(filepath.Join(dir, "latest-quiz-midterm.txt"), []byte(pdf), 0o644); err != nil {
		t.Fatal(err)
	}

	got := app.fileCompanionHistory(sessionID)
	if len(got) < 8 {
		t.Fatalf("messages = %#v", got)
	}
	if got[1].ResultPath != "" || len(got[1].Files) != 0 {
		t.Fatalf("ordinary answer took the card: %#v", got[1])
	}
	if got[3].ResultPath != "" || len(got[3].Files) != 0 {
		t.Fatalf("first teaching answer took the later card: %#v", got[3])
	}
	if got[7].Text != "已生成期中测试题" || got[7].ResultPath != pdf {
		t.Fatalf("second teaching answer = %#v", got[7])
	}
	if len(got[7].Files) != 1 || got[7].Files[0].Path != student {
		t.Fatalf("student paper = %#v", got[7].Files)
	}
	if got := fileCompanionTeachingAttachIndex(got, "quiz-midterm", 9); got != -1 {
		t.Fatalf("stale pointer attached at %d", got)
	}
}

// A handout that embeds one of the document's own drawings must produce a PDF
// that actually carries the image, not a broken-image placeholder.
func TestFileCompanionHandoutEmbedsFigureInPDF(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	source := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 1x1 PNG.
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	figPath := filepath.Join(dir, "fig1.png")
	if err := os.WriteFile(figPath, png, 0o644); err != nil {
		t.Fatal(err)
	}
	markdown := "# 讲义\n\n## 逐节精讲\n\n![图1](" + filepath.ToSlash(figPath) + ")\n\n图1 展示了整体架构。\n"
	primary, _, err := app.fileCompanionWriteTeachingPDFs(source, "sess-figure", "req-figure", "handout", markdown)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(primary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "%PDF") {
		t.Fatalf("not a pdf: %q", primary)
	}
	if !bytes.Contains(raw, []byte("/Image")) && !bytes.Contains(raw, []byte("/XObject")) {
		t.Fatalf("pdf carries no image object: %q", primary)
	}
}

func TestFileCompanionExportSnippetWritesMarkdownAndRefusesSource(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	source := filepath.Join(dir, "a.md")
	if err := os.WriteFile(source, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(source); err != nil {
		t.Fatal(err)
	}
	prev := fileCompanionSaveSnippetDialog
	fileCompanionSaveSnippetDialog = func(_ *App, _, _, _, _ string) (string, error) {
		return filepath.Join(dir, "snippet"), nil
	}
	t.Cleanup(func() { fileCompanionSaveSnippetDialog = prev })
	dest, err := app.FileCompanionExportSnippet(source, "$$x^2$$", "md")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(dest) != ".md" {
		t.Fatalf("dest = %q", dest)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "$$x^2$$" {
		t.Fatalf("snippet = %q err=%v", raw, err)
	}
	texDest, err := app.FileCompanionExportSnippet(source, "50% & more_x", "tex")
	if err != nil {
		t.Fatal(err)
	}
	texRaw, err := os.ReadFile(texDest)
	if err != nil || string(texRaw) != `50\% \& more\_x` {
		t.Fatalf("tex snippet = %q err=%v", texRaw, err)
	}
	if _, err := app.FileCompanionExportSnippet(source, "   ", "md"); err == nil {
		t.Fatal("empty snippet accepted")
	}
}

func TestFileCompanionExportPaperMarkdownAndTeX(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	source := filepath.Join(dir, "paper.md")
	if err := os.WriteFile(source, []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(source)
	if err != nil {
		t.Fatal(err)
	}
	grant, canonical, err := app.fileCompanionGrant(source)
	if err != nil {
		t.Fatal(err)
	}
	_ = grant
	pdf, err := app.fileCompanionWritePaperPDF(canonical, doc.SessionID, "req-paper", "## 方法原理\n正文 $x^2$")
	if err != nil {
		t.Fatal(err)
	}
	prevSnippet := fileCompanionSaveSnippetDialog
	prevTeX := fileCompanionSaveTeXDialog
	fileCompanionSaveSnippetDialog = func(_ *App, _, _, _, _ string) (string, error) {
		return filepath.Join(dir, "paper-md"), nil
	}
	fileCompanionSaveTeXDialog = func(_ *App, _ string) (string, error) {
		return filepath.Join(dir, "paper-tex"), nil
	}
	t.Cleanup(func() {
		fileCompanionSaveSnippetDialog = prevSnippet
		fileCompanionSaveTeXDialog = prevTeX
	})
	mdPath, err := app.FileCompanionExportPaper(pdf, "markdown")
	if err != nil {
		t.Fatal(err)
	}
	mdRaw, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(mdRaw), "方法原理") {
		t.Fatalf("md export = %q err=%v", mdRaw, err)
	}
	texPath, err := app.FileCompanionExportPaper(pdf, "latex")
	if err != nil {
		t.Fatal(err)
	}
	texRaw, err := os.ReadFile(texPath)
	if err != nil || !strings.Contains(string(texRaw), "\\documentclass{ctexart}") {
		t.Fatalf("tex export missing document head: %v", err)
	}
}
