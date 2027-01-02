package desktopd

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// DirEntry is one structured entry returned by ListDirEntries for the GUI
// workspace browser so callers never parse ls -la text.
type DirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir"`
	Size      int64  `json:"size"`
	MtimeUnix int64  `json:"mtime_unix"`
}

// volumeMount describes a resolved host mountpoint for one logical container
// root prefix (either /home/desktop or /desktops/.scratch).
type volumeMount struct {
	logicalRoot string
	volumeName  string
	mountpoint  string
	rel         string
}

// volumeDirectFSEnabled reports whether DESKTOPD_VOLUME_DIRECT_FS allows
// bypassing container exec for persistent volume paths.
func volumeDirectFSEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DESKTOPD_VOLUME_DIRECT_FS"))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// volumeDirectCandidate reports whether this Service can attempt direct host
// volume I/O and returns a structured skip reason when it cannot.
func (s *Service) volumeDirectCandidate() (bool, string) {
	if s == nil {
		return false, "disabled"
	}
	if !volumeDirectFSEnabled() {
		return false, "disabled"
	}
	if s.VolumeRoot != "" {
		return true, ""
	}
	if runtime.GOOS != "linux" {
		return false, "non_linux"
	}
	if s.Machines != nil || s.RunCommand != nil {
		return false, "disabled"
	}
	return true, ""
}

// SupportsVolumeDirectFS reports whether this desktopd process can access
// Docker persistent volumes directly without starting a container.
func (s *Service) SupportsVolumeDirectFS() bool {
	ok, _ := s.volumeDirectCandidate()
	return ok
}

// volumeMapping maps a normalized container path inside a persistent volume
// to its Docker volume name, logical root prefix, and relative path.
func volumeMapping(spec Spec, logicalPath string) (volumeName, logicalRoot, rel string, ok bool) {
	key, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return "", "", "", false
	}
	clean := path.Clean(logicalPath)
	homeRoot := desktop.ContainerHome
	if clean == homeRoot || strings.HasPrefix(clean, homeRoot+"/") {
		rel = strings.TrimPrefix(strings.TrimPrefix(clean, homeRoot), "/")
		return "maclaw-home-" + key, homeRoot, rel, true
	}
	scratchRoot := "/desktops/.scratch"
	if clean == scratchRoot || strings.HasPrefix(clean, scratchRoot+"/") {
		rel = strings.TrimPrefix(strings.TrimPrefix(clean, "/desktops"), "/")
		return "maclaw-desktops-" + key, "/desktops", rel, true
	}
	return "", "", "", false
}

// resolveVolumeMount returns the verified host directory for volumeName.
// It checks os.Stat(mp).IsDir() so remote Docker daemons or containerized
// desktopd instances without the volumes bind-mount fall back cleanly.
func (s *Service) resolveVolumeMount(ctx context.Context, volumeName string) (string, bool) {
	if s.VolumeRoot != "" {
		mp := filepath.Join(s.VolumeRoot, volumeName)
		if info, err := os.Stat(mp); err == nil && info.IsDir() {
			return mp, true
		}
		return "", false
	}
	if cached, ok := s.volumeMounts.Load(volumeName); ok {
		mp, _ := cached.(string)
		if mp != "" {
			if info, err := os.Stat(mp); err == nil && info.IsDir() {
				return mp, true
			}
		}
		s.volumeMounts.Delete(volumeName)
	}
	out, err := s.docker(ctx, "volume", "inspect", "--format", "{{.Mountpoint}}", volumeName)
	if err != nil {
		return "", false
	}
	mp := strings.TrimSpace(out)
	if mp == "" {
		return "", false
	}
	info, err := os.Stat(mp)
	if err != nil || !info.IsDir() {
		return "", false
	}
	s.volumeMounts.Store(volumeName, mp)
	return mp, true
}

