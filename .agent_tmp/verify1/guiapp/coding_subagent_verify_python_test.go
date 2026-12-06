package guiapp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPythonVerifyCommandSelectsRoots(t *testing.T) {
	src := pythonVerifyDriverSource()
	for _, banned := range []string{`"`, "$", "\\", "`", "*", "listdir", "scandir", "iterdir", "getcwd"} {
		if strings.Contains(src, banned) {
			t.Fatalf("driver source contains %q; the shell wrapper or the Windows inspect rewrite would break it", banned)
		}
	}
	for _, name := range pythonVerifySkipNames() {
		if !pythonVerifySkipDir(name) {
			t.Fatalf("Go skip list does not include %s", name)
		}
		if !strings.Contains(src, "'"+name+"'") {
			t.Fatalf("driver source does not include %s", name)
		}
	}
	if pythonVerifySkipDir("env.py") || pythonVerifySkipDir("src") || pythonVerifySkipDir("build.py") {
		t.Fatal("skip rule also rejects source names")
	}
	if !pythonVerifySkipDir(".venv") || !pythonVerifySkipDir("foo.egg-info") {
		t.Fatal("dot and egg-info directories must be skipped")
	}
	if !strings.Contains(src, "endswith('.egg-info')") || !strings.Contains(src, "n[:1]!='.'") {
		t.Fatal("driver lost the dot or egg-info rule")
	}
	if !strings.Contains(src, "reconfigure(encoding='utf-8',errors='replace')") {
		t.Fatal("driver does not force utf-8 output")
	}

	if got := quotePythonVerifyArg("./src"); got != "./src" {
		t.Fatalf("safe root quoted: %s", got)
	}
	if pythonVerifyArgSafe("./a*.py") || quotePythonVerifyArg("./a*.py") == "./a*.py" {
		t.Fatal("a literal star was left for the shell to expand")
	}
	if got, want := quotePythonVerifyArg("./my pkg"), "'./my pkg'"; got != want {
		t.Fatalf("spaced root = %s, want %s", got, want)
	}
	apostrophe := quotePythonVerifyArg("./o'reilly")
	if runtime.GOOS == "windows" {
		if apostrophe != "'./o''reilly'" {
			t.Fatalf("windows apostrophe = %s", apostrophe)
		}
	} else if apostrophe != `'./o'\''reilly'` {
		t.Fatalf("posix apostrophe = %s", apostrophe)
	}

	remote := pythonRemoteVerifyCommand()
	if !strings.HasPrefix(remote, `python3 -c "`) || strings.Contains(remote, "|| true") || strings.Contains(remote, "*") {
		t.Fatalf("remote command = %s", remote)
	}
	if prepareRemoteStepVerifyCommand(remote) != remote {
		t.Fatal("remote driver was rewritten")
	}
	if !pythonVerifyDriverIsCommand(remote) || !isSubAgentVerificationCommand(remote) || !subAgentVerificationAllowsSilentSuccess(remote) {
		t.Fatal("remote driver is not recognized as a quiet compile check")
	}
	if pythonVerifyDriverIsCommand(`python -c "print(1)"`) || isSubAgentVerificationCommand(`python -c "print(1)"`) {
		t.Fatal("an ordinary python -c script counted as the host checker")
	}
	if pythonVerifyDriverIsCommand(remote+" || true") || isSubAgentVerificationCommand(remote+" || true") {
		t.Fatal("a forced-success wrapper counted as the host checker")
	}
	if _, ok := adaptWindowsPythonInspectCommand(remote); ok {
		t.Fatal("remote driver was rewritten into a directory listing")
	}

	compound := "python -m compileall -q ./src && python -m pytest"
	if got := prepareLocalStepVerifyCommand(compound); got != compound {
		t.Fatalf("compound command rewritten: %s", got)
	}
	semi := "python -m compileall -q ./src; python -m pytest"
	if got := prepareLocalStepVerifyCommand(semi); got != semi {
		t.Fatalf("semicolon compound rewritten: %s", got)
	}
	quotedOp := "python -m compileall -q " + quotePythonVerifyArg("./a&&b")
	if got := prepareLocalStepVerifyCommand(quotedOp); got == quotedOp || !pythonVerifyDriverIsCommand(got) {
		t.Fatalf("quoted operator kept compileall: %s", got)
	}

	t.Run("manifest owns the decision", func(t *testing.T) {
		dir := t.TempDir()
		writePythonVerifyFile(t, filepath.Join(dir, "pyproject.toml"), "[project]\nname = \"demo\"\n")
		writePythonVerifyFile(t, filepath.Join(dir, "Makefile"), "check:\n\ttrue\n")
		if got := detectProjectVerifyCommandFor(dir, false); got != "" {
			t.Fatalf("python manifest with no sources fell through: %s", got)
		}
	})
	t.Run("requirements still wins over make", func(t *testing.T) {
		dir := t.TempDir()
		writePythonVerifyFile(t, filepath.Join(dir, "requirements.txt"), "flask\n")
		writePythonVerifyFile(t, filepath.Join(dir, "app.py"), "VALUE = 1\n")
		writePythonVerifyFile(t, filepath.Join(dir, "Makefile"), "check:\n\ttrue\n")
		got := detectProjectVerifyCommandFor(dir, false)
		if !strings.Contains(got, " -m compileall -q ") || !strings.Contains(got, "./app.py") || strings.Contains(got, "make ") {
			t.Fatalf("requirements project = %s", got)
		}
	})
	t.Run("makefile remains for a non python tree", func(t *testing.T) {
		dir := t.TempDir()
		writePythonVerifyFile(t, filepath.Join(dir, "Makefile"), "check:\n\ttrue\n")
		if got := detectProjectVerifyCommandFor(dir, false); !strings.HasPrefix(got, "make ") {
			t.Fatalf("makefile = %s", got)
		}
		if got := detectProjectVerifyCommandFor(dir, true); got != "" {
			t.Fatalf("windows makefile = %s", got)
		}
	})
	t.Run("go and node outrank python", func(t *testing.T) {
		dir := t.TempDir()
		writePythonVerifyFile(t, filepath.Join(dir, "go.mod"), "module example\n")
		writePythonVerifyFile(t, filepath.Join(dir, "pyproject.toml"), "[project]\nname = \"demo\"\n")
		writePythonVerifyFile(t, filepath.Join(dir, "app.py"), "VALUE = 1\n")
		if got := detectProjectVerifyCommand(dir); got != goVerifyCommand() {
			t.Fatalf("go project = %s", got)
		}
		node := t.TempDir()
		writePythonVerifyFile(t, filepath.Join(node, "package.json"), `{"scripts":{"build":"tsc"}}`)
		writePythonVerifyFile(t, filepath.Join(node, "pyproject.toml"), "[project]\nname = \"demo\"\n")
		writePythonVerifyFile(t, filepath.Join(node, "app.py"), "VALUE = 1\n")
		if got := detectProjectVerifyCommand(node); got != "npm run build" {
			t.Fatalf("node project = %s", got)
		}
	})
}

