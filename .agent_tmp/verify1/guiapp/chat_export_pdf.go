package guiapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/docgen"
)

// Exporting the whole conversation, not one reply.
//
// The chat header's 导出 writes the transcript the reader is looking at. Each
// turn keeps the Markdown it was written in, so headings, lists, tables, code
// fences and diagrams survive as document structure instead of flattened text.
// The layout is the same docgen pipeline the file companion's transcript
// export uses (cover, page chrome, CJK fonts), so a chat PDF looks like the
// rest of the product's generated documents.

// ChatExportTurn is one message of the conversation being exported.
type ChatExportTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatExportContentLimitText mirrors docgen's own bound so the UI can explain
// why a very long transcript was refused.
const chatExportContentLimitText = "对话内容过长，暂时无法一次导出"

// ExportChatPDF renders the conversation to a PDF at the path the operator
// picks. An empty first result means the save dialog was cancelled, which is
// not an error.
func (a *App) ExportChatPDF(title string, turns []ChatExportTurn) (string, error) {
	if a == nil {
		return "", errors.New("应用不可用")
	}
	chatTurns := make([]CompanionChatTurn, 0, len(turns))
	for _, turn := range turns {
		chatTurns = append(chatTurns, CompanionChatTurn{Role: turn.Role, Content: turn.Content})
	}
	body, count := chatExportDocument(chatTurns)
	if count == 0 {
		return "", errors.New("没有可导出的内容")
	}
	name := strings.TrimSpace(title)
	if name == "" {
		name = "对话记录"
	}
	dest, err := fileCompanionSavePDFDialog(a, chatExportFileName(name))
	if err != nil {
		return "", err
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", nil
	}
	if !strings.EqualFold(filepath.Ext(dest), ".pdf") {
		dest += ".pdf"
	}
	if abs, absErr := filepath.Abs(dest); absErr == nil {
		dest = abs
	}
	if info, statErr := os.Stat(dest); statErr == nil && info.IsDir() {
		return "", errors.New("无法保存到该位置")
	}
	brandName := brand.Current().DisplayName
	written, err := docgen.GenerateToFile(docgen.Spec{
		Title:          name,
		Subtitle:       fmt.Sprintf("对话记录 · %d 条消息", count),
		Brand:          brandName,
		Content:        body,
		FooterHint:     "由 " + brandName + " 导出",
		FileNamePrefix: "chat",
		PaperSize:      "A4",
	}, dest)
	if err != nil {
		// The renderer's cap is a document-size bound, not a bug. Say so in
		// the user's own terms and quote the bound it actually applies.
		if strings.Contains(err.Error(), "内容过长") {
			maxContent, _, _ := docgen.Limits()
			return "", fmt.Errorf("%s（单次上限 %d KB）：请精简或分段后再导出", chatExportContentLimitText, maxContent/1024)
		}
		return "", err
	}
	return written, nil
}

// chatExportDocument renders the transcript as one Markdown document and
// reports how many turns it kept, so the subtitle and the body cannot disagree.
// Turns are grouped by round: a user turn opens 第 N 轮 and every assistant
// reply that follows belongs to the same round.
func chatExportDocument(turns []CompanionChatTurn) (string, int) {
	// Only the two speakers belong in a shared document. The panel filters its
	// progress/system rows before calling, but the binding must not trust a
	// caller: a stale webview or another surface can hand it anything.
	turns = chatExportSpeakers(turns)
	kept := fileCompanionExportableTurns(turns)
	if len(kept) == 0 {
		return "", 0
	}
	var body strings.Builder
	round := 0
	for i, turn := range kept {
		if i > 0 {
			body.WriteString("\n\n")
		}
		var label string
		if fileCompanionChatIsQuestion(turn.Role) {
			round++
			label = fmt.Sprintf("我 · 第 %d 轮", round)
		} else {
			if round == 0 {
				round = 1
			}
			label = fmt.Sprintf("AI 助手 · 第 %d 轮", round)
		}
		// No blank line after the turn heading: docgen splits its page blocks
		// on blank lines, so heading and opening body stay one measured block
		// and the heading never sits alone at the bottom of a page. The one
		// exception is a body that opens with a fence or a quote — docgen paints
		// that panel only when the block STARTS with it, so the heading has to
		// stay its own block there.
		nested := fileCompanionNestTurnContent(strings.TrimSpace(turn.Content))
		separator := "\n"
		if chatExportOpensDecoratedBlock(nested) {
			separator = "\n\n"
		}
		body.WriteString(fmt.Sprintf("## %s%s%s\n", label, separator, nested))
	}
	return body.String(), len(kept)
}

// chatExportOpensDecoratedBlock reports a body whose first line is a code
// fence or a blockquote. docgen draws those as tinted panels and detects the
// panel from the block's first line, so the turn heading cannot share the
// block without costing the panel.
func chatExportOpensDecoratedBlock(content string) bool {
	first := content
	if newline := strings.IndexByte(first, '\n'); newline >= 0 {
		first = first[:newline]
	}
	first = strings.TrimSpace(first)
	if strings.HasPrefix(first, ">") {
		return true
	}
	return strings.HasPrefix(first, "```") || strings.HasPrefix(first, "~~~")
}

// chatExportSpeakers drops turns that are not the reader or the assistant.
// Role marks matter for labels, so an unknown role cannot be guessed into one.
func chatExportSpeakers(turns []CompanionChatTurn) []CompanionChatTurn {
	kept := make([]CompanionChatTurn, 0, len(turns))
	for _, turn := range turns {
		switch strings.ToLower(strings.TrimSpace(turn.Role)) {
		case "user", "assistant":
			kept = append(kept, turn)
		}
	}
	return kept
}

// chatExportFileName is the default save-dialog name for the chat transcript:
// the task title, kept inside the same length and character rules the
// companion export uses.
func chatExportFileName(title string) string {
	base := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, strings.TrimSpace(title))
	base = strings.Trim(base, " .")
	if runes := []rune(base); len(runes) > 60 {
		base = strings.TrimRight(string(runes[:60]), " .")
	}
	if ext := filepath.Ext(base); strings.EqualFold(ext, ".pdf") {
		base = strings.TrimSpace(base[:len(base)-len(ext)])
	}
	if base == "" {
		base = "对话记录"
	}
	// Windows resolves CON.pdf, NUL.txt.pdf, ... to the device itself, so the
	// save fails with a confusing dialog error. A leading underscore keeps the
	// name ordinary without hiding what the task was called.
	if chatExportReservedFileName(base) {
		base = "_" + base
	}
	return base + ".pdf"
}

// chatExportReservedFileName reports a name Windows cannot use as a file
// stem, with or without an extension (device names match the part before the
// first dot).
func chatExportReservedFileName(base string) bool {
	stem := base
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 {
		head := strings.ToUpper(stem[:3])
		digit := stem[3]
		if (head == "COM" || head == "LPT") && digit >= '1' && digit <= '9' {
			return true
		}
	}
	return false
}
