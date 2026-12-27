//go:build windows

package guiapp

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var (
	skydiveShell32        = syscall.NewLazyDLL("shell32.dll")
	skydiveShellExecuteW  = skydiveShell32.NewProc("ShellExecuteW")
)

// skydiveLaunchAppOS resolves a spoken application name to a concrete .exe or
// Start Menu .lnk path and launches it with ShellExecuteW ("open", no args).
// It never passes the user string to cmd.exe or PowerShell.
func skydiveLaunchAppOS(app string) (string, error) {
	query := strings.TrimSpace(app)
	if query == "" {
		return "", fmt.Errorf("empty app name")
	}
	if alias := skydiveResolveAppAlias(query); alias != "" {
		// Static built-in URI schemes (e.g. "ms-clock:", "ms-settings:") open
		// Windows UWP/MSIX system apps directly through ShellExecuteW.
		if strings.HasSuffix(alias, ":") {
			if !skydiveWindowsURISchemeRegistered(alias) {
				return "", fmt.Errorf("application not installed: %s (%s)", query, alias)
			}
			if err := skydiveShellOpen(alias); err != nil {
				return "", err
			}
			return alias, nil
		}
		if target := skydiveFindWindowsExecutable(alias); target != "" {
			if err := skydiveShellOpen(target); err != nil {
				return "", err
			}
			return target, nil
		}
	}
	if lnk := skydiveFindStartMenuShortcut(query); lnk != "" {
		if err := skydiveShellOpen(lnk); err != nil {
			return "", err
		}
		return lnk, nil
	}
	// Strip common vendor prefixes (e.g. "Microsoft Word" -> "Word") so Start
	// Menu shortcuts named "Word.lnk" still match when App Paths lookup misses.
	lowerQ := strings.ToLower(query)
	for _, prefix := range []string{"microsoft ", "google ", "微软"} {
		if strings.HasPrefix(lowerQ, prefix) {
			short := strings.TrimSpace(query[len(prefix):])
			if lnk := skydiveFindStartMenuShortcut(short); lnk != "" {
				if err := skydiveShellOpen(lnk); err != nil {
					return "", err
				}
				return lnk, nil
			}
		}
	}
	return "", fmt.Errorf("application not found: %s", query)
}

func skydiveWindowsURISchemeRegistered(uri string) bool {
	scheme := strings.TrimSuffix(strings.TrimSpace(uri), ":")
	if scheme == "" {
		return false
	}
	k, err := registry.OpenKey(registry.CLASSES_ROOT, scheme, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	_ = k.Close()
	return true
}

func skydiveExpandWinEnv(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '%' {
			end := strings.IndexByte(s[i+1:], '%')
			if end > 0 {
				name := s[i+1 : i+1+end]
				if val, ok := os.LookupEnv(name); ok {
					out.WriteString(val)
					i += end + 2
					continue
				}
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func skydiveFindWindowsExecutable(exe string) string {
	views := []uint32{registry.QUERY_VALUE, registry.QUERY_VALUE | registry.WOW64_32KEY}
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, access := range views {
			k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\`+exe, access)
			if err != nil {
				continue
			}
			val, _, err := k.GetStringValue("")
			_ = k.Close()
			if err == nil {
				cleaned := strings.Trim(strings.TrimSpace(val), "\"")
				cleaned = skydiveExpandWinEnv(cleaned)
				if cleaned != "" {
					if _, statErr := os.Stat(cleaned); statErr == nil {
						return cleaned
					}
				}
			}
		}
	}
	if path, err := exec.LookPath(exe); err == nil && path != "" {
		return path
	}
	return ""
}

func skydiveFindStartMenuShortcut(query string) string {
	needle := strings.ToLower(strings.TrimSpace(query))
	if utf8.RuneCountInString(needle) < 2 || strings.ContainsAny(needle, `/\`) {
		return ""
	}
	roots := []string{}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		roots = append(roots, filepath.Join(pd, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if ad := strings.TrimSpace(os.Getenv("APPDATA")); ad != "" {
		roots = append(roots, filepath.Join(ad, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	exactMatch := ""
	subMatch := ""
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".lnk") {
				return nil
			}
			base := strings.ToLower(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
			if base == needle {
				exactMatch = path
				return filepath.SkipAll
			}
			if subMatch == "" && strings.Contains(base, needle) {
				subMatch = path
			}
			return nil
		})
		if exactMatch != "" {
			return exactMatch
		}
	}
	return subMatch
}

func skydiveShellOpen(target string) error {
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	const swShowNormal = 1
	r, _, callErr := skydiveShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW(%s): %w", target, callErr)
		}
		return fmt.Errorf("ShellExecuteW(%s) returned %d", target, r)
	}
	return nil
}
