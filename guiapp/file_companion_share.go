package guiapp

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// errFileCompanionSharePullDropped means the share was dismissed or imported
// again while its bytes were still downloading. Nothing live was changed.
var errFileCompanionSharePullDropped = errors.New("file companion share pull dropped")

var fileCompanionPullStageSeq atomic.Uint64

// fileCompanionSharePublishHook runs while the library lock is held, after the
// publish decision and before any live file moves. Tests block here to prove
// that decision and the write stay in one critical section.
var fileCompanionSharePublishHook func()

// fileCompanionShareCommitHook runs after the published path is stored and the
// library lock is released. Tests delete from here. The transcript this publish
// just installed is then the path Delete reads.
var fileCompanionShareCommitHook func()

func normalizeFileCompanionContact(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	if strings.Contains(value, "@") {
		if strings.ContainsAny(value, " \t") || strings.Count(value, "@") != 1 {
			return ""
		}
		local, domain, _ := strings.Cut(value, "@")
		if local == "" || !strings.Contains(domain, ".") || len(value) > 200 {
			return ""
		}
		return value
	}
	var digits strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	phone := digits.String()
	if len(phone) < 6 || len(phone) > 15 {
		return ""
	}
	return phone
}

func (a *App) writeFileCompanionShareZip(source, highlightsJSON string) (string, error) {
	highlights, chatMarks, chatAnnotations, annotations, drawings, bookmarks, _, _, err := fileCompanionSplitSharePayload(highlightsJSON)
	if err != nil {
		return "", err
	}
	messages := a.fileCompanionHistory(fileCompanionSessionID(source))
	paperPath, paperTurn := fileCompanionProjectPaper(messages)
	temp, err := os.CreateTemp("", "maclaw-share-*.zip")
	if err != nil {
		return "", errors.New("无法保存分享")
	}
	name := temp.Name()
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return "", errors.New("无法保存分享")
	}
	if err := writeFileCompanionProject(name, source, highlights, chatMarks, chatAnnotations, annotations, drawings, bookmarks, messages, paperPath, paperTurn, nil, nil); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func fileCompanionShareDocumentName(fallback string, manifest fileCompanionProjectManifest, project bool) string {
	if !project {
		return fileCompanionLibrarySafeName(fallback)
	}
	name := fileCompanionProjectSafeName(manifest.Name)
	if name == "" || name == "document" {
		name = fileCompanionLibrarySafeName(fallback)
	}
	return name
}

// fileCompanionShareStage is one downloaded share kept off the live paths
// until commit. If the transcript cannot be installed, the previous document
// is put back.
type fileCompanionShareStage struct {
	dir             string
	token           string
	name            string
	document        string
	highlights      json.RawMessage
	chatMarks       json.RawMessage
	chatAnnotations json.RawMessage
	annotations     json.RawMessage
	drawings        json.RawMessage
	bookmarks       json.RawMessage
	messages        []FileCompanionMessage
	paper           []byte
	paperPath       string
	paperTurn       int
	project         bool
}

type fileCompanionShareInstall struct {
	path            string
	highlights      json.RawMessage
	chatMarks       json.RawMessage
	chatAnnotations json.RawMessage
	annotations     json.RawMessage
	drawings        json.RawMessage
	bookmarks       json.RawMessage
	messages        []FileCompanionMessage
	project         bool
}

func (a *App) fileCompanionPullStageRoot() string {
	if a == nil {
		return ""
	}
	return filepath.Join(a.GetDataDir(), "file-companion", "pull-staging")
}

func (a *App) makeFileCompanionPullStageDir(token string) (string, error) {
	root := a.fileCompanionPullStageRoot()
	if root == "" || !fileCompanionShareTokenMatch.MatchString(token) {
		return "", errors.New("分享链接不存在")
	}
	dir := filepath.Join(root, token, strconv.FormatUint(fileCompanionPullStageSeq.Add(1), 36)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if !companionFigureInsideDir(root, dir) {
		_ = os.RemoveAll(dir)
		return "", errors.New("无法打开项目")
	}
	return dir, nil
}

func (a *App) removeFileCompanionPullStage(dir string) {
	root := a.fileCompanionPullStageRoot()
	if dir == "" || root == "" || !companionFigureInsideDir(root, dir) {
		return
	}
	_ = os.RemoveAll(dir)
}

func (a *App) stageFileCompanionShare(token, fallbackName string, raw []byte) (*fileCompanionShareStage, error) {
	if a == nil || !fileCompanionShareTokenMatch.MatchString(token) {
		return nil, errors.New("分享链接不存在")
	}
	if len(raw) == 0 {
		return nil, errors.New("文件是空的")
	}
	dir, err := a.makeFileCompanionPullStageDir(token)
	if err != nil {
		return nil, err
	}
	manifest, documentFile, paperFile, project := classifyFileCompanionShareZip(raw)
	name := fileCompanionShareDocumentName(fallbackName, manifest, project)
	path := filepath.Join(dir, name)
	var paperPath string
	if project {
		// Inflate straight onto disk. Buffering the document and writing it
		// afterwards keeps the import spinner up for a second full copy.
		if err := writeZipEntry(documentFile, path, fileCompanionProjectMaxDoc); err != nil {
			project = false
			_ = os.Remove(path)
		}
	}
	if project && paperFile != nil && manifest.PaperTurn > 0 {
		stagedPaper := filepath.Join(dir, ".paper", "body")
		if writeZipEntry(paperFile, stagedPaper, fileCompanionProjectMaxSidecar) == nil {
			paperPath = stagedPaper
		}
	}
	if !project {
		name = fileCompanionShareDocumentName(fallbackName, fileCompanionProjectManifest{}, false)
		path = filepath.Join(dir, name)
		if err := fileCompanionWriteAtomicFile(path, raw, 0o644); err != nil {
			a.removeFileCompanionPullStage(dir)
			return nil, err
		}
	}
	stage := &fileCompanionShareStage{
		dir:      dir,
		token:    token,
		name:     name,
		document: path,
		project:  project,
	}
	if project {
		stage.highlights = manifest.Highlights
		stage.chatMarks = manifest.ChatMarks
		stage.chatAnnotations = manifest.ChatAnnotations
		stage.annotations = manifest.Annotations
		stage.drawings = manifest.Drawings
		stage.bookmarks = manifest.Bookmarks
		stage.messages = manifest.Messages
		stage.paperPath = paperPath
		stage.paperTurn = manifest.PaperTurn
	}
	return stage, nil
}

// stagedFilePublish is a live document replaced by a staged file. restore puts
// the previous bytes back. keep drops the backup after the transcript is in place.
type stagedFilePublish struct {
	dest   string
	backup string
	had    bool
}

func (p stagedFilePublish) restore() {
	if p.dest == "" {
		return
	}
	if p.had {
		_ = os.Remove(p.dest)
		_ = os.Rename(p.backup, p.dest)
		return
	}
	_ = os.Remove(p.dest)
}

func (p stagedFilePublish) keep() {
	if p.had {
		_ = os.Remove(p.backup)
	}
}

func publishFileCompanionStagedFile(src, dest string) (stagedFilePublish, error) {
	published := stagedFilePublish{dest: dest}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return stagedFilePublish{}, err
	}
	tmp := dest + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Rename(src, tmp); err != nil {
		return stagedFilePublish{}, err
	}
	backup := dest + ".bak"
	_ = os.Remove(backup)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, backup); err != nil {
			_ = os.Remove(tmp)
			return stagedFilePublish{}, err
		}
		published.backup = backup
		published.had = true
	} else if !os.IsNotExist(err) {
		_ = os.Remove(tmp)
		return stagedFilePublish{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		published.restore()
		_ = os.Remove(tmp)
		return stagedFilePublish{}, err
	}
	return published, nil
}

// publishStagedFileCompanionShareLocked installs a staged share. The caller
// holds fileCompanionLibraryMu. On failure the previous document is restored.
func (a *App) publishStagedFileCompanionShareLocked(stage *fileCompanionShareStage) (fileCompanionShareInstall, error) {
	if stage == nil || !fileCompanionShareTokenMatch.MatchString(stage.token) {
		return fileCompanionShareInstall{}, errors.New("分享链接不存在")
	}
	dest := filepath.Join(a.GetDataDir(), "file-companion", "library-files", stage.token, stage.name)
	published, err := publishFileCompanionStagedFile(stage.document, dest)
	if err != nil {
		return fileCompanionShareInstall{}, err
	}
	identity, _, err := fileCompanionPathIdentity(dest)
	if err != nil {
		published.restore()
		return fileCompanionShareInstall{}, errors.New("无法打开项目")
	}
	if stage.project {
		sessionID := fileCompanionSessionID(identity)
		if err := a.writeFileCompanionProjectSession(sessionID, stage.messages); err != nil {
			published.restore()
			return fileCompanionShareInstall{}, err
		}
		if stage.paperPath != "" && stage.paperTurn > 0 {
			_ = installFileCompanionSharePaperFile(a, sessionID, stage.paperPath, stage.paperTurn)
		} else if len(stage.paper) > 0 && stage.paperTurn > 0 {
			_ = installFileCompanionSharePaper(a, sessionID, stage.paper, stage.paperTurn)
		}
	}
	published.keep()
	highlights := stage.highlights
	if stage.project && len(highlights) == 0 {
		highlights = json.RawMessage("[]")
	}
	return fileCompanionShareInstall{
		path:            identity,
		highlights:      highlights,
		chatMarks:       stage.chatMarks,
		chatAnnotations: stage.chatAnnotations,
		annotations:     stage.annotations,
		drawings:        stage.drawings,
		bookmarks:       stage.bookmarks,
		messages:        stage.messages,
		project:         stage.project,
	}, nil
}

