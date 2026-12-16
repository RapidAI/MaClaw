package guiapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/build"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// ---------------------------------------------------------------------------
// Built-in Verify Loop for CodingSubAgent
//
// Codex-inspired improvement: after the main coding loop completes, if the
// model didn't run verification itself, automatically run the project's
// verification command. If verification fails, inject the error back into
// the SAME conversation context (no new SubAgent, no lost context) and let
// the model fix it. Maximum 2 verify-fix rounds to prevent infinite loops.
//
// Design principles:
// - Only triggers when model skipped verification (hasRunVerification=false)
// - Only triggers when files were actually modified (pure read tasks skip)
// - Reuses existing conversation (model sees its own edits + error output)
// - Max 2 rounds: verify→fix→verify→fix→give up
// - Project verify command is auto-detected from build system files
// ---------------------------------------------------------------------------

const (
	subAgentMaxVerifyFixRounds    = 2
	subAgentVerifyOutputMaxTokens = 2000
)

// detectProjectVerifyCommand scans the project root for build system files
// and returns an appropriate verification command. Returns "" if none detected.
func detectProjectVerifyCommand(projectPath string) string {
	if projectPath == "" {
		return ""
	}
	return detectProjectVerifyCommandFor(projectPath, strings.EqualFold(normalizedRemotePlatform(), "windows"))
}

func detectProjectVerifyCommandFor(projectPath string, isWindows bool) string {
	if projectPath == "" {
		return ""
	}

	// Check in priority order (most specific to least specific).
	// A Python manifest owns the decision even when the tree has no .py
	// files yet: falling through to make would verify a different build.
	checks := []struct {
		file    string
		command string
	}{
		{"go.mod", goVerifyCommand()},
		{"Cargo.toml", "cargo check"},
		{"package.json", detectNodeVerifyCommand(projectPath)},
	}
	if cmd := firstExistingVerifyCommand(projectPath, checks); cmd != "" {
		return cmd
	}
	if pythonProjectMarkerExists(projectPath) {
		return pythonVerifyCommand(projectPath)
	}
	checks = []struct {
		file    string
		command string
	}{
		{"CMakeLists.txt", detectCMakeVerifyCommand(projectPath)},
		{"Makefile", makeVerifyCommand(isWindows)},
	}
	return firstExistingVerifyCommand(projectPath, checks)
}

func firstExistingVerifyCommand(projectPath string, checks []struct {
	file    string
	command string
}) string {
	for _, c := range checks {
		if c.command == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(projectPath, c.file)); err == nil {
			return c.command
		}
	}
	return ""
}

// goVerifyCommand short-circuits. A semicolon would keep going after a failed
// build, and a later successful go vet would hide that failure. The Windows
// coding shell rewrites && for PowerShell 5.1.
//
// This is the whole-module command. A task step must not run it as-is:
// scopeGoVerifyToTask narrows it to packages that task actually changed so
// historical findings in untouched packages do not fail the step.
func goVerifyCommand() string {
	return "go build ./... && go vet ./..."
}

const taskVerifyNoRelatedGoReason = "task changed no Go packages; unrelated historical build/vet findings ignored"

// taskVerifyOutsideBuildContextReason is a pass. The task edited Go files,
// but none of them belong to a package in the build context this gate uses,
// which is the same context as `go build ./...`. An explicit `go vet` of
// that directory fails before it checks anything; `./...` never selects it.
const taskVerifyOutsideBuildContextReason = "task changed Go files outside the current build context; go build ./... does not include them"

// verifyGateStderrBytes is how much Go build/vet stderr the step gate keeps
// before judging. The ordinary bash cap is 4KB, which can cut off a related
// diagnostic and leave only an unrelated vet nit in the prefix.
const verifyGateStderrBytes = 256 * 1024

const (
	// Printed between go build and go vet. A failure after the last
	// __MACLAW_BUILT__ and before __MACLAW_VETTED__ is vet output, so an
	// analyzer that is not on the phrase list is still historical when the
	// file is not part of this task. A later build failure prints VETTED
	// first and must not be washed out.
	verifyBuildOKMarker = "__MACLAW_BUILT__"
	verifyVetOKMarker   = "__MACLAW_VETTED__"
)

// taskGoPkg is one package the current task changed, relative to the module
// that owns it. moduleDir is "." for the project module. main is true when
// that package declares package main, so go build would write an executable
// into the working directory unless -o points somewhere else. needsBuild is
// false for a pure Go library: go vet already typechecks it, and go build
// would do that work a second time.
type taskGoPkg struct {
	moduleDir  string
	pkg        string
	main       bool
	needsBuild bool
}

// scopeGoVerifyToTask decides what a Go step gate is allowed to judge.
// Historical vet/build findings in packages this task did not change are
// ignored. A non-Go verify command is left unchanged. skip means there is
// no task-related Go code to verify, which is a pass, not a failure.
func scopeGoVerifyToTask(cmd, projectPath string, taskFiles []string) (scoped string, skip bool, reason string) {
	return scopeGoVerifyToTaskAt(cmd, projectPath, taskFiles, "")
}

// scopeGoVerifyToTaskAt is scopeGoVerifyToTask with a directory for main
// package executables. exeDir empty keeps `go build` writing into the
// working directory. A trailing slash makes -o a directory so several main
// packages can share it.
//
// The package list is the subset of `go build ./...` that this task
// touched. The go command that will run the verify decides that set: one
// `go list -e -find` of the touched directories, in that command's
// environment. A remembered answer is keyed by the environment that same
// go reports for the module (`go env -json`), so a later `go env -w`
// cannot reuse the previous package set. -find answers from the directory
// itself and does not resolve imports, so a missing module or a stalled
// proxy cannot empty the answer. A directory the list did not judge
// stays in the command. This process's ImportDir reads a different build
// context, so it must not drop a directory the verify go did not itself
// omit. A directory that is not on this machine stays in the command too.
// `./...` keeps a directory only when a Go file is still in
// the build context: build tags, the ignore tag, filename GOOS/GOARCH
// suffixes, cgo files while cgo is off, and package documentation. The
// same walk never enters testdata, a name starting with "." or "_", a
// vendored package (a non-final element named vendor), or a directory
// named by the go.mod ignore directive. A directory outside that set is
// not a package. Naming it anyway makes the toolchain report a load or
// compile error the whole-module command would not have run.
func scopeGoVerifyToTaskAt(cmd, projectPath string, taskFiles []string, exeDir string) (scoped string, skip bool, reason string) {
	if !isWholeModuleGoVerify(cmd) {
		return cmd, false, ""
	}
	pkgs := goPackagesForTask(projectPath, taskFiles)
	meta := taskGoModuleMeta(projectPath, taskFiles)
	if len(pkgs) == 0 && len(meta) == 0 {
		if goTaskTouchedGoInput(projectPath, taskFiles) {
			return "", true, taskVerifyOutsideBuildContextReason
		}
		return "", true, taskVerifyNoRelatedGoReason
	}
	return formatTaskGoVerify(pkgs, meta, normalizeVerifyOutDir(exeDir)), false, ""
}

// repairGoVerifyCommand scopes the project command to the original task
// files, then typechecks packages the repair had to open. Those packages
// are built, not vetted. go vet would analyze them and compile their tests.
// A pre-existing test failure is a vet tool error, and that class of failure
// is never historical, but the command that failed did not compile those
// tests. go build typechecks the same non-test files an importer compiles.
// The build is first so a later historical vet failure cannot skip it.
func repairGoVerifyCommand(cmd, projectPath string, commandFiles, judgeFiles []string, exeDir string) (scoped string, skip bool, reason string) {
	exeDir = normalizeVerifyOutDir(exeDir)
	scoped, skip, reason = scopeGoVerifyToTaskAt(cmd, projectPath, judgeFiles, exeDir)
	if skip {
		// The original files named no Go package. Scope the files the repair
		// actually touched instead of treating that as a clean pass.
		return scopeGoVerifyToTaskAt(cmd, projectPath, commandFiles, exeDir)
	}
	if !commandUsesGoToolchain(scoped) {
		return scoped, false, ""
	}
	build := formatRepairTypecheck(goPackagesOutside(projectPath, commandFiles, judgeFiles), exeDir)
	if build == "" {
		return scoped, false, ""
	}
	return build + " && " + scoped, false, ""
}

// commandUsesGoToolchain reports a verify command that already invokes go
// build, vet, or test. Other ecosystems must not gain a go build.
func commandUsesGoToolchain(cmd string) bool {
	fields := strings.Fields(cmd)
	for i := 0; i < len(fields); i++ {
		if strings.Trim(fields[i], `"`) != "go" {
			continue
		}
		j := i + 1
		if j < len(fields) && fields[j] == "-C" {
			j += 2
		}
		if j >= len(fields) {
			continue
		}
		switch strings.Trim(fields[j], `"`) {
		case "build", "vet", "test":
			return true
		}
	}
	return false
}

// goPackagesOutside returns packages named by files that are not already
// named by already. A second file in a package the task already verifies
// does not widen the command.
func goPackagesOutside(projectPath string, files, already []string) []taskGoPkg {
	have := make(map[string]bool)
	for _, pkg := range goPackagesForTask(projectPath, already) {
		have[pkg.moduleDir+"\x00"+pkg.pkg] = true
	}
	var extra []taskGoPkg
	for _, pkg := range goPackagesForTask(projectPath, files) {
		if have[pkg.moduleDir+"\x00"+pkg.pkg] {
			continue
		}
		extra = append(extra, pkg)
	}
	return extra
}

// formatRepairTypecheck is a compile check. It does not run vet, so the
// package's analyzers and tests stay out of this step. With an output
// directory, each package is written to one file sink. A directory -o
// rejects a library ("no main packages to build"), and a plain go build of
// a main package writes the executable into the project. The file sink
// accepts both, including when the tree is not on this machine and package
// main cannot be seen.
func formatRepairTypecheck(pkgs []taskGoPkg, exeDir string) string {
	if len(pkgs) == 0 {
		return ""
	}
	grouped := map[string][]taskGoPkg{}
	var order []string
	for _, pkg := range pkgs {
		if _, ok := grouped[pkg.moduleDir]; !ok {
			order = append(order, pkg.moduleDir)
		}
		grouped[pkg.moduleDir] = appendTaskGoPkg(grouped[pkg.moduleDir], pkg)
	}
	sort.Strings(order)
	sink := ""
	if exeDir != "" {
		sink = exeDir + "repair.out"
	}
	var parts []string
	for _, mod := range order {
		ps := grouped[mod]
		sort.Slice(ps, func(i, j int) bool { return ps[i].pkg < ps[j].pkg })
		if sink == "" {
			args := make([]string, 0, len(ps))
			for _, pkg := range ps {
				args = append(args, pkg.pkg)
			}
			parts = append(parts, goModuleCommand(mod, "build", args))
			continue
		}
		// -o names one file, so each package is its own build.
		for _, pkg := range ps {
			parts = append(parts, goModuleCommand(mod, "build", []string{"-o", sink, pkg.pkg}))
		}
	}
	return strings.Join(parts, " && ")
}

// localVerifyBuildOutDir is where a local step gate puts main-package
// executables. go build of package main otherwise drops them in the repo.
func localVerifyBuildOutDir() string {
	return normalizeVerifyOutDir(filepath.Join(os.TempDir(), "maclaw-verify"))
}

// remoteVerifyBuildOutDir is the same idea for a remote bash gate. The
// command is built on this machine and executed on the remote host.
const remoteVerifyBuildOutDir = "/tmp/maclaw-verify/"

func normalizeVerifyOutDir(exeDir string) string {
	exeDir = strings.TrimSpace(exeDir)
	if exeDir == "" {
		return ""
	}
	exeDir = filepath.ToSlash(exeDir)
	if !strings.HasSuffix(exeDir, "/") {
		exeDir += "/"
	}
	return exeDir
}

func isWholeModuleGoVerify(cmd string) bool {
	return strings.Join(strings.Fields(cmd), " ") == goVerifyCommand()
}

