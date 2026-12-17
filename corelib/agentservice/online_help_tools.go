package agentservice

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent/knowledgetool"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

const (
	// OnlineHelpEmployeeID is the digital employee whose turns may only
	// search that help user's knowledge and read the read-only mirrors.
	OnlineHelpEmployeeID = "maclaw-help"
	// OnlineHelpMirrorDirName is the read-only source clone beside the
	// writable workspace.
	OnlineHelpMirrorDirName = "help-source"
	// OnlineHelpDocsDirName is the read-only documentation clone beside the
	// source mirror. Usage and FAQ questions answer from it; code questions
	// answer from OnlineHelpMirrorDirName.
	OnlineHelpDocsDirName = "help-docs"
)

const onlineHelpCustomerPrompt = "你是 MaClaw 客服 MaClaw Help。只根据本员工知识库、只读文档镜像和只读源码镜像回答使用问题。你有 knowledge_search、read_file、list_directory、ripgrep、Glob 五个工具。先看文档镜像 help-docs/：文件工具的相对路径默认在文档镜像里。文档里没有再看源码镜像，读源码要写 help-source/ 开头。知识库和两个镜像里都没有的功能不要编造。回答里能指向知识条目、文档或源码路径时就指向。镜像不可用时明确说明是源码镜像还是文档镜像还没读到。不改代码，不提 PR，不代用户下单、付款、改账号，不索要密码或密钥。"

const onlineHelpSourceUnreadPrompt = "当前源码镜像还没有发布，你还没读到源码。源码问题只能根据本员工知识库回答。"

const onlineHelpDocsUnreadPrompt = "当前文档镜像还没有发布，你还没读到文档。文档类问题只能根据本员工知识库回答。"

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

// onlineHelpToolBypassesSemanticSurface reports a Help tool name that must
// reach the structured path even when the managed semantic surface holds no
// invocation grant for it.
//
// The Help employee's tool surface is a fixed set of legacy names, but a
// managed turn executes only the names the plan granted. The intent
// classifier labelled one turn "config_manage", so the plan granted
// manage_config alone and every Help tool was rejected with "Error: unknown
// semantic tool knowledge_search" — the customer service employee answered
// with "调用报错" instead of reading its own knowledge base.
//
// The Help profile is already fully enforced on the structured path: the
// whitelist, the read-only mirror jail, and the help-user-pinned knowledge
// read all live there. A grant keeps its authority when one exists; this
// bypass only decides what happens when the plan granted nothing for this
// name, so the employee can still do the one job it exists for.
func (c *coreAgentCallbacks) onlineHelpToolBypassesSemanticSurface(name string) bool {
	if c == nil || !c.onlineHelpEmployee() {
		return false
	}
	// The dispatcher canonicalizes the model name before it reaches this
	// check, but the predicate keeps itself self-contained: the help
	// whitelist spells the glob tool "Glob" while a model may ask for
	// "glob", and a future caller need not canonicalize first.
	canonical, _, _ := agentruntime.CanonicalizeToolCallJSON(name, "")
	if !onlineHelpToolAllowed(canonical) {
		return false
	}
	return !c.managedSurfaceHandles(canonical)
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

// onlineHelpMirrorTool reports a file tool that reads the read-only mirrors.
// These tools are exposed by the help profile itself: they are jailed to the
// mirror directories, so they must not inherit the workspace enablement that
// an ordinary instance needs for read_file/list_directory.
func onlineHelpMirrorTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "read_file", "list_directory", "ripgrep", "Glob":
		return true
	default:
		return false
	}
}

