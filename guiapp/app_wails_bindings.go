package guiapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/i18n"
	"github.com/RapidAI/CodeClaw/corelib/lansenger"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
	"github.com/RapidAI/CodeClaw/corelib/security"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/session"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// HubSkillUpdateInfo describes an available update for a locally installed Hub Skill.
type HubSkillUpdateInfo struct {
	SkillName      string `json:"skill_name"`
	HubSkillID     string `json:"hub_skill_id"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	HubURL         string `json:"hub_url"`
}

func isVisibleAIAssistantProgressText(text string) bool {
	// Progress callbacks contain pre-sanitized, user-facing activity summaries.
	// Render every non-empty milestone; the frontend decides whether it belongs
	// in the structured Coding Agent feed or the answer's thinking panel.
	return strings.TrimSpace(text) != ""
}

// BackupSkills exports all NL Skills to a zip file (Wails binding).
func (a *App) BackupSkills(outputPath string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "backup", "output_path": outputPath}); err != nil {
		return err
	}
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	return a.skillExecutor.BackupSkills(outputPath)
}

// ExportLearnedSkillsZip exports selected learned/crafted skills to a zip file.
// It opens a save dialog for the user to choose the output path.
func (a *App) ExportLearnedSkillsZip(names []string) error {
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	dest, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "Export Learned Skills",
		DefaultFilename: "learned-skills.zip",
		Filters: []runtime.FileFilter{
			{DisplayName: "Zip Files", Pattern: "*.zip"},
		},
	})
	if err != nil || dest == "" {
		return nil // user cancelled
	}
	return a.skillExecutor.ExportLearnedSkillsZip(names, dest)
}

// ImportLearnedSkillsZip opens a file dialog to select a zip, imports
// learned/crafted skills from it, and returns a RestoreReport with
// duplicate-skip information.
func (a *App) ImportLearnedSkillsZip() (*RestoreReport, error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "import", "source": "zip", "learned": true}); err != nil {
		return nil, err
	}
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return nil, fmt.Errorf("skill executor not initialized")
	}
	selection := a.SelectSkillFile()
	if selection == "" {
		return nil, nil // user cancelled
	}
	return a.skillExecutor.RestoreSkills(selection)
}

// RestoreSkills imports NL Skills from a zip file (Wails binding).
func (a *App) RestoreSkills(zipPath string) (*RestoreReport, error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "restore", "source": "zip", "path": zipPath}); err != nil {
		return nil, err
	}
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return nil, fmt.Errorf("skill executor not initialized")
	}
	return a.skillExecutor.RestoreSkills(zipPath)
}

// QueryAuditLog queries the audit log with the given filter (Wails binding).
func (a *App) QueryAuditLog(filter security.AuditFilter) ([]security.AuditEntry, error) {
	a.ensureAuditLog()
	if a.auditLog == nil {
		return nil, fmt.Errorf("audit log not initialized")
	}
	return a.auditLog.Query(filter)
}

// SecurityEventItem is a frontend-friendly representation of a denied audit entry.
type SecurityEventItem struct {
	Time      string `json:"time"`
	ToolName  string `json:"tool_name"`
	Target    string `json:"target"`
	RemoteIP  string `json:"remote_ip"`
	RiskLevel string `json:"risk_level"`
	Reason    string `json:"reason"`
}

// QuerySecurityEvents returns denied/rejected security events from the last N days (Wails binding).
func (a *App) QuerySecurityEvents(days int) ([]SecurityEventItem, error) {
	a.ensureAuditLog()
	if a.auditLog == nil {
		return nil, fmt.Errorf("audit log not initialized")
	}
	if days <= 0 {
		days = 7
	}
	start := time.Now().AddDate(0, 0, -days)
	entries, err := a.auditLog.Query(security.AuditFilter{StartTime: &start})
	if err != nil {
		return nil, err
	}
	var items []SecurityEventItem
	for _, e := range entries {
		if e.PolicyAction != security.PolicyDeny && !isDeniedResult(e.Result) {
			continue
		}
		items = append(items, SecurityEventItem{
			Time:      e.Timestamp.Format("2006-01-02 15:04:05"),
			ToolName:  e.ToolName,
			Target:    extractTarget(e.Arguments),
			RemoteIP:  extractRemoteIP(e.Arguments, e.SessionID),
			RiskLevel: string(e.RiskLevel),
			Reason:    formatDenyReason(e),
		})
	}
	// Reverse so newest events appear first.
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, nil
}

func isDeniedResult(result string) bool {
	return classifySecurityAuditResult(result).IsDenied()
}

// formatDenyReason produces a human-readable reason from an AuditEntry.
// If Result already contains a descriptive message (e.g. "rejected skill X: critical risk"),
// use it directly. Otherwise fall back to a generic label based on PolicyAction + RiskLevel.
func formatDenyReason(e security.AuditEntry) string {
	r := e.Result
	if r != "" && r != "deny" && r != "denied" && r != string(security.PolicyDeny) {
		return r
	}
	// Generic fallback
	return fmt.Sprintf("policy_deny (risk: %s)", e.RiskLevel)
}

func extractTarget(args map[string]interface{}) string {
	if len(args) == 0 {
		return "-"
	}
	for _, key := range []string{"path", "file", "url", "filepath"} {
		if v, ok := args[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	if cmd, ok := args["command"]; ok {
		if s, ok := cmd.(string); ok && s != "" {
			if len(s) > 80 {
				return s[:80] + "..."
			}
			return s
		}
	}
	return "-"
}

func extractRemoteIP(args map[string]interface{}, sessionID string) string {
	if len(args) == 0 {
		return "-"
	}
	for _, key := range []string{"remote_ip", "ip", "host"} {
		if v, ok := args[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return "-"
}

// SearchSkillHub searches configured SkillHubs for Skills matching the query (Wails binding).
func (a *App) SearchSkillHub(query string) ([]HubSkillMeta, error) {
	hubURL := NewSkillMarketClient(a).baseURL()
	if ok, reason := a.enforceHubSecurityAppPolicy("manage_skill", map[string]interface{}{"action": "search", "query": query, "source": "skillhub", "hub_url": hubURL}); !ok {
		return nil, fmt.Errorf("%s", reason)
	}
	a.ensureSkillHubClient()
	if a.skillHubClient == nil {
		return nil, fmt.Errorf("skill hub client not initialized")
	}
	return a.skillHubClient.Search(context.Background(), query)
}

// SearchMixedSkills searches SkillMarket, ClawHub mirror, and GitHub for Skills matching the query (Wails binding).
func (a *App) SearchMixedSkills(query string) ([]MixedSkillSearchResult, error) {
	a.ensureInteractionInfra()
	searcher := NewSkillSearcher(NewSkillMarketClient(a))
	results, err := searcher.SearchAll(context.Background(), query)
	// Wails turns a non-nil Go error into a rejected Promise, discarding the
	// accompanying result slice. A degraded search still has usable results
	// (for example, Enterprise Hub succeeded while SkillMarket timed out), so
	// return those to the Apps update checker and other UI search surfaces.
	// Non-UI callers that need diagnostics use SkillSearcher.SearchAll directly.
	if degraded, ok := AsSearchDegraded(err); ok {
		log.Printf("[skill-search] returning %d degraded results to UI: %s", len(results), degraded.Error())
		return results, nil
	}
	return results, err
}

// InstallMixedSkill installs a skill result from mixed search sources (Wails binding).
func (a *App) InstallMixedSkill(source, id, installRef string) error {
	return a.installMixedSkillWithIntegrity(source, id, installRef, "", "")
}

func (a *App) installMixedSkillWithIntegrity(source, id, installRef, expectedPackageSHA256, expectedPackageSignature string) error {
	return a.installMixedSkillWithIntegrityAndLocator(source, id, installRef, "", expectedPackageSHA256, expectedPackageSignature)
}

func (a *App) installMixedSkillWithIntegrityAndLocator(source, id, installRef, downloadLocator, expectedPackageSHA256, expectedPackageSignature string) error {
	_, err := a.installMixedSkillWithIntegrityAndLocatorTrace(source, id, installRef, downloadLocator, expectedPackageSHA256, expectedPackageSignature)
	return err
}

func (a *App) installMixedSkillWithIntegrityAndLocatorTrace(source, id, installRef, downloadLocator, expectedPackageSHA256, expectedPackageSignature string) (trace skillHubDownloadTrace, retErr error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": source, "skill_id": id, "install_ref": installRef}); err != nil {
		return trace, err
	}
	a.ensureInteractionInfra()
	if a.skillExecutor == nil {
		return trace, fmt.Errorf("skill executor not initialized")
	}
	if err := cskill.CheckEvolutionCompensationQueue(); err != nil {
		return trace, fmt.Errorf("skill install blocked: evolution compensation queue unavailable: %w", err)
	}
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	requestID := fmt.Sprintf("evo_install_%d", time.Now().UnixNano())
	configRevision := skillEvolutionConfigRevision(a)
	var installCompensation cskill.EvolutionCompensationRecord
	var installTxnActive bool
	defer func() {
		if !installTxnActive || retErr == nil {
			return
		}
		rollbackErr := cskill.RestoreEvolutionCompensation(installCompensation,
			func(skills []corelib.NLSkillEntry) error {
				return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.restoreSkillsSnapshot(skills) })
			}, func() error { return a.refreshSkillIndexesAfterMutationChecked(installCompensation.Skill) })
		if rollbackErr != nil {
			installCompensation.LastError = fmt.Sprintf("%v (rollback: %v)", retErr, rollbackErr)
			installCompensation.TransactionState = "audit_pending"
			installCompensation.CleanupStatus = "pending"
			if markErr := cskill.MarkEvolutionCompensationRollbackFailure(&installCompensation, rollbackErr); markErr != nil {
				installCompensation.LastError += "; persist rollback state: " + markErr.Error()
			}
			retErr = fmt.Errorf("%v; install rollback incomplete; compensation queued", retErr)
			return
		}
		installCompensation.TransactionState = "rolled_back"
		installCompensation.CleanupStatus = "pending"
		if clearErr := cskill.ClearEvolutionCompensation(requestID, installCompensation.Skill, "install"); clearErr != nil {
			installCompensation.LastError = clearErr.Error()
			if stateErr := cskill.MarkEvolutionCompensationRollbackFailure(&installCompensation, clearErr); stateErr != nil {
				retErr = fmt.Errorf("%v; install rolled back; compensation cleanup failed: %v; persist compensation: %w", retErr, clearErr, stateErr)
			} else {
				retErr = fmt.Errorf("%v; install rolled back but compensation cleanup failed: %w", retErr, clearErr)
			}
			return
		}
		retErr = fmt.Errorf("%v; install rolled back", retErr)
	}()
	guardArgs := map[string]interface{}{"action": "install", "source": source, "skill_id": id, "install_ref": installRef}
	switch skillSearchSourceFromStatus(source) {
	case skillSearchSourceSkillMarket, skillSearchSourceSkillHub:
		guardArgs["hub_url"] = NewSkillMarketClient(a).baseURL()
	case skillSearchSourceClawHub:
		guardArgs["hub_url"] = cskill.ClawHubMirrorURL
	case skillSearchSourceGitHub:
		guardArgs["hub_url"] = "github"
	case skillSearchSourceEnterpriseHub:
		if cfg, err := a.LoadConfig(); err == nil {
			guardArgs["hub_url"] = cfg.RemoteHubURL
		}
	}
	if ok, reason := a.enforceHubSecurityAppPolicy("manage_skill", guardArgs); !ok {
		return trace, fmt.Errorf("%s", reason)
	}
	// Invalidate update cache - installed skill set changed.
	defer func() {
		if a.hubUpdCache != nil {
			a.hubUpdCache.invalidate()
		}
	}()
	ctx := context.Background()
	kind := skillSearchSourceFromStatus(source)
	if cfg, err := a.LoadConfig(); err == nil {
		if reason, blocked := cfg.CapabilityMarketPolicy.RejectNonEnterpriseInstall(string(kind), cfg.RemoteHubURL); blocked {
			return trace, fmt.Errorf("%s", reason)
		}
	}
	commitSimpleInstall := func(entry *corelib.NLSkillEntry, report *cskill.ScanReport) error {
		if entry == nil {
			return fmt.Errorf("empty skill install result")
		}
		// Config-only mixed installs use the same App adapter as every other
		// config mutation. This keeps locking, no-op handling, compensation,
		// checked-index refresh and final-audit semantics in one place.
		return a.commitNLSkillDefinitionAfterAdmission(
			ctx, *entry, "install", "skill:definition_installed", true,
			"mixed_"+strings.ToLower(strings.TrimSpace(string(kind))), report,
		)
	}
	switch kind {
	case skillSearchSourceEnterpriseHub:
		ref := strings.TrimSpace(firstNonEmpty(installRef, id))
		if ref == "" {
			return trace, fmt.Errorf("enterprise capability id is required")
		}
		status := a.InstallHubCapability(ref)
		if len(status.Errors) > 0 {
			return trace, fmt.Errorf("%s", strings.Join(status.Errors, "; "))
		}
		return trace, nil
	case skillSearchSourceSkillMarket, skillSearchSourceSkillHub:
		// Prefer installRef (HubSkillID from enriched App packages) for
		// deterministic download. Fall back to bare id (name-based) for
		// backward compatibility with pre-enrichment packages.
		downloadID := strings.TrimSpace(firstNonEmpty(installRef, id))
		stagingRoot, err := a.skillStagingDir()
		if err != nil {
			return trace, err
		}
		stagingDir, err := cskill.PrepareStagingDirInRoot(stagingRoot, firstNonEmpty(id, "mixed-skill"))
		if err != nil {
			return trace, err
		}
		skill, downloadTrace, err := downloadSkillJSONFromHubCenterLocatorToDirWithIntegrityTrace(ctx, a, downloadLocator, "/api/v1/skills/"+url.PathEscape(downloadID)+"/download", stagingDir, expectedPackageSHA256, expectedPackageSignature)
		trace = downloadTrace
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, annotateSkillHubDownloadError(err, trace)
		}
		existing := a.installedMixedSkillForUpdate(downloadID, skill.Name)
		skill.Source = maclawAppRegisteredDependencySource(string(kind))
		skill.HubSkillID = firstNonEmpty(downloadID, skill.HubSkillID)
		report, err := a.scanAndAdmitSkillBeforeRegister(ctx, skill, string(kind))
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, err
		}
		// Persist scan evidence in staging, so it moves together with the skill.
		// Writing after replacement would make a cache-write failure destructive.
		if err := writeSkillScanCacheForInstalledEntry(skill, report); err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, fmt.Errorf("write skill scan cache: %w", err)
		}
		if existing != nil && skillInstallAlreadyCurrent(existing, skill) {
			// The package identity was verified above, but no filesystem/config
			// mutation is needed when the installed version is already current.
			cskill.CleanupStaging(stagingDir)
			return trace, nil
		}
		// Directory-backed mixed installs and replacements share exactly one
		// publication transaction.  The former legacy replacement adapter had
		// its own backup, register, index and audit sequence; it could therefore
		// diverge from the create path or leave nested compensation state.  The
		// shared committer preserves the installed runtime counters while keeping
		// the old package in .prev until config/index/final-audit have committed.
		if strings.TrimSpace(skill.SkillDir) != "" {
			if existing == nil && a.skillNameAlreadyRegistered(skill.Name) {
				// A display-name collision that is not the same Hub identity is a
				// permanent conflict. Reject it before the shared committer can append
				// a second config entry or publish a directory.
				cskill.CleanupStaging(stagingDir)
				return trace, fmt.Errorf("skill %q already exists", skill.Name)
			}
			var commitErr error
			if existing == nil {
				commitErr = a.commitStagedSkillInstall(ctx, skill, stagingDir, string(kind), report, requestID, configRevision)
			} else {
				commitErr = a.commitStagedSkillInstallWithExisting(ctx, skill, stagingDir, string(kind), report, requestID, configRevision, existing)
			}
			if commitErr != nil {
				return trace, commitErr
			}
			return trace, nil
		}
		// Some legacy HubCenter payloads describe only a config entry. They still
		// need a single durable config/index/audit commit; never fall through to
		// the former hand-written Register sequence below.
		if existing != nil {
			skill.Name = existing.Name
		}
		if err := commitSimpleInstall(skill, report); err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, err
		}
		cskill.CleanupStaging(stagingDir)
		return trace, nil
	case skillSearchSourceClawHub:
		stagingRoot, err := a.skillStagingDir()
		if err != nil {
			return trace, err
		}
		stagingDir, err := cskill.PrepareStagingDirInRoot(stagingRoot, firstNonEmpty(id, "clawhub-skill"))
		if err != nil {
			return trace, err
		}
		skill, err := downloadClawHubSkill(ctx, id, stagingDir)
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, err
		}
		if a.skillNameAlreadyRegistered(skill.Name) {
			cskill.CleanupStaging(stagingDir)
			return trace, fmt.Errorf("skill %q already exists", skill.Name)
		}
		report, err := a.scanAndAdmitSkillBeforeRegister(ctx, skill, "mixed clawhub search")
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, err
		}
		if err := writeSkillScanCacheForInstalledEntry(skill, report); err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, fmt.Errorf("write skill scan cache: %w", err)
		}
		if strings.TrimSpace(skill.SkillDir) == "" {
			skill.SkillDir = stagingDir
		}
		if strings.TrimSpace(skill.SkillDir) != "" {
			if err := a.commitStagedSkillInstall(ctx, skill, stagingDir, string(kind), report, requestID, configRevision); err != nil {
				return trace, err
			}
			return trace, nil
		}
		if err := commitSimpleInstall(skill, report); err != nil {
			cskill.CleanupStaging(stagingDir)
			return trace, err
		}
		cskill.CleanupStaging(stagingDir)
		return trace, nil
	case skillSearchSourceGitHub:
		var candidate cskill.GitHubSkillCandidate
		if strings.TrimSpace(installRef) == "" {
			return trace, fmt.Errorf("missing github install ref")
		}
		if err := json.Unmarshal([]byte(installRef), &candidate); err != nil {
			return trace, fmt.Errorf("invalid github install ref: %w", err)
		}
		if strings.TrimSpace(candidate.RawURL) == "" {
			return trace, fmt.Errorf("invalid github install ref: missing raw_url")
		}
		if strings.TrimSpace(candidate.RepoFullName) == "" {
			candidate.RepoFullName = id
		}
		skill, err := cskill.NewGitHubSearcher("").ImportFromCandidate(candidate)
		if err != nil {
			return trace, err
		}
		if a.skillNameAlreadyRegistered(skill.Name) {
			return trace, fmt.Errorf("skill %q already exists", skill.Name)
		}
		report, err := a.scanAndAdmitSkillBeforeRegister(ctx, skill, "mixed github search")
		if err != nil {
			return trace, err
		}
		if err := writeSkillScanCacheForInstalledEntry(skill, report); err != nil {
			return trace, fmt.Errorf("write skill scan cache: %w", err)
		}
		if err := commitSimpleInstall(skill, report); err != nil {
			return trace, err
		}
		return trace, nil
	default:
		return trace, fmt.Errorf("unsupported skill source %q", source)
	}
}

func annotateSkillHubDownloadError(err error, trace skillHubDownloadTrace) error {
	if err == nil {
		return nil
	}
	detail := strings.TrimSpace(err.Error())
	if strings.Contains(detail, "download_node=") || strings.Contains(detail, "preferred_node=") {
		return err
	}
	var parts []string
	if node := strings.TrimSpace(trace.UsedBase); node != "" {
		parts = append(parts, "download_node="+node)
	} else if preferred := skillHubPreferredNodeFromLocator(trace.PreferredLocator); preferred != "" {
		parts = append(parts, "preferred_node="+preferred)
	}
	if resolved := strings.TrimSpace(trace.ResolvedDownloadURL); resolved != "" {
		parts = append(parts, "resolved_url="+resolved)
	}
	if len(trace.Candidates) > 0 {
		cands := trace.Candidates
		if len(cands) > 6 {
			cands = cands[:6]
		}
		parts = append(parts, "candidates="+strings.Join(cands, ","))
	}
	if len(parts) == 0 {
		return err
	}
	return fmt.Errorf("%v; %s", err, strings.Join(parts, " "))
}

func skillHubPreferredNodeFromLocator(locator string) string {
	locator = strings.TrimSpace(locator)
	if locator == "" {
		return ""
	}
	parsed, err := url.Parse(locator)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return strings.TrimRight(parsed.Scheme+"://"+parsed.Host, "/")
}

// InstallHubSkill downloads a Skill from the specified Hub and registers it locally (Wails binding).
func (a *App) InstallHubSkill(skillID, hubURL string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": "skillhub", "skill_id": skillID, "hub_url": hubURL}); err != nil {
		return err
	}
	if ok, reason := a.enforceHubSecurityAppPolicy("manage_skill", map[string]interface{}{"action": "install", "source": "skillhub", "skill_id": skillID, "hub_url": hubURL}); !ok {
		return fmt.Errorf("%s", reason)
	}
	a.ensureSkillHubClient()
	if a.skillHubClient == nil {
		return fmt.Errorf("skill hub client not initialized")
	}
	if a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	if err := ensureSkillEvolutionMutationAdmission(a, skillID); err != nil {
		return err
	}
	if err := cskill.CheckEvolutionCompensationQueue(); err != nil {
		return fmt.Errorf("skill install blocked: evolution compensation queue unavailable: %w", err)
	}
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	requestID := fmt.Sprintf("evo_hub_install_%d", time.Now().UnixNano())
	configRevision := skillEvolutionConfigRevision(a)
	ctx := context.Background()
	stagingDir, err := cskill.PrepareStagingDir(firstNonEmpty(skillID, "hub-skill"))
	if err != nil {
		return err
	}
	entry, err := a.skillHubClient.InstallToDir(ctx, skillID, hubURL, stagingDir)
	if err != nil {
		cskill.CleanupStaging(stagingDir)
		return err
	}
	if entry == nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("skill hub returned an empty skill")
	}
	if existing := a.installedSkillForInstall(entry); existing != nil {
		if skillInstallAlreadyCurrent(existing, entry) {
			// The package was downloaded and materialised only to obtain its
			// authoritative version/digest. Do not scan, publish, refresh the
			// index, or emit a committed event for an already-current package.
			cskill.CleanupStaging(stagingDir)
			return nil
		}
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("skill %q already exists", entry.Name)
	}
	report, err := a.scanAndAdmitSkillBeforeRegister(ctx, entry, "skillhub")
	if err != nil {
		cskill.CleanupStaging(stagingDir)
		return err
	}
	if err := a.commitStagedSkillInstall(ctx, entry, stagingDir, "skillhub", report, requestID, configRevision); err != nil {
		return err
	}
	// Dependency preparation is deliberately a post-commit task. Its failure
	// must not rewrite the audited Skill transaction; runtime admission handles
	// any dependency-specific block separately.
	go a.installSkillDepsIfMissing(entry.SkillDir, entry.Name)
	return nil
}

// installedSkillForInstall resolves an existing installation by the stable Hub
// identity first, then by name for legacy packages. It intentionally returns a
// copy so callers cannot mutate the executor's authoritative slice.
func (a *App) installedSkillForInstall(candidate *corelib.NLSkillEntry) *corelib.NLSkillEntry {
	if a == nil || a.skillExecutor == nil || candidate == nil {
		return nil
	}
	wantID := strings.TrimSpace(candidate.HubSkillID)
	wantSkillID := strings.TrimSpace(candidate.SkillID)
	wantName := strings.TrimSpace(candidate.Name)
	wantDirName := strings.TrimSpace(candidate.DirName)
	// Read one authoritative snapshot. Two independent loadSkills calls could
	// straddle another registry write and return an entry that never existed as
	// a complete state; the caller already holds installMutex at commit time.
	installed := a.skillExecutor.loadSkills()
	// When the candidate carries a stable identity, a same-name legacy entry is
	// not a valid replacement target. HubSkillID is the package authority;
	// SkillID is checked when the installed entry has one (older installs may
	// legitimately lack it). Otherwise return nil so the caller can fail closed
	// on a name collision instead of overwriting another publisher's Skill.
	if wantID != "" || wantSkillID != "" {
		for _, existing := range installed {
			if wantID != "" && !strings.EqualFold(strings.TrimSpace(existing.HubSkillID), wantID) {
				continue
			}
			if wantSkillID != "" && strings.TrimSpace(existing.SkillID) != "" && !strings.EqualFold(strings.TrimSpace(existing.SkillID), wantSkillID) {
				continue
			}
			copy := existing
			return &copy
		}
		return nil
	}
	for _, existing := range installed {
		if (wantName != "" && (strings.EqualFold(strings.TrimSpace(existing.Name), wantName) || existing.MatchesName(wantName))) ||
			(wantDirName != "" && existing.MatchesName(wantDirName)) {
			copy := existing
			return &copy
		}
	}
	return nil
}

// skillInstallAlreadyCurrent applies the install idempotency rule. A declared
// Hub/semantic version is authoritative; when a package has no version, compare
// a stable definition fingerprint that excludes runtime paths and counters.
func skillInstallAlreadyCurrent(existing, candidate *corelib.NLSkillEntry) bool {
	if existing == nil || candidate == nil {
		return false
	}
	// Same step text does not mean the folder was published. An empty
	// install must take the candidate that actually has the package.
	if installedSkillPackageMissing(existing) && !installedSkillPackageMissing(candidate) {
		return false
	}
	// A present stable identity is authoritative. A different Hub package must
	// never be treated as a no-op merely because its visible definition happens
	// to have the same fields or because a legacy package omitted versions.
	if candidateID, existingID := strings.TrimSpace(candidate.HubSkillID), strings.TrimSpace(existing.HubSkillID); candidateID != "" || existingID != "" {
		if candidateID == "" || existingID == "" || !strings.EqualFold(candidateID, existingID) {
			return false
		}
	}
	if have := strings.TrimSpace(candidate.HubSkillID); have != "" && strings.EqualFold(have, strings.TrimSpace(existing.HubSkillID)) {
		// When both authorities are supplied, all of them must match. Treating
		// either field as sufficient could silently skip a semantic-version
		// update when a Hub's internal counter was not bumped (or vice versa).
		versionCompared := false
		if want := strings.TrimSpace(candidate.Version); want != "" {
			versionCompared = true
			if !strings.EqualFold(want, strings.TrimSpace(existing.Version)) {
				return false
			}
		}
		if want := strings.TrimSpace(candidate.HubVersion); want != "" {
			versionCompared = true
			if !strings.EqualFold(want, strings.TrimSpace(existing.HubVersion)) {
				return false
			}
		}
		if versionCompared {
			return true
		}
	}
	return skillDefinitionFingerprint(existing) == skillDefinitionFingerprint(candidate)
}

func skillDefinitionFingerprint(entry *corelib.NLSkillEntry) string {
	if entry == nil {
		return ""
	}
	// Keep only authoritative package-definition fields. SkillDir, timestamps,
	// status and usage/repair counters are local runtime state and must not make
	// an otherwise identical install look like an update.
	payload := struct {
		SkillID, Name, Description                     string
		Triggers                                       []string
		Steps                                          []corelib.NLSkillStep
		HubSkillID, HubVersion, Version, Type, Content string
		Platforms                                      []string
		RequiredArgs, RequiredEnv                      []string
		Params                                         []corelib.NLSkillParam
	}{
		SkillID: entry.SkillID, Name: entry.Name,
		Description: entry.Description,
		Triggers:    entry.Triggers, Steps: entry.Steps, HubSkillID: entry.HubSkillID,
		HubVersion: entry.HubVersion, Version: entry.Version, Type: entry.Type,
		Content: entry.Content, Platforms: entry.Platforms, RequiredArgs: entry.RequiredArgs,
		RequiredEnv: entry.RequiredEnv, Params: entry.Params,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf("sha256:%x", sum[:])
}

// commitStagedSkillInstall is the shared directory-install transaction used by
// explicit Hub installs. The package is scanned while staged; only this helper
// may publish the directory and register the definition. It keeps the durable
// compensation snapshot inside SkillCommitter so config, directory, checked
// index and final audit share one result boundary.
func (a *App) commitStagedSkillInstall(ctx context.Context, entry *corelib.NLSkillEntry, stagingDir, source string, report *cskill.ScanReport, requestID, configRevision string) error {
	return a.commitStagedSkillInstallWithExisting(ctx, entry, stagingDir, source, report, requestID, configRevision, nil)
}

// commitAutoSummaryStagedSkillInstall labels the otherwise shared directory
// transaction with its non-interactive origin. A staged auto-summary has the
// same rollback mechanics as an operator install, but auditing it as an
// operator action would obscure the policy boundary that admitted it.
func (a *App) commitAutoSummaryStagedSkillInstall(ctx context.Context, entry *corelib.NLSkillEntry, stagingDir string, report *cskill.ScanReport, requestID, configRevision string) error {
	return a.commitStagedSkillInstallWithExistingInRootAndVia(
		ctx, entry, stagingDir, "auto_summary", report, requestID, configRevision, nil, "", "automatic_auto_summary",
	)
}

// commitStagedSkillInstallWithExisting is the shared directory transaction for
// both new installs and replacements.  The replacement caller supplies the
// authoritative existing entry; the committer then preserves its runtime
// counters while publishing the new package and retaining .prev for rollback.
func (a *App) commitStagedSkillInstallWithExisting(ctx context.Context, entry *corelib.NLSkillEntry, stagingDir, source string, report *cskill.ScanReport, requestID, configRevision string, existing *corelib.NLSkillEntry) error {
	return a.commitStagedSkillInstallWithExistingInRoot(ctx, entry, stagingDir, source, report, requestID, configRevision, existing, "")
}

// commitStagedSkillInstallWithExistingInRoot is the directory transaction for
// an explicitly selected, trusted installation root. Most callers must use
// commitStagedSkillInstallWithExisting so the primary skills root remains the
// default. A caller may provide a root only after it has validated the exact
// installed target against its authoritative registry entry; this keeps a
// stale UI/plan path from redirecting a package publication.
func (a *App) commitStagedSkillInstallWithExistingInRoot(ctx context.Context, entry *corelib.NLSkillEntry, stagingDir, source string, report *cskill.ScanReport, requestID, configRevision string, existing *corelib.NLSkillEntry, finalRoot string) error {
	return a.commitStagedSkillInstallWithExistingInRootAndVia(ctx, entry, stagingDir, source, report, requestID, configRevision, existing, finalRoot, "operator")
}

// commitStagedSkillInstallWithExistingInRootAndVia is the implementation
// shared by explicit installs and narrow automatic producers. The caller must
// provide a stable audit origin; it never changes package admission or the
// durable directory/config transaction semantics.
func (a *App) commitStagedSkillInstallWithExistingInRootAndVia(ctx context.Context, entry *corelib.NLSkillEntry, stagingDir, source string, report *cskill.ScanReport, requestID, configRevision string, existing *corelib.NLSkillEntry, finalRoot, via string) error {
	if a == nil || a.skillExecutor == nil || entry == nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("skill install transaction is not configured")
	}
	// Bind the durable compensation identity to the request ID already used by
	// pre/final audit rows. Without this context metadata a crash between final
	// audit and committed-state persistence could not be recognized safely.
	ctx = cskill.WithEvolutionRequestMetadata(ctx, requestID, 1)
	// Directory publication and the accompanying registry/index/audit commit
	// form one process-local critical section. Callers deliberately do not own
	// installMutex: this boundary is shared by Wails, IM, capability-market and
	// background update paths, so serializing here prevents a stale pre-image or
	// competing .prev rename from crossing another install/delete transaction.
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	if strings.TrimSpace(entry.Name) == "" || strings.TrimSpace(stagingDir) == "" {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("skill install transaction has empty name or staging directory")
	}
	// Admission must be checked again inside the publication lock. Callers do
	// the network download and scan outside this critical section, so the
	// compensation queue may have become unreadable (or acquired a pending
	// record for this identity) while they were waiting. Do this before scan
	// cache writes, path rewrites, or any directory/config side effect.
	if err := ensureSkillEvolutionMutationAdmission(a, entry.Name); err != nil {
		cskill.CleanupStaging(stagingDir)
		return err
	}
	via = strings.TrimSpace(via)
	if via == "" {
		via = "operator"
	}
	// Resolve the existing entry again while the install lock is held. Callers
	// commonly discover it before downloading/scanning, so the pointer they
	// pass can be stale by the time publication starts. Never use that stale
	// pre-image: a concurrent delete/update must either be observed here or
	// fail closed rather than have its newer registry state overwritten.
	providedExisting := existing != nil
	resolvedExisting := a.installedSkillForInstall(entry)
	if resolvedExisting == nil && providedExisting {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("existing skill installation is no longer authoritative; retry")
	}
	existing = resolvedExisting
	// Keep idempotency at the shared transaction boundary as well as at
	// individual callers. This protects newly added install entry points from
	// publishing a package that is already authoritative locally.
	if existing != nil && skillInstallAlreadyCurrent(existing, entry) {
		cskill.CleanupStaging(stagingDir)
		return nil
	}
	if existing != nil && strings.TrimSpace(existing.Name) != "" {
		// Replacement keeps the local display name stable even when the remote
		// package changed its suggested name.
		entry.Name = existing.Name
	}
	// Verify upload-time integrity evidence while the package is still staged,
	// before publishing it into the authoritative Skill root. A malformed or
	// unreadable manifest is not equivalent to an absent legacy manifest and
	// must fail closed without creating a durable install side effect.
	if stagingDir != "" {
		manifest, manifestErr := cskill.ReadPackageManifest(stagingDir)
		if manifestErr != nil {
			cskill.CleanupStaging(stagingDir)
			return fmt.Errorf("read package integrity manifest: %w", manifestErr)
		}
		if manifest != nil {
			if verifyErr := cskill.VerifyPackageIntegrity(stagingDir, manifest); verifyErr != nil {
				cskill.CleanupStaging(stagingDir)
				return fmt.Errorf("package integrity verification failed: %w", verifyErr)
			}
		}
	}
	// Keep scan evidence inside the staged package. A cache write failure is
	// therefore rejected before the directory publication boundary and cannot
	// leave an apparently installed Skill with missing evidence.
	if err := writeSkillScanCacheForInstalledEntry(entry, report); err != nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("write skill scan cache: %w", err)
	}
	finalRoot = strings.TrimSpace(finalRoot)
	if finalRoot == "" {
		var err error
		finalRoot, err = a.primarySkillsDir()
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return err
		}
	}
	finalRoot = filepath.Clean(finalRoot)
	finalDir := cskill.PlannedSkillDir(finalRoot, entry.Name)
	if err := prepareInstalledSkillPublishDestination(finalDir, existing != nil); err != nil {
		cskill.CleanupStaging(stagingDir)
		return err
	}
	if err := cskill.RecordEvolutionEventStrict("skill:definition_install_started", map[string]string{
		"skill": entry.Name, "action": "install", "decision": "pending", "via": via, "source": source,
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "none",
	}, "desktop"); err != nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Errorf("install audit preflight failed: %w", err)
	}
	// Set the final path before Commit builds its immutable updated list. The
	// external callback then only publishes the already-authorized staging dir.
	rewriteSkillStepWorkingDir(entry, finalDir)
	entry.SkillDir = finalDir
	published := false
	// Keep an owned pre-image for derived-cache rollback. A normal index
	// refresh invalidates the scanner and may let an in-flight scan re-upsert
	// the failed candidate; rollback must instead seed the restored snapshot.
	rollbackSkills := cloneSkillEntries(a.skillExecutor.loadSkills())
	committer := &cskill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return a.skillExecutor.loadSkills() },
		SkillSaver: func(entries []corelib.NLSkillEntry) error {
			return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.saveSkills(entries) })
		},
		RollbackSkillSaver: func(entries []corelib.NLSkillEntry) error {
			// Rollback is authoritative: preserve the complete pre-image and
			// reseed the cached scanner instead of projecting disk entries through
			// the normal overlay saver (which may intentionally omit them).
			return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.restoreSkillsSnapshot(entries) })
		},
		EntryMerger: func(dst, src *corelib.NLSkillEntry) {
			if dst == nil || src == nil {
				return
			}
			// A package replacement is a definition swap, not an evolution
			// patch. Preserve local runtime statistics while replacing all
			// authoritative package/provenance fields from the downloaded entry.
			usage, success, failure, workaround := dst.UsageCount, dst.SuccessCount, dst.FailureCount, dst.WorkaroundCount
			lastUsed, lastError := dst.LastUsedAt, dst.LastError
			repairAttempts, lastRepair, history := dst.RepairAttemptCount, dst.LastRepairAt, dst.RepairHistory
			optimized, lastOptimized := dst.OptimizationCount, dst.LastOptimizedAt
			*dst = *cskill.CloneNLSkillEntry(src)
			dst.UsageCount, dst.SuccessCount, dst.FailureCount, dst.WorkaroundCount = usage, success, failure, workaround
			dst.LastUsedAt, dst.LastError = lastUsed, lastError
			dst.RepairAttemptCount, dst.LastRepairAt, dst.RepairHistory = repairAttempts, lastRepair, history
			dst.OptimizationCount, dst.LastOptimizedAt = optimized, lastOptimized
		},
		ExternalCommitWithCompensation: func(record *cskill.EvolutionCompensationRecord) error {
			_, moveErr := cskill.CommitStagingToDir(stagingDir, entry.Name, finalRoot)
			if moveErr != nil {
				return moveErr
			}
			published = true
			// Persist the exact publication boundary before config/index/audit are
			// attempted. A crash in that window can therefore remove only this
			// transaction's directory during recovery.
			record.SetCreatedDirectories([]string{finalDir})
			record.SetDirectoryPublished(true)
			if existing != nil {
				record.SetDirectoryBackup(finalDir, finalDir+".prev", true)
			}
			return nil
		},
		ExternalRollback: func() error {
			// Remove only this transaction's published directory. For a
			// replacement, restore the exact .prev directory; never delete an
			// unrelated sibling or silently discard the previous version.
			// The destination is deterministic and is owned by this transaction
			// when no previous entry existed. Remove it even if publication
			// failed halfway through a cross-device copy.
			removeOwned := func(path string) error {
				var last error
				for attempt := 0; attempt < 40; attempt++ {
					if err := os.RemoveAll(path); err == nil || os.IsNotExist(err) {
						return nil
					} else {
						last = err
					}
					delay := time.Duration(attempt+1) * 10 * time.Millisecond
					if delay > 100*time.Millisecond {
						delay = 100 * time.Millisecond
					}
					time.Sleep(delay)
				}
				return last
			}
			if published || existing == nil {
				if err := removeOwned(finalDir); err != nil {
					return err
				}
			}
			if existing != nil {
				backup := finalDir + ".prev"
				// A scanner/file watcher can briefly recreate the destination after
				// the first remove.  Treat rename success as provisional and verify
				// the post-condition (destination exists, backup is gone); otherwise
				// retry while removing only this transaction-owned destination.
				var lastErr error
				for attempt := 0; attempt < 40; attempt++ {
					if _, err := os.Stat(backup); os.IsNotExist(err) {
						if _, dstErr := os.Stat(finalDir); dstErr == nil {
							return nil
						} else if !os.IsNotExist(dstErr) {
							lastErr = dstErr
						}
					} else if err != nil {
						lastErr = err
					} else {
						if err := removeOwned(finalDir); err != nil {
							lastErr = err
							continue
						}
						if err := cskill.RetryDirectoryRename(backup, finalDir); err != nil {
							lastErr = err
						}
					}
					if _, srcErr := os.Stat(backup); os.IsNotExist(srcErr) {
						if _, dstErr := os.Stat(finalDir); dstErr == nil {
							return nil
						}
					}
					delay := time.Duration(attempt+1) * 10 * time.Millisecond
					if delay > 100*time.Millisecond {
						delay = 100 * time.Millisecond
					}
					time.Sleep(delay)
				}
				if lastErr != nil {
					return lastErr
				}
				return fmt.Errorf("restore previous skill backup did not reach post-condition")
			}
			return nil
		},
		IndexRefresher: func() error { return a.refreshSkillIndexesAfterMutationChecked(entry.Name, *entry) },
		RollbackIndexRefresher: func() error {
			return a.refreshSkillIndexesAfterRollbackChecked(entry.Name, rollbackSkills)
		},
		FinalAuditor: func(event string, data map[string]string) error {
			return cskill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		CompensationMutator: func(record *cskill.EvolutionCompensationRecord) {
			record.SetCreatedDirectories([]string{finalDir})
			record.SetRollbackCleanupPaths([]string{stagingDir})
			cleanup := []string{stagingDir}
			if existing != nil {
				record.SetDirectoryBackupIntent(finalDir, finalDir+".prev")
				cleanup = append(cleanup, finalDir+".prev")
			}
			record.SetPostCommitCleanupPaths(cleanup)
		},
		PostCommitCleanup: func() error {
			if err := cskill.CleanupStagingChecked(stagingDir); err != nil {
				return err
			}
			if existing != nil {
				if err := os.RemoveAll(finalDir + ".prev"); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("cleanup previous skill backup: %w", err)
				}
			}
			return nil
		},
		ConfigRevision: configRevision,
		AllowCreate:    true,
	}
	auditData := map[string]string{
		"skill": entry.Name, "action": "install", "decision": "applied", "via": via, "source": source,
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "none",
	}
	result := committer.Commit(ctx, entry.Name, entry, "skill:definition_installed", auditData)
	if result.State != "committed" || result.CleanupStatus != "clear" {
		if cleanupErr := cskill.CleanupStagingChecked(stagingDir); cleanupErr != nil {
			return fmt.Errorf("install not committed: state=%s cleanup_status=%s reason=%s; staging cleanup failed: %w", result.State, result.CleanupStatus, result.FailureReason, cleanupErr)
		}
		return fmt.Errorf("install not committed: state=%s cleanup_status=%s reason=%s", result.State, result.CleanupStatus, result.FailureReason)
	}
	a.emitSkillInstallProgress(entry.Name, "done", "Skill installed successfully.", report)
	return nil
}

func rewriteSkillStepWorkingDir(entry *corelib.NLSkillEntry, finalDir string) {
	if entry == nil || strings.TrimSpace(finalDir) == "" {
		return
	}
	oldDir := strings.TrimSpace(entry.SkillDir)
	// Import writes the staging path into the command string. working_dir
	// alone still leaves bash pointed at a directory the commit deletes.
	cskill.RetargetInstalledSkillPaths(entry, oldDir, finalDir)
	for i := range entry.Steps {
		if entry.Steps[i].Params == nil {
			continue
		}
		if workingDir, ok := entry.Steps[i].Params["working_dir"].(string); ok {
			if strings.TrimSpace(workingDir) == "" || oldDir == "" || filepath.Clean(workingDir) == filepath.Clean(oldDir) {
				entry.Steps[i].Params["working_dir"] = finalDir
			}
		}
	}
}

// installSkillDepsIfMissing checks for package.json / requirements.txt in the
// skill directory and runs npm install or pip install if node_modules or
// __pycache__ is missing. Runs asynchronously to avoid blocking the install call.
func (a *App) installSkillDepsIfMissing(skillDir, skillName string) {
	if skillDir == "" {
		return
	}
	// Check if skill directory exists.
	if _, err := os.Stat(skillDir); err != nil {
		return
	}

	pkgJSON := filepath.Join(skillDir, "package.json")
	reqTxt := filepath.Join(skillDir, "requirements.txt")
	nodeModules := filepath.Join(skillDir, "node_modules")

	if _, err := os.Stat(pkgJSON); err == nil {
		// Has package.json - check if node_modules exists.
		if _, err := os.Stat(nodeModules); os.IsNotExist(err) {
			log.Printf("[skill-deps] installing npm dependencies for %s...", skillName)
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(corelib.DefaultAgentTimeoutSec)*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "npm", "install", "--production")
			cmd.Dir = skillDir
			hideCommandWindow(cmd)
			output, err := cmd.CombinedOutput()
			if err != nil {
				log.Printf("[skill-deps] npm install failed for %s: %v\n%s", skillName, err, output)
			} else {
				log.Printf("[skill-deps] npm install completed for %s", skillName)
			}
		}
	}
	if _, err := os.Stat(reqTxt); err == nil {
		// Has requirements.txt - run pip install.
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(corelib.DefaultAgentTimeoutSec)*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "pip", "install", "-r", reqTxt)
		cmd.Dir = skillDir
		hideCommandWindow(cmd)
		output, err := cmd.CombinedOutput()
		if err != nil {
			log.Printf("[skill-deps] pip install failed for %s: %v\n%s", skillName, err, output)
		} else {
			log.Printf("[skill-deps] pip install completed for %s", skillName)
		}
	}
}

// CheckHubSkillUpdates checks all locally installed Hub Skills for available updates (Wails binding).
// Results are cached for 10 minutes. Within the TTL, returns cached data without HTTP requests.
// When cache is expired, fetches updates concurrently (max 3 parallel) instead of serially.
func (a *App) CheckHubSkillUpdates() ([]HubSkillUpdateInfo, error) {
	// Fast path: return cached results if still fresh.
	if a.hubUpdCache != nil {
		if cached, ok := a.hubUpdCache.getUpdates(); ok {
			return cached, nil
		}
	}

	a.ensureSkillHubClient()
	if a.skillHubClient == nil {
		return nil, fmt.Errorf("skill hub client not initialized")
	}
	if a.skillExecutor == nil {
		return nil, fmt.Errorf("skill executor not initialized")
	}

	skills := a.skillExecutor.loadSkills()
	var checks []hubSkillForUpdateCheck
	for _, s := range skills {
		if normalizeSkillEntrySource(s.Source) != skillEntrySourceHub || s.HubSkillID == "" {
			continue
		}
		checks = append(checks, hubSkillForUpdateCheck{
			name:       s.Name,
			hubSkillID: s.HubSkillID,
			hubVersion: s.HubVersion,
		})
	}

	// Concurrent fetch (max 3 parallel) instead of serial N+1.
	updates := fetchHubSkillUpdatesConcurrent(a.skillHubClient, checks)

	// Populate cache.
	if a.hubUpdCache != nil {
		a.hubUpdCache.set(updates)
	}

	return updates, nil
}

func (a *App) checkHubSkillUpdatesSafe() []HubSkillUpdateInfo {
	updates, err := a.CheckHubSkillUpdates()
	if err != nil {
		return nil
	}
	return updates
}

// UpdateHubSkill updates a locally installed Hub Skill to the latest version (Wails binding).
func (a *App) UpdateHubSkill(skillName string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "update", "name": skillName, "source": "skillhub"}); err != nil {
		return err
	}
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	err := a.skillExecutor.UpdateFromHub(skillName)
	if err == nil && a.hubUpdCache != nil {
		a.hubUpdCache.invalidate()
	}
	return err
}

// RateHubSkill submits a rating for a Hub Skill (Wails binding).
func (a *App) RateHubSkill(skillID string, score int) error {
	a.ensureSkillHubClient()
	if a.skillHubClient == nil {
		return fmt.Errorf("skill hub client not initialized")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}
	maclawID := cfg.RemoteMachineID
	if maclawID == "" {
		return fmt.Errorf("machine not registered")
	}
	return a.skillHubClient.Rate(context.Background(), skillID, maclawID, score)
}

// GetHubRecommendations returns the cached popular skills list for the Hub tab
// initial state (Wails binding). Returns data from the in-memory cache populated
// by the 24h RefreshRecommendations ticker - zero HTTP requests.
func (a *App) GetHubRecommendations() ([]MixedSkillSearchResult, error) {
	a.ensureSkillHubClient()
	if a.skillHubClient == nil {
		return nil, nil
	}
	recs := a.skillHubClient.GetRecommendations()
	if len(recs) == 0 {
		return nil, nil
	}
	results := make([]MixedSkillSearchResult, 0, len(recs))
	for _, r := range recs {
		results = append(results, MixedSkillSearchResult{
			ID:                           r.ID,
			Name:                         r.Name,
			Description:                  r.Description,
			Source:                       "skillhub",
			SourceLabel:                  mixedSourceLabel("skillhub"),
			TrustLevel:                   r.TrustLevel,
			Version:                      r.Version,
			Author:                       r.Author,
			AvgRating:                    r.AvgRating,
			RatingCount:                  r.RatingCount,
			Downloads:                    r.Downloads,
			ProductKind:                  r.ProductKind,
			IsMaclawApp:                  r.IsMaclawApp || strings.EqualFold(strings.TrimSpace(r.ProductKind), "maclaw_app_skill"),
			MaclawAppID:                  r.MaclawAppID,
			MaclawAppName:                r.MaclawAppName,
			MaclawAppDescription:         r.MaclawAppDescription,
			MaclawAppCategory:            r.MaclawAppCategory,
			MaclawAppIcon:                r.MaclawAppIcon,
			MaclawAppInputMode:           r.MaclawAppInputMode,
			MaclawAppOutputModes:         append([]string(nil), r.MaclawAppOutputModes...),
			MaclawAppDefinitionSHA256:    r.MaclawAppDefinitionSHA256,
			MaclawAppTestEvidence:        cloneSkillHubEvidenceForSearch(r.MaclawAppTestEvidence),
			ArtifactContractRequired:     r.ArtifactContractRequired,
			ArtifactContractOutputModes:  append([]string(nil), r.ArtifactContractOutputModes...),
			ArtifactContractPresentation: r.ArtifactContractPresentation,
		})
	}
	// Mark already-installed skills.
	if a.skillExecutor != nil {
		searcher := &SkillSearcher{app: a}
		searcher.enrichInstalledState(results)
	}
	return results, nil
}

func cloneSkillHubEvidenceForSearch(e *MaclawAppTestEvidence) *MaclawAppSearchEvidence {
	if e == nil {
		return nil
	}
	return &MaclawAppSearchEvidence{
		RunID:                 e.RunID,
		VerifiedAt:            e.VerifiedAt,
		DefinitionFingerprint: e.DefinitionFingerprint,
		ArtifactPresent:       e.ArtifactPresent,
		ArtifactName:          e.ArtifactName,
		OutputCount:           e.OutputCount,
		PrimaryResult:         e.PrimaryResult,
		ResultPayload:         cloneMapAny(e.ResultPayload),
	}
}

// ---------------------------------------------------------------------------
// Memory management Wails bindings
// ---------------------------------------------------------------------------

// ListMemories returns active memories for the desktop install (Wails binding).
// Empty-owner rows, desktop-user rows, and project sessions stay visible. Bot
// scopes and other owners stay out. Store.List remains the unfiltered view for
// migration and tests.
func (a *App) ListMemories(category, keyword string) []memory.Entry {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return nil
	}
	return filterDesktopManageableMemories(runtime.Store.List(memory.Category(category), keyword))
}

func filterDesktopManageableMemories(entries []memory.Entry) []memory.Entry {
	if len(entries) == 0 {
		return entries
	}
	out := make([]memory.Entry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsActive() && desktopMemoryOwnerVisible(entry) {
			// Durable sidebar task-management rows live in the memory store
			// but are not memories to edit/browse; they are managed by the
			// task list and reported separately from category composition.
			if memory.IsDurableTaskManagementEntry(&entry) {
				continue
			}
			entry.Embedding = nil
			entry.RelatedEdges = nil
			out = append(out, entry)
		}
	}
	return out
}

func desktopMemoryOwnerVisible(entry memory.Entry) bool {
	if !desktopLineageOwner(entry.OwnerID) {
		return false
	}
	if _, bot := memory.ParseBotMemoryOwner(desktopUserID, entry.OwnerID); bot {
		return false
	}
	if entry.Boundary != nil && strings.TrimSpace(entry.Boundary.OwnerID) != "" {
		if !desktopLineageOwner(entry.Boundary.OwnerID) {
			return false
		}
		if _, bot := memory.ParseBotMemoryOwner(desktopUserID, entry.Boundary.OwnerID); bot {
			return false
		}
	}
	return true
}

func desktopLineageOwner(owner string) bool {
	owner = strings.TrimSpace(owner)
	return owner == "" || owner == desktopUserID || strings.HasPrefix(owner, desktopUserID+":")
}

func desktopMemoryMutationsAllowed(entries []memory.Entry, ids []string) bool {
	if len(entries) != len(ids) {
		return false
	}
	for _, entry := range entries {
		if !entry.IsActive() || !desktopMemoryOwnerVisible(entry) {
			return false
		}
	}
	return true
}

// SaveMemory creates a new memory entry (Wails binding).
func (a *App) SaveMemory(content, category string, tags []string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "category": category, "tags": tags}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	if err := runtime.Store.SaveManualMemoryWithContext(content, memory.Category(category), tags, a.memoryWriteContextForOwner(desktopUserID, "manual")); err != nil {
		return err
	}
	return nil
}

// UpdateMemory modifies an existing memory entry by ID (Wails binding).
func (a *App) UpdateMemory(id, content, category string, tags []string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "id": id, "category": category, "tags": tags}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	previous := memoryEntriesByIDsForStore(runtime.Store, id)
	if !desktopMemoryMutationsAllowed(previous, []string{id}) {
		return fmt.Errorf("memory not found in desktop scope")
	}
	if err := runtime.Store.UpdateManualMemory(id, content, memory.Category(category), tags); err != nil {
		return err
	}
	return nil
}

// UpdateMemoryWithVersion applies a desktop edit only when the opened version is still current.
func (a *App) UpdateMemoryWithVersion(id, content, category string, tags []string, expectedUpdatedAt string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "id": id, "category": category, "tags": tags}); err != nil {
		return err
	}
	expectedAt, err := time.Parse(time.RFC3339Nano, expectedUpdatedAt)
	if err != nil {
		return fmt.Errorf("invalid memory version: %w", err)
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	previous := memoryEntriesByIDsForStore(runtime.Store, id)
	if !desktopMemoryMutationsAllowed(previous, []string{id}) {
		return fmt.Errorf("memory not found in desktop scope")
	}
	if !previous[0].UpdatedAt.Equal(expectedAt) {
		return fmt.Errorf("memory changed since it was opened; reload and retry")
	}
	applied, err := runtime.Store.UpdateManualMemoryIfUnchanged(id, content, memory.Category(category), tags, previous[0])
	if err != nil {
		return err
	}
	if !applied {
		return fmt.Errorf("memory changed during save; reload and retry")
	}
	return nil
}

// DeleteMemory removes the memory entry with the given ID (Wails binding).
func (a *App) DeleteMemory(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "delete", "id": id}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	previous := memoryEntriesByIDsForStore(runtime.Store, id)
	if !desktopMemoryMutationsAllowed(previous, []string{id}) {
		return fmt.Errorf("memory not found in desktop scope")
	}
	out := memory.HandleTool(runtime.Store, map[string]interface{}{
		"action": "delete",
		"id":     id,
	}, memory.ToolOptions{})
	if strings.HasPrefix(out, "delete memory failed:") || strings.HasPrefix(out, "missing ") {
		return fmt.Errorf("%s", out)
	}
	return nil
}

// DeleteMemories removes several memory entries in one durable mutation. The
// mutation updates the in-memory store before returning, so subsequent memory
// recall no longer sees the deleted content immediately.
func (a *App) DeleteMemories(ids []string) (int, error) {
	seen := make(map[string]struct{}, len(ids))
	deleteIDs := make([]string, 0, len(ids))
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		deleteIDs = append(deleteIDs, id)
	}
	if len(deleteIDs) == 0 {
		return 0, fmt.Errorf("at least one memory id is required")
	}
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "delete", "ids": deleteIDs}); err != nil {
		return 0, err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return 0, fmt.Errorf("memory store not initialized")
	}
	previous := memoryEntriesByIDsForStore(runtime.Store, deleteIDs...)
	if !desktopMemoryMutationsAllowed(previous, deleteIDs) {
		return 0, fmt.Errorf("memory batch contains an entry outside desktop scope")
	}
	expected := make(map[string]memory.Entry, len(previous))
	for _, entry := range previous {
		expected[entry.ID] = entry
	}
	applied, err := runtime.Store.UpdateEntriesAndDeleteIDsIfUnchanged(nil, deleteIDs, expected)
	if err != nil {
		return 0, fmt.Errorf("delete memory batch failed: %w", err)
	}
	if !applied {
		return 0, fmt.Errorf("memory batch changed during deletion; retry")
	}
	return len(deleteIDs), nil
}

// CompressMemories runs dedup + LLM compression once and returns a summary (Wails binding).
func (a *App) CompressMemories() (*memory.CompressResult, error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "compress"}); err != nil {
		return nil, err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return nil, fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return nil, fmt.Errorf("memory maintenance not initialized")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	result, err := maintenance.Compress(ctx)
	a.refreshAgentMemorySnapshotsForStore(runtime.Store)
	a.emitEvent("memory:compressed", result)
	return result, err
}

// ListMemoryBackups returns all available memory backup snapshots (Wails binding).
func (a *App) ListMemoryBackups() ([]MemoryBackupInfo, error) {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return nil, fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return nil, fmt.Errorf("memory maintenance not initialized")
	}
	return maintenance.ListBackups()
}

// RestoreMemoryBackup replaces the current memory with the named backup and
// takes effect immediately (Wails binding).
func (a *App) RestoreMemoryBackup(backupName string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "restore_backup", "backup_name": backupName}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return fmt.Errorf("memory maintenance not initialized")
	}
	if err := maintenance.RestoreBackup(backupName); err != nil {
		return err
	}
	a.refreshAgentMemorySnapshotsForStore(runtime.Store)
	return nil
}

// DeleteMemoryBackup removes a backup file by name (Wails binding).
func (a *App) DeleteMemoryBackup(backupName string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "delete", "maintenance": "delete_backup", "backup_name": backupName}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return fmt.Errorf("memory maintenance not initialized")
	}
	return maintenance.DeleteBackup(backupName)
}

// SetAutoCompress enables or disables the background auto-compression service (Wails binding).
func (a *App) SetAutoCompress(enabled bool) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "set_auto_compress", "enabled": enabled}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return fmt.Errorf("memory maintenance not initialized")
	}
	pipeline := maintenance.Pipeline()
	if pipeline == nil {
		return fmt.Errorf("memory pipeline not initialized")
	}
	previous := pipeline.AutoCompressEnabled()
	previousConfig := previous
	if cfg, err := a.LoadConfig(); err == nil {
		previousConfig = cfg.MemoryAutoCompress
	}
	return runMemorySettingTransaction(
		func() error { pipeline.SetAutoCompressEnabled(enabled); return nil },
		func() error {
			return a.PatchConfig(func(cfg *corelib.AppConfig) {
				cfg.MemoryAutoCompress = enabled
			})
		},
		func() error {
			pipeline.SetAutoCompressEnabled(previous)
			return a.PatchConfig(func(cfg *corelib.AppConfig) {
				cfg.MemoryAutoCompress = previousConfig
			})
		},
	)
}

// GetAutoCompressStatus returns the current state of the auto-compression service (Wails binding).
func (a *App) GetAutoCompressStatus() MemoryCompressorStatus {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return MemoryCompressorStatus{}
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return MemoryCompressorStatus{}
	}
	status, err := maintenance.CompressorStatus()
	if err != nil {
		return MemoryCompressorStatus{}
	}
	if cfg, configErr := a.LoadConfig(); configErr == nil {
		status.Enabled = cfg.MemoryAutoCompress
	}
	return status
}

// IsMemoryCompressing returns whether a compression operation is currently in progress (Wails binding).
func (a *App) IsMemoryCompressing() bool {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return false
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return false
	}
	compressing, err := maintenance.IsCompressing()
	if err != nil {
		return false
	}
	return compressing
}

// GetMemoryHealth returns an aggregated health report of the memory system (Wails binding).
func (a *App) GetMemoryHealth() *memory.HealthReport {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return &memory.HealthReport{}
	}
	return runtime.Store.HealthReport()
}

// MemoryStatusData holds the structured memory status for the frontend pie chart.
type MemoryStatusData struct {
	TotalEntries          int                  `json:"total_entries"`
	MaxCapacity           int                  `json:"max_capacity"`
	CapacityPercent       float64              `json:"capacity_percent"`
	RecallableEntries     int                  `json:"recallable_entries"`
	TaskManagementEntries int                  `json:"task_management_entries,omitempty"`
	DormantEntries        int                  `json:"dormant_entries"`
	SupersededEntries     int                  `json:"superseded_entries"`
	InvalidEntries        int                  `json:"invalid_entries"`
	ArchivedEntries       int                  `json:"archived_entries"`
	StaleEntries          int                  `json:"stale_entries"`
	PinnedEntries         int                  `json:"pinned_entries"`
	EmbedderActive        bool                 `json:"embedder_active"`
	NoEmbedding           int                  `json:"no_embedding"`
	OldestEntry           string               `json:"oldest_entry,omitempty"`
	NewestEntry           string               `json:"newest_entry,omitempty"`
	Categories            []MemoryStatusCatRow `json:"categories"`
}

// MemoryStatusCatRow is one row in the category breakdown.
type MemoryStatusCatRow struct {
	Category string  `json:"category"`
	Count    int     `json:"count"`
	Percent  float64 `json:"percent"`
}

// GetMemoryStatus returns structured memory status data for the frontend
// pie chart and the /memory slash command (Wails binding).
func (a *App) GetMemoryStatus() *MemoryStatusData {
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return &MemoryStatusData{MaxCapacity: 2000, Categories: []MemoryStatusCatRow{}}
	}
	status := runtime.Store.StatusForHost()
	data := &MemoryStatusData{
		TotalEntries:          status.TotalEntries,
		MaxCapacity:           status.MaxCapacity,
		CapacityPercent:       status.CapacityPercent,
		RecallableEntries:     status.RecallableEntries,
		TaskManagementEntries: status.TaskManagementEntries,
		DormantEntries:        status.DormantEntries,
		SupersededEntries:     status.SupersededEntries,
		InvalidEntries:        status.InvalidEntries,
		ArchivedEntries:       status.ArchivedEntries,
		StaleEntries:          status.StaleEntries,
		PinnedEntries:         status.PinnedEntries,
		EmbedderActive:        status.EmbedderActive,
		NoEmbedding:           status.NoEmbedding,
		OldestEntry:           status.OldestEntry,
		NewestEntry:           status.NewestEntry,
	}
	for _, row := range status.Categories {
		data.Categories = append(data.Categories, MemoryStatusCatRow{
			Category: row.Category,
			Count:    row.Count,
			Percent:  row.Percent,
		})
	}
	// Sort by count descending for consistent display.
	sortCatRows(data.Categories)
	return data
}

func sortCatRows(rows []MemoryStatusCatRow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].Count > rows[j-1].Count; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

// Inference diagnostics payloads are owned by corelib/memory so GUI/TUI/server
// hosts share the same projection of the long-term-memory inference layer.
type InferenceDiagnosticsData = memory.InferenceDiagnosticsData
type InferenceDiagnosticsRule = memory.InferenceDiagnosticsRule
type InferenceDiagnosticsFact = memory.InferenceDiagnosticsFact

// GetInferenceDiagnostics returns multi-hop reasoning engine diagnostics (Wails binding).
func (a *App) GetInferenceDiagnostics() *InferenceDiagnosticsData {
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		return &InferenceDiagnosticsData{}
	}
	return a.memoryStore.InferenceDiagnosticsForHost()
}

// TestInference runs the inference engine on a query and returns derived facts (Wails binding).
func (a *App) TestInference(query string) []InferenceDiagnosticsFact {
	a.ensureInteractionInfra()
	if a.memoryStore == nil || query == "" {
		return nil
	}
	projectPath := ""
	if a.contextResolver != nil {
		projectPath, _ = a.contextResolver.ResolveProject()
	}
	return a.memoryStore.TestInferenceForHost(query, memory.InferenceOptions{
		ProjectPath:     projectPath,
		MaxDerived:      20,
		MinConfidence:   0.40,
		MaxVisitedFacts: 200,
	})
}

// GetMemoryMaxBackups returns the configured max backup retention count (Wails binding).
func (a *App) GetMemoryMaxBackups() int {
	cfg, err := a.LoadConfig()
	if err != nil || cfg.MemoryMaxBackups <= 0 {
		return memory.DefaultMaxBackups
	}
	if cfg.MemoryMaxBackups < memory.MinBackups {
		return memory.MinBackups
	}
	if cfg.MemoryMaxBackups > memory.MaxBackups {
		return memory.MaxBackups
	}
	return cfg.MemoryMaxBackups
}

// SetMemoryMaxBackups updates the max backup retention count and persists it (Wails binding).
func (a *App) SetMemoryMaxBackups(n int) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "set_max_backups", "max_backups": n}); err != nil {
		return err
	}
	if n < memory.MinBackups {
		n = memory.MinBackups
	}
	if n > memory.MaxBackups {
		n = memory.MaxBackups
	}
	previous := a.GetMemoryMaxBackups()
	a.ensureInteractionInfra()
	runtime, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtime == nil {
		return fmt.Errorf("memory store not initialized")
	}
	maintenance := a.memoryMaintenanceForRuntime(runtime)
	if maintenance == nil {
		return fmt.Errorf("memory maintenance not initialized")
	}
	return runMemorySettingTransaction(
		func() error { return maintenance.SetMaxBackups(n) },
		func() error {
			return a.PatchConfig(func(cfg *corelib.AppConfig) {
				cfg.MemoryMaxBackups = n
			})
		},
		func() error {
			if err := maintenance.SetMaxBackups(previous); err != nil {
				return err
			}
			return a.PatchConfig(func(cfg *corelib.AppConfig) {
				cfg.MemoryMaxBackups = previous
			})
		},
	)
}

func runMemorySettingTransaction(apply, persist, rollback func() error) error {
	if err := apply(); err != nil {
		return memorySettingRollbackError(err, rollback())
	}
	if err := persist(); err != nil {
		return memorySettingRollbackError(err, rollback())
	}
	return nil
}

func memorySettingRollbackError(err, rollbackErr error) error {
	if rollbackErr != nil {
		return fmt.Errorf("%w; rollback memory setting: %v", err, rollbackErr)
	}
	return err
}

// ListArchiveMemories returns archived (cold storage) entries filtered by category and keyword (Wails binding).
func (a *App) ListArchiveMemories(category, keyword string) []memory.Entry {
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		return nil
	}
	return a.memoryStore.ListArchive(memory.Category(category), keyword)
}

// RestoreArchiveMemory moves an archived entry back to active memory (Wails binding).
func (a *App) RestoreArchiveMemory(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "restore_archive", "id": id}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		return fmt.Errorf("memory store not initialized")
	}
	if err := a.memoryStore.RestoreFromArchive(id); err != nil {
		return err
	}
	// Restored archive content joins active prompt recall immediately.
	a.refreshActiveAgentMemorySnapshots()
	return nil
}

// PinMemory marks a memory entry as pinned (protected from eviction) (Wails binding).
func (a *App) PinMemory(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "pin", "id": id}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		return fmt.Errorf("memory store not initialized")
	}
	if err := a.memoryStore.PinEntry(id); err != nil {
		return err
	}
	a.refreshActiveAgentMemorySnapshots()
	return nil
}

// UnpinMemory removes the pinned flag from a memory entry (Wails binding).
func (a *App) UnpinMemory(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("memory", map[string]interface{}{"action": "save", "maintenance": "unpin", "id": id}); err != nil {
		return err
	}
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		return fmt.Errorf("memory store not initialized")
	}
	if err := a.memoryStore.UnpinEntry(id); err != nil {
		return err
	}
	a.refreshActiveAgentMemorySnapshots()
	return nil
}

// ---------------------------------------------------------------------------
// Session history Wails bindings (SQLite FTS5 full-text search)
// ---------------------------------------------------------------------------

// ensureSessionStore lazily initializes the session search store.
func (a *App) ensureSessionStore() {
	if a == nil {
		return
	}
	a.sessionSearchStoreMu.Lock()
	defer a.sessionSearchStoreMu.Unlock()
	if a.sessionSearchStore != nil {
		return
	}
	store, err := session.NewStore(a.sessionSearchDBPath())
	if err != nil {
		log.Printf("[session_history] failed to open store: %v", err)
		return
	}
	a.sessionSearchStore = store
}

func (a *App) acquireSessionStore() (*session.Store, func()) {
	if a == nil {
		return nil, func() {}
	}
	a.sessionSearchStoreMu.RLock()
	if a.sessionSearchStore != nil {
		return a.sessionSearchStore, a.sessionSearchStoreMu.RUnlock
	}
	a.sessionSearchStoreMu.RUnlock()
	a.ensureSessionStore()
	a.sessionSearchStoreMu.RLock()
	if a.sessionSearchStore == nil {
		a.sessionSearchStoreMu.RUnlock()
		return nil, func() {}
	}
	return a.sessionSearchStore, a.sessionSearchStoreMu.RUnlock
}

func (a *App) closeSessionStore() {
	if a == nil {
		return
	}
	a.sessionSearchStoreMu.Lock()
	defer a.sessionSearchStoreMu.Unlock()
	if a.sessionSearchStore != nil {
		_ = a.sessionSearchStore.Close()
		a.sessionSearchStore = nil
	}
}

// ListSessionHistory returns the most recent session summaries (Wails binding).
func (a *App) ListSessionHistory(limit int) ([]session.SessionSummary, error) {
	store, release := a.acquireSessionStore()
	defer release()
	if store == nil {
		return nil, fmt.Errorf("session store not initialized")
	}
	return store.ListRecent(limit)
}

// SearchSessionHistory performs FTS5 full-text search across session transcripts (Wails binding).
func (a *App) SearchSessionHistory(query string, maxResults int) ([]session.SearchResult, error) {
	store, release := a.acquireSessionStore()
	defer release()
	if store == nil {
		return nil, fmt.Errorf("session store not initialized")
	}
	return store.Search(query, maxResults)
}

// GetSessionFullText returns the full transcript for a session ID (Wails binding).
func (a *App) GetSessionFullText(sessionID string) (string, error) {
	store, release := a.acquireSessionStore()
	defer release()
	if store == nil {
		return "", fmt.Errorf("session store not initialized")
	}
	return store.GetFullText(sessionID)
}

// DeleteSession removes a session from the history (Wails binding).
func (a *App) DeleteSession(sessionID string) error {
	store, release := a.acquireSessionStore()
	defer release()
	if store == nil {
		return fmt.Errorf("session store not initialized")
	}
	return store.Delete(sessionID)
}

// GetSessionCount returns the total number of stored sessions (Wails binding).
func (a *App) GetSessionCount() (int, error) {
	store, release := a.acquireSessionStore()
	defer release()
	if store == nil {
		return 0, fmt.Errorf("session store not initialized")
	}
	return store.Count()
}

// getOrCreateMemoryMaintenance returns the singleton corelib memory maintenance facade,
// creating it if needed.
func (a *App) getOrCreateMemoryMaintenance() *memory.Maintenance {
	if a == nil || a.memoryStore == nil {
		return nil
	}
	_ = a.getOrCreateCompressor()
	return a.memoryMaintenance
}

// getOrCreateCompressor returns the singleton MemoryCompressor, creating it if needed.
func (a *App) getOrCreateCompressor() *MemoryCompressor {
	if a == nil || a.memoryStore == nil {
		return nil
	}
	a.compressorMu.Lock()
	needsCreate := a.memoryCompressor == nil || a.memoryMaintenance == nil
	oldCompressor := a.memoryCompressor
	a.compressorMu.Unlock()

	if needsCreate {
		compressor := a.newMemoryCompressor(a.memoryStore)
		a.compressorMu.Lock()
		a.memoryCompressor = compressor
		a.compressorMu.Unlock()
		if oldCompressor != nil && oldCompressor != compressor {
			oldCompressor.Stop()
		}
	}

	a.compressorMu.Lock()
	defer a.compressorMu.Unlock()
	return a.memoryCompressor
}

// ---------------------------------------------------------------------------
// Session template Wails bindings
// ---------------------------------------------------------------------------

// ListTemplates returns all session templates (Wails binding).
func (a *App) ListTemplates() []remote.SessionTemplate {
	a.ensureTemplateManager()
	if a.templateManager == nil {
		return nil
	}
	return a.templateManager.List()
}

// CreateTemplate creates a new session template (Wails binding).
func (a *App) CreateTemplate(name, tool, projectPath, modelConfig string, yoloMode bool) error {
	projectPath = normalizeProjectSessionPath(projectPath)
	policyOwnerID := a.defaultManualPolicyOwnerID()
	if projectPath != "" {
		policyOwnerID = projectSessionOwnerID(projectPath)
	}
	if err := a.ensureWorkflowAllowsRemoteToolCallForOwner(policyOwnerID, remoteTemplatePolicyToolName, map[string]interface{}{"action": "create_template", "name": name, "tool": tool, "project_path": projectPath}); err != nil {
		return err
	}
	a.ensureTemplateManager()
	if a.templateManager == nil {
		return fmt.Errorf("template manager not initialized")
	}
	return a.templateManager.Create(remote.SessionTemplate{
		Name:        name,
		Tool:        tool,
		ProjectPath: projectPath,
		ModelConfig: modelConfig,
		YoloMode:    yoloMode,
	})
}

// DeleteTemplate removes the session template with the given name (Wails binding).
func (a *App) DeleteTemplate(name string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall(remoteTemplatePolicyToolName, map[string]interface{}{"action": "delete_template", "name": name}); err != nil {
		return err
	}
	a.ensureTemplateManager()
	if a.templateManager == nil {
		return fmt.Errorf("template manager not initialized")
	}
	return a.templateManager.Delete(name)
}

// ---------------------------------------------------------------------------
// Configuration management Wails bindings
// ---------------------------------------------------------------------------

// GetConfigSchema returns the configuration schema as JSON (Wails binding).
func (a *App) GetConfigSchema() (string, error) {
	a.ensureRemoteInfra()
	if a.configManager == nil {
		return "", fmt.Errorf("config manager not initialized")
	}
	return a.configManager.SchemaJSON()
}

// UpdateConfigBinding modifies a single configuration key and returns the old value (Wails binding).
func (a *App) UpdateConfigBinding(section, key, value string) (string, error) {
	a.ensureRemoteInfra()
	if a.configManager == nil {
		return "", fmt.Errorf("config manager not initialized")
	}
	return a.configManager.UpdateConfig(section, key, value)
}

// ---------------------------------------------------------------------------
// Scheduled task Wails bindings
// ---------------------------------------------------------------------------

// ListScheduledTasks returns this computer's own scheduled tasks.
// A desktop bot's timer lives on the server clock. Rows left here by an
// older build are not plan tasks, so they stay out of this list.
func (a *App) ListScheduledTasks() []scheduler.ScheduledTask {
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return nil
	}
	return localPlanTasks(a.scheduledTaskManager.List())
}

// CountVisibleScheduledTasks is the sidebar badge: local plan rows that are
// not expired. It does not copy prompts or delivery. Desktop bot timers stay
// out, matching ListScheduledTasks.
func (a *App) CountVisibleScheduledTasks() int {
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return 0
	}
	return a.scheduledTaskManager.CountMatching(visibleLocalPlanTask)
}

// ListScheduledTaskRunStates returns the IDs of tasks with a live execution
// lease (in-flight run or external hold) — exactly the IDs TriggerNow
// rejects with "is already running". The UI disables the run button for them.
func (a *App) ListScheduledTaskRunStates() []string {
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return nil
	}
	return a.scheduledTaskManager.RunningIDs()
}

func localPlanTasks(tasks []scheduler.ScheduledTask) []scheduler.ScheduledTask {
	out := make([]scheduler.ScheduledTask, 0, len(tasks))
	for _, task := range tasks {
		if strings.TrimSpace(task.DesktopBotID) != "" {
			continue
		}
		out = append(out, task)
	}
	return out
}

func visibleLocalPlanTask(task *scheduler.ScheduledTask) bool {
	if task == nil || strings.TrimSpace(task.DesktopBotID) != "" {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(task.Status), "expired")
}

// CreateScheduledTask creates a new scheduled task (Wails binding).
func (a *App) CreateScheduledTask(name, action string, hour, minute, dayOfWeek, dayOfMonth, intervalMinutes int, startDate, endDate, taskType string) (string, error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "request": action, "task_name": name}); err != nil {
		return "", err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return "", fmt.Errorf("scheduled task manager not initialized")
	}
	id, err := a.scheduledTaskManager.Add(scheduler.ScheduledTask{
		Name:            name,
		Action:          action,
		Hour:            hour,
		Minute:          minute,
		DayOfWeek:       dayOfWeek,
		DayOfMonth:      dayOfMonth,
		IntervalMinutes: intervalMinutes,
		StartDate:       startDate,
		EndDate:         endDate,
		TaskType:        taskType,
	})
	if err != nil {
		return "", err
	}
	a.bubaoProfileRefreshAfterScheduleChange()
	return id, nil
}

// UpdateScheduledTask modifies a scheduled task (Wails binding).
func (a *App) UpdateScheduledTask(id string, fields map[string]interface{}) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "task_id": id, "fields": fields}); err != nil {
		return err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return fmt.Errorf("scheduled task manager not initialized")
	}
	if err := a.scheduledTaskManager.Update(id, fields); err != nil {
		return err
	}
	a.bubaoProfileRefreshAfterScheduleChange()
	return nil
}

// DeleteScheduledTask removes a scheduled task by ID (Wails binding).
func (a *App) DeleteScheduledTask(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "task_id": strings.TrimSpace(id), "action": "delete"}); err != nil {
		return err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return fmt.Errorf("scheduled task manager not initialized")
	}
	if err := a.scheduledTaskManager.Delete(id); err != nil {
		return err
	}
	a.bubaoProfileRefreshAfterScheduleChange()
	return nil
}

// PauseScheduledTask pauses a scheduled task (Wails binding).
func (a *App) PauseScheduledTask(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "task_id": strings.TrimSpace(id), "action": "pause"}); err != nil {
		return err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return fmt.Errorf("scheduled task manager not initialized")
	}
	if err := a.scheduledTaskManager.Pause(id); err != nil {
		return err
	}
	a.bubaoProfileRefreshAfterScheduleChange()
	return nil
}

// ResumeScheduledTask resumes a paused scheduled task (Wails binding).
func (a *App) ResumeScheduledTask(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "task_id": strings.TrimSpace(id), "action": "resume"}); err != nil {
		return err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return fmt.Errorf("scheduled task manager not initialized")
	}
	if err := a.scheduledTaskManager.Resume(id); err != nil {
		return err
	}
	a.bubaoProfileRefreshAfterScheduleChange()
	return nil
}

// TriggerScheduledTask immediately runs a scheduled task (Wails binding).
func (a *App) TriggerScheduledTask(id string) error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("delegate_task", map[string]interface{}{"agent": "scheduled_task", "task_id": strings.TrimSpace(id)}); err != nil {
		return err
	}
	a.ensureScheduledTaskManager()
	if a.scheduledTaskManager == nil {
		return fmt.Errorf("scheduled task manager not initialized")
	}
	return a.scheduledTaskManager.TriggerNow(id)
}

// ---------------------------------------------------------------------------
// AI Assistant Wails bindings
// ---------------------------------------------------------------------------

// IsAIAssistantReady returns true when the AI assistant backend is fully
// initialized and ready to handle messages without further chat-path setup.
func (a *App) IsAIAssistantReady() bool {
	hubClient := a.hubClient()
	if hubClient == nil {
		if !a.warmupDone.Load() {
			return false
		}
		hubClient = a.ensureHubClient()
		if hubClient == nil {
			return false
		}
	}
	if !a.warmupDone.Load() {
		return false
	}
	return hubClient.imHandler != nil && a.interactionInfraReady()
}

// IsAIAssistantSessionTurnActive reports whether the backend still runs a
// live agent loop for the session. The frontend's response-activity watchdog
// calls it before declaring its no-response error: the watchdog fires only
// when no stream event reached the panel, and a silent window does not mean
// a dead turn — a starved renderer or a stalled event bridge produces the
// same silence while the loop keeps working (the 2026-12-21 report showed a
// coding loop iterating for two hours under the error bubble). Fail-closed
// to "not active": a session this handler never saw cannot keep a round
// open, so the watchdog behaves exactly as before.
func (a *App) IsAIAssistantSessionTurnActive(sessionKey string) bool {
	if a == nil {
		return false
	}
	var handler *IMMessageHandler
	if hubClient := a.hubClient(); hubClient != nil && hubClient.imHandler != nil {
		handler = hubClient.imHandler
	} else {
		handler = a.imHandler
	}
	if handler == nil {
		return false
	}
	userID := strings.TrimSpace(sessionKey)
	if userID == "" {
		return false
	}
	if handler.hasActiveLoopForUser(userID) {
		return true
	}
	// The panel stores normalized keys (forward slashes); task owners arrive
	// as Windows paths. A missed raw lookup retries the other separator
	// before giving up — the registry keys by whichever form the turn was
	// registered under, and the probe must not depend on who normalized.
	if swapped := strings.ReplaceAll(userID, "/", "\\"); swapped != userID {
		return handler.hasActiveLoopForUser(swapped)
	}
	if swapped := strings.ReplaceAll(userID, "\\", "/"); swapped != userID {
		return handler.hasActiveLoopForUser(swapped)
	}
	return false
}

// GetAIAssistantInitStatus returns a human-readable initialization status
// string for the frontend to display during startup.
func (a *App) GetAIAssistantInitStatus() string {
	hubClient := a.hubClient()
	if hubClient == nil {
		// No Hub client yet. If warmup is done (markAIAssistantReady was called)
		// the system should still be usable in local/degraded mode. Create the
		// in-memory client/IM handler on demand instead of leaving the UI in a
		// forever-spinning "loading" state when machine credentials were cleared.
		if a.warmupDone.Load() {
			hubClient = a.ensureHubClient()
			if hubClient != nil && hubClient.imHandler != nil && a.interactionInfraReady() {
				return "ready"
			}
			return "degraded"
		}
		if a.interactionInfraReady() {
			return "loading"
		}
		return "connecting"
	}
	if !a.warmupDone.Load() {
		return "warming"
	}
	if hubClient.imHandler == nil || !a.interactionInfraReady() {
		return "loading"
	}
	return "ready"
}

func (a *App) GetAIAssistantTrace(runID string) (*AIAssistantTraceView, error) {
	a.ensureInteractionInfra()
	a.ensureAITrace()
	if a.aiTrace == nil {
		return nil, fmt.Errorf("AI trace service not initialized")
	}
	view, ok := a.aiTrace.GetTrace(runID)
	if !ok {
		return nil, fmt.Errorf("trace not found: %s", runID)
	}
	return &view, nil
}

type AIAssistantSendRequest struct {
	Text                        string                      `json:"text"`
	RequestID                   string                      `json:"request_id,omitempty"`
	RecentMessages              []AIAssistantContextMessage `json:"recent_messages,omitempty"`
	MCPResources                []AIAssistantMCPResourceRef `json:"mcp_resources,omitempty"`
	ResumeSlotID                string                      `json:"resume_slot_id,omitempty"`
	StartNewTask                bool                        `json:"start_new_task,omitempty"`
	DismissSlotID               string                      `json:"dismiss_slot_id,omitempty"`
	Lang                        string                      `json:"lang,omitempty"`
	ResumeSessionID             string                      `json:"resume_session_id,omitempty"`
	DismissRecoverableSessionID string                      `json:"dismiss_recoverable_session_id,omitempty"`
	UIAction                    bool                        `json:"ui_action,omitempty"`
	// HostAuthored marks a row whose words are the host's. A card action
	// already says so with ui_action; this field carries the commands the
	// host sends on the person's behalf without the UI-action signal (a
	// plan-gate /plan approve).
	HostAuthored   bool   `json:"host_authored,omitempty"`
	ProjectPath    string `json:"project_path,omitempty"`
	SessionOwnerID string `json:"-"`
	ExpertID       string `json:"expert_id,omitempty"`
	EventScopeID   string `json:"event_scope_id,omitempty"`
	IMPlatform     string `json:"im_platform,omitempty"`
	IMTargetUID    string `json:"im_target_uid,omitempty"`
	IMTaskTitle    string `json:"im_task_title,omitempty"`
	IMIsGroup      bool   `json:"im_is_group,omitempty"`
	// NoWorkflowInterception is set by the welcome-page wizard when the draft
	// workflow = "none": the first message must skip workflow semantic
	// interception/starts. Additive — absent/zero keeps the current behavior.
	NoWorkflowInterception bool `json:"no_workflow_interception,omitempty"`
	// RemoteControl is set only by the desktop that is being controlled.
	// The message must run as that task, not as a local slash command or an
	// open task-panel action.
	RemoteControl bool `json:"-"`
	// PromptProfile selects which host adapter is calling the shared assistant.
	// Empty keeps the ACP programming path. "mcp" is the inbound MCP host.
	PromptProfile string `json:"-"`
	// TaskMode is the inbound MCP task mode. Explicit "chat" stays on the
	// shared assistant path. Empty keeps the workspace-mutation heuristic.
	TaskMode string `json:"-"`
	// HostRawText keeps an MCP follow-up or button command as typed. The
	// workspace preamble would hide slash commands and confirmation actions.
	HostRawText bool `json:"-"`
	// BackendDisplayText marks a turn the backend started for a GUI feature
	// (for example a desktopd deploy). The round is announced with this user
	// row text, since the panel never sent the request.
	BackendDisplayText string `json:"-"`
	// OnDone runs once with the final response of this turn.
	OnDone func(*IMAgentResponse) `json:"-"`
	// GitHubRepoMaint marks the automatic start of a repository maintenance
	// task. Follow-up answers in that task leave it false.
	GitHubRepoMaint bool `json:"-"`
}

type AIAssistantContextMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func sanitizeAIAssistantClientHistory(messages []AIAssistantContextMessage) []agent.ConversationEntry {
	if len(messages) == 0 {
		return nil
	}
	const maxClientHistoryMessages = 80
	start := 0
	if len(messages) > maxClientHistoryMessages {
		start = len(messages) - maxClientHistoryMessages
	}
	entries := make([]agent.ConversationEntry, 0, len(messages)-start)
	for _, msg := range messages[start:] {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		entries = append(entries, agent.ConversationEntry{Role: role, Content: content})
	}
	return agent.DeduplicateAdjacentAssistantEntries(entries)
}

func conversationTextSuffixMatches(shorter, longer []agent.ConversationEntry) bool {
	if len(shorter) == 0 {
		return true
	}
	if len(shorter) > len(longer) {
		return false
	}
	offset := len(longer) - len(shorter)
	for i := range shorter {
		left := shorter[i]
		right := longer[offset+i]
		if strings.TrimSpace(left.Role) != strings.TrimSpace(right.Role) {
			return false
		}
		leftText, leftOK := left.Content.(string)
		rightText, rightOK := right.Content.(string)
		if !leftOK || !rightOK {
			return false
		}
		if strings.TrimSpace(leftText) != strings.TrimSpace(rightText) {
			return false
		}
	}
	return true
}

func (a *App) reconcileAIAssistantClientHistory(handler *IMMessageHandler, userID string, clientMessages []AIAssistantContextMessage) {
	if handler == nil || handler.memory == nil || len(clientMessages) == 0 {
		return
	}
	clientEntries := sanitizeAIAssistantClientHistory(clientMessages)
	if len(clientEntries) == 0 {
		return
	}
	existing := handler.memory.Load(userID)
	if len(existing) >= len(clientEntries) {
		return
	}
	if !conversationTextSuffixMatches(existing, clientEntries) {
		log.Printf("[AI assistant] client history reconciliation skipped: backendLen=%d clientLen=%d suffix=false", len(existing), len(clientEntries))
		return
	}
	handler.memory.Save(userID, clientEntries)
	log.Printf("[AI assistant] reconciled desktop conversation history from client transcript: %d->%d", len(existing), len(clientEntries))
}

// shouldReconcileAIAssistantClientHistory limits client-side history recovery to
// ordinary typed messages in the local session. Project and expert histories
// have their own durable owners, so they must never be seeded from a browser
// transcript that could have been captured while another tab was active.
// Recovery and card actions also use durable server-side state and must not
// reconcile a client transcript.
func shouldReconcileAIAssistantClientHistory(req AIAssistantSendRequest, userID string) bool {
	if strings.TrimSpace(userID) != desktopUserID {
		return false
	}
	if req.UIAction || req.StartNewTask {
		return false
	}
	return strings.TrimSpace(req.ResumeSlotID) == "" &&
		strings.TrimSpace(req.DismissSlotID) == "" &&
		strings.TrimSpace(req.ResumeSessionID) == "" &&
		strings.TrimSpace(req.DismissRecoverableSessionID) == ""
}

type AIAssistantBackgroundTaskRequest struct {
	Text            string `json:"text"`
	ProjectPath     string `json:"project_path,omitempty"`
	ForceBackground bool   `json:"force_background,omitempty"`
}

type AIAssistantBackgroundTaskResult struct {
	Accepted  bool   `json:"accepted"`
	Mode      string `json:"mode"`
	SessionID string `json:"session_id,omitempty"`
	JobID     string `json:"job_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

type AIAssistantStreamEvent struct {
	RequestID    string `json:"request_id,omitempty"`
	Text         string `json:"text,omitempty"`
	SessionKey   string `json:"session_key,omitempty"` // userID for per-tab event routing
	DisplayText  string `json:"display_text,omitempty"`
	EventScopeID string `json:"event_scope_id,omitempty"`
	// Sequence is monotonic within one foreground request. The UI uses it to
	// retain the exact thought/tool arrival order when transports batch events.
	Sequence uint64 `json:"sequence,omitempty"`
	// Deltas holds the original per-delta strings when Text joins two or more
	// of them. The desktop UI runs each piece through the same normalizer it
	// uses for a live token. A one-delta payload leaves this empty so a real
	// snapshot still trims. Text stays the join for callers that concatenate.
	Deltas []string `json:"deltas,omitempty"`
	// Context usage is the latest single model request, never a session sum.
	ContextUsedTokens     int  `json:"context_used_tokens,omitempty"`
	ContextMaxTokens      int  `json:"context_max_tokens,omitempty"`
	ContextUsageEstimated bool `json:"context_usage_estimated,omitempty"`
	// ContextBreakdown is the host's estimated split of the same outbound
	// request by content class. The buckets need not sum to
	// ContextUsedTokens (the provider tokenizer decides that number); the UI
	// shows the gap as 其他. Nil keeps the card totals-only.
	ContextBreakdown *AIAssistantContextBreakdown `json:"context_breakdown,omitempty"`
	// ContextCacheHitRate is cached/total input of the latest provider sample
	// (0..1). Zero means no provider sample reported a cached leg yet.
	ContextCacheHitRate float64 `json:"context_cache_hit_rate,omitempty"`
	// Background marks a round this process started for a task the user left
	// running in the background (布宝's workbench created or commanded a task).
	// The UI must not open or activate that task's tab for it; tokens stay off
	// the visible transcript unless the task's own tab is already active.
	Background bool `json:"background,omitempty"`
}

// AIAssistantContextBreakdown carries the context-capacity card's bucket
// estimates for one outbound model request. All values are estimated tokens.
type AIAssistantContextBreakdown struct {
	SystemPromptTokens int `json:"system_prompt_tokens,omitempty"`
	MessagesTokens     int `json:"messages_tokens,omitempty"`
	BuiltinToolTokens  int `json:"builtin_tool_tokens,omitempty"`
	MCPToolTokens      int `json:"mcp_tool_tokens,omitempty"`
	SkillToolTokens    int `json:"skill_tool_tokens,omitempty"`
}

// assistantTokenCoalesceWindow merges a same-lane token run onto one Wails
// event. Progress, round, and stream-done events flush immediately, so the
// window only delays a pure token run.
const assistantTokenCoalesceWindow = 20 * time.Millisecond

type aiAssistantStreamEventEmitter struct {
	app        *App
	requestID  string
	sessionKey string
	sequence   atomic.Uint64

	mu             sync.Mutex
	sendMu         sync.Mutex
	pending        []string
	flushTimer     *time.Timer
	coalesceWindow time.Duration
	emitFn         func(name string, event AIAssistantStreamEvent)
	// beforeDeliver runs after a drained token batch is taken and before it is
	// sent. Nil in production. Tests block here. The call sits inside sendMu so
	// a concurrent stream-done or response cannot pass the batch.
	beforeDeliver func()
}

func (e *aiAssistantStreamEventEmitter) tokenCoalesceWindow() time.Duration {
	if e != nil && e.coalesceWindow > 0 {
		return e.coalesceWindow
	}
	return assistantTokenCoalesceWindow
}

func assistantTokenIsCoalescable(name, value string) bool {
	if name != "ai-assistant-token" || value == "" {
		return false
	}
	return !strings.HasPrefix(value, rejectedRoundContentToken)
}

type coalescedAssistantToken struct {
	Text string
	// Deltas is the original pieces when Text joins two or more of them.
	// A single delta leaves it nil so the UI still trims a real snapshot.
	Deltas []string
}

// coalesceAssistantTokenDeltas merges consecutive same-lane token deltas into
// one payload per run. Reasoning keeps a single leading \x01. A rejected-round
// marker stays its own payload so the UI can drop the draft.
func coalesceAssistantTokenDeltas(deltas []string) []coalescedAssistantToken {
	if len(deltas) == 0 {
		return nil
	}
	out := make([]coalescedAssistantToken, 0, 1)
	var b strings.Builder
	var pieces []string
	lane := ""
	flush := func() {
		if lane == "" {
			return
		}
		item := coalescedAssistantToken{Text: b.String()}
		if len(pieces) > 1 {
			item.Deltas = pieces
		}
		out = append(out, item)
		b.Reset()
		pieces = nil
		lane = ""
	}
	for _, delta := range deltas {
		if delta == "" {
			continue
		}
		if strings.HasPrefix(delta, rejectedRoundContentToken) {
			flush()
			out = append(out, coalescedAssistantToken{Text: delta})
			continue
		}
		marker, body := textutil.SplitVisibleStreamDelta(delta)
		if body == "" {
			continue
		}
		next := "content"
		piece := body
		if marker == "\x01" {
			next = "reasoning"
			piece = "\x01" + body
		}
		if lane != "" && lane != next {
			flush()
		}
		if next == "reasoning" && lane != "reasoning" {
			b.WriteString("\x01")
		}
		b.WriteString(body)
		pieces = append(pieces, piece)
		lane = next
	}
	flush()
	return out
}

func (e *aiAssistantStreamEventEmitter) emit(name, value string) {
	if e == nil || (e.app == nil && e.emitFn == nil) {
		return
	}
	if assistantTokenIsCoalescable(name, value) {
		e.mu.Lock()
		e.pending = append(e.pending, value)
		if e.flushTimer == nil {
			e.flushTimer = time.AfterFunc(e.tokenCoalesceWindow(), func() {
				e.flushTokens()
			})
		}
		e.mu.Unlock()
		return
	}
	// sendMu covers the drained batch and this control event together. The
	// timer goroutine cannot deliver an already-taken batch after stream-done,
	// progress, or the caller that flushes before the final response.
	e.sendMu.Lock()
	e.deliverPendingLocked()
	e.deliver(name, e.payload(value))
	e.sendMu.Unlock()
}

// flushTokens emits one payload per pending lane run. Stream-done, new-round,
// and progress call this before their own event so the latest text lands first.
// It does not return while a drained batch is still unsent.
func (e *aiAssistantStreamEventEmitter) flushTokens() {
	if e == nil {
		return
	}
	e.sendMu.Lock()
	e.deliverPendingLocked()
	e.sendMu.Unlock()
}

// deliverPendingLocked drains and sends the token batch. The caller holds sendMu.
// Lock order is sendMu then mu.
func (e *aiAssistantStreamEventEmitter) deliverPendingLocked() {
	e.mu.Lock()
	events := e.drainPendingLocked()
	e.mu.Unlock()
	if len(events) == 0 {
		return
	}
	if e.beforeDeliver != nil {
		e.beforeDeliver()
	}
	for i := range events {
		e.deliver("ai-assistant-token", events[i])
	}
}

func (e *aiAssistantStreamEventEmitter) drainPendingLocked() []AIAssistantStreamEvent {
	if e.flushTimer != nil {
		e.flushTimer.Stop()
		e.flushTimer = nil
	}
	if len(e.pending) == 0 {
		return nil
	}
	payloads := coalesceAssistantTokenDeltas(e.pending)
	e.pending = nil
	if len(payloads) == 0 {
		return nil
	}
	events := make([]AIAssistantStreamEvent, 0, len(payloads))
	for _, item := range payloads {
		if item.Text == "" {
			continue
		}
		event := e.payload(item.Text)
		if len(item.Deltas) > 1 {
			event.Deltas = append([]string(nil), item.Deltas...)
		}
		events = append(events, event)
	}
	return events
}

func (e *aiAssistantStreamEventEmitter) deliver(name string, event AIAssistantStreamEvent) {
	if e.emitFn != nil {
		e.emitFn(name, event)
		return
	}
	if e.app == nil {
		return
	}
	// The shared transport fans out to the local panel and to remote-control
	// watchers. Emitting through emitEvent directly used to skip the mirror,
	// so a watched turn only ever produced round_started and response.
	e.app.emitAIAssistantStreamEvent(name, event)
}

func newAIAssistantStreamEventEmitter(app *App, requestID, sessionKey string) *aiAssistantStreamEventEmitter {
	return &aiAssistantStreamEventEmitter{app: app, requestID: requestID, sessionKey: sessionKey}
}

func (e *aiAssistantStreamEventEmitter) payload(value string) AIAssistantStreamEvent {
	if e == nil {
		return AIAssistantStreamEvent{Text: value}
	}
	return AIAssistantStreamEvent{
		RequestID:  e.requestID,
		Text:       value,
		SessionKey: e.sessionKey,
		Sequence:   e.sequence.Add(1),
	}
}

const (
	aiAssistantSnapshotDedupMinRunes   = 16
	aiAssistantSnapshotOverlapMinRunes = 24
)

// streamTrimRuneCounts tracks rune counts of a growing lane without rescanning
// the accumulated text on every token. It mirrors strings.TrimSpace: trimmed is
// the rune count after stripping leading and trailing Unicode whitespace.
type streamTrimRuneCounts struct {
	total         int
	leadingSpace  int
	trailingSpace int
	nonSpaceSeen  bool
}

func (c *streamTrimRuneCounts) append(text string) {
	if text == "" {
		return
	}
	for _, r := range text {
		c.total++
		if !c.nonSpaceSeen {
			if unicode.IsSpace(r) {
				c.leadingSpace++
				continue
			}
			c.nonSpaceSeen = true
			c.trailingSpace = 0
			continue
		}
		if unicode.IsSpace(r) {
			c.trailingSpace++
		} else {
			c.trailingSpace = 0
		}
	}
}

func (c *streamTrimRuneCounts) trimmed() int {
	if !c.nonSpaceSeen {
		return 0
	}
	trimmed := c.total - c.leadingSpace - c.trailingSpace
	if trimmed < 0 {
		return 0
	}
	return trimmed
}

func countStreamTrimRunes(text string) (total, trimmed int) {
	var counts streamTrimRuneCounts
	counts.append(text)
	return counts.total, counts.trimmed()
}

type aiAssistantStreamDeltaNormalizer struct {
	content               string
	reasoning             string
	contentSnapshotMode   bool
	reasoningSnapshotMode bool
	// Append builders avoid re-copying the entire accumulated lane for every
	// token (string += is O(accumulated length) per token). content/reasoning
	// remain zero-copy views of the builders so struct readers see current text.
	contentBuf      strings.Builder
	reasoningBuf    strings.Builder
	contentCounts   streamTrimRuneCounts
	reasoningCounts streamTrimRuneCounts
}

func (n *aiAssistantStreamDeltaNormalizer) Reset() {
	n.content = ""
	n.reasoning = ""
	n.contentBuf.Reset()
	n.reasoningBuf.Reset()
	n.contentCounts = streamTrimRuneCounts{}
	n.reasoningCounts = streamTrimRuneCounts{}
	n.contentSnapshotMode = false
	n.reasoningSnapshotMode = false
}

func (n *aiAssistantStreamDeltaNormalizer) appendContent(next string) {
	n.contentBuf.WriteString(next)
	n.content = n.contentBuf.String()
	n.contentCounts.append(next)
}

func (n *aiAssistantStreamDeltaNormalizer) appendReasoning(next string) {
	n.reasoningBuf.WriteString(next)
	n.reasoning = n.reasoningBuf.String()
	n.reasoningCounts.append(next)
}

func (n *aiAssistantStreamDeltaNormalizer) Normalize(delta string) string {
	if delta == "" {
		return ""
	}
	// Any leading U+0002 is the rejected-round reset, including a suffix glued
	// to the marker. Splitting it would append that suffix as the next answer
	// and leave the forecast in the bubble.
	if strings.HasPrefix(delta, rejectedRoundContentToken) {
		n.content = ""
		n.contentBuf.Reset()
		n.contentCounts = streamTrimRuneCounts{}
		n.contentSnapshotMode = false
		body := textutil.SanitizeVisibleChatText(strings.TrimPrefix(delta, rejectedRoundContentToken))
		if body == "" {
			return rejectedRoundContentToken
		}
		return rejectedRoundContentToken + body
	}
	marker, body := textutil.SplitVisibleStreamDelta(delta)
	if marker == "\x01" {
		if body == "" {
			return ""
		}
		next, snapshotMode := normalizeAIAssistantStreamDeltaWithCounts(
			n.reasoning, body,
			n.reasoningCounts.total, n.reasoningCounts.trimmed(),
			n.reasoningSnapshotMode,
		)
		if next == "" {
			return ""
		}
		n.appendReasoning(next)
		n.reasoningSnapshotMode = n.reasoningSnapshotMode || snapshotMode
		return "\x01" + next
	}
	if body == "" {
		return ""
	}
	next, snapshotMode := normalizeAIAssistantStreamDeltaWithCounts(
		n.content, body,
		n.contentCounts.total, n.contentCounts.trimmed(),
		n.contentSnapshotMode,
	)
	if next == "" {
		return ""
	}
	n.appendContent(next)
	n.contentSnapshotMode = n.contentSnapshotMode || snapshotMode
	return next
}

func normalizeAIAssistantStreamDelta(existing, incoming string, snapshotMode bool) (string, bool) {
	_, existingTrimmed := countStreamTrimRunes(existing)
	return normalizeAIAssistantStreamDeltaWithCounts(existing, incoming, utf8.RuneCountInString(existing), existingTrimmed, snapshotMode)
}

// normalizeAIAssistantStreamDeltaWithCounts converts snapshot-style rebroadcasts
// into delta text. existingTotal/existingTrimmed let the streaming normalizer
// reuse its incremental rune counts instead of re-converting the entire
// accumulated lane to []rune on every token.
func normalizeAIAssistantStreamDeltaWithCounts(existing, incoming string, existingTotal, existingTrimmed int, snapshotMode bool) (string, bool) {
	if existing == "" || incoming == "" {
		return incoming, false
	}
	incomingTotal, incomingTrimmed := countStreamTrimRunes(incoming)
	if incoming == existing && incomingTrimmed >= aiAssistantSnapshotDedupMinRunes {
		if snapshotMode {
			return "", true
		}
		return incoming, false
	}
	if strings.HasPrefix(incoming, existing) && existingTrimmed >= aiAssistantSnapshotDedupMinRunes {
		return incoming[len(existing):], true
	}
	if strings.HasSuffix(existing, incoming) && incomingTrimmed >= aiAssistantSnapshotOverlapMinRunes {
		if snapshotMode {
			return "", true
		}
		return incoming, false
	}
	// The overlap loop compares runes, but only the last min(existing, incoming)
	// runes of existing can participate. Copy just that suffix instead of the
	// whole accumulated lane, and skip the loop entirely for short token deltas
	// that cannot reach the 24-rune threshold.
	maxOverlap := min(existingTotal, incomingTotal)
	if maxOverlap < aiAssistantSnapshotOverlapMinRunes {
		return incoming, false
	}
	tailBytes := streamSuffixBytesForRunes(existing, maxOverlap)
	existingTailRunes := []rune(existing[len(existing)-tailBytes:])
	incomingRunes := []rune(incoming)
	if len(existingTailRunes) < aiAssistantSnapshotOverlapMinRunes || len(incomingRunes) < aiAssistantSnapshotOverlapMinRunes {
		return incoming, false
	}
	overlapMax := min(len(existingTailRunes), len(incomingRunes))
	for overlap := overlapMax; overlap >= aiAssistantSnapshotOverlapMinRunes; overlap-- {
		if streamRunesEqual(existingTailRunes[len(existingTailRunes)-overlap:], incomingRunes[:overlap]) {
			return string(incomingRunes[overlap:]), true
		}
	}
	return incoming, false
}

// streamSuffixBytesForRunes returns the byte width of the last runeCount runes
// of s. It walks backwards from the end, so it does not allocate or scan the
// full string.
func streamSuffixBytesForRunes(s string, runeCount int) int {
	if runeCount <= 0 || s == "" {
		return 0
	}
	idx := len(s)
	for i := 0; i < runeCount && idx > 0; i++ {
		_, size := utf8.DecodeLastRuneInString(s[:idx])
		idx -= size
	}
	return len(s) - idx
}

func streamRunesEqual(left, right []rune) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// SendAIAssistantMessage handles a desktop AI assistant message (Wails binding).
func (a *App) SendAIAssistantMessage(req AIAssistantSendRequest) (*IMAgentResponse, error) {
	if !repoMaintTestTurnActive(req) {
		a.ensureInteractionInfra()
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, fmt.Errorf("message text is required")
	}
	rawProjectPath := strings.TrimSpace(req.ProjectPath)
	projectPath := normalizeProjectSessionPath(req.ProjectPath)
	req.ProjectPath = projectPath
	// A confirmed /startmenu task may intentionally begin with a slash (for
	// example an instruction asking the agent to explain or generate a command).
	// It must run through the normal task loop, not be consumed by a desktop
	// control/passthrough command handler.
	isStartMenuLaunch := strings.TrimSpace(req.IMPlatform) != "" && strings.TrimSpace(req.IMTargetUID) != ""
	if !isStartMenuLaunch && !req.RemoteControl && !req.GitHubRepoMaint {
		if resp, handled, err := a.handleAgentViewControlMessage(text); handled {
			normalizeArtifactResponseSource(resp)
			return resp, err
		}
		if resp, handled := a.TryHandlePassthroughSlashCommandWithSource(text, "desktop:ai-assistant"); handled {
			if resp != nil {
				requestID := strings.TrimSpace(req.RequestID)
				if requestID == "" {
					requestID = fmt.Sprintf("desktop-ai-%d", time.Now().UnixNano())
				}
				resp.RequestID = requestID
				normalizeArtifactResponseSource(resp)
			}
			return resp, nil
		}
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = fmt.Sprintf("desktop-ai-%d", time.Now().UnixNano())
	}
	if rawProjectPath != "" && rawProjectPath != projectPath {
		log.Printf("[AI assistant] normalized project path request_id=%s raw=%q normalized=%q", requestID, rawProjectPath, projectPath)
	}
	userID := desktopAIAssistantUserIDForProjectPath(projectPath)
	// A named expert is the persona for this turn. It does not replace the
	// task's session. Two tasks that call the same expert, including two
	// programming tasks in one directory, keep two sessions.
	// The task title is the instruction, not the expert's name. A launcher
	// row that still shows the expert is named here, on the first command.
	if projectPath != "" {
		if expertID := a.desktopTurnExpertID(req); expertID != "" {
			a.adoptExpertTaskInstructionTitle(projectPath, expertID, text)
		}
	}
	// The same task key can be sent again after its workspace changed. Drop a
	// binding that still points at a different task before this send restores one.
	if expertID := expertIDFromUserID(userID); expertID != "" {
		a.releaseStaleExpertTaskWorkspace(userID, projectPath, req.EventScopeID)
	}
	// event_scope_id is the concrete UI tab. Restore its optional private
	// directory before any downstream tool/prompt/workflow resolution.
	// An expert task must not inherit the directory the shared tab still has
	// from a different task of the same expert.
	if tabID := strings.TrimSpace(req.EventScopeID); tabID != "" {
		if projectPathFromExpertTaskUserID(userID) != "" {
			// Apply the tab directory before this send becomes the tab owner.
			// A directory published by another task of the same expert must not
			// be copied onto this one.
			a.applyExpertTabWorkingDir(tabID, userID, projectPath)
			a.expertTabSessionOwners.Store(tabID, userID)
		} else {
			if expertIDFromUserID(userID) != "" {
				a.expertTabSessionOwners.Store(tabID, userID)
			}
			a.bindAssistantTabWorkingDir(tabID, userID)
		}
	}
	if projectPath != "" {
		if maintDir, maintActive, maintErr := a.repoMaintSendWorkspace(userID, projectPath, req.GitHubRepoMaint); maintActive || maintErr != nil {
			if maintErr != nil {
				return nil, maintErr
			}
			if maintDir != "" && maintDir != projectPath {
				if err := a.ensureRecentTaskExecutionWorkingDir(projectPath, maintDir); err != nil {
					return nil, err
				}
			}
		} else {
			// The task record names a coding task's directory. The session cache
			// is a copy, so a stale desktop bind must not become the directory
			// this turn prepares. Chat and expert turns still prefer the cache.
			executionProjectPath := a.projectTurnExecutionDir(userID, projectPath, req.ExpertID)
			if executionProjectPath != projectPath {
				log.Printf("[AI assistant] route tab to working directory request_id=%s task_path=%q working_dir=%q", requestID, projectPath, executionProjectPath)
				if err := a.ensureRecentTaskExecutionWorkingDir(projectPath, executionProjectPath); err != nil {
					log.Printf("[AI assistant] reject tab working directory request_id=%s task_path=%q working_dir=%q err=%v", requestID, projectPath, executionProjectPath, err)
					return nil, err
				}
			}
			// Expert sessions are keyed by expert id, so the block above only
			// creates the workspace. Tools still inherit the desktop directory
			// unless this session is pointed at the same directory the preview reads.
			if strings.TrimSpace(req.ExpertID) != "" {
				a.bindExpertTaskWorkspace(userID, strings.TrimSpace(req.EventScopeID), projectPath)
			}
		}
	}
	if projectPath != "" && a.isProjectTaskClosed(projectPath) {
		log.Printf("[AI assistant] reject closed project request request_id=%s session_key=%q project_path=%q", requestID, userID, projectPath)
		a.cancelProjectTaskLoop(projectPath)
		return nil, fmt.Errorf("project task is closed: %s", projectPath)
	}

	// Cache the event_scope_id for this session so workflow events can include it.
	// Must be stored before any async path (hubClient==nil goroutine) to ensure
	// events emitted during the goroutine's execution carry the correct scope.
	if scopeID := strings.TrimSpace(req.EventScopeID); scopeID != "" {
		a.sessionEventScopeIDs.Store(userID, scopeID)
	}

	if req.GitHubRepoMaint || a.repoMaintOwnerActive(userID) {
		prev := req.OnDone
		auto := req.GitHubRepoMaint
		req.OnDone = func(resp *IMAgentResponse) {
			if prev != nil {
				prev(resp)
			}
			a.finishRepoMaintTurn(userID, auto, resp)
		}
	}
	if repoMaintTestTurnActive(req) {
		a.runAIAssistantMessageAsyncForUser(req, nil, requestID, text, userID)
		return &IMAgentResponse{RequestID: requestID, Deferred: true}, nil
	}

	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil, fmt.Errorf("AI assistant backend is unavailable")
	}
	log.Printf("[AI assistant] enqueue request request_id=%s session_key=%q project_path=%q text_len=%d", requestID, userID, projectPath, len(text))

	// All messages run in a background goroutine so the Wails IPC channel is
	// freed immediately. The final response is pushed via the
	// "ai-assistant-response" event. This prevents the WebView2 message loop
	// from being blocked during long-running agent loops.
	go a.runAIAssistantMessageAsyncForUser(req, hubClient, requestID, text, userID)

	return &IMAgentResponse{
		RequestID: requestID,
		Deferred:  true,
	}, nil
}