// commitStagedFileCompanionShare publishes stage. A pull passes the generation
// it captured before the download and leaves store nil. An import passes
// claim so the generation moves and the library row is written before the
// lock is released. A pull cannot observe the new generation and still race
// that write.
func (a *App) commitStagedFileCompanionShare(stage *fileCompanionShareStage, epoch uint64, claim bool, store *FileCompanionLibraryItem) (fileCompanionShareInstall, error) {
	if stage == nil {
		return fileCompanionShareInstall{}, errors.New("无法打开项目")
	}
	defer a.removeFileCompanionPullStage(stage.dir)
	installed, err := a.commitLockedFileCompanionShare(stage, epoch, claim, store)
	if err == nil && fileCompanionShareCommitHook != nil {
		fileCompanionShareCommitHook()
	}
	return installed, err
}

func (a *App) commitLockedFileCompanionShare(stage *fileCompanionShareStage, epoch uint64, claim bool, store *FileCompanionLibraryItem) (fileCompanionShareInstall, error) {
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	if !fileCompanionShareTokenMatch.MatchString(stage.token) {
		return fileCompanionShareInstall{}, errors.New("分享链接不存在")
	}
	if claim {
		a.bumpFileCompanionShareEpochLocked(stage.token)
	} else if a.readDismissedShareTokensLocked()[stage.token] || fileCompanionShareEpoch[stage.token] != epoch {
		logFileCompanion("share pull dropped token=%s", stage.token)
		return fileCompanionShareInstall{}, errFileCompanionSharePullDropped
	}
	if fileCompanionSharePublishHook != nil {
		fileCompanionSharePublishHook()
	}
	installed, err := a.publishStagedFileCompanionShareLocked(stage)
	if err != nil {
		return installed, err
	}
	if store == nil {
		// The library row still has the path from before this download. Delete
		// reads that path to decide whether a transcript is left behind. Record
		// the published file before unlocking, or a delete in this gap sees an
		// empty path and keeps the transcript just installed.
		if err := a.recordFileCompanionSharePathLocked(stage.token, installed.path); err != nil {
			return installed, err
		}
		return installed, nil
	}
	store.Path = installed.path
	if installed.project {
		store.Highlights = string(installed.highlights)
		if installed.chatMarks != nil {
			store.ChatMarks = string(installed.chatMarks)
		} else {
			store.ChatMarks = ""
		}
		if installed.chatAnnotations != nil {
			store.ChatAnnotations = string(installed.chatAnnotations)
		} else {
			store.ChatAnnotations = ""
		}
		if installed.annotations != nil {
			store.Annotations = string(installed.annotations)
		} else {
			store.Annotations = ""
		}
		if installed.drawings != nil {
			store.Drawings = string(installed.drawings)
		} else {
			store.Drawings = ""
		}
		if installed.bookmarks != nil {
			store.Bookmarks = string(installed.bookmarks)
		} else {
			store.Bookmarks = ""
		}
	}
	saved := *store
	saved.Highlights = ""
	saved.ChatMarks = ""
	saved.ChatAnnotations = ""
	saved.Annotations = ""
	saved.Drawings = ""
	if err := a.upsertFileCompanionCloudLocked(saved); err != nil {
		return installed, err
	}
	return installed, nil
}

func readFileCompanionShareProject(raw []byte) (fileCompanionProjectManifest, []byte, []byte, bool) {
	manifest, documentFile, paperFile, ok := classifyFileCompanionShareZip(raw)
	if !ok {
		return fileCompanionProjectManifest{}, nil, nil, false
	}
	document, err := readZipEntry(documentFile, fileCompanionProjectMaxDoc)
	if err != nil || len(document) == 0 {
		return fileCompanionProjectManifest{}, nil, nil, false
	}
	var paper []byte
	if paperFile != nil && manifest.PaperTurn > 0 {
		paper, _ = readZipEntry(paperFile, fileCompanionProjectMaxSidecar)
	}
	return manifest, document, paper, true
}

// classifyFileCompanionShareZip reports the project pieces without reading
// the document body. The returned files stay readable while raw is alive.
func classifyFileCompanionShareZip(raw []byte) (fileCompanionProjectManifest, *zip.File, *zip.File, bool) {
	var manifest fileCompanionProjectManifest
	if len(raw) < 4 || raw[0] != 'P' || raw[1] != 'K' {
		return manifest, nil, nil, false
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return manifest, nil, nil, false
	}
	var manifestFile, documentFile, paperFile *zip.File
	for _, file := range reader.File {
		kind, ok := fileCompanionProjectEntryKind(file.Name)
		if !ok {
			if strings.HasSuffix(file.Name, "/") {
				continue
			}
			return manifest, nil, nil, false
		}
		switch kind {
		case "manifest":
			if manifestFile != nil {
				return manifest, nil, nil, false
			}
			manifestFile = file
		case "document":
			if documentFile != nil {
				return manifest, nil, nil, false
			}
			documentFile = file
		case "paper":
			paperFile = file
		default:
			return manifest, nil, nil, false
		}
	}
	if manifestFile == nil || documentFile == nil {
		return manifest, nil, nil, false
	}
	manifest, err = readProjectManifest(manifestFile)
	if err != nil {
		return fileCompanionProjectManifest{}, nil, nil, false
	}
	return manifest, documentFile, paperFile, true
}

func writeZipEntry(file *zip.File, dest string, limit int64) error {
	if file == nil || file.UncompressedSize64 > uint64(limit) {
		return errors.New("文件过大")
	}
	rc, err := file.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, limit+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || n > limit || n == 0 {
		_ = os.Remove(tmp)
		if n == 0 && copyErr == nil && closeErr == nil {
			return errors.New("文件是空的")
		}
		return errors.New("文件过大")
	}
	_ = os.Remove(dest)
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readZipEntry(file *zip.File, limit int64) ([]byte, error) {
	if file == nil || file.UncompressedSize64 > uint64(limit) {
		return nil, errors.New("文件过大")
	}
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("文件过大")
	}
	return raw, nil
}