func (c *coreAgentCallbacks) onlineHelpToolDefinitions() []map[string]interface{} {
	specs := c.coreToolSpecs()
	mirrorReady := c.onlineHelpMirrorAvailable()
	tools := make([]map[string]interface{}, 0, 5)
	for _, spec := range specs {
		if !onlineHelpToolAllowed(spec.Name) {
			continue
		}
		enabled := spec.Enabled
		if onlineHelpMirrorTool(spec.Name) {
			// A help instance always has a runtime directory; the mirror tools
			// answer from the read-only clones there, not from the workspace.
			// Gating them on workspaceOK left the employee with only
			// knowledge_search whenever the workspace was unavailable.
			enabled = mirrorReady
		}
		if !enabled {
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
	sections := []string{onlineHelpCustomerPrompt}
	if !c.onlineHelpMirrorPublished(OnlineHelpMirrorDirName) {
		sections = append(sections, onlineHelpSourceUnreadPrompt)
	}
	if !c.onlineHelpMirrorPublished(OnlineHelpDocsDirName) {
		sections = append(sections, onlineHelpDocsUnreadPrompt)
	}
	return strings.Join(sections, "\n")
}

// onlineHelpRuntimeRoot is the instance directory holding the read-only
// mirrors. The workspace sits inside it, but a run whose workspace field is
// empty (an older instance record, a partial runtime request) still has a
// usable mirror there. Reading the mirror must not depend on the writable
// workspace.
func (c *coreAgentCallbacks) onlineHelpRuntimeRoot() (string, error) {
	if c == nil {
		return "", fmt.Errorf("no workspace configured for this instance")
	}
	if dir := strings.TrimSpace(c.instance.RuntimeDir); dir != "" {
		return filepath.Clean(dir), nil
	}
	if dir := strings.TrimSpace(c.workspace); dir != "" {
		return filepath.Dir(dir), nil
	}
	return "", fmt.Errorf("no workspace configured for this instance")
}

// pinOnlineHelpMirrors reads current.json once for this turn. A sync that
// publishes a newer generation while the turn is open does not move the
// files this turn is reading.
func (c *coreAgentCallbacks) pinOnlineHelpMirrors() {
	if c == nil || c.helpPinned {
		return
	}
	c.helpPinned = true
	root := OnlineHelpSharedRoot()
	if root == "" {
		return
	}
	cur, err := ReadOnlineHelpCurrent(root)
	if err != nil {
		return
	}
	sourceID := ""
	docsID := ""
	if dir := onlineHelpGenerationTree(root, cur.SourceGeneration, OnlineHelpMirrorDirName); dir != "" {
		c.helpPinnedSource = dir
		c.helpSourceReady = true
		sourceID = cur.SourceGeneration
	}
	if dir := onlineHelpGenerationTree(root, cur.DocsGeneration, OnlineHelpDocsDirName); dir != "" {
		c.helpPinnedDocs = dir
		c.helpDocsReady = true
		docsID = cur.DocsGeneration
	}
	c.holdOnlineHelpGenerations(sourceID, docsID)
}

// holdOnlineHelpGenerations keeps the pinned snapshots on disk until this
// turn ends. One generation is counted once even when source and docs share it.
func (c *coreAgentCallbacks) holdOnlineHelpGenerations(source, docs string) {
	if c == nil || c.helpHeld {
		return
	}
	c.helpHeld = true
	c.helpHeldSource = strings.TrimSpace(source)
	c.helpHeldDocs = strings.TrimSpace(docs)
	HoldOnlineHelpGeneration(c.helpHeldSource)
	if c.helpHeldDocs != c.helpHeldSource {
		HoldOnlineHelpGeneration(c.helpHeldDocs)
	}
}

// releaseOnlineHelpGenerations runs when the turn that pinned the mirror ends.
func (c *coreAgentCallbacks) releaseOnlineHelpGenerations() {
	if c == nil || !c.helpHeld || c.helpReleased {
		return
	}
	c.helpReleased = true
	ReleaseOnlineHelpGeneration(c.helpHeldSource)
	if c.helpHeldDocs != c.helpHeldSource {
		ReleaseOnlineHelpGeneration(c.helpHeldDocs)
	}
}

func onlineHelpGenerationTree(sharedRoot, generation, dirName string) string {
	base := OnlineHelpGenerationDir(sharedRoot, generation)
	if base == "" {
		return ""
	}
	dir := filepath.Join(base, dirName)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// onlineHelpMirrorRoot is the source generation pinned for this turn.
func (c *coreAgentCallbacks) onlineHelpMirrorRoot() (string, error) {
	c.pinOnlineHelpMirrors()
	if c != nil && c.helpPinnedSource != "" {
		return c.helpPinnedSource, nil
	}
	root := OnlineHelpSharedRoot()
	if root == "" {
		return "", fmt.Errorf("no workspace configured for this instance")
	}
	return filepath.Join(root, "generations", "unpublished", OnlineHelpMirrorDirName), nil
}

// onlineHelpDocsRoot is the documentation generation pinned for this turn.
func (c *coreAgentCallbacks) onlineHelpDocsRoot() (string, error) {
	c.pinOnlineHelpMirrors()
	if c != nil && c.helpPinnedDocs != "" {
		return c.helpPinnedDocs, nil
	}
	root := OnlineHelpSharedRoot()
	if root == "" {
		return "", fmt.Errorf("no workspace configured for this instance")
	}
	return filepath.Join(root, "generations", "unpublished", OnlineHelpDocsDirName), nil
}

// onlineHelpMirrorAvailable reports that the mirror paths can be resolved.
// It deliberately does not require a published clone: an unpublished mirror
// answers with a read error, which is better than hiding the tool and leaving
// the model to claim it has no file access at all.
func (c *coreAgentCallbacks) onlineHelpMirrorAvailable() bool {
	_, err := c.onlineHelpMirrorRoot()
	return err == nil
}

func (c *coreAgentCallbacks) onlineHelpMirrorPublished(dirName string) bool {
	c.pinOnlineHelpMirrors()
	if c == nil {
		return false
	}
	switch strings.TrimSpace(dirName) {
	case OnlineHelpMirrorDirName:
		return c.helpSourceReady
	case OnlineHelpDocsDirName:
		return c.helpDocsReady
	default:
		return false
	}
}

// onlineHelpRelativeRootPrefix peels the leading directory of a relative path
// so a model can name one mirror explicitly (help-source/main.go). A plain
// path is the docs mirror.
func onlineHelpRelativeRootPrefix(p string) (string, string) {
	clean := filepath.ToSlash(filepath.Clean(p))
	if clean == "." || clean == "" {
		return "", ""
	}
	first, rest, found := strings.Cut(clean, "/")
	if !found {
		return first, ""
	}
	return first, filepath.FromSlash(rest)
}

// onlineHelpRootForPath picks the mirror that contains an absolute path.
func onlineHelpRootForPath(target string, roots []string) (string, bool) {
	for _, root := range roots {
		if ensurePathWithinBase(target, root) == nil {
			return root, true
		}
	}
	return "", false
}

func (c *coreAgentCallbacks) resolveOnlineHelpMirrorPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("empty path")
	}
	sourceRoot, err := c.onlineHelpMirrorRoot()
	if err != nil {
		return "", err
	}
	docsRoot, err := c.onlineHelpDocsRoot()
	if err != nil {
		return "", err
	}
	sourceRoot, err = onlineHelpFixedRoot(sourceRoot)
	if err != nil {
		return "", err
	}
	docsRoot, err = onlineHelpFixedRoot(docsRoot)
	if err != nil {
		return "", err
	}
	roots := []string{sourceRoot, docsRoot}
	var base string
	var resolved string
	if filepath.IsAbs(p) {
		resolved = filepath.Clean(p)
		base, _ = onlineHelpRootForPath(resolved, roots)
		if base == "" {
			return "", fmt.Errorf("path is outside the read-only mirrors")
		}
	} else {
		first, rest := onlineHelpRelativeRootPrefix(p)
		switch first {
		case OnlineHelpDocsDirName:
			base = docsRoot
			resolved = filepath.Join(docsRoot, rest)
		case OnlineHelpMirrorDirName:
			base = sourceRoot
			resolved = filepath.Join(sourceRoot, rest)
		default:
			base = docsRoot
			resolved = filepath.Join(docsRoot, p)
		}
	}
	resolved = filepath.Clean(resolved)
	if err := ensurePathWithinBase(resolved, base); err != nil {
		return "", err
	}
	if onlineHelpPathIsGitMetadata(base, resolved) {
		return "", fmt.Errorf("path is outside the read-only mirrors")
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

func onlineHelpPathIsGitMetadata(base, resolved string) bool {
	rel, err := filepath.Rel(base, resolved)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// onlineHelpFixedRoot rejects a mirror path whose real location is outside
// the published generation. A missing mirror is not created.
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
			return "", fmt.Errorf("help mirror escapes its directory")
		}
	}
	return evaluated, nil
}

// onlineHelpKnowledgeSearchOptions binds the caller-pinned identity and the
// declared read-shaping family. Ownership fields (search_scope, project_path)
// are deliberately NOT read from arguments — the help user searches only its
// own rows, and the governed schema does not declare them. The row selection
// (source_ids) is not read either: which of the help user's own rows to show
// is the host's decision, not the model's. The family parsing delegates to the
// shared knowledgetool helpers so the help read and the non-help governed read
// accept the identical argument shapes.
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
		Labels:          knowledgetool.StringSlice(args["labels"]),
		IncludeDisabled: boolArg(args, "include_disabled", false),
		Domain:          stringArg(args, "domain"),
	}, nil
}
