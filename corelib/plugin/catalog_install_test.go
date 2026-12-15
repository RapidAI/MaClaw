package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogInstallRejectsNonArrayApproval(t *testing.T) {
	parent := t.TempDir()
	zipBytes := catalogSourceZip(t, catalogYAML("hello", nil), false)
	for _, raw := range []string{"", "null", "{}", `{"permissions":[]}`} {
		_, err := PrepareCatalogInstall(parent, "user", zipBytes, raw)
		if !errors.Is(err, ErrAdvancedPermissionNotApproved) {
			t.Fatalf("approved %q err %v", raw, err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("stage left behind: %+v %v", entries, err)
	}
}

func TestCatalogInstallSubsetFailureLeavesNoTrust(t *testing.T) {
	parent := t.TempDir()
	trust := OpenTrustFile(filepath.Join(t.TempDir(), "trusted.json"))
	zipBytes := catalogSourceZip(t, catalogYAML("hello", []string{"tool.deny", "prompt.append"}), false)
	_, err := PrepareCatalogInstall(parent, "user", zipBytes, `["tool.deny"]`)
	if !errors.Is(err, ErrAdvancedPermissionNotApproved) {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(parent, "hello")); !os.IsNotExist(statErr) {
		t.Fatal("subset failure left a tree")
	}
	if _, ok := trust.NamedRecord("user", "hello"); ok {
		t.Fatal("subset failure wrote a trust record")
	}
}

func TestCatalogInstallConfirmsIntersectionOnly(t *testing.T) {
	parent := t.TempDir()
	trust := OpenTrustFile(filepath.Join(t.TempDir(), "trusted.json"))
	zipBytes := catalogSourceZip(t, catalogYAML("hello", []string{"tool.deny"}), false)
	got, err := PrepareCatalogInstall(parent, "user", zipBytes, `["tool.deny","prompt.append"]`)
	if err != nil {
		t.Fatal(err)
	}
	if !got.TrustRequired || got.Status != StatusUntrusted || len(got.Permissions) != 1 || got.Permissions[0] != "tool.deny" {
		t.Fatalf("prepared %+v", got)
	}
	if _, ok := trust.NamedRecord("user", "hello"); ok {
		t.Fatal("prepare granted trust before confirm")
	}
	st, err := ReadModuleState(got.Root)
	if err != nil || st.InstallChannel != "catalog" || len(st.ApprovedPermissions) != 2 || st.ApprovedPermissions[1] != "prompt.append" {
		t.Fatalf("state %+v %v", st, err)
	}
	if _, err := ConfirmLocalTrust(got.Root, "user", got.SourceSHA256, trust); err == nil || !strings.Contains(err.Error(), "catalog install is not a local grant") {
		t.Fatal(err)
	}
	if _, ok := trust.NamedRecord("user", "hello"); ok {
		t.Fatal("local confirm minted a catalog grant")
	}
	name, err := ConfirmCatalogTrust(got.Root, "user", got.SourceSHA256, trust)
	if err != nil || name != "hello" {
		t.Fatal(err)
	}
	rec, ok := trust.Record("user", "hello", got.SourceSHA256)
	if !ok || rec.Channel != "catalog" || len(rec.AdvancedGrants) != 1 || rec.AdvancedGrants[0] != "tool.deny" {
		t.Fatalf("record %+v %v", rec, ok)
	}
	st, err = ReadModuleState(got.Root)
	if err != nil || st.InstallChannel != "catalog" || st.Status != StatusCompiling || len(st.ApprovedPermissions) != 2 {
		t.Fatalf("confirmed state %+v %v", st, err)
	}
	if _, _, err := SetEnabled(got.Root, "user", false, trust); err != nil {
		t.Fatal(err)
	}
	st, err = ReadModuleState(got.Root)
	if err != nil || st.InstallChannel != "catalog" || st.Status != StatusDisabled || len(st.ApprovedPermissions) != 2 {
		t.Fatalf("disable dropped catalog state %+v %v", st, err)
	}
}

func TestCatalogInstallRejectsExecutable(t *testing.T) {
	parent := t.TempDir()
	zipBytes := catalogSourceZip(t, catalogYAML("hello", nil), true)
	_, err := PrepareCatalogInstall(parent, "user", zipBytes, "[]")
	if err == nil || !strings.Contains(err.Error(), "executable") {
		t.Fatal(err)
	}
	local := t.TempDir()
	path := filepath.Join(t.TempDir(), "local.zip")
	if err := os.WriteFile(path, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := PrepareLocalInstall(context.Background(), LocalInstallRequest{
		Kind: "zip", Source: path, Scope: "user", UserRoot: local,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(got.Root, "plugin.exe")); statErr != nil {
		t.Fatal(statErr)
	}
	st, err := ReadModuleState(got.Root)
	if err != nil || st.InstallChannel == "catalog" {
		t.Fatalf("local zip channel %+v %v", st, err)
	}
}

func TestCatalogSupervisorSkipsUngrantedMutation(t *testing.T) {
	supervisor := NewGoModuleSupervisor(nil)
	supervisor.live["hello"] = &LivePlugin{Name: "hello", Grants: []string{"prompt.append"}, Session: &Session{}}
	denied, err := supervisor.Decide(context.Background(), "hello", "echo", map[string]any{"text": "hi"})
	if denied || err != nil {
		t.Fatalf("missing tool.deny called the session: %v %v", denied, err)
	}
	supervisor.live["bare"] = &LivePlugin{Name: "bare", Grants: []string{"prompt.append"}}
	if _, err := supervisor.PromptAppend(context.Background(), "bare"); err == nil {
		t.Fatal("a granted call with no session must fail instead of skipping")
	}
	if text, err := supervisor.RewriteResult(context.Background(), "other", "echo", "kept"); text != "" || err != nil {
		t.Fatalf("unknown plugin %q %v", text, err)
	}
}

func catalogYAML(name string, permissions []string) string {
	body := "name: " + name + "\nmanifest_version: 1\ntype: go_module\n"
	if len(permissions) > 0 {
		body += "permissions:\n"
		for _, name := range permissions {
			body += "  - " + name + "\n"
		}
	}
	return body + "go_module:\n  module: example.com/hello\n  entry: .\n  go: \"1.22\"\n"
}

func catalogSourceZip(t *testing.T, yaml string, withExe bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) {
		t.Helper()
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	write("plugin.yaml", yaml)
	write("go.mod", "module example.com/hello\n\ngo 1.22\n")
	write("main.go", "package main\nfunc main() {}\n")
	if withExe {
		write("plugin.exe", "not-a-real-binary")
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
