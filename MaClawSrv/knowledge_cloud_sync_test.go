package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// The cloud knowledge mirror, read side.
//
// The notes a person's own computers publish to the Hub are pulled into the
// library the bots search, so a bot that cannot reach that computer still
// knows what the person wrote on it.

type knowledgeCloudTestHub struct {
	mu       sync.Mutex
	envelope knowledgeCloudEnvelope
	digest   string
	requests int
	server   *httptest.Server
}

func newKnowledgeCloudTestHub(t *testing.T) *knowledgeCloudTestHub {
	t.Helper()
	hub := &knowledgeCloudTestHub{digest: "sha256:cloud-1"}
	hub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.mu.Lock()
		hub.requests++
		envelope := hub.envelope
		digest := hub.digest
		hub.mu.Unlock()
		if r.URL.Path != knowledgeCloudSyncPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if match := strings.TrimSpace(r.Header.Get("If-None-Match")); match != "" && match == digest {
			w.Header().Set(knowledgeCloudSyncDigestHeader, digest)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		body, err := json.Marshal(envelope)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(knowledgeCloudSyncDigestHeader, digest)
		_, _ = w.Write(body)
	}))
	t.Cleanup(hub.server.Close)
	return hub
}

func (h *knowledgeCloudTestHub) setMirror(sources []knowledgePackageSource) {
	h.mu.Lock()
	h.envelope = knowledgeCloudEnvelope{
		MachineID: "m_macmini",
		Package: knowledgePackage{
			Manifest: knowledgePackageManifest{
				Format:    "maclaw.knowledge.package",
				Version:   1,
				PackageID: "kxp_cloud",
				Title:     "maclaw knowledge mirror",
				TenantID:  "hub-tenant",
				OwnerID:   "hub-user",
			},
			Sources: sources,
		},
	}
	h.digest = "sha256:cloud-" + sources[0].ID + "-" + sources[0].Content
	h.mu.Unlock()
}

func (h *knowledgeCloudTestHub) requestCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.requests
}

func newKnowledgeCloudTestService(t *testing.T, hubURL string) (*agentservice.Service, agentservice.Principal) {
	t.Helper()
	ctx := context.Background()
	svc, err := agentservice.NewService(
		agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"},
		agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		RemoteHubURL:      hubURL,
		RemoteViewerToken: "viewer-token",
		RemoteUserID:      "hub-user",
		RemoteTenantID:    "hub-tenant",
	}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	return svc, p
}

func newKnowledgeCloudTestStore(t *testing.T) *knowledge.SQLiteStore {
	t.Helper()
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// A note the person's computer published reaches the library the bot
// searches, and it still says which computer it was written on.
func TestKnowledgeCloudSyncImportsTheMirrorIntoTheBotLibrary(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	hub.setMirror([]knowledgePackageSource{{
		ID:       "ksrc_macmini",
		Kind:     "text",
		Title:    "Mac mini 连接信息",
		Content:  "the intranet box lives at 192.168.1.155",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T10:00:00Z",
	}})
	svc, p := newKnowledgeCloudTestService(t, hub.server.URL)
	store := newKnowledgeCloudTestStore(t)
	coordinator := &knowledgeCloudSyncCoordinator{svc: svc, store: store}

	written, err := coordinator.syncUser(context.Background(), p)
	if err != nil {
		t.Fatalf("syncUser: %v", err)
	}
	if written != 1 {
		t.Fatalf("wrote %d notes, want 1", written)
	}

	hits, err := store.Search(context.Background(), knowledge.SearchOptions{
		Query:    "192.168.1.155",
		TenantID: "hub-tenant",
		OwnerID:  "hub-user",
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("the mirrored note is not in the library the bot searches")
	}
	// The computer the note was written on travels with it.
	machines, err := store.SourceMachines(context.Background(), []string{"ksrc_macmini"})
	if err != nil {
		t.Fatalf("SourceMachines: %v", err)
	}
	if machines["ksrc_macmini"] != "m_macmini" {
		t.Fatalf("mirrored note machine = %q, want m_macmini", machines["ksrc_macmini"])
	}
}

// A note that changed on the person's computer replaces the note the mirror
// already holds: one row, the same identity, the new text.
func TestKnowledgeCloudSyncReplacesAChangedNoteInPlace(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_macmini",
		Title:     "Mac mini",
		Content:   "192.168.1.155",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T10:00:00Z",
	}})
	svc, p := newKnowledgeCloudTestService(t, hub.server.URL)
	store := newKnowledgeCloudTestStore(t)
	coordinator := &knowledgeCloudSyncCoordinator{svc: svc, store: store}
	ctx := context.Background()
	if _, err := coordinator.syncUser(ctx, p); err != nil {
		t.Fatalf("first sync: %v", err)
	}

	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_macmini",
		Title:     "Mac mini",
		Content:   "192.168.1.156",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T11:00:00Z",
	}})
	if _, err := coordinator.syncUser(ctx, p); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: 50, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	if len(sources) != 1 {
		t.Fatalf("the library holds %d sources after a change, want 1", len(sources))
	}
	if sources[0].ID != "ksrc_macmini" {
		t.Fatalf("the changed note changed identity: %q", sources[0].ID)
	}
	hits, err := store.Search(ctx, knowledge.SearchOptions{
		Query:    "192.168.1.156",
		TenantID: "hub-tenant",
		OwnerID:  "hub-user",
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("the new text of the changed note is not searchable")
	}
}

