package guiapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corelib "github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestOntologyPublishOversizedDocumentIsNotTruncated(t *testing.T) {
	pkg := &guiKnowledgePackage{
		Manifest: guiKnowledgePackageManifest{
			Format: "maclaw.knowledge.package", Version: 1, PackageID: "kxp_big", Title: "big", Editable: true,
		},
		Sources: []guiKnowledgePackageSource{{Title: "note", Content: "tiny"}},
		Ontology: &knowledge.OntologyPublishDocument{
			Format: knowledge.OntologyPackageFormat, Revision: 1,
			Terms: []knowledge.OntologyPublishTerm{{
				LogicalKey: "fam\n销售额", FamilyKey: "fam", Name: "销售额", NormalizedName: "销售额",
				Description: strings.Repeat("A", knowledge.MaxPublishedOntologyBytes),
			}},
		},
	}
	_, _, err := buildGUIKnowledgeSharePayloadWithinLimits(pkg, nil, knowledgeSharePayloadOptions{})
	if err == nil || !strings.Contains(err.Error(), "不会被截断") || !strings.Contains(err.Error(), "will not be truncated") {
		t.Fatalf("oversized ontology: %v", err)
	}
	if pkg.Ontology == nil || len(pkg.Ontology.Terms) != 1 || pkg.Ontology.Terms[0].Name != "销售额" || len(pkg.Ontology.Terms[0].Description) < knowledge.MaxPublishedOntologyBytes {
		t.Fatal("confirmed ontology was dropped or truncated")
	}
}

func TestOntologyPublishEmptyContentKeepsOntologyUntruncated(t *testing.T) {
	withOntology := &guiKnowledgePackage{
		Manifest: guiKnowledgePackageManifest{Format: "maclaw.knowledge.package", Version: 1, Title: "empty"},
		Sources:  []guiKnowledgePackageSource{{Title: "note", Content: ""}},
		Ontology: &knowledge.OntologyPublishDocument{
			Format: knowledge.OntologyPackageFormat, Revision: 1,
			Terms: []knowledge.OntologyPublishTerm{{
				LogicalKey: "k", FamilyKey: "f", Name: "销售额", NormalizedName: "销售额",
			}},
		},
	}
	_, _, err := marshalGUIKnowledgePackageWithinLimit(withOntology, 32)
	if err == nil || !strings.Contains(err.Error(), "不会被截断") || !strings.Contains(err.Error(), "knowledge package JSON") {
		t.Fatalf("empty content with ontology: %v", err)
	}
	without := &guiKnowledgePackage{
		Manifest: withOntology.Manifest,
		Sources:  []guiKnowledgePackageSource{{Title: "note", Content: ""}},
	}
	_, _, err = marshalGUIKnowledgePackageWithinLimit(without, 32)
	if err == nil || strings.Contains(err.Error(), "不会被截断") {
		t.Fatalf("empty content without ontology: %v", err)
	}
}

func TestOntologyPublishUpdateSwitchOffStaysMetadata(t *testing.T) {
	body := ontologyPublishUpdateBody(t, false)
	if _, ok := body["package_json"]; ok {
		t.Fatalf("switch-off update included a package: %#v", body)
	}
	if body["description"] != "metadata only" {
		t.Fatalf("body = %#v", body)
	}
}