func formatTaskGoVerify(pkgs []taskGoPkg, metaModules []string, exeDir string) string {
	meta := make(map[string]bool, len(metaModules))
	grouped := map[string][]taskGoPkg{}
	var order []string
	addMod := func(mod string) {
		if _, ok := grouped[mod]; ok {
			return
		}
		grouped[mod] = nil
		order = append(order, mod)
	}
	for _, mod := range metaModules {
		meta[mod] = true
		addMod(mod)
	}
	for _, p := range pkgs {
		addMod(p.moduleDir)
		grouped[p.moduleDir] = appendTaskGoPkg(grouped[p.moduleDir], p)
	}
	sort.Strings(order)
	var parts []string
	for _, mod := range order {
		ps := grouped[mod]
		sort.Slice(ps, func(i, j int) bool { return ps[i].pkg < ps[j].pkg })
		if len(ps) > 0 {
			// Packages this task edited are the ones that must compile against
			// a go.mod edit. Building the rest of the module stops at the first
			// historical failure and never reaches those packages.
			// Pure libraries are typechecked by go vet. go build is reserved
			// for main packages (link, and do not drop the exe in the repo)
			// and for cgo or assembly, which vet does not link.
			var builds, mains, vetPkgs []string
			for _, p := range ps {
				vetPkgs = append(vetPkgs, p.pkg)
				if p.main && exeDir != "" {
					mains = append(mains, p.pkg)
					continue
				}
				if p.needsBuild || p.main {
					builds = append(builds, p.pkg)
				}
			}
			if len(builds) > 0 {
				parts = append(parts, goModuleCommand(mod, "build", builds))
			}
			if len(mains) > 0 {
				parts = append(parts, goModuleCommand(mod, "build", append([]string{"-o", exeDir}, mains...)))
			}
			sort.Strings(vetPkgs)
			parts = append(parts,
				"echo "+verifyBuildOKMarker,
				goModuleCommand(mod, "vet", vetPkgs),
				"echo "+verifyVetOKMarker,
			)
			continue
		}
		if meta[mod] {
			parts = append(parts, goModuleCommand(mod, "build", []string{"./..."}))
		}
	}
	return strings.Join(parts, " && ")
}

func appendTaskGoPkg(list []taskGoPkg, p taskGoPkg) []taskGoPkg {
	for i := range list {
		if list[i].pkg == p.pkg && list[i].moduleDir == p.moduleDir {
			if p.main {
				list[i].main = true
			}
			if p.needsBuild {
				list[i].needsBuild = true
			}
			return list
		}
	}
	return append(list, p)
}

func goModuleCommand(moduleDir, verb string, args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quoteGoArg(arg)
	}
	tail := "go " + verb + " " + strings.Join(quoted, " ")
	if moduleDir == "" || moduleDir == "." {
		return tail
	}
	return "go -C " + quoteGoArg(moduleDir) + " " + verb + " " + strings.Join(quoted, " ")
}

// quoteGoArg quotes a package or module path for both PowerShell and bash.
// Clean relative paths stay bare so the command matches go's own spelling.
func quoteGoArg(token string) string {
	if token == "" || strings.ContainsAny(token, " \t\"&;|$<>^`()\r\n") {
		return `"` + strings.ReplaceAll(token, `"`, "") + `"`
	}
	return token
}

func goPackagesForTask(projectPath string, files []string) []taskGoPkg {
	seen := map[string]bool{}
	cache := map[string]string{}
	// One judgment per directory. The go command's list is remembered,
	// including a directory it omits, so a second file does not ask again.
	// A directory the list did not judge stays in the command. Ignore
	// patterns are read once per module.
	ctxByDir := map[string]goPkgContext{}
	ignoreByMod := map[string][]string{}
	listed := goListTouchedContexts(projectPath, files, cache, ignoreByMod)
	var out []taskGoPkg
	for _, file := range files {
		rel := taskRelativePath(projectPath, file)
		if !isTaskGoInput(projectPath, rel) || goWildcardOmits(rel) {
			continue
		}
		mod, pkg, ok := taskGoPackage(projectPath, rel, cache)
		if !ok || goModuleIgnores(projectPath, mod, pkg, ignoreByMod) {
			continue
		}
		key := mod + "\x00" + pkg
		abs := goPackageDir(projectPath, rel)
		ctx, ok := ctxByDir[abs]
		if !ok {
			if hit, listedOK := listed[abs]; listedOK {
				ctx = hit
			}
			ctxByDir[abs] = ctx
		}
		if ctx.judged && !ctx.included {
			continue
		}
		// ImportDir cannot see a cgo or assembly file that is not written yet.
		// Force the link only when this build context would still compile
		// that name. MatchFile rejects a GOOS/GOARCH suffix, and a leading
		// dot or underscore, before it opens the file.
		pendingLink := pendingLinkFile(abs, rel)
		if seen[key] {
			if pendingLink {
				for i := range out {
					if out[i].moduleDir == mod && out[i].pkg == pkg {
						out[i].needsBuild = true
					}
				}
			}
			continue
		}
		seen[key] = true
		var isMain, needsBuild bool
		if ctx.judged {
			isMain = ctx.main
			needsBuild = ctx.needsBuild
		} else {
			isMain = packageDeclaresMain(projectPath, rel)
			needsBuild = isMain || packageNeedsGoBuild(projectPath, rel)
		}
		if pendingLink {
			needsBuild = true
		}
		out = append(out, taskGoPkg{
			moduleDir:  mod,
			pkg:        pkg,
			main:       isMain,
			needsBuild: needsBuild,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].moduleDir != out[j].moduleDir {
			return out[i].moduleDir < out[j].moduleDir
		}
		return out[i].pkg < out[j].pkg
	})
	return out
}

// taskGoModuleMeta returns module directories whose go.mod or go.sum this
// task wrote. The directory of the manifest is the module; "." is the root.
func taskGoModuleMeta(projectPath string, files []string) []string {
	seen := map[string]bool{}
	var mods []string
	for _, file := range files {
		rel := taskRelativePath(projectPath, file)
		base := path.Base(rel)
		if rel == "" || (base != "go.mod" && base != "go.sum") {
			continue
		}
		mod := path.Dir(rel)
		if mod == "" || mod == "." {
			mod = "."
		}
		if seen[mod] {
			continue
		}
		seen[mod] = true
		mods = append(mods, mod)
	}
	sort.Strings(mods)
	return mods
}

func taskGoPackage(projectPath, rel string, cache map[string]string) (moduleDir, pkg string, ok bool) {
	if !isGoPackageInput(rel) {
		return "", "", false
	}
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	moduleDir = nearestGoModule(projectPath, dir, cache)
	if moduleDir != "." && moduleDir != "" {
		switch {
		case dir == moduleDir:
			pkg = "."
		case strings.HasPrefix(dir, moduleDir+"/"):
			pkg = "./" + strings.TrimPrefix(dir, moduleDir+"/")
		default:
			pkg = "./" + dir
		}
	} else {
		moduleDir = "."
		if dir == "" {
			pkg = "."
		} else {
			pkg = "./" + dir
		}
	}
	return moduleDir, pkg, true
}

func isGoPackageInput(rel string) bool {
	return rel != "" && goListInputFile(path.Base(rel))
}

// packageNeedsGoBuild reports whether go vet is not enough. A missing
// project tree stays on go build. A pure Go library does not: vet
// typechecks it, including tests, and a second go build only repeats that.
// A cgo or assembly file the current build context excludes is not linked
// into this package, so it does not force the extra build.
func packageNeedsGoBuild(projectPath, rel string) bool {
	if projectPath == "" || rel == "" {
		return true
	}
	if _, err := os.Stat(projectPath); err != nil {
		return true
	}
	dir := path.Dir(rel)
	abs := projectPath
	if dir != "." && dir != "" {
		abs = filepath.Join(projectPath, filepath.FromSlash(dir))
	}
	if extForcesBuild(rel) && goBuildFileCounts(abs, path.Base(rel)) {
		return true
	}
	for _, pattern := range []string{"*.s", "*.S", "*.sx", "*.c", "*.cc", "*.cpp", "*.cxx", "*.m", "*.f", "*.F", "*.for", "*.f90", "*.syso", "*.swig", "*.swigcxx", "*.h"} {
		matches, err := filepath.Glob(filepath.Join(abs, pattern))
		if err != nil {
			return true
		}
		for _, match := range matches {
			if goBuildFileCounts(abs, filepath.Base(match)) {
				return true
			}
		}
	}
	matches, err := filepath.Glob(filepath.Join(abs, "*.go"))
	if err != nil {
		return true
	}
	for _, match := range matches {
		if !goBuildFileCounts(abs, filepath.Base(match)) {
			continue
		}
		if fileImportsC(match) {
			return true
		}
	}
	return false
}

// pendingLinkFile reports a not-yet-written file that this package would
// link, and that this build context would still compile. A header is not
// linked: ImportDir records it and a pure Go package stays vet-only, so a
// missing header must not add go build. A name MatchFile already rejects
// is not part of the package either.
func pendingLinkFile(dir, rel string) bool {
	if !extPendingLink(rel) || goPackageFileExists(dir, rel) {
		return false
	}
	kept, known := goBuildMatch(dir, path.Base(rel))
	return !known || kept
}

// extPendingLink is a source the go tool compiles when the name is part of
// the package. Headers are not in that set.
func extPendingLink(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".s", ".sx", ".c", ".cc", ".cpp", ".cxx", ".m", ".f", ".for", ".f90", ".syso", ".swig", ".swigcxx":
		return true
	default:
		return false
	}
}

// goWildcardOmits reports a path `go build ./...` never loads. The walk
// skips testdata, a directory whose name starts with "." or "_", and a
// vendored package. vendor as the package directory itself can still be
// a package; vendor/foo cannot.
func goWildcardOmits(rel string) bool {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return false
	}
	parts := strings.Split(dir, "/")
	last := len(parts) - 1
	for i, elem := range parts {
		if elem == "" || elem == "." || elem == ".." {
			continue
		}
		if elem == "testdata" || strings.HasPrefix(elem, ".") || strings.HasPrefix(elem, "_") {
			return true
		}
		if elem == "vendor" && i != last {
			return true
		}
	}
	return false
}

// goModuleIgnores reports a package the module go.mod ignore directive
// removes from `go build ./...`. The patterns are the ones the go command
// walks with: "./x" is that directory at the module root, and "x" is any
// directory of that name. A go.mod we cannot read is not an ignore list, so
// a missing tree still names its packages.
func goModuleIgnores(projectPath, moduleDir, pkg string, cache map[string][]string) bool {
	rel := pkg
	if rel == "." {
		rel = ""
	}
	rel = strings.TrimPrefix(rel, "./")
	if rel == "" || projectPath == "" {
		return false
	}
	abs := projectPath
	if moduleDir != "" && moduleDir != "." {
		abs = filepath.Join(projectPath, filepath.FromSlash(moduleDir))
	}
	patterns, ok := cache[abs]
	if !ok {
		patterns = readGoModIgnore(filepath.Join(abs, "go.mod"))
		cache[abs] = patterns
	}
	return goModIgnoreMatches(patterns, rel)
}

func readGoModIgnore(modFile string) []string {
	data, err := os.ReadFile(modFile)
	if err != nil {
		return nil
	}
	patterns, ok := parseGoModIgnore(string(data))
	if !ok {
		return nil
	}
	return patterns
}

