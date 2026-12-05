package guiapp

import (
	"errors"
	"go/build"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// The step gate narrows `go build ./... && go vet ./...` to packages the
// task changed. `./...` is the packages that have a Go file in the current
// build context. A wails iOS scaffold is the case this got wrong: every
// file is //go:build ignore or //go:build ios, `go list ./...` omits the
// directory, and an explicit `go vet ./build/ios` fails with
// "build constraints exclude all Go files" before it checks any code.
func TestGoVerifyUsesTheBuildContextPackageSet(t *testing.T) {
	clearGoFlags(t)
	if runtime.GOOS == "ios" {
		t.Skip("the fixture's excluded files match GOOS=ios")
	}
	root := writeBuildContextModule(t)
	files := []string{
		"main.go",
		"internal/lib.go",
		"internal/service/svc.go",
		"build/host/fallback.go",
		"build/host/main_ios.go",
		"build/host/skip_ios.s",
		"build/ios/app_options_default.go",
		"build/ios/main_ios.go",
		"build/ios/doc.go",
		"build/ios/stub_ios.go",
		"build/ios/scripts/deps/install_deps.go",
		"build/docs/doc.go",
	}
	out := filepath.Join(t.TempDir(), "bins")
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, out)
	if skip {
		t.Fatal(reason)
	}
	wantVet := []string{".", "./build/host", "./internal", "./internal/service"}
	want := goModuleCommand(".", "build", []string{"-o", normalizeVerifyOutDir(out), "."}) +
		" && echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", wantVet) +
		" && echo " + verifyVetOKMarker
	if got != want {
		t.Fatalf("command =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(got, "build/ios") || strings.Contains(got, "build/docs") {
		t.Fatalf("named a directory go list omits: %s", got)
	}

	listed := goListDirs(t, root)
	for _, arg := range wantVet {
		dir := root
		if arg != "." {
			dir = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(arg, "./")))
		}
		if !listed[filepath.Clean(dir)] {
			t.Fatalf("vet arg %s is not in go list ./...: %v", arg, listed)
		}
	}
	for _, omitted := range []string{"ios", "docs"} {
		dir := filepath.Join(root, "build", omitted)
		if listed[filepath.Clean(dir)] {
			t.Fatalf("go list ./... included build/%s", omitted)
		}
	}

	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if text, err := goCmd(root, "build", "-o", filepath.Join(out, "app.out"), "."); err != nil {
		t.Fatalf("go build .: %v\n%s", err, text)
	}
	if text, err := goCmd(root, append([]string{"vet"}, wantVet...)...); err != nil {
		t.Fatalf("go vet: %v\n%s", err, text)
	}
	text, err := goCmd(root, "vet", "./build/ios")
	if err == nil || !strings.Contains(text, "build constraints exclude all Go files") {
		t.Fatalf("explicit vet of an omitted package: err=%v\n%s", err, text)
	}
	text, err = goCmd(root, "build", "./build/docs")
	if err == nil || !strings.Contains(text, "build constraints exclude all Go files") {
		t.Fatalf("explicit build of package documentation: err=%v\n%s", err, text)
	}
}

func TestGoVerifySkipsFilesOutsideTheBuildContext(t *testing.T) {
	clearGoFlags(t)
	if runtime.GOOS == "ios" {
		t.Skip("the fixture's excluded files match GOOS=ios")
	}
	root := writeBuildContextModule(t)
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{
		"build/ios/app_options_default.go",
		"build/ios/main_ios.go",
		"build/ios/scripts/deps/install_deps.go",
	}, t.TempDir())
	if !skip || got != "" || reason != taskVerifyOutsideBuildContextReason {
		t.Fatalf("got=%q skip=%v reason=%q", got, skip, reason)
	}
}