func installFileCompanionSharePaperFile(a *App, sessionID, src string, turn int) error {
	if a == nil || src == "" {
		return nil
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion", "results", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pdfPath := filepath.Join(dir, "论文解读.pdf")
	_ = os.Remove(pdfPath)
	if err := os.Rename(src, pdfPath); err != nil {
		in, openErr := os.Open(src)
		if openErr != nil {
			return openErr
		}
		defer in.Close()
		out, createErr := os.OpenFile(pdfPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if createErr != nil {
			return createErr
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_ = os.Remove(src)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.txt"), []byte(pdfPath), 0o644); err != nil {
		return err
	}
	if turn < 1 {
		turn = 1
	}
	return os.WriteFile(filepath.Join(dir, "latest-turn.txt"), []byte(itoaPositive(turn)), 0o644)
}

func installFileCompanionSharePaper(a *App, sessionID string, paper []byte, turn int) error {
	if a == nil || len(paper) == 0 {
		return nil
	}
	dir := filepath.Join(a.GetDataDir(), "file-companion", "results", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pdfPath := filepath.Join(dir, "论文解读.pdf")
	if err := fileCompanionWriteAtomicFile(pdfPath, paper, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.txt"), []byte(pdfPath), 0o644); err != nil {
		return err
	}
	if turn < 1 {
		turn = 1
	}
	return os.WriteFile(filepath.Join(dir, "latest-turn.txt"), []byte(itoaPositive(turn)), 0o644)
}

func (a *App) dropRevokedGroupCopies(previous map[string]FileCompanionLibraryItem, remote []FileCompanionLibraryItem, dropped map[string]bool, epochs map[string]uint64) []string {
	removed, _, _, _ := a.dropRevokedFileCompanionShares(nil, previous, remote, nil, dropped, epochs)
	return removed
}

// dropRevokedFileCompanionShares removes the local copy of a share that is
// gone for good: a group share the list no longer returns, or any share the
// Hub's single-link probe confirmed deleted. purgePaths is the subset whose
// transcript, figures, results, and generated notes must be dropped once the
// final library no longer uses the path. A host's own revoked share keeps its
// source file and reading data; only the cloud row goes away. live is the
// merged library without the revoked rows. A path outside this share's
// download directory stays when another row still uses it. The downloaded
// copy itself is the participant's open document: opening it also writes a
// local row, and that row must not keep the tab after the host deletes the share.
func (a *App) dropRevokedFileCompanionShares(live []FileCompanionLibraryItem, previous map[string]FileCompanionLibraryItem, remote []FileCompanionLibraryItem, revoked map[string]bool, dropped map[string]bool, epochs map[string]uint64) (removed []string, purgePaths []string, removedHosts map[string]string, restored []FileCompanionLibraryItem) {
	seen := map[string]bool{}
	for _, item := range remote {
		if item.Token != "" {
			seen[item.Token] = true
		}
	}
	removed = make([]string, 0)
	purgePaths = make([]string, 0)
	removedHosts = make(map[string]string)
	// One entry per path: the window counts articles and keys tab closes by path.
	removedSeen := map[string]bool{}
	root := filepath.Join(a.GetDataDir(), "file-companion", "library-files")
	for token, prev := range previous {
		if seen[token] || !fileCompanionShareTokenMatch.MatchString(token) {
			continue
		}
		// A local group row missing from the list is withdrawn by membership
		// revocation. A foreign group row waits for the probe: its origin Hub
		// going quiet must not be read as the share being deleted.
		groupGone := prev.Visibility == "group" && fileCompanionHubOrigin(prev.HubOrigin) == ""
		if !groupGone && !revoked[token] {
			continue
		}
		dir := filepath.Join(root, token)
		fileCompanionLibraryMu.Lock()
		// Import and delete move this generation while the hub list is still
		// downloading. The copy on disk belongs to that newer decision.
		if fileCompanionShareEpoch[token] != epochs[token] {
			fileCompanionLibraryMu.Unlock()
			continue
		}
		// The copy under library-files/<token> is this share. Opening it writes
		// the participant's tab, and that tab closes with the share. A file
		// outside that directory stays on disk.
		installed := companionFigureInsideDir(dir, prev.Path)
		// Someone else's file can share this path. Leave that file and its
		// tab. The owner's own share is handled below even when a local row
		// already uses the path: the dead cloud row has to leave in this
		// write, or the next open folds that local project away again.
		if !installed && !prev.Mine && fileCompanionLibraryUsesPath(live, prev.Path) {
			if prev.Visibility != "group" {
				_, _ = a.dismissFileCompanionShareLocked(token)
				a.forgetFileCompanionShareGrantLocked(token)
			}
			fileCompanionLibraryMu.Unlock()
			if dropped != nil {
				dropped[token] = true
			}
			continue
		}
		// The local row was retired when this paper was shared. The share is
		// gone, so the owner's file is a local project again — the author's
		// path, or the copy this machine downloaded when that path was lost.
		// Drop that cloud row in the same write: leaving it on disk lets the
		// next list fold the restored local row away before this refresh can
		// finish.
		if prev.Mine && (!installed || fileCompanionLibraryFileExists(prev.Path)) {
			if current, readOK := a.readFileCompanionLibraryLocked(); readOK {
				ownPath, ownName, ownSize := prev.Path, prev.Name, prev.Size
				kept := make([]FileCompanionLibraryItem, 0, len(current)+1)
				removedCloud := false
				for _, item := range current {
					if item.Source == "cloud" && item.Token == token {
						if strings.TrimSpace(item.Path) != "" {
							ownPath, ownName, ownSize = item.Path, item.Name, item.Size
						}
						removedCloud = true
						continue
					}
					kept = append(kept, item)
				}
				addedLocal := false
				var restoredRow FileCompanionLibraryItem
				if row, ok := fileCompanionOwnLocalRow(a, kept, true, token, ownPath, ownName, ownSize); ok {
					kept = append([]FileCompanionLibraryItem{row}, kept...)
					restoredRow = row
					addedLocal = true
				}
				if removedCloud || addedLocal {
					// A failed write must not report the local row or drop
					// the cloud token. The final save would then keep neither.
					if err := a.writeFileCompanionLibraryLocked(trimFileCompanionLibrary(kept, fileCompanionLibraryCap)); err != nil {
						fileCompanionLibraryMu.Unlock()
						continue
					}
					if addedLocal {
						restored = append(restored, restoredRow)
					}
				}
			}
			if prev.Visibility != "group" {
				_, _ = a.dismissFileCompanionShareLocked(token)
				a.forgetFileCompanionShareGrantLocked(token)
			}
			fileCompanionLibraryMu.Unlock()
			if dropped != nil {
				dropped[token] = true
			}
			continue
		}
		// Only the downloaded copy lives in this directory. The owner's paper
		// is a different path, so losing the share must not close that tab.
		closeTab := installed
		if prev.Visibility != "group" {
			// A deleted token is dead. Remember that before the next list, so a
			// stale response cannot re-import the copy this drop just removed.
			// Group shares are not dismissed — local or foreign: rejoining the
			// group can make the same token visible again.
			_, _ = a.dismissFileCompanionShareLocked(token)
			a.forgetFileCompanionShareGrantLocked(token)
		}
		if closeTab {
			a.forgetFileCompanionSharePathLocked(token)
		}
		_ = os.RemoveAll(dir)
		fileCompanionLibraryMu.Unlock()
		if dropped != nil {
			dropped[token] = true
		}
		if closeTab {
			path := strings.TrimSpace(prev.Path)
			if !removedSeen[path] {
				removedSeen[path] = true
				removed = append(removed, path)
			}
			if label := fileCompanionShareHostName(prev); label != "" {
				removedHosts[path] = label
			}
			if !prev.Mine && path != "" {
				purgePaths = append(purgePaths, path)
			}
		}
	}
	return removed, purgePaths, removedHosts, restored
}

// finishProbeDismissedInstalledCopies closes a download that an earlier
// refresh dismissed but left on disk. Opening the copy writes a local row on
// the same path, and that used to keep the tab. The Hub list no longer names
// the token, and a fresh probe still says the link is gone. A share the
// reader removed in 文档管理 is left as they left it. A plain 404 is not
// proof: an older Hub uses that for a route it does not have.
func (a *App) finishProbeDismissedInstalledCopies(hub, viewer string, remote []FileCompanionLibraryItem, dropped map[string]bool) (removed, purgePaths []string) {
	if a == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, item := range remote {
		if item.Token != "" {
			seen[item.Token] = true
		}
	}
	type shareFinishCandidate struct {
		token string
		path  string
		grant string
	}
	fileCompanionLibraryMu.Lock()
	dismissed, user := a.readDismissedSharesLocked()
	items, _ := a.readFileCompanionLibraryLocked()
	grants := a.readFileCompanionShareGrantsLocked()
	root := filepath.Join(a.GetDataDir(), "file-companion", "library-files")
	candidates := make([]shareFinishCandidate, 0)
	for token := range dismissed {
		if user[token] || seen[token] || dropped[token] || !fileCompanionShareTokenMatch.MatchString(token) {
			continue
		}
		if len(candidates) >= fileCompanionShareProbeCap {
			break
		}
		dir := filepath.Join(root, token)
		path := ""
		keptCopy := false
		for _, item := range items {
			if !companionFigureInsideDir(dir, item.Path) {
				continue
			}
			if item.KeptShareCopy {
				keptCopy = true
				break
			}
			if path == "" {
				path = strings.TrimSpace(item.Path)
			}
		}
		// The retired share's copy is this machine's local project now. It is
		// not a download to finish.
		if keptCopy {
			continue
		}
		if path == "" {
			path = fileCompanionOneInstalledShareFile(dir)
		}
		if path == "" {
			continue
		}
		candidates = append(candidates, shareFinishCandidate{token: token, path: path, grant: grants[token]})
	}
	fileCompanionLibraryMu.Unlock()
	if len(candidates) == 0 {
		return nil, nil
	}
	client := fileCompanionDirectClient(fileCompanionShareProbeTimeout)
	now := time.Now()
	for _, candidate := range candidates {
		if fileCompanionShareProbeRecentlyChecked(candidate.token, now) {
			continue
		}
		deleted, _, err := probeFileCompanionShareDeleted(client, hub, viewer, candidate.grant, candidate.token)
		fileCompanionShareProbeMark(candidate.token)
		if err != nil || !deleted {
			continue
		}
		dir := filepath.Join(root, candidate.token)
		fileCompanionLibraryMu.Lock()
		still, stillUser := a.readDismissedSharesLocked()
		fresh, _ := a.readFileCompanionLibraryLocked()
		keptCopy := false
		for _, item := range fresh {
			if item.KeptShareCopy && companionFigureInsideDir(dir, item.Path) {
				keptCopy = true
				break
			}
		}
		if stillUser[candidate.token] || !still[candidate.token] || dropped[candidate.token] || keptCopy || !companionFigureInsideDir(dir, candidate.path) || !fileCompanionLibraryFileExists(candidate.path) {
			fileCompanionLibraryMu.Unlock()
			continue
		}
		if dropped != nil {
			dropped[candidate.token] = true
		}
		a.forgetFileCompanionSharePathLocked(candidate.token)
		_ = os.RemoveAll(dir)
		fileCompanionLibraryMu.Unlock()
		removed = append(removed, candidate.path)
		purgePaths = append(purgePaths, candidate.path)
	}
	return removed, purgePaths
}

// finishAbandonedShareCopies removes a downloaded copy that no longer belongs
// to a library row or to this Hub list. Group leave drops the cloud row and
// does not dismiss the token, so a file that was locked open survives that
// pass and would otherwise stay on screen. A reader delete and a probe
// dismissal are recorded on purpose and are left for their own paths.
func (a *App) finishAbandonedShareCopies(remote []FileCompanionLibraryItem, dropped map[string]bool) (removed, purgePaths []string) {
	if a == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, item := range remote {
		if item.Token != "" {
			seen[item.Token] = true
		}
	}
	fileCompanionLibraryMu.Lock()
	dismissed, _ := a.readDismissedSharesLocked()
	items, _ := a.readFileCompanionLibraryLocked()
	cloud := map[string]bool{}
	for _, item := range items {
		if item.Source == "cloud" && fileCompanionShareTokenMatch.MatchString(item.Token) {
			cloud[item.Token] = true
		}
	}
	root := filepath.Join(a.GetDataDir(), "file-companion", "library-files")
	fileCompanionLibraryMu.Unlock()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	type abandonedShare struct {
		token string
		path  string
	}
	candidates := make([]abandonedShare, 0)
	for _, entry := range entries {
		if len(candidates) >= fileCompanionShareProbeCap {
			break
		}
		token := entry.Name()
		if !entry.IsDir() || !fileCompanionShareTokenMatch.MatchString(token) {
			continue
		}
		if seen[token] || dismissed[token] || cloud[token] || dropped[token] {
			continue
		}
		dir := filepath.Join(root, token)
		path := ""
		keptCopy := false
		for _, item := range items {
			if !companionFigureInsideDir(dir, item.Path) {
				continue
			}
			if item.KeptShareCopy {
				keptCopy = true
				break
			}
			if path == "" {
				path = strings.TrimSpace(item.Path)
			}
		}
		// A retired share's kept copy is a local project, not an abandoned
		// download.
		if keptCopy {
			continue
		}
		if path == "" {
			path = fileCompanionOneInstalledShareFile(dir)
		}
		if path == "" {
			continue
		}
		candidates = append(candidates, abandonedShare{token: token, path: path})
	}
	for _, candidate := range candidates {
		dir := filepath.Join(root, candidate.token)
		fileCompanionLibraryMu.Lock()
		still, _ := a.readDismissedSharesLocked()
		fresh, _ := a.readFileCompanionLibraryLocked()
		claimed := still[candidate.token] || dropped[candidate.token] || seen[candidate.token]
		if !claimed {
			for _, item := range fresh {
				if item.KeptShareCopy && companionFigureInsideDir(dir, item.Path) {
					claimed = true
					break
				}
				if item.Source == "cloud" && item.Token == candidate.token {
					claimed = true
					break
				}
			}
		}
		if claimed || !companionFigureInsideDir(dir, candidate.path) || !fileCompanionLibraryFileExists(candidate.path) {
			fileCompanionLibraryMu.Unlock()
			continue
		}
		// This token had no cloud row when the refresh started, so it is not in
		// the epoch map. Marking it dropped would look like an import raced us
		// whenever this process had already bumped the counter, and the open
		// tab would stay on the file this removal just deleted.
		a.forgetFileCompanionSharePathLocked(candidate.token)
		_ = os.RemoveAll(dir)
		fileCompanionLibraryMu.Unlock()
		removed = append(removed, candidate.path)
		purgePaths = append(purgePaths, candidate.path)
	}
	return removed, purgePaths
}

// fileCompanionShareHostName is whom a withdrawn share tells the reader to
// contact. HostLabel follows a transferred seat; Owner is the label on a row
// written before the host seat existed. A reader who holds the host seat is
// told to ask the admin who revoked the link, not to contact themselves.
func fileCompanionShareHostName(item FileCompanionLibraryItem) string {
	if fileCompanionItemIsHost(item) {
		return strings.TrimSpace(item.Owner)
	}
	if label := strings.TrimSpace(item.HostLabel); label != "" {
		return label
	}
	return strings.TrimSpace(item.Owner)
}

// onlyRemovedFileCompanionHosts drops labels for paths this refresh no longer
// closes (another row kept the file, or an import superseded the revoke).
func onlyRemovedFileCompanionHosts(removed []string, hosts map[string]string) map[string]string {
	if len(removed) == 0 || len(hosts) == 0 {
		return nil
	}
	kept := make(map[string]string, len(removed))
	for _, path := range removed {
		if label := strings.TrimSpace(hosts[path]); label != "" {
			kept[path] = label
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// withoutSupersededRevokePaths drops tab closes for shares an import took
// back while the refresh was still downloading other documents.
func (a *App) withoutSupersededRevokePaths(removed []string, superseded map[string]bool) []string {
	if a == nil || len(removed) == 0 || len(superseded) == 0 {
		return removed
	}
	root := filepath.Join(a.GetDataDir(), "file-companion", "library-files")
	kept := make([]string, 0, len(removed))
	for _, path := range removed {
		drop := false
		for token := range superseded {
			if !fileCompanionShareTokenMatch.MatchString(token) {
				continue
			}
			if companionFigureInsideDir(filepath.Join(root, token), path) {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, path)
		}
	}
	return kept
}

const (
	fileCompanionShareFetchSkip = iota // already stored, or not this machine's to retry
	fileCompanionShareFetchYes
	fileCompanionShareFetchHold // keep the stored revision; the hub number has no bytes here
)

// fileCompanionShareFetchDecision decides from this machine's stored file, not
// from the account's host seat. The seat is only who may upload. A second
// machine signed in to that account still has no project; that is the 未导入
// row.
//
//   - no file: install the hub project. A private share this account did not
//     create still needs its password. A refusal keeps the stored revision,
//     so the hub number is not written without bytes. A copy this machine
//     already stored is installed again when its file is gone. The same
//     refusal also leaves an existing copy on its current revision.
//   - the seat just moved here: fetch before this machine can upload, so the
//     participant copy is not published over the previous host's revision.
//   - a newer hub revision, and the file is an installed copy under
//     library-files/<token>: replace that cache. The author's opened paper,
//     outside that directory, keeps the revision already stored with it. A
//     paper remembered after its cloud row was dropped keeps the hub revision.
func (a *App) fileCompanionShareFetchDecision(item, prev FileCompanionLibraryItem, had, exists bool) int {
	if a == nil || !fileCompanionShareTokenMatch.MatchString(item.Token) {
		return fileCompanionShareFetchSkip
	}
	seatGained := item.HostKnown && item.Host && had && !fileCompanionItemIsHost(prev)
	blocked := item.Visibility == "private" && !item.Mine && fileCompanionSharePullBlocked(item.Token, item.Revision)
	if !exists {
		if blocked {
			return fileCompanionShareFetchHold
		}
		return fileCompanionShareFetchYes
	}
	if seatGained {
		return fileCompanionShareFetchYes
	}
	if item.Revision <= prev.Revision {
		return fileCompanionShareFetchSkip
	}
	// A newer hub revision of a private share this account cannot read stays
	// on the bytes already here. Retrying the refusal on every refresh would
	// take a download slot from copies this machine can store.
	if blocked {
		return fileCompanionShareFetchHold
	}
	if fileCompanionItemIsHost(item) && !a.fileCompanionShareInstalledCopy(item.Token, item.Path) {
		// A row this machine already stored keeps that revision: the paper was
		// not replaced. A file remembered after the cloud row was dropped has
		// no older revision to restore, and rewinding it to zero would make
		// the next sync publish the paper as a new revision.
		if had {
			return fileCompanionShareFetchHold
		}
		return fileCompanionShareFetchSkip
	}
	return fileCompanionShareFetchYes
}

// fileCompanionShareInstalledCopy reports whether path is the cache this
// machine downloaded for token, rather than the paper the author opened.
func (a *App) fileCompanionShareInstalledCopy(token, path string) bool {
	if a == nil || !fileCompanionShareTokenMatch.MatchString(token) || strings.TrimSpace(path) == "" {
		return false
	}
	root := filepath.Join(a.GetDataDir(), "file-companion", "library-files", token)
	return companionFigureInsideDir(root, path)
}

// One library refresh downloads at most this many projects. The rest keep the
// revision already stored on this machine and continue on the next refresh.
const fileCompanionSharePullCap = 8

// fileCompanionShareFetchRank orders work inside one refresh. A seat this
// machine just accepted has to be current before it can upload. A missing
// file this machine can read, including a copy it already stored, is next.
// A private share that has never been stored here still needs a password and
// waits behind those. A newer cache is last.
func fileCompanionShareFetchRank(item, prev FileCompanionLibraryItem, had, exists bool) int {
	if item.HostKnown && item.Host && had && !fileCompanionItemIsHost(prev) {
		return 0
	}
	if !exists {
		if item.Visibility == "private" && !item.Mine && !(had && prev.Revision > 0) {
			return 2
		}
		return 1
	}
	return 3
}

// A private import that the hub rejected for a password. The value is the hub
// revision that rejected it. A newer revision is tried again.
var fileCompanionSharePullBlock = struct {
	mu sync.Mutex
	at map[string]int
}{}

func fileCompanionSharePullBlocked(token string, revision int) bool {
	if revision <= 0 || !fileCompanionShareTokenMatch.MatchString(token) {
		return false
	}
	fileCompanionSharePullBlock.mu.Lock()
	defer fileCompanionSharePullBlock.mu.Unlock()
	at, ok := fileCompanionSharePullBlock.at[token]
	return ok && at >= revision
}

func fileCompanionShareBlockPull(token string, revision int) {
	if revision <= 0 || !fileCompanionShareTokenMatch.MatchString(token) {
		return
	}
	fileCompanionSharePullBlock.mu.Lock()
	defer fileCompanionSharePullBlock.mu.Unlock()
	if fileCompanionSharePullBlock.at == nil {
		fileCompanionSharePullBlock.at = map[string]int{}
	}
	if revision > fileCompanionSharePullBlock.at[token] {
		fileCompanionSharePullBlock.at[token] = revision
	}
}

func fileCompanionShareUnblockPull(token string) {
	fileCompanionSharePullBlock.mu.Lock()
	defer fileCompanionSharePullBlock.mu.Unlock()
	delete(fileCompanionSharePullBlock.at, token)
}

func fileCompanionSharePullNeedsPassword(err error) bool {
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil {
		return false
	}
	if status.status != http.StatusUnauthorized && status.status != http.StatusForbidden {
		return false
	}
	switch strings.TrimSpace(status.message) {
	case "需要分享密码", "分享密码不正确":
		return true
	default:
		return false
	}
}

// restoreFileCompanionShareAttempt drops a hub revision this refresh did not
// store. Merge has already copied that revision onto the row. Keeping it would
// make the next refresh treat the old file as current and never download it.
func restoreFileCompanionShareAttempt(item *FileCompanionLibraryItem, prev FileCompanionLibraryItem) {
	if item == nil {
		return
	}
	item.Revision = prev.Revision
	if strings.TrimSpace(prev.Path) != "" {
		item.Path = prev.Path
		return
	}
	if !fileCompanionLibraryFileExists(item.Path) {
		item.Path = ""
	}
}

func (a *App) pullNewerFileCompanionShares(hub, viewer string, items []FileCompanionLibraryItem, previous map[string]FileCompanionLibraryItem) []FileCompanionShareUpdate {
	updates := make([]FileCompanionShareUpdate, 0, fileCompanionSharePullCap)
	type shareFetch struct {
		index int
		rank  int
		prev  FileCompanionLibraryItem
	}
	work := make([]shareFetch, 0)
	for i := range items {
		item := &items[i]
		if item.Source != "cloud" || item.Token == "" {
			continue
		}
		prev, had := previous[item.Token]
		exists := fileCompanionLibraryFileExists(item.Path)
		switch a.fileCompanionShareFetchDecision(*item, prev, had, exists) {
		case fileCompanionShareFetchHold:
			restoreFileCompanionShareAttempt(item, prev)
			continue
		case fileCompanionShareFetchSkip:
			continue
		}
		work = append(work, shareFetch{index: i, rank: fileCompanionShareFetchRank(*item, prev, had, exists), prev: prev})
	}
	sort.SliceStable(work, func(i, j int) bool { return work[i].rank < work[j].rank })
	started := map[int]bool{}
	downloads := 0
	for _, job := range work {
		if downloads >= fileCompanionSharePullCap {
			break
		}
		item := &items[job.index]
		// Capture the generation before the download. Delete and import advance
		// it under the same lock as their live write, and the commit below
		// refuses to publish when it moved. A hidden share, or one this machine
		// already stored at this revision, is not downloaded.
		epoch, skip := a.fileCompanionSharePullPermit(*item)
		if skip {
			started[job.index] = true
			continue
		}
		downloads++
		started[job.index] = true
		update, err := a.pullFileCompanionShare(hub, viewer, *item, epoch)
		if err != nil {
			if fileCompanionSharePullNeedsPassword(err) {
				fileCompanionShareBlockPull(item.Token, item.Revision)
			}
			restoreFileCompanionShareAttempt(item, job.prev)
			continue
		}
		fileCompanionShareUnblockPull(item.Token)
		item.Path = update.Path
		item.Revision = update.Revision
		if update.Name != "" {
			item.Name = update.Name
		}
		updates = append(updates, update)
	}
	for _, job := range work {
		if started[job.index] {
			continue
		}
		restoreFileCompanionShareAttempt(&items[job.index], job.prev)
	}
	return updates
}

func (a *App) pullFileCompanionShare(hub, viewer string, item FileCompanionLibraryItem, epoch uint64) (FileCompanionShareUpdate, error) {
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return FileCompanionShareUpdate{}, errors.New("请重新导入分享链接")
	}
	body := map[string]string{"password": ""}
	if foreign {
		if label := a.fileCompanionReaderLabel(); label != "" {
			body["reader_label"] = label
		}
		if grant != "" {
			body["reader_grant"] = grant
		}
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, target+"/api/mobile/documents/shares/"+item.Token+"/import", bytes.NewReader(payload))
	if err != nil {
		return FileCompanionShareUpdate{}, err
	}
	fileCompanionShareAuthorize(req, auth, grant)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := fileCompanionDirectClient(3 * time.Minute)
	resp, err := client.Do(req)
	if err != nil {
		return FileCompanionShareUpdate{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return FileCompanionShareUpdate{}, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(body)}
	}
	if fresh := strings.TrimSpace(resp.Header.Get(fileCompanionReaderGrantHeader)); foreign && fileCompanionReaderGrantMatch.MatchString(fresh) {
		_ = a.saveFileCompanionShareGrant(item.Token, fresh)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, mobileDocumentOriginalMaxBytes+1))
	if err != nil || int64(len(raw)) > mobileDocumentOriginalMaxBytes || len(raw) == 0 {
		return FileCompanionShareUpdate{}, errors.New("文件无法读取")
	}
	name := fileCompanionLibrarySafeName(resp.Header.Get("X-Companion-Document-Name"))
	if name == "" || name == "document" {
		name = fileCompanionLibrarySafeName(item.Name)
	}
	stage, err := a.stageFileCompanionShare(item.Token, name, raw)
	if err != nil {
		return FileCompanionShareUpdate{}, err
	}
	installed, err := a.commitStagedFileCompanionShare(stage, epoch, false, nil)
	if err != nil {
		return FileCompanionShareUpdate{}, err
	}
	revision := item.Revision
	if parsed, convErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Companion-Document-Revision"))); convErr == nil {
		revision = parsed
	}
	update := FileCompanionShareUpdate{
		Path:     installed.path,
		Token:    item.Token,
		Name:     name,
		Revision: revision,
		Project:  installed.project,
	}
	if installed.project {
		update.Highlights = string(installed.highlights)
		if installed.chatMarks != nil {
			marks := string(installed.chatMarks)
			update.ChatMarks = &marks
		}
		if installed.chatAnnotations != nil {
			answerNotes := string(installed.chatAnnotations)
			update.ChatAnnotations = &answerNotes
		}
		if installed.annotations != nil {
			notes := string(installed.annotations)
			update.Annotations = &notes
		}
		if installed.drawings != nil {
			strokes := string(installed.drawings)
			update.Drawings = &strokes
		}
		if installed.bookmarks != nil {
			places := string(installed.bookmarks)
			update.Bookmarks = &places
		}
		messages := installed.messages
		if messages == nil {
			messages = []FileCompanionMessage{}
		}
		update.Messages = messages
	}
	return update, nil
}

// SyncFileCompanionShare uploads the open paper, highlights, and chat again.
// One file can belong to several shares. Each share is its own document, so
// the same zip is sent to every share this machine owns. One share's failure
// does not skip the others. A share the hub says is missing or expired is
// dropped, and the call succeeds when every share that can still take an
// update did. Any other failure is still reported.
func (a *App) SyncFileCompanionShare(path, highlights string) (FileCompanionShareResult, error) {
	if a == nil {
		return FileCompanionShareResult{}, errors.New("app unavailable")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	info, err := os.Stat(canonical)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return FileCompanionShareResult{}, errors.New("文件无法读取")
	}
	shares := a.fileCompanionSyncShares(canonical)
	if len(shares) == 0 {
		return FileCompanionShareResult{}, errors.New("还没有分享这份文档，无法同步更新")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	zipPath, err := a.writeFileCompanionShareZip(canonical, highlights)
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	defer os.Remove(zipPath)
	zipInfo, err := os.Stat(zipPath)
	if err != nil {
		return FileCompanionShareResult{}, errors.New("无法保存分享")
	}
	if zipInfo.Size() > mobileDocumentOriginalMaxBytes {
		return FileCompanionShareResult{}, errors.New("文件过大")
	}
	var last FileCompanionLibraryItem
	var lastView fileCompanionShareView
	var synced bool
	var realErr error
	var goneErr error
	for _, share := range shares {
		file, openErr := os.Open(zipPath)
		if openErr != nil {
			if realErr == nil {
				realErr = errors.New("无法保存分享")
			}
			break
		}
		target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, share)
		if foreign && grant == "" {
			if realErr == nil {
				realErr = errors.New("请重新导入分享链接")
			}
			continue
		}
		view, postErr := postFileCompanionShareSync(target, auth, grant, share.Token, filepath.Base(canonical), file)
		_ = file.Close()
		if postErr != nil {
			// A missing or expired share cannot take an update. Leave it out
			// so the next sync is not stuck on it. A 404 with no message is
			// an old hub and the row stays.
			if fileCompanionShareGone(postErr) {
				a.retireFileCompanionShare(share.Token)
				if goneErr == nil {
					goneErr = postErr
				}
				continue
			}
			if realErr == nil {
				realErr = postErr
			}
			continue
		}
		share.Revision = view.Revision
		if view.URL != "" {
			share.ShareURL = view.URL
		}
		if view.Name != "" {
			share.Name = view.Name
		}
		share.Path = canonical
		share.Mine = true
		share.Source = "cloud"
		if err := a.upsertFileCompanionCloud(share); err != nil {
			if realErr == nil {
				realErr = errors.New("文档列表无法保存")
			}
			continue
		}
		last = share
		lastView = view
		synced = true
	}
	if realErr != nil {
		return FileCompanionShareResult{}, realErr
	}
	if !synced {
		if goneErr == nil {
			goneErr = errors.New("还没有分享这份文档，无法同步更新")
		}
		return FileCompanionShareResult{}, goneErr
	}
	result := libraryItemsFromShares([]fileCompanionShareView{lastView}, true, hub)
	url := last.ShareURL
	if len(result) > 0 && result[0].ShareURL != "" {
		url = result[0].ShareURL
	}
	// The zip carries the same marks and transcript. Refresh those blobs so
	// readers polling the light revisions do not keep an older payload.
	// Best-effort: a blob endpoint failure does not undo a successful project
	// sync, and the next change retries. The chat call here does not fall
	// back to another full sync.
	if marksErr := a.SyncFileCompanionShareMarksQuiet(path, highlights); marksErr != nil {
		logFileCompanion("share marks push after sync failed path=%s: %v", path, marksErr)
	}
	chatRevision := 0
	if pushed, chatErr := a.syncFileCompanionShareChat(path); chatErr != nil {
		if !errors.Is(chatErr, errFileCompanionShareChatUnsupported) {
			logFileCompanion("share chat push after sync failed path=%s: %v", path, chatErr)
		}
	} else {
		chatRevision = pushed.ChatRevision
	}
	a.pushFileCompanionShareFigures(hub, viewer, shares, a.fileCompanionHistory(fileCompanionSessionID(canonical)))
	return FileCompanionShareResult{
		URL:          url,
		Name:         last.Name,
		ExpiresAt:    last.ExpiresAt,
		Visibility:   last.Visibility,
		Permanent:    last.Permanent,
		Token:        last.Token,
		Revision:     lastView.Revision,
		ChatRevision: chatRevision,
	}, nil
}

// postFileCompanionShareMarks uploads one marks payload — the five reader-mark
// arrays — without the project zip. The response carries the new marks
// revision.
func postFileCompanionShareMarks(target, viewer, grant, token, marks string) (int, error) {
	req, err := http.NewRequest(http.MethodPost, target+"/api/mobile/documents/shares/"+token+"/marks", strings.NewReader(marks))
	if err != nil {
		return 0, err
	}
	fileCompanionShareAuthorize(req, viewer, grant)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	client := hubHTTPClientWithTimeout(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(body)}
	}
	var view struct {
		Token         string `json:"token"`
		MarksRevision int    `json:"marks_revision"`
	}
	if json.Unmarshal(body, &view) != nil || !fileCompanionShareTokenMatch.MatchString(view.Token) {
		return 0, errors.New("云端没有返回分享标注")
	}
	return view.MarksRevision, nil
}

// SyncFileCompanionShareMarks uploads only the reader marks for every share
// this file hosts. A highlight, annotation, bookmark, drawing, or chat-mark
// edit is kilobytes; sending the whole project zip with the paper on each one
// is what this replaces. The chat transcript travels in
// SyncFileCompanionShareChat, and the full zip remains the manual 同步 path.
func (a *App) SyncFileCompanionShareMarks(path, marks string) (FileCompanionShareResult, error) {
	return a.syncFileCompanionShareMarks(path, marks)
}

// SyncFileCompanionShareMarksQuiet is the best-effort variant: it reports the
// error instead of wrapping it, for callers that already succeeded at their
// main task.
func (a *App) SyncFileCompanionShareMarksQuiet(path, marks string) error {
	_, err := a.syncFileCompanionShareMarks(path, marks)
	return err
}

func (a *App) syncFileCompanionShareMarks(path, marks string) (FileCompanionShareResult, error) {
	if a == nil {
		return FileCompanionShareResult{}, errors.New("app unavailable")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	shares := a.fileCompanionSyncShares(canonical)
	if len(shares) == 0 {
		return FileCompanionShareResult{}, errors.New("还没有分享这份文档，无法同步更新")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	marks = strings.TrimSpace(marks)
	if marks == "" {
		marks = `{"highlights":[],"chatMarks":[],"chatAnnotations":[],"annotations":[],"drawings":[],"bookmarks":[]}`
	}
	var last FileCompanionLibraryItem
	var synced bool
	var realErr error
	var goneErr error
	for _, share := range shares {
		target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, share)
		if foreign && grant == "" {
			if realErr == nil {
				realErr = errors.New("请重新导入分享链接")
			}
			continue
		}
		marksRevision, postErr := postFileCompanionShareMarks(target, auth, grant, share.Token, marks)
		if postErr != nil {
			// A missing or expired share cannot take an update. Leave it out
			// so the next sync is not stuck on it, exactly like the full sync.
			if fileCompanionShareGone(postErr) {
				a.retireFileCompanionShare(share.Token)
				if goneErr == nil {
					goneErr = postErr
				}
				continue
			}
			if realErr == nil {
				realErr = postErr
			}
			continue
		}
		share.MarksRevision = marksRevision
		share.Path = canonical
		share.Mine = true
		share.Source = "cloud"
		if err := a.upsertFileCompanionCloud(share); err != nil {
			if realErr == nil {
				realErr = errors.New("文档列表无法保存")
			}
			continue
		}
		last = share
		synced = true
	}
	if realErr != nil {
		return FileCompanionShareResult{}, realErr
	}
	if !synced {
		if goneErr == nil {
			goneErr = errors.New("还没有分享这份文档，无法同步更新")
		}
		return FileCompanionShareResult{}, goneErr
	}
	return FileCompanionShareResult{
		URL:           last.ShareURL,
		Name:          last.Name,
		ExpiresAt:     last.ExpiresAt,
		Visibility:    last.Visibility,
		Permanent:     last.Permanent,
		Token:         last.Token,
		Revision:      last.Revision,
		MarksRevision: last.MarksRevision,
	}, nil
}

// FileCompanionShareMarksResult is one marks payload fetch for a participant.
type FileCompanionShareMarksResult struct {
	// Marks is the host's reader-marks JSON: highlights, chat marks,
	// annotations, drawings, and bookmarks in one object.
	Marks string `json:"marks"`
	// Revision is the Hub marks revision this payload carries.
	Revision int `json:"revision"`
}

// FetchFileCompanionShareMarks downloads the host's reader marks for the
// share bound to this path. It is the participant half of the incremental
// marks sync: small, and it never touches the project zip. The file does not
// have to be open; the library row is the authority for which share this
// path is. A share imported from another hub is read there, with its reader
// grant, and the home login is not sent along.
func (a *App) FetchFileCompanionShareMarks(path string) (FileCompanionShareMarksResult, error) {
	if a == nil {
		return FileCompanionShareMarksResult{}, errors.New("app unavailable")
	}
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		return FileCompanionShareMarksResult{}, errors.New("这份文档还没有导入分享")
	}
	item, ok := a.fileCompanionShareByPath(canonical)
	if !ok {
		return FileCompanionShareMarksResult{}, errors.New("这份文档还没有导入分享")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareMarksResult{}, err
	}
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return FileCompanionShareMarksResult{}, errors.New("请重新导入分享链接")
	}
	req, err := http.NewRequest(http.MethodGet, target+"/api/mobile/documents/shares/"+item.Token+"/marks", nil)
	if err != nil {
		return FileCompanionShareMarksResult{}, err
	}
	fileCompanionShareAuthorize(req, auth, grant)
	client := fileCompanionDirectClient(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return FileCompanionShareMarksResult{}, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FileCompanionShareMarksResult{}, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(body)}
	}
	revision := 0
	if raw := strings.TrimSpace(resp.Header.Get("X-Companion-Marks-Revision")); raw != "" {
		if value, convErr := strconv.Atoi(raw); convErr == nil {
			revision = value
		}
	}
	return FileCompanionShareMarksResult{Marks: string(body), Revision: revision}, nil
}

// errFileCompanionShareChatUnsupported marks a Hub that has no transcript
// endpoint. The caller uploads the project zip instead, which is how chat
// traveled before the blob existed.
var errFileCompanionShareChatUnsupported = errors.New("companion share chat unsupported")

func fileCompanionShareChatUnsupported(err error) bool {
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil {
		return false
	}
	if status.status == http.StatusMethodNotAllowed {
		return true
	}
	// A 404 with no message is an old Hub. A 404 that names the share is a
	// missing link, and falling back would upload the zip to the same absence.
	return status.status == http.StatusNotFound && strings.TrimSpace(status.message) == ""
}

// SyncFileCompanionShareChat uploads the host transcript for every share this
// file hosts. The body is read here, after the turn has been saved, so the
// blob matches the chat on screen. A Hub without the endpoint falls back to
// the full project sync. marks is that fallback's reader-marks payload.
func (a *App) SyncFileCompanionShareChat(path, marks string) (FileCompanionShareResult, error) {
	result, err := a.syncFileCompanionShareChat(path)
	if errors.Is(err, errFileCompanionShareChatUnsupported) {
		return a.SyncFileCompanionShare(path, marks)
	}
	return result, err
}

func (a *App) syncFileCompanionShareChat(path string) (FileCompanionShareResult, error) {
	if a == nil {
		return FileCompanionShareResult{}, errors.New("app unavailable")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	shares := a.fileCompanionSyncShares(canonical)
	if len(shares) == 0 {
		return FileCompanionShareResult{}, errors.New("还没有分享这份文档，无法同步更新")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareResult{}, err
	}
	messages := a.fileCompanionHistory(fileCompanionSessionID(canonical))
	if messages == nil {
		messages = []FileCompanionMessage{}
	}
	body, err := json.Marshal(messages)
	if err != nil {
		return FileCompanionShareResult{}, errors.New("无法保存分享")
	}
	var last FileCompanionLibraryItem
	var synced bool
	var unsupported bool
	var realErr error
	var goneErr error
	for _, share := range shares {
		chatRevision, postErr := a.postFileCompanionShareChatKeepingNewer(hub, viewer, share, body)
		if postErr != nil {
			if fileCompanionShareChatUnsupported(postErr) {
				unsupported = true
				continue
			}
			if fileCompanionShareGone(postErr) {
				a.retireFileCompanionShare(share.Token)
				if goneErr == nil {
					goneErr = postErr
				}
				continue
			}
			if realErr == nil {
				realErr = postErr
			}
			continue
		}
		share.ChatRevision = chatRevision
		share.Path = canonical
		share.Mine = true
		share.Source = "cloud"
		if err := a.upsertFileCompanionCloud(share); err != nil {
			if realErr == nil {
				realErr = errors.New("文档列表无法保存")
			}
			continue
		}
		last = share
		synced = true
	}
	if realErr != nil {
		return FileCompanionShareResult{}, realErr
	}
	if !synced {
		if unsupported {
			return FileCompanionShareResult{}, errFileCompanionShareChatUnsupported
		}
		if goneErr == nil {
			goneErr = errors.New("还没有分享这份文档，无法同步更新")
		}
		return FileCompanionShareResult{}, goneErr
	}
	// The transcript landed; the images it names follow on their own channel.
	a.pushFileCompanionShareFigures(hub, viewer, shares, messages)
	return FileCompanionShareResult{
		URL:          last.ShareURL,
		Name:         last.Name,
		ExpiresAt:    last.ExpiresAt,
		Visibility:   last.Visibility,
		Permanent:    last.Permanent,
		Token:        last.Token,
		Revision:     last.Revision,
		ChatRevision: last.ChatRevision,
	}, nil
}

// prepareFileCompanionShareQuestion freezes the transcript the participants
// should see while the model is still answering. The revision on each share
// is the one this question read. The upload names it, so a copy that arrives
// after the finished answer does not replace that answer.
func (a *App) prepareFileCompanionShareQuestion(canonical, question string) ([]byte, []FileCompanionLibraryItem, bool) {
	question = strings.TrimSpace(question)
	if a == nil || canonical == "" || question == "" {
		return nil, nil, false
	}
	shares := a.fileCompanionSyncShares(canonical)
	if len(shares) == 0 {
		return nil, nil, false
	}
	messages := a.fileCompanionHistory(fileCompanionSessionID(canonical))
	if messages == nil {
		messages = []FileCompanionMessage{}
	}
	// Always append. The same words can be asked again after an answer, and
	// this snapshot is taken before the model stores this turn.
	messages = append(messages, FileCompanionMessage{Role: "user", Text: question})
	body, err := json.Marshal(messages)
	if err != nil {
		return nil, nil, false
	}
	return body, shares, true
}

func (a *App) sendFileCompanionShareQuestion(body []byte, shares []FileCompanionLibraryItem) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logFileCompanion("share question publish panic: %v", recovered)
		}
	}()
	if a == nil || len(body) == 0 || len(shares) == 0 {
		return
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return
	}
	for _, share := range shares {
		target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, share)
		if foreign && grant == "" {
			continue
		}
		revision, postErr := postFileCompanionShareChat(target, auth, grant, share.Token, body, share.ChatRevision)
		if postErr != nil {
			var status *fileCompanionShareStatus
			if errors.As(postErr, &status) && status.status == http.StatusConflict {
				continue
			}
			logFileCompanion("share question publish failed token=%s", share.Token)
			continue
		}
		// The next question has to name this revision. Leaving the library
		// at the previous one makes that upload look stale and the hub
		// drops it.
		a.noteFileCompanionShareChatRevision(share.Token, revision)
	}
	var messages []FileCompanionMessage
	if json.Unmarshal(body, &messages) == nil {
		a.pushFileCompanionShareFigures(hub, viewer, shares, messages)
	}
}

