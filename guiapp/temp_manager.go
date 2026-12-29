package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	systemCleanupScopeDataDir   = "data_dir"
	systemCleanupScopeWorkspace = "workspace"
	systemCleanupScopeOSTemp    = "os_temp"
	systemCleanupScopeWebview   = "webview"

	// TTL bounds for app-owned temp subtrees inside <MaclawBaseDir>/temp.
	// Live items stay protected while recent or active; once past these TTLs
	// they are treated as orphaned leftovers so crashes or abandoned jobs
	// cannot occupy disk space indefinitely.
	appTempStagedInputTTL      = 24 * time.Hour
	appTempMigrationTTL        = 24 * time.Hour
	appTempPendingBugReportTTL = 7 * 24 * time.Hour
	dataDirSkillPrevTTL        = 24 * time.Hour
	toolResultAutoRetention    = 24 * time.Hour
	imTempFileAutoRetention    = 24 * time.Hour
	codingCheckpointOrphanTTL  = 14 * 24 * time.Hour

	appTempWorktreesName      = "maclaw-worktrees"
	toolResultStoreKeyName    = ".store.key"
	databaseResultKeyName     = ".results.key"
	dataDirOrphanScanMaxDepth = 3
)

// systemCleanupCategoryScope groups each category by storage location so the
// settings UI can separate data-directory temporary files from workspace and
// OS-temp leftovers.
func systemCleanupCategoryScope(id string) string {
	switch id {
	case systemCleanupCatToolPackages,
		systemCleanupCatAppTemp,
		systemCleanupCatDataStaging,
		systemCleanupCatToolResults,
		systemCleanupCatDebugDumps,
		systemCleanupCatIMTempFiles,
		systemCleanupCatIndex,
		systemCleanupCatLLMPartials:
		return systemCleanupScopeDataDir
	case systemCleanupCatSkillTemp:
		return systemCleanupScopeWorkspace
	case systemCleanupCatWebview:
		return systemCleanupScopeWebview
	default:
		return systemCleanupScopeOSTemp
	}
}

// listAppTempTargets enumerates cleanable entries under <MaclawBaseDir>/temp.
// Active git worktrees (maclaw-worktrees) are always preserved. App-owned
// staging subtrees (app-inputs, user-data-migration, and a live pending
// bug-report upload + archive) are preserved while live/fresh, and any
// orphaned entries past their TTL are surfaced as cleanable targets so
// crashed or abandoned jobs cannot leak disk space forever.
func listAppTempTargets(root string, now time.Time) []cleanupTarget {
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	pendingValid, pendingArchive := inspectPendingBugReport(root, now)
	var out []cleanupTarget
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(root, name)
		if !cleanupChildPath(root, path) {
			continue
		}

		// Active remote coding git worktrees live here and are managed by
		// remote_workspace.go. Never wipe them during temp cleanup.
		if strings.EqualFold(name, appTempWorktreesName) {
			continue
		}

		// Pending bug-report metadata and its referenced diagnostics archive
		// stay while the retry window is active and the archive still exists.
		// Once expired or broken (missing archive), both become cleanable.
		if strings.EqualFold(name, appTempPendingUploadName) {
			if pendingValid {
				continue
			}
			out = append(out, cleanupTarget{category: systemCleanupCatAppTemp, path: path})
			continue
		}
		if pendingValid && pendingArchive != "" && strings.EqualFold(name, pendingArchive) {
			continue
		}

		// Staged app input uploads stay for 24 hours; older directories are
		// orphaned leftovers even if no new upload ever runs the inline sweep.
		if strings.EqualFold(name, appTempInputsName) {
			out = append(out, listExpiredSubtreeChildren(path, systemCleanupCatAppTemp, now, appTempStagedInputTTL)...)
			continue
		}

		// User-data migration staging directories stay while a migration job
		// is active or within 24 hours; older directories from crashed or
		// abandoned migrations become cleanable.
		if strings.EqualFold(name, appTempMigrationName) {
			if userDataMigrationJobRunning() {
				continue
			}
			out = append(out, listExpiredSubtreeChildren(path, systemCleanupCatAppTemp, now, appTempMigrationTTL)...)
			continue
		}

		out = append(out, cleanupTarget{category: systemCleanupCatAppTemp, path: path})
	}
	return out
}

