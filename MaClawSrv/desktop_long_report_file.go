package main

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// desktopInlineReportMaxRunes is the threshold above which a long text reply
// is folded into a clean chat summary plus a full Markdown file attachment,
// instead of truncating mid-sentence or flooding the chat bubble.
const (
	desktopInlineReportMaxRunes  = 4000
	desktopSummaryTargetMaxRunes = 1600
	desktopReportFileMetaKey     = "report_file_attached"
)

// desktopFoldLongReportToFile converts an overly long assistant reply into a
// concise summary in the chat bubble plus a .md attachment holding the full,
// untruncated text. Short replies (<= desktopInlineReportMaxRunes) and
// interactive ask_user prompts are left inline untouched.
func desktopFoldLongReportToFile(msg *agentservice.Message) bool {
	if msg == nil {
		return false
	}
	if msg.Metadata != nil {
		if msg.Metadata[desktopReportFileMetaKey] == "1" {
			return false
		}
		if strings.TrimSpace(msg.Metadata["response_source"]) == "ask_user" {
			return false
		}
	}
	full := strings.TrimSpace(msg.Content)
	fullRunes := utf8.RuneCountInString(full)
	if msg.Metadata != nil {
		if stu := strings.TrimSpace(msg.Metadata["send_to_user"]); stu != "" {
			if stuRunes := utf8.RuneCountInString(stu); stuRunes > fullRunes {
				full = stu
				fullRunes = stuRunes
			}
		}
	}
	if fullRunes <= desktopInlineReportMaxRunes {
		return false
	}
	fileName := desktopReportAttachmentName(full)
	raw := []byte(full)
	att := agent.MessageAttachment{
		Type:     "file",
		FileName: fileName,
		MimeType: "text/markdown; charset=utf-8",
		Data:     base64.StdEncoding.EncodeToString(raw),
		Size:     int64(len(raw)),
		// Delivery is intentionally left empty: this is a host-folded display
		// attachment rather than a separate deliver() tool payload.
	}
	msg.Attachments = append(append([]agent.MessageAttachment(nil), msg.Attachments...), att)

	summary := desktopBuildLongReportSummary(full, fileName, fullRunes)
	msg.Content = summary
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["send_to_user"] = summary
	if strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "" {
		msg.Metadata["send_to_user_kind"] = "report"
	}
	msg.Metadata[desktopReportFileMetaKey] = "1"
	return true
}

func desktopIsFenceLine(trimmed string) (char byte, ok bool) {
	if strings.HasPrefix(trimmed, "```") {
		return '`', true
	}
	if strings.HasPrefix(trimmed, "~~~") {
		return '~', true
	}
	return 0, false
}

func desktopMarkdownHeadingText(trimmed string) (string, bool) {
	hashes := 0
	for hashes < len(trimmed) && hashes < 6 && trimmed[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes >= len(trimmed) {
		return "", false
	}
	if trimmed[hashes] != ' ' && trimmed[hashes] != '\t' {
		return "", false
	}
	title := strings.Trim(strings.TrimSpace(trimmed[hashes:]), "*_` ")
	if title == "" {
		return "", false
	}
	return title, true
}

func desktopReportAttachmentName(full string) string {
	var fenceChar byte
	for _, line := range strings.Split(strings.ReplaceAll(full, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if ch, isFence := desktopIsFenceLine(trimmed); isFence {
			if fenceChar == 0 {
				fenceChar = ch
			} else if fenceChar == ch {
				fenceChar = 0
			}
			continue
		}
		if fenceChar != 0 {
			continue
		}
		title, ok := desktopMarkdownHeadingText(trimmed)
		if !ok {
			continue
		}
		if cleaned := desktopSanitizeReportFilename(title); cleaned != "" {
			return cleaned + ".md"
		}
		break
	}
	return "完整报告.md"
}

func desktopSanitizeReportFilename(s string) string {
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= 32 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
			count++
		} else if unicode.IsSpace(r) && b.Len() > 0 {
			b.WriteRune('_')
			count++
		}
	}
	return strings.Trim(b.String(), "_-")
}