func TestGoVerifyCgoOnlyPackageFollowsCgoEnabled(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":       "module example.com/app\n\ngo 1.25\n",
		"pure/pure.go": "package pure\n\nfunc N() int { return 1 }\n",
		"cgoonly/p.go": "package cgoonly\n\nimport \"C\"\n\nfunc F() {}\n",
		"mixed/lib.go": "package mixed\n\nfunc N() int { return 1 }\n",
		"mixed/cgo.go": "package mixed\n\nimport \"C\"\n\nfunc Cgo() {}\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{
		"pure/pure.go", "cgoonly/p.go", "mixed/lib.go", "mixed/cgo.go",
	}, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	vet := []string{"./mixed", "./pure"}
	var want string
	cgo := verifyToolchainCgoEnabled(t)
	if cgo {
		vet = []string{"./cgoonly", "./mixed", "./pure"}
		want = goModuleCommand(".", "build", []string{"./cgoonly", "./mixed"}) + " && "
	}
	want += "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", vet) +
		" && echo " + verifyVetOKMarker
	if got != want {
		t.Fatalf("cgo enabled=%v\ncommand =\n%s\nwant\n%s", cgo, got, want)
	}
}

// TestGoVerifyFollowsTheGoCommandTags is the hole ImportDir cannot see.
// This process's build.Default ignores GOFLAGS, so it keeps //go:build !extra
// and drops //go:build extra. The verify command runs the user's go, which
// applies GOFLAGS, and naming the excluded directory fails with
// "build constraints exclude all Go files".
func TestGoVerifyFollowsTheGoCommandTags(t *testing.T) {
	// The verify environment freezes the first MSVC snapshot, including
	// GOFLAGS. Other tests in this process clear GOFLAGS before that
	// snapshot, so this check runs in a fresh process that starts with
	// the tag already set.
	if os.Getenv("MACLAW_VERIFY_TAG_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestGoVerifyFollowsTheGoCommandTags$", "-test.count", "1")
		cmd.Env = append(os.Environ(),
			"MACLAW_VERIFY_TAG_CHILD=1",
			"GOFLAGS=-tags=extra",
			"GOTOOLCHAIN=local",
			"GOPROXY=off",
			"GOSUMDB=off",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tagged go: %v\n%s", err, out)
		}
		return
	}
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":         "module example.com/app\n\ngo 1.25\n",
		"plain/ok.go":    "package plain\n\nfunc N() int { return 1 }\n",
		"offtag/only.go": "//go:build !extra\n\npackage offtag\n\nfunc N() int { return 1 }\n",
		"ontag/only.go":  "//go:build extra\n\npackage ontag\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{
		"offtag/only.go", "ontag/only.go", "plain/ok.go",
	}, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./ontag", "./plain"}) +
		" && echo " + verifyVetOKMarker
	if got != want {
		t.Fatalf("command =\n%s\nwant\n%s", got, want)
	}
	off, err := build.Default.ImportDir(filepath.Join(root, "offtag"), 0)
	if err != nil || off == nil || len(off.GoFiles) == 0 {
		t.Fatalf("process build context still includes offtag: err=%v", err)
	}
	_, err = build.Default.ImportDir(filepath.Join(root, "ontag"), 0)
	var noGo *build.NoGoError
	if !errors.As(err, &noGo) {
		t.Fatalf("process build context should exclude ontag: %v", err)
	}
	if text, err := goCmdKeepFlags(root, "vet", "./ontag", "./plain"); err != nil {
		t.Fatalf("go vet of the selected packages: %v\n%s", err, text)
	}
	text, err := goCmdKeepFlags(root, "vet", "./offtag")
	if err == nil || !strings.Contains(text, "build constraints exclude all Go files") {
		t.Fatalf("go vet ./offtag: err=%v\n%s", err, text)
	}
}

