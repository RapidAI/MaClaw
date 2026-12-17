package desktopd

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	isolationManagedFileHeader = "# Managed by desktopd user isolation. Do not edit by hand."
	isolationBridgeSysctlKey   = "net.bridge.bridge-nf-call-ip6tables"
)

type isolationKernelSetting struct {
	Key   string
	Value string
}

func isolationModulesLoadContent() string {
	var b strings.Builder
	b.WriteString(isolationManagedFileHeader)
	b.WriteByte('\n')
	for _, mod := range IsolationRequiredModules {
		b.WriteString(mod)
		b.WriteByte('\n')
	}
	return b.String()
}

func isolationSysctlDropInContent() string {
	return isolationManagedFileHeader + "\n" + isolationBridgeSysctlKey + " = 1\n"
}

// isolationHostEtcDir returns the root desktopd installs its boot drop-ins
// under. Tests point isolationEtcDir at a temp dir; non-Linux builds do not
// write the host /etc at all.
func isolationHostEtcDir(s *Service) string {
	if s != nil && strings.TrimSpace(s.isolationEtcDir) != "" {
		return strings.TrimSpace(s.isolationEtcDir)
	}
	if s == nil || !s.IsolationManageHostFiles || runtime.GOOS != "linux" {
		return ""
	}
	return "/etc"
}

// writeManagedHostFile writes content only when it differs and replaces the
// target through a sibling temp file so a crash cannot truncate it.
func writeManagedHostFile(path, content string) (bool, error) {
	if raw, err := os.ReadFile(path); err == nil && string(raw) == content {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".maclaw-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return false, err
	}
	return true, nil
}

// ensureIsolationBootPersistence installs the modules-load.d and sysctl.d
// drop-ins desktopd owns, so a reboot restores the kernel prerequisites
// without an operator copying templates or running -isolation-boot.
func (s *Service) ensureIsolationBootPersistence() error {
	etc := isolationHostEtcDir(s)
	if etc == "" {
		return nil
	}
	var problems []string
	modulesPath := filepath.Join(etc, filepath.FromSlash("modules-load.d/maclaw-isolation.conf"))
	if changed, err := writeManagedHostFile(modulesPath, isolationModulesLoadContent()); err != nil {
		problems = append(problems, fmt.Sprintf("modules-load.d: %v", err))
	} else if changed {
		log.Printf("[desktopd] isolation boot file installed path=%s", modulesPath)
	}
	sysctlPath := filepath.Join(etc, filepath.FromSlash("sysctl.d/99-maclaw-isolation.conf"))
	if changed, err := writeManagedHostFile(sysctlPath, isolationSysctlDropInContent()); err != nil {
		problems = append(problems, fmt.Sprintf("sysctl.d: %v", err))
	} else if changed {
		log.Printf("[desktopd] isolation boot file installed path=%s", sysctlPath)
	}
	if len(problems) > 0 {
		return fmt.Errorf("isolation boot persistence: %s", strings.Join(problems, "; "))
	}
	return nil
}

func (s *Service) isolationModuleIsLoaded(mod string) bool {
	if s != nil && s.isolationModuleLoaded != nil {
		return s.isolationModuleLoaded(mod)
	}
	if runtime.GOOS != "linux" {
		return true
	}
	_, err := os.Stat(filepath.Join("/sys/module", mod))
	return err == nil
}

func (s *Service) isolationSysctlCurrent(key string) (string, bool) {
	if s != nil && s.isolationSysctlRead != nil {
		return s.isolationSysctlRead(key)
	}
	if runtime.GOOS != "linux" {
		return "", false
	}
	path := filepath.Join("/proc/sys", filepath.FromSlash(strings.ReplaceAll(key, ".", "/")))
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(raw)), true
}

// isolationKernelBaselineWanted are the runtime values EnableUserIsolation
// needs and every reconcile pass re-asserts.
func isolationKernelBaselineWanted() []isolationKernelSetting {
	return []isolationKernelSetting{
		{isolationBridgeSysctlKey, "1"},
		{"net.ipv6.conf." + IsolationDevDesktops + ".disable_ipv6", "1"},
		{"net.ipv6.conf." + IsolationDevRedroid + ".disable_ipv6", "1"},
	}
}

// ensureIsolationKernelBaseline reloads an unloaded module, rewrites a sysctl
// that drifted, and repairs the boot drop-ins. It runs on every reconcile
// pass so an operator reset or a reboot cannot silently leave the firewall
// unbacked.
func (s *Service) ensureIsolationKernelBaseline(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if runtime.GOOS != "linux" && s.isolationModuleLoaded == nil && s.isolationSysctlRead == nil {
		return nil
	}
	var problems []string
	for _, mod := range IsolationRequiredModules {
		if s.isolationModuleIsLoaded(mod) {
			continue
		}
		if _, err := s.hostCommand(ctx, "modprobe", mod); err != nil {
			problems = append(problems, fmt.Sprintf("modprobe %s: %v", mod, err))
		}
	}
	for _, want := range isolationKernelBaselineWanted() {
		if cur, ok := s.isolationSysctlCurrent(want.Key); ok && cur == want.Value {
			continue
		}
		if _, err := s.hostCommand(ctx, "sysctl", "-w", want.Key+"="+want.Value); err != nil {
			problems = append(problems, fmt.Sprintf("sysctl %s: %v", want.Key, err))
		}
	}
	if err := s.ensureIsolationBootPersistence(); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return fmt.Errorf("isolation kernel baseline: %s", strings.Join(problems, "; "))
	}
	return nil
}

// noteIsolationMaintenanceError logs err only when its text changes from
// the last value stored in last. restored is logged once when the error
// clears, so a persistent failure does not repeat every 20 seconds.
func (s *Service) noteIsolationMaintenanceError(last *string, restored string, err error) {
	if s == nil || last == nil {
		return
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	s.isolationMu.Lock()
	prev := *last
	*last = msg
	s.isolationMu.Unlock()
	if msg != "" && msg != prev {
		log.Printf("[desktopd] %s", msg)
	} else if msg == "" && prev != "" {
		log.Printf("[desktopd] %s", restored)
	}
}

// noteIsolationKernelBaselineError logs the kernel-baseline result only when
// it changes.
func (s *Service) noteIsolationKernelBaselineError(err error) {
	if s == nil {
		return
	}
	s.noteIsolationMaintenanceError(&s.isolationBaselineErr, "isolation kernel baseline restored", err)
}

// noteIsolationNftChainError logs the nft bridge table/chain repair result
// only when it changes.
func (s *Service) noteIsolationNftChainError(err error) {
	if s == nil {
		return
	}
	s.noteIsolationMaintenanceError(&s.isolationNftChainErr, "isolation nft bridge chain restored", err)
}
