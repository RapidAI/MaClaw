package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// LocalInstallRequest is a person-chosen directory, git URL, or zip.
// Catalog downloads do not use this path.
type LocalInstallRequest struct {
	Kind        string // dir, git, zip
	Source      string
	Scope       string // user, project
	ProjectDir  string
	UserRoot    string
	ProjectRoot string
	// StopExisting runs after the manifest is validated and before the
	// installed tree is replaced. A running sidecar must be stopped first,
	// or Windows cannot rename/delete its executable.
	StopExisting func(name, scope string)
}

// PreparedInstall is the tree on disk before any go build.
// TrustRequired means the caller must stop. Compile is a later step.
type PreparedInstall struct {
	Name          string   `json:"name"`
	Scope         string   `json:"scope"`
	Root          string   `json:"root"`
	SourceSHA256  string   `json:"source_sha256"`
	TrustRequired bool     `json:"trust_required"`
	Permissions   []string `json:"permissions"`
	Status        string   `json:"status"`
	Error         string   `json:"error,omitempty"`
}

// InstalledPlugin is one go_module directory the page can list.
type InstalledPlugin struct {
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Description    string   `json:"description"`
	Scope          string   `json:"scope"`
	Root           string   `json:"root"`
	Status         string   `json:"status"`
	LastError      string   `json:"last_error,omitempty"`
	ToolCount      int      `json:"tool_count"`
	Module         string   `json:"module"`
	Entry          string   `json:"entry"`
	SDKAPI         string   `json:"sdk_api"`
	SourceSHA256   string   `json:"source_sha256"`
	CompileMS      int64    `json:"compile_ms"`
	Hooks          []string `json:"hooks"`
	AdvancedGrants []string `json:"advanced_grants"`
	Permissions    []string `json:"permissions"`
	Channel        string   `json:"channel"`
	UIEnabled      bool     `json:"ui_enabled"`
	UITitle        string   `json:"ui_title"`
	HasSettings    bool     `json:"has_settings"`
	Shadowed       bool     `json:"shadowed"`
	Enabled        bool     `json:"enabled"`
}

// cloneGitFn clones a remote. Tests replace it. The default does not follow file://.
var cloneGitFn = defaultCloneGit

func defaultCloneGit(ctx context.Context, url, dest string) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	cmd := exec.Command("git",
		"-c", "core.symlinks=false",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "protocol.file.allow=never",
		"-c", "protocol.ext.allow=never",
		"clone", "--depth", "1", "--", url, dest,
	)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	coretool.PrepareCommandForTreeKill(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git clone: %w", err)
	}
	if err := coretool.WaitCommandWithContext(ctx, cmd); err != nil {
		return fmt.Errorf("git clone: %w: %s", err, clip(out.String(), 400))
	}
	return nil
}

