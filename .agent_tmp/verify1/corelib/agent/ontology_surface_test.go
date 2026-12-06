package agent

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/permission"
)

func TestOntologySurfacePromptAllowlistAndRefusal(t *testing.T) {
	if !strings.Contains(PromptCorePrinciples, DataOntologyToolUseSentence) {
		t.Fatal("core principles dropped the ontology sentence")
	}
	if !strings.Contains(PromptKnowledgeBaseRules, DataOntologyToolUseSentence) {
		t.Fatal("knowledge rules dropped the ontology sentence")
	}
	if !IsLightTurnToolAllowed("data_ontology_check_answerable") || !IsLightTurnToolAllowed("data_ontology_ask") {
		t.Fatal("check and ask left the light allowlist")
	}
	if permission.BuiltinKind("data_ontology_ask") != permission.KindRead || permission.BuiltinKind("local_data_ask") != permission.KindRead {
		t.Fatalf("ask kinds = %s %s", permission.BuiltinKind("data_ontology_ask"), permission.BuiltinKind("local_data_ask"))
	}

	uncovered := []ConversationEntry{{
		Role: "tool", ToolName: "data_ontology_check_answerable",
		Content: `{"kind":"measure","covered":false,"missing":["法务"],"nearest":[{"name":"销售额"}]}`,
	}}
	replaced := RefuseUngroundedMeasureAnswer("一共 7 个", uncovered)
	if strings.Contains(replaced, "7") || !strings.Contains(replaced, "法务") || !strings.Contains(replaced, "销售额") {
		t.Fatalf("uncovered rewrite = %q", replaced)
	}

	mixed := []ConversationEntry{
		{Role: "tool", ToolName: "data_ontology_check_answerable", Content: `{"kind":"measure","covered":false,"missing":["法务"],"nearest":[{"name":"销售额"}]}`},
		{Role: "tool", ToolName: "data_ontology_ask", Content: `{"kind":"measure","covered":true,"code":"ok","value":20}`},
	}
	kept := RefuseUngroundedMeasureAnswer("20 和 20.0 还有 7 以及 2", mixed)
	runs := ontologyDigitRun.FindAllString(kept, -1)
	if strings.Join(runs, ",") != "20,20.0" || !strings.Contains(kept, "法务") {
		t.Fatalf("mixed rewrite = %q runs=%v", kept, runs)
	}

	notMeasure := []ConversationEntry{{
		Role: "tool", ToolName: "data_ontology_ask", Content: `{"kind":"not_measure","covered":false}`,
	}}
	if got := RefuseUngroundedMeasureAnswer("一共 3 个文件", notMeasure); got != "一共 3 个文件" {
		t.Fatalf("not_measure rewrite = %q", got)
	}
	documents := []ConversationEntry{{
		Role: "tool", ToolName: "knowledge_search", Content: `{"kind":"measure","covered":false,"missing":["法务"]}`,
	}}
	if got := RefuseUngroundedMeasureAnswer("一共 3 个文件", documents); got != "一共 3 个文件" {
		t.Fatalf("knowledge_search rewrite = %q", got)
	}
	plain := []ConversationEntry{{
		Role: "tool", ToolName: "data_ontology_ask", Content: "data ontology off",
	}}
	if got := RefuseUngroundedMeasureAnswer("一共 3 个文件", plain); got != "一共 3 个文件" {
		t.Fatalf("plain refusal rewrite = %q", got)
	}
	empty := []ConversationEntry{{
		Role: "tool", ToolName: "data_ontology_check_answerable",
		Content: `{"kind":"measure","covered":false,"missing":[],"nearest":[]}`,
	}}
	blank := RefuseUngroundedMeasureAnswer("一共 7 个", empty)
	if strings.Contains(blank, "7") || !strings.Contains(blank, "无法从已确认指标得出") {
		t.Fatalf("empty coverage rewrite = %q", blank)
	}
}
