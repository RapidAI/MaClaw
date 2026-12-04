package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// desktopAgentService is the process service the desktop bot uses to search
// and install skills and MCP packages the same way the main agent does.
// The settings write is separate: it goes through the Hub capability document
// the MBot settings screen reads. Tests leave this nil and stub the funcs.
var desktopAgentService *agentservice.Service

func bindDesktopAgentService(svc *agentservice.Service) {
	desktopAgentService = svc
}

// The four funcs are the account-store half of an install. Tests replace
// them so a settings test never reaches the market.
var (
	desktopSearchSkills        = desktopSearchSkillsLive
	desktopInstallAccountSkill = desktopInstallAccountSkillLive
	desktopSearchMCPMarket     = desktopSearchMCPMarketLive
	desktopResolveMCPEndpoint  = desktopResolveMCPEndpointLive
)

func desktopPrincipal(scope agentruntime.Scope) agentservice.Principal {
	return agentservice.Principal{TenantID: scope.TenantID, UserID: scope.UserID}
}

func desktopSearchSkillsLive(ctx context.Context, scope agentruntime.Scope, query string) ([]agentservice.SkillSearchResult, error) {
	if desktopAgentService == nil {
		return nil, fmt.Errorf("skill search is not available on this server")
	}
	return agentservice.NewSkillToolBridge(desktopAgentService).SearchSkills(ctx, desktopPrincipal(scope), query)
}

func desktopInstallAccountSkillLive(ctx context.Context, scope agentruntime.Scope, args map[string]any) ([]corelib.NLSkillEntry, error) {
	if desktopAgentService == nil {
		return nil, fmt.Errorf("skill install is not available on this server")
	}
	return agentservice.NewSkillToolBridge(desktopAgentService).InstallSkill(ctx, desktopPrincipal(scope), args)
}

func desktopSearchMCPMarketLive(ctx context.Context, scope agentruntime.Scope, query string) ([]agentservice.MCPCapabilitySummary, error) {
	if desktopAgentService == nil {
		return nil, fmt.Errorf("MCP search is not available on this server")
	}
	return desktopAgentService.SearchMCPMarket(ctx, desktopPrincipal(scope), query)
}

func desktopResolveMCPEndpointLive(ctx context.Context, scope agentruntime.Scope, item agentservice.MCPCapabilitySummary) (agentservice.MCPMarketEndpoint, error) {
	if desktopAgentService == nil {
		return agentservice.MCPMarketEndpoint{}, fmt.Errorf("MCP install is not available on this server")
	}
	return desktopAgentService.ResolveMCPMarketEndpoint(ctx, desktopPrincipal(scope), item)
}

func desktopCapabilitySearch(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	query := strings.TrimSpace(desktopArg(args, "query"))
	if query == "" {
		return "", fmt.Errorf("cap_search requires query")
	}
	var b strings.Builder
	b.WriteString("Skills:\n")
	writeSkillSearch(&b, ctx, scope, query)
	b.WriteString("MCP servers:\n")
	writeMCPSearch(&b, ctx, scope, query)
	return b.String(), nil
}

func writeSkillSearch(b *strings.Builder, ctx context.Context, scope agentruntime.Scope, query string) {
	if desktopSearchSkills == nil {
		b.WriteString("Skill search is not available on this server.\n")
		return
	}
	rows, err := desktopSearchSkills(ctx, scope, query)
	if err != nil {
		fmt.Fprintf(b, "Skill search failed: %s\n", err.Error())
		return
	}
	if len(rows) == 0 {
		b.WriteString("No matching skills.\n")
		return
	}
	if len(rows) > 10 {
		rows = rows[:10]
	}
	desktopCapabilityOverlayFor(ctx).rememberSkills(rows)
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = strings.TrimSpace(row.ID)
		}
		src := strings.TrimSpace(row.Source)
		ref := skillSearchInstallRef(row)
		id := strings.TrimSpace(row.ID)
		if id == "" {
			id = ref
		}
		fmt.Fprintf(b, "- skill %s", name)
		if desc := clipRunes(strings.Join(strings.Fields(row.Description), " "), 180); desc != "" {
			fmt.Fprintf(b, ": %s", desc)
		}
		if src != "" {
			fmt.Fprintf(b, " (%s)", src)
		}
		b.WriteByte('\n')
		if strings.EqualFold(src, "github") && ref == "" {
			b.WriteString("  This row has no install locator. Add it with action=cap_install cap_kind=skill and a spec.\n")
			continue
		}
		if id == "" {
			b.WriteString("  This row has no install id. Add it with action=cap_install cap_kind=skill and a spec.\n")
			continue
		}
		fmt.Fprintf(b, "  Install with action=cap_install cap_kind=skill skill_id=%s source=%s", id, src)
		if ref != "" {
			fmt.Fprintf(b, " install_ref=%s", ref)
		}
		b.WriteByte('\n')
	}
}