// inspectPendingBugReport reports whether pending-bug-report-upload.json
// represents a live, retryable upload (valid metadata, referenced archive
// present inside root, and younger than appTempPendingBugReportTTL).
func inspectPendingBugReport(root string, now time.Time) (bool, string) {
	metaPath := filepath.Join(root, appTempPendingUploadName)
	metaInfo, err := os.Lstat(metaPath)
	if err != nil {
		return false, ""
	}
	archiveName := pendingBugReportArchiveName(root)
	if archiveName == "" {
		// Unparseable or missing ZipPath: keep only if very fresh (e.g. being written).
		return cleanupModRecent(metaInfo.ModTime(), now, systemCleanupAutoGrace), ""
	}
	archivePath := filepath.Join(root, archiveName)
	archiveInfo, err := os.Lstat(archivePath)
	if err != nil {
		// Referenced archive no longer exists; keep metadata only if fresh,
		// otherwise let cleanup remove the dangling record.
		return cleanupModRecent(metaInfo.ModTime(), now, systemCleanupAutoGrace), ""
	}
	latest := metaInfo.ModTime()
	if archiveInfo.ModTime().After(latest) {
		latest = archiveInfo.ModTime()
	}
	if !latest.IsZero() && now.Sub(latest) >= appTempPendingBugReportTTL {
		return false, ""
	}
	return true, archiveName
}

// listExpiredSubtreeChildren lists direct children of dir whose latest
// modification time (including nested files) is at least maxAge old.
func listExpiredSubtreeChildren(dir, category string, now time.Time, maxAge time.Duration) []cleanupTarget {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []cleanupTarget
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if !cleanupChildPath(dir, path) {
			continue
		}
		if pathHasRecentActivity(path, now, maxAge) {
			continue
		}
		out = append(out, cleanupTarget{
			category:   category,
			path:       path,
			autoMinAge: maxAge,
		})
	}
	return out
}

