package guiapp

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const codingSubAgentReadFileExplicitMaxLines = 2000

const (
	codingLineDiffMaxBytes = 4 << 20
	codingLineDiffMaxLines = 20000
)

// readCodingTextForDiff snapshots a text file for exact line-count reporting.
// A missing file is an empty baseline, not an error: write_file uses it for
// newly created files. Binary and very large files return ok=false rather than
// paying an unbounded diff cost or inventing line semantics.
func readCodingTextForDiff(path string) (string, bool) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return "", true
	}
	if err != nil || info.IsDir() || info.Size() > codingLineDiffMaxBytes {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) {
		return "", false
	}
	lines := bytes.Count(data, []byte{'\n'}) + 1
	if len(data) == 0 {
		lines = 0
	}
	if lines > codingLineDiffMaxLines {
		return "", false
	}
	return string(data), true
}

func withCodingFileLineDiff(result codingToolExecutionResult, absPath, before string, beforeOK bool) codingToolExecutionResult {
	if result.Outcome != codingToolOutcomeSuccess || !beforeOK {
		return result
	}
	after, afterOK := readCodingTextForDiff(absPath)
	if !afterOK {
		return result
	}
	result.FileLineDeltaAdded, result.FileLineDeltaRemoved = codingagent.CountTextLineChanges(before, after)
	result.HasFileLineDelta = true
	result.FileLineDeltaPath = absPath
	result.FileLineDeltaBaseline = before
	result.HasFileLineDeltaBaseline = true
	return result
}

func executeCodingReadFile(args map[string]interface{}) codingToolExecutionResult {
	p, _ := args["path"].(string)
	if p == "" {
		return codingToolExecutionResult{Text: "missing path parameter", Outcome: codingToolOutcomeFailed}
	}
	absPath, err := resolveFileToolPath(p)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return codingToolExecutionResult{Text: fmt.Sprintf("file does not exist or cannot be accessed: %s", err.Error()), Outcome: codingToolOutcomeFailed}
	}
	if info.IsDir() {
		return codingToolExecutionResult{Text: fmt.Sprintf("%s is a directory; use list_directory", absPath), Outcome: codingToolOutcomeFailed}
	}

	startLine := 1
	explicitStart := false
	if n, ok := codingSubAgentArgumentIntegerValue(args["start_line"]); ok && n >= 1 {
		startLine = int(n)
		explicitStart = true
	}

	maxLines := readFileMaxLines
	explicitLines := false
	if n, ok := codingSubAgentArgumentIntegerValue(args["end_line"]); ok && n >= 1 {
		endLine := int(n)
		if endLine < startLine {
			return codingToolExecutionResult{
				Text:    fmt.Sprintf("end_line=%d cannot be less than start_line=%d", endLine, startLine),
				Outcome: codingToolOutcomeFailed,
			}
		}
		maxLines = endLine - startLine + 1
		if maxLines > codingSubAgentReadFileExplicitMaxLines {
			maxLines = codingSubAgentReadFileExplicitMaxLines
		}
		explicitLines = true
		explicitStart = true
	} else if n, ok := codingSubAgentArgumentIntegerValue(args["lines"]); ok && n > 0 {
		maxLines = int(n)
		if maxLines > codingSubAgentReadFileExplicitMaxLines {
			maxLines = codingSubAgentReadFileExplicitMaxLines
		}
		explicitLines = true
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return codingToolExecutionResult{Text: fmt.Sprintf("read failed: %s", err.Error()), Outcome: codingToolOutcomeFailed}
	}

	lines := coretool.SplitTextLines(string(data))
	totalLines := len(lines)
	if offset, ok := codingSubAgentArgumentIntegerValue(args["offset"]); ok && offset > 0 {
		tailN := int(offset)
		if tailN >= totalLines {
			return codingToolExecutionResult{Text: string(data), ObservedSource: string(data), Outcome: codingToolOutcomeSuccess}
		}
		startIdx := totalLines - tailN
		tailContent := strings.Join(lines[startIdx:], "")
		return codingToolExecutionResult{
			Text:           fmt.Sprintf("... (skipped first %d lines, showing last %d of %d lines)\n%s", startIdx, tailN, totalLines, tailContent),
			ObservedSource: tailContent,
			Outcome:        codingToolOutcomeSuccess,
		}
	}

	if !explicitLines && !explicitStart && totalLines > readFileMaxLines {
		return codingToolExecutionResult{
			Text:           buildAdaptiveReadResult(lines, totalLines, absPath),
			ObservedSource: codingAdaptiveObservedSource(lines, totalLines),
			Outcome:        codingToolOutcomeSuccess,
		}
	}

	startIdx := startLine - 1
	if startIdx >= totalLines {
		return codingToolExecutionResult{Text: fmt.Sprintf("start_line=%d exceeds total lines %d", startLine, totalLines), Outcome: codingToolOutcomeFailed}
	}
	if startIdx < 0 {
		startIdx = 0
	}
	remaining := lines[startIdx:]
	if len(remaining) > maxLines {
		chunk := remaining[:maxLines]
		endLine := startLine + maxLines - 1
		nextStart := endLine + 1
		if explicitStart {
			var numbered strings.Builder
			for i, line := range chunk {
				numbered.WriteString(fmt.Sprintf("%4d | %s", startLine+i, line))
			}
			return codingToolExecutionResult{
				Text:           numbered.String() + fmt.Sprintf("\n... (%d total lines, showing %d-%d. Next start_line=%d)", totalLines, startLine, endLine, nextStart),
				ObservedSource: strings.Join(chunk, ""),
				Outcome:        codingToolOutcomeSuccess,
			}
		}
		return codingToolExecutionResult{
			Text:           strings.Join(chunk, "") + fmt.Sprintf("\n... (%d total lines, showing %d-%d. Next start_line=%d)", totalLines, startLine, endLine, nextStart),
			ObservedSource: strings.Join(chunk, ""),
			Outcome:        codingToolOutcomeSuccess,
		}
	}

	if startIdx > 0 {
		body := strings.Join(remaining, "")
		if explicitStart {
			var numbered strings.Builder
			for i, line := range remaining {
				numbered.WriteString(fmt.Sprintf("%4d | %s", startLine+i, line))
			}
			return codingToolExecutionResult{Text: fmt.Sprintf("(lines %d-%d of %d)\n%s", startLine, totalLines, totalLines, numbered.String()), ObservedSource: body, Outcome: codingToolOutcomeSuccess}
		}
		return codingToolExecutionResult{Text: fmt.Sprintf("(lines %d-%d of %d)\n%s", startLine, totalLines, totalLines, body), ObservedSource: body, Outcome: codingToolOutcomeSuccess}
	}
	return codingToolExecutionResult{Text: string(data), ObservedSource: string(data), Outcome: codingToolOutcomeSuccess}
}