// publishFileCompanionShareQuestion uploads the frozen question. The turn
// calls prepare first, then sends on the side, so the model is not waiting
// on the hub.
func (a *App) publishFileCompanionShareQuestion(canonical, question string) {
	body, shares, ok := a.prepareFileCompanionShareQuestion(canonical, question)
	if !ok {
		return
	}
	a.sendFileCompanionShareQuestion(body, shares)
}

// postFileCompanionShareChatKeepingNewer writes the host transcript unless
// the hub already has a newer one. A question posted at the start of the
// turn is a prefix of this body, so the answer replaces it. A later question
// that already landed is longer, and this older body must not erase it.
func (a *App) postFileCompanionShareChatKeepingNewer(hub, viewer string, share FileCompanionLibraryItem, body []byte) (int, error) {
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, share)
	if foreign && grant == "" {
		return 0, errors.New("请重新导入分享链接")
	}
	revision, err := postFileCompanionShareChat(target, auth, grant, share.Token, body, share.ChatRevision)
	if err == nil {
		return revision, nil
	}
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil || status.status != http.StatusConflict {
		return 0, err
	}
	remote, remoteRevision, getErr := getFileCompanionShareChat(target, auth, grant, share.Token)
	if getErr != nil || remoteRevision <= 0 {
		return 0, err
	}
	if !fileCompanionChatBodyAhead(body, remote) {
		return remoteRevision, nil
	}
	return postFileCompanionShareChat(target, auth, grant, share.Token, body, remoteRevision)
}

