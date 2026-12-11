//go:build windows

package tool

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// LogonPathDirs is the machine Path followed by the user Path, which is
// how a new logon shell builds PATH. It is read on each lookup: a program
// installed after this process started is visible on the next call.
func LogonPathDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(block string) {
		if expanded, err := registry.ExpandString(block); err == nil && expanded != "" {
			block = expanded
		} else {
			block = os.ExpandEnv(block)
		}
		for _, dir := range strings.Split(block, ";") {
			dir = strings.Trim(strings.TrimSpace(dir), `"`)
			if dir == "" {
				continue
			}
			dir = filepath.Clean(dir)
			key := strings.ToLower(dir)
			if seen[key] {
				continue
			}
			seen[key] = true
			dirs = append(dirs, dir)
		}
	}
	if machine, ok := registryPathValue(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`); ok {
		add(machine)
	}
	if user, ok := registryPathValue(registry.CURRENT_USER, `Environment`); ok {
		add(user)
	}
	return dirs
}

func registryPathValue(root registry.Key, path string) (string, bool) {
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer key.Close()
	value, _, err := key.GetStringValue("Path")
	if err != nil {
		return "", false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	return value, true
}

func programCandidates(name string) []string {
	if strings.Contains(name, ".") {
		return []string{name}
	}
	// Match LookPath: an extensionless name is searched only with PATHEXT.
	// A bare file named "uvx" is not the program.
	exts := windowsPathExts()
	out := make([]string, 0, len(exts))
	for _, ext := range exts {
		out = append(out, name+ext)
	}
	return out
}

func windowsPathExts() []string {
	raw := os.Getenv("PATHEXT")
	if strings.TrimSpace(raw) == "" {
		raw = ".COM;.EXE;.BAT;.CMD"
	}
	var exts []string
	seen := map[string]bool{}
	for _, ext := range strings.Split(raw, ";") {
		ext = strings.TrimSpace(ext)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		key := strings.ToLower(ext)
		if seen[key] {
			continue
		}
		seen[key] = true
		exts = append(exts, ext)
	}
	return exts
}

var windowsDriveLocal sync.Map

// programPathIsLocal reports whether Stat on path stays on a local volume.
// Remote and CD-ROM drives are skipped: CreateFile on a disconnected
// redirector does not return. A missing or unknown drive is skipped for
// this call only, so a letter that appears later can still be searched.
func programPathIsLocal(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	vol := filepath.VolumeName(path)
	if vol == "" {
		return true
	}
	if !strings.HasSuffix(vol, ":") {
		return false
	}
	key := strings.ToUpper(vol)
	if v, ok := windowsDriveLocal.Load(key); ok {
		return v.(bool)
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return false
	}
	local, remember := windowsDriveKindIsLocal(windows.GetDriveType(root))
	if remember {
		windowsDriveLocal.Store(key, local)
	}
	return local
}

func windowsDriveKindIsLocal(kind uint32) (local, remember bool) {
	switch kind {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
		return true, true
	case windows.DRIVE_REMOTE, windows.DRIVE_CDROM:
		return false, true
	default:
		return false, false
	}
}