// PrepareLocalInstall copies a person-chosen source into the install root.
// An untrusted hash returns TrustRequired and does not invoke the toolchain.
// The caller decides enterprise policy before calling this.
func PrepareLocalInstall(ctx context.Context, req LocalInstallRequest, trust *TrustStore) (PreparedInstall, error) {
	kind := strings.TrimSpace(req.Kind)
	source := strings.TrimSpace(req.Source)
	scope := strings.TrimSpace(req.Scope)
	if kind != "dir" && kind != "git" && kind != "zip" {
		return PreparedInstall{}, fmt.Errorf("plugin install: source must be dir, git, or zip")
	}
	if source == "" {
		return PreparedInstall{}, fmt.Errorf("plugin install: empty source")
	}
	if scope != string(ScopeUser) && scope != string(ScopeProject) {
		return PreparedInstall{}, fmt.Errorf("plugin install: scope must be user or project")
	}
	if kind == "git" && !acceptGitURL(source) {
		return PreparedInstall{}, fmt.Errorf("plugin install: git url must be https://, ssh://, or git@")
	}
	stage, err := os.MkdirTemp("", "maclaw-plugin-stage-*")
	if err != nil {
		return PreparedInstall{}, err
	}
	defer os.RemoveAll(stage)
	switch kind {
	case "dir":
		info, statErr := os.Stat(source)
		if statErr != nil || !info.IsDir() {
			return PreparedInstall{}, fmt.Errorf("plugin install: directory not found")
		}
		if err := copyPluginTree(source, stage, false); err != nil {
			return PreparedInstall{}, err
		}
	case "zip":
		if err := unzipPlugin(source, stage); err != nil {
			return PreparedInstall{}, err
		}
	case "git":
		// Clone beside the stage. Copying a child of the stage back into the
		// stage would walk the destination while writing it.
		cloneDir, mkErr := os.MkdirTemp("", "maclaw-plugin-clone-*")
		if mkErr != nil {
			return PreparedInstall{}, mkErr
		}
		defer os.RemoveAll(cloneDir)
		if err := cloneGitFn(ctx, source, cloneDir); err != nil {
			return PreparedInstall{}, err
		}
		if err := copyPluginTree(cloneDir, stage, false); err != nil {
			return PreparedInstall{}, err
		}
	}
	man, err := ParseManifestFile(filepath.Join(stage, "plugin.yaml"))
	if err != nil {
		return PreparedInstall{}, err
	}
	if man.Type != PluginTypeGoModule {
		return PreparedInstall{}, fmt.Errorf("plugin install: not a go_module")
	}
	if err := safePluginDirName(man.Name); err != nil {
		return PreparedInstall{}, err
	}
	dest, err := installDest(req, man.Name)
	if err != nil {
		return PreparedInstall{}, err
	}
	if st, readErr := ReadModuleState(dest); readErr == nil && st.Status == StatusCompiling {
		return PreparedInstall{}, fmt.Errorf("plugin %s is compiling", man.Name)
	}
	if req.StopExisting != nil {
		req.StopExisting(man.Name, scope)
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return PreparedInstall{}, err
	}
	// Move the previous tree aside so a failed copy, hash, or state write
	// restores it instead of leaving a half-written install and losing data/.
	backup := ""
	if dirExists(dest) {
		backup, err = reserveSiblingPath(parent, ".plugin-backup-*")
		if err != nil {
			return PreparedInstall{}, err
		}
		if err := os.Rename(dest, backup); err != nil {
			return PreparedInstall{}, fmt.Errorf("plugin install: could not move existing tree: %w", err)
		}
	}
	rollback := func() {
		if backup != "" {
			destData := filepath.Join(dest, "data")
			backupData := filepath.Join(backup, "data")
			if dirExists(destData) && !dirExists(backupData) {
				_ = os.Rename(destData, backupData)
			}
		}
		_ = os.RemoveAll(dest)
		if backup != "" {
			_ = os.Rename(backup, dest)
		}
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		rollback()
		return PreparedInstall{}, err
	}
	if err := copyPluginTree(stage, dest, false); err != nil {
		rollback()
		return PreparedInstall{}, err
	}
	removeStagedPluginDB(dest)
	if backup != "" && dirExists(filepath.Join(backup, "data")) {
		destData := filepath.Join(dest, "data")
		if err := os.RemoveAll(destData); err != nil {
			rollback()
			return PreparedInstall{}, err
		}
		if err := os.Rename(filepath.Join(backup, "data"), destData); err != nil {
			rollback()
			return PreparedInstall{}, err
		}
		_ = clearBuildRecordSQLite(dest)
	}
	if scope == string(ScopeProject) {
		if err := WriteGitignore(dest); err != nil {
			rollback()
			return PreparedInstall{}, err
		}
	}
	hash, err := SourceSHA256(dest)
	if err != nil {
		rollback()
		return PreparedInstall{}, err
	}
	trusted := trust != nil && trust.GoModuleTrusted(scope, man.Name, hash)
	st := ModuleState{Enabled: false, Status: StatusUntrusted}
	out := PreparedInstall{
		Name:          man.Name,
		Scope:         scope,
		Root:          dest,
		SourceSHA256:  hash,
		Permissions:   append([]string(nil), man.Permissions...),
		Status:        StatusUntrusted,
		TrustRequired: true,
	}
	if trusted {
		st.Enabled = true
		st.Status = StatusCompiling
		st.TrustedSourceSHA256 = hash
		out.TrustRequired = false
		out.Status = StatusCompiling
	}
	if err := WriteModuleState(dest, st); err != nil {
		rollback()
		return PreparedInstall{}, err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return out, nil
}

// ConfirmLocalTrust records the declared advanced names for this hash.
// It does not compile. The caller starts the build after this returns nil.
// A catalog tree, or a catalog trust record, is not a local grant.
func ConfirmLocalTrust(root, scope, sourceSHA256 string, trust *TrustStore) (string, error) {
	if trust == nil {
		return "", fmt.Errorf("plugin trust: no store")
	}
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return "", err
	}
	st, _ := ReadModuleState(root)
	if st.InstallChannel == "catalog" {
		return "", fmt.Errorf("plugin trust: catalog install is not a local grant")
	}
	if rec, ok := trust.NamedRecord(scope, man.Name); ok && rec.Channel == "catalog" {
		return "", fmt.Errorf("plugin trust: catalog install is not a local grant")
	}
	hash, err := SourceSHA256(root)
	if err != nil {
		return "", err
	}
	if hash != strings.TrimSpace(sourceSHA256) {
		return "", fmt.Errorf("plugin trust: source hash changed")
	}
	trust.GrantLocal(scope, man.Name, hash, man.Permissions)
	if err := WriteModuleState(root, ModuleState{
		Enabled:             true,
		Status:              StatusCompiling,
		TrustedSourceSHA256: hash,
	}); err != nil {
		return "", err
	}
	return man.Name, nil
}