func (a *App) desktopBotAccountUserID() string {
	if id := a.configuredRemoteUserID(); id != "" {
		return id
	}
	if a == nil {
		return "local"
	}
	cfg, _ := a.LoadConfig()
	if email := strings.TrimSpace(cfg.RemoteEmail); email != "" {
		return email
	}
	return "local"
}

func desktopBotIdentity(owner, botID string) (userID, instanceID string, err error) {
	owner = strings.TrimSpace(owner)
	botID = strings.TrimSpace(botID)
	if owner == "" {
		owner = "local"
	}
	if strings.Contains(owner, ":") || strings.Contains(owner, "\x00") || len(owner) > 120 {
		return "", "", fmt.Errorf("desktop owner is invalid")
	}
	if botID == "" || len(botID) > 80 {
		return "", "", fmt.Errorf("bot id is required")
	}
	for _, r := range botID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return "", "", fmt.Errorf("bot id is invalid")
		}
	}
	return owner, botID, nil
}

// desktopBotLocalSessionKey isolates one instance's local conversation.
// The MaClawSrv user stays userID; this string is not another user.
func desktopBotLocalSessionKey(userID, instanceID string) string {
	return userID + ":" + instanceID
}

// desktopBotClientRequestID accepts the page's per-turn key when it is safe
// to use in durable maps and URL paths. Otherwise the backend mints the same
// shape older builds used.
func desktopBotClientRequestID(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if len(requestID) >= 12 && len(requestID) <= 120 && strings.HasPrefix(requestID, "desktop-bot-") {
		valid := true
		for _, r := range requestID {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
				continue
			}
			valid = false
			break
		}
		if valid {
			return requestID
		}
	}
	return fmt.Sprintf("desktop-bot-%d", time.Now().UnixNano())
}

