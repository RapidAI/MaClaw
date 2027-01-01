package desktopd

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// PocketNTRepo is the only release source. A mirror URL is refused so
	// an auto-update cannot be pointed at an unsigned payload.
	PocketNTRepo = "everettjf/PocketNT"
	pocketNTAPI  = "https://api.github.com/repos/" + PocketNTRepo + "/releases/latest"
	// PocketNTInstallRoot is the shared lower layer. Per-user overlay
	// upper directories live beside it and are never replaced by an update.
	// Releases land in releases/<ver>/; current is a symlink swapped onto
	// the version that passed the smoke test.
	PocketNTInstallRoot = "/opt/pocketnt"
	pocketNTVersionFile = "VERSION"
	pocketNTReleasesDir = "releases"
	pocketNTCurrentLink = "current"
	// PocketNTCheckInterval is how often the background checker looks for a
	// newer official tarball. A create never waits for that loop.
	PocketNTCheckInterval = 6 * time.Hour
	// PocketNTCreateTimeout is the longest a desktop create waits for a
	// newer release. Past that it uses the local current link.
	PocketNTCreateTimeout = 5 * time.Second
	pocketNTSmokeTimeout  = 20 * time.Second
)

// PocketNTRelease is one official Linux tarball.
type PocketNTRelease struct {
	Version string `json:"version"`
	Asset   string `json:"asset"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Arch    string `json:"arch"`
	Size    int64  `json:"size"`
}

// PocketNTStatus is what an operator can read without starting a download.
type PocketNTStatus struct {
	Installed string `json:"installed"`
	Latest    string `json:"latest"`
	Arch      string `json:"arch"`
	Update    bool   `json:"update"`
	Asset     string `json:"asset,omitempty"`
}

type pocketNTAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
	Size               int64  `json:"size"`
}

type pocketNTReleaseJSON struct {
	TagName string          `json:"tag_name"`
	Assets  []pocketNTAsset `json:"assets"`
}

// PocketNTFetcher replaces the GitHub client in tests.
type PocketNTFetcher interface {
	Latest(ctx context.Context) (PocketNTRelease, error)
	Download(ctx context.Context, release PocketNTRelease, dest string) error
}

type githubPocketNT struct {
	client *http.Client
}

func (g githubPocketNT) http() *http.Client {
	if g.client != nil {
		return g.client
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

func (g githubPocketNT) Latest(ctx context.Context) (PocketNTRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pocketNTAPI, nil)
	if err != nil {
		return PocketNTRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "maclaw-desktopd")
	resp, err := g.http().Do(req)
	if err != nil {
		return PocketNTRelease{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PocketNTRelease{}, fmt.Errorf("%w: pocketnt release status %d", ErrDocker, resp.StatusCode)
	}
	var body pocketNTReleaseJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return PocketNTRelease{}, err
	}
	return selectPocketNTAsset(body, runtime.GOARCH)
}

func (g githubPocketNT) Download(ctx context.Context, release PocketNTRelease, dest string) error {
	if err := pocketNTURL(release.URL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, release.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "maclaw-desktopd")
	resp, err := g.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: pocketnt download status %d", ErrDocker, resp.StatusCode)
	}
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, sum), io.LimitReader(resp.Body, 64<<20))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || (release.Size > 0 && n != release.Size) {
		_ = os.Remove(dest)
	}
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if release.Size > 0 && n != release.Size {
		return fmt.Errorf("%w: pocketnt size %d", ErrInvalid, n)
	}
	got := hex.EncodeToString(sum.Sum(nil))
	if !strings.EqualFold(got, release.SHA256) {
		_ = os.Remove(dest)
		return fmt.Errorf("%w: pocketnt sha256 mismatch", ErrInvalid)
	}
	return nil
}

func selectPocketNTAsset(body pocketNTReleaseJSON, goarch string) (PocketNTRelease, error) {
	version := strings.TrimPrefix(strings.TrimSpace(body.TagName), "v")
	if version == "" || strings.ContainsAny(version, " /\t\r\n") {
		return PocketNTRelease{}, fmt.Errorf("%w: pocketnt version", ErrInvalid)
	}
	arch := pocketNTArch(goarch)
	want := "PocketNT-" + version + "-linux-" + arch + ".tar.gz"
	for _, asset := range body.Assets {
		if asset.Name != want {
			continue
		}
		sum := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(asset.Digest)), "sha256:")
		if len(sum) != 64 {
			return PocketNTRelease{}, fmt.Errorf("%w: pocketnt digest", ErrInvalid)
		}
		if err := pocketNTURL(asset.BrowserDownloadURL); err != nil {
			return PocketNTRelease{}, err
		}
		return PocketNTRelease{
			Version: version, Asset: asset.Name, URL: asset.BrowserDownloadURL,
			SHA256: sum, Arch: arch, Size: asset.Size,
		}, nil
	}
	return PocketNTRelease{}, fmt.Errorf("%w: pocketnt linux asset %s", ErrNoDesktop, want)
}

func pocketNTArch(goarch string) string {
	switch goarch {
	case "arm64":
		return "arm64"
	default:
		return "x64"
	}
}

func pocketNTURL(raw string) error {
	prefix := "https://github.com/" + PocketNTRepo + "/releases/download/"
	if !strings.HasPrefix(raw, prefix) || strings.Contains(raw, "..") {
		return fmt.Errorf("%w: pocketnt url", ErrInvalid)
	}
	return nil
}

// PocketNTCheck reports the installed version and whether GitHub has a
// newer official Linux tarball. It does not download.
func (s *Service) PocketNTCheck(ctx context.Context) (PocketNTStatus, error) {
	fetcher := s.pocketNTFetcher()
	latest, err := fetcher.Latest(ctx)
	if err != nil {
		return PocketNTStatus{}, err
	}
	installed := s.pocketNTInstalled()
	return PocketNTStatus{
		Installed: installed,
		Latest:    latest.Version,
		Arch:      latest.Arch,
		Update:    installed == "" || pocketNTLess(installed, latest.Version),
		Asset:     latest.Asset,
	}, nil
}

// PocketNTUpdate downloads the latest official tarball, checks sha256, and
// extracts it into releases/<ver>/. current is swapped only after the smoke
// test passes. A failed smoke test deletes the new tree and leaves the
// previous current link in place. User overlay upper directories are not
// touched. A running desktop keeps its current mount until the next
// EnsureWindows recreates the container.
var pocketNTNilUpdateMu sync.Mutex

func (s *Service) PocketNTUpdate(ctx context.Context) (PocketNTStatus, error) {
	mu := &pocketNTNilUpdateMu
	if s != nil {
		mu = &s.pocketNTUpdateMu
	}
	mu.Lock()
	defer mu.Unlock()
	fetcher := s.pocketNTFetcher()
	latest, err := fetcher.Latest(ctx)
	if err != nil {
		return PocketNTStatus{}, err
	}
	if err := pocketNTVersion(latest.Version); err != nil {
		return PocketNTStatus{}, err
	}
	root := s.pocketNTRoot()
	previous := s.pocketNTInstalled()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return PocketNTStatus{}, err
	}
	if err := os.MkdirAll(filepath.Join(root, "rootfs-base"), 0o755); err != nil {
		return PocketNTStatus{}, err
	}
	releaseDir := pocketNTReleaseDir(root, latest.Version)
	if err := verifyPocketNTReleaseDir(releaseDir, latest.Version); err != nil {
		stage, err := os.MkdirTemp(root, ".pocketnt-update-")
		if err != nil {
			return PocketNTStatus{}, err
		}
		defer os.RemoveAll(stage)
		archive := filepath.Join(stage, filepath.Base(latest.Asset))
		if err := fetcher.Download(ctx, latest, archive); err != nil {
			return PocketNTStatus{}, err
		}
		extracted := filepath.Join(stage, "tree")
		if err := extractPocketNT(archive, extracted); err != nil {
			return PocketNTStatus{}, err
		}
		if err := os.WriteFile(filepath.Join(extracted, pocketNTVersionFile), []byte(latest.Version+"\n"), 0o644); err != nil {
			return PocketNTStatus{}, err
		}
		if err := os.MkdirAll(filepath.Join(root, pocketNTReleasesDir), 0o755); err != nil {
			return PocketNTStatus{}, err
		}
		if err := os.RemoveAll(releaseDir); err != nil {
			return PocketNTStatus{}, err
		}
		if err := os.Rename(extracted, releaseDir); err != nil {
			_ = os.RemoveAll(extracted)
			_ = os.RemoveAll(releaseDir)
			return PocketNTStatus{}, err
		}
	}
	if err := s.smokePocketNT(ctx, releaseDir, latest.Version); err != nil {
		if previous != latest.Version {
			_ = os.RemoveAll(releaseDir)
		}
		if previous != "" {
			_ = swapPocketNTCurrent(root, previous)
		}
		return PocketNTStatus{}, fmt.Errorf("%w: pocketnt smoke: %v", ErrInvalid, err)
	}
	if err := swapPocketNTCurrent(root, latest.Version); err != nil {
		if previous != "" && previous != latest.Version {
			_ = swapPocketNTCurrent(root, previous)
			_ = os.RemoveAll(releaseDir)
		}
		return PocketNTStatus{}, err
	}
	return PocketNTStatus{Installed: latest.Version, Latest: latest.Version, Arch: latest.Arch, Asset: latest.Asset}, nil
}

// EnsureLatestForCreate tries one short update before a desktop is created.
// The wait is about five seconds. A timeout, a network error, or a failed
// smoke test falls back to the local current tree and does not block create.
func (s *Service) EnsureLatestForCreate(ctx context.Context) (string, error) {
	installed := s.pocketNTInstalled()
	if ctx == nil {
		ctx = context.Background()
	}
	wait, cancel := context.WithTimeout(ctx, PocketNTCreateTimeout)
	defer cancel()
	status, err := s.PocketNTUpdate(wait)
	if err != nil {
		if installed == "" {
			installed = s.pocketNTInstalled()
		}
		return installed, nil
	}
	if status.Installed != "" {
		return status.Installed, nil
	}
	return installed, nil
}

// StartPocketNTUpdater checks for a newer official release in the background.
// It never runs on the create path. DESKTOPD_POCKETNT_UPDATE=off skips it.
func (s *Service) StartPocketNTUpdater(ctx context.Context, interval time.Duration) {
	if s == nil || pocketNTUpdatesDisabled() {
		return
	}
	if interval <= 0 {
		interval = PocketNTCheckInterval
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		s.pocketNTCheckOnce(ctx)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				s.pocketNTCheckOnce(ctx)
				timer.Reset(interval)
			}
		}
	}()
}

func (s *Service) pocketNTCheckOnce(ctx context.Context) {
	status, err := s.PocketNTCheck(ctx)
	if err != nil {
		log.Printf("[desktopd] pocketnt check skipped: %v", err)
		return
	}
	if !status.Update {
		return
	}
	updated, err := s.PocketNTUpdate(ctx)
	if err != nil {
		log.Printf("[desktopd] pocketnt update rolled back: %v", err)
		return
	}
	log.Printf("[desktopd] pocketnt current is %s", updated.Installed)
}

func pocketNTUpdatesDisabled() bool {
	value := strings.TrimSpace(os.Getenv("DESKTOPD_POCKETNT_UPDATE"))
	return strings.EqualFold(value, "off") || value == "0" || strings.EqualFold(value, "false")
}

func (s *Service) pocketNTFetcher() PocketNTFetcher {
	if s != nil && s.PocketNT != nil {
		return s.PocketNT
	}
	return githubPocketNT{}
}

func (s *Service) pocketNTRoot() string {
	if s != nil && strings.TrimSpace(s.PocketNTRoot) != "" {
		return s.PocketNTRoot
	}
	return PocketNTInstallRoot
}

func (s *Service) pocketNTInstalled() string {
	root := s.pocketNTRoot()
	if version := readPocketNTVersion(pocketNTCurrentDir(root)); version != "" {
		return version
	}
	// A tree written before releases/<ver>/ still counts as current.
	return readPocketNTVersion(root)
}

func readPocketNTVersion(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, pocketNTVersionFile))
	if err != nil {
		return ""
	}
	version := strings.TrimSpace(string(raw))
	if pocketNTVersion(version) != nil {
		return ""
	}
	return version
}

func pocketNTReleaseDir(root, version string) string {
	return filepath.Join(root, pocketNTReleasesDir, version)
}

func pocketNTCurrentDir(root string) string {
	return filepath.Join(root, pocketNTCurrentLink)
}

func pocketNTVersion(version string) error {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, `/\`) {
		return fmt.Errorf("%w: pocketnt version", ErrInvalid)
	}
	for _, r := range version {
		if r > 127 || !(r == '.' || r == '_' || r == '-' || r == '+' ||
			(r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')) {
			return fmt.Errorf("%w: pocketnt version", ErrInvalid)
		}
	}
	return nil
}

func verifyPocketNTReleaseDir(dir, version string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: pocketnt release is not a directory", ErrInvalid)
	}
	got := readPocketNTVersion(dir)
	if got != version {
		return fmt.Errorf("%w: pocketnt release version", ErrInvalid)
	}
	return nil
}

// swapPocketNTCurrent points current at releases/<ver> by creating a
// temporary symlink and renaming it over current. Rename is the commit.
func swapPocketNTCurrent(root, version string) error {
	if err := pocketNTVersion(version); err != nil {
		return err
	}
	releaseDir := pocketNTReleaseDir(root, version)
	if err := verifyPocketNTReleaseDir(releaseDir, version); err != nil {
		return err
	}
	link := pocketNTCurrentDir(root)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(link), ".current-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_ = tmp.Close()
	if err := os.Remove(tmpName); err != nil {
		return err
	}
	target := filepath.Join(pocketNTReleasesDir, version)
	if err := linkPocketNTCurrent(releaseDir, tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// Windows refuses to rename a symlink over an existing path. Move the
	// old link aside first, then commit the temporary link. A failed commit
	// puts the old link back, so current never points at a half-written tree.
	backup := ""
	if _, err := os.Lstat(link); err == nil {
		backup = tmpName + ".prev"
		if err := os.Rename(link, backup); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
	}
	if err := os.Rename(tmpName, link); err != nil {
		_ = os.Remove(tmpName)
		if backup != "" {
			_ = os.Rename(backup, link)
		}
		return err
	}
	if backup != "" {
		_ = os.Remove(backup)
	}
	got, err := readPocketNTCurrent(link)
	if err != nil {
		return err
	}
	if !samePocketNTTarget(root, got, releaseDir, target) {
		return fmt.Errorf("%w: pocketnt current", ErrInvalid)
	}
	return nil
}

func samePocketNTTarget(root, got, releaseDir, relative string) bool {
	clean := filepath.Clean(got)
	if clean == filepath.Clean(relative) || clean == filepath.Clean(releaseDir) {
		return true
	}
	if filepath.IsAbs(clean) {
		return clean == filepath.Clean(releaseDir)
	}
	return filepath.Clean(filepath.Join(root, clean)) == filepath.Clean(releaseDir)
}

// linkPocketNTCurrent prefers a relative symlink. Windows hosts that cannot
// create one fall back to a directory junction. Both are committed by rename.
func linkPocketNTCurrent(releaseDir, linkPath, relative string) error {
	err := os.Symlink(relative, linkPath)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	return exec.Command("cmd", "/c", "mklink", "/J", linkPath, releaseDir).Run()
}

func readPocketNTCurrent(link string) (string, error) {
	got, err := os.Readlink(link)
	if err == nil {
		return got, nil
	}
	if runtime.GOOS != "windows" {
		return "", err
	}
	target, junctionErr := windowsJunctionTarget(link)
	if junctionErr != nil {
		return "", err
	}
	return target, nil
}

func windowsJunctionTarget(link string) (string, error) {
	raw, err := exec.Command("cmd", "/c", "fsutil", "reparsepoint", "query", link).CombinedOutput()
	if err != nil {
		return "", err
	}
	text := string(raw)
	marker := "Print Name:"
	index := strings.Index(text, marker)
	if index < 0 {
		marker = "打印名称:"
		index = strings.Index(text, marker)
	}
	if index < 0 {
		return "", fmt.Errorf("%w: pocketnt junction", ErrInvalid)
	}
	line := text[index+len(marker):]
	if end := strings.IndexAny(line, "\r\n"); end >= 0 {
		line = line[:end]
	}
	line = strings.TrimSpace(line)
	line = strings.Trim(line, `"`)
	if line == "" {
		return "", fmt.Errorf("%w: pocketnt junction", ErrInvalid)
	}
	return line, nil
}