func TestGoListPackageContextKeepsRealPackages(t *testing.T) {
	ctx, ok := goListPackageContext(goListPackageJSON{
		Dir: "x", Name: "p", GoFiles: []string{"p.go"},
		Error: &goListErrorJSON{Err: "p.go:1:1: expected declaration"},
	})
	if !ok || !ctx.judged || !ctx.included || ctx.main || ctx.needsBuild {
		t.Fatalf("parse error must stay named: %+v ok=%v", ctx, ok)
	}
	ctx, ok = goListPackageContext(goListPackageJSON{
		Dir: "x", Name: "main", GoFiles: []string{"main.go"},
	})
	if !ok || !ctx.included || !ctx.main || ctx.needsBuild {
		t.Fatalf("pure main: %+v ok=%v", ctx, ok)
	}
	ctx, ok = goListPackageContext(goListPackageJSON{
		Dir: "x", Name: "p", TestGoFiles: []string{"p_test.go"},
		Error: &goListErrorJSON{Err: "no non-test Go files in x"},
	})
	if !ok || !ctx.included || ctx.main || ctx.needsBuild {
		t.Fatalf("test-only package must stay vetted: %+v ok=%v", ctx, ok)
	}
	ctx, ok = goListPackageContext(goListPackageJSON{
		Dir:   "x",
		Error: &goListErrorJSON{Err: "build constraints exclude all Go files in x"},
	})
	if !ok || !ctx.judged || ctx.included {
		t.Fatalf("constraint load must be omitted: %+v ok=%v", ctx, ok)
	}
	ctx, ok = goListPackageContext(goListPackageJSON{
		Dir: "x", Name: "p", GoFiles: []string{"p.go"},
		Error: &goListErrorJSON{Err: "missing go.sum entry for module providing package example.com/missing: build constraints exclude all Go files in x"},
	})
	if !ok || !ctx.judged || !ctx.included || ctx.main || ctx.needsBuild {
		t.Fatalf("source files keep the package when the error quotes an omission: %+v ok=%v", ctx, ok)
	}
	if _, ok = goListPackageContext(goListPackageJSON{
		Error: &goListErrorJSON{Err: "stat x: directory not found"},
	}); ok {
		t.Fatal("a directory the list could not find must stay unjudged")
	}
	if _, ok = goListPackageContext(goListPackageJSON{
		Error: &goListErrorJSON{Err: "cannot find module providing package example.com/missing"},
	}); ok {
		t.Fatal("a module lookup error with no sources must stay unjudged")
	}
	if goListLoadOmits("no Go files in x") != true || goListLoadOmits("no non-test Go files in x") {
		t.Fatal("empty and test-only load errors were classified alike")
	}
}

func TestGoListMatchesTheArgumentBeforeTheDirectory(t *testing.T) {
	mod := t.TempDir()
	abs := filepath.Join(mod, "plain")
	got := goListMatchReqs(mod, []goListTouched{{pkg: "./plain", abs: abs}}, []goListPackageJSON{{
		Match:   []string{"./plain"},
		Dir:     filepath.Join(mod, "other"),
		Name:    "plain",
		GoFiles: []string{"ok.go"},
	}})
	ctx, ok := got[abs]
	if !ok || !ctx.included || ctx.needsBuild {
		t.Fatalf("Match names the package we asked: %+v", got)
	}
	got = goListMatchReqs(mod, []goListTouched{{pkg: "./plain", abs: abs}}, []goListPackageJSON{{
		Dir:     "plain",
		Name:    "plain",
		GoFiles: []string{"ok.go"},
	}})
	ctx, ok = got[abs]
	if !ok || !ctx.included {
		t.Fatalf("a relative Dir is joined with the module: %+v", got)
	}
}

func TestGoListFlagRejectionIsNotAPackageOmission(t *testing.T) {
	if !goListFlagRejected("flag provided but not defined: -json") {
		t.Fatal("a field list the go binary does not accept must be retried")
	}
	if !goListFlagRejected("invalid boolean value \"Dir\" for -json: strconv.ParseBool") {
		t.Fatal("a boolean -json flag must be retried as a full document")
	}
	if goListFlagRejected("build constraints exclude all Go files in x") {
		t.Fatal("a package load error must stay a package judgment")
	}
}