func writeMCPSearch(b *strings.Builder, ctx context.Context, scope agentruntime.Scope, query string) {
	if desktopSearchMCPMarket == nil {
		b.WriteString("MCP search is not available on this server.\n")
		return
	}
	rows, err := desktopSearchMCPMarket(ctx, scope, query)
	if err != nil {
		fmt.Fprintf(b, "MCP search failed: %s\n", err.Error())
		return
	}
	if len(rows) == 0 {
		b.WriteString("No matching MCP servers.\n")
		return
	}
	if len(rows) > 10 {
		rows = rows[:10]
	}
	desktopCapabilityOverlayFor(ctx).rememberMCP(rows)
	for _, row := range rows {
		name := strings.TrimSpace(row.DisplayName)
		id := strings.TrimSpace(firstNonEmpty(row.CapabilityID, row.ID, row.GlobalKey))
		if name == "" {
			name = id
		}
		fmt.Fprintf(b, "- mcp %s", name)
		if desc := clipRunes(strings.Join(strings.Fields(row.Description), " "), 180); desc != "" {
			fmt.Fprintf(b, ": %s", desc)
		}
		if src := strings.TrimSpace(row.Source); src != "" {
			fmt.Fprintf(b, " (%s)", src)
		}
		b.WriteByte('\n')
		if id == "" || botcapability.IsBuiltinHostID(id) {
			b.WriteString("  This row is not installed from the market.\n")
			continue
		}
		fmt.Fprintf(b, "  Install with action=cap_install cap_kind=mcp mcp_id=%s source=%s\n", id, strings.TrimSpace(row.Source))
	}
}

// desktopCapabilityInstall resolves a searched id into a spec, then uses the
// same Hub write as a pasted spec. spec wins when both are present.
func desktopCapabilityInstall(ctx context.Context, scope agentruntime.Scope, doc botcapability.Document, args map[string]any) (string, error) {
	skillInstalled := false
	if args["spec"] == nil {
		var err error
		args, skillInstalled, err = desktopMaterializeInstall(ctx, scope, args)
		if err != nil {
			return "", err
		}
	} else if strings.TrimSpace(desktopArg(args, "cap_kind")) == "" && strings.TrimSpace(desktopArg(args, "kind")) == "" {
		// A pasted spec wins over a searched id, and the id still says which
		// kind that spec is. A spec with neither id nor kind is rejected below.
		switch {
		case strings.TrimSpace(desktopArg(args, "skill_id")) != "":
			args = desktopArgsWith(args, "cap_kind", "skill")
		case strings.TrimSpace(desktopArg(args, "mcp_id")) != "":
			args = desktopArgsWith(args, "cap_kind", "mcp")
		}
	}
	text, err := desktopCapabilityApplyUpdate(ctx, "cap_install", doc, args)
	if err != nil && skillInstalled {
		return "", fmt.Errorf("the package is installed but could not be saved into MBot settings: %v", err)
	}
	return text, err
}