// SendDesktopBotTask sends the command to that bot's MaClawSrv instance through Hub.
// The GUI does not run the agent. The instance drives the user's cloud desktop.
func (a *App) SendDesktopBotTask(botID, text, phase string) (*IMAgentResponse, error) {
	return a.SendDesktopBotTaskTo(botID, text, phase, "", "", "")
}

// SendDesktopBotTaskTo is SendDesktopBotTask with the srv conversation the
// person is following up in (or the bot id for a new, independent message).
// askRun, when set, is the run id of the plan-phase ask_user this message answers.
// requestID is the caller-generated turn key. The page chooses it before the
// admission starts so a reload during admission can still match the result.
func (a *App) SendDesktopBotTaskTo(botID, text, phase, continueSession, askRun, requestID string) (*IMAgentResponse, error) {
	if a == nil {
		return nil, fmt.Errorf("AI assistant backend is unavailable")
	}
	userID, instanceID, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return nil, err
	}
	sessionKey := desktopBotLocalSessionKey(userID, instanceID)
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("message text is required")
	}
	phase = strings.TrimSpace(phase)
	requestID = desktopBotClientRequestID(requestID)
	setDesktopContinueSession(requestID, continueSession)
	setDesktopAskRun(requestID, askRun)
	a.desktopBotOutboxSeed(botID, userID, requestID, text, phase)
	log.Printf("[desktop bot] enqueue request_id=%s user=%q instance=%q phase=%s text_len=%d", requestID, userID, instanceID, phase, len(text))
	botlog.Write(botID, "gui.enqueue", nil,
		"request_id", requestID,
		"user", userID,
		"instance", instanceID,
		"phase", phase,
		"text_len", fmt.Sprintf("%d", len(text)),
	)
	go a.finishDesktopBotTask(requestID, sessionKey, botID, text, phase)
	return &IMAgentResponse{
		RequestID:    requestID,
		Deferred:     true,
		SessionKey:   sessionKey,
		EventScopeID: sessionKey,
	}, nil
}