func TestGoVerifyReusesAListJudgment(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	file := filepath.Join(root, "plain", "ok.go")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("package plain\n\nfunc N() int { return 1 }\n")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, body, 0o644); err != nil {
		t.Fatal(err)
	}
	files := []string{"plain/ok.go"}
	before := goListSpawnCount()
	for i := 0; i < 2; i++ {
		if _, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir()); skip {
			t.Fatal(reason)
		}
	}
	if got := goListSpawnCount() - before; got != 1 {
		t.Fatalf("an unchanged package asked go list %d times", got)
	}
	if err := os.WriteFile(file, []byte("package plain\n\nfunc N() int { return 22 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir()); skip {
		t.Fatal(reason)
	}
	if got := goListSpawnCount() - before; got != 2 {
		t.Fatalf("editing the package should ask go list again, asked %d times", got)
	}
}

// TestGoVerifySameSizeRewriteAsksAgain is a retag that keeps the file's
// size and modification time. The remembered judgment has to follow the
// bytes `go list` reads. A size-and-mtime stamp keeps the old package and
// the next vet names a directory the tags now exclude.
func TestGoVerifySameSizeRewriteAsksAgain(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	file := filepath.Join(root, "plain", "ok.go")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := []byte("package plain\n\nfunc N() int { return 1 }\n")
	excluded := []byte("//go:build ignore\n\npackage plain\n\nfunc N() int { return 1 }\n")
	if len(excluded) <= len(body)+3 {
		t.Fatalf("fixture lengths %d %d", len(body), len(excluded))
	}
	pad := len(excluded) - len(body)
	comment := make([]byte, pad)
	comment[0], comment[1], comment[pad-1] = '/', '/', '\n'
	for i := 2; i < pad-1; i++ {
		comment[i] = ' '
	}
	included := append(comment, body...)
	if len(included) != len(excluded) {
		t.Fatalf("sizes %d %d", len(included), len(excluded))
	}
	if err := os.WriteFile(file, included, 0o644); err != nil {
		t.Fatal(err)
	}
	files := []string{"plain/ok.go"}
	before := goListSpawnCount()
	if _, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir()); skip {
		t.Fatal(reason)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, excluded, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("size or mtime moved: %d/%d %v/%v", info.Size(), after.Size(), info.ModTime(), after.ModTime())
	}
	_, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir())
	if !skip || reason != taskVerifyOutsideBuildContextReason {
		t.Fatalf("same-size retag skip=%v reason=%q", skip, reason)
	}
	if got := goListSpawnCount() - before; got != 2 {
		t.Fatalf("same-size retag asked go list %d times", got)
	}
}

// TestGoVerifyListDoesNotResolveImports is the stall that used to answer
// from this process's build context. That context ignores GOFLAGS, so a
// timed-out list would drop //go:build extra and keep //go:build !extra.
// The list must answer from the directory, even when an import has no
// module and the proxy never responds.
func TestGoVerifyListDoesNotResolveImports(t *testing.T) {
	if os.Getenv("MACLAW_VERIFY_IMPORT_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestGoVerifyListDoesNotResolveImports$", "-test.count", "1")
		cmd.Env = append(os.Environ(),
			"MACLAW_VERIFY_IMPORT_CHILD=1",
			"GOFLAGS=-tags=extra",
			"GOTOOLCHAIN=local",
			"GOSUMDB=off",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("import list: %v\n%s", err, out)
		}
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var heldMu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			heldMu.Lock()
			held = append(held, conn)
			heldMu.Unlock()
		}
	}()
	// The verify environment freezes on its first read. Point the proxy at
	// the hanging listener before that read.
	t.Setenv("GOPROXY", "http://"+ln.Addr().String())
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "-tags=extra")
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":         "module example.com/app\n\ngo 1.25\n\nrequire example.com/missing v1.2.3\n",
		"plain/ok.go":    "package plain\n\nimport \"example.com/missing\"\n\nfunc N() int { return 1 }\n",
		"offtag/only.go": "//go:build !extra\n\npackage offtag\n\nfunc N() int { return 1 }\n",
		"ontag/only.go":  "//go:build extra\n\npackage ontag\n\nimport \"example.com/missing\"\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{
		"offtag/only.go", "ontag/only.go", "plain/ok.go",
	}, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./ontag", "./plain"}) +
		" && echo " + verifyVetOKMarker
	if got != want {
		t.Fatalf("command =\n%s\nwant\n%s", got, want)
	}
	_, err = build.Default.ImportDir(filepath.Join(root, "ontag"), 0)
	var noGo *build.NoGoError
	if !errors.As(err, &noGo) {
		t.Fatalf("process build context should exclude ontag: %v", err)
	}
}