func TestOntologyPublishUpdateSwitchOnPublishesConfirmedOnly(t *testing.T) {
	t.Cleanup(func() { knowledge.SetOntologyCompileHost(nil) })
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"knowledge_id":"kn_ont","title":"销售额表","description":"已确认本体","visibility_scope":"hub","status":"active","share_url":"/hub/knowledge/shares/kn_ont"}`))
	}))
	defer server.Close()
	app := ontologyPublishApp(t, server.URL, true)
	ontologyPublishImportConfirmed(t, app, []byte("金额,备注\n10,a\n10,b\n"))
	if _, err := app.KnowledgeUpdateHubShare(KnowledgeHubShareUpdateRequest{
		KnowledgeID: "kn_ont", Title: "销售额表", Description: "已确认本体",
	}); err != nil {
		t.Fatal(err)
	}
	raw := ontologyPublishOntologyJSON(t, body)
	if !strings.Contains(raw, "销售额") || !strings.Contains(raw, knowledge.OntologyPackageFormat) {
		t.Fatalf("ontology = %s", raw)
	}
	if strings.Contains(raw, "备注") || strings.Contains(raw, `"column_id"`) {
		t.Fatalf("ontology leaked a draft or a column id: %s", raw)
	}
	pkg := body["package_json"].(map[string]any)
	ont := pkg["ontology"].(map[string]any)
	if ont["publisher_user_id"] != "user-pub" {
		t.Fatalf("publisher = %#v", ont["publisher_user_id"])
	}
}

func TestOntologyPublishShareImportKeepsWorkbookHashOffTheTextSource(t *testing.T) {
	doc := knowledge.OntologyPublishDocument{
		Format: knowledge.OntologyPackageFormat, Revision: 2, PublisherUserID: "user-pub",
		Metrics: []knowledge.OntologyPublishMetric{{
			Name: "销售额", SourceContentHash: "workbook-hash-trap", SheetKey: "sheet",
			Grain: knowledge.OntologyPublishGrain{GroupBy: []string{}},
			Expr:  knowledge.OntologyPublishExpr{Op: "sum", Col: &knowledge.OntologyPublishColumnRef{SourceContentHash: "workbook-hash-trap", SheetKey: "sheet", ColumnKey: "amount"}},
		}},
	}
	app := ontologyPublishImportShare(t, doc)
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sources, err := store.ListSources(context.Background(), knowledge.ListSourcesOptions{Limit: 20, IncludeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var text knowledge.Source
	for _, source := range sources {
		if source.Title == "hello note" {
			text = source
		}
	}
	if text.ID == "" || text.ContentHash == "" || text.ContentHash == "workbook-hash-trap" {
		t.Fatalf("text source stored the workbook hash: %+v", sources)
	}
}

func TestOntologyPublishBothArrivalOrdersAskTwenty(t *testing.T) {
	t.Cleanup(func() { knowledge.SetOntologyCompileHost(nil) })
	publisher := ontologyPublishApp(t, "", true)
	csv := []byte("金额,备注\n10,a\n10,b\n")
	doc, publisherColumnID := ontologyPublishImportConfirmed(t, publisher, csv)
	if doc.Metrics[0].SourceContentHash == "" || publisherColumnID == "" {
		t.Fatalf("doc=%#v column=%s", doc, publisherColumnID)
	}

	shareFirst := ontologyPublishImportShare(t, doc)
	ontologyPublishAssertTextHash(t, shareFirst, doc.Metrics[0].SourceContentHash)
	ontologyPublishImportCSV(t, shareFirst, csv)
	ontologyPublishAssertAsk20(t, shareFirst, publisherColumnID, doc.Metrics[0].SourceContentHash)

	// The hub URL has to be on the config seed before the first LoadConfig.
	// A later write to configCache is invisible once that seed is published.
	sheetServer := ontologyPublishShareServer(t, doc)
	t.Cleanup(sheetServer.Close)
	sheetFirst := ontologyPublishApp(t, sheetServer.URL, true)
	ontologyPublishImportCSV(t, sheetFirst, csv)
	ontologyPublishImportShareOnto(t, sheetFirst, doc)
	ontologyPublishAssertAsk20(t, sheetFirst, publisherColumnID, doc.Metrics[0].SourceContentHash)
}

func ontologyPublishSalesHost(ctx context.Context, system, user string) (string, error) {
	var input struct {
		Columns []struct {
			Column string `json:"column"`
			Header string `json:"header"`
		} `json:"columns"`
	}
	if err := json.Unmarshal([]byte(user), &input); err != nil {
		return "", err
	}
	type term struct {
		Column      string   `json:"column"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Synonyms    []string `json:"synonyms"`
	}
	terms := make([]term, 0, len(input.Columns))
	for _, column := range input.Columns {
		name, desc := column.Header, ""
		var synonyms []string
		if column.Header == "金额" {
			name, desc, synonyms = "销售额", "金额合计", []string{"营收"}
		}
		terms = append(terms, term{Column: column.Column, Name: name, Description: desc, Synonyms: synonyms})
	}
	raw, err := json.Marshal(terms)
	return string(raw), err
}

func ontologyPublishApp(t *testing.T, hubURL string, enabled bool) *App {
	t.Helper()
	on := enabled
	return &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:        hubURL,
			RemoteViewerToken:   "viewer-token",
			RemoteUserID:        "user-pub",
			DataOntologyEnabled: &on,
		},
	}
}

