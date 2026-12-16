package plugin

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	sdkModulePath = "github.com/RapidAI/maclaw-plugin-sdk"
	sdkImportPath = "github.com/RapidAI/maclaw-plugin-sdk/plugin"

	StatusEmpty               = "empty"
	StatusUntrusted           = "untrusted"
	StatusCompiling           = "compiling"
	StatusBuildFailed         = "build_failed"
	StatusToolchainMissing    = "toolchain_missing"
	StatusUnsupportedPlatform = "unsupported_platform"
	StatusHostTooOld          = "host_too_old"
	StatusRunning             = "running"
	StatusUnhealthy           = "unhealthy"
	StatusDisabled            = "disabled"
	ActionStart               = "start"
	ActionCompile             = "compile"
)

// BuildRecord is build-record.json.
type BuildRecord struct {
	SourceSHA256 string `json:"source_sha256"`
	BinarySHA256 string `json:"binary_sha256"`
	SDKAPI       string `json:"sdk_api"`
	GoVersion    string `json:"go_version"`
	BuiltAt      string `json:"built_at"`
	DurationMS   int64  `json:"duration_ms"`
	Success      bool   `json:"success"`
	Error        string `json:"error,omitempty"`
}

// ModuleState is state.json. Pid stays in memory.
type ModuleState struct {
	Enabled             bool     `json:"enabled"`
	Status              string   `json:"status"`
	LastError           string   `json:"last_error,omitempty"`
	TrustedSourceSHA256 string   `json:"trusted_source_sha256,omitempty"`
	ApprovedPermissions []string `json:"approved_permissions,omitempty"`
	InstallChannel      string   `json:"install_channel,omitempty"`
}

// LaunchInput is the startup decision. Install and upgrade set ForceCompile.
type LaunchInput struct {
	Enabled      bool
	TrustedHash  string
	SourceHash   string
	Record       BuildRecord
	BinaryExists bool
	BinaryHash   string
	ForceCompile bool
}

// DecideLaunch chooses start, compile, untrusted, or disabled.
// An unchanged trusted hash with a matching binary does not compile.
func DecideLaunch(in LaunchInput) string {
	if !in.Enabled {
		return StatusDisabled
	}
	if in.TrustedHash == "" || in.TrustedHash != in.SourceHash {
		return StatusUntrusted
	}
	if in.ForceCompile {
		return ActionCompile
	}
	if in.Record.Success &&
		in.Record.SourceSHA256 == in.SourceHash &&
		in.BinaryExists &&
		in.BinaryHash == in.Record.BinarySHA256 &&
		in.Record.BinarySHA256 != "" {
		return ActionStart
	}
	return ActionCompile
}

// FileSHA256 hashes one file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SidecarBinaryName is bin/plugin.exe on Windows and bin/plugin elsewhere.
func SidecarBinaryName() string {
	if runtime.GOOS == "windows" {
		return "plugin.exe"
	}
	return "plugin"
}

func sidecarNewName() string {
	if runtime.GOOS == "windows" {
		return "plugin.exe.new"
	}
	return "plugin.new"
}

func sidecarPrevName() string {
	if runtime.GOOS == "windows" {
		return "plugin.exe.prev"
	}
	return "plugin.prev"
}

// GoRunner executes the toolchain. Tests substitute a fake that never dials the network.
type GoRunner interface {
	LookPath() (string, error)
	Version(ctx context.Context) (string, error)
	Build(ctx context.Context, req BuildRequest) error
}

// BuildRequest is one sandboxed go build.
type BuildRequest struct {
	GoExe string
	Dir   string
	Out   string
	Env   []string
	Args  []string
}

type execGoRunner struct{}

func (execGoRunner) LookPath() (string, error) {
	return exec.LookPath("go")
}

func (execGoRunner) Version(ctx context.Context) (string, error) {
	exe, err := exec.LookPath("go")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, exe, "version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (execGoRunner) Build(ctx context.Context, req BuildRequest) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, compileDeadline)
		defer cancel()
	}
	cmd := exec.Command(req.GoExe, req.Args...)
	cmd.Dir = req.Dir
	cmd.Env = req.Env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = &stderr
	tool.PrepareCommandForTreeKill(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	err := tool.WaitCommandWithContext(ctx, cmd)
	rememberCompileOutput(stderr.String())
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", clip(redactPluginLog(msg), 500))
	}
	return nil
}

