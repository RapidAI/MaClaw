package enterpriseknowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func ontologyPublishDoc() knowledge.OntologyPublishDocument {
	return knowledge.OntologyPublishDocument{
		Format:          knowledge.OntologyPackageFormat,
		Revision:        4,
		PublisherUserID: "kept-publisher",
		Metrics: []knowledge.OntologyPublishMetric{{
			Name:              "销售额",
			SourceContentHash: "abc",
			SheetKey:          "sheet",
			Grain:             knowledge.OntologyPublishGrain{GroupBy: []string{}},
		}},
	}
}

func readBaselineJSON(t *testing.T, dir, assetID string) string {
	t.Helper()
	db, err := sql.Open("sqlite", KnowledgeDBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT document_json FROM kb_ontology_published_baselines WHERE asset_id = ?`, assetID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func countCells(t *testing.T, dir string) int {
	t.Helper()
	db, err := sql.Open("sqlite", KnowledgeDBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var name string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'kb_cells'`).Scan(&name)
	if err == sql.ErrNoRows {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM kb_cells`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOntologyPublishOpenCreatesBaselineNotTerms(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	store := client.Store()
	if store == nil || store.DataOntologyEnabled() {
		t.Fatal("open enabled the ontology switch or returned no store")
	}
	baseline, err := store.HasPublishedOntologyBaseline(ctx)
	if err != nil || !baseline {
		t.Fatalf("baseline exists=%v err=%v", baseline, err)
	}
	working, err := store.HasOntologyWorkingTables(ctx)
	if err != nil || working {
		t.Fatalf("working tables exists=%v err=%v", working, err)
	}
}

func TestOntologyPublishEnsureStoreHealsBaseline(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	db, err := sql.Open("sqlite", KnowledgeDBPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE kb_ontology_published_baselines`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()
	store, err := client.EnsureStore()
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := store.HasPublishedOntologyBaseline(ctx)
	if err != nil || !baseline {
		t.Fatalf("healed baseline exists=%v err=%v", baseline, err)
	}
	working, err := store.HasOntologyWorkingTables(ctx)
	if err != nil || working {
		t.Fatalf("working tables exists=%v err=%v", working, err)
	}

	metaDir := t.TempDir()
	meta, err := OpenMetaOnly(metaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = meta.Close() })
	opened, err := meta.EnsureStore()
	if err != nil {
		t.Fatal(err)
	}
	baseline, err = opened.HasPublishedOntologyBaseline(ctx)
	if err != nil || !baseline {
		t.Fatalf("meta ensure baseline exists=%v err=%v", baseline, err)
	}
	working, err = opened.HasOntologyWorkingTables(ctx)
	if err != nil || working {
		t.Fatalf("meta ensure working exists=%v err=%v", working, err)
	}
}

func TestOntologySidecarLogOmitsDocumentFragment(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	const leak = "龘"
	rawDoc := []byte(`{"revision":` + leak + `}`)
	sum := sha256.Sum256(rawDoc)
	ontDigest := hex.EncodeToString(sum[:])
	pkg := []byte(`{"type":"source","data":{"id":"asset","kind":"text","uri":"knowledge://text/asset","title":"Asset","content_hash":"asset","status":"parsed"}}` + "\n")
	pkgSum := sha256.Sum256(pkg)
	pkgDigest := hex.EncodeToString(pkgSum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/digital-assets/sync/pull":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ops":[{"rev":1,"op":"replace_snapshot","package_url":"/pkg/1","package_sha256":"` + pkgDigest + `","package_bytes":` + strconv.Itoa(len(pkg)) + `,"content_hash":"asset","ontology_url":"/ont/1","ontology_sha256":"` + ontDigest + `","ontology_bytes":` + strconv.Itoa(len(rawDoc)) + `}]}`))
		case "/pkg/1":
			_, _ = w.Write(pkg)
		case "/ont/1":
			_, _ = w.Write(rawDoc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	agent := NewSyncAgent(client, func() (string, string, error) { return srv.URL, "tok", nil }, "dev")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if err := agent.syncLibrary(ctx, srv.URL, "tok", "lib_leak", "Leak", 1, "asset", "fp", true); err != nil {
		t.Fatal(err)
	}
	logged := buf.String()
	if strings.Contains(logged, leak) || !strings.Contains(logged, "reason=sidecar_document") {
		t.Fatalf("log = %s", logged)
	}
}

func TestOntologyPublishSidecarFailureKeepsBaseline(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	doc := ontologyPublishDoc()
	if err := client.Store().UpsertPublishedOntologyBaseline(ctx, doc, knowledge.OntologyAssetKindLibrary, "lib_fail", doc.Revision); err != nil {
		t.Fatal(err)
	}
	pkg := []byte(`{"type":"source","data":{"id":"asset","kind":"text","uri":"knowledge://text/asset","title":"Asset","content_hash":"asset","status":"parsed"}}` + "\n")
	sum := sha256.Sum256(pkg)
	digest := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/digital-assets/sync/pull":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ops":[{"rev":1,"op":"replace_snapshot","package_url":"/pkg/1","package_sha256":"` + digest + `","package_bytes":` + strconv.Itoa(len(pkg)) + `,"content_hash":"asset","ontology_url":"/ont/1","ontology_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","ontology_bytes":4}]}`))
		case "/pkg/1":
			_, _ = w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	agent := NewSyncAgent(client, func() (string, string, error) { return srv.URL, "tok", nil }, "dev")
	binds := 0
	agent.SetPersonalOntologyBinder(func(ctx context.Context, libraryID string, rev int64, document []byte) error {
		binds++
		return nil
	})
	knowledge.ResetOntologyRebindPersonalSteps()
	if err := agent.syncLibrary(ctx, srv.URL, "tok", "lib_fail", "Fail", 1, "asset", "fp", true); err != nil {
		t.Fatal(err)
	}
	var lastRev int64
	if err := client.meta.QueryRow(`SELECT last_rev FROM enterprise_library_state WHERE library_id = 'lib_fail'`).Scan(&lastRev); err != nil {
		t.Fatal(err)
	}
	if lastRev != 1 {
		t.Fatalf("last_rev = %d", lastRev)
	}
	raw := readBaselineJSON(t, dir, "lib_fail")
	if !strings.Contains(raw, "kept-publisher") {
		t.Fatalf("baseline replaced: %s", raw)
	}
	if binds != 0 || knowledge.OntologyRebindPersonalSteps() != 0 {
		t.Fatalf("binds=%d steps=%d", binds, knowledge.OntologyRebindPersonalSteps())
	}
}