// resolveVolumeTarget resolves a normalized container path onto the host
// mountpoint. Callers MUST pass a spec already normalized by normalize() so
// isolated bot IDs (BotUserSep) are stripped before UserKey is computed.
func (s *Service) resolveVolumeTarget(ctx context.Context, spec Spec, logicalPath string) (volumeMount, bool, string) {
	ok, reason := s.volumeDirectCandidate()
	if !ok {
		return volumeMount{}, false, reason
	}
	volName, logicalRoot, rel, inside := volumeMapping(spec, logicalPath)
	if !inside {
		return volumeMount{}, false, "outside_volume"
	}
	mp, found := s.resolveVolumeMount(ctx, volName)
	if !found {
		return volumeMount{}, false, "mountpoint_unavailable"
	}
	return volumeMount{
		logicalRoot: logicalRoot,
		volumeName:  volName,
		mountpoint:  mp,
		rel:         rel,
	}, true, ""
}

// hostJoin joins mountpoint and a slash-separated relative path safely.
func (m volumeMount) hostJoin(rel string) string {
	if rel == "" {
		return filepath.Clean(m.mountpoint)
	}
	return filepath.Join(m.mountpoint, filepath.FromSlash(rel))
}

// withinMount verifies that realPath is strictly inside (or equal to) realRoot.
func withinMount(realRoot, realPath string) bool {
	realRoot = filepath.Clean(realRoot)
	realPath = filepath.Clean(realPath)
	if realPath == realRoot {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(realRoot, sep) {
		realRoot += sep
	}
	return strings.HasPrefix(realPath, realRoot)
}

// logicalFromReal maps a verified host path under realRoot back to its
// container logical path.
func (m volumeMount) logicalFromReal(realRoot, realPath string) string {
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == "." {
		return m.logicalRoot
	}
	return path.Join(m.logicalRoot, filepath.ToSlash(rel))
}

// redactHostPath scrubs any host mountpoint prefix from an error before it
// leaves desktopd.
func (m volumeMount) redactHostPath(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	cleanMP := filepath.Clean(m.mountpoint)
	if cleanMP != "" && strings.Contains(msg, cleanMP) {
		msg = strings.ReplaceAll(msg, cleanMP, m.logicalRoot)
	}
	return fmt.Errorf("%w: %s", ErrDocker, msg)
}

// evalReadPath resolves symlinks on target and enforces that the real path
// stays inside the volume mountpoint. For /desktop-file (link=true), it also
// re-validates the resolved path against desktop.DeliverableContainerPath.
func (m volumeMount) evalReadPath(requireDeliverable bool) (string, error) {
	realRoot, err := filepath.EvalSymlinks(m.mountpoint)
	if err != nil {
		return "", m.redactHostPath(err)
	}
	candidate := m.hostJoin(m.rel)
	realTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s: no such file or directory", ErrDocker, path.Join(m.logicalRoot, m.rel))
		}
		return "", m.redactHostPath(err)
	}
	if !withinMount(realRoot, realTarget) {
		return "", fmt.Errorf("%w: path escapes volume boundary", ErrInvalid)
	}
	if requireDeliverable {
		logical := m.logicalFromReal(realRoot, realTarget)
		if _, err := desktop.DeliverableContainerPath(logical); err != nil {
			return "", fmt.Errorf("%w: path is not a deliverable file", ErrInvalid)
		}
	}
	return realTarget, nil
}

