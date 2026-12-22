package v2

import (
	"regexp"
	"strconv"
	"strings"
)

// TaskItem represents a parsed task from the task breakdown document.
type TaskItem struct {
	Index       int      `json:"index"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Files       []string `json:"files,omitempty"`
	DependsOn   []int    `json:"depends_on,omitempty"`
	// Kind is the step role contract: "explore" | "implement" | "verify" | "review".
	Kind string `json:"kind,omitempty"`
}

// taskHeadingPatterns matches various task heading formats:
// - "### T1: title"
// - "## T1: title"
// - "T1: title" (bare)
// - "**T1: title**"
// - "- T1: title"
// - "* T1: title"
var taskHeadingPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^#{1,4}\s+[Tt](\d+)\s*[:：]\s*(.+)`),         // ### T1: title
	regexp.MustCompile(`^\s*[-*]\s+\*{0,2}[Tt](\d+)\s*[:：]\s*(.+)`), // - T1: title or - **T1: title
	regexp.MustCompile(`^\s*\*{0,2}[Tt](\d+)\s*[:：]\s*(.+)`),        // T1: title or **T1: title
}

// ParseTaskList extracts tasks from a Markdown task breakdown document.
// Supports various heading formats (###, **, bare T1:, list items).
func ParseTaskList(text string) []*TaskItem {
	lines := strings.Split(text, "\n")
	var tasks []*TaskItem
	var current *TaskItem
	var bodyLines []string

	flush := func() {
		if current != nil {
			current.Description, current.Files, current.DependsOn, current.Kind = parseTaskBody(bodyLines)
			tasks = append(tasks, current)
		}
	}

	for _, line := range lines {
		if idx, title, ok := matchTaskHeading(line); ok {
			flush()
			current = &TaskItem{
				Index: idx,
				Title: strings.TrimRight(strings.TrimSpace(title), "*"),
			}
			bodyLines = nil
			continue
		}
		if current != nil {
			bodyLines = append(bodyLines, line)
		}
	}
	flush()
	return tasks
}

// matchTaskHeading tries all heading patterns and returns (index, title, matched).
func matchTaskHeading(line string) (int, string, bool) {
	for _, re := range taskHeadingPatterns {
		if matches := re.FindStringSubmatch(line); len(matches) == 3 {
			idx, err := strconv.Atoi(matches[1])
			if err != nil {
				continue
			}
			return idx, matches[2], true
		}
	}
	return 0, "", false
}

func parseTaskBody(lines []string) (description string, files []string, dependsOn []int, kind string) {
	var descParts []string
	inDesc := false
	for _, raw := range lines {
		trimRaw := strings.TrimSpace(raw)
		if trimRaw == "" {
			continue
		}
		isBullet := strings.HasPrefix(trimRaw, "-") || strings.HasPrefix(trimRaw, "*")
		line := strings.TrimSpace(strings.TrimLeft(raw, "-* "))

		if fieldValue := extractFieldValue(line, "步骤类型", "类型", "kind"); fieldValue != "" {
			kind = NormalizeTaskKind(fieldValue)
			inDesc = false
		} else if fieldValue := extractFieldValue(line, "描述", "description"); fieldValue != "" {
			descParts = append(descParts, fieldValue)
			inDesc = true
		} else if fieldValue := extractFieldValue(line, "涉及文件", "文件", "files", "file"); fieldValue != "" {
			files = splitFiles(fieldValue)
			inDesc = false
		} else if fieldValue := extractFieldValue(line, "依赖", "depends", "dependency", "dependencies"); fieldValue != "" {
			dependsOn = parseDependencies(fieldValue)
			inDesc = false
		} else if isBullet {
			inDesc = false
		} else if inDesc {
			descParts = append(descParts, line)
		}
	}
	description = strings.TrimSpace(strings.Join(descParts, "\n"))
	return
}

const (
	TaskKindExplore   = "explore"
	TaskKindImplement = "implement"
	TaskKindVerify    = "verify"
	TaskKindReview    = "review"
)

// NormalizeTaskKind maps the step-role names and their common aliases to the
// four canonical contracts. Unknown input returns "" (caller falls back to
// the legacy heuristic and writes the result back).
func NormalizeTaskKind(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "\x60\"'[]()（）")
	switch s {
	case "explore", "exploration", "explorer", "探索", "探查", "调研", "只读", "只读勘察", "勘察", "readonly", "read-only", "inspect":
		return TaskKindExplore
	case "implement", "implementation", "code", "coding", "edit", "实现", "编码", "开发", "修改", "改动":
		return TaskKindImplement
	case "verify", "verification", "test", "testing", "check", "验证", "测试", "校验", "验收", "构建", "编译":
		return TaskKindVerify
	case "review", "reviewer", "audit", "审查", "评审", "复核":
		return TaskKindReview
	}
	return ""
}

// extractFieldValue reads a "label: value" line only when label sits at the
// start of the line. Matching mid-line turned prose like "修改文件：a.cpp" into
// the Files list and cut multi-line descriptions short.
func extractFieldValue(line string, markers ...string) string {
	s := strings.TrimLeft(line, "*")
	for _, marker := range markers {
		lowerMarker := strings.ToLower(marker)
		if !strings.HasPrefix(strings.ToLower(s), lowerMarker) {
			continue
		}
		rest := strings.TrimLeft(s[len(marker):], "*")
		i := 0
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		var value string
		switch {
		case i < len(rest) && rest[i] == ':':
			value = rest[i+1:]
		case i+len("：") <= len(rest) && rest[i:i+len("：")] == "：":
			value = rest[i+len("："):]
		default:
			continue
		}
		return strings.TrimSpace(strings.TrimRight(value, "*"))
	}
	return ""
}

func splitFiles(s string) []string {
	// Split by comma, remove backticks and whitespace
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '、' || r == ';'
	})
	var files []string
	for _, p := range parts {
		f := strings.TrimSpace(strings.Trim(p, "`"))
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

var depRe = regexp.MustCompile(`[Tt](\d+)`)

func parseDependencies(s string) []int {
	lower := strings.ToLower(s)
	if strings.Contains(lower, "无") || strings.Contains(lower, "none") || strings.Contains(lower, "n/a") {
		return nil
	}
	matches := depRe.FindAllStringSubmatch(s, -1)
	var deps []int
	for _, m := range matches {
		if n, err := strconv.Atoi(m[1]); err == nil {
			deps = append(deps, n)
		}
	}
	return deps
}