func desktopMaterializeInstall(ctx context.Context, scope agentruntime.Scope, args map[string]any) (map[string]any, bool, error) {
	skillID := strings.TrimSpace(desktopArg(args, "skill_id"))
	mcpID := strings.TrimSpace(desktopArg(args, "mcp_id"))
	if skillID == "" && mcpID == "" {
		return args, false, nil
	}
	if botcapability.IsBuiltinHostID(skillID) || botcapability.IsBuiltinHostID(mcpID) {
		return nil, false, fmt.Errorf("MCP %s is built in and cannot be changed", botcapability.BuiltinHostID)
	}
	if skillID != "" {
		spec, err := desktopSpecFromSkill(ctx, scope, args, skillID)
		if err != nil {
			return nil, false, err
		}
		return desktopArgsWith(args, "spec", spec, "cap_kind", "skill"), true, nil
	}
	spec, err := desktopSpecFromMCP(ctx, scope, args, mcpID)
	if err != nil {
		return nil, false, err
	}
	return desktopArgsWith(args, "spec", spec, "cap_kind", "mcp"), false, nil
}

func desktopArgsWith(args map[string]any, kv ...any) map[string]any {
	next := make(map[string]any, len(args)+len(kv)/2)
	for k, v := range args {
		next[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		key, _ := kv[i].(string)
		if key != "" {
			next[key] = kv[i+1]
		}
	}
	return next
}

func desktopSpecFromSkill(ctx context.Context, scope agentruntime.Scope, args map[string]any, skillID string) (map[string]any, error) {
	if desktopInstallAccountSkill == nil {
		return nil, fmt.Errorf("skill install is not available on this server")
	}
	entries, err := desktopInstallAccountSkill(ctx, scope, desktopSkillInstallArgs(ctx, args, skillID))
	if err != nil {
		return nil, err
	}
	entry := pickInstalledSkill(entries, skillID)
	body, err := desktopProjectSkillBody(entry)
	if err != nil {
		return nil, fmt.Errorf("the package is installed but could not be saved into MBot settings: %v", err)
	}
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = skillID
	}
	return map[string]any{
		"name":        name,
		"description": entry.Description,
		"body":        body,
	}, nil
}

func pickInstalledSkill(entries []corelib.NLSkillEntry, id string) corelib.NLSkillEntry {
	id = strings.TrimSpace(id)
	for _, entry := range entries {
		if id != "" && (strings.EqualFold(entry.SkillID, id) || strings.EqualFold(entry.Name, id) || strings.EqualFold(entry.HubSkillID, id)) {
			return entry
		}
	}
	if len(entries) > 0 {
		return entries[0]
	}
	return corelib.NLSkillEntry{}
}

// desktopProjectSkillBody is the text cap_skill will read. A knowledge body
// is kept up to the settings limit. A steps-only skill becomes a short
// instruction so the settings row is not empty.
func desktopProjectSkillBody(entry corelib.NLSkillEntry) (string, error) {
	if body := strings.TrimSpace(entry.Content); body != "" {
		return clipRunes(body, 24000), nil
	}
	var b strings.Builder
	if desc := strings.TrimSpace(entry.Description); desc != "" {
		b.WriteString(desc)
		b.WriteByte('\n')
	}
	n := 0
	for _, step := range entry.Steps {
		line := strings.TrimSpace(step.Name)
		if line == "" {
			line = strings.TrimSpace(step.Action)
		}
		if line == "" {
			continue
		}
		if n == 40 {
			break
		}
		n++
		b.WriteString(line)
		b.WriteByte('\n')
	}
	body := clipRunes(b.String(), 8000)
	if body == "" {
		return "", fmt.Errorf("skill %s has no text", strings.TrimSpace(entry.Name))
	}
	return body, nil
}