func desktopAIAssistantUserIDForProjectPath(projectPath string) string {
	return projectSessionOwnerID(projectPath)
}

// runAIAssistantMessageAsync executes the agent loop in a background goroutine
// and emits the final response via the "ai-assistant-response" Wails event.
func (a *App) runAIAssistantMessageAsync(req AIAssistantSendRequest, hubClient *RemoteHubClient, requestID string, text string) {
	a.runAIAssistantMessageAsyncForUser(req, hubClient, requestID, text, desktopAIAssistantUserIDForProjectPath(req.ProjectPath))
}

func (a *App) continueAIAssistantWorkflowMessage(userID string, text string, requestID string) (string, error) {
	userID = strings.TrimSpace(userID)
	text = strings.TrimSpace(text)
	if userID == "" {
		return "", fmt.Errorf("workflow userID is required")
	}
	if text == "" {
		return "", fmt.Errorf("message text is required")
	}
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = fmt.Sprintf("desktop-ai-%d", time.Now().UnixNano())
	}
	if a.ctx == nil {
		handler := hubClient.ensureIMHandler()
		go handler.HandleIMMessage(IMUserMessage{UserID: userID, Platform: desktopPlatform, Text: text})
		return requestID, nil
	}
	go a.runAIAssistantMessageAsyncForUser(AIAssistantSendRequest{}, hubClient, requestID, text, userID)
	return requestID, nil
}