// ensureWriteParent validates the longest existing ancestor against symlinks
// escaping the volume, creates missing parent directories, and chowns newly
// created directories to match the volume root owner.
func (m volumeMount) ensureWriteParent() (realRoot, hostTarget string, uid, gid int, hasOwner bool, createdDirs []string, err error) {
	realRoot, err = filepath.EvalSymlinks(m.mountpoint)
	if err != nil {
		return "", "", 0, 0, false, nil, m.redactHostPath(err)
	}
	uid, gid, hasOwner = volumeRootOwner(realRoot)

	candidate := m.hostJoin(m.rel)
	parent := filepath.Dir(candidate)
	if !withinMount(realRoot, parent) {
		return "", "", 0, 0, false, nil, fmt.Errorf("%w: path escapes volume boundary", ErrInvalid)
	}

	// Find longest existing ancestor and verify it stays inside the volume.
	var missing []string
	cur := parent
	for {
		_, statErr := os.Lstat(cur)
		if statErr == nil {
			break
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return "", "", 0, 0, false, nil, m.redactHostPath(statErr)
		}
		if filepath.Clean(cur) == filepath.Clean(realRoot) {
			break
		}
		missing = append(missing, cur)
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	realAncestor, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", "", 0, 0, false, nil, m.redactHostPath(err)
	}
	if !withinMount(realRoot, realAncestor) {
		return "", "", 0, 0, false, nil, fmt.Errorf("%w: path escapes volume boundary", ErrInvalid)
	}

	// Create missing directories one level at a time inside realAncestor.
	created := make([]string, 0, len(missing))
	for i := len(missing) - 1; i >= 0; i-- {
		base := filepath.Base(missing[i])
		nextDir := filepath.Join(realAncestor, base)
		if mkErr := os.Mkdir(nextDir, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return "", "", 0, 0, false, created, m.redactHostPath(mkErr)
		} else if errors.Is(mkErr, os.ErrExist) {
			resolvedExisting, rerr := filepath.EvalSymlinks(nextDir)
			if rerr != nil {
				return "", "", 0, 0, false, created, m.redactHostPath(rerr)
			}
			if !withinMount(realRoot, resolvedExisting) {
				return "", "", 0, 0, false, created, fmt.Errorf("%w: path escapes volume boundary", ErrInvalid)
			}
			realAncestor = resolvedExisting
			continue
		} else {
			created = append(created, nextDir)
			if hasOwner {
				if chownErr := chownPathTo(nextDir, uid, gid); chownErr != nil {
					return "", "", 0, 0, false, created, m.redactHostPath(chownErr)
				}
			}
		}
		realAncestor = nextDir
	}

	// Reject existing symlink targets so writes never follow a link out.
	target := filepath.Join(realAncestor, filepath.Base(candidate))
	if info, lerr := os.Lstat(target); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", "", 0, 0, false, created, fmt.Errorf("%w: refusing to write through symlink", ErrInvalid)
	}
	if !withinMount(realRoot, target) {
		return "", "", 0, 0, false, created, fmt.Errorf("%w: path escapes volume boundary", ErrInvalid)
	}
	return realRoot, target, uid, gid, hasOwner, created, nil
}

func (s *Service) logVolumeHit(op, logicalPath string, start time.Time) {
	log.Printf("[desktopd] volume-fs hit op=%s path=%s ms=%d", op, logicalPath, time.Since(start).Milliseconds())
}

func (s *Service) markVolumeDirty(tenantID, userID string) {
	if s == nil {
		return
	}
	key := tenantID + "\x00" + userID
	v, _ := s.volumeDirtyGen.LoadOrStore(key, new(int64))
	atomic.AddInt64(v.(*int64), 1)
}

func (s *Service) volumeDirtyVersion(tenantID, userID string) int64 {
	if s == nil {
		return 0
	}
	v, ok := s.volumeDirtyGen.Load(tenantID + "\x00" + userID)
	if !ok {
		return 0
	}
	return atomic.LoadInt64(v.(*int64))
}

func (s *Service) volumeSyncedVersion(tenantID, userID string) int64 {
	if s == nil {
		return 0
	}
	v, ok := s.lastSyncedGen.Load(tenantID + "\x00" + userID)
	if !ok {
		return 0
	}
	return atomic.LoadInt64(v.(*int64))
}

func (s *Service) setVolumeSyncedVersion(tenantID, userID string, gen int64) {
	if s == nil {
		return
	}
	key := tenantID + "\x00" + userID
	v, _ := s.lastSyncedGen.LoadOrStore(key, new(int64))
	for {
		cur := atomic.LoadInt64(v.(*int64))
		if gen <= cur || atomic.CompareAndSwapInt64(v.(*int64), cur, gen) {
			return
		}
	}
}