// fileCompanionChatBodyAhead reports that the host's local transcript should
// replace the hub copy. The same bytes, or a hub copy that already continued
// past this one, stay where they are.
func fileCompanionChatBodyAhead(local, remote []byte) bool {
	localMessages, localOK := fileCompanionChatMessages(local)
	remoteMessages, remoteOK := fileCompanionChatMessages(remote)
	if !localOK {
		return false
	}
	if !remoteOK {
		return true
	}
	n := len(localMessages)
	if len(remoteMessages) < n {
		n = len(remoteMessages)
	}
	for i := 0; i < n; i++ {
		if localMessages[i].Role != remoteMessages[i].Role || localMessages[i].Text != remoteMessages[i].Text {
			return true
		}
	}
	return len(localMessages) > len(remoteMessages)
}

func fileCompanionChatMessages(raw []byte) ([]FileCompanionMessage, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, true
	}
	var messages []FileCompanionMessage
	if json.Unmarshal(raw, &messages) != nil {
		return nil, false
	}
	return messages, true
}

func getFileCompanionShareChat(target, viewer, grant, token string) ([]byte, int, error) {
	req, err := http.NewRequest(http.MethodGet, target+"/api/mobile/documents/shares/"+token+"/chat", nil)
	if err != nil {
		return nil, 0, err
	}
	fileCompanionShareAuthorize(req, viewer, grant)
	client := hubHTTPClientWithTimeout(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(raw)}
	}
	revision := 0
	if header := strings.TrimSpace(resp.Header.Get("X-Companion-Chat-Revision")); header != "" {
		if value, convErr := strconv.Atoi(header); convErr == nil {
			revision = value
		}
	}
	return raw, revision, nil
}