// SetEnabled writes the enabled bit. Untrusted trees stay untrusted.
// The bool report is true when the caller may compile or start.
func SetEnabled(root, scope string, enabled bool, trust *TrustStore) (string, bool, error) {
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return "", false, err
	}
	hash, err := SourceSHA256(root)
	if err != nil {
		return "", false, err
	}
	st, _ := ReadModuleState(root)
	if !enabled {
		st.Enabled = false
		st.Status = StatusDisabled
		if err := WriteModuleState(root, st); err != nil {
			return "", false, err
		}
		return man.Name, false, nil
	}
	if trust == nil || !trust.GoModuleTrusted(scope, man.Name, hash) {
		st.Enabled = false
		st.Status = StatusUntrusted
		_ = WriteModuleState(root, st)
		return man.Name, false, nil
	}
	st.Enabled = true
	st.Status = StatusCompiling
	st.TrustedSourceSHA256 = hash
	if err := WriteModuleState(root, st); err != nil {
		return "", false, err
	}
	return man.Name, true, nil
}

// RemoveInstall deletes the install root and the trust record.
// It does not delete the directory the person originally picked.
func RemoveInstall(root, scope, name string, trust *TrustStore) error {
	if trust != nil {
		trust.ForgetGoModule(scope, name)
	}
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("plugin remove: empty root")
	}
	return os.RemoveAll(root)
}

// ScanInstalled lists go_module trees under the user and project roots.
// A project plugin with the same name marks the user row shadowed.
func ScanInstalled(userRoot, projectRoot string, trust *TrustStore) []InstalledPlugin {
	project := scanOneRoot(projectRoot, string(ScopeProject), trust)
	user := scanOneRoot(userRoot, string(ScopeUser), trust)
	names := map[string]bool{}
	for _, row := range project {
		names[row.Name] = true
	}
	for i := range user {
		if names[user[i].Name] {
			user[i].Shadowed = true
		}
	}
	out := append(project, user...)
	return out
}

func scanOneRoot(root, scope string, trust *TrustStore) []InstalledPlugin {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []InstalledPlugin
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		man, err := ParseManifestFile(filepath.Join(dir, "plugin.yaml"))
		if err != nil || man.Type != PluginTypeGoModule {
			continue
		}
		hash, _ := SourceSHA256(dir)
		st, _ := ReadModuleState(dir)
		rec, _ := ReadBuildRecord(dir)
		status := st.Status
		if status == "" {
			status = StatusUntrusted
		}
		trusted := trust != nil && trust.GoModuleTrusted(scope, man.Name, hash)
		if !trusted {
			status = StatusUntrusted
		} else if !st.Enabled && status != StatusCompiling {
			status = StatusDisabled
		}
		view := InstalledPlugin{
			Name:         man.Name,
			Version:      man.Version,
			Description:  man.Description,
			Scope:        scope,
			Root:         dir,
			Status:       status,
			LastError:    st.LastError,
			SourceSHA256: hash,
			CompileMS:    rec.DurationMS,
			Permissions:  append([]string(nil), man.Permissions...),
			Enabled:      st.Enabled && trusted,
		}
		if man.GoModule != nil {
			view.Module = man.GoModule.Module
			view.Entry = man.GoModule.Entry
			view.Hooks = append([]string(nil), man.GoModule.Hooks...)
		}
		view.SDKAPI = man.SDKAPI
		view.HasSettings = len(man.SettingsSchema) > 0 || len(man.Settings) > 0
		if man.UI != nil && man.UI.Enabled {
			view.UIEnabled = true
			view.UITitle = man.UI.Title
		}
		if !trusted && st.InstallChannel == "catalog" {
			view.Channel = "catalog"
		}
		if trusted && trust != nil {
			if recTrust, ok := trust.Record(scope, man.Name, hash); ok {
				view.Channel = recTrust.Channel
				view.AdvancedGrants = append([]string(nil), recTrust.AdvancedGrants...)
			}
		}
		out = append(out, view)
	}
	return out
}