// pathHasRecentActivity returns true if path itself or any nested entry inside
// path (without following symlinks/junctions outside path) has a modification
// time younger than maxAge, or cannot be inspected safely.
func pathHasRecentActivity(path string, now time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil {
		return true
	}
	if cleanupModRecent(info.ModTime(), now, maxAge) {
		return true
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	seen := map[string]struct{}{}
	cleanupMarkSeen(seen, path)
	return dirHasRecentActivity(path, path, now, maxAge, seen, 0)
}

func dirHasRecentActivity(root, dir string, now time.Time, maxAge time.Duration, seen map[string]struct{}, depth int) bool {
	if depth > 8 {
		return true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return true
		}
		if cleanupModRecent(info.ModTime(), now, maxAge) {
			return true
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		resolved, inside := cleanupResolveInside(root, child)
		if !inside || cleanupAlreadySeen(seen, child, resolved) {
			continue
		}
		cleanupMarkSeen(seen, child)
		if dirHasRecentActivity(root, child, now, maxAge, seen, depth+1) {
			return true
		}
	}
	return false
}

// listDataStagingTargets collects temporary staging directories and orphaned
// atomic-write / interrupted-download temp leftovers inside <base> and
// <base>/data. User data, databases, config files, and live workspaces are
// never targeted.
func listDataStagingTargets(roots systemCleanupRoots, now time.Time) []cleanupTarget {
	if now.IsZero() {
		now = time.Now()
	}
	var out []cleanupTarget
	seen := map[string]struct{}{}
	appendUnique := func(targets ...cleanupTarget) {
		for _, t := range targets {
			if t.path == "" {
				continue
			}
			key := cleanupSeenKey(t.path)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, t)
		}
	}

	baseDir := roots.managedBaseDir()
	migrationPending := hasActiveDataDirMigration(baseDir)

	if dataDir := roots.managedDataDir(); dataDir != "" {
		// 1. Known temporary / staging subdirectories under <base>/data.
		appendUnique(listChildTargets(filepath.Join(dataDir, "file-companion", "work"), systemCleanupCatDataStaging, nil)...)
		appendUnique(listChildTargets(filepath.Join(dataDir, "file-companion", "pull-staging"), systemCleanupCatDataStaging, nil)...)
		appendUnique(listChildTargets(filepath.Join(dataDir, "skills_staging"), systemCleanupCatDataStaging, nil)...)
		appendUnique(listChildTargets(filepath.Join(dataDir, "expert-market-drafts"), systemCleanupCatDataStaging, nil)...)
		appendUnique(listChildTargets(filepath.Join(dataDir, "pet-store-drafts"), systemCleanupCatDataStaging, nil)...)

		// 2. Expired .prev skill rollback backups (> 24h) under <base>/data/skills.
		skillsDir := filepath.Join(dataDir, "skills")
		if entries, err := os.ReadDir(skillsDir); err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if !strings.HasSuffix(strings.ToLower(name), ".prev") {
					continue
				}
				path := filepath.Join(skillsDir, name)
				if !cleanupChildPath(skillsDir, path) {
					continue
				}
				if pathHasRecentActivity(path, now, dataDirSkillPrevTTL) {
					continue
				}
				appendUnique(cleanupTarget{
					category:   systemCleanupCatDataStaging,
					path:       path,
					autoMinAge: dataDirSkillPrevTTL,
				})
			}
		}

		// 3. Direct data-dir orphan temp files/dirs (non-recursive at dataDir root,
		// plus bounded scans of MaClaw-owned internal metadata subdirs).
		appendUnique(scanDirForOrphanTemps(dataDir, systemCleanupCatDataStaging, 0, migrationPending)...)
		internalSubdirs := []struct {
			rel      string
			maxDepth int
		}{
			{rel: "file-companion", maxDepth: 0},
			{rel: filepath.Join("file-companion", "results"), maxDepth: 2},
			{rel: filepath.Join("file-companion", "projects"), maxDepth: 0},
			{rel: filepath.Join("file-companion", "figures"), maxDepth: 2},
			{rel: "skills", maxDepth: 0},
			{rel: "runtime", maxDepth: 2},
			{rel: "group-discussions", maxDepth: 2},
			{rel: "latex-templates", maxDepth: 1},
			{rel: "skill_artifacts", maxDepth: 2},
		}
		for _, sub := range internalSubdirs {
			dir := filepath.Join(dataDir, sub.rel)
			if pathWithinDir(dataDir, dir) {
				appendUnique(scanDirForOrphanTemps(dir, systemCleanupCatDataStaging, sub.maxDepth, migrationPending)...)
			}
		}
	}

	if baseDir != "" {
		// Top-level base dir orphan temp files (e.g. .migrated_to.tmp,
		// .data_migration_journal.json.tmp, .maclaw_write_check-*).
		appendUnique(scanDirForOrphanTemps(baseDir, systemCleanupCatDataStaging, 0, migrationPending)...)
		baseSubdirs := []struct {
			rel      string
			maxDepth int
		}{
			{rel: "semantic-routing", maxDepth: 1},
			{rel: "skill_evolution", maxDepth: 1},
			{rel: "update", maxDepth: 1},
			{rel: "pet-packs", maxDepth: 0},
		}
		for _, sub := range baseSubdirs {
			dir := filepath.Join(baseDir, sub.rel)
			if pathWithinDir(baseDir, dir) {
				appendUnique(scanDirForOrphanTemps(dir, systemCleanupCatDataStaging, sub.maxDepth, migrationPending)...)
			}
		}
	}

	return out
}

func hasActiveDataDirMigration(baseDir string) bool {
	if baseDir == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(baseDir, dataDirMigrationJournalName))
	return err == nil
}

// scanDirForOrphanTemps scans dir up to maxDepth for interrupted atomic-write
// and staging temp artifacts matching strict MaClaw naming patterns. It never
// follows symlinks or directory junctions and never touches databases, WAL/SHM
// journals, or user files.
func scanDirForOrphanTemps(root string, category string, maxDepth int, migrationPending bool) []cleanupTarget {
	if root == "" || unsafeCleanupRoot(root) {
		return nil
	}
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil
	}
	if maxDepth > dataDirOrphanScanMaxDepth {
		maxDepth = dataDirOrphanScanMaxDepth
	}
	seen := map[string]struct{}{}
	cleanupMarkSeen(seen, root)
	var out []cleanupTarget
	scanOrphanDir(root, root, category, 0, maxDepth, migrationPending, seen, &out)
	return out
}

