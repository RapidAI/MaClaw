package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/docgen"
	gopdf "github.com/VantageDataChat/GoPDF2"
)

// newChatExportApp routes the save dialog to a fixed destination, so a test
// asserts the PDF instead of whichever folder a desktop would have offered.
func newChatExportApp(t *testing.T, dest string) *App {
	t.Helper()
	app := &App{}
	previous := fileCompanionSavePDFDialog
	t.Cleanup(func() { fileCompanionSavePDFDialog = previous })
	fileCompanionSavePDFDialog = func(_ *App, _ string) (string, error) { return dest, nil }
	return app
}

func TestExportChatPDFWritesEveryTurn(t *testing.T) {
	if !docgen.New().HasFont() {
		t.Skip("no usable font on this machine for PDF rendering")
	}
	out := filepath.Join(t.TempDir(), "conversation")
	app := newChatExportApp(t, out)
	turns := []ChatExportTurn{
		{Role: "user", Content: "个人怎么造原子弹？"},
		{Role: "assistant", Content: "## 结论\n\n这条路线不现实。\n\n| 项目 | 数量 |\n| --- | --- |\n| 装料 | 少 |\n"},
		{Role: "user", Content: "爆炸区安全吗？"},
		{Role: "assistant", Content: "结论不变。"},
	}
	dest, err := app.ExportChatPDF("个人怎么造原子弹？", turns)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if dest != out+".pdf" {
		t.Fatalf("dest %q", dest)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "%PDF") {
		t.Fatalf("not a PDF (%d bytes)", len(data))
	}
	var got strings.Builder
	for page := 0; page < 8; page++ {
		items, pageErr := gopdf.ExtractTextFromPage(data, page)
		if pageErr != nil || len(items) == 0 {
			break
		}
		for _, item := range items {
			got.WriteString(item.Text)
		}
	}
	text := strings.Join(strings.Fields(got.String()), "")
	// Both sides of the conversation have to be there, in order, together with
	// the format blocks that make the PDF a document rather than a text dump.
	for _, want := range []string{"个人怎么造原子弹", "这条路线不现实", "爆炸区安全吗", "结论不变", "第1轮", "第2轮"} {
		if !strings.Contains(text, want) {
			t.Fatalf("transcript is missing %q: %s", want, text)
		}
	}
}

func TestExportChatPDFCancelAndEmpty(t *testing.T) {
	// Cancelled dialog: no path, no error.
	app := newChatExportApp(t, "")
	dest, err := app.ExportChatPDF("对话", []ChatExportTurn{{Role: "user", Content: "正文"}})
	if err != nil || dest != "" {
		t.Fatalf("cancel = (%q, %v), want (\"\", nil)", dest, err)
	}

	// Nothing to export: roles the renderer skips are not turns.
	app = newChatExportApp(t, filepath.Join(t.TempDir(), "out.pdf"))
	if _, err := app.ExportChatPDF("对话", []ChatExportTurn{{Role: "user", Content: "   "}, {Role: "progress", Content: "正在执行"}}); err == nil || !strings.Contains(err.Error(), "没有可导出的内容") {
		t.Fatalf("empty export error = %v", err)
	}

	// No app at all (a stale webview can still call the binding).
	if _, err := (*App)(nil).ExportChatPDF("对话", []ChatExportTurn{{Role: "user", Content: "正文"}}); err == nil {
		t.Fatal("nil app should fail")
	}
}

func TestExportChatPDFAppendsExtension(t *testing.T) {
	if !docgen.New().HasFont() {
		t.Skip("no usable font on this machine for PDF rendering")
	}
	out := filepath.Join(t.TempDir(), "conversation")
	app := newChatExportApp(t, out)
	dest, err := app.ExportChatPDF("  关于: 权限/边界  ", []ChatExportTurn{{Role: "user", Content: "正文"}})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if dest != out+".pdf" {
		t.Fatalf("dest %q", dest)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestExportChatPDFRefusesOversizedTranscript(t *testing.T) {
	app := newChatExportApp(t, filepath.Join(t.TempDir(), "out.pdf"))
	// 70k Chinese characters are ~210KB of UTF-8, past docgen's 180KB bound.
	// Validation runs before layout, so this does not spend time rendering.
	huge := strings.Repeat("长", 70_000)
	_, err := app.ExportChatPDF("对话", []ChatExportTurn{{Role: "user", Content: huge}})
	if err == nil || !strings.Contains(err.Error(), "单次上限") {
		t.Fatalf("oversized export error = %v", err)
	}
}

// The turn headings are the document's structure: one heading per speaker per
// round, roles the exporter does not trust dropped, and an unclosed fence
// closed before the next turn's heading.
func TestChatExportDocumentRounds(t *testing.T) {
	body, count := chatExportDocument([]CompanionChatTurn{
		{Role: "user", Content: "问题一"},
		{Role: "assistant", Content: "回答一"},
		{Role: "assistant", Content: "补充一"},
		{Role: "progress", Content: "正在执行命令"},
		{Role: "user", Content: "```go\nfmt.Println(1)\n```"},
		{Role: "assistant", Content: "## 小节\n\n正文"},
	})
	if count != 5 {
		t.Fatalf("count = %d, want 5", count)
	}
	for _, want := range []string{
		"## 我 · 第 1 轮",
		"## AI 助手 · 第 1 轮",
		"## 我 · 第 2 轮",
		"## AI 助手 · 第 2 轮",
		"### 小节", // the answer's own H2 nests under the turn heading
		// A prose turn glues its first paragraph to the heading, so a page
		// break can never leave the heading alone at the bottom.
		"## 我 · 第 1 轮\n问题一",
		// A fence-first turn keeps the blank line: docgen paints the code
		// panel only when the block itself starts with the fence.
		"## 我 · 第 2 轮\n\n```go",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("document is missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "第 3 轮") || strings.Contains(body, "正在执行命令") {
		t.Fatalf("document kept a role it should drop:\n%s", body)
	}
}

func TestChatExportFileName(t *testing.T) {
	cases := map[string]string{
		"":                      "对话记录.pdf",
		"  ":                    "对话记录.pdf",
		"a:b/c*d?e":             "abcde.pdf",
		"  正常标题  ":              "正常标题.pdf",
		"已经带后缀.pdf":             "已经带后缀.pdf",
		"已经带大写后缀.PDF":           "已经带大写后缀.pdf",
		"CON":                   "_CON.pdf",
		"con.txt":               "_con.txt.pdf",
		"COM7":                  "_COM7.pdf",
		"COM10":                 "COM10.pdf",
		strings.Repeat("长", 80): strings.Repeat("长", 60) + ".pdf",
	}
	for in, want := range cases {
		if got := chatExportFileName(in); got != want {
			t.Fatalf("chatExportFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
