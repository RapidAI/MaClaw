// Package filetool provides the shared core for local file tool actions.
// The desktop GUI agent and the MaClawSrv cloud executor are thin wrappers:
// each injects its own path-resolution strategy (runtime-owner working
// directory vs bot workspace jail) and output language; the windowing,
// tail, numbered-read and adaptive-read logic lives here exactly once.
package filetool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// ReadDeps injects the per-surface behavior of read_file.
type ReadDeps struct {
	// ResolvePath maps the model-supplied path to a local absolute path.
	ResolvePath func(string) (string, error)
	// Lang selects the output language: "zh" (desktop contract) or "en"
	// (cloud executor contract).
	Lang string
	// MaxLines bounds one read window; zero uses the platform default 200.
	MaxLines int
}

func (d ReadDeps) lang() string {
	if d.Lang == "" {
		return "zh"
	}
	return d.Lang
}

func (d ReadDeps) maxLines() int {
	if d.MaxLines <= 0 {
		return 200
	}
	return d.MaxLines
}

func (d ReadDeps) isZh() bool { return d.lang() == "zh" }

// ReadFile executes one read_file call. The returned error is the cloud
// executor's audit sentinel (host_file_read_*); the string is always the
// model-visible text, in both the success and failure cases.
func ReadFile(deps ReadDeps, args map[string]interface{}) (string, error) {
	p, _ := args["path"].(string)
	if strings.TrimSpace(p) == "" {
		if deps.isZh() {
			return "缺少 path 参数", fmt.Errorf("host_file_read_arguments_rejected")
		}
		return "Error: missing path parameter", fmt.Errorf("host_file_read_arguments_rejected")
	}
	absPath, err := deps.ResolvePath(p)
	if err != nil {
		if deps.isZh() {
			return err.Error(), fmt.Errorf("host_file_read_path_rejected")
		}
		return "Error: " + err.Error(), fmt.Errorf("host_file_read_path_rejected")
	}

	info, err := os.Stat(absPath)
	if err != nil {
		if deps.isZh() {
			return fmt.Sprintf("文件不存在或无法访问: %s", err.Error()), fmt.Errorf("host_file_read_not_found")
		}
		return fmt.Sprintf("Error: file not found or inaccessible: %v", err), fmt.Errorf("host_file_read_not_found")
	}
	if info.IsDir() {
		// Desktop quirk, now unified: line_numbers against a directory yields a
		// numbered listing; without it a directory is an error.
		if ln, _ := args["line_numbers"].(bool); ln {
			entries, rerr := os.ReadDir(absPath)
			if rerr != nil {
				if deps.isZh() {
					return fmt.Sprintf("读取目录失败: %s", rerr.Error()), fmt.Errorf("host_file_read_failed")
				}
				return fmt.Sprintf("Error: read directory failed: %v", rerr), fmt.Errorf("host_file_read_failed")
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				name := e.Name()
				if e.IsDir() {
					name += "/"
				}
				names = append(names, name)
			}
			maxEntries := deps.maxLines()
			startEntry := 1
			if n, ok := numberArg(args, "start_line"); ok && n > 1 {
				startEntry = int(n)
			}
			if n, ok := numberArg(args, "lines"); ok && n > 0 && int(n) < maxEntries {
				maxEntries = int(n)
			}
			return coretool.FormatNumberedReadDir(p, names, startEntry, maxEntries), nil
		}
		if deps.isZh() {
			return fmt.Sprintf("%s 是目录，请使用 list_directory 工具", absPath), fmt.Errorf("host_file_read_path_is_directory")
		}
		return fmt.Sprintf("Error: %s is a directory, use list_directory", absPath), fmt.Errorf("host_file_read_path_is_directory")
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		if deps.isZh() {
			return fmt.Sprintf("读取失败: %s", err.Error()), fmt.Errorf("host_file_read_failed")
		}
		return fmt.Sprintf("Error: read failed: %v", err), fmt.Errorf("host_file_read_failed")
	}

	lines := coretool.SplitTextLines(string(data))
	totalLines := len(lines)

	// offset: read the last N lines (tail -n). Mutually exclusive with
	// lines/start_line; offset wins.
	if offset, ok := numberArg(args, "offset"); ok && offset > 0 {
		tailN := int(offset)
		if tailN >= totalLines {
			return string(data), nil
		}
		startIdx := totalLines - tailN
		tailContent := strings.Join(lines[startIdx:], "")
		if deps.isZh() {
			return fmt.Sprintf("... (跳过前 %d 行，显示最后 %d 行，共 %d 行)\n%s", startIdx, tailN, totalLines, tailContent), nil
		}
		return fmt.Sprintf("... (skipped first %d lines, showing last %d of %d total)\n%s", startIdx, tailN, totalLines, tailContent), nil
	}

	maxLines := deps.maxLines()
	explicitLines := false
	if n, ok := numberArg(args, "lines"); ok && n > 0 {
		maxLines = int(n)
		explicitLines = true
	}
	startLine := 1
	explicitStart := false
	if n, ok := numberArg(args, "start_line"); ok && n > 1 {
		startLine = int(n)
		explicitStart = true
	}
	lineNumbers, _ := args["line_numbers"].(bool)

	if lineNumbers {
		if bytes.IndexByte(data, 0) >= 0 {
			if deps.isZh() {
				return fmt.Sprintf("无法以文本读取二进制文件 %s", p), fmt.Errorf("host_file_read_failed")
			}
			return fmt.Sprintf("Error: %s is a binary file, cannot read as text", p), fmt.Errorf("host_file_read_failed")
		}
		startIdx := startLine - 1
		if startIdx < 0 {
			startIdx = 0
		}
		return coretool.FormatNumberedReadPage(p, lines, startIdx, maxLines), nil
	}

	// Adaptive strategy: no explicit window and the file is large — return a
	// structural summary plus preview so the model can then do precise reads.
	if !explicitLines && !explicitStart && totalLines > deps.maxLines() {
		return agent.BuildAdaptiveReadResult(lines, totalLines, absPath), nil
	}

	startIdx := startLine - 1
	if startIdx >= totalLines {
		if deps.isZh() {
			return fmt.Sprintf("start_line=%d 超出文件总行数 %d", startLine, totalLines), fmt.Errorf("host_file_read_range_rejected")
		}
		return fmt.Sprintf("Error: start_line=%d exceeds total lines %d", startLine, totalLines), fmt.Errorf("host_file_read_range_rejected")
	}
	if startIdx < 0 {
		startIdx = 0
	}
	remaining := lines[startIdx:]

	if len(remaining) > maxLines {
		chunk := remaining[:maxLines]
		endLine := startLine + maxLines - 1
		nextStart := endLine + 1
		// Precise reads with an explicit start_line carry line numbers so the
		// model can edit_lines against them.
		if explicitStart {
			var numbered strings.Builder
			coretool.AppendNumberedTextLines(&numbered, chunk, startLine, false)
			if deps.isZh() {
				return numbered.String() + fmt.Sprintf(
					"\n... (共 %d 行，显示第 %d-%d 行。下一段: start_line=%d)",
					totalLines, startLine, endLine, nextStart), nil
			}
			return numbered.String() + fmt.Sprintf(
				"\n... (total %d lines, showing %d-%d. Next: start_line=%d)",
				totalLines, startLine, endLine, nextStart), nil
		}
		if deps.isZh() {
			return strings.Join(chunk, "") + fmt.Sprintf(
				"\n... (共 %d 行，显示第 %d-%d 行。下一段: start_line=%d)",
				totalLines, startLine, endLine, nextStart), nil
		}
		return strings.Join(chunk, "") + fmt.Sprintf(
			"\n... (total %d lines, showing %d-%d. Next: start_line=%d)",
			totalLines, startLine, endLine, nextStart), nil
	}

	if startIdx > 0 {
		if explicitStart {
			var numbered strings.Builder
			coretool.AppendNumberedTextLines(&numbered, remaining, startLine, false)
			if deps.isZh() {
				return fmt.Sprintf("(第 %d-%d 行，共 %d 行)\n%s", startLine, totalLines, totalLines, numbered.String()), nil
			}
			return fmt.Sprintf("(lines %d-%d of %d)\n%s", startLine, totalLines, totalLines, numbered.String()), nil
		}
		if deps.isZh() {
			return fmt.Sprintf("(第 %d-%d 行，共 %d 行)\n%s", startLine, totalLines, totalLines, strings.Join(remaining, "")), nil
		}
		return fmt.Sprintf("(lines %d-%d of %d)\n%s", startLine, totalLines, totalLines, strings.Join(remaining, "")), nil
	}
	return string(data), nil
}