// desktopClipSummaryLine clips a single overlong line on a natural sentence
// boundary when possible so the summary is never empty.
func desktopClipSummaryLine(line string, maxRunes int) string {
	r := []rune(line)
	if len(r) <= maxRunes {
		return line
	}
	cut := maxRunes
	minCut := maxRunes / 2
	for i := maxRunes - 1; i >= minCut; i-- {
		switch r[i] {
		case '。', '！', '？', '；', '.', '!', '?', ';':
			cut = i + 1
			i = minCut - 1 // break
		}
	}
	return strings.TrimSpace(string(r[:cut])) + "…"
}

// desktopDropPartialTable removes a trailing Markdown table from kept if it
// has fewer than 3 lines (header + separator + at least 1 data row).
func desktopDropPartialTable(kept []string) []string {
	end := len(kept)
	start := end
	for start > 0 && strings.HasPrefix(strings.TrimSpace(kept[start-1]), "|") {
		start--
	}
	if end-start > 0 && end-start < 3 {
		return kept[:start]
	}
	return kept
}

// desktopBuildLongReportSummary builds a clean, structurally intact summary of
// a long Markdown report without cutting mid-line, mid-table, or mid-code-fence.
func desktopBuildLongReportSummary(full, fileName string, totalRunes int) string {
	lines := strings.Split(strings.ReplaceAll(full, "\r\n", "\n"), "\n")
	var kept []string
	var headings []string
	var fenceChar byte
	usedRunes := 0
	stopped := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if ch, isFence := desktopIsFenceLine(trimmed); isFence {
			if fenceChar == 0 {
				if !stopped && usedRunes > desktopSummaryTargetMaxRunes/2 {
					stopped = true
				}
				fenceChar = ch
			} else if fenceChar == ch {
				fenceChar = 0
				if !stopped && usedRunes > desktopSummaryTargetMaxRunes {
					kept = append(kept, line)
					stopped = true
					continue
				}
			}
		}
		heading, isHeading := "", false
		if fenceChar == 0 {
			heading, isHeading = desktopMarkdownHeadingText(trimmed)
			if isHeading {
				if r := []rune(heading); len(r) > 40 {
					heading = strings.TrimSpace(string(r[:40])) + "…"
				}
				headings = append(headings, heading)
			}
		}
		if stopped {
			continue
		}
		lineRunes := utf8.RuneCountInString(line) + 1
		if len(kept) == 0 && lineRunes > desktopSummaryTargetMaxRunes {
			kept = append(kept, desktopClipSummaryLine(line, desktopSummaryTargetMaxRunes))
			stopped = true
			continue
		}
		// Avoid cutting mid-table or mid-code-fence once we pass the target size.
		if usedRunes+lineRunes > desktopSummaryTargetMaxRunes {
			if fenceChar == 0 {
				if strings.HasPrefix(trimmed, "|") {
					// Keep the table intact only up to the previous complete row;
					// drop header-only fragments (<3 lines).
					kept = desktopDropPartialTable(kept)
				}
				stopped = true
				continue
			}
			// Hard safety bound even inside a long fenced code block.
			if usedRunes > desktopSummaryTargetMaxRunes+400 {
				kept = append(kept, strings.Repeat(string(fenceChar), 3))
				fenceChar = 0
				stopped = true
				continue
			}
		}
		// Never leave a dangling heading as the very last line of the summary.
		if i+1 < len(lines) && isHeading && usedRunes+lineRunes > desktopSummaryTargetMaxRunes-120 {
			stopped = true
			continue
		}
		kept = append(kept, line)
		usedRunes += lineRunes
	}

	// Trim trailing blank lines, horizontal rules, or dangling headings.
	for len(kept) > 0 {
		last := strings.TrimSpace(kept[len(kept)-1])
		_, isH := desktopMarkdownHeadingText(last)
		if last == "" || last == "---" || isH {
			kept = kept[:len(kept)-1]
			continue
		}
		break
	}
	kept = desktopDropPartialTable(kept)

	var out strings.Builder
	body := strings.TrimSpace(strings.Join(kept, "\n"))
	if body != "" {
		out.WriteString(body)
	}
	if len(headings) >= 2 {
		out.WriteString("\n\n**完整文档章节**：")
		if len(headings) > 8 {
			headings = headings[:8]
		}
		out.WriteString(strings.Join(headings, " / "))
	}
	out.WriteString(fmt.Sprintf("\n\n> 完整内容共 %d 字，已附为文件 **%s**，请打开附件查看全部内容。", totalRunes, fileName))
	return strings.TrimSpace(out.String())
}