// TestGoVerifyListFollowsTheGoEnvFile is the cache hole behind `go env -w`.
// The process environment can leave GOFLAGS empty while the user env file
// carries the tags. The remembered judgment is keyed by the environment
// the verify go itself reports for the module. Rewriting that file changes
// the report, so the next gate asks again instead of naming a directory
// the new tags exclude.
func TestGoVerifyListFollowsTheGoEnvFile(t *testing.T) {
	if os.Getenv("MACLAW_VERIFY_GOENV_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestGoVerifyListFollowsTheGoEnvFile$", "-test.count", "1")
		cmd.Env = append(os.Environ(),
			"MACLAW_VERIFY_GOENV_CHILD=1",
			"GOTOOLCHAIN=local",
			"GOPROXY=off",
			"GOSUMDB=off",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go env file: %v\n%s", err, out)
		}
		return
	}
	envFile := filepath.Join(t.TempDir(), "goenv")
	if err := os.WriteFile(envFile, []byte("GOFLAGS=-tags=extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Freeze happens on the first verify read. The file has to be in place
	// before that, and an empty process GOFLAGS must not hide it.
	t.Setenv("GOENV", envFile)
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":         "module example.com/app\n\ngo 1.25\n",
		"plain/ok.go":    "package plain\n\nfunc N() int { return 1 }\n",
		"offtag/only.go": "//go:build !extra\n\npackage offtag\n\nfunc N() int { return 1 }\n",
		"ontag/only.go":  "//go:build extra\n\npackage ontag\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := []string{"offtag/only.go", "ontag/only.go", "plain/ok.go"}
	withTags := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./ontag", "./plain"}) +
		" && echo " + verifyVetOKMarker
	withoutTags := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./offtag", "./plain"}) +
		" && echo " + verifyVetOKMarker
	before := goListSpawnCount()
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	if got != withTags {
		t.Fatalf("command =\n%s\nwant\n%s", got, withTags)
	}
	got, skip, reason = scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	if got != withTags {
		t.Fatalf("second command =\n%s\nwant\n%s", got, withTags)
	}
	if spawned := goListSpawnCount() - before; spawned != 1 {
		t.Fatalf("unchanged go env file asked go list %d times", spawned)
	}
	_, err := build.Default.ImportDir(filepath.Join(root, "ontag"), 0)
	var noGo *build.NoGoError
	if !errors.As(err, &noGo) {
		t.Fatalf("process build context should exclude ontag: %v", err)
	}
	if err := os.WriteFile(envFile, []byte("GOFLAGS=\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, skip, reason = scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, t.TempDir())
	if skip {
		t.Fatal(reason)
	}
	if got != withoutTags {
		t.Fatalf("command after go env change =\n%s\nwant\n%s", got, withoutTags)
	}
	if spawned := goListSpawnCount() - before; spawned != 2 {
		t.Fatalf("changed go env file asked go list %d times", spawned)
	}
}

func TestGoVerifyExcludedAssemblyDoesNotForceBuild(t *testing.T) {
	clearGoFlags(t)
	if runtime.GOOS == "ios" {
		t.Skip("ios is in this build context, so skip_ios.s is a real source")
	}
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":     "module example.com/app\n\ngo 1.25\n",
		"asm/lib.go": "package asm\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := t.TempDir()
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./asm"}) +
		" && echo " + verifyVetOKMarker
	for _, files := range [][]string{
		{"asm/skip_ios.s", "asm/lib.go"},
		{"asm/lib.go", "asm/skip_ios.s"},
	} {
		got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, out)
		if skip || reason != "" || got != want {
			t.Fatalf("files %v skip=%v reason=%q\ncmd=%s\nwant=%s", files, skip, reason, got, want)
		}
	}
}

func TestGoVerifyOmitsDirectoriesTheWildcardSkips(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                 "module example.com/app\n\ngo 1.25\n",
		"pkg/ok.go":              "package pkg\n\nfunc N() int { return 1 }\n",
		"pkg/testdata.go":        "package pkg\n\nfunc T() int { return 1 }\n",
		"pkg/testdata/broken.go": "package broken\n\nfunc Bad( { }\n",
		"vendor/mine.go":         "package vendor\n\nfunc M() int { return 1 }\n",
		"vendor/third/v.go":      "package third\n\nfunc V() int { return 1 }\n",
		"_hidden/h.go":           "package hidden\n\nfunc H() int { return 1 }\n",
		".hidden/h.go":           "package hidden\n\nfunc H() int { return 1 }\n",
	}
	var task []string
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if name != "go.mod" {
			task = append(task, name)
		}
	}
	out := t.TempDir()
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, task, out)
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./pkg", "./vendor"}) +
		" && echo " + verifyVetOKMarker
	if skip || reason != "" || got != want {
		t.Fatalf("skip=%v reason=%q\ncmd=%s\nwant=%s", skip, reason, got, want)
	}
	listed := goListDirs(t, root)
	for _, rel := range []string{"pkg", "vendor"} {
		if !listed[filepath.Join(root, rel)] {
			t.Fatalf("go list ./... omitted %s: %v", rel, listed)
		}
	}
	for _, rel := range []string{filepath.Join("pkg", "testdata"), filepath.Join("vendor", "third"), "_hidden", ".hidden"} {
		if listed[filepath.Join(root, rel)] {
			t.Fatalf("go list ./... included %s", rel)
		}
	}
	if text, err := goCmd(root, "vet", "./pkg/testdata"); err == nil {
		t.Fatalf("naming the skipped testdata package succeeded:\n%s", text)
	}
}