// syncDirtySleepingVolumes flushes volumes modified offline while Stage-2
// object storage sleep is enabled without starting any desktop container.
func (s *Service) syncDirtySleepingVolumes(ctx context.Context) {
	if s == nil || !s.Stage2Sleep || s.VolumeSync == nil {
		return
	}
	s.volumeDirtyGen.Range(func(k, v any) bool {
		key, ok := k.(string)
		if !ok {
			return true
		}
		dirty := atomic.LoadInt64(v.(*int64))
		parts := strings.SplitN(key, "\x00", 2)
		if len(parts) != 2 {
			return true
		}
		tenantID, userID := parts[0], parts[1]
		synced := s.volumeSyncedVersion(tenantID, userID)
		if dirty <= synced {
			return true
		}
		err := s.withUserContext(ctx, tenantID, userID, func() error {
			if s.userBusy(tenantID, userID) {
				return nil
			}
			curDirty := s.volumeDirtyVersion(tenantID, userID)
			curSynced := s.volumeSyncedVersion(tenantID, userID)
			if curDirty <= curSynced {
				return nil
			}
			running, runErr := s.containerRunning(ctx, containerName(tenantID, userID))
			if runErr != nil || running {
				// Running desktop will sync on its next sleep.
				return nil
			}
			if syncErr := s.syncFourVolumes(ctx, tenantID, userID); syncErr != nil {
				return syncErr
			}
			s.setVolumeSyncedVersion(tenantID, userID, curDirty)
			log.Printf("[desktopd] volume-dirty-sync tenant=%s user=%s gen=%d->%d", tenantID, userID, curSynced, curDirty)
			return nil
		})
		if err != nil {
			log.Printf("[desktopd] volume-dirty-sync failed tenant=%s user=%s: %v", tenantID, userID, err)
		}
		return true
	})
}

func (s *Service) volumeReadFile(ctx context.Context, spec Spec, logicalPath string) (string, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return "", false, nil
	}
	start := time.Now()
	var text string
	err := s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		realTarget, rerr := m.evalReadPath(false)
		if rerr != nil {
			return rerr
		}
		f, ferr := os.Open(realTarget)
		if ferr != nil {
			return m.redactHostPath(ferr)
		}
		defer f.Close()
		raw, rerr := io.ReadAll(io.LimitReader(f, desktop.FileReadMax+1))
		if rerr != nil {
			return m.redactHostPath(rerr)
		}
		if len(raw) > desktop.FileReadMax {
			cut, _ := desktop.CapHead(string(raw), desktop.FileReadMax)
			text = cut
			return nil
		}
		if len(raw) == 0 {
			text = "(empty file)"
			return nil
		}
		text = string(raw)
		return nil
	})
	if err == nil {
		s.logVolumeHit("read", logicalPath, start)
	}
	return text, true, err
}

func (s *Service) volumeReadBytes(ctx context.Context, spec Spec, logicalPath string, requireDeliverable bool) (string, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return "", false, nil
	}
	start := time.Now()
	var encoded string
	err := s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		realTarget, rerr := m.evalReadPath(requireDeliverable)
		if rerr != nil {
			return rerr
		}
		f, ferr := os.Open(realTarget)
		if ferr != nil {
			return m.redactHostPath(ferr)
		}
		defer f.Close()
		raw, rerr := io.ReadAll(io.LimitReader(f, desktop.FileBytesMax+1))
		if rerr != nil {
			return m.redactHostPath(rerr)
		}
		if len(raw) > desktop.FileBytesMax {
			return fmt.Errorf("%w: file is too large", ErrInvalid)
		}
		encoded = base64.StdEncoding.EncodeToString(raw)
		return nil
	})
	if err == nil {
		op := "bytes"
		if requireDeliverable {
			op = "link"
		}
		s.logVolumeHit(op, logicalPath, start)
	}
	return encoded, true, err
}

func (s *Service) volumeWriteFile(ctx context.Context, spec Spec, logicalPath, content string) (string, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return "", false, nil
	}
	start := time.Now()
	err := s.withUserFileContext(ctx, spec.TenantID, spec.UserID, logicalPath, func() error {
		_, target, uid, gid, hasOwner, _, perr := m.ensureWriteParent()
		if perr != nil {
			return perr
		}
		if werr := writeAtomicFile(target, []byte(content), uid, gid, hasOwner); werr != nil {
			return m.redactHostPath(werr)
		}
		s.markVolumeDirty(spec.TenantID, spec.UserID)
		return nil
	})
	if err == nil {
		s.logVolumeHit("write", logicalPath, start)
		return fmt.Sprintf("Wrote %s (%d bytes).", logicalPath, len(content)), true, nil
	}
	return "", true, err
}