func desktopSpecFromMCP(ctx context.Context, scope agentruntime.Scope, args map[string]any, mcpID string) (map[string]any, error) {
	if desktopResolveMCPEndpoint == nil {
		return nil, fmt.Errorf("MCP install is not available on this server")
	}
	item := agentservice.MCPCapabilitySummary{
		ID:           mcpID,
		CapabilityID: mcpID,
		Source:       desktopArg(args, "source"),
		DisplayName:  desktopArg(args, "name"),
	}
	if row, ok := desktopCapabilityOverlayFor(ctx).findMCP(mcpID); ok {
		// The search row is the listing. An id-only call was dropping
		// GlobalKey, External, and MetadataJSON, so resolve could not
		// find the package the row had already named.
		if strings.TrimSpace(item.Source) != "" && strings.TrimSpace(row.Source) == "" {
			row.Source = item.Source
		}
		if strings.TrimSpace(item.DisplayName) != "" && strings.TrimSpace(row.DisplayName) == "" {
			row.DisplayName = item.DisplayName
		}
		item = row
	}
	if botcapability.IsBuiltinHostID(item.ID) || botcapability.IsBuiltinHostID(item.CapabilityID) {
		return nil, fmt.Errorf("MCP %s is built in and cannot be changed", botcapability.BuiltinHostID)
	}
	ep, err := desktopResolveMCPEndpoint(ctx, scope, item)
	if err != nil {
		return nil, err
	}
	if botcapability.IsBuiltinHostID(ep.Name) {
		return nil, fmt.Errorf("MCP %s is built in and cannot be changed", botcapability.BuiltinHostID)
	}
	spec := map[string]any{"name": ep.Name, "transport": ep.Transport}
	if ep.Command != "" {
		spec["command"] = ep.Command
	}
	if len(ep.Args) > 0 {
		spec["args"] = ep.Args
	}
	if len(ep.Env) > 0 {
		spec["env"] = ep.Env
	}
	if ep.URL != "" {
		spec["url"] = ep.URL
	}
	if len(ep.Headers) > 0 {
		spec["headers"] = ep.Headers
	}
	if ep.AuthSecret != "" {
		spec["auth_secret"] = ep.AuthSecret
	}
	return spec, nil
}

// desktopSkillInstallArgs is the account-store install call. A searched row
// keeps every locator field (a GitHub result has no market id). A later turn
// that only has the printed line still installs: a raw URL is expanded into
// the repository, branch, path, and definition type before the account
// install, which rejects a download that has no skill-file type.
func desktopSkillInstallArgs(ctx context.Context, args map[string]any, skillID string) map[string]any {
	out := map[string]any{
		"skill_id": skillID,
		"id":       skillID,
	}
	if src := desktopArg(args, "source"); src != "" {
		out["source"] = src
	}
	for _, key := range []string{"install_ref", "repo_url", "raw_url", "repo_full_name", "file_path", "branch", "definition_type"} {
		if value := desktopArg(args, key); value != "" {
			out[key] = value
		}
	}
	if row, ok := desktopCapabilityOverlayFor(ctx).findSkill(skillID); ok {
		if desktopArg(out, "source") == "" && strings.TrimSpace(row.Source) != "" {
			out["source"] = strings.TrimSpace(row.Source)
		}
		fill := func(key, value string) {
			value = strings.TrimSpace(value)
			if value == "" || desktopArg(out, key) != "" {
				return
			}
			out[key] = value
		}
		fill("install_ref", skillSearchInstallRef(row))
		fill("raw_url", row.RawURL)
		fill("repo_url", row.RepoURL)
		fill("repo_full_name", row.RepoFullName)
		fill("file_path", row.FilePath)
		fill("branch", row.Branch)
		fill("definition_type", row.DefinitionType)
		if id := strings.TrimSpace(row.ID); id != "" && desktopArg(out, "skill_id") == "" {
			out["skill_id"] = id
			out["id"] = id
		}
	}
	if desktopArg(out, "install_ref") == "" && skillIDIsInstallRef(skillID) {
		out["install_ref"] = skillID
	}
	desktopApplyInstallRef(out)
	return out
}