// StartWorkflowDirect is kept for compatibility with older generated frontend
// bindings. New callers should use StartWorkflowTemplate.
func (a *App) StartWorkflowDirect(workflowType string, projectPath string) (string, error) {
	return a.StartWorkflowTemplate(workflowType, projectPath)
}

// StartWorkflowTemplate starts a workflow template from the "常用工作流" panel.
// If the first phase has an input schema, the AI assistant task panel is shown
// before execution.
func (a *App) StartWorkflowTemplate(workflowType string, projectPath string) (string, error) {
	return a.startWorkflowTemplate(workflowType, projectPath, "")
}

// StartWorkflowTemplateInTab starts a workflow in an already-created project
// assistant tab. Workflow events are scoped to that tab rather than the main
// AI assistant conversation.
func (a *App) StartWorkflowTemplateInTab(workflowType string, projectPath string, tabID string) (string, error) {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return "", fmt.Errorf("assistant tab ID is required")
	}
	return a.startWorkflowTemplate(workflowType, projectPath, tabID)
}

func (a *App) startWorkflowTemplate(workflowType string, projectPath string, eventScopeID string) (string, error) {
	workflowType = strings.TrimSpace(workflowType)
	if workflowType == "" {
		return "", fmt.Errorf("workflow type is required")
	}

	// Note: workflow disabled setting is NOT checked here.
	// When user explicitly clicks a workflow tile, it should always start
	// regardless of the global workflow toggle. The toggle only affects
	// automatic workflow detection from free-form messages.

	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		// Align with ProjectDirBar / tool cwd (working_directory), not Projects list.
		projectPath = strings.TrimSpace(a.EffectiveDesktopWorkingDir())
	}
	if projectPath == "" {
		projectPath = "."
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()

	// Validate workflow type is registered in the template registry.
	wf := handler.getWorkflowV2()
	if wf == nil {
		return "", fmt.Errorf("workflow engine not initialized")
	}
	if tmpl := wf.machine.GetRegistry().Get(workflowType); tmpl == nil {
		return "", fmt.Errorf("unknown workflow type: %s", workflowType)
	}

	// Legacy panel starts use the default desktop session (an empty project path),
	// which keeps existing callers on the local assistant tab. A tab-scoped start
	// instead owns the workflow with that project's session so its messages and
	// workflow state remain isolated in the newly opened project tab.
	sendProjectPath := ""
	if eventScopeID != "" {
		sendProjectPath = projectPath
	}
	if projectPath == "." {
		projectPath = "" // normalize for RouteResult too
	}
	launch, err := prepareWorkflowTemplatePanelLaunch(handler, workflowType, projectPath, sendProjectPath, time.Now())
	if err != nil {
		return "", err
	}

	// Send the choice command through the normal message path. This goes through
	// enterIMMessageSerializationBoundary, ensuring proper session locking.
	// The scope is "local" for the legacy assistant tab or the concrete tab ID for
	// project-tab starts. The backend caches it so subsequent workflow events are
	// routed by the frontend's useWorkflowState to that same tab.
	scopeID := eventScopeID
	if scopeID == "" {
		scopeID = "local"
	}
	// SendAIAssistantMessage queues the agent loop internally and returns a
	// deferred receipt immediately. Do this synchronously so a launch failure is
	// returned to the caller instead of leaving a newly created tab appearing to
	// run a workflow that was never actually queued.
	if _, err := a.SendAIAssistantMessage(AIAssistantSendRequest{
		Text:         launch.ChoiceCommand,
		RequestID:    launch.RequestID,
		ProjectPath:  launch.SendProjectPath,
		EventScopeID: scopeID,
	}); err != nil {
		handler.pendingWorkflowChoice.Delete(launch.UserID)
		return "", fmt.Errorf("start workflow %q: %w", workflowType, err)
	}

	return launch.RequestID, nil
}

