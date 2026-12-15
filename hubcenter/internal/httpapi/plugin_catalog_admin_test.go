package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/plugincatalog"
	_ "modernc.org/sqlite"
)

func TestPluginCatalogAdminVisibilityControlsPublicList(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	handlers := NewPluginCatalogHandlers(db, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/plugins", handlers.list)
	mux.HandleFunc("GET /api/admin/plugin-catalog", handlers.adminList)
	mux.HandleFunc("POST /api/admin/plugin-catalog", handlers.adminSave)
	mux.HandleFunc("POST /api/admin/plugin-catalog/visibility", handlers.adminSetVisibility)

	body, _ := json.Marshal(map[string]any{
		"name":                 "hidden-plugin",
		"pricing":              "free",
		"visible":              false,
		"source_url":           "https://github.com/example/plugin.git",
		"package_zip_base64":   base64.StdEncoding.EncodeToString(testPluginCatalogZip(t, "hidden")),
		"approved_permissions": []string{},
	})
	save := httptest.NewRecorder()
	mux.ServeHTTP(save, httptest.NewRequest(http.MethodPost, "/api/admin/plugin-catalog", bytes.NewReader(body)))
	if save.Code != http.StatusOK {
		t.Fatalf("save %d %s", save.Code, save.Body.String())
	}
	var saved plugincatalog.CatalogItem
	if err := json.Unmarshal(save.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatalf("saved %s %v", save.Body.String(), err)
	}

	public := httptest.NewRecorder()
	mux.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	if public.Code != http.StatusOK || !strings.Contains(public.Body.String(), `"items":[]`) {
		t.Fatalf("hidden row visible publicly: %d %s", public.Code, public.Body.String())
	}

	admin := httptest.NewRecorder()
	mux.ServeHTTP(admin, httptest.NewRequest(http.MethodGet, "/api/admin/plugin-catalog", nil))
	if admin.Code != http.StatusOK || !strings.Contains(admin.Body.String(), `"visible":false`) || strings.Contains(admin.Body.String(), "package_zip") {
		t.Fatalf("admin list %d %s", admin.Code, admin.Body.String())
	}

	visBody, _ := json.Marshal(map[string]any{"id": saved.ID, "visible": true})
	vis := httptest.NewRecorder()
	mux.ServeHTTP(vis, httptest.NewRequest(http.MethodPost, "/api/admin/plugin-catalog/visibility", bytes.NewReader(visBody)))
	if vis.Code != http.StatusOK {
		t.Fatalf("visibility %d %s", vis.Code, vis.Body.String())
	}

	public = httptest.NewRecorder()
	mux.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	if public.Code != http.StatusOK || !strings.Contains(public.Body.String(), "hidden-plugin") {
		t.Fatalf("republished row missing: %d %s", public.Code, public.Body.String())
	}

	missingID := httptest.NewRecorder()
	mux.ServeHTTP(missingID, httptest.NewRequest(http.MethodPost, "/api/admin/plugin-catalog/visibility", bytes.NewReader([]byte(`{"id":"missing","visible":false}`))))
	if missingID.Code != http.StatusNotFound {
		t.Fatalf("missing id %d %s", missingID.Code, missingID.Body.String())
	}

	invalidBody, _ := json.Marshal(map[string]any{
		"name":               "bad-source",
		"pricing":            "free",
		"source_url":         "file:///tmp/plugin",
		"package_zip_base64": base64.StdEncoding.EncodeToString(testPluginCatalogZip(t, "bad-source")),
	})
	invalid := httptest.NewRecorder()
	mux.ServeHTTP(invalid, httptest.NewRequest(http.MethodPost, "/api/admin/plugin-catalog", bytes.NewReader(invalidBody)))
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid source_url %d %s", invalid.Code, invalid.Body.String())
	}

	blob, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	router := string(blob)
	for _, want := range []string{
		`mux.HandleFunc("GET /api/admin/plugin-catalog", RequireAdmin(adminService, pluginCatalogHandlers.adminList))`,
		`mux.HandleFunc("POST /api/admin/plugin-catalog/visibility", RequireAdmin(adminService, pluginCatalogHandlers.adminSetVisibility))`,
	} {
		if !strings.Contains(router, want) {
			t.Fatalf("admin route missing or not behind RequireAdmin: %s", want)
		}
	}
}