// parseGoModIgnore extracts ignore patterns. ok is false when the file is
// not a go.mod we can trust: an unclosed block, a broken quote, or an
// ignore line with the wrong number of arguments. That answer ignores
// nothing, which keeps a package the walk might still build.
func parseGoModIgnore(src string) ([]string, bool) {
	stripped, ok := stripGoModBlockComments(src)
	if !ok {
		return nil, false
	}
	var patterns []string
	block := ""
	for _, line := range strings.Split(stripped, "\n") {
		toks, ok := scanGoModLine(line)
		if !ok {
			return nil, false
		}
		if len(toks) == 0 {
			continue
		}
		if block != "" {
			if toks[0] == ")" {
				if len(toks) != 1 {
					return nil, false
				}
				block = ""
				continue
			}
			if block == "ignore" {
				if len(toks) != 1 || toks[0] == "" {
					return nil, false
				}
				patterns = append(patterns, toks[0])
			}
			continue
		}
		if len(toks) == 2 && toks[1] == "(" {
			block = toks[0]
			continue
		}
		if toks[0] != "ignore" {
			continue
		}
		if len(toks) != 2 || toks[1] == "" {
			return nil, false
		}
		patterns = append(patterns, toks[1])
	}
	if block != "" {
		return nil, false
	}
	return patterns, true
}

func stripGoModBlockComments(src string) (string, bool) {
	var b strings.Builder
	for {
		start := strings.Index(src, "/*")
		if start < 0 {
			b.WriteString(src)
			return b.String(), true
		}
		b.WriteString(src[:start])
		rest := src[start+2:]
		end := strings.Index(rest, "*/")
		if end < 0 {
			return "", false
		}
		src = rest[end+2:]
	}
}

func scanGoModLine(line string) ([]string, bool) {
	var toks []string
	i := 0
	for i < len(line) {
		switch line[i] {
		case ' ', '\t', '\r':
			i++
			continue
		case '(', ')':
			toks = append(toks, line[i:i+1])
			i++
			continue
		}
		if strings.HasPrefix(line[i:], "//") {
			break
		}
		if line[i] == '"' || line[i] == '`' {
			q := line[i]
			j := i + 1
			if q == '"' {
				for j < len(line) {
					if line[j] == '\\' {
						j += 2
						continue
					}
					if line[j] == '"' {
						break
					}
					j++
				}
			} else {
				for j < len(line) && line[j] != '`' {
					j++
				}
			}
			if j >= len(line) {
				return nil, false
			}
			tok, err := strconv.Unquote(line[i : j+1])
			if err != nil {
				return nil, false
			}
			toks = append(toks, tok)
			i = j + 1
			continue
		}
		j := i
		for j < len(line) && line[j] != ' ' && line[j] != '\t' && line[j] != '\r' && line[j] != '(' && line[j] != ')' {
			j++
		}
		toks = append(toks, line[i:j])
		i = j
	}
	return toks, true
}

// goModIgnoreMatches is the go command's ignore walk. Patterns are anchored
// with slashes, so "fo" does not hide "foo".
func goModIgnoreMatches(patterns []string, rel string) bool {
	if rel == "" || len(patterns) == 0 {
		return false
	}
	dir := normalizeGoIgnorePath(rel)
	var rooted, any []string
	for _, pattern := range patterns {
		cleaned, isRooted := strings.CutPrefix(pattern, "./")
		cleaned = normalizeGoIgnorePath(cleaned)
		if isRooted {
			rooted = append(rooted, cleaned)
		} else {
			any = append(any, cleaned)
		}
	}
	for _, pattern := range rooted {
		if strings.HasPrefix(dir, pattern) {
			return true
		}
	}
	for _, pattern := range any {
		if strings.Contains(dir, pattern) {
			return true
		}
	}
	return false
}

func normalizeGoIgnorePath(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func extForcesBuild(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".s", ".sx", ".c", ".h", ".cc", ".cpp", ".cxx", ".m", ".f", ".for", ".f90", ".syso", ".swig", ".swigcxx":
		return true
	default:
		return false
	}
}

func fileImportsC(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	n, _ := f.Read(buf)
	return strings.Contains(string(buf[:n]), `"C"`)
}

// packageDeclaresMain reports whether rel belongs to a main package in the
// current build context. A missing tree (the remote project is not on this
// machine) returns false so the command stays a plain go build instead of
// failing with "no main packages to build".
//
// External tests are package foo_test. They do not make go build emit a
// binary. A file the toolchain would not compile is not part of the
// package either: //go:build ignore, any other build tag, or a filename
// GOOS/GOARCH suffix. Those files must not flip a library into `go build -o`.
func packageDeclaresMain(projectPath, rel string) bool {
	if projectPath == "" || rel == "" {
		return false
	}
	if _, err := os.Stat(projectPath); err != nil {
		return false
	}
	dir := path.Dir(rel)
	abs := projectPath
	if dir != "." && dir != "" {
		abs = filepath.Join(projectPath, filepath.FromSlash(dir))
	}
	matches, err := filepath.Glob(filepath.Join(abs, "*.go"))
	if err != nil {
		return false
	}
	for _, match := range matches {
		base := filepath.Base(match)
		if strings.HasSuffix(strings.ToLower(base), "_test.go") {
			continue
		}
		kept, known := goBuildMatch(abs, base)
		if !known || !kept {
			continue
		}
		if fileDeclaresMain(match) {
			return true
		}
	}
	return false
}

// goPkgContext is one directory as the verify go command sees it.
// judged is false when that go did not answer or the directory is not on
// this machine; the caller then keeps the directory in the command.
// included is false when the list judged the directory out of `./...`.
type goPkgContext struct {
	judged     bool
	included   bool
	main       bool
	needsBuild bool
}

// goListPackageBudget bounds one `go list` or `go env` of the packages a
// step touched. The command is the same go binary and environment as the
// later verify. A hung proxy or a toolchain download must not stall the
// gate; a directory this run did not judge stays in the command.
const goListPackageBudget = 20 * time.Second

// goListChunkSize keeps a batch under the Windows command-line limit.
const goListChunkSize = 32

// goListJSONFields is the package facts the gate reads. Naming them keeps
// `go list` from walking imports and from embedding file contents. An older
// go that rejects the field list is retried with a full -json document.
const goListJSONFields = "Dir,Name,Match,GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles,TestGoFiles,XTestGoFiles,Error"

// goListJudgeCap bounds remembered list judgments. A full map is dropped
// and the next successful list fills it again. Timeouts and a list that
// did not answer are never stored.
const goListJudgeCap = 256

type goListTouched struct {
	mod string
	pkg string
	abs string
	sig string
}

// goListErrorJSON is the Error object of `go list -e -json`.
type goListErrorJSON struct {
	Err string
}

// goListPackageJSON is the package object of `go list -e -find -json`.
// Fields the gate does not read are left out; encoding/json ignores the rest.
type goListPackageJSON struct {
	Dir          string
	Name         string
	Match        []string
	GoFiles      []string
	CgoFiles     []string
	CFiles       []string
	CXXFiles     []string
	MFiles       []string
	FFiles       []string
	SFiles       []string
	SwigFiles    []string
	SwigCXXFiles []string
	SysoFiles    []string
	TestGoFiles  []string
	XTestGoFiles []string
	Error        *goListErrorJSON
}

var (
	goListJudgeMu sync.Mutex
	goListJudge   = map[string]goPkgContext{}
	goListSpawns  int
)

func goListJudgeLoad(key string) (goPkgContext, bool) {
	goListJudgeMu.Lock()
	defer goListJudgeMu.Unlock()
	ctx, ok := goListJudge[key]
	return ctx, ok
}

func goListJudgeStoreAll(items map[string]goPkgContext) {
	if len(items) == 0 {
		return
	}
	goListJudgeMu.Lock()
	defer goListJudgeMu.Unlock()
	extra := 0
	for key := range items {
		if _, ok := goListJudge[key]; !ok {
			extra++
		}
	}
	if len(goListJudge)+extra > goListJudgeCap {
		goListJudge = make(map[string]goPkgContext, len(items))
	}
	for key, ctx := range items {
		goListJudge[key] = ctx
	}
}

func goListJudgeKey(abs, sig string) string {
	return goDirKey(abs) + "\x00" + sig
}

func goListNoteSpawn() {
	goListJudgeMu.Lock()
	goListSpawns++
	goListJudgeMu.Unlock()
}

func goListSpawnCount() int {
	goListJudgeMu.Lock()
	defer goListJudgeMu.Unlock()
	return goListSpawns
}