// numberArg reads numeric args in the shapes models actually emit: float64
// from JSON, ints in tests, json.Number, and numeric strings — the cloud
// executor's historical intArg accepted those, so dropping them would be a
// regression for models that emit numbers as strings.
func numberArg(args map[string]interface{}, key string) (float64, bool) {
	switch v := args[key].(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f, true
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

// ListDirectory executes one list_directory call with the same dual-language
// contract as ReadFile.
func ListDirectory(deps ReadDeps, args map[string]interface{}) (string, error) {
	p, _ := args["path"].(string)
	if strings.TrimSpace(p) == "" {
		p = "."
	}
	absPath, err := deps.ResolvePath(p)
	if err != nil {
		if deps.isZh() {
			return err.Error(), fmt.Errorf("host_file_read_path_rejected")
		}
		return "Error: " + err.Error(), fmt.Errorf("host_file_read_path_rejected")
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if deps.isZh() {
			return fmt.Sprintf("路径不存在或无法访问: %s", err.Error()), fmt.Errorf("host_file_read_not_found")
		}
		return fmt.Sprintf("Error: path not found: %v", err), fmt.Errorf("host_file_read_not_found")
	}
	if !info.IsDir() {
		if deps.isZh() {
			return fmt.Sprintf("%s 不是目录", absPath), fmt.Errorf("host_file_read_path_is_not_directory")
		}
		return fmt.Sprintf("Error: %s is not a directory", absPath), fmt.Errorf("host_file_read_path_is_not_directory")
	}
	entries, err := os.ReadDir(absPath)
	if err != nil {
		if deps.isZh() {
			return fmt.Sprintf("读取目录失败: %s", err.Error()), fmt.Errorf("host_file_read_failed")
		}
		return fmt.Sprintf("Error: read directory failed: %v", err), fmt.Errorf("host_file_read_failed")
	}
	var b strings.Builder
	if deps.isZh() {
		b.WriteString(fmt.Sprintf("目录: %s（共 %d 项）\n", absPath, len(entries)))
	} else {
		b.WriteString(fmt.Sprintf("Directory: %s (%d items)\n", absPath, len(entries)))
	}
	shown := 0
	for _, entry := range entries {
		if shown >= 100 {
			if deps.isZh() {
				b.WriteString(fmt.Sprintf("... 还有 %d 项未显示\n", len(entries)-shown))
			} else {
				b.WriteString(fmt.Sprintf("... %d more items not shown\n", len(entries)-shown))
			}
			break
		}
		info, _ := entry.Info()
		if entry.IsDir() {
			b.WriteString(fmt.Sprintf("  %s/\n", entry.Name()))
		} else if info != nil {
			b.WriteString(fmt.Sprintf("  %s (%d bytes)\n", entry.Name(), info.Size()))
		} else {
			b.WriteString(fmt.Sprintf("  %s\n", entry.Name()))
		}
		shown++
	}
	return b.String(), nil
}