var (
	compileMu             sync.Mutex
	compileCombinedOutput string
)

func rememberCompileOutput(s string) {
	if len(s) > pluginCompileLogCap {
		s = s[len(s)-pluginCompileLogCap:]
	}
	compileCombinedOutput = s
}

// compileDeadline bounds one go build. Tests may shrink it.
var compileDeadline = 10 * time.Minute

// CompileOptions drives one offline build.
type CompileOptions struct {
	Root      string
	Spec      *GoModuleSpec
	SDKAPI    string
	Runner    GoRunner
	Goroot    string
	HostBuild int
	MinHost   int
	Platforms []string
	// Scope and Name identify the host log line. Empty Name skips that line.
	Scope string
	Name  string
}

// Compile copies hashed sources into cache/sandbox, rejects non-stdlib imports,
// and builds with GOPROXY=off. It does not call plugin.Open and does not relink the GUI.
func Compile(ctx context.Context, opt CompileOptions) (BuildRecord, error) {
	compileMu.Lock()
	compileCombinedOutput = ""
	defer func() {
		compileCombinedOutput = ""
		compileMu.Unlock()
	}()
	rec := BuildRecord{SDKAPI: opt.SDKAPI, BuiltAt: time.Now().UTC().Format(time.RFC3339)}
	started := time.Now()
	fail := func(err error) (BuildRecord, error) {
		rec.DurationMS = time.Since(started).Milliseconds()
		rec.Success = false
		rec.Error = clip(redactPluginLog(err.Error()), 400)
		_ = writeBuildRecord(opt.Root, rec)
		notePluginBuild(opt, compileCombinedOutput, true, rec.DurationMS, buildLogStatus(err))
		return rec, err
	}
	if opt.MinHost > 0 && opt.HostBuild > 0 && opt.HostBuild < opt.MinHost {
		return fail(fmt.Errorf("host_too_old"))
	}
	if !platformAllowed(opt.Platforms) {
		return fail(fmt.Errorf("unsupported_platform"))
	}
	if err := RejectNonGoSources(opt.Root); err != nil {
		return fail(err)
	}
	runner := opt.Runner
	if runner == nil {
		runner = execGoRunner{}
	}
	goExe, err := runner.LookPath()
	if err != nil {
		return fail(fmt.Errorf("toolchain_missing: %w", err))
	}
	verOut, err := runner.Version(ctx)
	if err != nil {
		return fail(fmt.Errorf("toolchain_missing: %w", err))
	}
	rec.GoVersion = strings.TrimSpace(verOut)
	have := ExtractGoVersion(verOut)
	if have == "" {
		return fail(fmt.Errorf("build_failed: cannot parse go version"))
	}
	if opt.Spec != nil && opt.Spec.Go != "" && !ToolchainAtLeast(have, opt.Spec.Go) {
		return fail(fmt.Errorf("build_failed: toolchain %s is older than go %s", have, opt.Spec.Go))
	}
	modGo, modulePath, replaces, err := inspectGoMod(filepath.Join(opt.Root, "go.mod"))
	if err != nil {
		return fail(err)
	}
	if len(replaces) > 0 {
		return fail(fmt.Errorf("build_failed: plugin go.mod must not contain replace"))
	}
	if opt.Spec != nil && opt.Spec.Module != "" && modulePath != opt.Spec.Module {
		return fail(fmt.Errorf("build_failed: go.mod module %q != manifest %q", modulePath, opt.Spec.Module))
	}
	if modGo != "" && GoLineNewerThanToolchain(modGo, have) {
		return fail(fmt.Errorf("build_failed: go.mod go %s is newer than %s", modGo, have))
	}
	hash, err := SourceSHA256(opt.Root)
	if err != nil {
		return fail(err)
	}
	rec.SourceSHA256 = hash
	sandbox := filepath.Join(opt.Root, "cache", "sandbox")
	if err := os.RemoveAll(sandbox); err != nil {
		return fail(err)
	}
	if err := copyHashedTree(opt.Root, sandbox); err != nil {
		return fail(err)
	}
	goroot := opt.Goroot
	if goroot == "" {
		goroot = runtime.GOROOT()
	}
	if err := ScanImports(sandbox, goroot); err != nil {
		return fail(fmt.Errorf("build_failed: %w", err))
	}
	sdkDir, err := ExtractSDK(os.TempDir())
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(sdkDir)
	if err := injectSDKReplace(filepath.Join(sandbox, "go.mod"), sdkDir); err != nil {
		return fail(err)
	}
	expectedSDK, err := sdkEmbeddedFingerprint()
	if err != nil {
		return fail(fmt.Errorf("build_failed: embedded SDK unreadable: %w", err))
	}
	sdkHashBefore, err := dirFingerprint(sdkDir)
	if err != nil {
		return fail(fmt.Errorf("build_failed: SDK unreadable: %w", err))
	}
	if sdkHashBefore != expectedSDK {
		return fail(fmt.Errorf("build_failed: embedded SDK changed"))
	}
	sandboxHashBefore, err := SourceSHA256(sandbox)
	if err != nil {
		return fail(err)
	}
	binDir := filepath.Join(opt.Root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return fail(err)
	}
	finalPath := filepath.Join(binDir, SidecarBinaryName())
	newPath := filepath.Join(binDir, sidecarNewName())
	prevPath := filepath.Join(binDir, sidecarPrevName())
	_ = os.Remove(newPath)
	if _, err := os.Stat(finalPath); err == nil {
		if err := os.Rename(finalPath, prevPath); err != nil {
			if isSharingViolation(err) {
				rec.DurationMS = time.Since(started).Milliseconds()
				notePluginBuild(opt, compileCombinedOutput, true, rec.DurationMS, "build_failed")
				return rec, fmt.Errorf("build_failed: sharing violation; previous executable kept")
			}
			return fail(fmt.Errorf("build_failed: %w", err))
		}
	}
	entry := "."
	if opt.Spec != nil && opt.Spec.Entry != "" {
		entry = opt.Spec.Entry
	}
	env := compileEnv(opt.Root)
	req := BuildRequest{
		GoExe: goExe,
		Dir:   sandbox,
		Out:   newPath,
		Env:   env,
		Args: []string{
			"build", "-buildvcs=false", "-mod=readonly", "-trimpath", "-ldflags", "-s -w",
			"-o", newPath, "--", entry,
		},
	}
	buildCtx, buildCancel := context.WithTimeout(ctx, compileDeadline)
	defer buildCancel()
	if err := runner.Build(buildCtx, req); err != nil {
		restoreBinary(finalPath, prevPath, newPath)
		return fail(fmt.Errorf("build_failed: %w", err))
	}
	sdkHashAfter, sdkErr := dirFingerprint(sdkDir)
	sandboxHashAfter, sandboxErr := SourceSHA256(sandbox)
	if sdkErr != nil || sandboxErr != nil || sdkHashBefore != sdkHashAfter || sandboxHashBefore != sandboxHashAfter {
		restoreBinary(finalPath, prevPath, newPath)
		return fail(fmt.Errorf("build_failed: sandbox changed during go build"))
	}
	sum, err := FileSHA256(newPath)
	if err != nil {
		restoreBinary(finalPath, prevPath, newPath)
		return fail(err)
	}
	rec.BinarySHA256 = sum
	rec.Success = true
	rec.DurationMS = time.Since(started).Milliseconds()
	if err := writeBuildRecord(opt.Root, rec); err != nil {
		restoreBinary(finalPath, prevPath, newPath)
		return fail(err)
	}
	if err := os.Rename(newPath, finalPath); err != nil {
		restoreBinary(finalPath, prevPath, newPath)
		return fail(err)
	}
	_ = os.Remove(prevPath)
	notePluginBuild(opt, compileCombinedOutput, false, rec.DurationMS, "ok")
	return rec, nil
}

