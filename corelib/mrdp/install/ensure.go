package install

import (
	"os"
	"path/filepath"
)

// EnsureResult summarizes what EnsureInstalled did or found during startup self-check.
type EnsureResult struct {
	Plan            Plan
	BinaryInstalled bool
	UnitWritten     bool
	NeedsManualAuth bool // e.g. macOS TCC Screen Recording / Accessibility or Wayland Portal
}

// EnsureInstalled performs an idempotent startup self-check and installation for
// maclaw-rdpd. For Linux AppImage (NeedsMainAppFix=true) it extracts bundledBinary
// atomically into ~/.local/lib/maclaw/maclaw-rdpd and writes the systemd --user
// unit file. For Windows/macOS installer-managed binaries it verifies presence
// without overwriting signed .app bundles.
func EnsureInstalled(plan Plan, bundledBinary string) (EnsureResult, error) {
	res := EnsureResult{
		Plan:            plan,
		NeedsManualAuth: plan.OS == "darwin" || plan.DisplayBackend == "wayland",
	}
	if plan.NeedsMainAppFix && bundledBinary != "" {
		changed, err := InstallBinaryAtomic(bundledBinary, plan.BinaryPath)
		if err != nil {
			return res, err
		}
		res.BinaryInstalled = changed
		if plan.ServiceUnitPath != "" {
			if err := os.MkdirAll(filepath.Dir(plan.ServiceUnitPath), 0o755); err != nil {
				return res, err
			}
			unit := RenderSystemdUserUnit(plan.BinaryPath, plan.IPCAddress)
			existing, _ := os.ReadFile(plan.ServiceUnitPath)
			if string(existing) != unit {
				if err := os.WriteFile(plan.ServiceUnitPath, []byte(unit), 0o644); err != nil {
					return res, err
				}
				res.UnitWritten = true
			}
		}
		return res, nil
	}
	if _, err := os.Stat(plan.BinaryPath); err == nil {
		return res, nil
	}
	return res, os.ErrNotExist
}
