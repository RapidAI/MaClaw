package agentservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/docx"
	"github.com/RapidAI/CodeClaw/corelib/excel"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type fakeHostOfficeWriter struct {
	path      string
	data      excel.WriteData
	wordPath  string
	wordDoc   docx.Document
	principal Principal
	result    string
	err       error
}

func (f *fakeHostOfficeWriter) WriteReviewedHostOffice(_ context.Context, principal Principal, path string, data excel.WriteData) (string, error) {
	f.principal = principal
	f.path = path
	f.data = data
	return f.result, f.err
}

func (f *fakeHostOfficeWriter) WriteReviewedHostWord(_ context.Context, principal Principal, path string, document docx.Document) (string, error) {
	f.principal = principal
	f.wordPath = path
	f.wordDoc = document
	return f.result, f.err
}

func TestReviewedHostOfficeWriteExecutesWithoutCoordinatorAndRejectsSoup(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	writer := &fakeHostOfficeWriter{result: "Wrote spreadsheet sheet.xlsx"}
	observed := dynamicCatalogLifecycleForKind("mcp", IncompleteDynamicCatalogLifecycle(coretool.CatalogCoverageReasonNotReady))
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, observed, reviewedHostOwnedServices{OfficeWrite: writer})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{
			ID: "office", Capability: CapabilityOfficeWrite, Required: true,
			Qualifiers: map[string]string{QualifierDocumentFormat: DocumentFormatSpreadsheet},
		}},
	})
	if err != nil || len(plan.Selections) != 1 || len(plan.Unmet) != 0 {
		t.Fatalf("office write plan=%#v err=%v", plan, err)
	}
	if plan.Selections[0].Provider.Kind != reviewedHostProviderKind || plan.Selections[0].AdapterName == "office" || plan.Selections[0].AdapterName == "write_excel" {
		t.Fatalf("selection=%#v", plan.Selections[0])
	}
	if !dynamicHostLocalMutationSelection(plan.Selections[0]) || dynamicSelectionRequiresReceipt(plan.Selections[0]) {
		t.Fatalf("host office write must use the local mutation receipt, selection=%#v", plan.Selections[0])
	}
	principal := Principal{TenantID: "tenant", UserID: "user"}
	result := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"path":"sheet.xlsx","sheets":[{"name":"S1","rows":[["a"]]}]}`)
	if !result.Succeeded || result.Result != writer.result || result.Unknown {
		t.Fatalf("office write result=%#v", result)
	}
	if writer.path != "sheet.xlsx" || len(writer.data.Sheets) != 1 || writer.data.Sheets[0].Name != "S1" || writer.principal.UserID != principal.UserID {
		t.Fatalf("writer=%#v", writer)
	}
	rejected := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"path":"sheet.xlsx","sheets":[{"name":"S1","rows":[["a"]]}],"action":"write_excel"}`)
	if rejected.Succeeded || rejected.Unknown {
		t.Fatalf("action soup must fail closed, result=%#v", rejected)
	}

	filePlan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task-file", TurnID: "turn-file", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "write", Capability: CapabilityFileWrite, Required: true}},
	})
	if err != nil || len(filePlan.Selections) != 0 {
		t.Fatalf("fs.write.local must not be satisfied by office write, plan=%#v err=%v", filePlan, err)
	}
}