func scanOrphanDir(root, dir, category string, depth, maxDepth int, migrationPending bool, seen map[string]struct{}, out *[]cleanupTarget) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		isLink := info.Mode()&os.ModeSymlink != 0
		isDir := info.IsDir() && !isLink

		if isDataDirOrphanTempName(name, isDir, migrationPending) {
			if pathWithinDir(root, path) && !sameCleanupPath(root, path) {
				*out = append(*out, cleanupTarget{category: category, path: path})
			}
			continue
		}

		if !isDir || depth >= maxDepth {
			continue
		}
		if isProtectedOrphanScanDir(name) {
			continue
		}
		resolved, inside := cleanupResolveInside(root, path)
		if !inside || cleanupAlreadySeen(seen, path, resolved) {
			continue
		}
		cleanupMarkSeen(seen, path)
		scanOrphanDir(root, path, category, depth+1, maxDepth, migrationPending, seen, out)
	}
}

func isProtectedOrphanScanDir(name string) bool {
	switch strings.ToLower(name) {
	case "tasks",
		"cloud-workspaces",
		"cloud-workspaces-readonly",
		"knowledge_assets",
		"library-files",
		"tools",
		"node",
		"runtimes",
		"workspace",
		"plugins",
		"models",
		"fonts",
		"bin",
		"logs",
		"trajectories",
		"recordings",
		"temp",
		"cache",
		"tool_results",
		"database_results",
		"im_files",
		"asr_dump",
		"record_dump":
		return true
	default:
		return false
	}
}

// isDataDirOrphanTempName matches ONLY well-known temporary, partial-download,
// or atomic-write artifact names created by MaClaw inside its data directory.
// Database files, WAL/SHM/journal sidecars, keys, and normal data files are
// strictly rejected.
func isDataDirOrphanTempName(name string, isDir bool, migrationPending bool) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	lower := strings.ToLower(name)
	// Hard deny-list for SQLite files, encryption/signing keys, and migration markers.
	if strings.HasSuffix(lower, ".db") ||
		strings.HasSuffix(lower, ".db-wal") ||
		strings.HasSuffix(lower, ".db-shm") ||
		strings.HasSuffix(lower, ".db-journal") ||
		strings.HasSuffix(lower, ".key") ||
		lower == toolResultStoreKeyName ||
		lower == databaseResultKeyName ||
		lower == ".migrated_to" ||
		lower == dataDirMigrationJournalName ||
		lower == "config.json" ||
		lower == "config.json.migrated.bak" {
		return false
	}

	if isDir {
		if strings.HasSuffix(lower, ".tmp-dshconvert") {
			return true
		}
		for _, prefix := range dataDirOrphanDirPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
		return false
	}

	if strings.HasSuffix(lower, dataDirMigrationTempSuffix) {
		return !migrationPending
	}

	// File suffixes produced by atomic writers and resumable downloaders.
	if strings.HasSuffix(lower, ".tmp") ||
		strings.HasSuffix(lower, ".part") ||
		strings.HasSuffix(lower, ".migrating.tmp") ||
		strings.HasSuffix(lower, ".maclaw-tmp") ||
		strings.HasSuffix(lower, ".maclawpart") ||
		strings.HasSuffix(lower, ".maclaw-incomplete") ||
		strings.Contains(lower, ".tmp-") ||
		isAtomicDotTmpName(lower) ||
		isMaclawNumericTempName(lower) {
		return true
	}
	for _, prefix := range dataDirOrphanFilePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// isMaclawNumericTempName matches os.CreateTemp(dir, ".maclaw-*") write probes
// (strictly digits after ".maclaw-") without ever matching dotfiles such as
// ".maclaw-cloudignore".
func isMaclawNumericTempName(lower string) bool {
	const prefix = ".maclaw-"
	if !strings.HasPrefix(lower, prefix) {
		return false
	}
	return allASCIIDigits(lower[len(prefix):])
}

