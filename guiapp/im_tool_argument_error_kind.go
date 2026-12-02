package guiapp

import "strings"

type toolArgumentErrorKind int

const (
	toolArgumentErrorUnknown toolArgumentErrorKind = iota
	toolArgumentErrorTruncatedJSON
)

func classifyToolArgumentError(err error, rawArgs string) toolArgumentErrorKind {
	if err == nil {
		return toolArgumentErrorUnknown
	}
	if strings.Contains(err.Error(), "unexpected end of JSON input") {
		if len(rawArgs) > 8000 || toolArgumentTextLikelyContainsLargePayload(rawArgs) {
			return toolArgumentErrorTruncatedJSON
		}
	}
	return toolArgumentErrorUnknown
}

func toolArgumentTextLikelyContainsLargePayload(rawArgs string) bool {
	lower := strings.ToLower(rawArgs)
	for _, key := range []string{`"content"`, `"old_string"`, `"new_string"`, `"replacement"`, `"text"`} {
		if strings.Contains(lower, key) {
			return true
		}
	}
	return false
}

func (k toolArgumentErrorKind) Hint() string {
	return k.hintFor("")
}

// hintFor is the recovery sentence for this failure. A truncated edit is
// incomplete JSON, not a size rejection: the executor applies any complete
// replacement, so the write_file chunking sentence must not be attached.
func (k toolArgumentErrorKind) hintFor(name string) string {
	switch k {
	case toolArgumentErrorTruncatedJSON:
		switch strings.TrimSpace(name) {
		case "edit_file", "edit_lines":
			return "The argument JSON appears truncated."
		default:
			return "The argument JSON appears truncated. Split large write_file content across smaller calls."
		}
	default:
		return ""
	}
}