// TestReviewedHostOfficeWritePlansTheWordFormat pins the 2026-12-21 fix: a
// Word-document need binds the same reviewed provider through the word
// provision and executes the document form. Before the word writer existed,
// this need stayed unmet while the intent rules still routed Word requests to
// the office capability — the model was left to improvise an xlsx or PDF
// (production: the 实践小论文 essay turn delivered 党史馆观后感_备份.xlsx).
func TestReviewedHostOfficeWritePlansTheWordFormat(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	writer := &fakeHostOfficeWriter{result: "Wrote Word document essay.docx"}
	observed := dynamicCatalogLifecycleForKind("mcp", IncompleteDynamicCatalogLifecycle(coretool.CatalogCoverageReasonNotReady))
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, observed, reviewedHostOwnedServices{OfficeWrite: writer})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{
			ID: "word", Capability: CapabilityOfficeWrite, Required: true,
			Qualifiers: map[string]string{QualifierDocumentFormat: DocumentFormatWord},
		}},
	})
	if err != nil || len(plan.Selections) != 1 || len(plan.Unmet) != 0 {
		t.Fatalf("word write plan=%#v err=%v", plan, err)
	}
	principal := Principal{TenantID: "tenant", UserID: "user"}
	result := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"path":"essay.docx","document":{"title":"触摸信仰的温度","byline":"都柏林学院　学号：26371126","blocks":[{"type":"heading2","text":"一、在历史现场"},{"type":"para","text":"展厅里的光线被调得很柔和。"}]}}`)
	if !result.Succeeded || result.Result != writer.result || result.Unknown {
		t.Fatalf("word write result=%#v", result)
	}
	if writer.wordPath != "essay.docx" || writer.wordDoc.Title != "触摸信仰的温度" || len(writer.wordDoc.Blocks) != 2 || writer.principal.UserID != principal.UserID {
		t.Fatalf("word writer=%#v", writer)
	}
	// The qualifierless need also binds: the document form is the structured
	// choice of format.
	barePlan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task-bare", TurnID: "turn-bare", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{ID: "office-bare", Capability: CapabilityOfficeWrite, Required: true}},
	})
	if err != nil || len(barePlan.Selections) != 1 {
		t.Fatalf("bare office need plan=%#v err=%v", barePlan, err)
	}
	mixed := catalog.ExecuteSelection(context.Background(), principal, nil, nil, plan.Selections[0], `{"path":"essay.docx","document":{"blocks":[{"type":"para","text":"正文"}]},"sheets":[{"name":"S","rows":[["a"]]}]}`)
	if mixed.Succeeded || mixed.Unknown {
		t.Fatalf("mixed forms must fail closed, result=%#v", mixed)
	}
}

func TestReviewedHostOfficeWriteIsAbsentWithoutWriter(t *testing.T) {
	registry, err := NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		t.Fatal(err)
	}
	catalog, lifecycle, err := prepareReviewedDynamicSemanticCatalog(registry, nil, nil, DynamicCatalogLifecycle{}, reviewedHostOwnedServices{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := coretool.NewToolCatalog(registry).PublishWithCoverage(catalog.Providers, lifecycle.Coverage, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := coretool.NewToolPlanner(registry).Plan(coretool.RouteRequest{
		RootTaskID: "task", TurnID: "turn", Snapshot: snapshot,
		Needs: []coretool.CapabilityNeed{{
			ID: "office", Capability: CapabilityOfficeWrite, Required: true,
			Qualifiers: map[string]string{QualifierDocumentFormat: DocumentFormatSpreadsheet},
		}},
	})
	if err != nil || len(plan.Selections) != 0 {
		t.Fatalf("office write without writer must stay unmet, plan=%#v err=%v", plan, err)
	}
}

func TestProjectReviewedHostOfficeWriteRejectsChannelAndSoupFields(t *testing.T) {
	provider, definition, _, err := ProjectReviewedHostOfficeWriteProvider(&fakeHostOfficeWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if provider.Provides[0].Capability != CapabilityOfficeWrite || provider.AdapterName == "office" || provider.AdapterName == "write_excel" {
		t.Fatalf("provider=%#v", provider)
	}
	if provider.Provides[0].Qualifiers[QualifierDocumentFormat] != DocumentFormatSpreadsheet {
		t.Fatalf("provision=%#v", provider.Provides[0])
	}
	hasWord := false
	for _, provision := range provider.Provides {
		if provision.Qualifiers[QualifierDocumentFormat] == DocumentFormatWord {
			hasWord = true
		}
	}
	if !hasWord {
		t.Fatalf("word provision missing from provider=%#v", provider.Provides)
	}
	fn, _ := definition["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["path"]; !ok {
		t.Fatalf("office write schema missing path: %#v", props)
	}
	if _, ok := props["sheets"]; !ok {
		t.Fatalf("office write schema missing sheets: %#v", props)
	}
	if _, ok := props["document"]; !ok {
		t.Fatalf("office write schema missing document: %#v", props)
	}
	if len(props) != 3 {
		t.Fatalf("office write schema=%#v", props)
	}
	for _, key := range []string{"channel", "destination", "group_name", "file_path", "action", "content"} {
		if _, ok := props[key]; ok {
			t.Fatalf("office write schema leaked %s", key)
		}
	}
}

func TestReviewedHostOfficeWriteStaysInsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	principal := Principal{TenantID: "tenant", UserID: "user"}
	cb := &coreAgentCallbacks{principal: principal, workspace: dir}
	data := excel.WriteData{Sheets: []excel.WriteSheet{{Name: "S1", Rows: [][]excel.WriteCell{{{Value: "hello"}}}}}}
	out, err := cb.WriteReviewedHostOffice(context.Background(), principal, "sheet.xlsx", data)
	if err != nil || !strings.Contains(out, "sheet.xlsx") || strings.Contains(out, dir) {
		t.Fatalf("write office=%q err=%v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sheet.xlsx")); err != nil {
		t.Fatalf("workspace spreadsheet missing: %v", err)
	}
	if _, err := cb.WriteReviewedHostOffice(context.Background(), principal, filepath.Join("..", "outside.xlsx"), data); err == nil {
		t.Fatal("workspace escape must fail closed")
	}
	escaped := &coreAgentCallbacks{principal: principal}
	if _, err := escaped.WriteReviewedHostOffice(context.Background(), principal, filepath.Join(dir, "sheet.xlsx"), data); err == nil {
		t.Fatal("empty workspace must not write absolute paths")
	}
	word := docx.Document{Title: "标题", Blocks: []docx.Block{{Type: "para", Text: "正文"}}}
	out, err = cb.WriteReviewedHostWord(context.Background(), principal, "essay.docx", word)
	if err != nil || !strings.Contains(out, "essay.docx") || strings.Contains(out, dir) {
		t.Fatalf("write word=%q err=%v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "essay.docx")); err != nil {
		t.Fatalf("workspace word document missing: %v", err)
	}
	if _, err := cb.WriteReviewedHostWord(context.Background(), principal, filepath.Join("..", "outside.docx"), word); err == nil {
		t.Fatal("workspace escape must fail closed for the word write too")
	}
}
