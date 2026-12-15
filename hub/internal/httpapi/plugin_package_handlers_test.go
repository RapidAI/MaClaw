package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/capability"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	storesqlite "github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
	_ "modernc.org/sqlite"
)

type pluginViewerStub struct{}

func (pluginViewerStub) AuthenticateViewer(ctx context.Context, raw string) (*auth.ViewerPrincipal, error) {
	if raw != "viewer-ok" {
		return nil, errors.New("sign in required")
	}
	return &auth.ViewerPrincipal{TenantID: store.DefaultTenantID, UserID: "viewer-1", Email: "viewer@example.test"}, nil
}

func TestPluginPackageDownloadRequiresViewer(t *testing.T) {
	db := openPluginPackageHTTPDB(t)
	svc := capability.NewService(db)
	created, err := svc.UpsertCapability(context.Background(), capability.UpsertCapabilityInput{
		ID: "cap-plugin-http", CapabilityType: "plugin", CapabilityID: "hello",
		DisplayName: "Hello", GlobalKey: "plugin-hello-http", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	pkgZip := pluginPackageZipBytes(t)
	body, _ := json.Marshal(map[string]any{
		"package_zip_base64":   base64.StdEncoding.EncodeToString(pkgZip),
		"package_checksum":     "abc",
		"package_signature":    "ed25519:aa:bb",
		"approved_permissions": []string{"tool.deny"},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/admin/capabilities/{id}/plugin-package", AdminSavePluginPackageHandler(svc))
	mux.HandleFunc("GET /api/v1/plugins/{id}/download", PluginPackageDownloadHandler(svc, pluginViewerStub{}))
	save := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/capabilities/"+created.ID+"/plugin-package", bytes.NewReader(body))
	mux.ServeHTTP(save, req)
	if save.Code != http.StatusOK {
		t.Fatalf("save %d %s", save.Code, save.Body.String())
	}

	anon := httptest.NewRecorder()
	mux.ServeHTTP(anon, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+created.ID+"/download", nil))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d %s", anon.Code, anon.Body.String())
	}
	skill := httptest.NewRecorder()
	skillReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+created.ID+"/download", nil)
	skillReq.Header.Set("Authorization", "Bearer skill-market-token")
	mux.ServeHTTP(skill, skillReq)
	if skill.Code != http.StatusUnauthorized {
		t.Fatalf("skill token %d %s", skill.Code, skill.Body.String())
	}
	ok := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+created.ID+"/download", nil)
	okReq.Header.Set("Authorization", "Bearer viewer-ok")
	mux.ServeHTTP(ok, okReq)
	if ok.Code != http.StatusOK || !bytes.Equal(ok.Body.Bytes(), pkgZip) || ok.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("download %d %q type %s", ok.Code, ok.Body.String(), ok.Header().Get("Content-Type"))
	}
}

func pluginPackageZipBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("name: hello\ntype: go_module\nmanifest_version: 1\n")); err != nil {
		t.Fatal(err)
	}
	mod, err := zw.Create("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mod.Write([]byte("module example.com/plugin\n\ngo 1.22\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAdminSavePluginPackageRejectsInvalidZip(t *testing.T) {
	db := openPluginPackageHTTPDB(t)
	svc := capability.NewService(db)
	created, err := svc.UpsertCapability(context.Background(), capability.UpsertCapabilityInput{
		ID: "cap-plugin-bad-zip", CapabilityType: "plugin", CapabilityID: "hello",
		DisplayName: "Hello", GlobalKey: "plugin-hello-bad-zip", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"package_zip_base64":   base64.StdEncoding.EncodeToString([]byte("not-a-zip")),
		"package_checksum":     "abc",
		"package_signature":    "ed25519:aa:bb",
		"approved_permissions": []string{"tool.deny"},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/admin/capabilities/{id}/plugin-package", AdminSavePluginPackageHandler(svc))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/capabilities/"+created.ID+"/plugin-package", bytes.NewReader(body))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid zip %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminSavePluginPackageRejectsOversizedBody(t *testing.T) {
	db := openPluginPackageHTTPDB(t)
	svc := capability.NewService(db)
	created, err := svc.UpsertCapability(context.Background(), capability.UpsertCapabilityInput{
		ID: "cap-plugin-too-large", CapabilityType: "plugin", CapabilityID: "hello",
		DisplayName: "Hello", GlobalKey: "plugin-hello-too-large", Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"package_zip_base64":"` + strings.Repeat("A", pluginPackageBodyLimit+1) + `"}`)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/admin/capabilities/{id}/plugin-package", AdminSavePluginPackageHandler(svc))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/capabilities/"+created.ID+"/plugin-package", bytes.NewReader(body))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body %d %s", rec.Code, rec.Body.String())
	}
}

func TestPluginPackageAdminRequiresTenantAdmin(t *testing.T) {
	called := false
	handler := RequireTenantAdmin(func(http.ResponseWriter, *http.Request) { called = true })
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/capabilities/x/plugin-package", nil))
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("tenant admin %d called %v", rec.Code, called)
	}
	blob, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(blob)
	if !strings.Contains(text, `mux.HandleFunc("GET /api/v1/plugins/{id}/download", PluginPackageDownloadHandler(capabilitySvc, identity))`) {
		t.Fatal("enterprise plugin download route is missing")
	}
	if !strings.Contains(text, `mux.HandleFunc("POST /api/admin/capabilities/{id}/plugin-package", requireTenantAdmin(AdminSavePluginPackageHandler(capabilitySvc)))`) {
		t.Fatal("plugin package admin route is not behind tenant admin")
	}
	if !strings.Contains(text, `mux.HandleFunc("GET /api/v1/skills/{id}/download"`) {
		t.Fatal("skill download route is missing")
	}
}

func TestImportFreePluginDoesNotInstall(t *testing.T) {
	got, err := importFreeHubCenterCapabilityForIntent(context.Background(), nil, nil, capabilityInstallIntentRequest{
		CapabilityType: "plugin",
		Pricing:        "free",
		CapabilityID:   "hello",
	})
	if got != nil || err != nil {
		t.Fatalf("plugin import %+v %v", got, err)
	}
}

func openPluginPackageHTTPDB(t *testing.T) *sql.DB {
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
