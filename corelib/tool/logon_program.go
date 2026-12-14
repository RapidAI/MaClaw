package tool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ResolveLogonProgram resolves name the way a new logon shell would.
// The process PATH is the list this process inherited at launch. An
// installer writes the new directory into the machine or user Path, and a
// desktop process keeps the old list until it is started again. A miss is
// resolved against that logon Path and returned as an absolute path.
// prependDir is the directory to put at the front of the child PATH so a
// sibling (uv next to uvx) stays reachable.
// A clean local hit stays the bare name, so Command keeps its own
// resolution, including batch-file argv. A hit that follows a skipped UNC,
// remote, or CD-ROM directory, or an existing Windows Store alias of the
// same name, is returned as an absolute path. Command on that path does not
// call LookPath, so the earlier entry cannot stall the spawn or take the
// name. A name that is already a path is returned unchanged. A name that
// exists nowhere stays unchanged when that walk was clean, so Start reports
// the real not-found error. The same miss after a skipped directory or an
// existing Store alias is a local path that this process does not create:
// Command skips LookPath, and Start reports not-found before CreateProcess.
// exec.LookPath is not used here. It stats every process-PATH directory,
// and a UNC or remote entry can stall. The bare name is returned only when
// that walk is clean, so the later Command does not walk the same stall.
func ResolveLogonProgram(name string) (path, prependDir string) {
	return ResolveProgram(name, LogonPathDirs())
}

// ResolveProgram is ResolveLogonProgram with an explicit extra search list.
// Tests and the reviewed-toolchain lookup pass that list in.
func ResolveProgram(name string, extraDirs []string) (path, prependDir string) {
	return resolveProgramFrom(name, os.Getenv("PATH"), extraDirs)
}

// resolveProgramFrom checks pathEnv with the local-only walk, then extraDirs.
// A clean local hit stays the bare name. A hit behind a skipped directory
// or an existing Store alias is the absolute file, so spawn does not call
// LookPath.
func resolveProgramFrom(name, pathEnv string, extraDirs []string) (path, prependDir string) {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return name, ""
	}
	found, bare := programOnLocalPath(name, pathEnv)
	if found != "" {
		if bare {
			return name, ""
		}
		return found, filepath.Dir(found)
	}
	if found, ok := findProgramInDirs(extraDirs, name); ok {
		return found, filepath.Dir(found)
	}
	// LookPath scans every directory on a miss, including one that follows
	// the last local directory. A skipped UNC there stalls, and an existing
	// Store alias is what CreateProcess would run. A clean miss stays the
	// bare name.
	if !bare {
		return missingLocalProgram(name), ""
	}
	return name, ""
}

// programOnLocalPath returns the first regular file on a directory Stat can
// prove is local. bareOK is true when Command may resolve the bare name.
// On a hit, that means nothing earlier on pathEnv was skipped and no Windows
// Store alias file for this name already exists. On a miss, it means the
// whole walk was clean: LookPath would not stat a skipped directory or open
// an existing alias. A skipped UNC, remote, or CD-ROM directory is not
// Stat'd; it still clears bareOK. A WindowsApps directory with no alias file
// for this name does not. Directories after a hit are not consulted.
// Directories after a miss are, because LookPath keeps scanning.
func programOnLocalPath(name, pathEnv string) (abs string, bareOK bool) {
	unsafe := false
	cands := programCandidates(name)
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			dir = "."
		}
		if skipProgramDir(dir) {
			unsafe = true
			continue
		}
		for _, cand := range cands {
			path := filepath.Join(dir, cand)
			if isAppExecutionAlias(path) {
				if info, err := os.Stat(path); err == nil && !info.IsDir() {
					unsafe = true
				}
				continue
			}
			info, err := os.Stat(path)
			if err != nil || info.IsDir() {
				continue
			}
			if abs, err = filepath.Abs(path); err != nil {
				abs = path
			}
			return abs, !unsafe
		}
	}
	return "", !unsafe
}

// missingProgramDirName marks the stand-in path returned when LookPath would
// be unsafe and no real file was found. The directory is never created.
const missingProgramDirName = ".maclaw-program-missing"