func TestGoVerifyMissingHeaderDoesNotForceBuild(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":     "module example.com/app\n\ngo 1.25\n",
		"asm/lib.go": "package asm\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := t.TempDir()
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./asm"}) +
		" && echo " + verifyVetOKMarker
	for _, files := range [][]string{
		{"asm/missing.h", "asm/lib.go"},
		{"asm/lib.go", "asm/missing.h"},
	} {
		got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, out)
		if skip || reason != "" || got != want {
			t.Fatalf("files %v skip=%v reason=%q\ncmd=%s\nwant=%s", files, skip, reason, got, want)
		}
	}
}

func TestGoVerifyOmitsGoModIgnore(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.25\n\n" +
			"// ignore keep\n\n" +
			"ignore fo\n\n" +
			"ignore (\n\t./skiprel\n\tnamed\n)\n",
		"keep/ok.go":        "package keep\n\nfunc N() int { return 1 }\n",
		"foo/ok.go":         "package foo\n\nfunc N() int { return 1 }\n",
		"pkg/skiprel/ok.go": "package skiprel\n\nfunc N() int { return 1 }\n",
		"skiprel/bad.go":    "package bad\n\nfunc Bad( { }\n",
		"pkg/named/bad.go":  "package bad\n\nfunc Bad( { }\n",
		"fo/bad.go":         "package bad\n\nfunc Bad( { }\n",
	}
	var task []string
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if name != "go.mod" {
			task = append(task, name)
		}
	}
	out := t.TempDir()
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, task, out)
	want := "echo " + verifyBuildOKMarker +
		" && " + goModuleCommand(".", "vet", []string{"./foo", "./keep", "./pkg/skiprel"}) +
		" && echo " + verifyVetOKMarker
	if skip || reason != "" || got != want {
		t.Fatalf("skip=%v reason=%q\ncmd=%s\nwant=%s", skip, reason, got, want)
	}
	only, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{"skiprel/bad.go"}, out)
	if !skip || only != "" || reason != taskVerifyOutsideBuildContextReason {
		t.Fatalf("ignored-only skip=%v reason=%q cmd=%s", skip, reason, only)
	}
	listed := goListDirs(t, root)
	for _, rel := range []string{"foo", "keep", filepath.Join("pkg", "skiprel")} {
		if !listed[filepath.Join(root, rel)] {
			t.Fatalf("go list ./... omitted %s: %v", rel, listed)
		}
	}
	for _, rel := range []string{"skiprel", filepath.Join("pkg", "named"), "fo"} {
		if listed[filepath.Join(root, rel)] {
			t.Fatalf("go list ./... included %s", rel)
		}
	}
	if text, err := goCmd(root, "vet", "./skiprel"); err == nil {
		t.Fatalf("naming the ignored package succeeded:\n%s", text)
	}
}

