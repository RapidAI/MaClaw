package guiapp

import (
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// hostAttachmentMarkers are the markers the host (desktop frontend, file
// picker expansion, PDF/image OCR, document auto-extract) appends after the
// user-authored text. They all share one property: everything from the first
// marker on is host data, never typed by the user.
var hostAttachmentMarkers = [...]string{
	filePathPromptPrefix,
	filePathPromptPrefixHistorical,
	"--- image_ocr: begin ---",
	agent.AutoExtractBeginMarker,
	agent.AutoExtractNotice,
}

// hostAttachmentSectionIndex returns the byte offset where the earliest
// host-appended attachment section begins, or -1 when the text is purely
// user-authored.
func hostAttachmentSectionIndex(text string) int {
	cut := -1
	for _, marker := range hostAttachmentMarkers {
		if marker == "" {
			continue
		}
		if idx := strings.Index(text, marker); idx >= 0 && (cut < 0 || idx < cut) {
			cut = idx
		}
	}
	return cut
}

// splitUserRequestHostSections separates a raw user turn into the text the
// user authored and the host-appended attachment sections. Derived fields
// (titles, previews, logs, planning summaries) must use authored; the full
// host section is only for prompts that need attachment paths.
func splitUserRequestHostSections(text string) (authored, host string) {
	cut := hostAttachmentSectionIndex(text)
	if cut < 0 {
		return strings.TrimSpace(text), ""
	}
	return strings.TrimSpace(text[:cut]), strings.TrimSpace(text[cut:])
}

// truncateUserRequestDisplay returns a bounded display/goal string made only
// from the user-authored instruction. Host attachment sections are omitted
// instead of being cut mid-path; an attachment-only turn gets a stable label
// so callers never receive an empty title.
func truncateUserRequestDisplay(text string, max int) string {
	if max <= 0 {
		return ""
	}
	authored, host := splitUserRequestHostSections(text)
	if authored == "" {
		if host != "" {
			return truncateRunesV2("处理附件", max)
		}
		return ""
	}
	return truncateRunesV2(authored, max)
}

// truncateUserRequestForPrompt shortens a raw user turn for prompts that still
// need the attachment references. Only the user-authored text is shortened;
// the compacted host attachment section is appended whole so a path can never
// be split by the rune budget. Large extracted/OCR bodies are reduced to their
// placeholders first via the corelib helpers.
func truncateUserRequestForPrompt(text string, max int) string {
	if max <= 0 {
		return ""
	}
	authored, host := splitUserRequestHostSections(text)
	if host == "" {
		return truncateRunesV2(strings.TrimSpace(text), max)
	}
	host = strings.TrimSpace(agent.StripImageOCRNotes(agent.StripAutoExtractBodies(host)))
	if host == "" {
		return truncateRunesV2(authored, max)
	}
	if authored == "" {
		return host
	}
	const sep = "\n\n"
	budget := max - utf8.RuneCountInString(host) - len(sep)
	if budget <= 0 {
		return host
	}
	if utf8.RuneCountInString(authored) > budget {
		authored = truncateRunesV2(authored, budget)
	}
	return authored + sep + host
}
