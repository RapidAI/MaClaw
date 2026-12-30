package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type fakeMCPResourcesAPI struct {
	tasks        []mcpTaskView
	artifactBody mcpArtifactBody
	artifactErr  error
	accessLogs   []string
}

func (f *fakeMCPResourcesAPI) mcpListModels(context.Context) (mcpModelCatalog, error) {
	return mcpModelCatalog{}, nil
}
func (f *fakeMCPResourcesAPI) mcpCreateTask(context.Context, mcpCreateArgs) (mcpTaskView, error) {
	return mcpTaskView{}, nil
}
func (f *fakeMCPResourcesAPI) mcpGetTask(_ context.Context, projectPath, _ string) (mcpTaskView, error) {
	return mcpTaskView{ProjectPath: projectPath, Name: "demo", Status: "running"}, nil
}
func (f *fakeMCPResourcesAPI) mcpStopTask(context.Context, string) (mcpTaskView, error) {
	return mcpTaskView{}, nil
}
func (f *fakeMCPResourcesAPI) mcpSendCommand(context.Context, string, string, string, string, bool) (mcpTaskView, error) {
	return mcpTaskView{}, nil
}
func (f *fakeMCPResourcesAPI) mcpListTasks(context.Context) ([]mcpTaskView, error) {
	return f.tasks, nil
}
func (f *fakeMCPResourcesAPI) mcpReadLog(_ context.Context, projectPath, _ string, _ int) (mcpLogPage, error) {
	return mcpLogPage{ProjectPath: projectPath}, nil
}
func (f *fakeMCPResourcesAPI) mcpListArtifacts(_ context.Context, projectPath string) (mcpArtifactList, error) {
	return mcpArtifactList{ProjectPath: projectPath}, nil
}
func (f *fakeMCPResourcesAPI) mcpReadArtifact(_ context.Context, projectPath, relPath string, _ bool) (mcpArtifactBody, error) {
	if f.artifactErr != nil {
		return mcpArtifactBody{}, f.artifactErr
	}
	body := f.artifactBody
	body.ProjectPath = projectPath
	body.Path = relPath
	return body, nil
}
func (f *fakeMCPResourcesAPI) mcpGetRequest(context.Context, string) (mcpRequestView, error) {
	return mcpRequestView{}, nil
}
func (f *fakeMCPResourcesAPI) mcpCapabilities(context.Context) (mcpCapabilityView, error) {
	return mcpCapabilityView{SchemaVersion: mcpSchemaVersion}, nil
}
func (f *fakeMCPResourcesAPI) mcpRetrySteps(context.Context, string, []string, string, string, bool) (mcpTaskView, error) {
	return mcpTaskView{}, nil
}
func (f *fakeMCPResourcesAPI) mcpBrowserTest(context.Context, string, string, string, string, string, string, string, string, []string) (mcpBrowserResult, error) {
	return mcpBrowserResult{}, nil
}
func (f *fakeMCPResourcesAPI) mcpPackArtifacts(context.Context, string, []string) (mcpPackResult, error) {
	return mcpPackResult{}, nil
}
func (f *fakeMCPResourcesAPI) recordMCPAccess(_ context.Context, action, task, projectPath string) {
	f.accessLogs = append(f.accessLogs, action+"|"+task+"|"+projectPath)
}

func postMCPHostRPC(t *testing.T, handler http.Handler, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer mck_test")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal response: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestMCPHostInitializeAdvertisesResourcesAndPrompts(t *testing.T) {
	api := &fakeMCPResourcesAPI{}
	handler := newMCPHTTPTokens(func() []string { return []string{"mck_test"} }, api, nil)
	resp := postMCPHostRPC(t, handler, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	result, _ := resp["result"].(map[string]any)
	caps, _ := result["capabilities"].(map[string]any)
	if caps["resources"] == nil || caps["prompts"] == nil || caps["tools"] == nil {
		t.Fatalf("expected tools, resources, and prompts capabilities, got %#v", caps)
	}
}

func TestMCPHostResourcesListReadAndAudit(t *testing.T) {
	winPath := `D:\workprj\demo app`
	api := &fakeMCPResourcesAPI{
		tasks: []mcpTaskView{{ProjectPath: winPath, Name: "demo", Status: "running"}},
		artifactBody: mcpArtifactBody{
			Text: "package main",
		},
	}
	handler := newMCPHTTPTokens(func() []string { return []string{"mck_test"} }, api, nil)

	listResp := postMCPHostRPC(t, handler, `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`)
	listResult, _ := listResp["result"].(map[string]any)
	resources, _ := listResult["resources"].([]any)
	if len(resources) < 4 {
		t.Fatalf("expected >=4 resources (3 static + 1 task), got %d", len(resources))
	}

	q := url.Values{}
	q.Set("project_path", winPath)
	q.Set("path", "main.go")
	artifactURI := "maclaw://task/artifact?" + q.Encode()
	readBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "resources/read",
		"params":  map[string]any{"uri": artifactURI},
	})
	readResp := postMCPHostRPC(t, handler, string(readBody))
	readResult, _ := readResp["result"].(map[string]any)
	contents, _ := readResult["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("expected 1 content item, got %#v", readResult)
	}
	first, _ := contents[0].(map[string]any)
	if first["text"] != "package main" {
		t.Fatalf("unexpected artifact text: %#v", first)
	}
	if len(api.accessLogs) == 0 || !strings.HasPrefix(api.accessLogs[0], "read_resource|") {
		t.Fatalf("expected read_resource audit log, got %#v", api.accessLogs)
	}

	// Path traversal error from mcpReadArtifact propagates as JSON-RPC error.
	api.artifactErr = errors.New("path escapes working directory")
	errResp := postMCPHostRPC(t, handler, string(readBody))
	if errResp["error"] == nil {
		t.Fatalf("expected JSON-RPC error for rejected artifact path, got %#v", errResp)
	}
}

func TestMCPHostPromptsListAndGet(t *testing.T) {
	api := &fakeMCPResourcesAPI{}
	handler := newMCPHTTPTokens(func() []string { return []string{"mck_test"} }, api, nil)

	listResp := postMCPHostRPC(t, handler, `{"jsonrpc":"2.0","id":4,"method":"prompts/list"}`)
	listResult, _ := listResp["result"].(map[string]any)
	prompts, _ := listResult["prompts"].([]any)
	if len(prompts) != 3 {
		t.Fatalf("expected 3 prompts, got %d", len(prompts))
	}

	getResp := postMCPHostRPC(t, handler, `{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"create_coding_task","arguments":{"project_path":"D:\\workprj\\demo","goal":"fix bug"}}}`)
	getResult, _ := getResp["result"].(map[string]any)
	msgs, _ := getResult["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %#v", getResult)
	}

	// Missing required arg returns -32602.
	badResp := postMCPHostRPC(t, handler, `{"jsonrpc":"2.0","id":6,"method":"prompts/get","params":{"name":"create_coding_task","arguments":{"project_path":"D:\\workprj\\demo"}}}`)
	errObj, _ := badResp["error"].(map[string]any)
	if errObj == nil || errObj["code"] != float64(-32602) {
		t.Fatalf("expected -32602 for missing goal, got %#v", badResp)
	}
}
