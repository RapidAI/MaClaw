package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestOntologySurfaceManagedTurnListsCheckAndAskOnly(t *testing.T) {
	app := ontologySurfaceConfirmedApp(t)
	scope := tool.InvocationScope{
		RootTaskID: "task-ontology", PlanID: "plan-ontology",
		SessionID: "session-ontology", TurnID: "turn-ontology", PrincipalID: desktopUserID,
	}
	plan := tool.ToolPlan{
		RootTaskID: scope.RootTaskID, ID: scope.PlanID, SnapshotDigest: "snap-ontology",
		Selections: []tool.PlannedSelection{{
			ID: "selection:need:knowledge.read.local:ontology", NeedID: "need:knowledge.read.local:ontology",
			AdapterName: "knowledge_search",
			FitProof:    tool.FitProof{MatchedCapability: tool.CapabilityKnowledgeReadLocal, Digest: "fit"},
		}},
	}
	routes := tool.NewMemoryRouteStateStore()
	if _, err := routes.PublishRevision(tool.RouteRevisionPublishRequest{Scope: scope, Plan: plan, SnapshotDigest: plan.SnapshotDigest}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	published, err := routes.PublishedPlan(scope)
	if err != nil || len(published.Selections) != 1 {
		t.Fatalf("published=%d err=%v", len(published.Selections), err)
	}
	cb := &sharedAgentLoopCallbacks{
		handler:             &IMMessageHandler{app: app},
		userText:            "金额多少",
		adoptedProcedureDir: t.TempDir(),
		semanticSurface: &semanticCallSurface{
			plan: published, scope: scope, routeState: routes,
			grants: map[string]tool.InvocationGrant{
				"knowledge_search": {
					Token: "grant-ontology", AdapterName: "knowledge_search",
					SelectionID: published.Selections[0].ID, Scope: scope,
				},
			},
		},
	}
	listed := ontologySurfaceNames(cb.BuildToolsForModelRequest("金额多少", 0))
	for _, name := range []string{"data_ontology_check_answerable", "data_ontology_ask"} {
		def, ok := listed[name]
		if !ok {
			t.Fatalf("managed turn missing %s: %v", name, ontologySurfaceNameList(listed))
		}
		fn, _ := def["function"].(map[string]interface{})
		desc, _ := fn["description"].(string)
		if !strings.Contains(desc, agent.DataOntologyToolUseSentence) {
			t.Fatalf("%s description = %q", name, desc)
		}
	}
	for _, name := range []string{"data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term"} {
		if _, ok := listed[name]; ok {
			t.Fatalf("managed turn listed browse tool %s", name)
		}
	}
	if !contentRetrievalExempt("data_ontology_ask") || !contentRetrievalExempt("data_ontology_check_answerable") {
		t.Fatal("discovery turns would block check and ask")
	}
	if contentRetrievalExempt("data_ontology_readiness") {
		t.Fatal("browse tools are not exempt from the discovery ladder")
	}
	if !cb.IsToolAllowed("data_ontology_ask") || cb.IsToolAllowed("data_ontology_readiness") {
		t.Fatal("managed admission did not stay on check and ask")
	}

	asked := cb.ExecuteTool("data_ontology_ask", `{"question":"金额多少"}`)
	ontologySurfaceAssertSum20(t, asked)

	live, err := app.openKnowledgeStore()
	if err != nil {
		t.Fatal(err)
	}
	inquiry := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{generalKB: live},
		task:     &TaskItem{RequestKind: codingRequestInquiry},
	}
	coded := inquiry.ExecuteToolStructured("data_ontology_ask", `{"question":"金额多少"}`)
	_ = live.Close()
	if coded.Outcome != agent.ToolExecutionOutcomeOK {
		t.Fatalf("coding ask outcome %v text %s", coded.Outcome, coded.Result)
	}
	ontologySurfaceAssertSum20(t, coded.Result)

	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	off := false
	cfg.DataOntologyEnabled = &off
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	refused := cb.ExecuteTool("data_ontology_ask", `{"question":"金额多少"}`)
	if !strings.Contains(refused, "off") || strings.Contains(refused, `"kind"`) {
		t.Fatalf("switch-off ask = %q", refused)
	}

	ontologySurfaceAssertCodingPostures(t)
	ontologySurfaceAssertMCPRefusal(t)
	ontologySurfaceAssertRouteFence(t)
}