type workflowTemplatePanelLaunch struct {
	UserID          string
	RequestID       string
	ChoiceID        string
	ChoiceCommand   string
	SendProjectPath string
}

func prepareWorkflowTemplatePanelLaunch(handler *IMMessageHandler, workflowType, projectPath, sendProjectPath string, now time.Time) (workflowTemplatePanelLaunch, error) {
	if handler == nil {
		return workflowTemplatePanelLaunch{}, fmt.Errorf("AI assistant not initialized")
	}
	workflowType = strings.TrimSpace(workflowType)
	if workflowType == "" {
		return workflowTemplatePanelLaunch{}, fmt.Errorf("workflow type is required")
	}
	if now.IsZero() {
		now = time.Now()
	}
	userID := desktopAIAssistantUserIDForProjectPath(sendProjectPath)
	requestID := fmt.Sprintf("desktop-ai-%d-%s", now.UnixNano(), workflowType)
	choiceID := fmt.Sprintf("template-%d", now.UnixNano())
	choiceCommand := buildWorkflowChoiceCommand(workflowChoiceComplex, choiceID)
	handler.pendingWorkflowChoice.Store(userID, &pendingWorkflowChoice{
		Msg: IMUserMessage{
			UserID:    userID,
			Platform:  desktopPlatform,
			Text:      fmt.Sprintf("启动%s工作流", workflowType),
			RequestID: requestID,
		},
		RouteResult: &v2.RouteResult{
			Target:       v2.RouteToWorkflow,
			WorkflowType: workflowType,
			ProjectPath:  projectPath,
		},
		ChoiceID: choiceID,
	})
	return workflowTemplatePanelLaunch{
		UserID:          userID,
		RequestID:       requestID,
		ChoiceID:        choiceID,
		ChoiceCommand:   choiceCommand,
		SendProjectPath: sendProjectPath,
	}, nil
}

// desktopTurnExpertID is the persona this task calls. The request may name
// it, and a later message on the same task record still finds it on the
// source tag. An empty result means an ordinary assistant turn.
func (a *App) desktopTurnExpertID(req AIAssistantSendRequest) string {
	if id := strings.TrimSpace(req.ExpertID); id != "" && expertIDPattern.MatchString(id) {
		return id
	}
	if a == nil {
		return ""
	}
	return strings.TrimSpace(a.expertIDForTaskPath(req.ProjectPath))
}

// turnStartedAtTTL bounds how long a start stamp may outlive a round that
// never reached emitAIAssistantResponse; a later round's start prunes it.
const turnStartedAtTTL = 24 * time.Hour

// rememberTurnStartedAt records when a backend-initiated round began. A
// repeated announcement of the same round (replayPendingForegroundRounds)
// keeps the original start instead of restarting the clock, and entries left
// by abandoned rounds are dropped so the map cannot grow without bound.
func (a *App) rememberTurnStartedAt(requestID string) {
	id := strings.TrimSpace(requestID)
	if a == nil || id == "" {
		return
	}
	now := time.Now()
	if _, loaded := a.turnStartedAt.LoadOrStore(id, now); loaded {
		return
	}
	cutoff := now.Add(-turnStartedAtTTL)
	a.turnStartedAt.Range(func(key, value any) bool {
		if started, ok := value.(time.Time); ok && started.Before(cutoff) {
			a.turnStartedAt.Delete(key)
		}
		return true
	})
}

// consumeTurnStartedAt returns (once) when a backend-initiated round was
// announced, so its terminal response can carry elapsed_ms even when the
// turn did not start in runAIAssistantMessageAsyncForUser.
func (a *App) consumeTurnStartedAt(requestID string) time.Time {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return time.Time{}
	}
	if started, ok := a.turnStartedAt.LoadAndDelete(requestID); ok {
		if t, ok := started.(time.Time); ok {
			return t
		}
	}
	return time.Time{}
}

// stampTurnElapsed records the turn's wall-clock duration on its terminal
// response once: from the host accepting the request to settling it. A value
// already present (replay/fixture) is kept.
func stampTurnElapsed(resp *IMAgentResponse, startedAt, now time.Time) {
	if resp == nil || resp.ElapsedMS > 0 || startedAt.IsZero() {
		return
	}
	if elapsed := now.Sub(startedAt).Milliseconds(); elapsed > 0 {
		resp.ElapsedMS = elapsed
	}
}

func (a *App) runAIAssistantMessageAsyncForUser(req AIAssistantSendRequest, hubClient *RemoteHubClient, requestID string, text string, userID string) {
	sendStartedAt := time.Now()
	readyAt, firstChatLogPending := a.beginFirstAIAssistantChatTelemetry()
	responseEmitted := false
	var streamEvents *aiAssistantStreamEventEmitter
	emitFinalResponse := func(resp *IMAgentResponse) {
		if responseEmitted {
			return
		}
		// Deliver any token run still inside the coalesce window before the
		// terminal payload, so the settled answer is not appended twice.
		if streamEvents != nil {
			streamEvents.flushTokens()
		}
		if resp == nil {
			resp = &IMAgentResponse{}
		}
		// Stamp the turn's wall clock once, on every terminal exit (normal,
		// error, panic) so the composer's last-turn readout has a duration.
		stampTurnElapsed(resp, sendStartedAt, time.Now())
		resp.SessionKey = userID
		responseEmitted = a.emitAIAssistantResponse(requestID, resp)
		if req.OnDone != nil {
			done := req.OnDone
			req.OnDone = nil
			done(resp)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[AI assistant] async request %s panicked: %v", requestID, r)
			if !responseEmitted {
				emitFinalResponse(&IMAgentResponse{Error: fmt.Sprintf("AI assistant request failed: %v", r)})
			}
			return
		}
		if !responseEmitted {
			log.Printf("[AI assistant] async request %s exited without final response", requestID)
			emitFinalResponse(&IMAgentResponse{Error: "AI assistant request ended without a final response."})
		}
	}()
	var ensureInteractionInfraElapsed time.Duration
	var ensureIMHandlerElapsed time.Duration
	var agentLoopElapsed time.Duration
	var finalizeTraceElapsed time.Duration
	var memorySaveElapsed time.Duration
	var capabilityGapElapsed time.Duration
	var fileMaterializeElapsed time.Duration
	var preLLMPrepElapsed time.Duration
	var preLLMConfigElapsed time.Duration
	var preLLMToolsElapsed time.Duration
	var preLLMConversationElapsed time.Duration
	var preLLMIterationPrepElapsed time.Duration
	var firstTokenWaitElapsed time.Duration
	var llmRequestBuildElapsed time.Duration
	var llmHTTPDoElapsed time.Duration
	var llmFirstSSEWaitElapsed time.Duration
	var llmRetryWaitElapsed time.Duration
	var llmStreamMaxTokenGapElapsed time.Duration
	var llmRetryCount int
	var llmIdleTimeoutCount int
	var llmIdleTimeoutAfterToken bool
	var firstTokenElapsed time.Duration
	var streamVisibleElapsed time.Duration
	var streamTailElapsed time.Duration
	var handlerTailElapsed time.Duration
	var handlerBlackholeAfterUsageElapsed time.Duration
	var handlerBlackholeBeforeReturnElapsed time.Duration
	var handlerPostStreamUsageElapsed time.Duration
	var handlerPostStreamResponseElapsed time.Duration
	var handlerPostStreamToolExecElapsed time.Duration
	var handlerPostStreamChoiceElapsed time.Duration
	var handlerPostStreamAssistantMsgElapsed time.Duration
	var handlerPostStreamHistoryAppendElapsed time.Duration
	var handlerPostStreamNoToolBranchElapsed time.Duration
	var firstTokenAt time.Time
	var streamDoneAt time.Time
	defer func() {
		if !firstChatLogPending {
			return
		}
		readyElapsed := time.Duration(0)
		if readyAt > 0 {
			readyElapsed = sendStartedAt.Sub(time.Unix(0, readyAt))
		}
		postResponseElapsed := time.Since(sendStartedAt) - ensureInteractionInfraElapsed - ensureIMHandlerElapsed - agentLoopElapsed
		if postResponseElapsed < 0 {
			postResponseElapsed = 0
		}
		log.Printf("[AI assistant] first desktop chat after ready: since_ready=%v total=%v ensure_interaction_infra=%v ensure_im_handler=%v agent_loop=%v first_token=%v pre_llm_prep=%v pre_llm_config=%v pre_llm_tools=%v pre_llm_conversation=%v pre_llm_iteration_prep=%v first_token_wait=%v llm_request_build=%v llm_http_do=%v llm_first_sse_wait=%v llm_retry_wait=%v llm_stream_max_token_gap=%v llm_retry_count=%d llm_idle_timeout_count=%d llm_idle_timeout_after_token=%v stream_visible=%v stream_tail=%v handler_tail=%v handler_blackhole_after_usage=%v handler_blackhole_before_return=%v handler_post_stream_usage=%v handler_post_stream_response=%v handler_post_stream_tool_exec=%v handler_post_stream_choice=%v handler_post_stream_assistant_msg=%v handler_post_stream_history_append=%v handler_post_stream_no_tool_branch=%v memory_save=%v capability_gap=%v file_materialize=%v finalize_trace=%v post_response=%v interaction_infra_ready=%v warmup_done=%v (trace_enrich+gossip_setup=async)", readyElapsed, time.Since(sendStartedAt), ensureInteractionInfraElapsed, ensureIMHandlerElapsed, agentLoopElapsed, firstTokenElapsed, preLLMPrepElapsed, preLLMConfigElapsed, preLLMToolsElapsed, preLLMConversationElapsed, preLLMIterationPrepElapsed, firstTokenWaitElapsed, llmRequestBuildElapsed, llmHTTPDoElapsed, llmFirstSSEWaitElapsed, llmRetryWaitElapsed, llmStreamMaxTokenGapElapsed, llmRetryCount, llmIdleTimeoutCount, llmIdleTimeoutAfterToken, streamVisibleElapsed, streamTailElapsed, handlerTailElapsed, handlerBlackholeAfterUsageElapsed, handlerBlackholeBeforeReturnElapsed, handlerPostStreamUsageElapsed, handlerPostStreamResponseElapsed, handlerPostStreamToolExecElapsed, handlerPostStreamChoiceElapsed, handlerPostStreamAssistantMsgElapsed, handlerPostStreamHistoryAppendElapsed, handlerPostStreamNoToolBranchElapsed, memorySaveElapsed, capabilityGapElapsed, fileMaterializeElapsed, finalizeTraceElapsed, postResponseElapsed, a.interactionInfraReady(), a.warmupDone.Load())
	}()
	userID = strings.TrimSpace(userID)
	if userID == "" {
		userID = desktopAIAssistantUserIDForProjectPath(req.ProjectPath)
	}
	projectPath := normalizeProjectSessionPath(req.ProjectPath)
	req.ProjectPath = projectPath
	log.Printf("[AI assistant] async start request_id=%s session_key=%q project_path=%q text_len=%d", requestID, userID, projectPath, len(text))
	// Foreground QoS is owned by beginAgentLoopRuntime, the canonical lifetime
	// of an agent loop. The Wails request wrapper can outlive the loop while it
	// emits final events or runs post-processing; counting it here makes the LLM
	// scheduler see stale foreground work and can block unrelated tabs.
	log.Printf("[AI assistant] desktop request accepted request_id=%s session_key=%q project_path=%q", requestID, userID, projectPath)
	msgLang := strings.TrimSpace(req.Lang)
	if msgLang == "" {
		msgLang = a.CurrentLanguage
	}
	platform := desktopPlatform
	if req.GitHubRepoMaint {
		platform = githubRepoMaintPlatform
	}
	msg := IMUserMessage{
		RequestID:                   requestID,
		UserID:                      userID,
		Platform:                    platform,
		Text:                        text,
		Lang:                        msgLang,
		ResumeSlotID:                strings.TrimSpace(req.ResumeSlotID),
		StartNewTask:                req.StartNewTask,
		DismissSlotID:               strings.TrimSpace(req.DismissSlotID),
		ResumeRecoverableSessionID:  strings.TrimSpace(req.ResumeSessionID),
		DismissRecoverableSessionID: strings.TrimSpace(req.DismissRecoverableSessionID),
		UIAction:                    req.UIAction,
		NoWorkflowInterception:      req.NoWorkflowInterception,
		// A turn the backend opened for the GUI (a deploy, an ops run) is the
		// host's own task, not a request the person typed. The display text is
		// what tells the two apart: only a backend-opened turn carries one.
		HostTask: strings.TrimSpace(req.BackendDisplayText) != "",
		// The words of this row are the host's (a card action label, a
		// gate command), so the stored row must not present them as a
		// request the person typed.
		HostAuthored: req.UIAction || req.HostAuthored,
		// "Start a new task" opens a task of its own: the round it opens
		// must not inherit the request that was in progress.
		HostOpensOwnTask: req.StartNewTask,
	}
	if expertID := a.desktopTurnExpertID(req); expertID != "" {
		msg.AssistantBinding = &agent.AssistantBinding{
			Mode:     corelib.LansengerAssistantModeExpert,
			ExpertID: expertID,
		}
	}
	// The request boundary applies the immediate semantic "start new task"
	// fence so the current chain stops authorizing further steps as soon as the
	// user chooses that boundary. The serialized turn fences again immediately
	// before minting its own credential: this request may queue behind earlier
	// turns of the same owner, and the second fence prevents one of those older
	// turns from recreating the relation that the new-task turn replaces.
	if req.StartNewTask && a.isDesktopCodingWorkbenchSession(userID, projectPath) {
		a.revokeDesktopCodingTaskRelation(userID)
	}
	// A remote-control turn starts on the backend: the panel never sent this
	// request, so it has no in-flight round for the request_id. Announce the
	// round first (same protocol as session-round/goal continuation and ACP
	// Mode B) or every token/progress below is dropped as unmatched.
	if repoMaintTestShortCircuit(req) {
		var turned *IMAgentResponse
		if repoMaintTestTurn != nil {
			turned = repoMaintTestTurn(req)
		} else {
			turned = &IMAgentResponse{Error: "repo maint test turn"}
		}
		emitFinalResponse(turned)
		return
	}
	// A remote controller can attach files: they were written into the task's
	// attachments/ folder, and the phone named them on their own lines. Turn
	// those paths into a turn prompt so the desktop agent opens them by absolute
	// path (relative paths would resolve against the task working dir, one
	// level up). The user row keeps only the paths, one per line, so a reply
	// that documents them cannot leak the instruction text back into chat.
	var remoteAttachments []string
	if req.RemoteControl {
		var cleaned string
		cleaned, remoteAttachments = extractRemoteAttachmentPaths(projectPath, req.Text)
		if len(remoteAttachments) > 0 {
			text = remoteAttachmentTurnPrompt(remoteAttachments, cleaned)
		}
	}
	// A teammate wake is the main bot answering another bot. It is not a
	// workbench round, so it does not announce a foreground round or stream
	// tokens onto the new-task page. The settled reply still emits locally
	// so the primary bot chat can show it.
	wakeTurn := isTeammateWakeRequest(requestID)
	if !wakeTurn && req.RemoteControl {
		a.emitAIAssistantForegroundRoundStarted(requestID, userID, text, remoteControlTurnDisplayText(remoteControlDisplayWithAttachments(text, remoteAttachments)))
	} else if display := strings.TrimSpace(req.BackendDisplayText); !wakeTurn && display != "" {
		a.emitAIAssistantForegroundRoundStarted(requestID, userID, text, display)
	}
	streamEvents = newAIAssistantStreamEventEmitter(a, requestID, userID)
	emitEvent := func(name, value string) {
		if wakeTurn {
			return
		}
		streamEvents.emit(name, value)
	}
	onProgress := func(progressText string) {
		if progressText == imHeartbeatMsg {
			// Heartbeat must reach the frontend to reset the activity timeout
			// timer, but should not be rendered to the user. The frontend's
			// shouldHideProgressText filters it after resetting the timer.
			// The turn emitter delivers it structured like every other stream
			// event (request_id + session key) and keeps its lane order with
			// pending tokens; a long coding wave's silence is exactly when the
			// frontend's activity window must not expire mid-run.
			emitEvent("ai-assistant-progress", progressText)
			return
		}
		if !isVisibleAIAssistantProgressText(progressText) {
			return
		}
		emitEvent("ai-assistant-progress", progressText)
	}
	codingWorkbench := a.isDesktopCodingWorkbenchSession(userID, projectPath)
	onProgress = suppressCodingWorkbenchStatusProgress(onProgress, codingWorkbench)
	status := func(key string) {
		onProgress(imThinkingStatus(msgLang, key))
	}
	if !codingWorkbench {
		status(i18n.MsgStatusTaskReceivedShort)
		status(i18n.MsgStatusPreparingPath)
	}
	streamDeltaNormalizer := &aiAssistantStreamDeltaNormalizer{}
	onToken := func(delta string) {
		delta = streamDeltaNormalizer.Normalize(delta)
		if delta == "" {
			return
		}
		if strings.HasPrefix(strings.TrimSpace(requestID), "desktop-bot-") {
			return
		}
		if firstTokenAt.IsZero() {
			firstTokenAt = time.Now()
			firstTokenElapsed = firstTokenAt.Sub(sendStartedAt)
		}
		emitEvent("ai-assistant-token", delta)
	}
	onNewRound := func() {
		streamDeltaNormalizer.Reset()
		emitEvent("ai-assistant-new-round", "")
	}
	onStreamDone := func() {
		if streamDoneAt.IsZero() {
			streamDoneAt = time.Now()
			if firstTokenAt.IsZero() {
				streamVisibleElapsed = streamDoneAt.Sub(sendStartedAt)
			} else {
				streamVisibleElapsed = streamDoneAt.Sub(firstTokenAt)
			}
		}
		emitEvent("ai-assistant-stream-done", "")
	}
	imHandlerStartedAt := time.Now()
	handler := hubClient.ensureIMHandler()
	ensureIMHandlerElapsed = time.Since(imHandlerStartedAt)
	status(i18n.MsgStatusEnvReady)
	a.restoreProjectAgentSession(handler, msg.UserID, projectPath)
	if projectContinuationHistoryMissing(req, handler, msg.UserID, projectPath) {
		log.Printf("[AI assistant] continuation blocked without task history request_id=%s session_key=%q project=%q", requestID, msg.UserID, projectPath)
		emitFinalResponse(projectContinuationHistoryMissingResponse(req, msg.UserID))
		return
	}
	if shouldReconcileAIAssistantClientHistory(req, msg.UserID) {
		status(i18n.MsgStatusSyncContext)
		a.reconcileAIAssistantClientHistory(handler, msg.UserID, req.RecentMessages)
	}
	if len(req.MCPResources) > 0 {
		if resourceCtx := a.buildMCPResourceTurnContext(req.MCPResources, msg.UserID); resourceCtx != "" {
			msg.Text = msg.Text + resourceCtx
		}
	}
	status(i18n.MsgStatusAnalyzing)
	agentLoopStartedAt := time.Now()
	// Shadow-only intake observation: snapshot the pre-turn state now and
	// record the outcome the existing path produced once the turn returns.
	// It never changes the request, routing, or reply.
	shadowAttempt := a.agentIntakeShadowBegin(handler, req, msg, requestID, text, msg.UserID, projectPath, codingWorkbench)
	resp := handler.HandleIMMessageWithProgressAndStream(msg, onProgress, onToken, onNewRound, onStreamDone)
	a.agentIntakeShadowComplete(shadowAttempt, handler, resp)
	agentLoopElapsed = time.Since(agentLoopStartedAt)
	a.notifyStartMenuTaskCompletion(hubClient, req, resp)
	if !streamDoneAt.IsZero() {
		if resp != nil && resp.HandlerTailNanos > 0 {
			handlerTailElapsed = time.Duration(resp.HandlerTailNanos)
		} else {
			handlerTailElapsed = time.Since(streamDoneAt)
		}
	} else if !firstTokenAt.IsZero() {
		streamVisibleElapsed = agentLoopElapsed - firstTokenElapsed
		if streamVisibleElapsed < 0 {
			streamVisibleElapsed = 0
		}
	}
	if resp != nil && resp.MemorySaveNanos > 0 {
		memorySaveElapsed = time.Duration(resp.MemorySaveNanos)
	}
	if resp != nil && resp.CapabilityGapNanos > 0 {
		capabilityGapElapsed = time.Duration(resp.CapabilityGapNanos)
	}
	if resp != nil && resp.FileMaterializeNanos > 0 {
		fileMaterializeElapsed = time.Duration(resp.FileMaterializeNanos)
	}
	if resp != nil && resp.PreLLMPrepNanos > 0 {
		preLLMPrepElapsed = time.Duration(resp.PreLLMPrepNanos)
	}
	if resp != nil && resp.PreLLMConfigNanos > 0 {
		preLLMConfigElapsed = time.Duration(resp.PreLLMConfigNanos)
	}
	if resp != nil && resp.PreLLMToolsNanos > 0 {
		preLLMToolsElapsed = time.Duration(resp.PreLLMToolsNanos)
	}
	if resp != nil && resp.PreLLMConversationNanos > 0 {
		preLLMConversationElapsed = time.Duration(resp.PreLLMConversationNanos)
	}
	if resp != nil && resp.PreLLMIterationPrepNanos > 0 {
		preLLMIterationPrepElapsed = time.Duration(resp.PreLLMIterationPrepNanos)
	}
	if resp != nil && resp.FirstTokenWaitNanos > 0 {
		firstTokenWaitElapsed = time.Duration(resp.FirstTokenWaitNanos)
	}
	if resp != nil && resp.LLMRequestBuildNanos > 0 {
		llmRequestBuildElapsed = time.Duration(resp.LLMRequestBuildNanos)
	}
	if resp != nil && resp.LLMHTTPDoNanos > 0 {
		llmHTTPDoElapsed = time.Duration(resp.LLMHTTPDoNanos)
	}
	if resp != nil && resp.LLMFirstSSEWaitNanos > 0 {
		llmFirstSSEWaitElapsed = time.Duration(resp.LLMFirstSSEWaitNanos)
	}
	if resp != nil && resp.LLMRetryWaitNanos > 0 {
		llmRetryWaitElapsed = time.Duration(resp.LLMRetryWaitNanos)
	}
	if resp != nil && resp.LLMStreamMaxTokenGapNanos > 0 {
		llmStreamMaxTokenGapElapsed = time.Duration(resp.LLMStreamMaxTokenGapNanos)
	}
	if resp != nil && resp.LLMRetryCount > 0 {
		llmRetryCount = resp.LLMRetryCount
	}
	if resp != nil && resp.LLMIdleTimeoutCount > 0 {
		llmIdleTimeoutCount = resp.LLMIdleTimeoutCount
	}
	if resp != nil && resp.LLMIdleTimeoutAfterToken {
		llmIdleTimeoutAfterToken = true
	}
	if resp != nil && resp.HandlerPostStreamUsageNanos > 0 {
		handlerPostStreamUsageElapsed = time.Duration(resp.HandlerPostStreamUsageNanos)
	}
	if resp != nil && resp.HandlerPostStreamResponseNanos > 0 {
		handlerPostStreamResponseElapsed = time.Duration(resp.HandlerPostStreamResponseNanos)
	}
	if resp != nil && resp.HandlerPostStreamToolExecNanos > 0 {
		handlerPostStreamToolExecElapsed = time.Duration(resp.HandlerPostStreamToolExecNanos)
	}
	if resp != nil && resp.HandlerPostStreamChoiceNanos > 0 {
		handlerPostStreamChoiceElapsed = time.Duration(resp.HandlerPostStreamChoiceNanos)
	}
	if resp != nil && resp.HandlerPostStreamAssistantMsgNanos > 0 {
		handlerPostStreamAssistantMsgElapsed = time.Duration(resp.HandlerPostStreamAssistantMsgNanos)
	}
	if resp != nil && resp.HandlerPostStreamHistoryAppendNanos > 0 {
		handlerPostStreamHistoryAppendElapsed = time.Duration(resp.HandlerPostStreamHistoryAppendNanos)
	}
	if resp != nil && resp.HandlerPostStreamNoToolBranchNanos > 0 {
		handlerPostStreamNoToolBranchElapsed = time.Duration(resp.HandlerPostStreamNoToolBranchNanos)
	}
	if resp != nil && resp.HandlerBlackholeAfterUsageNanos > 0 {
		handlerBlackholeAfterUsageElapsed = time.Duration(resp.HandlerBlackholeAfterUsageNanos)
	}
	if resp != nil && resp.HandlerBlackholeBeforeReturnNanos > 0 {
		handlerBlackholeBeforeReturnElapsed = time.Duration(resp.HandlerBlackholeBeforeReturnNanos)
	}
	if resp != nil && resp.FinalizeTraceNanos > 0 {
		finalizeTraceElapsed = time.Duration(resp.FinalizeTraceNanos)
	}
	// Trace enrichment and gossip detection are non-critical post-processing.
	// Run them asynchronously so the Wails binding returns immediately after
	// the agent loop completes - this unblocks the frontend input box which
	// was locked while awaiting this synchronous call.
	// Note: resp.TraceSummary/TraceEventCount/EvidenceCount are already
	// populated by finalizeTraceResult inside the agent loop. The async
	// GetAIAssistantTrace here is purely for background cache warming.
	if resp != nil && resp.RunID != "" {
		asyncRunID := resp.RunID
		go func() {
			_, _ = a.GetAIAssistantTrace(asyncRunID)
		}()
	}
	if resp != nil && resp.Text != "" {
		// ensureGossipAutoPublish is not goroutine-safe (no mutex), so call
		// it on the current goroutine. Only OnChatCompleted (which has its
		// own mutex) runs in the background.
		a.ensureGossipAutoPublish()
		if a.gossipAutoPublish != nil {
			asyncUserText := text
			asyncRespText := resp.Text
			go a.gossipAutoPublish.OnChatCompleted(asyncUserText, asyncRespText)
		}
	}
	streamTailElapsed = handlerTailElapsed + memorySaveElapsed + capabilityGapElapsed + fileMaterializeElapsed + finalizeTraceElapsed
	// Per-message timing log (fires for every message, not just the first).
	// This is the primary diagnostic tool for "user sent message -> response slow" issues.
	log.Printf("[AI assistant] async done request_id=%s session_key=%q project_path=%q agent_loop=%v first_token=%v ensure_infra=%v ensure_handler=%v pre_llm=%v llm_http=%v llm_first_sse=%v stream_tail=%v text_len=%d",
		requestID, userID, projectPath,
		agentLoopElapsed, firstTokenElapsed, ensureInteractionInfraElapsed, ensureIMHandlerElapsed,
		preLLMPrepElapsed, llmHTTPDoElapsed, llmFirstSSEWaitElapsed, streamTailElapsed,
		len(text))

	// Emit the final response via event so the frontend can process it.
	emitFinalResponse(resp)
}