// noteFileCompanionShareChatRevision raises the stored transcript counter.
// A slower answer must not move it backwards.
func (a *App) noteFileCompanionShareChatRevision(token string, revision int) {
	token = strings.TrimSpace(token)
	if a == nil || revision <= 0 || !fileCompanionShareTokenMatch.MatchString(token) {
		return
	}
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	items, ok := a.readFileCompanionLibraryLocked()
	if !ok {
		return
	}
	changed := false
	for i := range items {
		if items[i].Source != "cloud" || items[i].Token != token || revision <= items[i].ChatRevision {
			continue
		}
		items[i].ChatRevision = revision
		changed = true
	}
	if changed {
		_ = a.writeFileCompanionLibraryLocked(items)
	}
}

func postFileCompanionShareChat(target, viewer, grant, token string, body []byte, base int) (int, error) {
	req, err := http.NewRequest(http.MethodPost, target+"/api/mobile/documents/shares/"+token+"/chat", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	fileCompanionShareAuthorize(req, viewer, grant)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if base >= 0 {
		req.Header.Set("X-Companion-Chat-Base", strconv.Itoa(base))
	}
	client := hubHTTPClientWithTimeout(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(raw)}
	}
	var view struct {
		Token        string `json:"token"`
		ChatRevision int    `json:"chat_revision"`
	}
	if json.Unmarshal(raw, &view) != nil || !fileCompanionShareTokenMatch.MatchString(view.Token) {
		return 0, errors.New("云端没有返回分享聊天")
	}
	return view.ChatRevision, nil
}