// goListTouchedContexts asks the verify toolchain which existing
// directories are packages. An explicit `go list ./pkg` still loads
// testdata, vendor, and ignored directories, so those are filtered before
// the question. A missing directory is not asked: `./...` would omit it,
// and the gate must keep naming a tree that is not on this machine.
// The returned map holds only directories the list judged. Anything else
// stays absent so the caller keeps that directory in the command. A judgment is
// remembered only after a list that returned it. The key is that go's own
// environment for the module plus the package directory's inputs. An
// environment go could not report is not a key: the list still runs, and
// its answer is not remembered.
func goListTouchedContexts(projectPath string, files []string, modCache map[string]string, ignoreByMod map[string][]string) map[string]goPkgContext {
	var reqs []goListTouched
	seen := map[string]bool{}
	for _, file := range files {
		rel := taskRelativePath(projectPath, file)
		if !isTaskGoInput(projectPath, rel) || goWildcardOmits(rel) {
			continue
		}
		mod, pkg, ok := taskGoPackage(projectPath, rel, modCache)
		if !ok || goModuleIgnores(projectPath, mod, pkg, ignoreByMod) {
			continue
		}
		abs := goPackageDir(projectPath, rel)
		dirKey := goDirKey(abs)
		if abs == "" || seen[dirKey] {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[dirKey] = true
		reqs = append(reqs, goListTouched{mod: mod, pkg: pkg, abs: abs})
	}
	if len(reqs) == 0 {
		return nil
	}
	env := codingCommandEnv()
	goBin := lookupGoBinary(env)
	if goBin == "" {
		return nil
	}
	byMod := map[string][]goListTouched{}
	var mods []string
	for _, req := range reqs {
		if _, exists := byMod[req.mod]; !exists {
			mods = append(mods, req.mod)
		}
		byMod[req.mod] = append(byMod[req.mod], req)
	}
	out := map[string]goPkgContext{}
	remember := map[string]goPkgContext{}
	for _, mod := range mods {
		modAbs := goListModuleAbs(projectPath, mod)
		envSig := goListEffectiveEnv(modAbs, goBin, env)
		var pending []goListTouched
		for _, req := range byMod[mod] {
			if envSig != "" {
				if sig, ok := goListDirSignature(modAbs, req.abs, envSig); ok {
					req.sig = sig
					if hit, found := goListJudgeLoad(goListJudgeKey(req.abs, sig)); found {
						out[req.abs] = hit
						continue
					}
				}
			}
			pending = append(pending, req)
		}
		if len(pending) == 0 {
			continue
		}
		listed := goListModuleContexts(projectPath, mod, pending, goBin, env)
		for _, req := range pending {
			ctx, found := listed[req.abs]
			if !found {
				continue
			}
			out[req.abs] = ctx
			// The signature was taken before the list. Remember the judgment
			// only when the bytes are still the ones that were listed. A
			// rewrite during the list belongs to a different key, and storing
			// it under the old key would reuse the wrong package set.
			if req.sig == "" || envSig == "" {
				continue
			}
			sig, ok := goListDirSignature(modAbs, req.abs, envSig)
			if ok && sig == req.sig {
				remember[goListJudgeKey(req.abs, req.sig)] = ctx
			}
		}
	}
	goListJudgeStoreAll(remember)
	if len(out) == 0 {
		return nil
	}
	return out
}

func goListModuleAbs(projectPath, moduleDir string) string {
	if moduleDir == "" || moduleDir == "." {
		return projectPath
	}
	return filepath.Join(projectPath, filepath.FromSlash(moduleDir))
}

func goListModuleContexts(projectPath, moduleDir string, reqs []goListTouched, goBin string, env []string) map[string]goPkgContext {
	modAbs := goListModuleAbs(projectPath, moduleDir)
	out := map[string]goPkgContext{}
	for start := 0; start < len(reqs); start += goListChunkSize {
		end := start + goListChunkSize
		if end > len(reqs) {
			end = len(reqs)
		}
		for abs, ctx := range goListChunk(modAbs, reqs[start:end], goBin, env) {
			out[abs] = ctx
		}
	}
	return out
}

func goListArgs(reqs []goListTouched, fields bool) []string {
	args := make([]string, 0, 4+len(reqs))
	args = append(args, "list", "-e", "-find")
	if fields {
		args = append(args, "-json="+goListJSONFields)
	} else {
		args = append(args, "-json")
	}
	for _, req := range reqs {
		args = append(args, req.pkg)
	}
	return args
}

func goListChunk(modAbs string, reqs []goListTouched, goBin string, env []string) map[string]goPkgContext {
	ctx, cancel := context.WithTimeout(context.Background(), goListPackageBudget)
	defer cancel()
	stdout, stderr, err := goListInvoke(ctx, modAbs, goBin, env, goListArgs(reqs, true), true)
	pkgs := goListDecode(stdout)
	if len(pkgs) == 0 && ctx.Err() == nil && goListFlagRejected(stderr) {
		stdout, stderr, err = goListInvoke(ctx, modAbs, goBin, env, goListArgs(reqs, false), true)
		pkgs = goListDecode(stdout)
	}
	if len(pkgs) == 0 {
		if err != nil || strings.TrimSpace(stderr) != "" {
			msg := strings.TrimSpace(stderr)
			if len(msg) > 200 {
				msg = msg[:200]
			}
			log.Printf("[verify] package list did not answer; directories stay in the command: %v: %s", err, msg)
		}
		return nil
	}
	return goListMatchReqs(modAbs, reqs, pkgs)
}

func goListInvoke(ctx context.Context, modAbs, goBin string, env, args []string, countList bool) ([]byte, string, error) {
	cmd := exec.Command(goBin, args...)
	cmd.Dir = modAbs
	cmd.Env = env
	hideCommandWindow(cmd)
	var stdout bytes.Buffer
	stderr := limitedBuffer{max: 4096}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	coretool.PrepareCommandForTreeKill(cmd)
	if err := cmd.Start(); err != nil {
		return nil, stderr.String(), err
	}
	// `go env` is how the cache key is read. Only `go list` is a package
	// question, and the reuse tests count those.
	if countList {
		goListNoteSpawn()
	}
	err := coretool.WaitCommandWithContext(ctx, cmd)
	return stdout.Bytes(), stderr.String(), err
}

func goListDecode(stdout []byte) []goListPackageJSON {
	dec := json.NewDecoder(bytes.NewReader(stdout))
	var pkgs []goListPackageJSON
	for {
		var pkg goListPackageJSON
		if err := dec.Decode(&pkg); err != nil {
			break
		}
		pkgs = append(pkgs, pkg)
	}
	return pkgs
}

// goListFlagRejected reports a go that does not understand the field list.
// A package load error is JSON on stdout and is not this.
func goListFlagRejected(stderr string) bool {
	text := strings.ToLower(stderr)
	return strings.Contains(text, "flag provided but not defined") ||
		strings.Contains(text, "unknown flag") ||
		strings.Contains(text, "invalid boolean")
}

// goListMatchReqs pairs each asked directory with the object `go list`
// returned for it. Match is the argument we passed. Dir is the fallback,
// joined with the module when the go command printed it relative.
func goListMatchReqs(modAbs string, reqs []goListTouched, pkgs []goListPackageJSON) map[string]goPkgContext {
	type judged struct {
		ctx goPkgContext
		ok  bool
	}
	ready := make([]judged, len(pkgs))
	for i, pkg := range pkgs {
		ctx, ok := goListPackageContext(pkg)
		ready[i] = judged{ctx: ctx, ok: ok}
	}
	used := make([]bool, len(pkgs))
	result := map[string]goPkgContext{}
	take := func(i int, abs string) {
		used[i] = true
		result[abs] = ready[i].ctx
	}
	for _, req := range reqs {
		for i, pkg := range pkgs {
			if used[i] || !ready[i].ok {
				continue
			}
			if goListPatternMatches(pkg.Match, req.pkg) {
				take(i, req.abs)
				break
			}
		}
	}
	for _, req := range reqs {
		if _, ok := result[req.abs]; ok {
			continue
		}
		for i, pkg := range pkgs {
			if used[i] || !ready[i].ok {
				continue
			}
			if goListDirMatches(modAbs, pkg.Dir, req.abs) {
				take(i, req.abs)
				break
			}
		}
	}
	return result
}

func goListPatternMatches(match []string, pkg string) bool {
	if pkg == "" || len(match) == 0 {
		return false
	}
	want := path.Clean(filepath.ToSlash(pkg))
	for _, item := range match {
		if path.Clean(filepath.ToSlash(item)) == want {
			return true
		}
	}
	return false
}

func goListDirMatches(modAbs, dir, abs string) bool {
	if dir == "" || abs == "" {
		return false
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(modAbs, dir)
	}
	return goDirsMatch(dir, abs)
}

// goListPackageContext maps one list object onto the gate's judgment.
// Source files win over the error text: a dependency sentence that quotes
// "build constraints exclude all Go files" must not drop a package that
// still has files. With no sources, that sentence and "no Go files" are
// the `./...` omissions. "no non-test Go files" is a test-only package:
// vet still runs, go build does not. A directory the list could not find
// stays unjudged.
func goListPackageContext(pkg goListPackageJSON) (goPkgContext, bool) {
	sources := len(pkg.GoFiles) + len(pkg.CgoFiles) + len(pkg.TestGoFiles) + len(pkg.XTestGoFiles)
	if sources == 0 {
		if pkg.Error != nil && goListLoadOmits(pkg.Error.Err) {
			return goPkgContext{judged: true, included: false}, true
		}
		return goPkgContext{}, false
	}
	nonTest := len(pkg.GoFiles)+len(pkg.CgoFiles) > 0
	needs := nonTest && (len(pkg.CgoFiles) > 0 ||
		len(pkg.SFiles) > 0 ||
		len(pkg.CFiles) > 0 ||
		len(pkg.CXXFiles) > 0 ||
		len(pkg.MFiles) > 0 ||
		len(pkg.FFiles) > 0 ||
		len(pkg.SwigFiles) > 0 ||
		len(pkg.SwigCXXFiles) > 0 ||
		len(pkg.SysoFiles) > 0)
	return goPkgContext{
		judged:     true,
		included:   true,
		main:       nonTest && pkg.Name == "main",
		needsBuild: needs,
	}, true
}

// goListLoadOmits reports the load errors for which `go build ./...` never
// selects the directory. Test-only packages use a different sentence and
// stay selected for vet.
func goListLoadOmits(msg string) bool {
	if strings.Contains(msg, "build constraints exclude all Go files") {
		return true
	}
	if strings.Contains(msg, "no non-test Go files") {
		return false
	}
	return strings.Contains(msg, "no Go files")
}

// goListEffectiveEnv asks the verify go for the environment it will apply
// in this module. The process environment, the user env file, and the
// toolchain's go.env are already merged in that answer, and a toolchain
// line in the module selects which go answers. An empty result is not a
// cache key. GOGCCFLAGS is dropped: cmd/go fills it from a compiler probe
// and embeds a new temporary directory on every run, so it does not
// identify the build context.
//
// The probe is not repeated while the inputs that go itself names stay
// the same: the environment passed to the command, the module manifest,
// and the files at the GOENV, GOROOT, and GOWORK paths that same go
// reports. Those files are hashed and not interpreted.
func goListEffectiveEnv(modAbs, goBin string, env []string) string {
	fp, fpOK := goListEnvFingerprint(modAbs, goBin, env)
	if fpOK {
		if hit, ok := goEnvMemoLoad(fp); ok {
			return hit
		}
	}
	canon := goListEffectiveEnvAsk(modAbs, goBin, env)
	if fpOK && canon != "" {
		goEnvMemoStore(fp, canon)
	}
	return canon
}

func goListEffectiveEnvAsk(modAbs, goBin string, env []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), goListPackageBudget)
	defer cancel()
	stdout, _, err := goListInvoke(ctx, modAbs, goBin, env, []string{"env", "-json"}, false)
	if err != nil {
		return ""
	}
	var vals map[string]string
	if json.Unmarshal(stdout, &vals) != nil || len(vals) == 0 {
		return ""
	}
	delete(vals, "GOGCCFLAGS")
	canon, err := json.Marshal(vals)
	if err != nil || len(canon) == 0 {
		return ""
	}
	return string(canon)
}

// goEnvMemoCap bounds remembered environment reports. A full map is dropped.
const goEnvMemoCap = 32

var (
	goEnvMemoMu sync.Mutex
	goEnvMemo   = map[string]string{}
)

func goEnvMemoLoad(key string) (string, bool) {
	goEnvMemoMu.Lock()
	defer goEnvMemoMu.Unlock()
	v, ok := goEnvMemo[key]
	return v, ok
}

func goEnvMemoStore(key, canon string) {
	goEnvMemoMu.Lock()
	defer goEnvMemoMu.Unlock()
	if _, ok := goEnvMemo[key]; !ok && len(goEnvMemo)+1 > goEnvMemoCap {
		goEnvMemo = map[string]string{}
	}
	goEnvMemo[key] = canon
}

// goListEnvFingerprint names the inputs of `go env` without reading them
// as configuration. The go binary reports which files it consults. A
// failure leaves the caller with no memo key, so the full report is asked
// and not remembered.
func goListEnvFingerprint(modAbs, goBin string, env []string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), goListPackageBudget)
	defer cancel()
	stdout, _, err := goListInvoke(ctx, modAbs, goBin, env, []string{"env", "-json", "GOENV", "GOROOT", "GOWORK", "GOVERSION"}, false)
	if err != nil {
		return "", false
	}
	var locs map[string]string
	if json.Unmarshal(stdout, &locs) != nil || len(locs) == 0 {
		return "", false
	}
	sum := sha256.New()
	sum.Write(stdout)
	sum.Write([]byte{0})
	sum.Write([]byte(modAbs))
	sum.Write([]byte{0})
	sum.Write([]byte(goBin))
	sum.Write([]byte{0})
	info, err := os.Stat(goBin)
	if err != nil {
		return "", false
	}
	sum.Write([]byte(info.ModTime().UTC().Format(time.RFC3339Nano)))
	sum.Write([]byte{0})
	sum.Write([]byte(strconv.FormatInt(info.Size(), 10)))
	sum.Write([]byte{0})
	for _, item := range env {
		sum.Write([]byte(item))
		sum.Write([]byte{0})
	}
	if err := writeGoListContent(sum, filepath.Join(modAbs, "go.mod")); err != nil {
		return "", false
	}
	if err := writeGoListNamedFile(sum, locs["GOENV"]); err != nil {
		return "", false
	}
	root := locs["GOROOT"]
	if root == "" {
		if _, err := sum.Write([]byte("noroot")); err != nil {
			return "", false
		}
	} else if err := writeGoListContent(sum, filepath.Join(root, "go.env")); err != nil {
		return "", false
	}
	if err := writeGoListNamedFile(sum, locs["GOWORK"]); err != nil {
		return "", false
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

// writeGoListNamedFile hashes the file a go env path points at. "off" and
// an empty value are not paths.
func writeGoListNamedFile(sum io.Writer, p string) error {
	if p == "" || strings.EqualFold(p, "off") {
		_, err := sum.Write([]byte("nop"))
		return err
	}
	return writeGoListContent(sum, p)
}

// goListDirSignature fingerprints the environment the verify go reported
// and the bytes of the module manifest and the build inputs in the package
// directory. Those bytes are what `go list` reads. Size and modification
// time are not: a same-length rewrite can keep both and still change which
// files belong to the package. A read failure returns false so the caller
// asks go list and does not remember an answer it could not key.
func goListDirSignature(modAbs, abs, envSig string) (string, bool) {
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", false
	}
	sum := sha256.New()
	sum.Write([]byte(envSig))
	sum.Write([]byte{0})
	if err := writeGoListContent(sum, filepath.Join(modAbs, "go.mod")); err != nil {
		return "", false
	}
	if err := writeGoListWorkFile(sum, envSig); err != nil {
		return "", false
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !goListInputFile(entry.Name()) {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		sum.Write([]byte(name))
		sum.Write([]byte{0})
		if err := writeGoListContent(sum, filepath.Join(abs, name)); err != nil {
			return "", false
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

// writeGoListWorkFile hashes the workspace file the verify go named.
// The path in the environment report does not cover an edit of that file,
// and the workspace can change which toolchain answers `go list`.
func writeGoListWorkFile(sum io.Writer, envSig string) error {
	var vals map[string]string
	if err := json.Unmarshal([]byte(envSig), &vals); err != nil {
		return err
	}
	return writeGoListNamedFile(sum, vals["GOWORK"])
}

func writeGoListContent(sum io.Writer, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			_, err = sum.Write([]byte("absent"))
			return err
		}
		return err
	}
	_, err = sum.Write(data)
	return err
}

func goListInputFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".c", ".cc", ".cpp", ".cxx", ".m", ".f", ".for", ".f90",
		".s", ".sx", ".swig", ".swigcxx", ".syso", ".h", ".hh", ".hpp", ".hxx":
		return true
	default:
		return false
	}
}