// A note the person deleted must not keep answering the bot.
func TestKnowledgeCloudSyncRemovesADeletedNote(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_gone",
		Title:     "a note that goes away",
		Content:   "bye",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T10:00:00Z",
	}})
	svc, p := newKnowledgeCloudTestService(t, hub.server.URL)
	store := newKnowledgeCloudTestStore(t)
	coordinator := &knowledgeCloudSyncCoordinator{svc: svc, store: store}
	ctx := context.Background()
	if _, err := coordinator.syncUser(ctx, p); err != nil {
		t.Fatalf("first sync: %v", err)
	}

	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_other",
		Title:     "another note",
		Content:   "still here",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T11:00:00Z",
	}})
	if _, err := coordinator.syncUser(ctx, p); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	sources, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: 50, Status: "all"})
	if err != nil {
		t.Fatalf("ListSources: %v", err)
	}
	for _, source := range sources {
		if source.ID == "ksrc_gone" {
			t.Fatal("the deleted note is still in the library")
		}
	}
	found := false
	for _, source := range sources {
		if source.ID == "ksrc_other" {
			found = true
		}
	}
	if !found {
		t.Fatal("the new note did not arrive")
	}
}

// A desktop that already has the current mirror is not written to again.
func TestKnowledgeCloudSyncSkipsAnUnchangedMirror(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_macmini",
		Title:     "Mac mini",
		Content:   "192.168.1.155",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T10:00:00Z",
	}})
	svc, p := newKnowledgeCloudTestService(t, hub.server.URL)
	store := newKnowledgeCloudTestStore(t)
	coordinator := &knowledgeCloudSyncCoordinator{svc: svc, store: store}
	ctx := context.Background()
	if _, err := coordinator.syncUser(ctx, p); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	written, err := coordinator.syncUser(ctx, p)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if written != 0 {
		t.Fatalf("an unchanged mirror wrote %d notes, want 0", written)
	}
}

// The bot must ask the cloud half under the Hub account too: the
// mirrored notes are filed under that identity, and a bot that asks only
// under the desktop account reads an empty library and says the person never
// wrote the note down.
func TestLocalKnowledgeSearchAsksTheCloudHalfUnderTheHubAccount(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })
	prevCloud := localKnowledgeCloudSearch
	t.Cleanup(func() { localKnowledgeCloudSearch = prevCloud })

	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: `{"ok":true,"query":"q","count":0,"results":[]}`}, nil
	}
	var owners []string
	localKnowledgeCloudSearch = func(_ context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error) {
		owners = append(owners, tenantID+"/"+ownerID)
		return nil, nil
	}

	if _, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_macmini"), localKnowledgeToolName, map[string]any{
		"query": "macmini",
	}); err != nil {
		t.Fatalf("InvokeTool: %v", err)
	}
	found := false
	for _, owner := range owners {
		if owner == "t1/user-a" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the cloud half was asked under %v, want the Hub account t1/user-a", owners)
	}
}

// An account without Hub credentials has no mirror to read.
func TestKnowledgeCloudSyncWithoutHubCredentialsDoesNothing(t *testing.T) {
	hub := newKnowledgeCloudTestHub(t)
	hub.setMirror([]knowledgePackageSource{{
		ID:        "ksrc_macmini",
		Title:     "Mac mini",
		Content:   "192.168.1.155",
		MachineID: "m_macmini",
		UpdatedAt: "2026-12-06T10:00:00Z",
	}})
	ctx := context.Background()
	svc, err := agentservice.NewService(
		agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"},
		agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	store := newKnowledgeCloudTestStore(t)
	coordinator := &knowledgeCloudSyncCoordinator{svc: svc, store: store}

	written, err := coordinator.syncUser(ctx, p)
	if err != nil {
		t.Fatalf("syncUser: %v", err)
	}
	if written != 0 {
		t.Fatalf("wrote %d notes without Hub credentials, want 0", written)
	}
	if hub.requestCount() != 0 {
		t.Fatalf("the Hub was asked %d times without credentials", hub.requestCount())
	}
}