package plugin

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareLocalInstallStopsUntrustedBeforeToolchain(t *testing.T) {
	src := t.TempDir()
	mustWrite(t, filepath.Join(src, "plugin.yaml"), goModuleYAML("hello")+"permissions:\n  - tool.deny\n  - prompt.append\n")
	mustWrite(t, filepath.Join(src, "main.go"), "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(src, "bin", "plugin.exe"), "stale")
	userRoot := t.TempDir()
	trust := &TrustStore{trusted: map[string]bool{"hello": true}, filePath: filepath.Join(t.TempDir(), "trusted.json")}
	got, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: userRoot,
	}, trust)
	if err != nil {
		t.Fatal(err)
	}
	if !got.TrustRequired || got.Status != StatusUntrusted {
		t.Fatalf("result %+v", got)
	}
	if _, err := os.Stat(filepath.Join(got.Root, "bin", "plugin.exe")); !os.IsNotExist(err) {
		t.Fatal("install copied bin")
	}
	if trust.GoModuleTrusted("user", "hello", got.SourceSHA256) {
		t.Fatal("legacy name trust authorized the hash")
	}
	if len(got.Permissions) != 2 || got.Permissions[0] != "tool.deny" {
		t.Fatalf("permissions %+v", got.Permissions)
	}
	name, err := ConfirmLocalTrust(got.Root, "user", got.SourceSHA256, trust)
	if err != nil || name != "hello" {
		t.Fatalf("confirm %s %v", name, err)
	}
	if !trust.GoModuleTrusted("user", "hello", got.SourceSHA256) {
		t.Fatal("confirm did not bind the hash")
	}
	grants := trust.AdvancedGrants("user", "hello", got.SourceSHA256)
	if len(grants) != 2 || grants[1] != "prompt.append" {
		t.Fatalf("grants %+v", grants)
	}
	rec, ok := trust.Record("user", "hello", got.SourceSHA256)
	if !ok || rec.Channel != "local" {
		t.Fatalf("record %+v %v", rec, ok)
	}
}

func TestPrepareLocalInstallRejectsZipSlipAndFileGit(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "bad.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("nope")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	_, err = PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "zip", Source: zipPath, Scope: "user", UserRoot: t.TempDir(),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "zip slip") {
		t.Fatalf("zip slip err %v", err)
	}
	_, err = PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "git", Source: "file:///tmp/plugin", Scope: "user", UserRoot: t.TempDir(),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "git url") {
		t.Fatalf("file git err %v", err)
	}
}

func TestPrepareLocalInstallKeepsDataOnUpgrade(t *testing.T) {
	src := t.TempDir()
	mustWrite(t, filepath.Join(src, "plugin.yaml"), goModuleYAML("hello"))
	mustWrite(t, filepath.Join(src, "main.go"), "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(src, "data", "note.txt"), "from-source")
	userRoot := t.TempDir()
	first, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: userRoot,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(first.Root, "data", "note.txt"), "kept")
	mustWrite(t, filepath.Join(src, "main.go"), "package main\nfunc main() { println(1) }\n")
	second, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: userRoot,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(second.Root, "data", "note.txt"))
	if err != nil || string(blob) != "kept" {
		t.Fatalf("data %q %v", blob, err)
	}
	if second.SourceSHA256 == first.SourceSHA256 {
		t.Fatal("source edit did not change the hash")
	}
}

func TestScanInstalledMarksUserRowShadowed(t *testing.T) {
	userRoot := t.TempDir()
	projectRoot := t.TempDir()
	for _, root := range []string{userRoot, projectRoot} {
		dir := filepath.Join(root, "hello")
		mustWrite(t, filepath.Join(dir, "plugin.yaml"), goModuleYAML("hello"))
		mustWrite(t, filepath.Join(dir, "main.go"), "package main\nfunc main() {}\n")
	}
	rows := ScanInstalled(userRoot, projectRoot, nil)
	if len(rows) != 2 {
		t.Fatalf("rows %d", len(rows))
	}
	var user, project InstalledPlugin
	for _, row := range rows {
		if row.Scope == "user" {
			user = row
		}
		if row.Scope == "project" {
			project = row
		}
	}
	if !user.Shadowed || project.Shadowed {
		t.Fatalf("shadow user=%v project=%v", user.Shadowed, project.Shadowed)
	}
	if user.Status != StatusUntrusted || project.Status != StatusUntrusted {
		t.Fatalf("status %s %s", user.Status, project.Status)
	}
}

func TestPrepareRejectsCompileInProgress(t *testing.T) {
	src := t.TempDir()
	mustWrite(t, filepath.Join(src, "plugin.yaml"), goModuleYAML("hello"))
	mustWrite(t, filepath.Join(src, "main.go"), "package main\nfunc main() {}\n")
	userRoot := t.TempDir()
	first, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: userRoot,
	}, &TrustStore{trusted: map[string]bool{}, filePath: filepath.Join(t.TempDir(), "t.json")})
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteModuleState(first.Root, ModuleState{Enabled: true, Status: StatusCompiling}); err != nil {
		t.Fatal(err)
	}
	_, err = PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "dir", Source: src, Scope: "user", UserRoot: userRoot,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "compiling") {
		t.Fatalf("err %v", err)
	}
}

func TestPrepareLocalInstallGitClonesBesideTheStage(t *testing.T) {
	prev := cloneGitFn
	t.Cleanup(func() { cloneGitFn = prev })
	var cloned string
	cloneGitFn = func(_ context.Context, url, dest string) error {
		if url != "https://example.com/hello.git" {
			return fmt.Errorf("url %s", url)
		}
		cloned = dest
		if strings.Contains(filepath.ToSlash(dest), "maclaw-plugin-stage-") {
			return fmt.Errorf("clone dest is inside the stage: %s", dest)
		}
		mustWrite(t, filepath.Join(dest, "plugin.yaml"), goModuleYAML("hello"))
		mustWrite(t, filepath.Join(dest, "main.go"), "package main\nfunc main() {}\n")
		mustWrite(t, filepath.Join(dest, "bin", "plugin.exe"), "stale")
		return nil
	}
	got, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "git", Source: "https://example.com/hello.git", Scope: "user", UserRoot: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.TrustRequired || got.Name != "hello" || got.SourceSHA256 == "" {
		t.Fatalf("%+v", got)
	}
	if cloned == "" {
		t.Fatal("clone was not called")
	}
	if _, err := os.Stat(filepath.Join(got.Root, "main.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(got.Root, "bin", "plugin.exe")); !os.IsNotExist(err) {
		t.Fatal("git install copied bin")
	}
}