// codingAdaptiveObservedSource is the leading preview BuildAdaptiveReadResult
// shows. The overview header and the truncated outline are not file tokens.
func codingAdaptiveObservedSource(lines []string, totalLines int) string {
	n := 80
	if totalLines > 1000 {
		n = 50
	}
	if n > totalLines {
		n = totalLines
	}
	if n <= 0 {
		return ""
	}
	return strings.Join(lines[:n], "")
}

func executeCodingListDirectory(args map[string]interface{}) codingToolExecutionResult {
	p, _ := args["path"].(string)
	if p == "" {
		return codingToolExecutionResult{Text: "missing path parameter", Outcome: codingToolOutcomeFailed}
	}
	absPath, err := resolveFileToolPath(p)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return codingToolExecutionResult{Text: fmt.Sprintf("path does not exist or cannot be accessed: %s", err.Error()), Outcome: codingToolOutcomeFailed}
	}
	if !info.IsDir() {
		return codingToolExecutionResult{Text: fmt.Sprintf("%s is not a directory", absPath), Outcome: codingToolOutcomeFailed}
	}

	entries, err := os.ReadDir(absPath)
	if err != nil {
		return codingToolExecutionResult{Text: fmt.Sprintf("read directory failed: %s", err.Error()), Outcome: codingToolOutcomeFailed}
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("directory: %s (%d entries)\n", absPath, len(entries)))
	shown := 0
	for _, entry := range entries {
		if shown >= 100 {
			b.WriteString(fmt.Sprintf("... %d more entries not shown\n", len(entries)-shown))
			break
		}
		entryInfo, _ := entry.Info()
		name := filepath.ToSlash(entry.Name())
		if entry.IsDir() {
			b.WriteString(fmt.Sprintf("  [dir] %s/\n", name))
		} else if entryInfo != nil {
			b.WriteString(fmt.Sprintf("  [file] %s (%d bytes)\n", name, entryInfo.Size()))
		} else {
			b.WriteString(fmt.Sprintf("  [file] %s\n", name))
		}
		shown++
	}
	return codingToolExecutionResult{Text: b.String(), Outcome: codingToolOutcomeSuccess}
}

