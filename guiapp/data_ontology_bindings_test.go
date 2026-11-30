package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestKnowledgeOntologySwitchOffRefusesConfirmAndTry(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	err := app.KnowledgeConfirmOntologyMetric(KnowledgeOntologyRequest{MetricID: "konm-missing"})
	if err == nil || !strings.Contains(err.Error(), "off") {
		t.Fatalf("confirm with the switch off: %v", err)
	}
	tried, err := app.KnowledgeOntologyTry(KnowledgeOntologyRequest{Question: "金额多少"})
	if err != nil {
		t.Fatal(err)
	}
	if tried.Coverage.Code != "not_measure" || tried.Coverage.Covered || tried.Answer != nil || tried.Coverage.DoNotFallBack {
		t.Fatalf("try with the switch off: %+v", tried)
	}
}

func TestKnowledgeOntologyConfirmAndTry(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	on := true
	cfg.DataOntologyEnabled = &on
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := app.LoadConfig()
	if err != nil || !reloaded.DataOntologyIsEnabled() {
		t.Fatalf("switch did not persist: err=%v enabled=%v", err, reloaded.DataOntologyIsEnabled())
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "amount.csv")
	if err := os.WriteFile(path, []byte("金额\n10\n10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	imported, err := app.KnowledgeImportFiles(context.Background(), knowledge.DirectoryImportRequest{
		SaveScope:    knowledge.SaveScopePersonal,
		DistillMode:  knowledge.DistillModeRules,
		IncludeExts:  []string{".csv"},
		MaxFileBytes: 1 << 20,
	}, []string{path})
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
	if len(catalog.Metrics) != 1 || catalog.Metrics[0].Status != "suggested" || catalog.Metrics[0].Name != "金额" {
		t.Fatalf("suggested metrics = %+v", catalog.Metrics)
	}
	if len(catalog.Terms) != 1 || catalog.Terms[0].Name != "金额" {
		t.Fatalf("terms = %+v", catalog.Terms)
	}
	metricID := catalog.Metrics[0].ID
	termID := catalog.Terms[0].ID
	datasetID := catalog.Metrics[0].DatasetID

	datasets, err := app.KnowledgeListDatasets(KnowledgeOntologyRequest{DatasetID: datasetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(datasets) != 1 || datasets[0].RowCount != 2 || datasets[0].ActiveColumns != 1 {
		t.Fatalf("datasets = %+v", datasets)
	}

	before, err := app.KnowledgeOntologyTry(KnowledgeOntologyRequest{Question: "金额多少"})
	if err != nil {
		t.Fatal(err)
	}
	if before.Coverage.Code != "not_measure" || before.Answer != nil || before.Coverage.DoNotFallBack {
		t.Fatalf("suggested try = %+v", before)
	}

	hidden, err := app.KnowledgeListOntology(KnowledgeOntologyRequest{OwnerID: "other-person"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Metrics) != 0 || len(hidden.Terms) != 0 {
		t.Fatalf("other principal saw ontology: %+v", hidden)
	}

	if err := app.KnowledgeUpdateOntologyTerm(KnowledgeOntologyRequest{
		TermID: termID, Name: "金额", Description: "人改的说明", Synonyms: []string{"营收"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.KnowledgeConfirmOntologyTerm(KnowledgeOntologyRequest{TermID: termID}); err != nil {
		t.Fatal(err)
	}
	if err := app.KnowledgeConfirmOntologyMetric(KnowledgeOntologyRequest{MetricID: metricID}); err != nil {
		t.Fatal(err)
	}

	afterEdit, err := app.KnowledgeListOntology(KnowledgeOntologyRequest{DatasetID: datasetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEdit.Terms) != 1 || afterEdit.Terms[0].Description != "人改的说明" || !afterEdit.Terms[0].Edited || afterEdit.Terms[0].Status != "confirmed" {
		t.Fatalf("edited term = %+v", afterEdit.Terms)
	}
	if len(afterEdit.Metrics) != 1 || afterEdit.Metrics[0].Status != "confirmed" {
		t.Fatalf("confirmed metric = %+v", afterEdit.Metrics)
	}

	tried, err := app.KnowledgeOntologyTry(KnowledgeOntologyRequest{Question: "金额多少", SourceID: datasets[0].SourceID})
	if err != nil {
		t.Fatal(err)
	}
	if tried.Answer == nil || tried.Answer.Value == nil || *tried.Answer.Value != 20 || tried.Answer.Code != "ok" {
		t.Fatalf("try answer = %+v coverage=%+v", tried.Answer, tried.Coverage)
	}
	if !strings.Contains(tried.Answer.SQL, "SUM(c.number_value)") || strings.Contains(tried.Answer.SQL, "GROUP BY") || strings.Contains(tried.Answer.SQL, "10") {
		t.Fatalf("sql = %q", tried.Answer.SQL)
	}
	if len(tried.Answer.Citations) != 1 || tried.Answer.Citations[0].DatasetID != datasetID {
		t.Fatalf("citations = %+v", tried.Answer.Citations)
	}

	if err := app.KnowledgeRejectOntologyMetric(KnowledgeOntologyRequest{MetricID: metricID}); err != nil {
		t.Fatal(err)
	}
	refused, err := app.KnowledgeOntologyTry(KnowledgeOntologyRequest{Question: "金额多少"})
	if err != nil {
		t.Fatal(err)
	}
	if refused.Coverage.Code != "metric_not_confirmed" || !refused.Coverage.DoNotFallBack || refused.Answer != nil {
		t.Fatalf("after reject = %+v", refused)
	}

	if err := app.KnowledgeRecompileOntology(KnowledgeOntologyRequest{DatasetID: datasetID}); err != nil {
		t.Fatal(err)
	}
	revived, err := app.KnowledgeListOntology(KnowledgeOntologyRequest{DatasetID: datasetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(revived.Metrics) != 0 {
		t.Fatalf("suppressed metric revived: %+v", revived.Metrics)
	}
	if len(revived.Terms) != 1 || revived.Terms[0].Description != "人改的说明" {
		t.Fatalf("recompile rewrote the confirmed description: %+v", revived.Terms)
	}
}

func TestKnowledgeOntologyCompileHostUsesTheLightweightModel(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if _, err := app.ontologyCompileHost(context.Background(), "system", "user"); err != knowledge.ErrOntologyModelUnavailable {
		t.Fatalf("nil handler: %v", err)
	}
	app.imHandler = &IMMessageHandler{}
	if _, err := app.ontologyCompileHost(context.Background(), "system", "user"); err != knowledge.ErrOntologyModelUnavailable {
		t.Fatalf("empty endpoint: %v", err)
	}
}