// limitedBuffer keeps the head of a child process's stderr and always
// accepts the rest, so a noisy toolchain download cannot fill the pipe
// and stall the wait.
type limitedBuffer struct {
	buf bytes.Buffer
	n   int
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.max > 0 && b.n < b.max {
		room := b.max - b.n
		if room > len(p) {
			room = len(p)
		}
		_, _ = b.buf.Write(p[:room])
	}
	b.n += len(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func goDirsMatch(a, b string) bool {
	if goDirKey(a) == goDirKey(b) {
		return true
	}
	ae, aerr := filepath.EvalSymlinks(a)
	be, berr := filepath.EvalSymlinks(b)
	if aerr != nil || berr != nil {
		return false
	}
	return goDirKey(ae) == goDirKey(be)
}

func goDirKey(dir string) string {
	dir = filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return dir
}

// lookupGoBinary finds the go executable on the PATH the verify command
// will use. exec.Command looks up a bare name in this process's PATH,
// which can be a different go than the one the step gate runs.
func lookupGoBinary(env []string) string {
	names := []string{"go"}
	if runtime.GOOS == "windows" {
		names = []string{"go.exe", "go"}
	}
	for _, dir := range filepath.SplitList(envPathValue(env, "PATH")) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		for _, name := range names {
			cand := filepath.Join(dir, name)
			info, err := os.Stat(cand)
			if err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func envPathValue(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if len(item) >= len(prefix) && strings.EqualFold(item[:len(prefix)], prefix) {
			return item[len(prefix):]
		}
	}
	return ""
}

// goBuildMatch reports whether name in dir is part of the package the
// current toolchain would compile. known is false when the file cannot be
// read or its build line does not parse.
func goBuildMatch(dir, name string) (kept, known bool) {
	if dir == "" || name == "" {
		return false, false
	}
	match, err := build.Default.MatchFile(dir, name)
	if err != nil {
		return false, false
	}
	return match, true
}

// goBuildFileCounts is the conservative read of goBuildMatch: a file that
// cannot be judged still counts, so a missing tree keeps today's command.
// A file MatchFile rejects does not count.
func goBuildFileCounts(dir, name string) bool {
	kept, known := goBuildMatch(dir, name)
	return !known || kept
}

func goPackageFileExists(dir, rel string) bool {
	if dir == "" || rel == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, path.Base(rel)))
	return err == nil && !info.IsDir()
}

func goPackageDir(projectPath, rel string) string {
	if projectPath == "" {
		return ""
	}
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return projectPath
	}
	return filepath.Join(projectPath, filepath.FromSlash(dir))
}

// goTaskTouchedGoInput reports a Go file, or a cgo/assembly file beside
// one, among the task paths. Markdown and other non-Go edits are not it.
func goTaskTouchedGoInput(projectPath string, files []string) bool {
	for _, file := range files {
		if isTaskGoInput(projectPath, taskRelativePath(projectPath, file)) {
			return true
		}
	}
	return false
}

// fileDeclaresMain reads the package clause. Comments and build tags before
// it are skipped. Anything else means this header is not package main.
func fileDeclaresMain(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	inBlock := false
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if inBlock {
			end := strings.Index(line, "*/")
			if end < 0 {
				continue
			}
			inBlock = false
			line = strings.TrimSpace(line[end+2:])
		}
		for line != "" {
			if strings.HasPrefix(line, "//") {
				line = ""
				break
			}
			if strings.HasPrefix(line, "/*") {
				end := strings.Index(line, "*/")
				if end < 0 {
					inBlock = true
					line = ""
					break
				}
				line = strings.TrimSpace(line[end+2:])
				continue
			}
			break
		}
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "package" {
			return fields[1] == "main"
		}
		return false
	}
	return false
}

// isTaskGoInput is a Go file, or a cgo/asm file sitting next to one.
// A lone header under docs/ must not become `go build ./docs`.
func isTaskGoInput(projectPath, rel string) bool {
	if !isGoPackageInput(rel) {
		return false
	}
	if strings.EqualFold(path.Ext(rel), ".go") || projectPath == "" {
		return true
	}
	if _, err := os.Stat(projectPath); err != nil {
		return true
	}
	dir := path.Dir(rel)
	abs := projectPath
	if dir != "." && dir != "" {
		abs = filepath.Join(projectPath, filepath.FromSlash(dir))
	}
	matches, err := filepath.Glob(filepath.Join(abs, "*.go"))
	return err == nil && len(matches) > 0
}