// isAtomicDotTmpName matches corelib/fileutil.AtomicWriteFile's ".tmp<digits>"
// and corelib/recovery's "<file>.tmp<digits>" temp filenames.
func isAtomicDotTmpName(lower string) bool {
	if strings.HasPrefix(lower, ".tmp") && len(lower) > 4 {
		rest := lower[4:]
		if allASCIIAlnumOrSep(rest) && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	if idx := strings.LastIndex(lower, ".tmp"); idx > 0 && idx+4 < len(lower) {
		rest := lower[idx+4:]
		if rest[0] >= '0' && rest[0] <= '9' && allASCIIDigits(rest) {
			return true
		}
	}
	return false
}

func allASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func allASCIIAlnumOrSep(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

var (
	dataDirOrphanDirPrefixes = []string{
		"ppt-import-preview-",
		"teaching-stage-",
		"paper-stage-",
		"incoming-",
		".skill-import-",
		".skill-install-",
		".skill-rollback-",
		".archive-staging-",
		".archive-merge-stage-",
		".archive-replace-",
		".archive-replace-backup-",
		".image-asset-",
		".catalog-stage-",
		".maclaw-app-dep-update-",
		".maclaw-dl-",
		".sealed-files-",
		".unseal-files-",
	}
	dataDirOrphanFilePrefixes = []string{
		".tmp_atomic_",
		".tmp_mcp_grant_",
		".mcp-tmp-",
		".download-",
		".remote-",
		".maclaw-cloud-download-",
		".maclaw-export-",
		".maclawpart-",
		".maclaw_write_check-",
		".skill-delete-",
		".archive-create-",
		".archive-merge-",
		".tpl-",
		".clip-",
		".inline-text-",
		"hubcenter_pubkey-",
		"bubao_profile_briefing-",
	}
)

// listToolResultTargets enumerates spilled tool output handles, persisted
// database query cursor caches, downloaded remote skill artifact caches,
// regenerable PPT style cover thumbnails, and expired (>14d) coding checkpoint
// sidecar snapshots. Encryption key files (.store.key and .results.key) are
// strictly preserved.
func listToolResultTargets(roots systemCleanupRoots, now time.Time) []cleanupTarget {
	if now.IsZero() {
		now = time.Now()
	}
	var out []cleanupTarget

	if dataDir := roots.managedDataDir(); dataDir != "" {
		// Spilled tool_results handles (<base>/data/tool_results/*).
		// Keep .store.key forever so encrypted handles remain decryptable.
		toolResultsDir := filepath.Join(dataDir, "tool_results")
		for _, target := range listChildTargets(toolResultsDir, systemCleanupCatToolResults, map[string]struct{}{
			toolResultStoreKeyName: {},
		}) {
			target.autoMinAge = toolResultAutoRetention
			out = append(out, target)
		}

		// Downloaded remote skill artifact cache (<base>/data/skill_artifacts/cache/*).
		out = append(out, listChildTargets(filepath.Join(dataDir, "skill_artifacts", "cache"), systemCleanupCatToolResults, nil)...)

		// Regenerable PPT style preview thumbnails (<base>/data/ppt_style_previews/*).
		out = append(out, listChildTargets(filepath.Join(dataDir, "ppt_style_previews"), systemCleanupCatToolResults, nil)...)

		// Expired coding checkpoint sidecars (>14d) under <base>/data/coding_checkpoints/<user>/<label>.
		out = append(out, listExpiredCodingCheckpoints(filepath.Join(dataDir, "coding_checkpoints"), now)...)

		// Persisted database query cursors placed under <base>/data/database_results.
		// Keep .results.key forever so active cursors remain readable.
		out = append(out, listChildTargets(filepath.Join(dataDir, "database_results"), systemCleanupCatToolResults, map[string]struct{}{
			databaseResultKeyName: {},
		})...)
	}

	// Persisted database query cursors (<base>/database_results/*.enc & *.enc.tmp).
	// Keep .results.key forever so active cursors remain readable.
	if baseDir := roots.managedBaseDir(); baseDir != "" {
		dbResultsDir := filepath.Join(baseDir, "database_results")
		out = append(out, listChildTargets(dbResultsDir, systemCleanupCatToolResults, map[string]struct{}{
			databaseResultKeyName: {},
		})...)
	}

	return out
}

// listExpiredCodingCheckpoints enumerates expired (>14d) checkpoint label
// directories under <base>/data/coding_checkpoints/<userKey>/<label>, so an
// active checkpoint for a user does not prevent reclaiming that user's older
// abandoned checkpoints. Entire user buckets whose contents are all expired
// (or empty and expired) are returned as a single target so empty buckets are
// removed cleanly as well.
func listExpiredCodingCheckpoints(root string, now time.Time) []cleanupTarget {
	if root == "" || unsafeCleanupRoot(root) {
		return nil
	}
	userEntries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []cleanupTarget
	for _, userEntry := range userEntries {
		userPath := filepath.Join(root, userEntry.Name())
		if !cleanupChildPath(root, userPath) {
			continue
		}
		info, err := os.Lstat(userPath)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			if !cleanupModRecent(info.ModTime(), now, codingCheckpointOrphanTTL) {
				out = append(out, cleanupTarget{
					category:   systemCleanupCatToolResults,
					path:       userPath,
					autoMinAge: codingCheckpointOrphanTTL,
				})
			}
			continue
		}
		if !pathHasRecentActivity(userPath, now, codingCheckpointOrphanTTL) {
			out = append(out, cleanupTarget{
				category:   systemCleanupCatToolResults,
				path:       userPath,
				autoMinAge: codingCheckpointOrphanTTL,
			})
			continue
		}
		// User bucket has recent activity: inspect individual checkpoint labels
		// inside so older abandoned checkpoints are still reclaimed.
		out = append(out, listExpiredSubtreeChildren(userPath, systemCleanupCatToolResults, now, codingCheckpointOrphanTTL)...)
	}
	return out
}

// listDebugDumpTargets enumerates debug audio/recording dumps under the data
// directory (asr_dump, record_dump). User recordings under data/recordings are
// never included.
func listDebugDumpTargets(roots systemCleanupRoots) []cleanupTarget {
	var out []cleanupTarget
	for _, dir := range roots.debugDumpDirs {
		if dir == "" || unsafeCleanupRoot(dir) {
			continue
		}
		out = append(out, listChildTargets(dir, systemCleanupCatDebugDumps, nil)...)
	}
	return out
}

// listIMTempFileTargets enumerates inbound IM attachment caches (<base>/im_files
// and <base>/data/im_files). Automatic cleanup keeps attachments from the last
// 24 hours so active conversations are not interrupted.
func listIMTempFileTargets(roots systemCleanupRoots) []cleanupTarget {
	var out []cleanupTarget
	for _, dir := range roots.imTempDirs {
		if dir == "" || unsafeCleanupRoot(dir) {
			continue
		}
		for _, target := range listChildTargets(dir, systemCleanupCatIMTempFiles, nil) {
			target.autoMinAge = imTempFileAutoRetention
			out = append(out, target)
		}
	}
	return out
}

func (r systemCleanupRoots) managedBaseDir() string {
	path := filepath.Clean(strings.TrimSpace(r.base))
	if path == "" || unsafeCleanupRoot(path) {
		return ""
	}
	return path
}

func (r systemCleanupRoots) managedDataDir() string {
	base := r.managedBaseDir()
	path := filepath.Clean(strings.TrimSpace(r.dataDir))
	if base == "" || path == "" || unsafeCleanupRoot(path) || filepath.Base(path) != "data" {
		return ""
	}
	if !sameCleanupPath(filepath.Dir(path), base) {
		return ""
	}
	return path
}

func (r systemCleanupRoots) baseCacheRoot() string {
	base := r.managedBaseDir()
	if base == "" {
		return ""
	}
	path := filepath.Join(base, "cache")
	if unsafeCleanupRoot(path) || !sameCleanupPath(filepath.Dir(path), base) {
		return ""
	}
	return path
}
