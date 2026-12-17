package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// helpSharedScheduleID is the one timer and the one lock for the shared tree.
// A tenant id never names a second clone.
const helpSharedScheduleID = "shared"

func helpSharedRoot(dataRoot string) string {
	return filepath.Join(dataRoot, agentservice.OnlineHelpSharedDirName)
}

func helpSharedSchedulePath(dataRoot string) string {
	return filepath.Join(helpSharedRoot(dataRoot), helpScheduleFileName)
}

func helpSharedSecretsDir(dataRoot string) string {
	return filepath.Join(helpSharedRoot(dataRoot), "secrets")
}

func helpGitMirrorDir(dataRoot, name string) string {
	return filepath.Join(helpSharedRoot(dataRoot), "git", name)
}

// publishHelpGeneration copies the git work tree, without .git, into a new
// generation directory and points current.json at it. The previous generation
// is left in place. replaceHelpDir is not used on the directory readers open.
func publishHelpGeneration(dataRoot, dirName, gitMirror, sha string) error {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return errors.New("help generation has no revision")
	}
	shared := helpSharedRoot(dataRoot)
	cur, err := agentservice.ReadOnlineHelpCurrent(shared)
	if err != nil {
		return err
	}
	if helpGenerationIsCurrent(cur, dirName, sha) {
		dest := filepath.Join(agentservice.OnlineHelpGenerationDir(shared, sha), dirName)
		if info, statErr := os.Stat(dest); statErr == nil && info.IsDir() {
			return ensureHelpDocsIndex(shared, dirName, sha)
		}
	}
	destDir := agentservice.OnlineHelpGenerationDir(shared, sha)
	if destDir == "" {
		return errors.New("help generation has no directory")
	}
	dest := filepath.Join(destDir, dirName)
	// The branch moved back to a sha we already published. Point at that
	// tree again instead of leaving readers on the newer generation.
	if helpPointerKeeps(cur, dirName, sha) {
		if info, statErr := os.Stat(dest); statErr == nil && info.IsDir() {
			return pointHelpGeneration(shared, cur, dirName, sha)
		}
	}
	staging := dest + ".incoming"
	_ = os.RemoveAll(staging)
	if err := exportHelpTree(gitMirror, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	stagingIndex := ""
	if dirName == helpDocsMirrorName {
		stagingIndex = staging + "." + agentservice.OnlineHelpDocsIndexName
		if err := agentservice.BuildOnlineHelpDocsIndex(staging, stagingIndex); err != nil {
			_ = os.RemoveAll(staging)
			_ = os.Remove(stagingIndex)
			return err
		}
	}
	if info, statErr := os.Stat(dest); statErr == nil && info.IsDir() {
		if helpPointerKeeps(cur, dirName, sha) {
			_ = os.RemoveAll(staging)
			_ = os.Remove(stagingIndex)
			return pointHelpGeneration(shared, cur, dirName, sha)
		}
		_ = os.RemoveAll(dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		_ = os.RemoveAll(staging)
		_ = os.Remove(stagingIndex)
		return err
	}
	if err := os.Rename(staging, dest); err != nil {
		_ = os.RemoveAll(staging)
		_ = os.Remove(stagingIndex)
		return err
	}
	if stagingIndex != "" {
		indexPath := filepath.Join(destDir, agentservice.OnlineHelpDocsIndexName)
		if err := os.Rename(stagingIndex, indexPath); err != nil {
			_ = os.Remove(stagingIndex)
			return err
		}
	}
	next := advanceHelpPointer(cur, dirName, sha)
	if err := agentservice.WriteOnlineHelpCurrent(shared, next); err != nil {
		return err
	}
	sweepHelpGenerations(shared, next)
	return nil
}

func pointHelpGeneration(shared string, cur agentservice.OnlineHelpCurrent, dirName, sha string) error {
	if err := ensureHelpDocsIndex(shared, dirName, sha); err != nil {
		return err
	}
	if helpGenerationIsCurrent(cur, dirName, sha) {
		return nil
	}
	next := advanceHelpPointer(cur, dirName, sha)
	if err := agentservice.WriteOnlineHelpCurrent(shared, next); err != nil {
		return err
	}
	sweepHelpGenerations(shared, next)
	return nil
}

func ensureHelpDocsIndex(shared, dirName, sha string) error {
	if dirName != helpDocsMirrorName {
		return nil
	}
	destDir := agentservice.OnlineHelpGenerationDir(shared, sha)
	if destDir == "" {
		return errors.New("help generation has no directory")
	}
	indexPath := filepath.Join(destDir, agentservice.OnlineHelpDocsIndexName)
	if info, err := os.Stat(indexPath); err == nil && !info.IsDir() {
		return nil
	}
	return agentservice.BuildOnlineHelpDocsIndex(filepath.Join(destDir, dirName), indexPath)
}

func helpGenerationIsCurrent(cur agentservice.OnlineHelpCurrent, dirName, sha string) bool {
	if dirName == helpDocsMirrorName {
		return cur.DocsRevision == sha && cur.DocsGeneration == sha
	}
	return cur.SourceRevision == sha && cur.SourceGeneration == sha
}

func helpPointerKeeps(cur agentservice.OnlineHelpCurrent, dirName, sha string) bool {
	if dirName == helpDocsMirrorName {
		return cur.DocsGeneration == sha || cur.PreviousDocsGeneration == sha
	}
	return cur.SourceGeneration == sha || cur.PreviousSourceGeneration == sha
}

func advanceHelpPointer(cur agentservice.OnlineHelpCurrent, dirName, sha string) agentservice.OnlineHelpCurrent {
	if dirName == helpDocsMirrorName {
		if cur.DocsGeneration != "" && cur.DocsGeneration != sha {
			cur.PreviousDocsGeneration = cur.DocsGeneration
		}
		cur.DocsGeneration = sha
		cur.DocsRevision = sha
		return cur
	}
	if cur.SourceGeneration != "" && cur.SourceGeneration != sha {
		cur.PreviousSourceGeneration = cur.SourceGeneration
	}
	cur.SourceGeneration = sha
	cur.SourceRevision = sha
	return cur
}

func exportHelpTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

func sweepHelpGenerations(shared string, _ agentservice.OnlineHelpCurrent) {
	agentservice.SweepUnheldHelpGenerations(shared)
}

// sweepInstanceHelpMirrors removes a per-instance clone only after the
// matching shared generation directory can be read. A pointer that names a
// missing generation leaves the instance tree in place. Source and docs move
// separately, so a published source tree does not delete the instance docs
// clone before the docs generation exists. Schedule files under instances
// are disarmed once either generation is readable, so a restart does not
// grow a second timer.
func sweepInstanceHelpMirrors(dataRoot string) {
	cur, err := agentservice.ReadOnlineHelpCurrent(helpSharedRoot(dataRoot))
	if err != nil {
		return
	}
	sourceReady := helpGenerationTreeReady(dataRoot, cur.SourceGeneration, helpMirrorDirName)
	docsReady := helpGenerationTreeReady(dataRoot, cur.DocsGeneration, helpDocsMirrorName)
	if !sourceReady && !docsReady {
		return
	}
	for _, path := range helpSchedulePaths(dataRoot) {
		st, err := readHelpSchedule(path)
		if err == nil && st != nil && st.Armed {
			st.Armed = false
			st.SyncPending = false
			_ = saveHelpSchedule(path, st)
		}
		dir := filepath.Dir(path)
		if sourceReady {
			_ = os.RemoveAll(filepath.Join(dir, helpMirrorDirName))
		}
		if docsReady {
			_ = os.RemoveAll(filepath.Join(dir, helpDocsMirrorName))
		}
	}
}

func helpGenerationTreeReady(dataRoot, generation, dirName string) bool {
	generation = strings.TrimSpace(generation)
	if generation == "" {
		return false
	}
	root := agentservice.OnlineHelpGenerationDir(helpSharedRoot(dataRoot), generation)
	if root == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(root, dirName))
	return err == nil && info.IsDir()
}