// TailLog returns the last 16 KiB of the plugin log the management page shows.
// sidecar.log holds compile output, stderr, and protocol errors. An older
// install.log is still read when the sidecar log is absent. The state error
// is the fallback when neither file exists.
func TailLog(root string) string {
	for _, name := range []string{"sidecar.log", "install.log"} {
		if text := readLogTail(filepath.Join(root, "logs", name), pluginLogTailBytes); text != "" {
			return text
		}
	}
	st, _ := ReadModuleState(root)
	return st.LastError
}

func installDest(req LocalInstallRequest, name string) (string, error) {
	switch strings.TrimSpace(req.Scope) {
	case string(ScopeUser):
		root := strings.TrimSpace(req.UserRoot)
		if root == "" {
			return "", fmt.Errorf("plugin install: empty user root")
		}
		return filepath.Join(root, name), nil
	case string(ScopeProject):
		root := strings.TrimSpace(req.ProjectRoot)
		if root == "" {
			if strings.TrimSpace(req.ProjectDir) == "" {
				return "", fmt.Errorf("plugin install: no project")
			}
			root = filepath.Join(req.ProjectDir, ".maclaw", "plugins")
		}
		return filepath.Join(root, name), nil
	default:
		return "", fmt.Errorf("plugin install: scope must be user or project")
	}
}

func acceptGitURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "file:") || strings.Contains(raw, "://") && !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "ssh://") {
		return false
	}
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "ssh://") {
		return true
	}
	return strings.HasPrefix(raw, "git@") && strings.Contains(raw, ":")
}

// ValidPluginDirName rejects a plugin name that is not a single safe path segment.
func ValidPluginDirName(name string) error { return safePluginDirName(name) }

func safePluginDirName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("plugin install: invalid name")
	}
	// A colon is an alternate-data-stream separator on Windows; reserved
	// device names and trailing dots/spaces alias another path there too.
	if strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
		return fmt.Errorf("plugin install: invalid name")
	}
	if strings.TrimRight(name, ". ") != name {
		return fmt.Errorf("plugin install: invalid name")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("plugin install: invalid name")
		}
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if isWindowsReservedDeviceName(strings.ToUpper(base)) {
		return fmt.Errorf("plugin install: invalid name")
	}
	return nil
}

func isWindowsReservedDeviceName(name string) bool {
	switch name {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(name) == 4 && (strings.HasPrefix(name, "COM") || strings.HasPrefix(name, "LPT")) && name[3] >= '1' && name[3] <= '9' {
		return true
	}
	return false
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// reserveSiblingPath returns an unused path next to the install tree so a
// directory can be renamed aside atomically on the same volume.
func reserveSiblingPath(parent, pattern string) (string, error) {
	f, err := os.CreateTemp(parent, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func clearInstallExceptData(dest string) error {
	entries, err := os.ReadDir(dest)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "data" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dest, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// copyPluginTree copies files. Top-level bin, cache, .git, and logs are skipped.
// keepData skips a source data directory so an upgrade keeps the installed one.
func copyPluginTree(src, dest string, keepData bool) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		top := rel
		if i := strings.IndexByte(rel, '/'); i >= 0 {
			top = rel[:i]
		}
		if d.IsDir() && (top == "bin" || top == "cache" || top == ".git" || top == "logs" || (keepData && top == "data")) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if top == "bin" || top == "cache" || top == ".git" || top == "logs" || (keepData && top == "data") {
			return nil
		}
		// Host records at the root are written by the installer, never copied
		// from an untrusted source tree.
		if !strings.Contains(rel, "/") && sourceHashSkipRootFiles[rel] {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		inCloseErr := in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if inCloseErr != nil {
			return inCloseErr
		}
		return closeErr
	})
}

func unzipPlugin(zipPath, dest string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("plugin install: zip: %w", err)
	}
	defer reader.Close()
	return unzipEntries(reader.File, dest, false)
}

// unzipPluginBytes unpacks a catalog zip. rejectExe refuses a packaged binary.
// Local installs keep unzipPlugin, which does not reject executables.
func unzipPluginBytes(data []byte, dest string, rejectExe bool) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("plugin install: zip: %w", err)
	}
	return unzipEntries(reader.File, dest, rejectExe)
}

// Zip extraction limits protect against zip bombs and huge archives.
// They are vars so tests can shrink them without building large fixtures.
var (
	zipMaxEntries   = 4096
	zipMaxEntrySize = int64(64 << 20)
	zipMaxTotalSize = int64(256 << 20)
)