func TestPythonVerifyCommandCompilesTheSourceTree(t *testing.T) {
	dir := t.TempDir()
	writePythonVerifyFile(t, filepath.Join(dir, "pyproject.toml"), "[project]\nname = \"plugin-demo\"\n")
	writePythonVerifyFile(t, filepath.Join(dir, "src", "plugin_demo", "__init__.py"), "VALUE = 1\n")
	writePythonVerifyFile(t, filepath.Join(dir, "src", "plugin_demo", "api.py"), "def ok():\n    return 1\n")
	writePythonVerifyFile(t, filepath.Join(dir, "helper.py"), "VALUE = 2\n")
	writePythonVerifyFile(t, filepath.Join(dir, "env.py"), "VALUE = 3\n")
	writePythonVerifyFile(t, filepath.Join(dir, "my pkg", "mod.py"), "VALUE = 4\n")
	// Valid syntax that exits if it is executed. The working directory is on
	// sys.path, so importing this module name, or exec'ing the compiled code,
	// would end the checker before it reports a later syntax error.
	writePythonVerifyFile(t, filepath.Join(dir, "tempfile.py"), "raise SystemExit(9)\n")
	// Dependency trees are not project source, including one nested inside a
	// real package directory. compileall would still walk that nested tree.
	writePythonVerifyFile(t, filepath.Join(dir, ".venv", "Lib", "bad.py"), "def bad(:\n")
	writePythonVerifyFile(t, filepath.Join(dir, "venv", "bad.py"), "def bad(:\n")
	writePythonVerifyFile(t, filepath.Join(dir, "env", "bad.py"), "def bad(:\n")
	writePythonVerifyFile(t, filepath.Join(dir, "build", "gen.py"), "def bad(:\n")
	writePythonVerifyFile(t, filepath.Join(dir, "src", "venv", "bad.py"), "def bad(:\n")
	writePythonVerifyFile(t, filepath.Join(dir, "src", "node_modules", "bad.py"), "def bad(:\n")
	// A top-level dot file is not one of the recorded roots. compileall of
	// those roots never sees it, so a syntax error here must not fail the gate.
	writePythonVerifyFile(t, filepath.Join(dir, ".hidden.py"), "def bad(:\n")

	cmd := pythonVerifyCommand(dir)
	if strings.Contains(cmd, "*") || strings.Contains(cmd, "|| true") || !strings.Contains(cmd, " -m compileall -q ") {
		t.Fatalf("verify command = %q, want compileall without a shell glob or a forced success", cmd)
	}
	for _, unwanted := range []string{".venv", "/venv", "node_modules", "PYTHONPYCACHEPREFIX", "$env:"} {
		if strings.Contains(cmd, unwanted) {
			t.Fatalf("verify command names a dependency or a temp path: %s", cmd)
		}
	}
	for _, want := range []string{"./src", "./helper.py", "./env.py", quotePythonVerifyArg("./my pkg")} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("verify command = %s, want %s", cmd, want)
		}
	}
	if strings.Contains(cmd, ".hidden") {
		t.Fatalf("dotfile was recorded as a root: %s", cmd)
	}
	if got := detectProjectVerifyCommand(dir); got != cmd {
		t.Fatalf("detectProjectVerifyCommand = %q, want %q", got, cmd)
	}
	prepared := prepareLocalStepVerifyCommand(cmd)
	if prepared == cmd || strings.Contains(prepared, "pycache_prefix") || strings.Contains(prepared, "compileall") || !strings.Contains(prepared, "compile(") {
		t.Fatalf("executed command = %s", prepared)
	}
	if again := prepareLocalStepVerifyCommand(prepared); again != prepared {
		t.Fatal("preparing the driver changed it")
	}
	if _, ok := adaptWindowsPythonInspectCommand(prepared); ok {
		t.Fatal("executed command was rewritten into a directory listing")
	}
	if !pythonVerifyDriverIsCommand(prepared) || !isSubAgentVerificationCommand(prepared) || !subAgentVerificationAllowsSilentSuccess(prepared) {
		t.Fatal("executed driver is not recognized as a quiet compile check")
	}
	if isUnsafeSubAgentVerificationCommand(prepared) {
		t.Fatal("executed driver was classified as an unsafe verifier")
	}
	if got := normalizeSubAgentVerificationCommandForExecution(prepared); got != prepared {
		t.Fatalf("execution normalizer changed the driver: %s", got)
	}
	if msg := rejectDisallowedCodingBashCommand(prepared); msg != "" {
		t.Fatalf("post-loop bash guard rejected the driver: %s", msg)
	}
	if subAgentVerificationOutputLooksEmpty(CodingSubAgentCommandResult{Command: prepared, Succeeded: true, Summary: "(无输出)"}) {
		t.Fatal("a quiet driver pass looked like a run with no tests")
	}

	code, output := runPythonVerifyShell(t, dir, prepared)
	if code != 0 || strings.Contains(output, ".hidden.py") {
		t.Fatalf("valid src layout exited %d\n%s", code, output)
	}
	if strings.Contains(output, "*.py") || strings.Contains(output, "Invalid argument") {
		t.Fatalf("glob was still passed to the interpreter\n%s", output)
	}
	if pythonVerifyTreeHasCache(dir) {
		t.Fatal("verification wrote __pycache__ into the project")
	}

	writePythonVerifyFile(t, filepath.Join(dir, "src", "plugin_demo", "api.py"), "def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "api.py:") || !pythonVerifySyntaxCaretFollows(output, "def bad(:") {
		t.Fatalf("syntax error exited %d\n%s", code, output)
	}
	if pythonVerifyTreeHasCache(dir) {
		t.Fatal("failed verification wrote __pycache__ into the project")
	}

	writePythonVerifyFile(t, filepath.Join(dir, "src", "plugin_demo", "api.py"), "def ok():\n    return 1\n")
	// CPython reports an unknown encoding cookie as line 0, column -1.
	// Those numbers are not a location; the file name and the message are.
	writePythonVerifyFile(t, filepath.Join(dir, "coded.py"), "# coding: unknown\nVALUE = 1\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "coded.py") || !strings.Contains(output, "unknown encoding") || strings.Contains(output, ":-1") || strings.Contains(output, "coded.py:0") {
		t.Fatalf("encoding cookie exited %d\n%s", code, output)
	}
	writePythonVerifyFile(t, filepath.Join(dir, "coded.py"), "VALUE = 6\n")
	// The token sits past the first 240 characters. A window of that prefix
	// is valid code, so the caret would mark the wrong place.
	writePythonVerifyFile(t, filepath.Join(dir, "wide.py"), strings.Repeat("x", 300)+" def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "wide.py:") || !pythonVerifySyntaxCaretFollows(output, "def bad(:") {
		t.Fatalf("long line hid the token, exited %d\n%s", code, output)
	}
	writePythonVerifyFile(t, filepath.Join(dir, "wide.py"), "VALUE = 5\n")
	writePythonVerifyFile(t, filepath.Join(dir, "helper.py"), "def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "helper.py") {
		t.Fatalf("top-level module exited %d\n%s", code, output)
	}

	writePythonVerifyFile(t, filepath.Join(dir, "helper.py"), "VALUE = 2\n")
	writePythonVerifyFile(t, filepath.Join(dir, "env.py"), "def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "env.py") {
		t.Fatalf("env.py was skipped as a virtualenv directory, exited %d\n%s", code, output)
	}

	writePythonVerifyFile(t, filepath.Join(dir, "env.py"), "VALUE = 3\n")
	writePythonVerifyFile(t, filepath.Join(dir, "my pkg", "mod.py"), "def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, "mod.py") {
		t.Fatalf("spaced directory exited %d\n%s", code, output)
	}

	// A null byte fails that file and must not stop the walk. tempfile.py
	// stays in the tree: importing it, or executing the compiled code,
	// would exit 9 before either name is printed.
	writePythonVerifyFile(t, filepath.Join(dir, "my pkg", "mod.py"), "VALUE = 4\n")
	writePythonVerifyFile(t, filepath.Join(dir, "nulled.py"), "a\x00b\n")
	writePythonVerifyFile(t, filepath.Join(dir, "helper.py"), "def bad(:\n")
	// The host shell decodes native stdout as UTF-8. A GBK interpreter must
	// still name this file; otherwise the fix prompt cannot find it.
	writePythonVerifyFile(t, filepath.Join(dir, "中文.py"), "def bad(:\n")
	code, output = runPythonVerifyShellEnv(t, dir, prepared, []string{"PYTHONUTF8=0", "PYTHONIOENCODING=gbk"})
	if code == 0 || code == 9 || !strings.Contains(output, "nulled.py") || !strings.Contains(output, "helper.py") || !strings.Contains(output, "中文.py") {
		t.Fatalf("walk stopped after the first bad file, exited %d\n%s", code, output)
	}
	if pythonVerifyTreeHasCache(dir) {
		t.Fatal("verification wrote __pycache__ into the project")
	}

	// A dot module inside a recorded package directory is still source.
	writePythonVerifyFile(t, filepath.Join(dir, "src", ".kept.py"), "def bad(:\n")
	code, output = runPythonVerifyShell(t, dir, prepared)
	if code == 0 || !strings.Contains(output, ".kept.py") {
		t.Fatalf("package dot module was skipped, exited %d\n%s", code, output)
	}
}

// pythonVerifySyntaxCaretFollows reports that the source line is followed
// by a caret line. The caret is the column the fix prompt uses; the
// exception text alone does not carry it.
func pythonVerifySyntaxCaretFollows(output, line string) bool {
	idx := strings.Index(output, line)
	if idx < 0 {
		return false
	}
	rest := output[idx+len(line):]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return false
	}
	caret := rest[nl+1:]
	if end := strings.IndexByte(caret, '\n'); end >= 0 {
		caret = caret[:end]
	}
	caret = strings.TrimRight(caret, "\r")
	return caret != "" && strings.Trim(caret, " ") == "^"
}

func writePythonVerifyFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func pythonVerifyTreeHasCache(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		if ent.Name() == "__pycache__" || pythonVerifyTreeHasCache(filepath.Join(root, ent.Name())) {
			return true
		}
	}
	return false
}

// runPythonVerifyShell runs the gate command through the same shell the
// step gate uses, so a quote that PowerShell or bash would eat fails here.
func runPythonVerifyShell(t *testing.T, dir, command string) (int, string) {
	t.Helper()
	return runPythonVerifyShellEnv(t, dir, command, nil)
}

func runPythonVerifyShellEnv(t *testing.T, dir, command string, extraEnv []string) (int, string) {
	t.Helper()
	exe := pythonVerifyExecutable()
	if _, err := exec.LookPath(exe); err != nil {
		t.Skip("python not on PATH")
	}
	var name string
	var args []string
	if runtime.GOOS == "windows" {
		name, args = windowsCodingBashInvocation(command)
	} else {
		name = "bash"
		args = []string{"-c", command}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = mergePythonVerifyEnv(os.Environ(), extraEnv)
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("verify command timed out: %s", out)
	}
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("start verify command: %v\n%s", err, out)
		}
		code = exit.ExitCode()
	}
	return code, string(out)
}

// mergePythonVerifyEnv overrides interpreter switches. On Windows the first
// copy of a name wins, so a later PYTHONIOENCODING would not reach Python.
func mergePythonVerifyEnv(base, extra []string) []string {
	over := make(map[string]string, len(extra))
	order := make([]string, 0, len(extra))
	for _, entry := range extra {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		folded := strings.ToUpper(key)
		if _, seen := over[folded]; !seen {
			order = append(order, folded)
		}
		over[folded] = entry
	}
	out := make([]string, 0, len(base)+len(order))
	used := make(map[string]bool, len(over))
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		folded := strings.ToUpper(key)
		if repl, ok := over[folded]; ok {
			if !used[folded] {
				out = append(out, repl)
				used[folded] = true
			}
			continue
		}
		out = append(out, entry)
	}
	for _, folded := range order {
		if !used[folded] {
			out = append(out, over[folded])
		}
	}
	return out
}