func (s *Service) volumeEditFile(ctx context.Context, spec Spec, logicalPath, oldStr, newStr string) (string, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return "", false, nil
	}
	start := time.Now()
	err := s.withUserFileContext(ctx, spec.TenantID, spec.UserID, logicalPath, func() error {
		realTarget, rerr := m.evalReadPath(false)
		if rerr != nil {
			return rerr
		}
		f, ferr := os.Open(realTarget)
		if ferr != nil {
			return m.redactHostPath(ferr)
		}
		raw, rerr := io.ReadAll(io.LimitReader(f, desktop.FileContentMax+1))
		f.Close()
		if rerr != nil {
			return m.redactHostPath(rerr)
		}
		if len(raw) > desktop.FileContentMax {
			return fmt.Errorf("%w: file is too large to edit", ErrInvalid)
		}
		next, eerr := desktop.ApplyEdit(string(raw), oldStr, newStr)
		if eerr != nil {
			return eerr
		}
		_, target, uid, gid, hasOwner, _, perr := m.ensureWriteParent()
		if perr != nil {
			return perr
		}
		if werr := writeAtomicFile(target, []byte(next), uid, gid, hasOwner); werr != nil {
			return m.redactHostPath(werr)
		}
		s.markVolumeDirty(spec.TenantID, spec.UserID)
		return nil
	})
	if err == nil {
		s.logVolumeHit("edit", logicalPath, start)
		return fmt.Sprintf("Updated %s.", logicalPath), true, nil
	}
	return "", true, err
}

func (s *Service) volumeListFile(ctx context.Context, spec Spec, logicalPath string) (string, bool, error) {
	entries, handled, err := s.volumeListDirEntries(ctx, spec, logicalPath, false)
	if !handled || err != nil {
		return "", handled, err
	}
	if len(entries) == 0 {
		return logicalPath + "\n(empty)", true, nil
	}
	var b strings.Builder
	b.WriteString(logicalPath)
	for _, e := range entries {
		kind := "-"
		if e.IsDir {
			kind = "d"
		}
		b.WriteString(fmt.Sprintf("\n%s %10d %s %s", kind, e.Size, time.Unix(e.MtimeUnix, 0).UTC().Format("2006-01-02 15:04"), e.Name))
	}
	return b.String(), true, nil
}

func (s *Service) volumeListDirEntries(ctx context.Context, spec Spec, logicalPath string, requireDeliverable bool) ([]DirEntry, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return nil, false, nil
	}
	start := time.Now()
	var out []DirEntry
	err := s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		realTarget, rerr := m.evalReadPath(requireDeliverable)
		if rerr != nil {
			return rerr
		}
		info, serr := os.Stat(realTarget)
		if serr != nil {
			return m.redactHostPath(serr)
		}
		if !info.IsDir() {
			out = []DirEntry{{
				Name:      filepath.Base(realTarget),
				Path:      logicalPath,
				IsDir:     false,
				Size:      info.Size(),
				MtimeUnix: info.ModTime().Unix(),
			}}
			return nil
		}
		dirEntries, derr := os.ReadDir(realTarget)
		if derr != nil {
			return m.redactHostPath(derr)
		}
		out = make([]DirEntry, 0, len(dirEntries))
		for _, de := range dirEntries {
			fi, ierr := de.Info()
			if ierr != nil {
				continue
			}
			out = append(out, DirEntry{
				Name:      de.Name(),
				Path:      path.Join(logicalPath, de.Name()),
				IsDir:     de.IsDir(),
				Size:      fi.Size(),
				MtimeUnix: fi.ModTime().Unix(),
			})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].IsDir != out[j].IsDir {
				return out[i].IsDir
			}
			return out[i].Name < out[j].Name
		})
		return nil
	})
	if err == nil {
		s.logVolumeHit("list", logicalPath, start)
	}
	return out, true, err
}

// ListDirEntries returns structured directory entries for the GUI workspace
// browser. It prefers Volume-Direct FS so sleeping containers stay asleep.
func (s *Service) ListDirEntries(ctx context.Context, tenantID, userID, filePath string) ([]DirEntry, error) {
	if strings.TrimSpace(filePath) == "" {
		filePath = path.Join(desktop.ContainerHome, "work")
	}
	filePath, err := desktop.DeliverableContainerPath(filePath)
	if err != nil {
		return nil, err
	}
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return nil, err
	}
	entries, handled, err := s.volumeListDirEntries(ctx, spec, filePath, true)
	if handled {
		return entries, err
	}
	// Fallback when direct volume access is unavailable.
	text, err := s.ListFile(ctx, tenantID, userID, filePath)
	if err != nil {
		return nil, err
	}
	return parseFallbackListEntries(filePath, text), nil
}

