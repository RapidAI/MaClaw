package session

import (
	"fmt"
	"strings"
)

// TranscriptEntry represents a single message in a conversation.
type TranscriptEntry struct {
	Role       string         `json:"role"`                  // "user", "assistant", "system", "tool"
	Content    string         `json:"content"`
	ToolCalls  []ToolCallMeta `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// ToolCallMeta holds metadata about a tool invocation.
type ToolCallMeta struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}

// entrySeparator is the delimiter between transcript entries.
const (
	entrySeparator        = "---"
	escapedEntrySeparator = entrySeparator + "\x00"
)

// Serialize converts a conversation history into a searchable plain-text format.
// The format preserves role markers, content, and tool call metadata in a
// deterministic, parseable structure.
func Serialize(entries []TranscriptEntry) string {
	if len(entries) == 0 {
		return ""
	}

	total := len(entrySeparator) + 1
	for i := range entries {
		e := &entries[i]
		total += len(entrySeparator) + 1
		if len(e.ToolCalls) > 0 {
			for j := range e.ToolCalls {
				tc := &e.ToolCalls[j]
				total += len("[tool_call: name:]\n") + len(tc.ID) + len(tc.Name) + len(tc.Args) + len(entrySeparator) + 2
			}
			if e.Content != "" {
				total += len(entrySeparator) + 5 + len(e.Role) + len(e.Content)
			}
		} else if e.ToolCallID != "" {
			total += len("[tool_result:]\n") + len(e.ToolCallID) + len(e.Content) + 1
		} else {
			total += len(e.Role) + len(e.Content) + 4
		}
	}

	var sb strings.Builder
	sb.Grow(total)
	for i := range entries {
		entry := &entries[i]
		if i > 0 {
			sb.WriteString(entrySeparator)
			sb.WriteByte('\n')
		}

		switch {
		case len(entry.ToolCalls) > 0:
			// Tool call entries: one block per tool call
			for j := range entry.ToolCalls {
				tc := &entry.ToolCalls[j]
				if j > 0 {
					sb.WriteString(entrySeparator)
					sb.WriteByte('\n')
				}
				sb.WriteString("[tool_call:")
				sb.WriteString(tc.ID)
				sb.WriteString(" name:")
				sb.WriteString(tc.Name)
				sb.WriteString("]\n")
				writeEscapedContent(&sb, tc.Args)
				sb.WriteByte('\n')
			}
			// If there's also content on the entry (e.g., assistant text + tool calls),
			// append it as a separate assistant block.
			if entry.Content != "" {
				sb.WriteString(entrySeparator)
				sb.WriteByte('\n')
				sb.WriteByte('[')
				sb.WriteString(entry.Role)
				sb.WriteString("]\n")
				writeEscapedContent(&sb, entry.Content)
				sb.WriteByte('\n')
			}

		case entry.ToolCallID != "":
			// Tool result entry
			sb.WriteString("[tool_result:")
			sb.WriteString(entry.ToolCallID)
			sb.WriteString("]\n")
			writeEscapedContent(&sb, entry.Content)
			sb.WriteByte('\n')

		default:
			// Regular message (user, assistant, system)
			sb.WriteByte('[')
			sb.WriteString(entry.Role)
			sb.WriteString("]\n")
			writeEscapedContent(&sb, entry.Content)
			sb.WriteByte('\n')
		}
	}
	sb.WriteString(entrySeparator)
	sb.WriteByte('\n')

	return sb.String()
}

// Deserialize reconstructs the conversation structure from serialized text.
func Deserialize(text string) ([]TranscriptEntry, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	var entries []TranscriptEntry
	var current strings.Builder

	flushBlock := func() error {
		block := strings.TrimSpace(current.String())
		current.Reset()
		if block == "" {
			return nil
		}
		entry, err := parseBlock(block)
		if err != nil {
			return fmt.Errorf("deserialize block: %w", err)
		}
		entries = mergeEntry(entries, entry)
		return nil
	}

	// Stream line-by-line without allocating a full []string via strings.Split.
	// Only bare "---" lines (no leading/trailing whitespace) are treated as separators.
	// Content lines that happen to equal "---" inside a block are escaped during
	// serialization as "---\x00" and unescaped here.
	rem := text
	for {
		nl := strings.IndexByte(rem, '\n')
		var line string
		if nl == -1 {
			line = rem
		} else {
			line = rem[:nl]
			rem = rem[nl+1:]
		}
		if line == entrySeparator {
			if current.Len() > 0 {
				if err := flushBlock(); err != nil {
					return nil, err
				}
			}
		} else {
			if current.Len() > 0 {
				current.WriteByte('\n')
			}
			if line == escapedEntrySeparator {
				current.WriteString(entrySeparator)
			} else {
				current.WriteString(line)
			}
		}
		if nl == -1 {
			break
		}
	}
	if current.Len() > 0 {
		if err := flushBlock(); err != nil {
			return nil, err
		}
	}

	return entries, nil
}

// writeEscapedContent writes s to sb while escaping any bare "---" lines as
// "---\x00" without allocating intermediate line slices or joined strings.
func writeEscapedContent(sb *strings.Builder, s string) {
	if !strings.Contains(s, entrySeparator) {
		sb.WriteString(s)
		return
	}
	rem := s
	for {
		nl := strings.IndexByte(rem, '\n')
		var line string
		if nl == -1 {
			line = rem
		} else {
			line = rem[:nl]
		}
		if line == entrySeparator {
			sb.WriteString(escapedEntrySeparator)
		} else {
			sb.WriteString(line)
		}
		if nl == -1 {
			return
		}
		sb.WriteByte('\n')
		rem = rem[nl+1:]
	}
}

// parseBlock parses a single block into a TranscriptEntry.
func parseBlock(block string) (TranscriptEntry, error) {
	// Find the first newline to separate the header from content
	headerEnd := strings.IndexByte(block, '\n')
	var header, content string
	if headerEnd == -1 {
		header = block
		content = ""
	} else {
		header = block[:headerEnd]
		content = block[headerEnd+1:]
	}

	header = strings.TrimSpace(header)

	// Try tool_call format: [tool_call:ID name:NAME]
	if strings.HasPrefix(header, "[tool_call:") && strings.HasSuffix(header, "]") {
		inner := header[1 : len(header)-1] // strip [ and ]
		tc, err := parseToolCallHeader(inner)
		if err != nil {
			return TranscriptEntry{}, err
		}
		tc.Args = content
		return TranscriptEntry{
			Role:      "assistant",
			ToolCalls: []ToolCallMeta{tc},
		}, nil
	}

	// Try tool_result format: [tool_result:ID]
	if strings.HasPrefix(header, "[tool_result:") && strings.HasSuffix(header, "]") {
		id := header[len("[tool_result:") : len(header)-1]
		return TranscriptEntry{
			Role:       "tool",
			Content:    content,
			ToolCallID: id,
		}, nil
	}

	// Regular role marker: [user], [assistant], [system], [tool]
	if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") {
		role := header[1 : len(header)-1]
		return TranscriptEntry{
			Role:    role,
			Content: content,
		}, nil
	}

	return TranscriptEntry{}, fmt.Errorf("unrecognized block header: %q", header)
}

// parseToolCallHeader parses "tool_call:ID name:NAME" from the inner bracket content.
func parseToolCallHeader(inner string) (ToolCallMeta, error) {
	// Format: "tool_call:CALL_ID name:TOOL_NAME"
	if !strings.HasPrefix(inner, "tool_call:") {
		return ToolCallMeta{}, fmt.Errorf("invalid tool_call header: %q", inner)
	}

	rest := inner[len("tool_call:"):]
	// Find " name:" separator
	nameIdx := strings.Index(rest, " name:")
	if nameIdx == -1 {
		return ToolCallMeta{}, fmt.Errorf("missing name field in tool_call header: %q", inner)
	}

	id := rest[:nameIdx]
	name := rest[nameIdx+len(" name:"):]

	return ToolCallMeta{
		ID:   id,
		Name: name,
	}, nil
}

// mergeEntry merges a parsed entry into the entries slice.
// Consecutive tool_call blocks for the same role are merged into a single entry.
func mergeEntry(entries []TranscriptEntry, entry TranscriptEntry) []TranscriptEntry {
	if len(entry.ToolCalls) > 0 && len(entries) > 0 {
		last := &entries[len(entries)-1]
		// Merge consecutive tool_call entries into one assistant entry
		if last.Role == "assistant" && len(last.ToolCalls) > 0 && last.Content == "" && entry.Content == "" {
			last.ToolCalls = append(last.ToolCalls, entry.ToolCalls...)
			return entries
		}
	}
	return append(entries, entry)
}
