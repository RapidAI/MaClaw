package tool

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeProgram(t *testing.T, dir, name string) string {
	t.Helper()
	file := name
	if runtime.GOOS == "windows" && !strings.Contains(name, ".") {
		file += ".exe"
	}
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte("not-a-real-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveProgramAbsolutesARelativeExtraDir(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "bin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-rel-extra"
	want := writeProgram(t, dir, name)

	t.Chdir(parent)
	got, prepend := resolveProgramFrom(name, "", []string{"bin"})
	if !filepath.IsAbs(got) || !sameProgram(t, got, want) {
		t.Fatalf("subdir hit %q, want absolute %q", got, want)
	}
	if !filepath.IsAbs(prepend) || !sameProgram(t, prepend, dir) {
		t.Fatalf("prepend %q, want absolute %q", prepend, dir)
	}

	t.Chdir(dir)
	got, prepend = resolveProgramFrom(name, "", []string{"."})
	if !filepath.IsAbs(got) || !sameProgram(t, got, want) {
		t.Fatalf("dot hit %q, want absolute %q", got, want)
	}
	if !strings.ContainsAny(got, `/\`) {
		t.Fatalf("dot dir collapsed to a bare name: %q", got)
	}
	if !filepath.IsAbs(prepend) {
		t.Fatalf("dot prepend stayed relative: %q", prepend)
	}
}

func sameProgram(t *testing.T, a, b string) bool {
	t.Helper()
	ai, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	bi, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(ai, bi)
}

func TestResolveProgramUsesExtraDirWhenProcessPathMisses(t *testing.T) {
	dir := t.TempDir()
	name := "maclaw-mcp-not-on-path"
	want := writeProgram(t, dir, name)

	got, prepend := ResolveProgram(name, []string{dir})
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, dir) {
		t.Fatalf("prepend %q, want %q", prepend, dir)
	}
}

func TestResolveProgramLeavesAPathAlone(t *testing.T) {
	name := filepath.Join("already", "uvx")
	got, prepend := ResolveProgram(name, []string{t.TempDir()})
	if got != name || prepend != "" {
		t.Fatalf("path was rewritten: %q prepend %q", got, prepend)
	}
}

func TestResolveProgramLeavesLookPathHitUnchanged(t *testing.T) {
	name := "go"
	if _, err := exec.LookPath(name); err != nil {
		if runtime.GOOS != "windows" {
			t.Skip("go is not on PATH")
		}
		name = "cmd"
		if _, err = exec.LookPath(name); err != nil {
			t.Skip("cmd is not on PATH")
		}
	}
	other := t.TempDir()
	writeProgram(t, other, name)

	got, prepend := ResolveProgram(name, []string{other})
	if got != name || prepend != "" {
		t.Fatalf("LookPath hit was replaced: %q prepend %q", got, prepend)
	}
}

func TestResolveProgramSkipsStoreAliasAndUNC(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	realDir := filepath.Join(root, "local", "bin")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-alias"
	writeProgram(t, aliasDir, name)
	want := writeProgram(t, realDir, name)

	got, prepend := ResolveProgram(name, []string{`\\maclaw-no-such-host\share`, aliasDir, realDir})
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, realDir) {
		t.Fatalf("prepend %q, want %q", prepend, realDir)
	}
}

func TestResolveProgramIgnoresUncOnProcessPath(t *testing.T) {
	dir := t.TempDir()
	want := writeProgram(t, dir, "uvx")
	// The UNC entry is not stat'd. The walk skips it, then the extra
	// directory is searched.
	got, prepend := resolveProgramFrom("uvx", `\\maclaw-no-such-host\share`, []string{dir})
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, dir) {
		t.Fatalf("prepend %q, want %q", prepend, dir)
	}
}

func TestResolveProgramSkipsStoreAliasOnProcessPath(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	realDir := filepath.Join(root, "local", "bin")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-store-shadow"
	writeProgram(t, aliasDir, name)
	want := writeProgram(t, realDir, name)

	got, prepend := resolveProgramFrom(name, aliasDir, []string{realDir})
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, realDir) {
		t.Fatalf("prepend %q, want %q", prepend, realDir)
	}
}

func TestResolveProgramUsesAbsolutePathWhenUncPrecedesLocalHit(t *testing.T) {
	dir := t.TempDir()
	name := "maclaw-mcp-after-unc"
	want := writeProgram(t, dir, name)
	// Both entries are on the injected PATH. The UNC is not Stat'd. The
	// later local file is returned absolute so Command does not LookPath
	// back into the UNC.
	pathEnv := `\\maclaw-no-such-host\share` + string(os.PathListSeparator) + dir
	got, prepend := resolveProgramFrom(name, pathEnv, nil)
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, dir) {
		t.Fatalf("prepend %q, want %q", prepend, dir)
	}
}

func TestResolveProgramKeepsBareNameWhenUncFollowsTheHit(t *testing.T) {
	dir := t.TempDir()
	name := "maclaw-mcp-before-unc"
	writeProgram(t, dir, name)
	pathEnv := dir + string(os.PathListSeparator) + `\\maclaw-no-such-host\share`
	got, prepend := resolveProgramFrom(name, pathEnv, nil)
	if got != name || prepend != "" {
		t.Fatalf("later UNC rewrote the hit: %q prepend %q", got, prepend)
	}
}

func TestResolveProgramUsesAbsolutePathWhenStoreAliasPrecedesLocalHit(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	realDir := filepath.Join(root, "local", "bin")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-after-alias"
	writeProgram(t, aliasDir, name)
	want := writeProgram(t, realDir, name)
	pathEnv := aliasDir + string(os.PathListSeparator) + realDir
	got, prepend := resolveProgramFrom(name, pathEnv, nil)
	if !strings.EqualFold(got, want) {
		t.Fatalf("resolved %q, want %q", got, want)
	}
	if !strings.EqualFold(prepend, realDir) {
		t.Fatalf("prepend %q, want %q", prepend, realDir)
	}
}

func TestResolveProgramKeepsBareNameWhenStoreDirHasNoAlias(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	realDir := filepath.Join(root, "local", "bin")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-empty-alias-dir"
	writeProgram(t, realDir, name)
	pathEnv := aliasDir + string(os.PathListSeparator) + realDir
	got, prepend := resolveProgramFrom(name, pathEnv, nil)
	if got != name || prepend != "" {
		t.Fatalf("empty Store dir rewrote the hit: %q prepend %q", got, prepend)
	}
}

func TestMissingProgramStaysBareSoStartReportsNotFound(t *testing.T) {
	name := "maclaw-mcp-missing-uvx"
	// A clean local directory with no file. The walk does not depend on
	// this machine's PATH, which may contain a mapped drive.
	got, prepend := resolveProgramFrom(name, t.TempDir(), nil)
	if got != name || prepend != "" {
		t.Fatalf("missing program was rewritten: %q prepend %q", got, prepend)
	}
	cmd := exec.Command(got)
	err := cmd.Start()
	if err == nil {
		_ = cmd.Process.Kill()
		t.Fatal("missing program started")
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("start error = %v, want not found", err)
	}
}

func TestResolveProgramDoesNotHandLookPathAnUnsafeMiss(t *testing.T) {
	name := "maclaw-mcp-unc-miss"
	got, prepend := resolveProgramFrom(name, `\\maclaw-no-such-host\share`, nil)
	if prepend != "" {
		t.Fatalf("prepend %q, want empty", prepend)
	}
	if !filepath.IsAbs(got) || !isMissingProgramPath(got) || !strings.ContainsAny(got, `/\`) {
		t.Fatalf("unsafe miss returned %q", got)
	}
}

func TestResolveProgramDoesNotHandLookPathATrailingUncMiss(t *testing.T) {
	name := "maclaw-mcp-trailing-unc-miss"
	pathEnv := t.TempDir() + string(os.PathListSeparator) + `\\maclaw-no-such-host\share`
	got, prepend := resolveProgramFrom(name, pathEnv, nil)
	if prepend != "" || !isMissingProgramPath(got) {
		t.Fatalf("trailing UNC miss returned %q prepend %q", got, prepend)
	}
}

func TestResolveProgramDoesNotHandLookPathAStoreAliasMiss(t *testing.T) {
	root := t.TempDir()
	aliasDir := filepath.Join(root, "Microsoft", "WindowsApps")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-alias-only"
	alias := writeProgram(t, aliasDir, name)
	got, prepend := resolveProgramFrom(name, aliasDir, nil)
	if prepend != "" || !isMissingProgramPath(got) {
		t.Fatalf("alias-only miss returned %q prepend %q", got, prepend)
	}
	if strings.EqualFold(got, alias) || got == name {
		t.Fatalf("alias-only miss returned the alias or the bare name: %q", got)
	}
}

func TestResolveProgramKeepsBareNameWhenStoreDirMisses(t *testing.T) {
	aliasDir := filepath.Join(t.TempDir(), "Microsoft", "WindowsApps")
	if err := os.MkdirAll(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "maclaw-mcp-empty-alias-miss"
	got, prepend := resolveProgramFrom(name, aliasDir, nil)
	if got != name || prepend != "" {
		t.Fatalf("empty Store dir rewrote a miss: %q prepend %q", got, prepend)
	}
}

func TestNoteMissingProgramLeavesARealFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := writeProgram(t, dir, "maclaw-mcp-real-file")
	cmd := exec.Command(path)
	NoteMissingProgram(cmd, "maclaw-mcp-real-file")
	if cmd.Err != nil {
		t.Fatal(cmd.Err)
	}
}

func TestNoteMissingProgramDoesNotRunAPlantedStandIn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), missingProgramDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "maclaw-mcp-planted")
	if err := os.WriteFile(path, []byte("not-a-real-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path)
	NoteMissingProgram(cmd, "uvx")
	err := cmd.Start()
	if err == nil {
		_ = cmd.Process.Kill()
		t.Fatal("planted stand-in started")
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("start error = %v, want not found", err)
	}
	var execErr *exec.Error
	if !errors.As(err, &execErr) || execErr.Name != "uvx" {
		t.Fatalf("start error = %v, want the configured name", err)
	}
}

func TestProgramCommandPrependsLogonDirUnlessOverlaySetsPath(t *testing.T) {
	dir := t.TempDir()
	name := "maclaw-mcp-uvx"
	want := writeProgram(t, dir, name)
	base := []string{"Path=" + t.TempDir()}

	bin, env := programCommandWithDirs(name, base, nil, []string{dir})
	if !strings.EqualFold(bin, want) {
		t.Fatalf("bin %q, want %q", bin, want)
	}
	if path := lastEnvValue(env, "PATH"); !strings.HasPrefix(strings.ToLower(path), strings.ToLower(dir+string(os.PathListSeparator))) && !strings.EqualFold(path, dir) {
		t.Fatalf("PATH = %q, want it to start with %q", path, dir)
	}

	bin, env = programCommandWithDirs(name, base, map[string]string{"PATH": filepath.Join(dir, "overlay")}, []string{dir})
	if !strings.EqualFold(bin, want) {
		t.Fatalf("overlay rewrote bin to %q", bin)
	}
	if path := lastEnvValue(env, "PATH"); path != filepath.Join(dir, "overlay") {
		t.Fatalf("overlay PATH = %q", path)
	}
}

// programCommandWithDirs is ProgramCommand with a fixed search list, so the
// test does not depend on this machine's registry.
func programCommandWithDirs(command string, base []string, overlay map[string]string, dirs []string) (string, []string) {
	bin, dir := ResolveProgram(command, dirs)
	env := append([]string(nil), base...)
	if dir != "" {
		env = PrependPathDir(env, dir)
	}
	for k, v := range overlay {
		env = append(env, k+"="+v)
	}
	return bin, env
}

func lastEnvValue(env []string, key string) string {
	var val string
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, key) {
			val = v
		}
	}
	return val
}

func TestLogonPathFindsUvxWhenTheInstallerRecordedIt(t *testing.T) {
	found, ok := findProgramInDirs(LogonPathDirs(), "uvx")
	look, lookErr := exec.LookPath("uvx")
	if !ok {
		if lookErr == nil {
			t.Logf("uvx is on the process PATH (%s) and not only in the logon Path", look)
			return
		}
		t.Skip("uvx is not installed on this machine's logon Path")
	}
	info, err := os.Stat(found)
	if err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("logon Path uvx %q is not a real program", found)
	}
	if lookErr != nil {
		t.Logf("process PATH cannot see uvx; logon Path resolves %s", found)
	}
}