func TestGoVerifyFortranFileForcesBuild(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":        "module example.com/app\n\ngo 1.25\n",
		"ff/lib.go":     "package ff\n\nfunc N() int { return 1 }\n",
		"ff/n.f90":      "! n\n",
		"docs/only.hpp": "/* not a go package */\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{"ff/n.f90"}, t.TempDir())
	if skip || reason != "" || !strings.Contains(got, "go build ./ff") || strings.Contains(got, "-o") {
		t.Fatalf("fortran skip=%v reason=%q cmd=%s", skip, reason, got)
	}
	only, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, []string{"docs/only.hpp"}, t.TempDir())
	if !skip || only != "" || reason != taskVerifyNoRelatedGoReason {
		t.Fatalf("lone header skip=%v reason=%q cmd=%s", skip, reason, only)
	}
}

func TestGoVerifyMissingAssemblyForcesBuildInEitherOrder(t *testing.T) {
	clearGoFlags(t)
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":     "module example.com/app\n\ngo 1.25\n",
		"asm/lib.go": "package asm\n\nfunc N() int { return 1 }\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := t.TempDir()
	for _, files := range [][]string{
		{"asm/skip.s", "asm/lib.go"},
		{"asm/lib.go", "asm/skip.s"},
	} {
		got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), root, files, out)
		if skip || strings.Contains(got, "-o") || !strings.Contains(got, "go build ./asm") {
			t.Fatalf("files %v skip=%v reason=%q cmd=%s", files, skip, reason, got)
		}
	}
}

func TestGoVerifyMissingTreeStillNamesThePackage(t *testing.T) {
	clearGoFlags(t)
	missing := filepath.Join(t.TempDir(), "remote-only")
	out := "/tmp/maclaw-verify"
	got, skip, reason := scopeGoVerifyToTaskAt(goVerifyCommand(), missing, []string{
		"build/ios/main_ios.go",
	}, out)
	if skip || reason != "" || !strings.Contains(got, "go build ./build/ios") || !strings.Contains(got, "go vet ./build/ios") {
		t.Fatalf("missing tree cmd=%q skip=%v reason=%q", got, skip, reason)
	}
}