func ontologySurfaceConfirmedApp(t *testing.T) *App {
	t.Helper()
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
	path := filepath.Join(t.TempDir(), "amount.csv")
	if err := os.WriteFile(path, []byte("金额\n10\n10\n"), 0o644); err != nil {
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
		t.Fatalf("import = %+v", imported)
	}
	catalog, err := app.KnowledgeListOntology(knowledgeOntologyEmpty())
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Metrics) != 1 || len(catalog.Terms) != 1 {
		t.Fatalf("catalog metrics=%d terms=%d", len(catalog.Metrics), len(catalog.Terms))
	}
	if err := app.KnowledgeConfirmOntologyTerm(KnowledgeOntologyRequest{TermID: catalog.Terms[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := app.KnowledgeConfirmOntologyMetric(KnowledgeOntologyRequest{MetricID: catalog.Metrics[0].ID}); err != nil {
		t.Fatal(err)
	}
	return app
}

func knowledgeOntologyEmpty() KnowledgeOntologyRequest { return KnowledgeOntologyRequest{} }

func ontologySurfaceAssertSum20(t *testing.T, text string) {
	t.Helper()
	var answer struct {
		Value *float64 `json:"value"`
		Code  string   `json:"code"`
		SQL   string   `json:"sql"`
	}
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		t.Fatalf("answer %q: %v", text, err)
	}
	if answer.Code != "ok" || answer.Value == nil || *answer.Value != 20 {
		t.Fatalf("answer = %+v", answer)
	}
	if !strings.Contains(answer.SQL, "SUM(c.number_value)") || strings.Contains(answer.SQL, "GROUP BY") || strings.Contains(answer.SQL, "10") {
		t.Fatalf("sql = %q", answer.SQL)
	}
}

func ontologySurfaceAssertRouteFence(t *testing.T) {
	t.Helper()
	scope := tool.InvocationScope{RootTaskID: "task", PlanID: "plan", SessionID: "session", TurnID: "turn", PrincipalID: desktopUserID}
	loop := NewLoopContext("ontology-fence", 1, nil)
	cb := &sharedAgentLoopCallbacks{
		handler:          &IMMessageHandler{},
		semanticSurface:  &semanticCallSurface{},
		dataOntologyAuth: &scope,
		loopCtx:          loop,
	}
	text := cb.ExecuteTool("data_ontology_ask", `{"question":"金额多少"}`)
	if !strings.Contains(text, "route_revision_superseded") {
		t.Fatalf("fence text = %q", text)
	}
	select {
	case <-loop.CancelC:
	default:
		t.Fatal("a missing route did not cancel the loop")
	}
}

func ontologySurfaceAssertCodingPostures(t *testing.T) {
	t.Helper()
	offStore, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "off.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = offStore.Close() })
	postures := []struct {
		name  string
		local []map[string]interface{}
		far   []map[string]interface{}
	}{
		{
			name:  "inquiry",
			local: (&codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: offStore}, task: &TaskItem{RequestKind: codingRequestInquiry}}).BuildTools(""),
			far:   (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: offStore, readOnlyInquiry: true}}).BuildTools(""),
		},
		{
			name:  "operational",
			local: (&codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: offStore}, task: &TaskItem{RequestKind: codingRequestOperational}}).BuildTools(""),
			far:   (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: offStore, operationalRequest: true}}).BuildTools(""),
		},
		{
			name:  "goal-plan",
			local: (&codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: offStore}, task: &TaskItem{Description: "[系统续接][plan] 看一下"}}).BuildTools(""),
			far:   (&remoteCodingCallbacks{task: "[系统续接][plan]", agent: &RemoteCodingSubAgent{generalKB: offStore}}).BuildTools(""),
		},
		{
			name:  "explorer",
			local: (&codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: offStore, role: codingRoleExplorer, nestDepth: 1}, task: &TaskItem{}}).BuildTools(""),
			far:   (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: offStore, role: codingRoleExplorer, nestDepth: 1}}).BuildTools(""),
		},
		{
			name:  "reviewer",
			local: (&codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: offStore, role: codingRoleReviewer, nestDepth: 1}, task: &TaskItem{}}).BuildTools(""),
			far:   (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: offStore, role: codingRoleReviewer, nestDepth: 1}}).BuildTools(""),
		},
	}
	want := map[string]string{}
	for _, def := range knowledge.DataOntologyToolDefs() {
		want[extractToolName(def)] = ontologySurfaceJSON(t, def)
	}
	for _, posture := range postures {
		for _, side := range []struct {
			label string
			tools []map[string]interface{}
		}{{"local", posture.local}, {"remote", posture.far}} {
			got := ontologySurfaceNames(side.tools)
			for name, raw := range want {
				def, ok := got[name]
				if !ok {
					t.Fatalf("%s %s missing %s: %v", posture.name, side.label, name, ontologySurfaceNameList(got))
				}
				if ontologySurfaceJSON(t, def) != raw {
					t.Fatalf("%s %s %s schema drifted", posture.name, side.label, name)
				}
			}
		}
	}

	localOff := (&codingSubAgentCallbacks{
		subagent: &CodingSubAgent{generalKB: offStore},
		task:     &TaskItem{RequestKind: codingRequestInquiry},
	}).ExecuteToolStructured("data_ontology_ask", `{"question":"金额多少"}`)
	if localOff.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(localOff.Result, "data ontology off") || strings.Contains(localOff.Result, "项目知识库当前不可用") {
		t.Fatalf("local off = %+v", localOff)
	}
	remoteOff := (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: offStore}}).ExecuteToolStructured("data_ontology_ask", `{"question":"金额多少"}`)
	if remoteOff.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(remoteOff.Result, "data ontology off") || strings.Contains(remoteOff.Result, "项目知识库当前不可用") {
		t.Fatalf("remote off = %+v", remoteOff)
	}
}

