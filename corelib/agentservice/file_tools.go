package agentservice

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent/filetool"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	srvReadFileMaxLines = 200
	srvWriteFileMaxSize = 512 * 1024 // 512 KB
)

// executeReadFile handles the read_file tool, scoped to the workspace.
func (c *coreAgentCallbacks) executeReadFile(args map[string]interface{}) string {
	text, _ := c.readFileDetailed(args)
	return text
}

// readFileDetailed is executeReadFile with its verdict left intact.
//
// The legacy tool surface can answer only with a string, so every failure here
// is spelled "Error: ..." and is indistinguishable from a file whose contents
// happen to start that way. A caller that is able to report a failure must be
// able to ask about one instead of parsing for it.
func (c *coreAgentCallbacks) readFileDetailed(args map[string]interface{}) (string, error) {
	// Shared filetool core: the cloud executor's contract is English output
	// plus host_file_read_* audit sentinels. The unified implementation also
	// gives the cloud agent the desktop superset — adaptive large-file
	// summaries, line-numbered reads and binary rejection.
	return filetool.ReadFile(filetool.ReadDeps{
		ResolvePath: c.resolveWorkspacePath,
		Lang:        "en",
		MaxLines:    srvReadFileMaxLines,
	}, args)
}

// executeWriteFile handles the write_file tool, scoped to the workspace.
func (c *coreAgentCallbacks) executeWriteFile(args map[string]interface{}) string {
	p := stringArg(args, "path")
	if p == "" {
		return "Error: missing path parameter"
	}
	content := stringArg(args, "content")
	if _, ok := args["content"]; !ok {
		return "Error: missing content parameter"
	}
	if len(content) > srvWriteFileMaxSize {
		return fmt.Sprintf("Error: content too large (%d bytes), max %d bytes", len(content), srvWriteFileMaxSize)
	}
	mode := stringArg(args, "mode")
	absPath, err := c.resolveWorkspacePath(p)
	if err != nil {
		return "Error: " + err.Error()
	}
	size, err := coretool.WriteTextFile(absPath, content, mode)
	if err != nil {
		return fmt.Sprintf("Error: write failed: %v", err)
	}
	resolvedMode, _ := coretool.NormalizeWriteModeKind(mode)
	if resolvedMode == coretool.WriteModeAppend {
		return fmt.Sprintf("Appended to %s (%d bytes total)", absPath, size)
	}
	return fmt.Sprintf("Written to %s (%d bytes)", absPath, size)
}

// executeEditFile handles the edit_file tool, scoped to the workspace.
func (c *coreAgentCallbacks) executeEditFile(args map[string]interface{}) string {
	p := stringArg(args, "path")
	oldString := stringArg(args, "old_string")
	newString := stringArg(args, "new_string")
	if p == "" || oldString == "" {
		return "Error: missing path or old_string parameter"
	}
	if _, ok := args["new_string"]; !ok {
		return "Error: missing new_string parameter"
	}
	absPath, err := c.resolveWorkspacePath(p)
	if err != nil {
		return "Error: " + err.Error()
	}
	replaceAll := boolArg(args, "replace_all", false)
	res, err := coretool.EditTextFile(absPath, oldString, newString, replaceAll)
	if err != nil {
		return fmt.Sprintf("Error: edit failed: %v", err)
	}
	return fmt.Sprintf("Edited %s (%d replacements, %d bytes)", res.Path, res.Count, res.Size)
}

// executeListDirectory handles the list_directory tool, scoped to the workspace.
func (c *coreAgentCallbacks) executeListDirectory(args map[string]interface{}) string {
	text, _ := c.listDirectoryDetailed(args)
	return text
}

// listDirectoryDetailed is executeListDirectory with its verdict left intact,
// for the same reason readFileDetailed exists: an unreadable directory and an
// empty one are different answers, and prose cannot be trusted to separate
// them.
func (c *coreAgentCallbacks) listDirectoryDetailed(args map[string]interface{}) (string, error) {
	return filetool.ListDirectory(filetool.ReadDeps{
		ResolvePath: c.resolveWorkspacePath,
		Lang:        "en",
	}, args)
}

// resolveWorkspacePath resolves a relative path within the workspace.
// Returns error if the path escapes the workspace boundary.
func (c *coreAgentCallbacks) resolveWorkspacePath(p string) (string, error) {
	if c.onlineHelpEmployee() {
		return c.resolveOnlineHelpMirrorPath(p)
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	base := strings.TrimSpace(c.workspace)
	if base == "" {
		// No workspace restriction — resolve as absolute.
		return filepath.Abs(p)
	}
	// If path is already absolute, validate it's within workspace.
	if filepath.IsAbs(p) {
		if err := ensurePathWithinBase(p, base); err != nil {
			return "", err
		}
		return filepath.Clean(p), nil
	}
	// Relative path — resolve against workspace.
	resolved := filepath.Join(base, p)
	if err := ensurePathWithinBase(resolved, base); err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}