// skillSearchInstallRef is the locator a search row prints and a later
// install passes back. A raw URL is preferred when the row has one; the
// install expands that URL into the repository, branch, path, and
// definition type ImportFromCandidate needs. A repository page URL is
// installed as a whole repo. A row that only has repository fields travels
// as the JSON object the main agent's install tool already accepts.
func skillSearchInstallRef(row agentservice.SkillSearchResult) string {
	if raw := strings.TrimSpace(row.RawURL); raw != "" {
		return raw
	}
	if repo := strings.TrimSpace(row.RepoURL); repo != "" {
		return repo
	}
	locator := skillInstallLocator{
		RepoFullName:   strings.TrimSpace(row.RepoFullName),
		FilePath:       strings.TrimSpace(row.FilePath),
		Branch:         strings.TrimSpace(row.Branch),
		DefinitionType: strings.TrimSpace(row.DefinitionType),
	}
	if locator == (skillInstallLocator{}) {
		return ""
	}
	raw, err := json.Marshal(locator)
	if err != nil {
		return ""
	}
	return string(raw)
}

type skillInstallLocator struct {
	RepoFullName   string `json:"repo_full_name,omitempty"`
	RepoURL        string `json:"repo_url,omitempty"`
	RawURL         string `json:"raw_url,omitempty"`
	FilePath       string `json:"file_path,omitempty"`
	Branch         string `json:"branch,omitempty"`
	DefinitionType string `json:"definition_type,omitempty"`
}

func desktopApplyInstallRef(args map[string]any) {
	ref := desktopArg(args, "install_ref")
	if ref == "" {
		desktopEnsureGitHubRawURL(args)
		return
	}
	set := func(key, value string) {
		value = strings.TrimSpace(value)
		if value == "" || desktopArg(args, key) != "" {
			return
		}
		args[key] = value
	}
	if strings.HasPrefix(ref, "{") {
		var cand skill.GitHubSkillCandidate
		if json.Unmarshal([]byte(ref), &cand) == nil {
			set("repo_url", cand.RepoURL)
			set("raw_url", cand.RawURL)
			set("repo_full_name", cand.RepoFullName)
			set("file_path", cand.FilePath)
			set("branch", cand.Branch)
			set("definition_type", cand.DefinitionType)
			// A candidate that only carries raw_url still has to yield a
			// file path, or the download is rejected as an unknown file.
			if raw := desktopArg(args, "raw_url"); raw != "" {
				desktopFillFromRawURL(args, raw, set)
			}
			desktopEnsureGitHubRawURL(args)
			return
		}
	}
	// Parse before the substring check. A blob page contains neither
	// raw.githubusercontent.com nor /raw/, and treating it as a repository
	// page makes ImportFromRepoURL reject the URL.
	if desktopFillFromRawURL(args, ref, set) {
		return
	}
	lower := strings.ToLower(ref)
	if strings.Contains(lower, "raw.githubusercontent.com") || strings.Contains(lower, "/raw/") {
		set("raw_url", ref)
		return
	}
	set("repo_url", ref)
}

// desktopFillFromRawURL copies repository, branch, path, and definition
// type out of a raw or blob file URL. A blob page is rewritten to the raw
// download URL because the page itself is HTML. Existing values win, except
// a blob page must not stay in raw_url.
func desktopFillFromRawURL(args map[string]any, ref string, set func(key, value string)) bool {
	owner, repo, branch, filePath, kind, ok := parseGitHubRawLocator(ref)
	if !ok {
		return false
	}
	download := ref
	if kind == "blob" {
		download = githubRawDownloadURL(owner, repo, branch, filePath)
		if cur := desktopArg(args, "raw_url"); cur == "" || cur == ref {
			args["raw_url"] = download
		}
	} else {
		set("raw_url", download)
	}
	set("repo_full_name", owner+"/"+repo)
	set("branch", branch)
	set("file_path", filePath)
	set("definition_type", githubSkillDefinitionType(filePath))
	return true
}