func ontologySurfaceAssertMCPRefusal(t *testing.T) {
	t.Helper()
	seen := map[string]bool{}
	for _, def := range mcpToolDefinitions() {
		name, _ := def["name"].(string)
		seen[name] = true
	}
	for _, name := range dataOntologyToolNames {
		if !seen[name] {
			t.Fatalf("mcp tools/list missing %s", name)
		}
	}
	app := &App{testHomeDir: t.TempDir()}
	text, err := app.localRelayMCPHost(context.Background(), "data_ontology_ask", `{"question":"金额多少"}`)
	if err == nil || !strings.Contains(err.Error(), "off") || errors.Is(err, errMCPHostRelayOff) {
		t.Fatalf("relay text=%q err=%v", text, err)
	}
}

func ontologySurfaceNames(tools []map[string]interface{}) map[string]map[string]interface{} {
	out := make(map[string]map[string]interface{}, len(tools))
	for _, def := range tools {
		name := extractToolName(def)
		if name != "" {
			out[name] = def
		}
	}
	return out
}

func ontologySurfaceNameList(tools map[string]map[string]interface{}) []string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	return names
}

func ontologySurfaceJSON(t *testing.T, def map[string]interface{}) string {
	t.Helper()
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOntologySurfaceReadinessWithoutDatasetReportsZero(t *testing.T) {
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := store.SetDataOntologyEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	read := knowledge.OntologyReadOptions{}
	search := knowledge.SearchOptions{}
	readiness, err := runDataOntologyTool(store, ctx, "data_ontology_readiness", "", search, read)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readiness, "no active dataset") {
		t.Fatalf("readiness refused a zero dataset: %s", readiness)
	}
	var report knowledge.OntologyReadiness
	if err := json.Unmarshal([]byte(readiness), &report); err != nil {
		t.Fatalf("readiness %s: %v", readiness, err)
	}
	if !report.Enabled || report.DatasetCount != 0 || report.ConfirmedMetrics != 0 {
		t.Fatalf("readiness = %+v raw=%s", report, readiness)
	}
	for _, name := range []string{"data_ontology_check_answerable", "data_ontology_ask"} {
		text, err := runDataOntologyTool(store, ctx, name, `{"question":"销售额多少"}`, search, read)
		if err != nil {
			t.Fatal(err)
		}
		if text != "no active dataset" {
			t.Fatalf("%s = %q", name, text)
		}
	}
	found, err := runDataOntologyTool(store, ctx, "data_ontology_search_terms", `{"query":"销售额"}`, search, read)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(found, "no active dataset") {
		t.Fatalf("search = %q", found)
	}
	var listed knowledge.OntologyTermList
	if err := json.Unmarshal([]byte(found), &listed); err != nil {
		t.Fatalf("search %s: %v", found, err)
	}
	if len(listed.Terms) != 0 {
		t.Fatalf("search terms = %+v", listed.Terms)
	}
	got, err := runDataOntologyTool(store, ctx, "data_ontology_get_term", `{"dataset_id":"missing"}`, search, read)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "no active dataset") {
		t.Fatalf("get = %q", got)
	}
	if err := store.SetDataOntologyEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	off, err := runDataOntologyTool(store, ctx, "data_ontology_readiness", "", search, read)
	if err != nil {
		t.Fatal(err)
	}
	if off != "data ontology off" {
		t.Fatalf("switch off = %q", off)
	}
}