func (s *Service) smokePocketNT(ctx context.Context, root, version string) error {
	if s != nil && s.PocketNTSmoke != nil {
		return s.PocketNTSmoke(ctx, root, version)
	}
	return smokePocketNTRelease(ctx, root)
}

// smokePocketNTRelease fails closed. A tree with no launcher does not become
// current. cmd.exe /c ver is the Windows guest check; --help covers a tree
// whose launcher is the Linux pocketnt-desktop binary.
func smokePocketNTRelease(ctx context.Context, root string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	wait, cancel := context.WithTimeout(ctx, pocketNTSmokeTimeout)
	defer cancel()
	binary := pocketNTSmokeBinary(root)
	if binary == "" {
		return fmt.Errorf("%w: pocketnt launcher missing", ErrInvalid)
	}
	if strings.EqualFold(filepath.Base(binary), "cmd.exe") {
		return exec.CommandContext(wait, binary, "/c", "ver").Run()
	}
	return exec.CommandContext(wait, binary, "--help").Run()
}

func pocketNTSmokeBinary(root string) string {
	for _, name := range []string{
		filepath.Join("rootfs", "Windows", "System32", "cmd.exe"),
		"cmd.exe",
		"pocketnt-desktop",
		"pocketnt",
	} {
		candidate := filepath.Join(root, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func pocketNTLess(installed, latest string) bool {
	return installed != latest && installed != "" && latest != ""
}

func extractPocketNT(archive, root string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	var links []pocketNTLink
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return finalizePocketNTLinks(root, links)
		}
		if err != nil {
			return err
		}
		name := path.Clean("/" + header.Name)
		if name == "/" || strings.Contains(name, "..") {
			continue
		}
		// Official tarballs nest one directory. Drop that prefix so the
		// lower layer is the install root, not a versioned folder.
		parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		rel := filepath.Join(parts[1:]...)
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		target := filepath.Join(root, rel)
		if !strings.HasPrefix(target, root+string(os.PathSeparator)) && target != root {
			return fmt.Errorf("%w: pocketnt path", ErrInvalid)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeLink:
			// A hard link can alias a file outside the release tree.
			// Official tarballs use relative symlinks, not hard links.
			return fmt.Errorf("%w: pocketnt hard link", ErrInvalid)
		case tar.TypeSymlink:
			// The link may appear before its target. Validate and create it
			// now; existence is checked after the whole archive is extracted.
			link, err := pocketNTSymlink(root, target, header.Linkname)
			if err != nil {
				return err
			}
			links = append(links, link)
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(header.Mode) & 0o755
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, io.LimitReader(reader, 64<<20))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

type pocketNTLink struct {
	path string
	dest string
}

// pocketNTSymlink allows a relative link whose lexical target stays inside
// the extracted release. The target file may not exist yet: official
// tarballs can list pntsound -> pocketnt-desktop before the binary itself.
// finalizePocketNTLinks rejects a link that is still dangling or that
// resolves outside the tree after extraction.
func pocketNTSymlink(root, target, linkname string) (pocketNTLink, error) {
	linkname = strings.TrimSpace(linkname)
	if linkname == "" || path.IsAbs(linkname) || filepath.IsAbs(linkname) || strings.Contains(linkname, `\`) {
		return pocketNTLink{}, fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
	}
	dest := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(linkname)))
	root = filepath.Clean(root)
	if !pocketNTWithin(root, dest) {
		return pocketNTLink{}, fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
	}
	parent := filepath.Dir(target)
	if resolved, err := filepath.EvalSymlinks(parent); err == nil && !pocketNTWithin(root, resolved) {
		return pocketNTLink{}, fmt.Errorf("%w: pocketnt symlink parent escapes", ErrInvalid)
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return pocketNTLink{}, err
	}
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return pocketNTLink{}, fmt.Errorf("%w: pocketnt archive replaces a symlink", ErrInvalid)
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return pocketNTLink{}, err
	}
	if err := os.Symlink(linkname, target); err != nil {
		return pocketNTLink{}, err
	}
	return pocketNTLink{path: target, dest: dest}, nil
}

func pocketNTWithin(root, candidate string) bool {
	root = filepath.Clean(root)
	candidate = filepath.Clean(candidate)
	return candidate == root || strings.HasPrefix(candidate, root+string(os.PathSeparator))
}

func finalizePocketNTLinks(root string, links []pocketNTLink) error {
	root = filepath.Clean(root)
	for _, link := range links {
		if err := pocketNTLinkChain(root, link.path); err != nil {
			return err
		}
		resolved, err := filepath.EvalSymlinks(link.path)
		if err != nil {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
		resolved = filepath.Clean(resolved)
		if !pocketNTWithin(root, resolved) {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
		info, err := os.Lstat(resolved)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
	}
	return nil
}

// pocketNTLinkChain walks every hop. EvalSymlinks alone hides a directory
// link in the middle of A -> B -> C that leaves the release tree.
func pocketNTLinkChain(root, start string) error {
	current := start
	seen := map[string]struct{}{}
	for hop := 0; hop < 8; hop++ {
		if _, ok := seen[current]; ok {
			return fmt.Errorf("%w: pocketnt symlink cycle", ErrInvalid)
		}
		seen[current] = struct{}{}
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		raw, err := os.Readlink(current)
		if err != nil || raw == "" || path.IsAbs(raw) || filepath.IsAbs(raw) || strings.Contains(raw, `\`) {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
		next := filepath.Clean(filepath.Join(filepath.Dir(current), filepath.FromSlash(raw)))
		if !pocketNTWithin(root, next) {
			return fmt.Errorf("%w: pocketnt symlink", ErrInvalid)
		}
		current = next
	}
	return fmt.Errorf("%w: pocketnt symlink cycle", ErrInvalid)
}