func TestGoVerifyConstraintLoadErrorStaysAFailure(t *testing.T) {
	root := t.TempDir()
	output := "[stderr] package guitest/build/ios: build constraints exclude all Go files in E:\\testprj\\gui-test\\build\\ios\ncommand exited with code 1\n"
	if historicalGoVerifyOnly(output, root, []string{"build/ios/main_ios.go"}) {
		t.Fatal("a package the toolchain refused to load was treated as a historical nit")
	}
	if !goVerifyHasUnscopedFailure(normalizeGoVerifyOutput(output)) {
		t.Fatal("the load error was not classified as a toolchain failure")
	}
}

func writeBuildContextModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                  "module example.com/app\n\ngo 1.25\n",
		"main.go":                 "package main\n\nfunc main() {}\n",
		"internal/lib.go":         "package lib\n\nfunc N() int { return 1 }\n",
		"internal/service/svc.go": "package service\n\nfunc S() int { return 1 }\n",
		"build/host/fallback.go":  "//go:build !ios\n\npackage hostlib\n\nfunc F() int { return 1 }\n",
		// An excluded package-main file with cgo must not make this directory
		// a main package, and must not force a cgo build.
		"build/host/main_ios.go":           "//go:build ios\n\npackage main\n\nimport \"C\"\n\nfunc main() {}\n",
		"build/host/skip_ios.s":            "",
		"build/ios/app_options_default.go": "//go:build ignore\n\npackage main\n\nfunc modify() {}\n",
		"build/ios/doc.go":                 "//go:build ignore\n\npackage main\n",
		"build/ios/stub_ios.go":            "package main\n\nfunc stub() {}\n",
		"build/ios/main_ios.go":            "//go:build ios\n\npackage main\n\nimport \"C\"\n\nfunc main() {}\n",
		// The build line sits under a comment block, the same shape as the
		// wails install_deps.go scaffold.
		"build/ios/scripts/deps/install_deps.go": "" +
			"// install_deps.go checks tools.\n" +
			"//\n" +
			"// Usage:\n" +
			"//   go run install_deps.go\n" +
			"//go:build ignore\n" +
			"\n" +
			"package main\n" +
			"\n" +
			"func main() {}\n",
		// package documentation is ignored by the go tool even though the
		// file matches MatchFile. Naming it fails the same way build/ios does.
		"build/docs/doc.go": "package documentation\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func goListDirs(t *testing.T, root string) map[string]bool {
	t.Helper()
	text, err := goCmd(root, "list", "-f", "{{.Dir}}", "./...")
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, text)
	}
	out := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out[filepath.Clean(line)] = true
	}
	return out
}

func clearGoFlags(t *testing.T) {
	t.Helper()
	// An ambient GOFLAGS would make the selector follow the user's go and
	// disagree with these fixtures, which are written for the default tags.
	t.Setenv("GOFLAGS", "")
}

// verifyToolchainCgoEnabled is the CGO_ENABLED the verify command's go sees.
// The selector follows that go, not this process's build.Default.
func verifyToolchainCgoEnabled(t *testing.T) bool {
	t.Helper()
	env := codingCommandEnv()
	bin := lookupGoBinary(env)
	if bin == "" {
		return build.Default.CgoEnabled
	}
	cmd := exec.Command(bin, "env", "CGO_ENABLED")
	cmd.Env = env
	hideCommandWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return build.Default.CgoEnabled
	}
	return strings.TrimSpace(string(out)) == "1"
}

func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cgo := "0"
	if build.Default.CgoEnabled {
		cgo = "1"
	}
	cmd.Env = append(os.Environ(),
		"GOTOOLCHAIN=local",
		"GOFLAGS=",
		"GOPROXY=off",
		"GOSUMDB=off",
		"CGO_ENABLED="+cgo,
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// goCmdKeepFlags is goCmd without clearing GOFLAGS, so it matches a selector
// that was asked to follow the test's tags.
func goCmdKeepFlags(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOTOOLCHAIN=local",
		"GOPROXY=off",
		"GOSUMDB=off",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