func ontologyPublishImportConfirmed(t *testing.T, app *App, csv []byte) (knowledge.OntologyPublishDocument, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "amount.csv")
	if err := os.WriteFile(path, csv, 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	knowledge.SetOntologyCompileHost(ontologyPublishSalesHost)
	imported, err := store.ImportFiles(context.Background(), knowledge.DirectoryImportRequest{
		SaveScope: knowledge.SaveScopePersonal, DistillMode: knowledge.DistillModeRules,
		IncludeExts: []string{".csv"}, MaxFileBytes: 1 << 20,
	}, []string{path})
	_ = store.Close()
	if err != nil {
		t.Fatal(err)
	}
	if imported.ImportedFiles != 1 || imported.FailedFiles != 0 {
		t.Fatalf("import = %+v", imported)
	}
	catalog, err := app.KnowledgeListOntology(KnowledgeOntologyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var termID, metricID string
	for _, term := range catalog.Terms {
		if term.Name == "销售额" {
			termID = term.ID
		}
	}
	for _, metric := range catalog.Metrics {
		if metric.Name == "销售额" {
			metricID = metric.ID
		}
	}
	if termID == "" || metricID == "" {
		t.Fatalf("catalog = %+v", catalog)
	}
	if err := app.KnowledgeConfirmOntologyTerm(KnowledgeOntologyRequest{TermID: termID}); err != nil {
		t.Fatal(err)
	}
	if err := app.KnowledgeConfirmOntologyMetric(KnowledgeOntologyRequest{MetricID: metricID}); err != nil {
		t.Fatal(err)
	}
	catalog, err = app.KnowledgeListOntology(KnowledgeOntologyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	columnID := ontologyPublishMetricColumnID(t, catalog, "销售额", "confirmed")
	store, err = app.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sources, err := store.ListSources(context.Background(), knowledge.ListSourcesOptions{Limit: 5000, IncludeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	pkg, _, err := buildGUIKnowledgePackage(context.Background(), store, cfg, "销售额表", "已确认本体", sources, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Ontology == nil || !pkg.Ontology.Published() || pkg.Ontology.PublisherUserID != "user-pub" {
		t.Fatalf("package ontology = %#v", pkg.Ontology)
	}
	return *pkg.Ontology, columnID
}

func ontologyPublishImportCSV(t *testing.T, app *App, csv []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "amount.csv")
	if err := os.WriteFile(path, csv, 0o644); err != nil {
		t.Fatal(err)
	}
	imported, err := app.KnowledgeImportFiles(context.Background(), knowledge.DirectoryImportRequest{
		SaveScope: knowledge.SaveScopePersonal, DistillMode: knowledge.DistillModeRules,
		IncludeExts: []string{".csv"}, MaxFileBytes: 1 << 20,
	}, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if imported.ImportedFiles != 1 || imported.FailedFiles != 0 {
		t.Fatalf("csv import = %+v", imported)
	}
}

func ontologyPublishImportShare(t *testing.T, doc knowledge.OntologyPublishDocument) *App {
	t.Helper()
	server := ontologyPublishShareServer(t, doc)
	t.Cleanup(server.Close)
	app := ontologyPublishApp(t, server.URL, true)
	ontologyPublishImportShareOnto(t, app, doc)
	return app
}

func ontologyPublishImportShareOnto(t *testing.T, app *App, doc knowledge.OntologyPublishDocument) {
	t.Helper()
	if strings.TrimSpace(app.configCache.RemoteHubURL) == "" {
		server := ontologyPublishShareServer(t, doc)
		t.Cleanup(server.Close)
		app.configCache.RemoteHubURL = server.URL
	}
	result, err := app.KnowledgeImportHubShare(KnowledgeHubShareImportRequest{KnowledgeID: "kn_ont"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || result.Failed != 0 {
		t.Fatalf("share import = %+v", result)
	}
}

func ontologyPublishShareServer(t *testing.T, doc knowledge.OntologyPublishDocument) *httptest.Server {
	t.Helper()
	raw, err := json.Marshal(guiKnowledgePackage{
		Manifest: guiKnowledgePackageManifest{
			Format: "maclaw.knowledge.package", Version: 1, PackageID: "kxp_ont",
			Title: "Shared", Description: "shared ontology", SourceCount: 1, Editable: true,
		},
		Sources: []guiKnowledgePackageSource{{
			Kind: "text", Title: "hello note", Content: "hello note", ContentHash: ontologyPublishWorkbookHash(doc),
		}},
		Ontology: &doc,
	})
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/knowledge/shares/kn_ont":
			_, _ = w.Write([]byte(`{"knowledge_id":"kn_ont","title":"Shared","package_url":"/api/knowledge/shares/kn_ont/package"}`))
		case "/api/knowledge/shares/kn_ont/package":
			_, _ = w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
}

func ontologyPublishWorkbookHash(doc knowledge.OntologyPublishDocument) string {
	if len(doc.Metrics) == 0 {
		return ""
	}
	return doc.Metrics[0].SourceContentHash
}

func ontologyPublishAssertTextHash(t *testing.T, app *App, trap string) {
	t.Helper()
	text, _ := ontologyPublishSourceHashes(t, app)
	if text == "" || text == trap {
		t.Fatalf("text hash = %q trap = %q", text, trap)
	}
}

func ontologyPublishAssertAsk20(t *testing.T, app *App, publisherColumnID, trap string) {
	t.Helper()
	textHash, csvHash := ontologyPublishSourceHashes(t, app)
	if textHash == "" || textHash == trap || csvHash != trap {
		t.Fatalf("text=%q csv=%q trap=%q", textHash, csvHash, trap)
	}
	tried, err := app.KnowledgeOntologyTry(KnowledgeOntologyRequest{Question: "销售额多少"})
	if err != nil {
		t.Fatal(err)
	}
	if tried.Answer == nil || tried.Answer.Value == nil || *tried.Answer.Value != 20 || tried.Answer.Code != "ok" {
		t.Fatalf("ask = %+v", tried)
	}
	catalog, err := app.KnowledgeListOntology(KnowledgeOntologyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	columnID := ontologyPublishMetricColumnID(t, catalog, "销售额", "confirmed")
	if columnID == publisherColumnID {
		t.Fatalf("subscriber reused publisher column id %s", columnID)
	}
}

func ontologyPublishSourceHashes(t *testing.T, app *App) (textHash, csvHash string) {
	t.Helper()
	store, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sources, err := store.ListSources(context.Background(), knowledge.ListSourcesOptions{Limit: 20, IncludeDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if source.Title == "hello note" {
			textHash = source.ContentHash
		}
		if source.Kind == knowledge.SourceKindCSV {
			csvHash = source.ContentHash
		}
	}
	return textHash, csvHash
}

func ontologyPublishMetricColumnID(t *testing.T, catalog knowledge.OntologyCatalog, name, status string) string {
	t.Helper()
	for _, metric := range catalog.Metrics {
		if metric.Name != name || metric.Status != status {
			continue
		}
		var expr knowledge.OntologyExpr
		if err := json.Unmarshal([]byte(metric.ExprJSON), &expr); err != nil {
			t.Fatal(err)
		}
		if expr.Col == nil || expr.Col.ColumnID == "" {
			t.Fatalf("expr = %s", metric.ExprJSON)
		}
		return expr.Col.ColumnID
	}
	t.Fatalf("missing %s/%s in %+v", name, status, catalog.Metrics)
	return ""
}

func ontologyPublishUpdateBody(t *testing.T, enabled bool) map[string]any {
	t.Helper()
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"knowledge_id":"kn_off","title":"Off","description":"metadata only","visibility_scope":"hub","status":"active","share_url":"/hub/knowledge/shares/kn_off"}`))
	}))
	defer server.Close()
	app := ontologyPublishApp(t, server.URL, enabled)
	if _, err := app.KnowledgeUpdateHubShare(KnowledgeHubShareUpdateRequest{
		KnowledgeID: "kn_off", Title: "Off", Description: "metadata only",
	}); err != nil {
		t.Fatal(err)
	}
	return body
}

func ontologyPublishOntologyJSON(t *testing.T, body map[string]any) string {
	t.Helper()
	pkg, ok := body["package_json"].(map[string]any)
	if !ok {
		t.Fatalf("package_json = %#v", body["package_json"])
	}
	ont, ok := pkg["ontology"].(map[string]any)
	if !ok {
		t.Fatalf("ontology = %#v", pkg["ontology"])
	}
	raw, err := json.Marshal(ont)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