func buildLogStatus(err error) string {
	if err == nil {
		return "ok"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "toolchain_missing"):
		return "toolchain_missing"
	case strings.Contains(msg, "unsupported_platform"):
		return "unsupported_platform"
	case strings.Contains(msg, "host_too_old"):
		return "host_too_old"
	default:
		return "build_failed"
	}
}

func restoreBinary(finalPath, prevPath, newPath string) {
	_ = os.Remove(newPath)
	if _, err := os.Stat(prevPath); err == nil {
		_ = os.Rename(prevPath, finalPath)
	}
}

func compileEnv(root string) []string {
	cache := filepath.Join(root, "cache")
	env := []string{
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"CGO_ENABLED=0",
		"GO111MODULE=on",
		"GOWORK=off",
		"GOFLAGS=",
		"GOMAXPROCS=1",
		"GOCACHE=" + filepath.Join(cache, "build"),
		"GOMODCACHE=" + filepath.Join(cache, "mod"),
		"GOOS=" + runtime.GOOS,
		"GOARCH=" + runtime.GOARCH,
	}
	if runtime.GOROOT() != "" {
		env = append(env, "GOROOT="+runtime.GOROOT())
	}
	if p := os.Getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "COMSPEC"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	return env
}

// CompileEnvForTest exposes the compile environment.
func CompileEnvForTest(root string) []string { return compileEnv(root) }

