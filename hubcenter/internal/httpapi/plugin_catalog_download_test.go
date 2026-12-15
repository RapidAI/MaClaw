package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/plugincatalog"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	_ "modernc.org/sqlite"
)

func testPluginCatalogZip(t *testing.T, tag string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("name: " + tag + "\ntype: go_module\nmanifest_version: 1\n")); err != nil {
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

func TestPluginDownloadHeadersAndAnonymous401(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	store, err := skillmarket.NewStore(db, db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	user := &skillmarket.SkillMarketUser{
		ID: "buyer-1", Email: "buyer@example.test", Status: "verified",
		Credits: 100, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(context.Background(), &skillmarket.Session{
		Token: "sess-1", UserID: user.ID, Email: user.Email,
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	handlers := NewPluginCatalogHandlers(db, skillmarket.NewCreditsService(store), skillmarket.NewAuthService(store, nil, "http://example.test"))
	freeZip := testPluginCatalogZip(t, "free-zip")
	free, err := handlers.svc.SaveCatalog(context.Background(), plugincatalog.Package{
		Name: "free-plugin", Pricing: "free", Zip: freeZip, Signature: "ed25519:aa:bb",
	}, []string{"tool.deny"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE hc_plugin_catalog SET approved_permissions=? WHERE id=?`, "{}", free.ID); err != nil {
		t.Fatal(err)
	}
	paidZip := testPluginCatalogZip(t, "paid-zip")
	paid, err := handlers.svc.SaveCatalog(context.Background(), plugincatalog.Package{
		Name: "paid-plugin", Pricing: "paid", Price: 9, Zip: paidZip,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/plugins/{id}/download", handlers.download)

	anon := httptest.NewRecorder()
	mux.ServeHTTP(anon, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+free.ID+"/download", nil))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous %d %s", anon.Code, anon.Body.String())
	}

	unowned := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+paid.ID+"/download", nil)
	req.Header.Set("Authorization", "Bearer sess-1")
	mux.ServeHTTP(unowned, req)
	if unowned.Code != http.StatusNotFound {
		t.Fatalf("unowned %d %s", unowned.Code, unowned.Body.String())
	}
	if unowned.Body.String() == string(paidZip) {
		t.Fatal("unowned paid returned zip bytes")
	}

	ok := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+free.ID+"/download", nil)
	req.Header.Set("Authorization", "Bearer sess-1")
	mux.ServeHTTP(ok, req)
	if ok.Code != http.StatusOK || ok.Body.String() != string(freeZip) {
		t.Fatalf("download %d %q", ok.Code, ok.Body.String())
	}
	if ok.Header().Get("Content-Type") != "application/zip" {
		t.Fatal(ok.Header().Get("Content-Type"))
	}
	if ok.Header().Get("X-Maclaw-Package-Sha256") == "" || ok.Header().Get("X-Maclaw-Package-Signature") != "ed25519:aa:bb" {
		t.Fatalf("headers %v", ok.Header())
	}
	if ok.Header().Get("X-Maclaw-Approved-Permissions") != "{}" {
		t.Fatalf("approved %q", ok.Header().Get("X-Maclaw-Approved-Permissions"))
	}
}