// validateZipEntryPath rejects zip slip, absolute paths, drive letters, and
// alternate data streams. It returns the cleaned slash-separated relative path.
func validateZipEntryPath(raw string) (string, error) {
	name := filepath.ToSlash(raw)
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "../") || strings.Contains(name, ":") {
		return "", fmt.Errorf("plugin install: zip slip")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("plugin install: zip slip")
	}
	if filepath.IsAbs(clean) {
		return "", fmt.Errorf("plugin install: zip slip")
	}
	return filepath.ToSlash(clean), nil
}

func isRejectedZipExecutable(name, clean string) bool {
	lowerPath := strings.ToLower(clean)
	return strings.HasSuffix(strings.ToLower(name), ".exe") || lowerPath == "bin/plugin" || lowerPath == "bin/plugin.exe"
}

func checkZipEntries(files []*zip.File, rejectExe bool) error {
	if len(files) > zipMaxEntries {
		return fmt.Errorf("plugin install: zip has too many entries")
	}
	var declaredTotal uint64
	for _, file := range files {
		name := strings.TrimSpace(file.Name)
		clean, err := validateZipEntryPath(name)
		if err != nil {
			return err
		}
		if file.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin install: zip contains a symlink")
		}
		if file.FileInfo().IsDir() {
			continue
		}
		// Judge the canonical path: ".//bin/plugin" and "bin/./plugin" unzip
		// to the sidecar binary name and must not slip past the raw-name check.
		if rejectExe && isRejectedZipExecutable(name, clean) {
			return fmt.Errorf("plugin install: zip contains an executable")
		}
		if file.UncompressedSize64 > uint64(zipMaxEntrySize) {
			return fmt.Errorf("plugin install: zip entry is too large")
		}
		declaredTotal += file.UncompressedSize64
		if declaredTotal > uint64(zipMaxTotalSize) {
			return fmt.Errorf("plugin install: zip is too large")
		}
	}
	return nil
}

// ValidateCatalogPackageZip checks a catalog source zip before it is stored.
// It requires plugin.yaml at the archive root and refuses executables and
// symlinks. The desktop installer repeats these checks when unpacking.
func ValidateCatalogPackageZip(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("plugin package: empty zip")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("plugin package: zip: %w", err)
	}
	if err := checkZipEntries(reader.File, true); err != nil {
		return err
	}
	var manifestFile *zip.File
	hasGoMod := false
	for _, file := range reader.File {
		clean, err := validateZipEntryPath(file.Name)
		if err != nil {
			return err
		}
		if file.FileInfo().IsDir() {
			continue
		}
		if clean == "plugin.yaml" {
			manifestFile = file
		}
		if clean == "go.mod" {
			hasGoMod = true
		}
	}
	if manifestFile == nil {
		return fmt.Errorf("plugin package: missing plugin.yaml")
	}
	const maxManifestBytes = 256 << 10
	if manifestFile.UncompressedSize64 > maxManifestBytes {
		return fmt.Errorf("plugin package: plugin.yaml is too large")
	}
	rc, err := manifestFile.Open()
	if err != nil {
		return fmt.Errorf("plugin package: plugin.yaml: %w", err)
	}
	blob, readErr := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	rc.Close()
	if readErr != nil {
		return fmt.Errorf("plugin package: plugin.yaml: %w", readErr)
	}
	if len(blob) > maxManifestBytes {
		return fmt.Errorf("plugin package: plugin.yaml is too large")
	}
	man, err := ParseManifestBytes(blob)
	if err != nil {
		return fmt.Errorf("plugin package: invalid plugin.yaml: %w", err)
	}
	if man.Type != PluginTypeGoModule {
		return fmt.Errorf("plugin package: plugin.yaml is not a go_module")
	}
	if !hasGoMod {
		return fmt.Errorf("plugin package: missing go.mod")
	}
	return nil
}

func unzipEntries(files []*zip.File, dest string, rejectExe bool) error {
	dest = filepath.Clean(dest)
	if err := checkZipEntries(files, rejectExe); err != nil {
		return err
	}
	var written int64
	for _, file := range files {
		cleanRel, err := validateZipEntryPath(file.Name)
		if err != nil {
			return err
		}
		clean := filepath.FromSlash(cleanRel)
		target := filepath.Join(dest, clean)
		rel, err := filepath.Rel(dest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("plugin install: zip slip")
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			in.Close()
			return err
		}
		// Limit the read as well: a zip header can understate its size.
		n, copyErr := io.Copy(out, io.LimitReader(in, zipMaxEntrySize+1))
		in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if n > zipMaxEntrySize {
			return fmt.Errorf("plugin install: zip entry is too large")
		}
		written += n
		if written > zipMaxTotalSize {
			return fmt.Errorf("plugin install: zip is too large")
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