func writeBuildRecord(root string, rec BuildRecord) error {
	blob, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(root, "build-record.json"), blob, 0o644)
}

// ReadBuildRecord loads build-record.json. A missing file is a zero record.
func ReadBuildRecord(root string) (BuildRecord, error) {
	blob, err := os.ReadFile(filepath.Join(root, "build-record.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return BuildRecord{}, nil
		}
		return BuildRecord{}, err
	}
	var rec BuildRecord
	if err := json.Unmarshal(blob, &rec); err != nil {
		return BuildRecord{}, err
	}
	return rec, nil
}

// CopySourceTree copies the files that enter a plugin build.
// bin, cache, data, logs, and .git stay behind.
func CopySourceTree(src, dst string) error {
	return copyHashedTree(src, dst)
}

func copyHashedTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if slash == "." {
			return os.MkdirAll(dst, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", slash)
		}
		top := slash
		if i := strings.IndexByte(slash, '/'); i >= 0 {
			top = slash[:i]
		}
		if sourceHashSkipDirs[top] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.Contains(slash, "/") && sourceHashSkipRootFiles[slash] {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("plugin source contains a symlink: %s", slash)
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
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

// ScanImports parses every non-test Go file, including those behind build tags.
// Allowed imports are the standard library and the pinned SDK.
func ScanImports(root, goroot string) error {
	var failures []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			rel, _ := filepath.Rel(root, path)
			return fmt.Errorf("plugin source contains a symlink: %s", filepath.ToSlash(rel))
		}
		if d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			top := filepath.ToSlash(rel)
			if i := strings.IndexByte(top, '/'); i >= 0 {
				top = top[:i]
			}
			if rel != "." && sourceHashSkipDirs[top] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".go") {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			failures = append(failures, d.Name()+": "+err.Error())
			return nil
		}
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if err := allowImport(p, goroot); err != nil {
				failures = append(failures, err.Error())
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", failures[0])
	}
	return nil
}

func allowImport(path, goroot string) error {
	if path == "C" {
		return fmt.Errorf("import %q is not allowed", path)
	}
	if path == sdkImportPath || strings.HasPrefix(path, sdkImportPath+"/") {
		return nil
	}
	first := path
	if i := strings.IndexByte(path, '/'); i >= 0 {
		first = path[:i]
	}
	if strings.Contains(first, ".") {
		return fmt.Errorf("import %q is not allowed", path)
	}
	if goroot == "" || !stdExists(goroot, path) {
		return fmt.Errorf("import %q is not in GOROOT", path)
	}
	return nil
}

func stdExists(goroot, importPath string) bool {
	base := filepath.Join(goroot, "src", filepath.FromSlash(importPath))
	info, err := os.Stat(base)
	if err == nil && info.IsDir() {
		return true
	}
	if _, err := os.Stat(base + ".go"); err == nil {
		return true
	}
	return false
}