func executeCodingWriteFile(args map[string]interface{}) codingToolExecutionResult {
	p, _ := args["path"].(string)
	content, ok := args["content"].(string)
	if p == "" {
		return codingToolExecutionResult{Text: "missing path parameter", Outcome: codingToolOutcomeFailed}
	}
	if !ok {
		return codingToolExecutionResult{Text: "missing content parameter", Outcome: codingToolOutcomeFailed}
	}
	if len(content) > writeFileMaxSize {
		return codingToolExecutionResult{
			Text:    fmt.Sprintf("content is too large (%d bytes), maximum allowed is %d bytes", len(content), writeFileMaxSize),
			Outcome: codingToolOutcomeFailed,
		}
	}
	absPath, err := resolveFileToolPath(p)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	before, beforeOK := readCodingTextForDiff(absPath)
	size, err := coretool.WriteTextFile(absPath, content, stringVal(args, "mode"))
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	resolvedMode, _ := coretool.NormalizeWriteModeKind(stringVal(args, "mode"))
	var result codingToolExecutionResult
	if resolvedMode == coretool.WriteModeAppend {
		result = codingToolExecutionResult{Text: fmt.Sprintf("appended to %s (current %d bytes)", absPath, size), Outcome: codingToolOutcomeSuccess}
	} else if content == "" {
		result = codingToolExecutionResult{Text: fmt.Sprintf("cleared %s (%d bytes)", absPath, size), Outcome: codingToolOutcomeSuccess}
	} else {
		result = codingToolExecutionResult{Text: fmt.Sprintf("wrote %s (%d bytes)", absPath, size), Outcome: codingToolOutcomeSuccess}
	}
	return withCodingFileLineDiff(result, absPath, before, beforeOK)
}

func executeCodingEditFile(args map[string]interface{}) codingToolExecutionResult {
	p, _ := args["path"].(string)
	oldString, okOld := args["old_string"].(string)
	newString, okNew := args["new_string"].(string)
	if p == "" || !okOld || !okNew {
		return codingToolExecutionResult{Text: "missing path, old_string, or new_string parameter", Outcome: codingToolOutcomeFailed}
	}
	absPath, err := resolveFileToolPath(p)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	replaceAll, _ := args["replace_all"].(bool)
	before, beforeOK := readCodingTextForDiff(absPath)
	res, err := coretool.EditTextFile(absPath, oldString, newString, replaceAll)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	result := codingToolExecutionResult{
		Text:    fmt.Sprintf("edited %s (replaced %d occurrence(s), current %d bytes)", res.Path, res.Count, res.Size),
		Outcome: codingToolOutcomeSuccess,
	}
	return withCodingFileLineDiff(result, absPath, before, beforeOK)
}

func executeCodingEditLines(args map[string]interface{}) codingToolExecutionResult {
	p, _ := args["path"].(string)
	if p == "" {
		return codingToolExecutionResult{Text: "missing path parameter", Outcome: codingToolOutcomeFailed}
	}
	absPath, err := resolveFileToolPath(p)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	opStr, _ := args["operation"].(string)
	if opStr == "" {
		return codingToolExecutionResult{Text: "missing operation parameter (replace/insert/delete)", Outcome: codingToolOutcomeFailed}
	}
	startLine := 0
	if v, ok := codingSubAgentArgumentIntegerValue(args["start_line"]); ok {
		startLine = int(v)
	}
	endLine := startLine
	if v, ok := codingSubAgentArgumentIntegerValue(args["end_line"]); ok {
		endLine = int(v)
	}
	content, _ := args["content"].(string)
	before, beforeOK := readCodingTextForDiff(absPath)
	res, err := coretool.EditFileByLine(absPath, coretool.EditLineOperation(opStr), startLine, endLine, content)
	if err != nil {
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	contextPreview := buildEditLineContext(absPath, startLine, res.TotalLines)
	result := codingToolExecutionResult{
		Text:    fmt.Sprintf("edited %s (%s %d line(s), now %d lines, %d bytes)\n%s", res.Path, opStr, res.LinesChanged, res.TotalLines, res.Size, contextPreview),
		Outcome: codingToolOutcomeSuccess,
	}
	return withCodingFileLineDiff(result, absPath, before, beforeOK)
}
