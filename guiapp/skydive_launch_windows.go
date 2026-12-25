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
	return "", fmt.Errorf("application not found: %s", query)
}

func skydiveFindWindowsExecutable(exe string) string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\`+exe, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		val, _, err := k.GetStringValue("")
		_ = k.Close()
		if err == nil {
			cleaned := strings.Trim(strings.TrimSpace(val), "\"")
			if cleaned != "" {
				if _, statErr := os.Stat(cleaned); statErr == nil {
					return cleaned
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