const startMenuCompletionMaxRunes = 1200

func (a *App) notifyStartMenuTaskCompletion(hubClient *RemoteHubClient, req AIAssistantSendRequest, resp *IMAgentResponse) {
	if strings.TrimSpace(req.IMPlatform) == "" || strings.TrimSpace(req.IMTargetUID) == "" {
		return
	}
	title := strings.TrimSpace(req.IMTaskTitle)
	if title == "" {
		title = "任务"
	}
	message := "任务「" + title + "」已完成。"
	if resp == nil || strings.TrimSpace(resp.Error) != "" {
		reason := "未返回结果"
		if resp != nil && strings.TrimSpace(resp.Error) != "" {
			reason = strings.TrimSpace(resp.Error)
		}
		message = "任务「" + title + "」执行失败。原因：\n" + truncateStartMenuCompletion(reason)
	} else {
		summary := strings.TrimSpace(resp.Text)
		if summary == "" {
			summary = "任务已完成，但未返回文字摘要。请在 AI 助手任务标签页查看详情。"
		}
		message += "\n结果摘要：\n" + truncateStartMenuCompletion(summary)
	}
	if strings.EqualFold(strings.TrimSpace(req.IMPlatform), "lansenger") {
		if a.lansengerGateway == nil {
			return
		}
		a.lansengerGateway.mu.Lock()
		gw := a.lansengerGateway.gateway
		a.lansengerGateway.mu.Unlock()
		if gw == nil {
			return
		}
		if err := gw.SendText(context.Background(), lansenger.OutgoingText{ToUserID: strings.TrimSpace(req.IMTargetUID), Text: message, IsGroup: req.IMIsGroup}); err != nil {
			log.Printf("[AI assistant] send local /startmenu completion notice failed: %v", err)
		}
		return
	}
	if hubClient == nil {
		return
	}
	if err := hubClient.SendIMProactiveMessageToTarget(message, req.IMPlatform, req.IMTargetUID); err != nil {
		log.Printf("[AI assistant] send /startmenu completion notice failed: %v", err)
	}
}

func truncateStartMenuCompletion(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= startMenuCompletionMaxRunes {
		return string(runes)
	}
	return string(runes[:startMenuCompletionMaxRunes]) + "…\n\n完整结果请在 AI 助手任务标签页查看。"
}

// emitAIAssistantResponse pushes the final agent loop response to the frontend
// emitStreamingToken sends a streaming token event to the frontend for a given
// requestID and sessionKey. Used to push immediate text content into an active
// streaming round (e.g. form submission echo before the async agent loop starts).
func (a *App) emitStreamingToken(requestID, sessionKey, text string) {
	if a == nil || a.ctx == nil || requestID == "" || text == "" {
		return
	}
	// Desktop-bot runs do not stream tokens into the assistant bubble.
	if strings.HasPrefix(strings.TrimSpace(requestID), "desktop-bot-") {
		return
	}
	a.emitAIAssistantStreamEvent("ai-assistant-token", AIAssistantStreamEvent{RequestID: requestID, Text: text, SessionKey: sessionKey})
}

// emitAIAssistantStreamEvent is the shared transport for assistant stream
// events. The panel routes each payload to a task tab by session_key and to
// a live round by request_id.
func (a *App) emitAIAssistantStreamEvent(name string, event AIAssistantStreamEvent) {
	if a == nil {
		return
	}
	// Remote-control mirror goes over the Hub, not the Wails bus, so it must
	// not be gated on the local ctx — a watched turn relays even when the
	// panel surface is not up yet.
	a.relayRemoteStreamEvent(name, event)
	// A backend-initiated round (startup auto-continuation) can announce its
	// round before main.tsx subscribes; without a replay the panel never opens
	// the round and drops every later stream event as unmatched.
	if name == "ai-assistant-foreground-round-started" {
		a.rememberTurnStartedAt(event.RequestID)
		if a.frontendReactReady.Load() {
			a.forgetPendingForegroundRound(event.RequestID)
		} else {
			a.rememberPendingForegroundRound(event)
		}
	}
	if a.ctx == nil {
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		log.Printf("[AI assistant] marshal %s event failed: %v", name, err)
		return
	}
	a.emitEvent(name, string(payload))
}

// emitAIAssistantForegroundRoundStarted announces a backend-initiated turn so
// the panel can open a round (user row + assistant placeholder) before its
// tokens/progress arrive. Without it the frontend drops every stream event
// whose request_id matches no round. Same event the session-round, goal, and
// horizon continuations emit; ACP Mode B does this in mirrorACPToGUI.
func (a *App) rememberPendingForegroundRound(event AIAssistantStreamEvent) {
	if a == nil || strings.TrimSpace(event.RequestID) == "" {
		return
	}
	a.pendingForegroundRoundsMu.Lock()
	defer a.pendingForegroundRoundsMu.Unlock()
	if a.pendingForegroundRounds == nil {
		a.pendingForegroundRounds = map[string]AIAssistantStreamEvent{}
	}
	a.pendingForegroundRounds[event.RequestID] = event
}

func (a *App) forgetPendingForegroundRound(requestID string) {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	a.pendingForegroundRoundsMu.Lock()
	defer a.pendingForegroundRoundsMu.Unlock()
	delete(a.pendingForegroundRounds, requestID)
}

// replayPendingForegroundRounds re-announces rounds that started before the
// frontend subscribed. One-shot via markFrontendReactReady's CompareAndSwap.
func (a *App) replayPendingForegroundRounds() {
	if a == nil {
		return
	}
	a.pendingForegroundRoundsMu.Lock()
	pending := a.pendingForegroundRounds
	a.pendingForegroundRounds = nil
	a.pendingForegroundRoundsMu.Unlock()
	for _, ev := range pending {
		a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", ev)
	}
}

func (a *App) emitAIAssistantForegroundRoundStarted(requestID, sessionKey, prompt, displayText string) {
	if requestID == "" {
		return
	}
	a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", AIAssistantStreamEvent{
		RequestID:   requestID,
		Text:        prompt,
		SessionKey:  sessionKey,
		DisplayText: displayText,
	})
}

// remoteControlTurnDisplayText is the user row shown on the controlled
// desktop for a message typed on the controller. The bracket marks the
// external origin, like the ACP Mode B prefix.
func remoteControlTurnDisplayText(text string) string {
	return "〔远控〕" + text
}

// emitAIAssistantResponse emits the final response for an async agent loop
// via the "ai-assistant-response" Wails event. This is the async counterpart
// to the old synchronous return from SendAIAssistantMessage.
func (a *App) emitAIAssistantResponse(requestID string, resp *IMAgentResponse) (ok bool) {
	if resp == nil {
		resp = &IMAgentResponse{}
	}
	// The round reached its terminal response; a pending replay of its
	// round-started event would open a round that never ends.
	a.forgetPendingForegroundRound(requestID)
	resp.RequestID = requestID
	// Turn wall clock: a path that stamped its own send start keeps it;
	// otherwise the round-started announcement (goal/session continuations,
	// MCP tasks, ACP, …) supplies it. The entry is consumed either way.
	if startedAt := a.consumeTurnStartedAt(requestID); !startedAt.IsZero() && resp.ElapsedMS <= 0 {
		stampTurnElapsed(resp, startedAt, time.Now())
	}
	normalizeArtifactResponseSource(resp)
	if canonicalIMResponseSourceKind(resp.ResponseSource).IsArtifactDelivery() || strings.TrimSpace(resp.LocalFilePath) != "" || hasNonEmptyString(resp.LocalFilePaths) {
		paths := resp.LocalFilePaths
		if resp.LocalFilePath != "" && !containsString(paths, resp.LocalFilePath) {
			paths = append([]string{resp.LocalFilePath}, paths...)
		}
		fileNames := make([]string, 0, len(paths))
		for _, p := range paths {
			if strings.TrimSpace(p) != "" {
				fileNames = append(fileNames, filepath.Base(p))
			}
		}
		BrowserDiagFileDelivery("wails-event", resp.Text, fileNames, paths, resp.ResponseSource)
	}
	a.stampProducedFilesIntoConversationMemory(resp)
	payload, err := json.Marshal(resp)
	if err != nil {
		log.Printf("[emitAIAssistantResponse] marshal failed: %v", err)
		return false
	}
	// The remote mirror goes over the Hub, not the Wails bus, so it must run
	// even without a local ctx — same rule as emitAIAssistantStreamEvent.
	a.relayRemoteAssistantResponse(requestID, resp)
	if a == nil || a.ctx == nil {
		log.Printf("[emitAIAssistantResponse] skip emit without Wails context request_id=%s session_key=%q", requestID, strings.TrimSpace(resp.SessionKey))
		return false
	}
	log.Printf("[emitAIAssistantResponse] emit request_id=%s session_key=%q text_len=%d error_len=%d fields=%d actions=%d payload_len=%d",
		requestID, strings.TrimSpace(resp.SessionKey), len(resp.Text), len(resp.Error), len(resp.Fields), len(resp.Actions), len(payload))
	a.notifyTaskResponseTray(resp)
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[emitAIAssistantResponse] EventsEmit panic: %v", r)
			ok = false
		}
	}()
	a.emitEvent("ai-assistant-response", string(payload))
	return true
}

// SendBtwQuery handles a /btw side query from the desktop AI assistant panel.
// Unlike SendAIAssistantMessage, this runs in a lightweight independent agent
// loop and does NOT block or interfere with the main chat loop. It can be
// called while a main agent loop is active (submitLocked=true on the frontend).
//
// The frontend calls this via a separate code path that bypasses the buffer
// queue and the activeRound idle-phase guard.
func (a *App) SendBtwQuery(query string, requestID string) (*IMAgentResponse, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return &IMAgentResponse{Text: "用法: /btw <查询内容>\n\n示例:\n  /btw 最新的 Go 1.23 有什么新特性\n  /btw React 19 的主要变化\n  /btw 这个项目用了什么框架"}, nil
	}

	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()

	if requestID == "" {
		requestID = fmt.Sprintf("btw-%d", time.Now().UnixNano())
	}

	// Stream tokens and progress via dedicated /btw event channels so they
	// don't interfere with the main chat's streaming events.
	emitEvent := func(name, value string) {
		a.emitAIAssistantStreamEvent(name, AIAssistantStreamEvent{RequestID: requestID, Text: value})
	}
	onProgress := func(text string) {
		emitEvent("ai-btw-progress", text)
	}
	onToken := func(delta string) {
		// /btw paints one content bubble. Drop the reasoning-lane marker
		// before the pieces are joined, or each token starts with a square.
		_, body := textutil.SplitVisibleStreamDelta(delta)
		if body == "" {
			return
		}
		emitEvent("ai-btw-token", body)
	}

	msg := IMUserMessage{
		UserID:   desktopUserID,
		Platform: desktopPlatform,
		Text:     "/btw " + query,
	}
	resp := handler.handleBtwCommand(msg, query, onProgress, onToken)
	if resp != nil {
		resp.RequestID = requestID
		normalizeArtifactResponseSource(resp)
	}
	return resp, nil
}

// clearPersistedProjectConversationsForOwner wipes durable tab transcripts so
// a later task reopen cannot restore a conversation the user already cleared.
func (a *App) clearPersistedProjectConversationsForOwner(ownerID string) {
	if a == nil {
		return
	}
	projectPath := projectPathFromSessionOwnerID(ownerID)
	if projectPath == "" {
		return
	}
	// SaveProjectTabConversation also holds this lifecycle lock. Taking it
	// here fences a queued stale frontend flush behind the clear instead of
	// allowing an old snapshot to be written immediately afterwards.
	a.tabWorkingDirMu.Lock()
	_, err := a.ensureProjectTabSessionPersist().ClearProjectSessionConversations(projectPath)
	a.tabWorkingDirMu.Unlock()
	if err != nil {
		log.Printf("[AI assistant] clear persisted project conversations failed project=%q err=%v", projectPath, err)
	}
}

// ClearAIAssistantHistory clears the desktop AI assistant conversation memory
// and resets all per-user session state — fully equivalent to the /clear command (Wails binding).
func (a *App) ClearAIAssistantHistory() error {
	return a.ClearAIAssistantHistoryForSession("")
}

// ClearAIAssistantHistoryForSession clears conversation memory and resets all
// per-user session state for the given session key (project tab aware).
// An empty sessionKey defaults to the base desktopUserID for backward compat.
func (a *App) ClearAIAssistantHistoryForSession(sessionKey string) error {
	// Resolve and fence the owner before touching the optional IM runtime. A
	// desktop task relation may outlive an IM-handler restart; returning early
	// just because the handler has not been rebuilt must not leave its verified
	// coding handle usable.
	targetUserID := desktopUserID
	if trimmed := strings.TrimSpace(sessionKey); trimmed != "" && trimmed != desktopUserID {
		// An unresolvable key must fail loudly: falling back to desktopUserID
		// here would wipe the main conversation instead of the target session.
		normalized, err := normalizeAIAssistantSessionUserID(trimmed)
		if err != nil {
			return err
		}
		if normalized != "" {
			targetUserID = normalized
		}
	}
	// Clearing a desktop Coding workbench is a semantic task boundary, not just
	// a conversation-memory operation. Fence its verified task relation before
	// cancelling the loop so a late runtime callback cannot bind an old handle
	// after the user has explicitly discarded the session.
	log.Printf("[AI assistant] clear session history requested source=wails session_key=%q normalized=%q", sessionKey, targetUserID)
	a.revokeDesktopCodingTaskRelation(targetUserID)
	// Task history can be restored from the durable tab-session snapshot when
	// in-memory conversation memory is absent. Clear those snapshots as part of
	// the same user-visible "new conversation" action, before a no-op return
	// from an uninitialized IM runtime can leave old history recoverable.
	a.clearPersistedProjectConversationsForOwner(targetUserID)
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		// Not initialized yet — nothing to clear. Return success (no-op).
		return nil
	}
	handler := hubClient.ensureIMHandler()
	// Cancel any active agent loop first, so it does not write back into
	// memory after we clear it. This mirrors IM-channel behavior where /clear
	// is serialized behind the per-session mutex and only runs after the loop exits.
	_ = handler.cancelCurrentTaskForUser(targetUserID, handler.imCommandResponseLang(a.CurrentLanguage))
	_, _ = handler.CancelSessionForUserWithSource(targetUserID, "wails.ClearAIAssistantHistoryForSession")
	if tasks := handler.ensureChatTasks(); tasks != nil {
		tasks.CancelSession(targetUserID)
	}
	handler.memory.Clear(targetUserID)
	handler.clearPerUserSessionState(targetUserID)
	handler.flushEvidenceOnSessionEnd(targetUserID)
	if a.goalContinuation != nil {
		a.goalContinuation.CancelPending(targetUserID)
		handler.getGoalStore().Clear(targetUserID)
	}
	// Clear pending gossip auto-publish buffer as well.
	if a.gossipAutoPublish != nil {
		a.gossipAutoPublish.ClearBuffer()
	}
	return nil
}

// StartAIAssistantBackgroundTask starts a visible AI background task and returns immediately.
func (a *App) StartAIAssistantBackgroundTask(req AIAssistantBackgroundTaskRequest) (*AIAssistantBackgroundTaskResult, error) {
	projectPath := normalizeProjectSessionPath(req.ProjectPath)
	if projectPath == "" {
		projectPath = normalizeProjectSessionPath(a.GetCurrentProjectPath())
	}
	if err := a.ensureWorkflowAllowsRemoteToolCallForOwner(projectSessionOwnerID(projectPath), "delegate_task", map[string]interface{}{"agent": "background", "request": strings.TrimSpace(req.Text), "project_path": projectPath}); err != nil {
		return nil, err
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return nil, fmt.Errorf("AI assistant handler not initialized")
	}
	result, err := handler.StartDesktopBackgroundTask(strings.TrimSpace(req.Text), projectPath)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return &AIAssistantBackgroundTaskResult{Accepted: false, Mode: "background", Error: "failed to start background task"}, nil
	}
	return result, nil
}

// CancelAIAssistantTask cancels a background AI task by remote session ID.
func (a *App) CancelAIAssistantTask(sessionID string) error {
	a.ensureInteractionInfra()
	if a.remoteSessions == nil {
		a.ensureRemoteInfra()
	}
	if a.remoteSessions == nil {
		return fmt.Errorf("remote sessions not initialized")
	}
	return a.remoteSessions.Interrupt(strings.TrimSpace(sessionID))
}

// CancelAIAssistantSession cancels the currently running AI assistant session.
func (a *App) CancelAIAssistantSession() (string, error) {
	log.Printf("[AI assistant] cancel requested source=wails.CancelAIAssistantSession")
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	return a.cancelAIAssistantSessionForOwnerWithSource(hubClient.ensureIMHandler(), "", "wails.CancelAIAssistantSession")
}

// CancelAIAssistantSessionForSession cancels the selected desktop/project AI
// assistant session instead of whichever loop most recently updated global
// legacy state.
func (a *App) CancelAIAssistantSessionForSession(userID string) (string, error) {
	return a.cancelAIAssistantSessionForSessionWithSource(userID, "wails.CancelAIAssistantSessionForSession")
}

// cancelAIAssistantSessionForSessionWithSource lets internal callers (ACP host,
// run-window stop) name themselves in the cancellation log.
func (a *App) cancelAIAssistantSessionForSessionWithSource(userID, source string) (string, error) {
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return "", err
	}
	// An explicit project/session cancellation is a durable semantic fence even
	// while the IM host is restarting. Empty legacy targets still need the live
	// handler to resolve the current desktop owner and are handled below.
	if targetUserID != "" {
		a.revokeDesktopCodingTaskRelation(targetUserID)
	}
	log.Printf("[AI assistant] cancel requested source=%s session_key=%q normalized=%q", source, userID, targetUserID)
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	return a.cancelAIAssistantSessionForOwnerWithSource(handler, targetUserID, source)
}

// cancelAIAssistantSessionForOwner resolves the same owner that the legacy
// helper would cancel, but fences an active desktop Coding relation first. The
// resolution must happen before revocation because an empty legacy target means
// "the active desktop owner", not an empty owner key.
func (a *App) cancelAIAssistantSessionForOwner(handler *IMMessageHandler, userID string) (string, error) {
	return a.cancelAIAssistantSessionForOwnerWithSource(handler, userID, "cancelAIAssistantSessionForOwner")
}

func (a *App) cancelAIAssistantSessionForOwnerWithSource(handler *IMMessageHandler, userID, source string) (string, error) {
	if handler == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return "", err
	}
	if targetUserID == "" {
		targetUserID = activeAIAssistantLoopUserID(handler)
	}
	// Cancellation is a hard semantic fence for a desktop Coding task. It is
	// safe for ordinary desktop/IM owners (there is simply no relation record),
	// while a Coding owner loses all active descendant handles before the loop
	// observes cancellation.
	a.revokeDesktopCodingTaskRelation(targetUserID)
	// The stop button ends the whole task, not just its current agent loop.
	// Otherwise the workflow snapshot stays active and the header and task list
	// continue to report the cancelled turn as running.
	handler.cancelWorkflowForUser(targetUserID)
	// Background chat work is another live-running source for the same row.
	if tasks := handler.ensureChatTasks(); tasks != nil && !isChatTaskMemoryOwner(targetUserID) {
		tasks.CancelSession(targetUserID)
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "cancelAIAssistantSessionForOwner"
	}
	log.Printf("[AI assistant] cancelling session owner=%q source=%s", targetUserID, source)
	return handler.CancelSessionForUserWithSource(targetUserID, source)
}

func cancelAIAssistantSessionForHandler(handler *IMMessageHandler, userID string) (string, error) {
	if handler == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return "", err
	}
	if targetUserID == "" {
		targetUserID = activeAIAssistantLoopUserID(handler)
	}
	log.Printf("[AI assistant] cancelling session owner=%q source=cancelAIAssistantSessionForHandler", targetUserID)
	return handler.CancelSessionForUserWithSource(targetUserID, "wails.cancelAIAssistantSessionForHandler")
}

