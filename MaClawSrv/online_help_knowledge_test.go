package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/hub/onlinehelp"
)

// TestOnlineHelpKnowledgeTwoTenants drives the shipped Hub knowledge handlers
// against a shipped MaClawSrv. Two Hub tenants share one MaClawSrv tenant and
// still get two help users. A text save and a delete stay on that owner. A
// browser upload hits the file-import route. The feature stays off.
func TestOnlineHelpKnowledgeTwoTenants(t *testing.T) {
	dataRoot, err := os.MkdirTemp(os.TempDir(), "ohk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataRoot) })
	svc, err := agentservice.NewService(agentservice.Config{
		DataRoot:    dataRoot,
		TokenSecret: "test-token-secret-0123456789012345",
	}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	knowledgeMgr, err := newKnowledgeStoreManager(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { knowledgeMgr.Close() })
	const adminSecret = "help-knowledge-admin-secret"
	server := NewHTTPServer(svc, adminSecret, knowledgeMgr)
	if server == nil {
		t.Fatal("NewHTTPServer returned nil")
	}
	t.Cleanup(server.Close)
	upstream := httptest.NewServer(server.Handler())
	t.Cleanup(upstream.Close)

	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	settings := newHelpKnowledgeSettings()
	seedHelpKnowledgeBot(t, settings, "tenant-a", upstream.URL, adminSecret, tenant.ID)
	seedHelpKnowledgeBot(t, settings, "tenant-b", upstream.URL, adminSecret, tenant.ID)

	get, post, del := onlinehelp.KnowledgeHandlers(settings)

	before := helpKnowledgeSourceCount(t, knowledgeMgr)
	rejected := doHelpKnowledgeMultipart(t, post, "tenant-a", "notes.exe", []byte("nope"), "")
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("rejected status = %d body = %s", rejected.Code, rejected.Body.String())
	}
	if code := helpKnowledgeErrorCode(t, rejected); code != "UNSUPPORTED_FILE_TYPE" {
		t.Fatalf("rejected code = %s body = %s", code, rejected.Body.String())
	}
	if got := helpKnowledgeSourceCount(t, knowledgeMgr); got != before {
		t.Fatalf("rejected upload changed sources %d -> %d", before, got)
	}
	png := doHelpKnowledgeMultipart(t, post, "tenant-a", "picture.png", []byte("png"), "")
	if png.Code != http.StatusBadRequest {
		t.Fatalf("png status = %d body = %s", png.Code, png.Body.String())
	}

	savedA := doHelpKnowledgeJSON(t, post, http.MethodPost, "/api/admin/online-help/knowledge", "tenant-a", "", map[string]string{
		"title": "tenant a note",
		"text":  "only tenant a can read this note",
	})
	if savedA.Code != http.StatusCreated {
		t.Fatalf("save A status = %d body = %s", savedA.Code, savedA.Body.String())
	}
	sourceA := helpKnowledgeField(t, savedA, "source_id")
	if sourceA == "" {
		t.Fatalf("save A body = %s", savedA.Body.String())
	}
	savedB := doHelpKnowledgeJSON(t, post, http.MethodPost, "/api/admin/online-help/knowledge", "tenant-b", "", map[string]string{
		"title": "tenant b note",
		"text":  "only tenant b can read this note",
	})
	if savedB.Code != http.StatusCreated {
		t.Fatalf("save B status = %d body = %s", savedB.Code, savedB.Body.String())
	}
	sourceB := helpKnowledgeField(t, savedB, "source_id")

	listA := doHelpKnowledgeJSON(t, get, http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", "", nil)
	listB := doHelpKnowledgeJSON(t, get, http.MethodGet, "/api/admin/online-help/knowledge", "tenant-b", "", nil)
	if listA.Code != http.StatusOK || listB.Code != http.StatusOK {
		t.Fatalf("lists A=%d B=%d", listA.Code, listB.Code)
	}
	itemsA := helpKnowledgeItems(t, listA)
	itemsB := helpKnowledgeItems(t, listB)
	if len(itemsA) != 1 || itemsA[0].ID != sourceA || itemsA[0].Kind != "text" || itemsA[0].Title != "tenant a note" || itemsA[0].Filename != "" {
		t.Fatalf("list A = %#v", itemsA)
	}
	if itemsA[0].Bytes != 0 || itemsA[0].UpdatedAt == "" || !strings.Contains(listA.Body.String(), `"bytes"`) {
		t.Fatalf("list A contract = %#v body=%s", itemsA[0], listA.Body.String())
	}
	if len(itemsB) != 1 || itemsB[0].ID != sourceB || itemsB[0].Kind != "text" {
		t.Fatalf("list B = %#v", itemsB)
	}
	if strings.Contains(listA.Body.String(), adminSecret) || strings.Contains(listA.Body.String(), "api_secret") || strings.Contains(listA.Body.String(), "Bearer ") {
		t.Fatalf("list leaked a secret: %s", listA.Body.String())
	}

	ownerA := helpKnowledgeOwner(t, knowledgeMgr, sourceA)
	ownerB := helpKnowledgeOwner(t, knowledgeMgr, sourceB)
	if ownerA == "" || ownerB == "" || ownerA == ownerB || ownerA == "maclaw-help" || ownerB == "maclaw-help" {
		t.Fatalf("owners A=%q B=%q", ownerA, ownerB)
	}
	emailA := helpKnowledgeUserEmail(t, upstream.URL, adminSecret, tenant.ID, ownerA)
	emailB := helpKnowledgeUserEmail(t, upstream.URL, adminSecret, tenant.ID, ownerB)
	if emailA != "maclaw-help+tenant-a@help.invalid" || emailB != "maclaw-help+tenant-b@help.invalid" {
		t.Fatalf("emails A=%q B=%q", emailA, emailB)
	}
	if loadHelpKnowledgeEnabled(settings, "tenant-a") || loadHelpKnowledgeEnabled(settings, "tenant-b") {
		t.Fatal("knowledge routes turned the feature on")
	}

	cross := doHelpKnowledgeJSON(t, del, http.MethodDelete, "/api/admin/online-help/knowledge/"+sourceA, "tenant-b", sourceA, nil)
	if cross.Code != http.StatusNotFound {
		t.Fatalf("cross delete status = %d body = %s", cross.Code, cross.Body.String())
	}
	if helpKnowledgeOwner(t, knowledgeMgr, sourceA) != ownerA {
		t.Fatal("cross delete removed tenant A's source")
	}
	removed := doHelpKnowledgeJSON(t, del, http.MethodDelete, "/api/admin/online-help/knowledge/"+sourceA, "tenant-a", sourceA, nil)
	if removed.Code != http.StatusOK {
		t.Fatalf("delete A status = %d body = %s", removed.Code, removed.Body.String())
	}
	afterDelete := doHelpKnowledgeJSON(t, get, http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", "", nil)
	if items := helpKnowledgeItems(t, afterDelete); len(items) != 0 {
		t.Fatalf("tenant A still lists %#v", items)
	}
	if still := helpKnowledgeItems(t, doHelpKnowledgeJSON(t, get, http.MethodGet, "/api/admin/online-help/knowledge", "tenant-b", "", nil)); len(still) != 1 || still[0].ID != sourceB {
		t.Fatalf("tenant B changed after A's delete: %#v", still)
	}

	uploaded := doHelpKnowledgeMultipart(t, post, "tenant-a", "Guide.MD", []byte("# guide\n"), "uploaded guide")
	if uploaded.Code != http.StatusAccepted {
		t.Fatalf("upload status = %d body = %s", uploaded.Code, uploaded.Body.String())
	}
	if helpKnowledgeField(t, uploaded, "job_id") == "" || helpKnowledgeField(t, uploaded, "filename") == "" {
		t.Fatalf("upload body = %s", uploaded.Body.String())
	}
	if helpKnowledgeNumber(t, uploaded, "file_count") != 1 {
		t.Fatalf("upload body = %s", uploaded.Body.String())
	}
	if strings.Contains(uploaded.Body.String(), "path is required") || strings.Contains(strings.ToLower(uploaded.Body.String()), "directory") {
		t.Fatalf("upload looks like a directory import: %s", uploaded.Body.String())
	}
	txt := doHelpKnowledgeMultipart(t, post, "tenant-b", "notes.TXT", []byte("plain"), "")
	if txt.Code != http.StatusAccepted || helpKnowledgeField(t, txt, "job_id") == "" {
		t.Fatalf("txt upload status = %d body = %s", txt.Code, txt.Body.String())
	}
}

type helpKnowledgeSettings struct {
	mu    sync.Mutex
	items map[string]string
}

func newHelpKnowledgeSettings() *helpKnowledgeSettings {
	return &helpKnowledgeSettings{items: map[string]string{}}
}

func (s *helpKnowledgeSettings) Set(_ context.Context, key, valueJSON string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[key] = valueJSON
	return nil
}

func (s *helpKnowledgeSettings) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.items[key], nil
}

func seedHelpKnowledgeBot(t *testing.T, settings *helpKnowledgeSettings, tenantID, baseURL, secret, srvTenant string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"base_url":         baseURL,
		"admin_secret":     secret,
		"maclaw_tenant_id": srvTenant,
		"bots":             []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	key := "tenant:" + tenantID + ":bot_management"
	if err := settings.Set(context.Background(), key, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func doHelpKnowledgeJSON(t *testing.T, handler http.Handler, method, target, tenantID, id string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(onlinehelp.WithTenantAdmin(req.Context(), tenantID))
	if id != "" {
		req.SetPathValue("id", id)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func doHelpKnowledgeMultipart(t *testing.T, handler http.Handler, tenantID, filename string, content []byte, title string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if title != "" {
		if err := writer.WriteField("title", title); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/online-help/knowledge", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(onlinehelp.WithTenantAdmin(req.Context(), tenantID))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func helpKnowledgeSourceCount(t *testing.T, mgr *knowledgeStoreManager) int {
	t.Helper()
	sources, err := mgr.Store().ListSources(context.Background(), knowledge.ListSourcesOptions{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	return len(sources)
}

func helpKnowledgeOwner(t *testing.T, mgr *knowledgeStoreManager, sourceID string) string {
	t.Helper()
	source, err := mgr.Store().GetSource(context.Background(), sourceID)
	if err != nil {
		t.Fatal(err)
	}
	return source.OwnerID
}

func helpKnowledgeUserEmail(t *testing.T, baseURL, secret, srvTenant, userID string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/v1/admin/tenants/"+srvTenant+"/users/"+userID, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-MaClaw-Admin-Secret", secret)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get user %s: %d %s", userID, resp.StatusCode, raw)
	}
	var user struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(raw, &user); err != nil {
		t.Fatal(err)
	}
	return user.Email
}

func loadHelpKnowledgeEnabled(settings *helpKnowledgeSettings, tenantID string) bool {
	raw, _ := settings.Get(context.Background(), "tenant:"+tenantID+":online_help")
	var stored struct {
		Enabled bool `json:"enabled"`
	}
	_ = json.Unmarshal([]byte(raw), &stored)
	return stored.Enabled
}

type helpKnowledgeListItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Filename  string `json:"filename"`
	Bytes     int64  `json:"bytes"`
	UpdatedAt string `json:"updated_at"`
}

func helpKnowledgeItems(t *testing.T, rr *httptest.ResponseRecorder) []helpKnowledgeListItem {
	t.Helper()
	var body struct {
		Items []helpKnowledgeListItem `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode items: %v body=%s", err, rr.Body.String())
	}
	return body.Items
}

func helpKnowledgeField(t *testing.T, rr *httptest.ResponseRecorder, key string) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode field: %v body=%s", err, rr.Body.String())
	}
	value, _ := body[key].(string)
	return value
}

func helpKnowledgeNumber(t *testing.T, rr *httptest.ResponseRecorder, key string) int {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	value, _ := body[key].(float64)
	return int(value)
}

func helpKnowledgeErrorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Code
}