// FileCompanionShareChatResult is the host transcript a reader applies in place.
type FileCompanionShareChatResult struct {
	Messages string `json:"messages"`
	Revision int    `json:"revision"`
}

// FetchFileCompanionShareChat downloads the host transcript for the open
// share. The bytes are also written into this file's session, so a later open
// shows the same lines without waiting for another poll.
func (a *App) FetchFileCompanionShareChat(path string) (FileCompanionShareChatResult, error) {
	if a == nil {
		return FileCompanionShareChatResult{}, errors.New("app unavailable")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return FileCompanionShareChatResult{}, err
	}
	item, ok := a.fileCompanionShareByPath(canonical)
	if !ok {
		return FileCompanionShareChatResult{}, errors.New("这份文档还没有导入分享")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareChatResult{}, err
	}
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return FileCompanionShareChatResult{}, errors.New("请重新导入分享链接")
	}
	req, err := http.NewRequest(http.MethodGet, target+"/api/mobile/documents/shares/"+item.Token+"/chat", nil)
	if err != nil {
		return FileCompanionShareChatResult{}, err
	}
	fileCompanionShareAuthorize(req, auth, grant)
	client := fileCompanionDirectClient(60 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return FileCompanionShareChatResult{}, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FileCompanionShareChatResult{}, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(raw)}
	}
	revision := 0
	if header := strings.TrimSpace(resp.Header.Get("X-Companion-Chat-Revision")); header != "" {
		if value, convErr := strconv.Atoi(header); convErr == nil {
			revision = value
		}
	}
	if _, ok := companionShareChatPayloadOK(raw); !ok {
		return FileCompanionShareChatResult{}, errors.New("分享聊天无法读取")
	}
	var messages []FileCompanionMessage
	if json.Unmarshal(raw, &messages) == nil {
		// A local turn is still writing this file's chat. Replacing the stored
		// transcript now would drop the question that started it, and the
		// turn's own save would then race this copy back. The window retries
		// after the turn.
		sessionID := fileCompanionSessionID(canonical)
		if a.fileCompanionHandler() == nil || a.fileCompanionHandler().inFlightTurnForUser("file-companion:"+sessionID) == nil {
			_ = a.writeFileCompanionProjectSession(sessionID, messages)
		}
	}
	return FileCompanionShareChatResult{Messages: string(raw), Revision: revision}, nil
}

func companionShareChatPayloadOK(raw []byte) ([]byte, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '[' || !json.Valid([]byte(trimmed)) {
		return nil, false
	}
	return []byte(trimmed), true
}

// FileCompanionShareNotesResult is the note list after one reader's line is
// published. NotesRevision is the list the caller should show.
type FileCompanionShareNotesResult struct {
	Notes         []FileCompanionShareNote `json:"notes"`
	NotesRevision int                      `json:"notesRevision"`
}

// AddFileCompanionShareNote publishes one reader's discussion as a note.
// The host transcript is unchanged. Everyone who can see the share receives
// the note on the next library pull.
func (a *App) AddFileCompanionShareNote(path, text string) (FileCompanionShareNotesResult, error) {
	if a == nil {
		return FileCompanionShareNotesResult{}, errors.New("app unavailable")
	}
	_, canonical, err := a.fileCompanionGrant(path)
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	item, ok := a.fileCompanionShareByPath(canonical)
	if !ok {
		return FileCompanionShareNotesResult{}, errors.New("这份文档还没有分享，不能写批注")
	}
	return a.addFileCompanionShareNoteByToken(item.Token, text, "")
}

// addFileCompanionShareNoteByToken publishes one note without needing the
// document open. replyTo is set only by the host's agent answering a reader
// note; an empty value is a reader's own discussion line.
func (a *App) addFileCompanionShareNoteByToken(token, text, replyTo string) (FileCompanionShareNotesResult, error) {
	if a == nil {
		return FileCompanionShareNotesResult{}, errors.New("app unavailable")
	}
	token = strings.TrimSpace(token)
	text = strings.TrimSpace(text)
	if token == "" || text == "" {
		return FileCompanionShareNotesResult{}, errors.New("无法保存批注")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	item, _ := a.fileCompanionCloudByToken(token)
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return FileCompanionShareNotesResult{}, errors.New("请重新导入分享链接")
	}
	payload, err := json.Marshal(map[string]string{"text": text, "reply_to": strings.TrimSpace(replyTo)})
	if err != nil {
		return FileCompanionShareNotesResult{}, errors.New("无法保存批注")
	}
	body, err := a.fileCompanionHubJSONAs(http.MethodPost, target+"/api/mobile/documents/shares/"+token+"/notes", auth, grant, payload, foreign)
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	notes, revision, err := decodeFileCompanionShareNotes(body)
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	if stored, storedRevision, ok := a.storeFileCompanionShareNotes(token, notes, revision); ok {
		notes, revision = stored, storedRevision
	}
	return FileCompanionShareNotesResult{Notes: notes, NotesRevision: revision}, nil
}

