package agentservice

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent/knowledgetool"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

const (
	// OnlineHelpEmployeeID is the digital employee whose turns may only
	// search that help user's knowledge and read the source mirror.
	OnlineHelpEmployeeID = "maclaw-help"
	// OnlineHelpMirrorDirName is the read-only clone beside the writable workspace.
	OnlineHelpMirrorDirName = "help-source"
)

const onlineHelpCustomerPrompt = "你是 MaClaw 客服 MaClaw Help。只根据本员工知识库和只读源码镜像回答使用问题。两边都没有的功能不要编造。回答里能指向知识条目或源码路径时就指向。镜像不可用时明确说自己还没读到源码。不改代码，不提 PR，不代用户下单、付款、改账号，不索要密码或密钥。"

const onlineHelpMirrorUnreadPrompt = "当前源码镜像还没有发布，你还没读到源码。这一轮只能根据本员工知识库回答。"

const onlineHelpToolDenied = " is not available to MaClaw Help"

// OnlineHelpToolProfileReady reports that this process enforces the MaClaw
// Help read-only tool profile. Chat stays unavailable until this is true.
func OnlineHelpToolProfileReady() bool {
	return onlineHelpToolAllowed("knowledge_search") &&
		onlineHelpToolAllowed("read_file") &&
		onlineHelpToolAllowed("list_directory") &&
		onlineHelpToolAllowed("ripgrep") &&
		onlineHelpToolAllowed("Glob") &&
		!onlineHelpToolAllowed("bash") &&
		!onlineHelpToolAllowed("write_file") &&
		!onlineHelpToolAllowed("edit_file") &&
		!onlineHelpToolAllowed("edit_lines") &&
		!onlineHelpToolAllowed("FileRead")
}

func (c *coreAgentCallbacks) onlineHelpEmployee() bool {
	if c == nil || c.instance.Metadata == nil {
		return false
	}
	return strings.TrimSpace(c.instance.Metadata["ve_employee_id"]) == OnlineHelpEmployeeID
}

func onlineHelpToolAllowed(name string) bool {
	switch strings.TrimSpace(name) {
	case "knowledge_search", "read_file", "list_directory", "ripgrep", "Glob":
		return true
	default:
		return false
	}
}

func filterOnlineHelpToolDefinitions(tools []map[string]interface{}) []map[string]interface{} {
	kept := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		if onlineHelpToolAllowed(tooldef.Name(tool)) {
			kept = append(kept, tool)
		}
	}
	return kept
}

func (c *coreAgentCallbacks) onlineHelpToolDefinitions() []map[string]interface{} {
	specs := c.coreToolSpecs()
	tools := make([]map[string]interface{}, 0, 5)
	for _, spec := range specs {
		if !onlineHelpToolAllowed(spec.Name) || !spec.Enabled {
			continue
		}
		tools = append(tools, functionToolDefinition(spec.Name, spec.Description, spec.Parameters))
	}
	return filterOnlineHelpToolDefinitions(c.finishToolSurface(tools))
}

func (c *coreAgentCallbacks) onlineHelpPromptSection() string {
	if !c.onlineHelpEmployee() {
		return ""
	}
	if c.onlineHelpMirrorPublished() {
		return onlineHelpCustomerPrompt
	}
	return onlineHelpCustomerPrompt + "\n" + onlineHelpMirrorUnreadPrompt
}

func (c *coreAgentCallbacks) onlineHelpMirrorRoot() (string, error) {
	if c == nil || strings.TrimSpace(c.workspace) == "" {
		return "", fmt.Errorf("no workspace configured for this instance")
	}
	return filepath.Join(filepath.Dir(c.workspace), OnlineHelpMirrorDirName), nil
}

func (c *coreAgentCallbacks) onlineHelpMirrorPublished() bool {
	root, err := c.onlineHelpMirrorRoot()
	if err != nil {
		return false
	}
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular()
}

func (c *coreAgentCallbacks) resolveOnlineHelpMirrorPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	base, err := c.onlineHelpMirrorRoot()
	if err != nil {
		return "", err
	}
	base, err = onlineHelpFixedRoot(base)
	if err != nil {
		return "", err
	}
	resolved := p
	if !filepath.IsAbs(p) {
		resolved = filepath.Join(base, p)
	}
	resolved = filepath.Clean(resolved)
	if err := ensurePathWithinBase(resolved, base); err != nil {
		return "", err
	}
	if _, err := os.Lstat(resolved); err != nil {
		if os.IsNotExist(err) {
			return resolved, nil
		}
		return "", err
	}
	evaluated, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		return "", err
	}
	if err := ensurePathWithinBase(filepath.Clean(evaluated), base); err != nil {
		return "", err
	}
	return filepath.Clean(evaluated), nil
}

// onlineHelpFixedRoot rejects a help-source path whose real location is
// outside the directory beside the workspace. A missing mirror is not created.
func onlineHelpFixedRoot(base string) (string, error) {
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return abs, nil
		}
		return "", err
	}
	evaluated, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	evaluated = filepath.Clean(evaluated)
	if info.Mode()&os.ModeSymlink != 0 {
		if err := ensurePathWithinBase(evaluated, abs); err != nil {
			return "", fmt.Errorf("help source mirror escapes its directory")
		}
	}
	return evaluated, nil
}

// onlineHelpKnowledgeSearchOptions binds the caller-pinned identity and the
// declared read-shaping family. Ownership fields (search_scope, project_path)
// are deliberately NOT read from arguments — the help user searches only its
// own rows, and the governed schema does not declare them. The family parsing
// delegates to the shared knowledgetool helpers so the help read and the
// non-help governed read accept the identical argument shapes.
func (c *coreAgentCallbacks) onlineHelpKnowledgeSearchOptions(args map[string]interface{}) (knowledge.SearchOptions, error) {
	userID := strings.TrimSpace(c.principal.UserID)
	tenantID := strings.TrimSpace(c.principal.TenantID)
	if userID == "" || tenantID == "" {
		return knowledge.SearchOptions{}, fmt.Errorf("help knowledge search requires the help user")
	}
	limit := intArg(args, "limit", 8)
	if limit <= 0 {
		limit = 8
	}
	if limit > 50 {
		limit = 50
	}
	return knowledge.SearchOptions{
		Query:           stringArg(args, "query"),
		OwnerID:         userID,
		TenantID:        tenantID,
		Limit:           limit,
		ContextTerms:    knowledgetool.StringSlice(args["context_terms"]),
		ResultTypes:     knowledgetool.StringSlice(args["result_types"]),
		SourceKinds:     knowledgetool.StringSlice(args["source_kinds"]),
		SourceIDs:       knowledgetool.SourceIDs(args),
		Labels:          knowledgetool.StringSlice(args["labels"]),
		IncludeDisabled: boolArg(args, "include_disabled", false),
		Domain:          stringArg(args, "domain"),
	}, nil
}