func inspectGoMod(path string) (goLine, module string, replaces []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", nil, fmt.Errorf("build_failed: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inReplace := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(fields[0], "replace"):
			if strings.Contains(line, "(") {
				inReplace = true
			}
			replaces = append(replaces, line)
			continue
		}
		switch fields[0] {
		case "module":
			if len(fields) >= 2 {
				module = fields[1]
			}
		case "go":
			if len(fields) >= 2 {
				goLine = fields[1]
			}
		case "replace":
			if strings.Contains(line, "(") {
				inReplace = true
			}
			replaces = append(replaces, line)
		case ")":
			inReplace = false
		default:
			if inReplace {
				replaces = append(replaces, line)
			}
		}
	}
	return goLine, module, replaces, sc.Err()
}

// InjectSDKReplace appends the host SDK require and replace lines.
// Plugin-authored replace directives are rejected before this runs.
func InjectSDKReplace(goModPath, sdkDir string) error {
	return injectSDKReplace(goModPath, sdkDir)
}

func injectSDKReplace(goModPath, sdkDir string) error {
	blob, err := os.ReadFile(goModPath)
	if err != nil {
		return err
	}
	sdkDir = filepath.ToSlash(sdkDir)
	extra := "\nrequire " + sdkModulePath + " v0.0.0\nreplace " + sdkModulePath + " => " + sdkDir + "\n"
	if !bytes.Contains(blob, []byte(sdkModulePath)) {
		blob = append(blob, []byte(extra)...)
	} else if !bytes.Contains(blob, []byte("replace "+sdkModulePath)) && !bytes.Contains(blob, []byte(sdkModulePath+" =>")) {
		blob = append(blob, []byte("\nreplace "+sdkModulePath+" => "+sdkDir+"\n")...)
	}
	return os.WriteFile(goModPath, blob, 0o644)
}

// ExtractGoVersion returns the go1.x.y token from `go version` output.
func ExtractGoVersion(output string) string {
	for _, f := range strings.Fields(output) {
		if strings.HasPrefix(f, "go1.") || f == "go1" {
			return f
		}
	}
	return ""
}

func canonGoVer(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "go")
	s = "go" + s
	if version.IsValid(s) {
		return s
	}
	if version.IsValid(s + ".0") {
		return s + ".0"
	}
	return s
}

// ToolchainAtLeast reports whether the toolchain language version satisfies manifest go: "1.22".
func ToolchainAtLeast(toolchainWord, manifestGo string) bool {
	return version.Compare(canonGoVer(toolchainWord), canonGoVer(manifestGo)) >= 0
}

// GoLineNewerThanToolchain reports whether the go.mod go line is newer than the local toolchain.
func GoLineNewerThanToolchain(modGo, toolchainWord string) bool {
	return version.Compare(canonGoVer(modGo), canonGoVer(toolchainWord)) > 0
}

func platformAllowed(platforms []string) bool {
	if len(platforms) == 0 {
		return true
	}
	for _, p := range platforms {
		if strings.EqualFold(p, runtime.GOOS) {
			return true
		}
	}
	return false
}

func isSharingViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sharing violation") || strings.Contains(msg, "used by another process")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func dirFingerprint(root string) (string, error) {
	return SourceSHA256(root)
}

// WriteGitignore drops build products out of a project plugin tree.
func WriteGitignore(root string) error {
	body := "bin/\ncache/\ndata/\nlogs/\nbuild-record.json\nstate.json\n"
	return os.WriteFile(filepath.Join(root, ".gitignore"), []byte(body), 0o644)
}

// ReadModuleState loads state.json.
func ReadModuleState(root string) (ModuleState, error) {
	blob, err := os.ReadFile(filepath.Join(root, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return ModuleState{}, nil
		}
		return ModuleState{}, err
	}
	var st ModuleState
	if err := json.Unmarshal(blob, &st); err != nil {
		return ModuleState{}, err
	}
	return st, nil
}

// WriteModuleState stores state.json atomically.
func WriteModuleState(root string, st ModuleState) error {
	blob, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(root, "state.json"), blob, 0o644)
}

// writeFileAtomic writes a temporary sibling and renames it over path.
// A concurrent reader never observes a truncated state/record file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