// nearestGoModule walks from relDir up to the project root and returns the
// directory that contains go.mod. Missing trees are treated as the root
// module so a remote path that is not on this machine still scopes by file.
func nearestGoModule(projectPath, relDir string, cache map[string]string) string {
	key := relDir
	if key == "" {
		key = "."
	}
	if cache != nil {
		if mod, ok := cache[key]; ok {
			return mod
		}
	}
	mod := findGoModule(projectPath, relDir)
	if cache != nil {
		dir := key
		for {
			cache[dir] = mod
			if dir == "." || dir == mod {
				break
			}
			parent := path.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return mod
}

func findGoModule(projectPath, relDir string) string {
	if projectPath == "" {
		return "."
	}
	if _, err := os.Stat(projectPath); err != nil {
		return "."
	}
	dir := relDir
	if dir == "" {
		dir = "."
	}
	for {
		candidate := projectPath
		if dir != "." {
			candidate = filepath.Join(projectPath, filepath.FromSlash(dir))
		}
		info, err := os.Stat(filepath.Join(candidate, "go.mod"))
		if err == nil && !info.IsDir() {
			if dir == "." {
				return "."
			}
			return filepath.ToSlash(dir)
		}
		if dir == "." {
			return "."
		}
		parent := path.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}

func taskRelativePath(projectPath, file string) string {
	file = strings.TrimSpace(file)
	if file == "" {
		return ""
	}
	// Task audits on Windows store both slash and backslash paths.
	file = strings.ReplaceAll(file, `\`, `/`)
	cleaned := filepath.Clean(file)
	if projectPath != "" && filepath.IsAbs(cleaned) {
		base := filepath.Clean(projectPath)
		rel, err := filepath.Rel(base, cleaned)
		slashRel := ""
		if err == nil {
			slashRel = filepath.ToSlash(rel)
		}
		if err != nil || slashRel == ".." || strings.HasPrefix(slashRel, "../") {
			folded := foldUnderProject(base, cleaned)
			if folded == "" {
				return ""
			}
			cleaned = folded
		} else {
			cleaned = rel
		}
	}
	slash := filepath.ToSlash(cleaned)
	slash = strings.TrimPrefix(slash, "./")
	if slash == "" || slash == "." || strings.HasPrefix(slash, "../") || strings.HasPrefix(slash, "/") {
		return ""
	}
	return slash
}

// foldUnderProject matches a Windows path whose drive letter or directory
// case differs from the project root. filepath.Rel treats that as outside.
func foldUnderProject(project, file string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	root := strings.TrimRight(filepath.ToSlash(filepath.Clean(project)), "/")
	abs := filepath.ToSlash(filepath.Clean(file))
	if len(abs) < len(root) || !strings.EqualFold(abs[:len(root)], root) {
		return ""
	}
	if len(abs) == len(root) {
		return "."
	}
	if abs[len(root)] != '/' {
		return ""
	}
	return abs[len(root)+1:]
}

var goVerifyDiagRE = regexp.MustCompile(`(?m)^(.*\.go):(\d+):(?:\d+:)?[ \t]+(.+)$`)

// historicalGoVerifyOnly reports whether every diagnostic in a failed Go
// verify is a pre-existing, file-local vet finding outside the files this
// task changed. A compiler error in a package the task edited is still
// related, even when it is reported on a sibling file.
func historicalGoVerifyOnly(output, projectPath string, taskFiles []string) bool {
	if goVerifyLogTruncated(output) {
		// The missing tail can be the diagnostic that belongs to this task.
		return false
	}
	output = normalizeGoVerifyOutput(output)
	if goVerifyHasUnscopedFailure(output) {
		return false
	}
	// Same classifier as the fix prompt. A sibling printf nit must not be
	// treated as the error to fix, and a compile error must not be dropped
	// because its wording is missing from the vet phrase list.
	vetPhase := verifyFailureIsVet(output)
	changedFiles := taskVerifyPaths(projectPath, taskFiles)
	found := false
	for _, line := range strings.Split(output, "\n") {
		isDiag, related := goDiagRelated(line, projectPath, changedFiles, vetPhase)
		if !isDiag {
			continue
		}
		found = true
		if related {
			return false
		}
	}
	return found
}

func verifyFailureIsVet(output string) bool {
	built := strings.LastIndex(output, verifyBuildOKMarker)
	if built < 0 {
		return false
	}
	return built > strings.LastIndex(output, verifyVetOKMarker)
}

func isCompilerDiagnostic(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "undefined:") ||
		strings.Contains(m, "declared and not used") ||
		strings.Contains(m, "imported and not used") ||
		strings.Contains(m, "cannot use ") ||
		strings.Contains(m, "cannot convert") ||
		strings.Contains(m, "cannot find") ||
		strings.Contains(m, "not enough arguments") ||
		strings.Contains(m, "too many arguments") ||
		strings.Contains(m, "missing return") ||
		strings.Contains(m, "syntax error") ||
		strings.Contains(m, "invalid operation") ||
		strings.Contains(m, "assignment mismatch") ||
		strings.Contains(m, "multiple-value") ||
		strings.Contains(m, "redeclared") ||
		strings.Contains(m, "does not implement") ||
		strings.Contains(m, "cannot infer") ||
		strings.Contains(m, "unknown field") ||
		strings.Contains(m, "has no field or method") ||
		strings.Contains(m, "not a type") ||
		strings.Contains(m, "cannot refer to unexported") ||
		strings.Contains(m, "import cycle") ||
		strings.Contains(m, "could not import") ||
		strings.Contains(m, "no new variables") ||
		strings.Contains(m, "overflows") ||
		strings.Contains(m, "not enough return values") ||
		strings.Contains(m, "too many return values") ||
		strings.Contains(m, "cannot assign") ||
		strings.Contains(m, "cannot range over") ||
		strings.Contains(m, "cannot index") ||
		strings.Contains(m, "cannot slice") ||
		strings.Contains(m, "cannot call") ||
		strings.Contains(m, "is not a package") ||
		strings.HasPrefix(m, "expected ")
}

// goDiagRelated reports whether rawLine is a Go file diagnostic and whether
// this task has to answer it. vetPhase means go build already succeeded, so
// an unprefixed file:line line is an analyzer nit unless it is a compile error.
func goDiagRelated(rawLine, projectPath string, changed []string, vetPhase bool) (isDiag, related bool) {
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawLine), "[stderr]"))
	if raw == "" {
		return false, false
	}
	toolErr := lineIsVetToolError(raw)
	match := goVerifyDiagRE.FindStringSubmatch(stripGoVetPrefix(raw))
	if match == nil {
		return false, false
	}
	rel := taskRelativePath(projectPath, match[1])
	if toolErr || isCompilerDiagnostic(match[3]) {
		return true, true
	}
	if rel == "" || taskPathCovers(changed, rel) {
		return true, true
	}
	if vetPhase {
		return true, false
	}
	return true, !isFileLocalVetDiagnostic(match[3])
}

func goVerifyLogTruncated(output string) bool {
	return strings.Contains(output, "... (stderr truncated)") ||
		strings.Contains(output, "... (output truncated)")
}

// promoteRelatedGoDiagnostics moves diagnostics this task has to answer
// ahead of file-local vet nits in untouched files. The fix prompt keeps the
// head of the log, and that head used to be only the historical nits.
func promoteRelatedGoDiagnostics(output, projectPath string, taskFiles []string) string {
	changed := taskVerifyPaths(projectPath, taskFiles)
	vetPhase := verifyFailureIsVet(output)
	lines := strings.Split(output, "\n")
	related := make([]string, 0, len(lines))
	rest := make([]string, 0, len(lines))
	moved := false
	for _, line := range lines {
		isDiag, keep := goDiagRelated(line, projectPath, changed, vetPhase)
		if isDiag && keep {
			related = append(related, line)
			moved = true
			continue
		}
		rest = append(rest, line)
	}
	if !moved {
		return output
	}
	return strings.Join(append(related, rest...), "\n")
}

func lineIsVetToolError(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(lower, "vet.exe:") || strings.HasPrefix(lower, "vet:")
}

func stripGoVetPrefix(line string) string {
	lower := strings.ToLower(line)
	for _, prefix := range []string{"vet.exe:", "vet:"} {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(line[len(prefix):])
		}
	}
	return line
}

func normalizeGoVerifyOutput(output string) string {
	lines := strings.Split(output, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		line = strings.TrimSpace(strings.TrimPrefix(line, "[stderr]"))
		if line == "" || strings.HasPrefix(strings.ToLower(line), "command exited with code") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// taskVerifyPaths lists files this task changed, plus the module-relative
// form go -C prints. Matching is exact so an unrelated other/cmd/srv does
// not count as datasrv/cmd/srv.
func taskVerifyPaths(projectPath string, taskFiles []string) []string {
	cache := map[string]string{}
	seen := map[string]bool{}
	var files []string
	add := func(value string) {
		if value == "" {
			return
		}
		key := value
		if runtime.GOOS == "windows" {
			key = strings.ToLower(value)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		files = append(files, value)
	}
	for _, file := range taskFiles {
		rel := taskRelativePath(projectPath, file)
		if !isTaskGoInput(projectPath, rel) {
			continue
		}
		add(rel)
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		mod := nearestGoModule(projectPath, dir, cache)
		if mod == "" || mod == "." || !strings.HasPrefix(rel, mod+"/") {
			continue
		}
		add(strings.TrimPrefix(rel, mod+"/"))
	}
	return files
}

// taskPathCovers reports whether diag is one of the recorded task paths.
// Windows path case is not significant.
func taskPathCovers(bases []string, diag string) bool {
	if diag == "" {
		return false
	}
	for _, base := range bases {
		if taskPathEqual(base, diag) {
			return true
		}
	}
	return false
}

func taskPathEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// goVerifyHasUnscopedFailure is a go toolchain failure that is not a
// file:line diagnostic. Those lines have no file to compare with the task,
// so they must not be washed out by a nearby historical vet nit.
func goVerifyHasUnscopedFailure(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
		}
		// The vet tool logs typecheck failures with its own name in front
		// (vet.exe: on Windows, vet: elsewhere). Analyzer nits are not
		// prefixed. A prefixed line is the package failing to typecheck,
		// including an untouched test file go build did not compile.
		if lineIsVetToolError(line) {
			return true
		}
		if goVerifyDiagRE.MatchString(line) {
			continue
		}
		lower := strings.ToLower(line)
		// "build constraints exclude all Go files" is a load error: the
		// directory was named and is not a package in this context. The
		// selector must not name it. Washing the line out would hide a
		// command that never compiled the task.
		if strings.HasPrefix(lower, "go:") ||
			strings.Contains(lower, "cannot find main module") ||
			strings.Contains(lower, "no go files") ||
			strings.Contains(lower, "build constraints exclude all") {
			return true
		}
	}
	return false
}

func isFileLocalVetDiagnostic(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "self-assignment of") ||
		strings.Contains(m, "should have signature") ||
		strings.Contains(m, "unreachable code") ||
		(strings.Contains(m, "result of ") && strings.Contains(m, "not used")) ||
		strings.Contains(m, "copies lock value") ||
		strings.Contains(m, "passes lock by value") ||
		strings.Contains(m, "misuse of unsafe") ||
		strings.Contains(m, "non-constant format") ||
		strings.Contains(m, "composite literal uses unkeyed") ||
		strings.Contains(m, "direct assignment to atomic") ||
		strings.Contains(m, "nil func value") ||
		strings.Contains(m, "possible nil pointer")
}

// acceptTaskVerifyResult turns a failed command into a pass when every
// diagnostic is historical and outside this task. The findings stay in the
// output so the step record still shows what was ignored.
func acceptTaskVerifyResult(ok bool, cmd, output, projectPath string, taskFiles []string, taskScoped bool) (bool, string, string, bool) {
	if taskScoped && !ok && historicalGoVerifyOnly(output, projectPath, taskFiles) {
		note := "ignored unrelated historical findings"
		if strings.TrimSpace(output) != "" {
			note += "\n" + output
		}
		return true, cmd, note, false
	}
	return ok, cmd, output, false
}

// pythonVerifyCommandLineMax is how long a root list may grow before the
// recorded command becomes the driver itself. Past this, a Windows
// CreateProcess line (8191 characters) can fail before Python starts.
const pythonVerifyCommandLineMax = 4000

// pythonVerifyCommand is the step-gate check recorded for a Python project.
// py_compile compiles only file names it is given, and a shell glob is not a
// file name. The recorded command names the top-level source files and
// directories so a person can read it. The gate does not run that command:
// compileall cannot prune, so a virtualenv or node_modules nested inside one
// of those directories is still listed in full, and the bytecode is written
// beside the sources. prepareLocalStepVerifyCommand runs the driver instead.
func pythonVerifyCommand(projectPath string) string {
	roots := pythonVerifyRoots(projectPath)
	if len(roots) == 0 {
		return ""
	}
	exe := pythonVerifyExecutable()
	var b strings.Builder
	b.WriteString(exe)
	b.WriteString(" -m compileall -q")
	for _, root := range roots {
		b.WriteByte(' ')
		b.WriteString(quotePythonVerifyArg(root))
	}
	if b.Len() > pythonVerifyCommandLineMax {
		return pythonVerifyDriverCommand(exe)
	}
	return b.String()
}

// pythonRemoteVerifyCommand is the same check for a POSIX remote host.
// The remote tree is not on this machine, so the command is the driver:
// Python lists the project root and prunes dependency directories itself.
func pythonRemoteVerifyCommand() string {
	return pythonVerifyDriverCommand("python3")
}

func pythonVerifyExecutable() string {
	if runtime.GOOS == "windows" {
		if name := firstUsableWindowsPython(); name != "" {
			return name
		}
		return "python"
	}
	if _, err := exec.LookPath("python3"); err == nil {
		return "python3"
	}
	if _, err := exec.LookPath("python"); err == nil {
		return "python"
	}
	return "python3"
}

func pythonProjectMarkerExists(projectPath string) bool {
	for _, name := range []string{"pyproject.toml", "setup.cfg", "setup.py", "requirements.txt"} {
		info, err := os.Stat(filepath.Join(projectPath, name))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// pythonVerifySkipNames are directory names that are dependencies or build
// output at any depth. env.py is a file and is not in this list.
func pythonVerifySkipNames() []string {
	return []string{"venv", "env", "node_modules", "__pycache__", "site-packages", "dist", "build"}
}

// pythonVerifySkipDir reports a directory the project checker must not walk.
// Dot names cover .venv, .git, .tox, and caches. The same rule is embedded in
// pythonVerifyDriverSource from pythonVerifySkipNames.
func pythonVerifySkipDir(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".egg-info") {
		return true
	}
	for _, skip := range pythonVerifySkipNames() {
		if name == skip {
			return true
		}
	}
	return false
}

func pythonVerifyRoots(projectPath string) []string {
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return nil
	}
	roots := make([]string, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if pythonVerifySkipDir(name) || ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		if ent.IsDir() || strings.HasSuffix(strings.ToLower(name), ".py") {
			roots = append(roots, "./"+name)
		}
	}
	sort.Strings(roots)
	return roots
}

func quotePythonVerifyArg(token string) string {
	if pythonVerifyArgSafe(token) {
		return token
	}
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(token, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(token, "'", `'\''`) + "'"
}

func pythonVerifyArgSafe(token string) bool {
	if !strings.HasPrefix(token, "./") || len(token) < 3 {
		return false
	}
	for _, r := range token[2:] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-' || r == '@' || r == '+':
		default:
			return false
		}
	}
	return true
}

// pythonVerifyDriverCommand compiles the project without a shell glob.
// Dependency directories are removed from os.walk before it descends, which
// compileall cannot do. The script parses each file and does not write
// bytecode: py_compile.compile writes a pyc, and a failure of that write
// (OSError, or FileExistsError when the cache path is not a regular file)
// is not a PyCompileError, so it would abort the walk and fail a valid tree.
// The script imports only os and sys. Both are already loaded before -c
// runs, so a project file of either name is not executed. Importing any
// other module would run the project's copy, because the working directory
// is on sys.path, and the checker would no longer be parse-only.
// The script uses os.walk rather than os.listdir: a python -c command that
// only lists a directory is rewritten by the Windows coding shell into
// Get-ChildItem, and the gate would then pass without compiling.
// stdout is forced to UTF-8 before any path is printed. The Windows coding
// shell decodes a native program's output as UTF-8, so a syntax error in a
// non-ASCII path would otherwise reach the fix prompt in the ANSI code page.
// A SyntaxError prints path:line:column, a source window, and a caret.
// str() of that exception leaves the line number out before Python 3.10,
// and it never includes the caret py_compile used to show. The window is
// around the reported column: the first 240 characters of a long line are
// often valid and would hide the token the parser named. A non-positive
// line or column is omitted: an unknown encoding cookie reports line 0 and
// column -1, and printing those numbers points the repair at no real line.
// A top-level name
// that starts with a dot is not a recorded root, so those files are skipped.
// A dot file inside a package directory stays, matching compileall of that
// directory.
func pythonVerifyDriverCommand(python string) string {
	return python + ` -c "` + pythonVerifyDriverSource() + `"`
}

// pythonVerifyDriverIsCommand reports the host checker itself.
// python -m compileall cannot prune dependency directories or keep bytecode
// out of the tree, so every host execution of that check runs this driver.
// The quality gate has to recognize it: a python -c script is otherwise not
// a verifier, and a quiet pass would look like a run that never tested.
// A wrapper that adds ||, &&, a pipe, or another statement is not this check.
func pythonVerifyDriverIsCommand(command string) bool {
	src := pythonVerifyDriverSource()
	command = strings.TrimSpace(command)
	idx := strings.Index(command, src)
	if idx < 0 || !strings.HasSuffix(command, src+`"`) {
		return false
	}
	head := strings.TrimSpace(command[:idx])
	if !strings.HasSuffix(head, ` -c "`) {
		return false
	}
	exe := strings.TrimSpace(strings.TrimSuffix(head, ` -c "`))
	return exe != "" && !strings.ContainsAny(exe, " \t\"'`$|&;<>")
}

func pythonVerifyDriverSource() string {
	quoted := make([]string, len(pythonVerifySkipNames()))
	for i, name := range pythonVerifySkipNames() {
		quoted[i] = "'" + name + "'"
	}
	return strings.ReplaceAll(pythonVerifyDriverTemplate, "SKIPSET", "{"+strings.Join(quoted, ",")+"}")
}

// pythonVerifyDriverTemplate is Python source. It is wrapped in shell double
// quotes, so it must not contain ", $, \, or a backtick. A * is also banned:
// the recorded command is rejected when it contains one, because that is how
// a shell glob such as *.py previously reached py_compile. SKIPSET is the
// quoted name set from pythonVerifySkipNames.
const pythonVerifyDriverTemplate = `import os,sys
try:
    sys.stdout.reconfigure(encoding='utf-8',errors='replace')
    sys.stderr.reconfigure(encoding='utf-8',errors='replace')
except Exception:
    pass
S=SKIPSET
ok=True
for r,ds,fs in os.walk('.',followlinks=False):
    ds[:]=[n for n in ds if n not in S and n[:1]!='.' and not n.endswith('.egg-info') and not os.path.islink(os.path.join(r,n))]
    for n in fs:
        if not n.lower().endswith('.py') or os.path.islink(os.path.join(r,n)): continue
        if r=='.' and n[:1]=='.': continue
        p=os.path.join(r,n)
        try:
            f=open(p,'rb')
            try: s=f.read()
            finally: f.close()
            compile(s,p,'exec')
        except SyntaxError as e:
            ok=False
            o=e.offset or 0
            if o<0: o=0
            loc=p
            if e.lineno: loc=loc+':'+str(e.lineno)
            if o: loc=loc+':'+str(o)
            print(loc)
            parts=(e.text or '').splitlines()
            t=parts[0] if parts else ''
            if len(t)>240:
                a=0
                if o>120: a=o-120
                t=t[a:a+240]
                o=o-a
            if t:
                print(t)
                if 0<o<=len(t): print(''.join(' ' for _ in range(o-1))+'^')
            print(e)
        except Exception as e:
            ok=False
            print(p)
            print(e)
raise SystemExit(0 if ok else 1)`

// prepareLocalStepVerifyCommand is the command the local gate executes.
// The detected command stays a short compileall line for the step summary
// and the PR test plan. Execution uses the driver.
func prepareLocalStepVerifyCommand(cmd string) string {
	return rewritePythonCompileallCommand(cmd)
}

// prepareRemoteStepVerifyCommand is the remote form. A remote Python check
// is already the driver. A compileall command recorded elsewhere is rewritten
// the same way, and the remote shell is POSIX either way.
func prepareRemoteStepVerifyCommand(cmd string) string {
	return rewritePythonCompileallCommand(cmd)
}

func rewritePythonCompileallCommand(cmd string) string {
	exe, ok := pythonCompileallExecutable(cmd)
	if !ok {
		return cmd
	}
	return pythonVerifyDriverCommand(exe)
}

func pythonCompileallExecutable(cmd string) (string, bool) {
	// A second command must stay intact: the driver replaces the whole line.
	// Operators inside a quoted root are part of the file name. A directory
	// named a&&b must not turn this check back into compileall.
	if pythonVerifyHasUnquotedOperator(cmd) {
		return "", false
	}
	fields := strings.Fields(cmd)
	if len(fields) < 4 || fields[1] != "-m" || strings.Trim(fields[2], `'"`) != "compileall" {
		return "", false
	}
	if strings.Trim(fields[3], `'"`) != "-q" {
		return "", false
	}
	exe := strings.Trim(fields[0], `'"`)
	if exe == "" || strings.ContainsAny(exe, `/\`) {
		return "", false
	}
	return exe, true
}

// pythonVerifyHasUnquotedOperator reports a shell operator outside quotes.
// Single and double quotes are tracked so a root such as './a&&b' stays one
// argument.
func pythonVerifyHasUnquotedOperator(cmd string) bool {
	var quote byte
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				return true
			}
		case '|', ';':
			return true
		}
	}
	return false
}

func makeVerifyCommand(isWindows bool) string {
	if isWindows {
		return "" // Makefile on Windows is unreliable
	}
	return "make -n check 2>/dev/null || make -n test 2>/dev/null || make -n build 2>/dev/null || true"
}

func detectNodeVerifyCommand(projectPath string) string {
	pkgPath := filepath.Join(projectPath, "package.json")
	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return ""
	}
	var pkg map[string]interface{}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return ""
	}
	scripts, ok := pkg["scripts"].(map[string]interface{})
	if !ok {
		return ""
	}

	// Priority: typecheck > build > test (test may be slow)
	if _, ok := scripts["typecheck"]; ok {
		return "npm run typecheck"
	}
	if _, ok := scripts["build"]; ok {
		return "npm run build"
	}
	if _, ok := scripts["lint"]; ok {
		return "npm run lint"
	}
	return ""
}

// hostBuildTools are absolute executables the host can already run.
// Empty fields are tools this machine does not have.
type hostBuildTools struct {
	cmake   string
	ninja   string
	msbuild string
	make    string
}

var lookupHostBuildTools = currentHostBuildTools

func detectCMakeVerifyCommand(projectPath string) string {
	return selectCMakeVerifyCommand(projectPath, lookupHostBuildTools())
}

// ensureProjectVerifyCommand is the command the host is about to execute.
// Detection stays free of downloads: commit text and prompts also call
// detectProjectVerifyCommand. Installation happens only here, and only when
// a CMake build directory exists and no local builder can drive it.
func ensureProjectVerifyCommand(ctx context.Context, projectPath string) string {
	if ctx != nil && ctx.Err() != nil {
		return ""
	}
	if cmd := detectProjectVerifyCommand(projectPath); cmd != "" {
		return cmd
	}
	if cmakeVerifySkippedReason(projectPath) == "" {
		return ""
	}
	exe := ensurePrivateCMakeInstalled(ctx)
	if exe == "" {
		return ""
	}
	return selectCMakeVerifyCommand(projectPath, hostBuildTools{cmake: exe})
}

func cmakeVerifySkippedReason(projectPath string) string {
	if _, err := os.Stat(filepath.Join(projectPath, "CMakeLists.txt")); err != nil {
		return ""
	}
	buildDir := filepath.Join(projectPath, "build")
	info, err := os.Stat(buildDir)
	if err != nil || !info.IsDir() || !cmakeBuildDirConfigured(buildDir) {
		return ""
	}
	return "CMake build tree present, no cmake/ninja/msbuild available"
}

func cmakeBuildDirConfigured(buildDir string) bool {
	for _, name := range []string{"CMakeCache.txt", "build.ninja", "Makefile"} {
		info, err := os.Stat(filepath.Join(buildDir, name))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return firstBuildSolution(buildDir) != ""
}

func currentHostBuildTools() hostBuildTools {
	if runtime.GOOS != "windows" {
		return hostBuildTools{
			cmake: existingExecutable(lookPathTool("cmake")),
			ninja: existingExecutable(lookPathTool("ninja")),
			make:  existingExecutable(lookPathTool("make")),
		}
	}
	tools := hostBuildTools{msbuild: detectWindowsMSBuild()}
	if dir := detectWindowsCMakeBin(); dir != "" {
		tools.cmake = filepath.Join(dir, "cmake.exe")
	}
	if dir := detectWindowsNinjaBin(); dir != "" {
		tools.ninja = filepath.Join(dir, "ninja.exe")
	}
	if dir := detectWindowsMinGWBin(); dir != "" {
		for _, name := range []string{"mingw32-make.exe", "make.exe"} {
			candidate := filepath.Join(dir, name)
			if existingExecutable(candidate) != "" {
				tools.make = candidate
				break
			}
		}
	}
	return tools
}

func lookPathTool(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

// selectCMakeVerifyCommand picks a build command that does not depend on the
// GUI process PATH. A bare "cmake" is never returned: on other machines that
// becomes a PowerShell CommandNotFound and fails a step the agent already built.
func selectCMakeVerifyCommand(projectPath string, tools hostBuildTools) string {
	buildDir := filepath.Join(projectPath, "build")
	info, err := os.Stat(buildDir)
	if err != nil || !info.IsDir() {
		return ""
	}
	cmakePath, makeProgram := readCMakeCacheTools(buildDir)
	// A multi-config generator (Visual Studio, Xcode, Ninja Multi-Config) has
	// no single build type and defaults to Debug. A tree configured with only
	// some configurations (CMAKE_CONFIGURATION_TYPES=Release) fails with
	// MSB8013 when --config is omitted, even though the agent just built it.
	configArg := ""
	if config := cmakeMultiConfigType(buildDir); config != "" {
		configArg = " --config " + shellQuoteVerifyToken(config)
	}
	if cmakePath != "" {
		return quoteVerifyExecutable(cmakePath) + " --build build" + configArg
	}
	if cmake := existingExecutable(tools.cmake); cmake != "" {
		return quoteVerifyExecutable(cmake) + " --build build" + configArg
	}
	if cmd := commandForCacheBuildTool(buildDir, makeProgram); cmd != "" {
		return cmd
	}
	if existingExecutable(filepath.Join(buildDir, "build.ninja")) != "" {
		if ninja := existingExecutable(tools.ninja); ninja != "" {
			return quoteVerifyExecutable(ninja) + " -C build"
		}
	}
	if sln := firstBuildSolution(buildDir); sln != "" {
		if msbuild := existingExecutable(tools.msbuild); msbuild != "" {
			return quoteVerifyExecutable(msbuild) + " " + shellQuoteVerifyToken(sln)
		}
	}
	if existingExecutable(filepath.Join(buildDir, "Makefile")) != "" {
		if makeExe := existingExecutable(tools.make); makeExe != "" {
			return quoteVerifyExecutable(makeExe) + " -C build"
		}
	}
	return ""
}

func commandForCacheBuildTool(buildDir, tool string) string {
	tool = existingExecutable(tool)
	if tool == "" {
		return ""
	}
	switch cmakeBuildToolKind(tool) {
	case "ninja":
		return quoteVerifyExecutable(tool) + " -C build"
	case "make":
		return quoteVerifyExecutable(tool) + " -C build"
	case "msbuild":
		if sln := firstBuildSolution(buildDir); sln != "" {
			return quoteVerifyExecutable(tool) + " " + shellQuoteVerifyToken(sln)
		}
	}
	return ""
}

func cmakeBuildToolKind(tool string) string {
	switch strings.ToLower(filepath.Base(tool)) {
	case "ninja", "ninja.exe":
		return "ninja"
	case "make", "make.exe", "gmake", "gmake.exe", "mingw32-make", "mingw32-make.exe":
		return "make"
	case "msbuild", "msbuild.exe":
		return "msbuild"
	default:
		return ""
	}
}

func firstBuildSolution(buildDir string) string {
	entries, err := os.ReadDir(buildDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(entry.Name()), ".sln") {
			return filepath.Join(buildDir, entry.Name())
		}
	}
	return ""
}

func existingExecutable(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return ""
	}
	return path
}

// cmakeMultiConfigType returns the configuration to pass to
// `cmake --build --config` for a multi-config build tree, or "" for a
// single-config tree (Makefiles, Ninja) which has no configuration choice.
// CMAKE_CONFIGURATION_TYPES is written to the cache only by multi-config
// generators. Release is preferred when the tree lists several, matching
// the configuration installers ship and coding agents usually build.
func cmakeMultiConfigType(buildDir string) string {
	data, err := os.ReadFile(filepath.Join(buildDir, "CMakeCache.txt"))
	if err != nil {
		return ""
	}
	raw := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(key, ":")
		if name == "CMAKE_CONFIGURATION_TYPES" {
			raw = value
			break
		}
	}
	var types []string
	for _, item := range strings.Split(raw, ";") {
		item = strings.Trim(strings.TrimSpace(item), `"'`)
		if item != "" {
			types = append(types, item)
		}
	}
	if len(types) == 0 {
		return ""
	}
	for _, want := range []string{"Release", "RelWithDebInfo", "MinSizeRel", "Debug"} {
		for _, got := range types {
			if strings.EqualFold(got, want) {
				return got
			}
		}
	}
	return types[0]
}

func readCMakeCacheTools(buildDir string) (cmakePath, makeProgram string) {
	data, err := os.ReadFile(filepath.Join(buildDir, "CMakeCache.txt"))
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(key, ":")
		if name != "CMAKE_COMMAND" && name != "CMAKE_MAKE_PROGRAM" {
			continue
		}
		value = existingExecutable(filepath.Clean(filepath.FromSlash(strings.Trim(strings.TrimSpace(value), `"'`))))
		if value == "" {
			continue
		}
		switch name {
		case "CMAKE_COMMAND":
			if cmakePath == "" {
				cmakePath = value
			}
		case "CMAKE_MAKE_PROGRAM":
			if makeProgram == "" {
				makeProgram = value
			}
		}
		if cmakePath != "" && makeProgram != "" {
			break
		}
	}
	return cmakePath, makeProgram
}

func shellQuoteVerifyToken(token string) string {
	if !strings.ContainsAny(token, " \t\"") {
		return token
	}
	return `"` + strings.ReplaceAll(token, `"`, "") + `"`
}

// quoteVerifyExecutable makes a path runnable by Windows PowerShell 5.1.
// A quoted program path is an expression unless the call operator is present,
// so "C:\Program Files\CMake\bin\cmake.exe" --build would not start cmake.
func quoteVerifyExecutable(exe string) string {
	// Keep the command itself free of a leading &. The shell tokenizer treats
	// & as a command boundary, which would hide cmake from every detector.
	// windowsCodingBashInvocation adds the PowerShell call operator at launch.
	return shellQuoteVerifyToken(exe)
}

// runPostLoopVerification executes one host-selected verification command and
// records it in the same audit ledger used by normal bash calls. Recovery uses
// it to obtain direct exit-status evidence without entering a mutating fix loop.
func (s *CodingSubAgent) runPostLoopVerification(
	cb *codingSubAgentCallbacks,
	result *agent.LoopResult,
	verifyCmd string,
	workingDir string,
	traj *TrajectoryRecorder,
) bool {
	if cb == nil || result == nil || strings.TrimSpace(verifyCmd) == "" || cb.ShouldStop() {
		return false
	}
	if strings.TrimSpace(workingDir) == "" {
		workingDir = s.projectPath
	}
	log.Printf("[coding-subagent-verify] running recovered verifier %q", verifyCmd)
	if s.onProgress != nil {
		s.onProgress("验证中: " + verifyCmd)
	}
	verifyArgs := fmt.Sprintf(`{"command":%q,"working_dir":%q,"timeout":60}`, verifyCmd, workingDir)
	verifyResult := cb.ExecuteTool("bash", verifyArgs)
	ledgerKnown, ledgerFailed := commandLedgerVerificationOutcome(cb, verifyCmd)
	verifyFailed := postLoopVerificationFailed(verifyResult, ledgerKnown, ledgerFailed)
	outcome := "succeeded"
	if verifyFailed {
		outcome = "failed"
	}
	recordSubAgentPostLoopVerify(traj, 1, verifyCmd, verifyArgs, verifyResult, outcome)
	result.ToolCalls++
	if verifyFailed {
		log.Printf("[coding-subagent-verify] recovered verification FAILED")
		return false
	}
	if s.onProgress != nil {
		s.onProgress("验证通过")
	}
	return true
}

// runPostLoopVerifyFixCycle runs automatic verification after the main coding
// loop completes. If verification fails, a fresh model loop repairs the code
// (up to maxRounds times). That loop does not reuse the main conversation.
// Counts, text, and errors are merged onto result. The returned entries are
// those model loops, in order. The host verification command is not one of
// them.
func (s *CodingSubAgent) runPostLoopVerifyFixCycle(
	cb *codingSubAgentCallbacks,
	result *agent.LoopResult,
	verifyCmd string,
	traj *TrajectoryRecorder,
	taskFiles []string,
) []agent.ConversationEntry {
	var modelLoops []agent.ConversationEntry
	for round := 0; round < subAgentMaxVerifyFixRounds; round++ {
		if cb.ShouldStop() {
			if result != nil && strings.TrimSpace(result.Error) == "" {
				result.Error = "cancelled"
			}
			return modelLoops
		}

		log.Printf("[coding-subagent-verify] round %d/%d: running %q", round+1, subAgentMaxVerifyFixRounds, verifyCmd)
		if s.onProgress != nil {
			s.onProgress(fmt.Sprintf("验证中 (round %d/%d): %s", round+1, subAgentMaxVerifyFixRounds, verifyCmd))
		}

		// Same execution as the step gate. The recorded command stays the
		// short compileall line in the log and the fix prompt; compileall
		// itself still walks nested dependency trees and writes __pycache__.
		executed := prepareLocalStepVerifyCommand(verifyCmd)
		verifyArgs := fmt.Sprintf(`{"command":%q,"working_dir":%q,"timeout":60,"stderr_limit":%d}`, executed, s.projectPath, verifyGateStderrBytes)
		verifyResult := cb.ExecuteTool("bash", verifyArgs)
		ledgerKnown, ledgerFailed := commandLedgerVerificationOutcome(cb, executed)
		verifyFailed := postLoopVerificationFailed(verifyResult, ledgerKnown, ledgerFailed)
		if verifyFailed && historicalGoVerifyOnly(verifyResult, s.projectPath, taskFiles) {
			log.Printf("[coding-subagent-verify] round %d: ignored unrelated historical findings", round+1)
			verifyFailed = false
			cb.acceptHistoricalVerify(verifyCmd)
		}
		outcome := "succeeded"
		if verifyFailed {
			outcome = "failed"
		}
		recordSubAgentPostLoopVerify(traj, round+1, verifyCmd, verifyArgs, verifyResult, outcome)
		// Count automatic verify bash as a tool call for session accounting.
		result.ToolCalls++

		if !verifyFailed {
			log.Printf("[coding-subagent-verify] round %d: verification PASSED", round+1)
			if s.onProgress != nil {
				s.onProgress("验证通过")
			}
			return modelLoops
		}

		log.Printf("[coding-subagent-verify] round %d: verification FAILED, starting fix loop", round+1)

		// Verification failed — run a new agent loop with the fix prompt.
		// We don't reuse the conversation directly (type mismatch). Instead,
		// start a fresh mini-loop with a focused fix prompt that includes
		// the verification error. The SubAgent's system prompt provides
		// enough project context for the fix.
		truncatedOutput := truncateForSubAgentVerify(promoteRelatedGoDiagnostics(verifyResult, s.projectPath, taskFiles), subAgentVerifyOutputMaxTokens)
		fixPrompt := fmt.Sprintf(
			"验证命令 `%s` 执行失败。错误输出：\n```\n%s\n```\n\n请分析错误并修复代码使验证通过。编译器点名的文件都在本次修复范围内，即使本任务原先没有改它们；做让这些文件重新可编译的最小修改，不要用 git checkout/restore 回滚整文件，也不要以别人的文件或约定为由停下来。只做最小必要修改。修复后不要重新运行验证命令（系统会自动运行）。",
			verifyCmd, truncatedOutput)

		// Run fix loop as a fresh RunLoop (shares system prompt + tools via cb).
		// History stays nil: this loop does not replay the main conversation.
		fixResult := agentruntime.RunAgentTurn(cb, fixPrompt, nil, s.httpClient)
		// Append fix-loop turns into the same trajectory session.
		appendSubAgentLoopResult(traj, fixResult, false)
		modelLoops = codingAgentResumeAppendLoop(modelLoops, fixResult.HistoryDelta)

		// Merge results
		result.Iterations += fixResult.Iterations
		result.ToolCalls += fixResult.ToolCalls
		result.Usage.Add(fixResult.Usage)
		if fixResult.Text != "" {
			result.Text = fixResult.Text
		}
		if fixResult.Error != "" {
			result.Error = fixResult.Error
		}
		if fixResult.HardExit {
			result.HardExit = true
		}
	}

	// Exhausted all fix rounds — surface failure so trajectory seals as error
	// and task status does not look like a clean success.
	log.Printf("[coding-subagent-verify] exhausted %d verify-fix rounds", subAgentMaxVerifyFixRounds)
	if s.onProgress != nil {
		s.onProgress(fmt.Sprintf("验证未通过（已尝试 %d 次修复）", subAgentMaxVerifyFixRounds))
	}
	if result != nil && strings.TrimSpace(result.Error) == "" {
		result.Error = fmt.Sprintf("post-loop verification failed after %d rounds (%s)", subAgentMaxVerifyFixRounds, verifyCmd)
	}
	return modelLoops
}

// isSubAgentVerificationFailure checks if bash output indicates a verification failure.
// Primary signal: exit code (SubAgent's bash tool includes exit status in output).
// Fallback: keyword detection for tools that don't report exit code.
func isSubAgentVerificationFailure(output string) bool {
	output = strings.TrimSpace(output)
	if output == "" || strings.HasPrefix(output, "(command completed with no output)") {
		return false // No output usually means success for build commands
	}

	// Primary: check for explicit exit code reporting from bash tool.
	// SubAgent's bash returns "exit status N" or "Exit Code: N" on failure.
	lower := strings.ToLower(output)
	if strings.Contains(lower, "exit status") || strings.Contains(lower, "exit code") {
		// "exit status 0" / "exit code: 0" = success
		if strings.Contains(lower, "exit status 0") || strings.Contains(lower, "exit code: 0") {
			return false
		}
		// Any non-zero exit code = failure
		return true
	}

	// Fallback: structural failure indicators (more specific than just "error")
	failureIndicators := []string{
		"fatal error",
		"compilation failed",
		"build failed",
		"test failed",
		"cannot find module",
		"cannot find package",
		"undefined:",
		"unresolved reference",
		"panic:",
		"segfault",
	}
	for _, indicator := range failureIndicators {
		if strings.Contains(lower, indicator) {
			return true
		}
	}
	return false
}

// postLoopVerificationFailed combines the tool's textual result with the
// command ledger. When the verifier appears in the ledger, its exit outcome
// is authoritative: successful tests may intentionally print phrases such as
// "exit status" or "build failed" as fixture data. Text remains a fallback
// only when no matching command result was recorded.
func postLoopVerificationFailed(output string, ledgerKnown, ledgerFailed bool) bool {
	if ledgerKnown {
		return ledgerFailed
	}
	return isSubAgentVerificationFailure(output)
}

// commandLedgerVerificationOutcome returns the final matching verifier result.
// Commands are searched newest-first so a successful retry supersedes an
// earlier failed attempt.
func commandLedgerVerificationOutcome(cb *codingSubAgentCallbacks, verifyCmd string) (known, failed bool) {
	if cb == nil {
		return false, false
	}
	want := normalizedSubAgentVerificationCommand(verifyCmd)
	if want == "" {
		return false, false
	}
	commands := cb.getCommandsRun()
	for i := len(commands) - 1; i >= 0; i-- {
		if normalizedSubAgentVerificationCommand(commands[i].Command) == want {
			return true, !commands[i].Succeeded
		}
	}
	return false, false
}

func normalizedSubAgentVerificationCommand(command string) string {
	return strings.ToLower(strings.Join(strings.Fields(command), " "))
}

// truncateForSubAgentVerify truncates verification output to fit in a fix prompt
// while preserving the most useful error information.
func truncateForSubAgentVerify(output string, maxTokens int) string {
	// Use the bash truncation logic which prioritizes error lines
	tokenEst := (len(output)*10 + 24) / 25
	if tokenEst <= maxTokens {
		return output
	}
	return truncateSubAgentBashResult(output)
}

// hasSubAgentSelfVerified checks whether the loop already produced a fresh,
// auditable verification result. It deliberately shares the quality gate's
// command classifier instead of keeping a smaller text-pattern list: otherwise
// the post-loop verifier can skip recovery for a command that the final audit
// will reject.
func hasSubAgentSelfVerified(cb *codingSubAgentCallbacks) bool {
	if cb == nil {
		return false
	}
	commands := cb.getCommandsRun()
	if len(commands) == 0 {
		return false
	}
	for i := len(commands) - 1; i >= 0; i-- {
		command := commands[i]
		if isUnsafeSubAgentVerificationCommand(command.Command) {
			return false
		}
		if isSubAgentVerificationCommand(command.Command) {
			return command.Succeeded
		}
	}
	return false
}
