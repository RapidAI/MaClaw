package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestOntologySurfaceLocalDataAskRelaysToAsk(t *testing.T) {
	prevPost := localRelayPost
	prevEnabled := localRelayTestEnabled
	localRelayTestEnabled = true
	t.Cleanup(func() {
		localRelayPost = prevPost
		localRelayTestEnabled = prevEnabled
	})
	var calls []map[string]any
	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		copied := make(map[string]any, len(body))
		for key, value := range body {
			copied[key] = value
		}
		calls = append(calls, copied)
		return localRelayReply{OK: true, Text: `{"code":"ok"}`}, nil
	}

	if _, err := (localRelayModule{}).InvokeTool(context.Background(), localTaskTurn("execute"), localDataAskToolName, map[string]any{
		"question": "金额多少",
	}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("sibling calls = %d", len(calls))
	}
	if calls[0]["tool"] != "data_ontology_ask" || calls[0]["tool"] == "knowledge_search" {
		t.Fatalf("sibling tool = %v", calls[0]["tool"])
	}
	args := ontologySurfaceRelayArgs(t, calls[0])
	if len(args) != 1 || args["question"] != "金额多少" {
		t.Fatalf("sibling args = %+v", args)
	}

	calls = nil
	if _, err := (localRelayModule{}).InvokeTool(context.Background(), localTaskTurn("execute"), localTaskToolName, map[string]any{
		"tool":     "data_ontology_ask",
		"question": "金额多少",
	}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0]["tool"] != "data_ontology_ask" {
		t.Fatalf("local_task relay = %+v", calls)
	}
	nested := ontologySurfaceRelayArgs(t, calls[0])
	if nested["question"] != "金额多少" {
		t.Fatalf("local_task args = %+v", nested)
	}
}

func ontologySurfaceRelayArgs(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := body["args"].(string)
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	return args
}