// desktopEnsureGitHubRawURL builds the download URL when a locator names
// the repository, branch, and file but not the raw URL. ImportFromCandidate
// otherwise guesses a file at the repository root and misses a nested path.
func desktopEnsureGitHubRawURL(args map[string]any) {
	if args == nil || desktopArg(args, "raw_url") != "" {
		return
	}
	owner, repo, ok := splitGitHubOwnerRepo(desktopArg(args, "repo_full_name"))
	if !ok {
		return
	}
	branch := desktopArg(args, "branch")
	filePath := desktopArg(args, "file_path")
	if branch == "" || filePath == "" || !githubLocatorPartsSafe(owner, repo, branch, filePath) {
		return
	}
	args["raw_url"] = githubRawDownloadURL(owner, repo, branch, filePath)
	if desktopArg(args, "definition_type") == "" {
		if kind := githubSkillDefinitionType(filePath); kind != "" {
			args["definition_type"] = kind
		}
	}
}

func splitGitHubOwnerRepo(full string) (owner, repo string, ok bool) {
	full = strings.Trim(strings.TrimSpace(full), "/")
	owner, repo, ok = strings.Cut(full, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

func githubRawDownloadURL(owner, repo, branch, filePath string) string {
	parts := append([]string{owner, repo, branch}, strings.Split(filePath, "/")...)
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "https://raw.githubusercontent.com/" + strings.Join(parts, "/")
}

// parseGitHubRawLocator reads owner, repo, branch, and file path out of a
// raw file URL or a github.com blob/raw page. kind is "file", "raw", or
// "blob". A repository page URL is not a file and returns false.
func parseGitHubRawLocator(rawURL string) (owner, repo, branch, filePath, kind string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return "", "", "", "", "", false
	}
	parts := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	for i, part := range parts {
		if decoded, decErr := url.PathUnescape(part); decErr == nil {
			parts[i] = decoded
		}
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	switch host {
	case "raw.githubusercontent.com":
		if len(parts) < 4 {
			return "", "", "", "", "", false
		}
		owner, repo, branch = parts[0], parts[1], parts[2]
		filePath = strings.Join(parts[3:], "/")
		kind = "file"
	case "github.com":
		// owner/repo/raw/branch/file or owner/repo/blob/branch/file
		if len(parts) < 5 {
			return "", "", "", "", "", false
		}
		kind = strings.ToLower(parts[2])
		if kind != "raw" && kind != "blob" {
			return "", "", "", "", "", false
		}
		owner, repo, branch = parts[0], parts[1], parts[3]
		filePath = strings.Join(parts[4:], "/")
	default:
		return "", "", "", "", "", false
	}
	if !githubLocatorPartsSafe(owner, repo, branch, filePath) {
		return "", "", "", "", "", false
	}
	return owner, repo, branch, filePath, kind, true
}

func githubLocatorPartsSafe(owner, repo, branch, filePath string) bool {
	for _, part := range append([]string{owner, repo, branch}, strings.Split(filePath, "/")...) {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return filePath != ""
}

// githubSkillDefinitionType matches the definition types ImportFromCandidate
// accepts. An unknown file name stays empty so a non-skill URL is not
// labeled as a skill.
func githubSkillDefinitionType(filePath string) string {
	switch strings.ToLower(path.Base(filePath)) {
	case "skill.md":
		return "skill_md"
	case "skill.yaml", "skill.yml":
		return "yaml"
	default:
		return ""
	}
}

func skillRowMatches(row agentservice.SkillSearchResult, id string) bool {
	for _, candidate := range []string{row.ID, row.Name, row.RawURL, row.RepoURL, row.RepoFullName, skillSearchInstallRef(row)} {
		if strings.TrimSpace(candidate) != "" && strings.EqualFold(strings.TrimSpace(candidate), id) {
			return true
		}
	}
	return false
}

func mcpRowMatches(row agentservice.MCPCapabilitySummary, id string) bool {
	for _, candidate := range []string{row.ID, row.CapabilityID, row.GlobalKey, row.DisplayName} {
		if strings.TrimSpace(candidate) != "" && strings.EqualFold(strings.TrimSpace(candidate), id) {
			return true
		}
	}
	return false
}

func skillIDIsInstallRef(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return false
	}
	if strings.HasPrefix(id, "{") {
		return true
	}
	lower := strings.ToLower(id)
	return strings.Contains(lower, "raw.githubusercontent.com") || strings.Contains(lower, "/raw/") || strings.Contains(lower, "github.com")
}