// missingLocalProgram is an absolute path on a local volume when one is
// known, otherwise a relative path that still contains a separator. Command
// skips LookPath for either shape. The file is not created.
func missingLocalProgram(name string) string {
	base := filepath.Base(name)
	candidates := make([]string, 0, 3)
	if dir, err := os.UserCacheDir(); err == nil {
		candidates = append(candidates, dir)
	}
	candidates = append(candidates, os.TempDir())
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	for _, dir := range candidates {
		dir = strings.TrimSpace(dir)
		if dir == "" || skipProgramDir(dir) {
			continue
		}
		path := filepath.Join(dir, missingProgramDirName, base)
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		parent := filepath.Dir(path)
		if filepath.IsAbs(path) && !skipProgramDir(parent) && strings.ContainsAny(path, `/\`) {
			return path
		}
	}
	return filepath.Join(missingProgramDirName, base)
}

func isMissingProgramPath(path string) bool {
	slash := strings.ToLower(filepath.ToSlash(path))
	needle := "/" + missingProgramDirName + "/"
	return strings.Contains("/"+slash, needle)
}

// NoteMissingProgram makes Start return the real not-found error when path
// is the stand-in from an unsafe miss. CreateProcess does not run, so a
// file planted at that path later is not executed. A real program is left
// alone.
func NoteMissingProgram(cmd *exec.Cmd, configuredName string) {
	if cmd == nil || !isMissingProgramPath(cmd.Path) {
		return
	}
	name := configuredName
	if name == "" {
		name = filepath.Base(cmd.Path)
	}
	cmd.Err = &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// resolveCommandProgram is the resolution used by Command and
// CommandContext. Tests replace it, so the resolution does not depend on
// this machine's registry.
var resolveCommandProgram = ResolveLogonProgram

// commandProgramName resolves a program name for Command/CommandContext.
//
// A clean hit on the process PATH keeps the bare name, so exec.Command
// keeps its own resolution, batch-file argv included. A program that only
// the logon Path knows becomes an absolute path, so the child starts
// instead of failing with "executable file not found in %PATH%". An unsafe
// miss — a UNC or Store-alias directory ahead on PATH — becomes the
// stand-in path, and NoteMissingProgram turns that into a not-found error
// before CreateProcess runs.
func commandProgramName(name string) string {
	if name == "" || strings.ContainsAny(name, "/\\") {
		return name
	}
	resolved, _ := resolveCommandProgram(name)
	if resolved == "" {
		return name
	}
	return resolved
}

// ProgramCommand is the argv0 and child environment for a configured
// program such as a local MCP server command. base is the inherited
// environment. When the program is found only on the logon Path, that
// directory is prepended to the child PATH. overlay is applied last, so an
// explicit PATH on the server entry still wins.
func ProgramCommand(command string, base []string, overlay map[string]string) (bin string, env []string) {
	bin, dir := ResolveLogonProgram(command)
	env = append([]string(nil), base...)
	if dir != "" {
		env = PrependPathDir(env, dir)
	}
	for k, v := range overlay {
		env = append(env, k+"="+v)
	}
	return bin, env
}

// PrependPathDir returns a copy of env whose PATH starts with dir.
// The existing key's spelling is kept: Windows often stores "Path".
func PrependPathDir(env []string, dir string) []string {
	out := append([]string(nil), env...)
	if dir == "" {
		return out
	}
	prefix := dir + string(os.PathListSeparator)
	for i, entry := range out {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(key, "PATH") {
			continue
		}
		out[i] = key + "=" + prefix + val
		return out
	}
	return append(out, "PATH="+dir)
}

// findProgramInDirs returns the first regular file in dirs. The path is made
// absolute when Abs succeeds. A relative result is joined with Cmd.Dir by
// Windows StartProcess, so a later working directory would run a different
// file than the one Stat found. Clean of "." also drops the separator, and
// Command would then LookPath the bare name.
func findProgramInDirs(dirs []string, name string) (string, bool) {
	cands := programCandidates(name)
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" || skipProgramDir(dir) {
			continue
		}
		for _, cand := range cands {
			path := filepath.Join(dir, cand)
			if isAppExecutionAlias(path) {
				continue
			}
			info, err := os.Stat(path)
			if err != nil || info.IsDir() {
				continue
			}
			if abs, err := filepath.Abs(path); err == nil {
				path = abs
			}
			return path, true
		}
	}
	return "", false
}

func skipProgramDir(dir string) bool {
	// A disconnected UNC redirector does not return from Stat.
	if strings.HasPrefix(dir, `\\`) || strings.HasPrefix(dir, `//`) {
		return true
	}
	return !programPathIsLocal(dir)
}

// isAppExecutionAlias reports a Windows Store execution alias. Those files
// stat successfully and then open the Store instead of speaking MCP.
func isAppExecutionAlias(path string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/windowsapps/")
}