// InjectAIAssistantSupplementary injects a supplementary message into the
// currently running agent loop without cancelling it. The message is consumed
// at the start of the next iteration as a system-level "[用户补充]" entry.
// Returns true if the injection was accepted (a loop is running), false if
// no loop is active (caller should fall back to normal sendMessage).
func (a *App) InjectAIAssistantSupplementary(text string) (bool, error) {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return false, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	return handler.InjectSupplementary(activeAIAssistantLoopUserID(handler), text), nil
}

// InjectAIAssistantSupplementaryForSession injects supplementary text into an
// explicitly selected desktop/project session. This prevents task-panel fallback
// messages from being routed through legacy lastUserID when another channel is
// active.
func (a *App) InjectAIAssistantSupplementaryForSession(text string, userID string) (bool, error) {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return false, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return false, err
	}
	if targetUserID == "" {
		targetUserID = activeAIAssistantLoopUserID(handler)
	}
	return handler.InjectSupplementary(targetUserID, text), nil
}

// InjectAIAssistantGuideReference injects input-buffer guide-launch text as
// background reference for the next agent loop iteration. It is not treated as
// a new user turn and should not make the current session finalize by itself.
func (a *App) InjectAIAssistantGuideReference(text string) (bool, error) {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return false, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	return handler.InjectGuideReference(activeAIAssistantLoopUserID(handler), text), nil
}

// InjectAIAssistantGuideReferenceForSession injects guide-launch reference text
// into the explicitly selected desktop/project session. This avoids routing a
// buffer fire to whichever loop most recently updated lastUserID when multiple
// tabs are running concurrently.
func (a *App) InjectAIAssistantGuideReferenceForSession(text string, userID string) (bool, error) {
	return a.InjectAIAssistantGuideReferenceForSessionWithID(text, userID, "", "")
}

// InjectAIAssistantGuideReferenceForSessionWithID gives durable GUI queue
// entries exactly-once steering semantics across transient lost RPC responses.
func (a *App) InjectAIAssistantGuideReferenceForSessionWithID(text string, userID string, launchID string, expectedRequestID string) (bool, error) {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return false, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return false, err
	}
	if targetUserID == "" {
		targetUserID = activeAIAssistantLoopUserID(handler)
	}
	return handler.InjectGuideReferenceWithID(targetUserID, text, launchID, expectedRequestID), nil
}

// HasAIAssistantGuideReferenceForSessionWithID checks whether an identical
// durable guide launch was accepted, without injecting or requesting replan.
func (a *App) HasAIAssistantGuideReferenceForSessionWithID(text string, userID string, launchID string, expectedRequestID string) (bool, error) {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return false, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	targetUserID, err := normalizeAIAssistantSessionUserID(userID)
	if err != nil {
		return false, err
	}
	if targetUserID == "" {
		targetUserID = activeAIAssistantLoopUserID(handler)
	}
	return handler.HasAcceptedGuideReference(targetUserID, text, launchID, expectedRequestID), nil
}

func normalizeAIAssistantSessionUserID(userID string) (string, error) {
	trimmed := strings.TrimSpace(userID)
	if trimmed == "" {
		return "", nil
	}
	if trimmed == desktopUserID {
		return desktopUserID, nil
	}
	// Expert keys are handled before the project-path branch, which rejects
	// them (projectPathFromSessionOwnerID returns "" for an expert id). A
	// per-task key keeps its path; collapsing it to the expert id would put
	// every task of that expert back on one session.
	if id := expertIDFromUserID(trimmed); id != "" {
		if path := projectPathFromExpertTaskUserID(trimmed); path != "" {
			return expertTaskSessionUserID(id, path), nil
		}
		return expertSessionUserID(id), nil
	}
	if isACPAssistantSessionUserID(trimmed) {
		return trimmed, nil
	}
	if ownerID := projectSessionOwnerID(projectPathFromSessionOwnerID(trimmed)); ownerID != desktopUserID {
		return ownerID, nil
	}
	return "", fmt.Errorf("invalid AI assistant session userID: %q", userID)
}

func activeAIAssistantLoopUserID(handler *IMMessageHandler) string {
	// Legacy desktop APIs do not carry a tab/session id. Under concurrent tabs,
	// lastUserID is whichever loop most recently started, so using it here can
	// cancel or inject into a task-management tab from the main panel. Session-aware
	// callers must use the *ForSession variants.
	return desktopUserID
}

// ResolveFrontendConfirm is called by CustomDialog after the user answers a
// backend-emitted show-confirm prompt (cloud workspace conflict, steal, …).
func (a *App) ResolveFrontendConfirm(id string, confirmed bool) error {
	return resolveFrontendConfirm(id, confirmed)
}

// ResolveCriticalConfirm is called by the desktop frontend when the user
// responds to a critical-risk skill installation confirmation prompt.
// Returns an error if the confirmation has expired or the handler is unavailable,
// so the frontend can show appropriate feedback.
func (a *App) ResolveCriticalConfirm(confirmID string, confirmed bool) error {
	if err := a.resolveSkillInstallConfirm(confirmID, confirmed); err == nil {
		return nil
	} else if strings.HasPrefix(confirmID, "skill_install_") {
		return err
	}
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return fmt.Errorf("message handler not available")
	}
	return handler.ResolveCriticalConfirm(confirmID, confirmed)
}

// ResolveScopeApproval handles the user's response to a SubAgent scope approval prompt.
// decision: "deny", "allow_once", "allow_task", "allow_dir", or "full_access"
func (a *App) ResolveScopeApproval(approvalID string, decision string) {
	ResolveScopeApproval(approvalID, decision)
}

// ---------------------------------------------------------------------------
// Background Loop Wails bindings
// ---------------------------------------------------------------------------

// SSHBackgroundTaskView is the frontend-safe shape for SSH exec_background
// tasks. It intentionally describes commands, not SSH session loops.
type SSHBackgroundTaskView struct {
	TaskID     string                         `json:"task_id"`
	SessionID  string                         `json:"session_id"`
	TaskRole   string                         `json:"task_role,omitempty"`
	Status     remote.SSHBackgroundTaskStatus `json:"status"`
	StartedAt  string                         `json:"started_at"`
	MirrorFile string                         `json:"mirror_file,omitempty"`
}

// ListBackgroundLoops returns all active background loops for the frontend.
func (a *App) ListBackgroundLoops() []BackgroundLoopView {
	hubClient := a.hubClient()
	if hubClient == nil {
		return nil
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.bgManager == nil {
		return nil
	}
	return handler.bgManager.ListViews()
}

// ListSSHBackgroundTasks returns SSH exec_background tasks for the frontend.
func (a *App) ListSSHBackgroundTasks() []SSHBackgroundTaskView {
	hubClient := a.hubClient()
	if hubClient == nil {
		return nil
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.bgTaskMgr == nil {
		return nil
	}
	ownerID := strings.TrimSpace(a.defaultManualPolicyOwnerID())
	tasks := handler.bgTaskMgr.ListTasks()
	views := make([]SSHBackgroundTaskView, 0, len(tasks))
	for _, task := range tasks {
		if ownerID == "" && strings.TrimSpace(task.OwnerID) != "" {
			continue
		}
		if ownerID != "" && !remote.SSHBackgroundTaskOwnerMatches(task.OwnerID, ownerID) {
			continue
		}
		if task.Status.IsActive() && (task.LastCheck.IsZero() || time.Since(task.LastCheck) > 15*time.Second) {
			handler.bgTaskMgr.RefreshTaskStatusAsyncForOwner(task.TaskID, 5, ownerID)
		}
		views = append(views, SSHBackgroundTaskView{
			TaskID:     task.TaskID,
			SessionID:  task.SessionID,
			TaskRole:   task.TaskRole,
			Status:     task.Status,
			StartedAt:  task.StartedAt.Format(time.RFC3339),
			MirrorFile: task.MirrorFile,
		})
	}
	return views
}

// StopAllBackgroundLoops stops all running background loops.
// Returns the list of stopped loop IDs.
func (a *App) StopAllBackgroundLoops() []string {
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.bgManager == nil {
		return nil
	}
	// Snapshot IDs of running/paused loops before stopping.
	views := handler.bgManager.ListViews()
	var ids []string
	for _, v := range views {
		if v.Status == LoopStateRunning || v.Status == LoopStatePaused {
			ids = append(ids, v.ID)
		}
	}
	handler.bgManager.StopAll()
	return ids
}

// StopAllBackgroundTasks stops all background loops AND all active remote
// sessions (AI coding sessions). Returns the total number of items stopped.
func (a *App) StopAllBackgroundTasks() int {
	stopped := 0

	// 1. Stop background loops
	loopIDs := a.StopAllBackgroundLoops()
	stopped += len(loopIDs)

	// 2. Kill all active remote sessions
	if a.remoteSessions != nil {
		killed := a.remoteSessions.KillAllActive()
		stopped += len(killed)
	}

	return stopped
}

// DismissRemoteSession removes a terminated session from the session manager
// so it no longer appears in the session list. Returns an error if the session
// is still active.
func (a *App) DismissRemoteSession(sessionID string) error {
	if a.remoteSessions == nil {
		return fmt.Errorf("session manager not initialized")
	}
	if ok := a.remoteSessions.RemoveTerminated(sessionID); !ok {
		return fmt.Errorf("session %s not found or still active", sessionID)
	}
	return nil
}

// StopBackgroundLoop gracefully stops a background loop by ID.
func (a *App) StopBackgroundLoop(loopID string) error {
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("background loop manager not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.bgManager == nil {
		return fmt.Errorf("background loop manager not initialized")
	}
	handler.bgManager.Stop(loopID)
	return nil
}

// ContinueBackgroundLoop sends additional rounds to a paused loop.
func (a *App) ContinueBackgroundLoop(loopID string, additionalRounds int) error {
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("background loop manager not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.bgManager == nil {
		return fmt.Errorf("background loop manager not initialized")
	}
	return handler.bgManager.SendContinue(loopID, additionalRounds)
}

// GetBackgroundLoopOutput returns the terminal output lines for a background
// loop's associated session. For SSH-type loops, it reads from the SSH session
// manager; for other types, it falls back to the remote session manager.
func (a *App) GetBackgroundLoopOutput(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	// Try SSH session manager first (SSH loops store sessions there).
	hubClient := a.hubClient()
	if hubClient != nil {
		handler := hubClient.ensureIMHandler()
		if handler.sshMgr != nil {
			if sess, ok := handler.sshMgr.Get(sessionID); ok {
				return sess.PreviewTail(2000)
			}
		}
	}
	// Fall back to remote session manager.
	if a.remoteSessions != nil {
		if sess, ok := a.remoteSessions.Get(sessionID); ok {
			sess.mu.RLock()
			out := make([]string, len(sess.RawOutputLines))
			copy(out, sess.RawOutputLines)
			sess.mu.RUnlock()
			return out
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Agent Skill compatibility Wails bindings
// ---------------------------------------------------------------------------

// ImportAgentSkillDir imports an Anthropic Agent Skills directory (SKILL.md)
// and registers it as a local NL Skill (Wails binding).
func (a *App) ImportAgentSkillDir(skillDir string) (string, error) {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "import", "source": "agent_skill_dir", "path": skillDir}); err != nil {
		return "", err
	}
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return "", fmt.Errorf("skill executor not initialized")
	}
	entry, err := ImportAgentSkill(skillDir)
	if err != nil {
		return "", err
	}
	report, err := a.scanAndAdmitSkillBeforeRegister(context.Background(), entry, "agent skill directory import")
	if err != nil {
		return "", err
	}
	if a.skillNameAlreadyRegistered(entry.Name) {
		return "", fmt.Errorf("skill %q already exists", entry.Name)
	}
	if err := a.commitNLSkillDefinitionAfterAdmission(
		context.Background(), *entry,
		"agent_skill_import", "skill:definition_agent_skill_imported", true,
		"operator", report,
	); err != nil {
		return "", err
	}
	return entry.Name, nil
}

// ExportAgentSkillDir exports a local NL Skill to Anthropic Agent Skills
// format (SKILL.md + scripts/) in the specified output directory (Wails binding).
func (a *App) ExportAgentSkillDir(skillName string, outputDir string) error {
	a.ensureRemoteInfra()
	if a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	skills := a.skillExecutor.loadSkills()
	for _, s := range skills {
		if s.Name == skillName {
			return ExportAgentSkill(s, outputDir, a)
		}
	}
	return fmt.Errorf("skill %q not found", skillName)
}

// ---------------------------------------------------------------------------
// Pasted image save Wails binding
// ---------------------------------------------------------------------------

// SavePastedImage saves a base64-encoded image to a temporary file and returns
// the absolute file path. The image is stored in os.TempDir()/maclaw-paste/
// with a timestamped filename.
func (a *App) SavePastedImage(base64Data string, extension string) (string, error) {
	// Normalize extension: lowercase, strip leading dot.
	ext := strings.ToLower(strings.TrimSpace(extension))
	ext = strings.TrimPrefix(ext, ".")

	// Validate extension against whitelist.
	allowedExts := map[string]bool{
		"png": true, "jpg": true, "jpeg": true,
		"gif": true, "webp": true, "bmp": true,
	}
	if !allowedExts[ext] {
		return "", fmt.Errorf("unsupported image extension: %s", ext)
	}

	// Validate base64 data size (<= 50MB before decoding).
	const maxBase64Size = 50 * 1024 * 1024 // 50MB
	if len(base64Data) > maxBase64Size {
		return "", fmt.Errorf("image data too large (max 50MB)")
	}

	// Create temp directory.
	tempDir := filepath.Join(os.TempDir(), "maclaw-paste")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create temp directory: %w", err)
	}

	// Generate timestamped filename with random suffix.
	now := time.Now()
	randBytes := make([]byte, 2)
	if _, err := rand.Read(randBytes); err != nil {
		return "", fmt.Errorf("failed to generate random suffix: %w", err)
	}
	randHex := fmt.Sprintf("%x", randBytes)
	fileName := fmt.Sprintf("paste_%s_%s.%s", now.Format("20060102_150405"), randHex, ext)

	// Decode base64 data.
	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return "", fmt.Errorf("invalid base64 data: %w", err)
	}

	// Write to file.
	filePath := filepath.Join(tempDir, fileName)
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return "", fmt.Errorf("failed to write image file: %w", err)
	}

	// Return absolute path.
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return filePath, nil // fallback to non-absolute path
	}
	return absPath, nil
}

// SavePastedFile saves a base64-encoded clipboard file to a temporary file and
// returns the absolute path. It is used when the WebView clipboard does not
// expose a direct local filesystem path for a pasted file.
func (a *App) SavePastedFile(base64Data string, fileName string, mimeType string) (string, error) {
	safeName := sanitizePastedFileName(fileName)
	if safeName == "" {
		safeName = "pasted-file"
	}

	const maxBase64Size = 100 * 1024 * 1024
	if len(base64Data) > maxBase64Size {
		return "", fmt.Errorf("file data too large (max 100MB)")
	}

	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return "", fmt.Errorf("invalid base64 data: %w", err)
	}

	tempDir := filepath.Join(os.TempDir(), "maclaw-paste")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create temp directory: %w", err)
	}

	now := time.Now()
	randBytes := make([]byte, 2)
	if _, err := rand.Read(randBytes); err != nil {
		return "", fmt.Errorf("failed to generate random suffix: %w", err)
	}
	randHex := fmt.Sprintf("%x", randBytes)
	ext := filepath.Ext(safeName)
	base := strings.TrimSuffix(safeName, ext)
	if base == "" {
		base = "pasted-file"
	}
	if ext == "" {
		ext = pastedFileExtensionFromMIME(mimeType)
	}
	filePath := filepath.Join(tempDir, fmt.Sprintf("paste_%s_%s_%s%s", now.Format("20060102_150405"), randHex, base, ext))

	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return "", fmt.Errorf("failed to write pasted file: %w", err)
	}

	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return filePath, nil
	}
	return absPath, nil
}

func sanitizePastedFileName(fileName string) string {
	normalizedPath := strings.ReplaceAll(strings.TrimSpace(fileName), "\\", "/")
	name := strings.TrimSpace(filepath.Base(normalizedPath))
	if name == "." || name == string(filepath.Separator) {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		if r < 32 {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if len([]rune(name)) > 180 {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		if len(ext) > 20 {
			ext = ""
		}
		limit := 180 - len(ext)
		if limit < 1 {
			limit = 1
		}
		baseRunes := []rune(base)
		if len(baseRunes) > limit {
			base = string(baseRunes[:limit])
		}
		name = base + ext
	}
	return name
}

func pastedFileExtensionFromMIME(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "application/json":
		return ".json"
	case "application/zip", "application/x-zip-compressed":
		return ".zip"
	case "application/msword":
		return ".doc"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx"
	case "application/vnd.ms-excel":
		return ".xls"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.ms-powerpoint":
		return ".ppt"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx"
	default:
		return ""
	}
}

// ReadErrorLog reads maclaw.log and returns only lines
// containing error-level keywords. Returns the most recent 500 error lines
// in reverse chronological order (newest first).
func (a *App) ReadErrorLog() ([]string, error) {
	return readErrorLogTail(filepath.Join(corelib.MaclawLogsDir(), "maclaw.log"), 500)
}

const (
	errorLogTailChunkSize = 64 * 1024
	errorLogMaxLineBytes  = 64 * 1024
)

func readErrorLogTail(path string, limit int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("cannot open log file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("error reading log file: %w", err)
	}
	if limit <= 0 || info.Size() == 0 {
		return nil, nil
	}

	var errors []string
	var pending []byte
	var pendingHead []byte
	pendingError := false
	const patternOverlap = len("[error]") - 1
	prepend := func(prefix []byte) {
		combined := make([]byte, len(prefix)+len(pending))
		copy(combined, prefix)
		copy(combined[len(prefix):], pending)
		if len(combined) > errorLogMaxLineBytes {
			combined = combined[:errorLogMaxLineBytes]
		}
		pending = combined

		boundaryPrefix := prefix
		if len(boundaryPrefix) > patternOverlap {
			boundaryPrefix = boundaryPrefix[len(boundaryPrefix)-patternOverlap:]
		}
		boundary := make([]byte, 0, len(boundaryPrefix)+len(pendingHead))
		boundary = append(boundary, boundaryPrefix...)
		boundary = append(boundary, pendingHead...)
		pendingError = pendingError ||
			classifyAppLogLine(string(prefix)) == appLogLineError ||
			classifyAppLogLine(string(boundary)) == appLogLineError

		head := make([]byte, 0, len(prefix)+len(pendingHead))
		head = append(head, prefix...)
		head = append(head, pendingHead...)
		if len(head) > patternOverlap {
			head = head[:patternOverlap]
		}
		pendingHead = head
	}
	trimCR := func(line []byte) []byte {
		if len(line) > 0 && line[len(line)-1] == '\r' {
			return line[:len(line)-1]
		}
		return line
	}
	collect := func() {
		if pendingError {
			errors = append(errors, string(pending))
		}
		pending = nil
		pendingHead = nil
		pendingError = false
	}

	for end := info.Size(); end > 0 && len(errors) < limit; {
		start := end - errorLogTailChunkSize
		if start < 0 {
			start = 0
		}
		chunk := make([]byte, int(end-start))
		n, readErr := f.ReadAt(chunk, start)
		if readErr != nil {
			return nil, fmt.Errorf("error reading log file: %w", readErr)
		}
		data := make([]byte, 0, n+len(pending))
		data = append(data, chunk[:n]...)
		data = append(data, pending...)
		pending = nil

		lineEnd := len(data)
		for i := len(data) - 1; i >= 0 && len(errors) < limit; i-- {
			if data[i] != '\n' {
				continue
			}
			prepend(trimCR(data[i+1 : lineEnd]))
			collect()
			lineEnd = i
		}
		if len(errors) >= limit {
			break
		}
		prepend(trimCR(data[:lineEnd]))
		if start == 0 {
			collect()
		}
		end = start
	}
	return errors, nil
}

// ---------------------------------------------------------------------------
// IM Audit Store - Wails bindings
// ---------------------------------------------------------------------------

// ensureIMAuditStore lazily initializes the IM audit SQLite store.
func (a *App) ensureIMAuditStore() {
	a.imAuditStoreMu.Do(func() {
		dbPath := filepath.Join(a.GetDataDir(), "im_audit.db")
		store, err := NewIMAuditStore(dbPath)
		if err != nil {
			log.Printf("[im-audit] failed to open store: %v", err)
			return
		}
		store.cleanupWG.Add(1)
		a.imAuditStore = store
		go func() {
			defer store.cleanupWG.Done()
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-store.closing:
				return
			}
			select {
			case <-store.closing:
				return
			default:
			}
			n, paths, deleteErr := store.DeleteBeforeWithAttachmentPaths(imAuditRetentionDays)
			if deleteErr != nil {
				log.Printf("[im-audit] auto cleanup: %v", deleteErr)
			} else if n > 0 {
				log.Printf("[im-audit] auto cleanup: removed %d records", n)
			}
			a.cleanupIMAuditAttachmentPaths(paths)
			select {
			case <-store.closing:
				return
			default:
			}
			a.cleanupOrphanIMAuditAttachments(store)
		}()
	})
}

// getIMAuditStore returns the audit store, initializing if needed.
func (a *App) getIMAuditStore() *IMAuditStore {
	a.ensureIMAuditStore()
	return a.imAuditStore
}

// QueryIMAuditMessages returns paginated IM audit messages (Wails binding).
func (a *App) QueryIMAuditMessages(platform, userID, keyword string, page int) (*IMAuditQueryResult, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return &IMAuditQueryResult{Messages: []IMAuditMessage{}, PageSize: imAuditPageSize}, nil
	}
	return store.Query(platform, userID, keyword, page)
}

// QueryIMAuditMessagesForBot returns history isolated to one Lansenger bot profile.
func (a *App) QueryIMAuditMessagesForBot(botID, userID, keyword string, page int) (*IMAuditQueryResult, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return &IMAuditQueryResult{Messages: []IMAuditMessage{}, PageSize: imAuditPageSize}, nil
	}
	return store.QueryForBot("lansenger", botID, userID, keyword, page)
}

// DeleteIMAuditMessagesBefore removes IM audit messages older than N days (Wails binding).
func (a *App) DeleteIMAuditMessagesBefore(days int) (int64, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return 0, nil
	}
	deleted, paths, err := store.DeleteBeforeWithAttachmentPaths(days)
	if err != nil {
		return 0, err
	}
	a.cleanupIMAuditAttachmentPaths(paths)
	return deleted, nil
}

// ExportIMAuditCSV exports matching IM audit messages to CSV and returns the file path (Wails binding).
func (a *App) ExportIMAuditCSV(platform, userID, keyword string) (string, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return "", fmt.Errorf("audit store not available")
	}
	outputDir := a.GetTempDir()
	return store.ExportCSV(platform, userID, keyword, outputDir)
}

// ExportIMAuditCSVForBot exports history isolated to one Lansenger bot profile.
func (a *App) ExportIMAuditCSVForBot(botID, userID, keyword string) (string, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return "", fmt.Errorf("audit store not available")
	}
	return store.ExportCSVForBot("lansenger", botID, userID, keyword, a.GetTempDir())
}

// GetIMAuditUsers returns distinct user IDs for the given platform (Wails binding).
func (a *App) GetIMAuditUsers(platform string) ([]string, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return []string{}, nil
	}
	return store.ListUsers(platform)
}

// GetIMAuditUsersForBot returns history participants for one Lansenger bot profile.
func (a *App) GetIMAuditUsersForBot(botID string) ([]string, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return []string{}, nil
	}
	return store.ListUsersForBot("lansenger", botID)
}

// GetIMAuditStats returns per-platform message count statistics (Wails binding).
func (a *App) GetIMAuditStats() (*IMAuditStats, error) {
	store := a.getIMAuditStore()
	if store == nil {
		return &IMAuditStats{}, nil
	}
	return store.Stats()
}