// migrateHelpSchedules copies the first armed per-instance schedule into the
// shared file when the shared file does not exist yet. Later reloads leave
// the shared file alone and only disarm the old ones.
func migrateHelpSchedules(dataRoot string) {
	sharedPath := helpSharedSchedulePath(dataRoot)
	if _, err := os.Stat(sharedPath); err == nil {
		for _, path := range helpSchedulePaths(dataRoot) {
			st, readErr := readHelpSchedule(path)
			if readErr != nil || st == nil || !st.Armed {
				continue
			}
			st.Armed = false
			st.SyncPending = false
			_ = saveHelpSchedule(path, st)
		}
		return
	}
	var pickedPath string
	var picked *helpScheduleFile
	for _, path := range helpSchedulePaths(dataRoot) {
		st, err := readHelpSchedule(path)
		if err != nil || st == nil || !st.Armed {
			continue
		}
		pickedPath = path
		picked = st
		break
	}
	if picked == nil {
		return
	}
	picked.HubTenantID = helpSharedScheduleID
	if err := saveHelpSchedule(sharedPath, picked); err != nil {
		return
	}
	srcDir := filepath.Dir(pickedPath)
	dstDir := helpSharedSecretsDir(dataRoot)
	for _, name := range []string{helpTokenFileName, helpDocTokenFileName, helpAskpassName} {
		raw, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			continue
		}
		_ = writeHelpBytes(filepath.Join(dstDir, name), raw, 0o600)
	}
	for _, path := range helpSchedulePaths(dataRoot) {
		st, err := readHelpSchedule(path)
		if err != nil || st == nil {
			continue
		}
		st.Armed = false
		st.SyncPending = false
		_ = saveHelpSchedule(path, st)
	}
}
