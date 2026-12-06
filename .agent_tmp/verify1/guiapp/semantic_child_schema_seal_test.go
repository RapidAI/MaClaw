package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestKeepSealedChildSurfaceSchemasRestoresParentSSHContract(t *testing.T) {
	connectSchema := semanticTrustedSSHConnectSchema()
	execSchema := semanticTrustedSSHInvocationSchema()
	connectAuth := testParameterAuthorization(t, connectSchema)
	execAuth := testParameterAuthorization(t, execSchema)
	writeSchema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{"type": "string"},
		},
		"additionalProperties": false,
	}
	writeAuth := testParameterAuthorization(t, writeSchema)
	parent := &semanticCallSurface{
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHConnectDefinition(),
		},
		parameterSchemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: connectSchema,
		},
	}
	prepared := &semanticPlanPreparation{
		definitions: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHDefinition(),
			"semantic_write_file":     testFunctionDefinition("write_file", writeSchema),
		},
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: execSchema,
			"semantic_write_file":     writeSchema,
		},
		plan: tool.ToolPlan{Selections: []tool.PlannedSelection{
			{ID: "selection:ssh", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: connectAuth},
			{ID: "selection:ssh#13", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: connectAuth},
			{ID: "selection:write", AdapterName: "semantic_write_file", ParameterAuthorization: writeAuth},
		}},
	}
	if err := keepSealedChildSurfaceSchemas(parent, prepared); err != nil {
		t.Fatal(err)
	}
	if err := tool.ValidateParameterAuthorization(semanticDefinitionParameters(prepared.definitions[semanticTrustedSSHAdapter]), connectAuth); err != nil {
		t.Fatalf("rendered ssh schema: %v", err)
	}
	if err := tool.ValidateParameterAuthorization(prepared.schemas[semanticTrustedSSHAdapter], connectAuth); err != nil {
		t.Fatalf("execution ssh schema: %v", err)
	}
	if err := tool.ValidateParameterAuthorization(prepared.schemas[semanticTrustedSSHAdapter], execAuth); err == nil {
		t.Fatal("child kept the exec schema")
	}
	if err := tool.ValidateParameterAuthorization(prepared.schemas["semantic_write_file"], writeAuth); err != nil {
		t.Fatalf("write schema: %v", err)
	}
	prepared.schemas[semanticTrustedSSHAdapter]["type"] = "mutated"
	if parent.parameterSchemas[semanticTrustedSSHAdapter]["type"] == "mutated" {
		t.Fatal("parent schema was aliased into the child")
	}
}

func TestKeepSealedChildSurfaceSchemasLeavesAMatchingCatalog(t *testing.T) {
	execSchema := semanticTrustedSSHInvocationSchema()
	execAuth := testParameterAuthorization(t, execSchema)
	parent := &semanticCallSurface{
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHConnectDefinition(),
		},
		parameterSchemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHConnectSchema(),
		},
	}
	prepared := &semanticPlanPreparation{
		definitions: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHDefinition(),
		},
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: execSchema,
		},
		plan: tool.ToolPlan{Selections: []tool.PlannedSelection{
			{ID: "selection:ssh", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: execAuth},
		}},
	}
	if err := keepSealedChildSurfaceSchemas(parent, prepared); err != nil {
		t.Fatal(err)
	}
	if err := tool.ValidateParameterAuthorization(prepared.schemas[semanticTrustedSSHAdapter], execAuth); err != nil {
		t.Fatalf("matching exec schema was replaced: %v", err)
	}
}

func TestKeepSealedChildSurfaceSchemasRefusesUnmatchedAuthorization(t *testing.T) {
	connectAuth := testParameterAuthorization(t, semanticTrustedSSHConnectSchema())
	execSchema := semanticTrustedSSHInvocationSchema()
	prepared := &semanticPlanPreparation{
		definitions: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHDefinition(),
		},
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: execSchema,
		},
		plan: tool.ToolPlan{Selections: []tool.PlannedSelection{
			{ID: "selection:need:shell.execute.remote_host:a08acf449f05#13", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: connectAuth},
		}},
	}
	err := keepSealedChildSurfaceSchemas(&semanticCallSurface{}, prepared)
	if err == nil || !strings.Contains(err.Error(), "parameter_authorization_stale") {
		t.Fatalf("err=%v", err)
	}
	if got := tool.ValidateParameterAuthorization(prepared.schemas[semanticTrustedSSHAdapter], testParameterAuthorization(t, execSchema)); got != nil {
		t.Fatalf("refused child was mutated: %v", got)
	}
}

func TestKeepSealedChildSurfaceSchemasRefusesMixedAdapterAuthorization(t *testing.T) {
	connectAuth := testParameterAuthorization(t, semanticTrustedSSHConnectSchema())
	execAuth := testParameterAuthorization(t, semanticTrustedSSHInvocationSchema())
	prepared := &semanticPlanPreparation{
		definitions: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHDefinition(),
		},
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHInvocationSchema(),
		},
		plan: tool.ToolPlan{Selections: []tool.PlannedSelection{
			{ID: "selection:old", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: connectAuth},
			{ID: "selection:new", AdapterName: semanticTrustedSSHAdapter, ParameterAuthorization: execAuth},
		}},
	}
	parent := &semanticCallSurface{
		schemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHConnectDefinition(),
		},
		parameterSchemas: map[string]map[string]interface{}{
			semanticTrustedSSHAdapter: semanticTrustedSSHConnectSchema(),
		},
	}
	err := keepSealedChildSurfaceSchemas(parent, prepared)
	if err == nil || !strings.Contains(err.Error(), "parameter_authorization_stale") {
		t.Fatalf("err=%v", err)
	}
	if got := tool.ValidateParameterAuthorization(prepared.schemas[semanticTrustedSSHAdapter], execAuth); got != nil {
		t.Fatalf("refused child was mutated: %v", got)
	}
}

func testParameterAuthorization(t *testing.T, schema map[string]interface{}) tool.ParameterAuthorization {
	t.Helper()
	auth, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func testFunctionDefinition(name string, schema map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":       name,
			"parameters": schema,
		},
	}
}
