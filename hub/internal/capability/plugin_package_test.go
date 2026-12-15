package capability_test

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/capability"
	storesqlite "github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
	_ "modernc.org/sqlite"
)

func TestPluginPackageSaveKeepsApprovedDistinctFromPermissions(t *testing.T) {
	ctx := context.Background()
	db := openPluginPackageDB(t)
	svc := capability.NewService(db)
	created, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
		ID:             "cap-plugin-1",
		CapabilityType: "plugin",
		CapabilityID:   "hello",
		DisplayName:    "Hello",
		GlobalKey:      "plugin-hello",
		Status:         "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zwFile, err := zw.Create("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zwFile.Write([]byte("name: hello\ntype: go_module\nmanifest_version: 1\n")); err != nil {
		t.Fatal(err)
	}
	zwMod, err := zw.Create("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zwMod.Write([]byte("module example.com/plugin\n\ngo 1.22\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zip := zipBuf.Bytes()
	if err := svc.SavePluginPackage(ctx, created.ID, capability.PluginPackageInput{
		Zip:       zip,
		Checksum:  "abc",
		Signature: "ed25519:key:sig",
		Approved:  []string{"prompt.append", "tool.deny", "tool.deny", "not-a-permission"},
	}); err == nil || !strings.Contains(err.Error(), "unknown advanced permission") {
		t.Fatal(err)
	}
	if err := svc.SavePluginPackage(ctx, created.ID, capability.PluginPackageInput{
		Zip:       zip,
		Checksum:  "abc",
		Signature: "ed25519:key:sig",
		Approved:  []string{"prompt.append", "tool.deny", "tool.deny"},
	}); err != nil {
		t.Fatal(err)
	}
	rec, err := svc.ReadPluginPackage(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(rec.Zip) != string(zip) || rec.PermissionsJSON != "{}" || rec.ApprovedPermissions != `["prompt.append","tool.deny"]` {
		t.Fatalf("record zip=%q perms=%s approved=%s url=%s", rec.Zip, rec.PermissionsJSON, rec.ApprovedPermissions, rec.PackageURL)
	}
	if rec.PackageURL != "/api/v1/plugins/"+created.ID+"/download" {
		t.Fatal(rec.PackageURL)
	}
	versions, err := svc.ListVersions(ctx, created.ID)
	if err != nil || len(versions) != 1 {
		t.Fatalf("versions %+v %v", versions, err)
	}
	if string(versions[0].ApprovedPermissions) != `["prompt.append","tool.deny"]` || versions[0].PermissionsJSON != "{}" {
		t.Fatalf("version approved=%s permissions=%s", versions[0].ApprovedPermissions, versions[0].PermissionsJSON)
	}
	if _, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
		ID:                created.ID,
		CapabilityType:    "plugin",
		CapabilityID:      "hello",
		DisplayName:       "Hello",
		GlobalKey:         "plugin-hello",
		Version:           "1",
		VersionKey:        "1",
		PermissionsJSON:   `{"note":"changed"}`,
		SetCurrentVersion: true,
		VersionStatus:     "approved",
	}); err != nil {
		t.Fatal(err)
	}
	rec, err = svc.ReadPluginPackage(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(rec.Zip) != string(zip) || rec.ApprovedPermissions != `["prompt.append","tool.deny"]` || rec.PermissionsJSON != `{"note":"changed"}` {
		t.Fatalf("upsert clobbered package %+v", rec)
	}
	if _, err := db.Exec(`UPDATE capability_versions SET approved_permissions=? WHERE capability_ref=?`, "{}", created.ID); err != nil {
		t.Fatal(err)
	}
	rec, err = svc.ReadPluginPackage(ctx, created.ID)
	if err != nil || rec.ApprovedPermissions != "{}" {
		t.Fatalf("stored object %q %v", rec.ApprovedPermissions, err)
	}
	versions, err = svc.ListVersions(ctx, created.ID)
	if err != nil || string(versions[0].ApprovedPermissions) != "{}" || versions[0].PermissionsJSON != `{"note":"changed"}` {
		t.Fatalf("list mixed the columns %+v %v", versions, err)
	}
	var empty json.RawMessage
	if err := json.Unmarshal(versions[0].ApprovedPermissions, &empty); err != nil {
		t.Fatal(err)
	}
}

func openPluginPackageDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA busy_timeout=3000`); err != nil {
		t.Fatal(err)
	}
	if err := storesqlite.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	return db
}
