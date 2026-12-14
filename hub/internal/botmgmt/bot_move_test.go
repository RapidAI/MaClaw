package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// moveSrvStub is a MaClawSrv stub that answers the calls a move makes: the
// token exchange, the instance read and the instance create.
type moveSrvStub struct {
	mu       sync.Mutex
	hits     []string
	created  []map[string]any
	metadata map[string]string
	token    string
	// onCreate runs right after the stub accepted an instance, so a test
	// can change the Hub record while the move is still running.
	onCreate func()
}

func (m *moveSrvStub) hit(method, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hits = append(m.hits, method+" "+path)
}

func (m *moveSrvStub) hitCount(prefix string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, item := range m.hits {
		if strings.HasPrefix(item, prefix) {
			n++
		}
	}
	return n
}

func (m *moveSrvStub) lastCreated() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.created) == 0 {
		return nil
	}
	return m.created[len(m.created)-1]
}

func (m *moveSrvStub) serve() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.hit(r.Method, r.URL.Path)
		switch {
		case r.URL.Path == "/api/v1/auth/token":
			_, _ = io.WriteString(w, fmt.Sprintf(`{"access_token":%q}`, m.token))
		case r.URL.Path == "/api/v1/instances" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			m.mu.Lock()
			m.created = append(m.created, body)
			onCreate := m.onCreate
			m.mu.Unlock()
			if onCreate != nil {
				onCreate()
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"id":"inst-%s"}`, m.token))
		case strings.HasPrefix(r.URL.Path, "/api/v1/instances/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			m.mu.Lock()
			meta := m.metadata
			m.mu.Unlock()
			out, _ := json.Marshal(map[string]any{
				"id":       strings.TrimPrefix(r.URL.Path, "/api/v1/instances/"),
				"metadata": meta,
			})
			_, _ = w.Write(out)
		default:
			http.NotFound(w, r)
		}
	}))
}

// moveRecord is a tenant with one bot and one node srv. The bot runs on the
// public srv unless botNode names a node.
func moveRecord(publicURL, nodeURL, botNode, botInstance string) record {
	alice := ownerPrincipal{
		HubUserID: "alice", TenantID: "t1", UserID: "u-alice",
		APIKey: "ak-alice-public", APISecret: "sk-alice-public",
	}
	return record{
		BaseURL: publicURL, AccessToken: "public-access", AdminSecret: "public-admin",
		Grants:     []Grant{{ID: "g-a", Scope: ScopeUser, TargetID: "alice"}},
		Principals: []ownerPrincipal{alice},
		NodeLinks: []nodeLink{{
			NodeID: "node-1", BaseURL: nodeURL, AdminSecret: "node-admin",
			Principals: []ownerPrincipal{{
				HubUserID: "alice", TenantID: "t1", UserID: "u-alice",
				APIKey: "ak-alice-node", APISecret: "sk-alice-node",
			}},
		}},
		OwnerNode: map[string]string{"alice": "node-1"},
		Bots: []Bot{{
			ID: "bot-1", Name: "Move Bot", Description: "desc",
			InstanceID: botInstance, OwnerUserID: "alice", NodeID: botNode,
			CreatedAt: "2026-12-01T00:00:00Z",
		}},
	}
}

func TestMoveBotToNodeSrvCreatesTheInstanceThere(t *testing.T) {
	public := &moveSrvStub{token: "public", metadata: map[string]string{
		"hub_bot":              "1",
		"hub_bot_id":           "bot-1",
		"llm_service_group_id": botLLMServiceGroupID,
		// Stale marks the old instance carried: the record says the bot has
		// a shared desktop, so the new instance must not keep them.
		"hub_bot_desktop": "none",
		"hub_desktop_bot": "bot-1",
	}}
	node := &moveSrvStub{token: "node"}
	publicSrv := public.serve()
	defer publicSrv.Close()
	nodeSrv := node.serve()
	defer nodeSrv.Close()

	svc, settings := newStubService(publicSrv)
	useDirectNodeDial(svc)
	seedRecord(t, settings, "tenant-a", moveRecord(publicSrv.URL, nodeSrv.URL, "", "inst-public"))

	result, err := svc.MoveBotToSrv(context.Background(), "tenant-a", "bot-1", "node-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.FromNodeID != "" || result.ToNodeID != "node-1" {
		t.Fatalf("result = %+v", result)
	}
	if result.FromInstanceID != "inst-public" || result.ToInstanceID != "inst-node" {
		t.Fatalf("result = %+v", result)
	}
	if !result.SettingsCarried || !result.HistoryStays {
		t.Fatalf("result = %+v", result)
	}
	if public.hitCount("POST /api/v1/instances") != 0 {
		t.Fatalf("the old srv created an instance: %v", public.hits)
	}
	if public.hitCount("GET /api/v1/instances/") != 1 {
		t.Fatalf("the old instance was not read: %v", public.hits)
	}
	if node.hitCount("POST /api/v1/instances") != 1 {
		t.Fatalf("the node srv did not create the instance: %v", node.hits)
	}
	body := node.lastCreated()
	meta, _ := body["metadata"].(map[string]any)
	if meta == nil {
		t.Fatalf("created body = %v", body)
	}
	if meta["hub_bot_id"] != "bot-1" || meta["hub_bot"] != "1" {
		t.Fatalf("metadata = %v", meta)
	}
	if meta["llm_service_group_id"] != botLLMServiceGroupID {
		t.Fatalf("metadata = %v", meta)
	}
	if meta["hub_user_id"] != "alice" {
		t.Fatalf("metadata = %v", meta)
	}
	team, _ := meta["hub_bot_team"].(string)
	if strings.Count(team, "bot-1\t") != 1 {
		t.Fatalf("the roster names the moved bot %d times: %q", strings.Count(team, "bot-1\t"), team)
	}
	if _, stale := meta["hub_bot_desktop"]; stale {
		t.Fatalf("the new instance kept a stale desktop mark: %v", meta)
	}
	if _, stale := meta["hub_desktop_bot"]; stale {
		t.Fatalf("the new instance kept a stale isolated mark: %v", meta)
	}
	stored := storedRecord(t, settings, "tenant-a")
	if len(stored.Bots) != 1 {
		t.Fatalf("stored bots = %+v", stored.Bots)
	}
	if stored.Bots[0].NodeID != "node-1" || stored.Bots[0].InstanceID != "inst-node" {
		t.Fatalf("stored bot = %+v", stored.Bots[0])
	}
}

func TestMoveBotToASrvWithoutALinkIsRefused(t *testing.T) {
	public := &moveSrvStub{token: "public"}
	node := &moveSrvStub{token: "node"}
	publicSrv := public.serve()
	defer publicSrv.Close()
	nodeSrv := node.serve()
	defer nodeSrv.Close()

	svc, settings := newStubService(publicSrv)
	useDirectNodeDial(svc)
	seedRecord(t, settings, "tenant-a", moveRecord(publicSrv.URL, nodeSrv.URL, "", "inst-public"))

	_, err := svc.MoveBotToSrv(context.Background(), "tenant-a", "bot-1", "node-unknown")
	if !errors.Is(err, ErrMoveTarget) {
		t.Fatalf("err = %v", err)
	}
	stored := storedRecord(t, settings, "tenant-a")
	if stored.Bots[0].NodeID != "" || stored.Bots[0].InstanceID != "inst-public" {
		t.Fatalf("the bot moved anyway: %+v", stored.Bots[0])
	}
	if node.hitCount("POST /api/v1/instances") != 0 {
		t.Fatalf("an instance was created anyway: %v", node.hits)
	}
}

func TestMoveBotToTheSrvItAlreadyRunsOnChangesNothing(t *testing.T) {
	public := &moveSrvStub{token: "public"}
	node := &moveSrvStub{token: "node"}
	publicSrv := public.serve()
	defer publicSrv.Close()
	nodeSrv := node.serve()
	defer nodeSrv.Close()

	svc, settings := newStubService(publicSrv)
	useDirectNodeDial(svc)
	seedRecord(t, settings, "tenant-a", moveRecord(publicSrv.URL, nodeSrv.URL, "node-1", "inst-node"))

	result, err := svc.MoveBotToSrv(context.Background(), "tenant-a", "bot-1", "node-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.FromNodeID != "node-1" || result.ToNodeID != "node-1" {
		t.Fatalf("result = %+v", result)
	}
	if result.FromInstanceID != "inst-node" || result.ToInstanceID != "inst-node" {
		t.Fatalf("result = %+v", result)
	}
	if node.hitCount("POST /api/v1/instances") != 0 {
		t.Fatalf("the srv created an instance for a bot that stays: %v", node.hits)
	}
}

func TestMoveBotRefusesWhenTheBotMovedWhileItRan(t *testing.T) {
	public := &moveSrvStub{token: "public", metadata: map[string]string{"hub_bot_id": "bot-1"}}
	node := &moveSrvStub{token: "node"}
	publicSrv := public.serve()
	defer publicSrv.Close()
	nodeSrv := node.serve()
	defer nodeSrv.Close()

	svc, settings := newStubService(publicSrv)
	useDirectNodeDial(svc)
	seedRecord(t, settings, "tenant-a", moveRecord(publicSrv.URL, nodeSrv.URL, "", "inst-public"))
	// Another move takes the bot while this one creates its instance.
	node.onCreate = func() {
		rec := storedRecord(t, settings, "tenant-a")
		if len(rec.Bots) == 0 {
			return
		}
		rec.Bots[0].NodeID = "node-2"
		rec.Bots[0].InstanceID = "inst-other"
		raw, err := json.Marshal(rec)
		if err != nil {
			return
		}
		_ = settings.Set(context.Background(), storageKey("tenant-a"), string(raw))
	}

	if _, err := svc.MoveBotToSrv(context.Background(), "tenant-a", "bot-1", "node-1"); !errors.Is(err, ErrBotMoved) {
		t.Fatalf("err = %v", err)
	}
	if node.hitCount("DELETE /api/v1/instances/") != 1 {
		t.Fatalf("the orphan instance was not removed: %v", node.hits)
	}
	stored := storedRecord(t, settings, "tenant-a")
	if stored.Bots[0].InstanceID != "inst-other" || stored.Bots[0].NodeID != "node-2" {
		t.Fatalf("the other move was overwritten: %+v", stored.Bots[0])
	}
}

// moveFailSettings fails every write, so the bot record cannot be saved.
type moveFailSettings struct {
	*memSettings
	fail bool
}

func (m *moveFailSettings) Set(ctx context.Context, key, value string) error {
	if m.fail {
		return errors.New("settings store down")
	}
	return m.memSettings.Set(ctx, key, value)
}

func TestMoveBotRemovesTheNewInstanceWhenTheRecordCannotBeSaved(t *testing.T) {
	public := &moveSrvStub{token: "public", metadata: map[string]string{"hub_bot_id": "bot-1"}}
	node := &moveSrvStub{token: "node"}
	publicSrv := public.serve()
	defer publicSrv.Close()
	nodeSrv := node.serve()
	defer nodeSrv.Close()

	settings := &moveFailSettings{memSettings: &memSettings{}}
	svc := NewService(settings)
	svc.HTTP = publicSrv.Client()
	svc.LanDesktopAvailable = func(context.Context, string, string) bool { return true }
	useDirectNodeDial(svc)
	seedRecord(t, settings.memSettings, "tenant-a", moveRecord(publicSrv.URL, nodeSrv.URL, "", "inst-public"))
	settings.fail = true

	if _, err := svc.MoveBotToSrv(context.Background(), "tenant-a", "bot-1", "node-1"); err == nil {
		t.Fatal("the move reported success although the record was not saved")
	}
	if node.hitCount("DELETE /api/v1/instances/") != 1 {
		t.Fatalf("the orphan instance was not removed: %v", node.hits)
	}
}