func TestOntologyPublishSidecarUpsertsBaselineWithoutCells(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	doc := ontologyPublishDoc()
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawDoc)
	ontDigest := hex.EncodeToString(sum[:])
	pkg := []byte(`{"type":"source","data":{"id":"asset","kind":"text","uri":"knowledge://text/asset","title":"Asset","content_hash":"asset","status":"parsed"}}` + "\n")
	pkgSum := sha256.Sum256(pkg)
	pkgDigest := hex.EncodeToString(pkgSum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/digital-assets/sync/pull":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ops":[{"rev":2,"op":"replace_snapshot","package_url":"/pkg/2","package_sha256":"` + pkgDigest + `","package_bytes":` + strconv.Itoa(len(pkg)) + `,"content_hash":"asset","ontology_url":"/ont/2","ontology_sha256":"` + ontDigest + `","ontology_bytes":` + strconv.Itoa(len(rawDoc)) + `}]}`))
		case "/pkg/2":
			_, _ = w.Write(pkg)
		case "/ont/2":
			_, _ = w.Write(rawDoc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	agent := NewSyncAgent(client, func() (string, string, error) { return srv.URL, "tok", nil }, "dev")
	var got []byte
	agent.SetPersonalOntologyBinder(func(ctx context.Context, libraryID string, rev int64, document []byte) error {
		if libraryID != "lib_ok" || rev != 2 {
			t.Fatalf("binder library=%s rev=%d", libraryID, rev)
		}
		got = append([]byte(nil), document...)
		return nil
	})
	knowledge.ResetOntologyRebindPersonalSteps()
	if err := agent.syncLibrary(ctx, srv.URL, "tok", "lib_ok", "Ok", 2, "asset", "fp", true); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(rawDoc) {
		t.Fatalf("binder bytes = %s", got)
	}
	stored := readBaselineJSON(t, dir, "lib_ok")
	if !strings.Contains(stored, "kept-publisher") || !strings.Contains(stored, "销售额") {
		t.Fatalf("baseline = %s", stored)
	}
	if countCells(t, dir) != 0 || knowledge.OntologyRebindPersonalSteps() != 0 {
		t.Fatalf("cells=%d steps=%d", countCells(t, dir), knowledge.OntologyRebindPersonalSteps())
	}
	if _, err := os.Stat(filepath.Join(dir, "ontology", "lib_ok", "rev_2.ontology.json")); err != nil {
		t.Fatal(err)
	}
	if err := client.Store().SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	answer, err := client.Store().OntologyAsk(ctx, knowledge.SearchOptions{Query: "销售额多少"})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Code != "cells_not_in_store" || answer.Value != nil || !answer.DoNotFallBack || countCells(t, dir) != 0 {
		t.Fatalf("answer=%#v cells=%d", answer, countCells(t, dir))
	}
}

func TestOntologyPublishMissingSidecarKeepsBaseline(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	doc := ontologyPublishDoc()
	if err := client.Store().UpsertPublishedOntologyBaseline(ctx, doc, knowledge.OntologyAssetKindLibrary, "lib_plain", doc.Revision); err != nil {
		t.Fatal(err)
	}
	pkg := []byte(`{"type":"source","data":{"id":"asset","kind":"text","uri":"knowledge://text/asset","title":"Asset","content_hash":"asset","status":"parsed"}}` + "\n")
	sum := sha256.Sum256(pkg)
	digest := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/digital-assets/sync/pull":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ops":[{"rev":3,"op":"replace_snapshot","package_url":"/pkg/3","package_sha256":"` + digest + `","package_bytes":` + strconv.Itoa(len(pkg)) + `,"content_hash":"asset"}]}`))
		case "/pkg/3":
			_, _ = w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	agent := NewSyncAgent(client, func() (string, string, error) { return srv.URL, "tok", nil }, "dev")
	binds := 0
	agent.SetPersonalOntologyBinder(func(ctx context.Context, libraryID string, rev int64, document []byte) error {
		binds++
		return nil
	})
	if err := agent.syncLibrary(ctx, srv.URL, "tok", "lib_plain", "Plain", 3, "asset", "fp", true); err != nil {
		t.Fatal(err)
	}
	raw := readBaselineJSON(t, dir, "lib_plain")
	if !strings.Contains(raw, "kept-publisher") || binds != 0 {
		t.Fatalf("baseline=%s binds=%d", raw, binds)
	}
}
