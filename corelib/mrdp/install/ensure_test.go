package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureInstalledLinuxAppImage(t *testing.T) {
	dir := t.TempDir()
	bundled := filepath.Join(dir, "bundled-maclaw-rdpd")
	if err := os.WriteFile(bundled, []byte("linux-appimage-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan := DefaultPlan("linux", dir, "", "wayland", false)
	res, err := EnsureInstalled(plan, bundled)
	if err != nil {
		t.Fatalf("EnsureInstalled: %v", err)
	}
	if !res.BinaryInstalled || !res.UnitWritten || !res.NeedsManualAuth {
		t.Fatalf("unexpected first EnsureResult: %+v", res)
	}
	// Second run must be idempotent no-op.
	res2, err := EnsureInstalled(plan, bundled)
	if err != nil {
		t.Fatalf("second EnsureInstalled: %v", err)
	}
	if res2.BinaryInstalled || res2.UnitWritten {
		t.Fatalf("expected idempotent second run, got %+v", res2)
	}
}

func TestEnsureInstalledInstallerManagedMissing(t *testing.T) {
	dir := t.TempDir()
	plan := DefaultPlan("windows", dir, "S-1-5-21-999", "", false)
	if _, err := EnsureInstalled(plan, ""); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist for missing Windows binary, got %v", err)
	}
}
