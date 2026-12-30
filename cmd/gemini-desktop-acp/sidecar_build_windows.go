//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed sidecar_source.cs
var sidecarSource string

// sidecarSourceHash scopes the compiled sidecar cache file to this source.
func sidecarSourceHash() string {
	sum := sha256.Sum256([]byte(sidecarSource))
	return hex.EncodeToString(sum[:])[:12]
}

func sidecarCacheDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("GEMINI_DESKTOP_ACP_CACHE_DIR")); dir != "" {
		return dir, os.MkdirAll(dir, 0o755)
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "maclaw-gemini-desktop-acp")
	return dir, os.MkdirAll(dir, 0o755)
}

// sidecarBuildMu serialises compilation inside this process so concurrent
// first-use callers share one csc run instead of racing on the output file.
var sidecarBuildMu sync.Mutex

func sidecarExeReady(exe string) bool {
	st, err := os.Stat(exe)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// sidecarExePath returns the compiled UIA sidecar, compiling it on first use
// with the .NET Framework C# compiler that ships with Windows.
func sidecarExePath() (string, error) {
	dir, err := sidecarCacheDir()
	if err != nil {
		return "", err
	}
	hash := sidecarSourceHash()
	exe := filepath.Join(dir, "gemini-desktop-acp-sidecar-"+hash+".exe")
	if sidecarExeReady(exe) {
		return exe, nil
	}
	// First run can race across goroutines and processes: serialise inside this
	// process (re-checking once inside the lock), and compile from a
	// per-process source file so another process's write can never truncate the
	// source while csc is reading it. compileSidecar handles the cross-process
	// rename race by accepting an already-installed exe.
	sidecarBuildMu.Lock()
	defer sidecarBuildMu.Unlock()
	if sidecarExeReady(exe) {
		return exe, nil
	}
	src := fmt.Sprintf("%s.%d.cs", filepath.Join(dir, "gemini-desktop-acp-sidecar-"+hash), os.Getpid())
	if err := os.WriteFile(src, []byte(sidecarSource), 0o644); err != nil {
		return "", fmt.Errorf("写入 sidecar 源码失败: %w", err)
	}
	defer os.Remove(src)
	if err := compileSidecar(src, exe); err != nil {
		return "", err
	}
	return exe, nil
}

func compileSidecar(src, out string) error {
	csc := findCscExe()
	if csc == "" {
		return fmt.Errorf("未找到 .NET Framework csc.exe，无法编译 UIA sidecar")
	}
	refs := findSidecarRefAssemblies()
	if len(refs) < 3 {
		return fmt.Errorf("未找到 UIAutomationClient/UIAutomationTypes/WindowsBase 程序集，无法编译 UIA sidecar")
	}
	tmp := fmt.Sprintf("%s.%d.tmp.exe", out, os.Getpid())
	args := []string{"/nologo", "/t:exe", "/optimize+", "/out:" + tmp, "/platform:anycpu"}
	for _, r := range refs {
		args = append(args, "/r:"+r)
	}
	args = append(args, src)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, csc, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(tmp)
		if ctx.Err() != nil {
			return fmt.Errorf("编译 UIA sidecar 超时")
		}
		return fmt.Errorf("编译 UIA sidecar 失败: %v (%s)", err, clipText(string(outBytes), 400))
	}
	if err := os.Rename(tmp, out); err != nil {
		_ = os.Remove(tmp)
		if st, statErr := os.Stat(out); statErr == nil && st.Size() > 0 {
			return nil
		}
		return fmt.Errorf("安装 UIA sidecar 失败: %w", err)
	}
	return nil
}

func findCscExe() string {
	windir := os.Getenv("WINDIR")
	if windir == "" {
		windir = `C:\Windows`
	}
	for _, p := range []string{
		filepath.Join(windir, "Microsoft.NET", "Framework64", "v4.0.30319", "csc.exe"),
		filepath.Join(windir, "Microsoft.NET", "Framework", "v4.0.30319", "csc.exe"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func findSidecarRefAssemblies() []string {
	names := []string{"UIAutomationClient.dll", "UIAutomationTypes.dll", "WindowsBase.dll"}
	var roots []string
	for _, base := range []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Reference Assemblies", "Microsoft", "Framework", ".NETFramework"),
		filepath.Join(os.Getenv("ProgramFiles"), "Reference Assemblies", "Microsoft", "Framework", ".NETFramework"),
	} {
		if base == "" {
			continue
		}
		if entries, err := os.ReadDir(base); err == nil {
			for i := len(entries) - 1; i >= 0; i-- {
				if entries[i].IsDir() && strings.HasPrefix(entries[i].Name(), "v4") {
					roots = append(roots, filepath.Join(base, entries[i].Name()))
				}
			}
		}
	}
	windir := os.Getenv("WINDIR")
	if windir == "" {
		windir = `C:\Windows`
	}
	gac := filepath.Join(windir, "Microsoft.NET", "assembly", "GAC_MSIL")
	var out []string
	for _, name := range names {
		found := ""
		for _, root := range roots {
			p := filepath.Join(root, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				found = p
				break
			}
		}
		if found == "" {
			asm := strings.TrimSuffix(name, ".dll")
			gacRoot := filepath.Join(gac, asm)
			_ = filepath.Walk(gacRoot, func(path string, info os.FileInfo, err error) error {
				if err != nil || info == nil || info.IsDir() {
					return nil
				}
				if strings.EqualFold(info.Name(), name) && strings.Contains(path, "v4.0") {
					found = path
					return filepath.SkipDir
				}
				return nil
			})
		}
		if found != "" {
			out = append(out, found)
		}
	}
	return out
}