func parseFallbackListEntries(parent, text string) []DirEntry {
	lines := strings.Split(text, "\n")
	if len(lines) <= 1 {
		return nil
	}
	var out []DirEntry
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" || line == "(empty)" || strings.HasPrefix(line, "total ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		name := fields[len(fields)-1]
		if name == "." || name == ".." {
			continue
		}
		out = append(out, DirEntry{
			Name:  name,
			Path:  path.Join(parent, name),
			IsDir: strings.HasPrefix(fields[0], "d"),
		})
	}
	return out
}

func (s *Service) volumeUploadFile(ctx context.Context, spec Spec, logicalPath string, body io.Reader, size int64) (string, bool, error) {
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, logicalPath)
	if !ok {
		return "", false, nil
	}
	start := time.Now()
	counted := &countingReader{r: io.LimitReader(body, desktop.UploadHardMax+1)}
	err := s.withUserFileContext(ctx, spec.TenantID, spec.UserID, logicalPath, func() error {
		_, target, uid, gid, hasOwner, createdDirs, perr := m.ensureWriteParent()
		if perr != nil {
			return perr
		}
		partial := target + ".partial"
		if info, lerr := os.Lstat(partial); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: refusing to upload through symlink", ErrInvalid)
		}
		f, ferr := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if ferr != nil {
			return m.redactHostPath(ferr)
		}
		_, cerr := io.Copy(f, counted)
		if cerr == nil {
			cerr = f.Sync()
		}
		f.Close()
		abandon := func(cause error) error {
			_ = os.Remove(partial)
			if hasOwner {
				for _, d := range createdDirs {
					_ = chownPathTo(d, uid, gid)
				}
			}
			return cause
		}
		if cerr != nil {
			return abandon(m.redactHostPath(cerr))
		}
		if counted.n != size {
			return abandon(fmt.Errorf("%w: upload was cut short (%d of %d bytes)", ErrInvalid, counted.n, size))
		}
		// Bytes are durable in .partial; finish chown + rename even if caller canceled.
		if hasOwner {
			if chownErr := chownPathTo(partial, uid, gid); chownErr != nil {
				return abandon(m.redactHostPath(chownErr))
			}
		}
		if rerr := os.Rename(partial, target); rerr != nil {
			return abandon(m.redactHostPath(rerr))
		}
		s.markVolumeDirty(spec.TenantID, spec.UserID)
		return nil
	})
	if err == nil {
		s.logVolumeHit("upload", logicalPath, start)
		return fmt.Sprintf("Wrote %s (%d bytes).", logicalPath, counted.n), true, nil
	}
	return "", true, err
}

func writeAtomicFile(target string, data []byte, uid, gid int, hasOwner bool) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".maclaw-write-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if hasOwner {
		if err := chownPathTo(tmpName, uid, gid); err != nil {
			cleanup()
			return err
		}
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

// OpenDeliverableStream opens a deliverable file on the persistent volume for
// streaming HTTP download without base64 encoding or waking a container.
// Returns ErrNoDirectStream when Volume-Direct FS is unavailable.
var ErrNoDirectStream = errors.New("direct volume stream unavailable")

func (s *Service) OpenDeliverableStream(ctx context.Context, tenantID, userID, filePath string) (io.ReadCloser, int64, error) {
	resolved, err := desktop.DeliverableContainerPath(filePath)
	if err != nil {
		return nil, 0, err
	}
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return nil, 0, err
	}
	m, ok, _ := s.resolveVolumeTarget(ctx, spec, resolved)
	if !ok {
		return nil, 0, ErrNoDirectStream
	}
	start := time.Now()
	var file *os.File
	var size int64
	err = s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		realTarget, rerr := m.evalReadPath(true)
		if rerr != nil {
			return rerr
		}
		f, ferr := os.Open(realTarget)
		if ferr != nil {
			return m.redactHostPath(ferr)
		}
		info, serr := f.Stat()
		if serr != nil {
			f.Close()
			return m.redactHostPath(serr)
		}
		if info.IsDir() {
			f.Close()
			return fmt.Errorf("%w: path is a directory", ErrInvalid)
		}
		file = f
		size = info.Size()
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	s.logVolumeHit("stream", resolved, start)
	return file, size, nil
}