// ReviewFileCompanionShareNote lets the host pass or ignore one reader note.
// A note only reaches the host agent after it is approved. The Hub enforces the
// seat, so a participant calling this gets a forbidden error.
func (a *App) ReviewFileCompanionShareNote(token, noteID, decision string) (FileCompanionShareNotesResult, error) {
	if a == nil {
		return FileCompanionShareNotesResult{}, errors.New("app unavailable")
	}
	token = strings.TrimSpace(token)
	noteID = strings.TrimSpace(noteID)
	switch strings.TrimSpace(strings.ToLower(decision)) {
	case "approve", "approved":
		decision = "approve"
	case "ignore", "ignored":
		decision = "ignore"
	default:
		return FileCompanionShareNotesResult{}, errors.New("请选择通过或忽略")
	}
	if token == "" || noteID == "" {
		return FileCompanionShareNotesResult{}, errors.New("批注不存在")
	}
	hub, viewer, err := a.fileCompanionHubLogin()
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	payload, err := json.Marshal(map[string]string{"decision": decision})
	if err != nil {
		return FileCompanionShareNotesResult{}, errors.New("无法保存审核结果")
	}
	item, _ := a.fileCompanionCloudByToken(token)
	item.Token = token
	target, auth, grant, foreign := a.fileCompanionShareCall(hub, viewer, item)
	if foreign && grant == "" {
		return FileCompanionShareNotesResult{}, errors.New("请重新导入分享链接")
	}
	endpoint := target + "/api/mobile/documents/shares/" + url.PathEscape(token) + "/notes/" + url.PathEscape(noteID) + "/review"
	body, err := a.fileCompanionHubJSONAs(http.MethodPost, endpoint, auth, grant, payload, foreign)
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	notes, revision, err := decodeFileCompanionShareNotes(body)
	if err != nil {
		return FileCompanionShareNotesResult{}, err
	}
	if stored, storedRevision, ok := a.storeFileCompanionShareNotes(token, notes, revision); ok {
		notes, revision = stored, storedRevision
	}
	return FileCompanionShareNotesResult{Notes: notes, NotesRevision: revision}, nil
}

// storeFileCompanionShareNotes writes notes onto the cloud row already in
// the library. The document revision and path stay as they are: a host sync
// can finish while this POST is in flight, and replacing the row captured
// before the POST would hide that sync. A row the hub already dropped is not
// put back. When the library already has a newer notes revision, that list
// is what the caller shows.
func (a *App) storeFileCompanionShareNotes(token string, notes []FileCompanionShareNote, revision int) ([]FileCompanionShareNote, int, bool) {
	if a == nil || token == "" {
		return nil, 0, false
	}
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	items, ok := a.readFileCompanionLibraryLocked()
	if !ok {
		return nil, 0, false
	}
	for i := range items {
		if items[i].Source != "cloud" || items[i].Token != token {
			continue
		}
		if items[i].NotesRevision > revision {
			return cloneFileCompanionShareNotes(items[i].Notes), items[i].NotesRevision, true
		}
		items[i].Notes = cloneFileCompanionShareNotes(notes)
		items[i].NotesRevision = revision
		items[i].NotesKnown = true
		if err := a.writeFileCompanionLibraryLocked(items); err != nil {
			return nil, 0, false
		}
		return cloneFileCompanionShareNotes(items[i].Notes), revision, true
	}
	return nil, 0, false
}

func cloneFileCompanionShareNotes(notes []FileCompanionShareNote) []FileCompanionShareNote {
	out := make([]FileCompanionShareNote, len(notes))
	copy(out, notes)
	if out == nil {
		return []FileCompanionShareNote{}
	}
	return out
}

func decodeFileCompanionShareNotes(body []byte) ([]FileCompanionShareNote, int, error) {
	var payload struct {
		Notes         *[]fileCompanionNoteWire `json:"notes"`
		NotesRevision int                      `json:"notes_revision"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Notes == nil {
		return nil, 0, errors.New("云端批注无法读取")
	}
	notes := notesFromCompanionShareView(fileCompanionShareView{Notes: payload.Notes})
	if notes == nil {
		notes = []FileCompanionShareNote{}
	}
	return notes, payload.NotesRevision, nil
}

// fileCompanionShareCall picks the Hub that owns this row. A share imported
// from another Hub keeps that origin and never sends the home login there.
func (a *App) fileCompanionShareCall(homeHub, homeViewer string, item FileCompanionLibraryItem) (target, viewer, grant string, foreign bool) {
	origin := fileCompanionHubOrigin(item.HubOrigin)
	if origin != "" && origin != fileCompanionHubOrigin(homeHub) {
		return strings.TrimRight(origin, "/"), "", a.fileCompanionShareGrant(item.Token), true
	}
	return strings.TrimRight(homeHub, "/"), homeViewer, "", false
}

func (a *App) fileCompanionCloudByToken(token string) (FileCompanionLibraryItem, bool) {
	if a == nil || !fileCompanionShareTokenMatch.MatchString(token) {
		return FileCompanionLibraryItem{}, false
	}
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	items, ok := a.readFileCompanionLibraryLocked()
	if !ok {
		return FileCompanionLibraryItem{}, false
	}
	for _, item := range items {
		if item.Source == "cloud" && item.Token == token {
			return item, true
		}
	}
	return FileCompanionLibraryItem{}, false
}

func (a *App) fileCompanionShareByPath(canonical string) (FileCompanionLibraryItem, bool) {
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	items, ok := a.readFileCompanionLibraryLocked()
	if !ok {
		return FileCompanionLibraryItem{}, false
	}
	canonical = strings.TrimSpace(canonical)
	for _, item := range items {
		if item.Source != "cloud" || item.Token == "" || !fileCompanionShareTokenMatch.MatchString(item.Token) {
			continue
		}
		if item.Path == canonical {
			return item, true
		}
		if identity, err := fileCompanionCanonicalPath(item.Path); err == nil && identity == canonical {
			return item, true
		}
	}
	return FileCompanionLibraryItem{}, false
}

// fileCompanionItemIsHost reports whether this row holds the host seat. A row
// stored before host transfer existed has no answer from the Hub, and the owner
// was the host then, so it follows Mine.
func fileCompanionItemIsHost(item FileCompanionLibraryItem) bool {
	if item.HostKnown {
		return item.Host
	}
	return item.Mine
}

// fileCompanionSyncShares returns every cloud share this machine hosts for the
// open file. Only the host seat uploads the project: after a transfer the
// admin is a participant and must not overwrite the new host. A plain received
// copy is not included. The caller uploads outside the library lock, so the
// returned rows are the snapshots from this read.
func (a *App) fileCompanionSyncShares(canonical string) []FileCompanionLibraryItem {
	fileCompanionLibraryMu.Lock()
	defer fileCompanionLibraryMu.Unlock()
	items, ok := a.readFileCompanionLibraryLocked()
	if !ok {
		return nil
	}
	canonical = strings.TrimSpace(canonical)
	out := make([]FileCompanionLibraryItem, 0, 1)
	seen := map[string]bool{}
	for _, item := range items {
		if item.Source != "cloud" || !fileCompanionItemIsHost(item) || item.Token == "" || seen[item.Token] {
			continue
		}
		if item.Path != canonical {
			identity, err := fileCompanionCanonicalPath(item.Path)
			if err != nil || identity != canonical {
				continue
			}
		}
		seen[item.Token] = true
		out = append(out, item)
	}
	return out
}

// fileCompanionShareGone reports that the hub will not take another update
// for this token. A 404 without a message is an old hub, not a missing share.
func fileCompanionShareGone(err error) bool {
	var status *fileCompanionShareStatus
	if !errors.As(err, &status) || status == nil {
		return false
	}
	msg := strings.TrimSpace(status.message)
	switch status.status {
	case http.StatusGone:
		return msg != ""
	case http.StatusNotFound:
		return msg == "分享链接不存在"
	default:
		return false
	}
}

func postFileCompanionShareSync(target, viewer, grant, token, name string, raw io.Reader) (fileCompanionShareView, error) {
	pipeReader, pipeWriter := io.Pipe()
	writer := multipart.NewWriter(pipeWriter)
	go func() {
		var writeErr error
		defer func() { _ = pipeWriter.CloseWithError(writeErr) }()
		if writeErr = writer.WriteField("filename", name); writeErr != nil {
			return
		}
		ext := filepath.Ext(name)
		if ext == "" {
			ext = ".bin"
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", fmt.Sprintf(
			`form-data; name="file"; filename="%s"; filename*=UTF-8''%s`,
			"upload"+ext,
			percentEncodeRFC5987(name),
		))
		header.Set("Content-Type", "application/octet-stream")
		part, err := writer.CreatePart(header)
		if err != nil {
			writeErr = err
			return
		}
		n, err := io.Copy(part, io.LimitReader(raw, mobileDocumentOriginalMaxBytes+1))
		if err != nil {
			writeErr = err
			return
		}
		if n > mobileDocumentOriginalMaxBytes {
			writeErr = errors.New("文件过大")
			return
		}
		writeErr = writer.Close()
	}()
	req, err := http.NewRequest(http.MethodPost, target+"/api/mobile/documents/shares/"+token+"/sync", pipeReader)
	if err != nil {
		_ = pipeWriter.CloseWithError(err)
		return fileCompanionShareView{}, err
	}
	fileCompanionShareAuthorize(req, viewer, grant)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	client := hubHTTPClientWithTimeout(3 * time.Minute)
	resp, err := client.Do(req)
	if err != nil {
		return fileCompanionShareView{}, errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fileCompanionShareView{}, &fileCompanionShareStatus{status: resp.StatusCode, message: fileCompanionShareMessage(body)}
	}
	var view fileCompanionShareView
	if json.Unmarshal(body, &view) != nil || !fileCompanionShareTokenMatch.MatchString(view.Token) {
		return fileCompanionShareView{}, errors.New("云端没有返回分享链接")
	}
	return view, nil
}
