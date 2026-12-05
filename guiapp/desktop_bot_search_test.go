package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// botSearchHubStub answers the team-wide search-engine route like the Hub
// does: the GET returns the stored document, the PUT stores what it got
// and returns the saved document.
type botSearchHubStub struct {
	server *httptest.Server
	gets   int
	puts   int
	last   botSearchHubPut
}

// botSearchHubPut is the request the PUT carried.
type botSearchHubPut struct {
	method string
	path   string
	auth   string
	body   map[string]any
}

func newBotSearchHubStub(t *testing.T, response string, status int) *botSearchHubStub {
	t.Helper()
	stub := &botSearchHubStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/search-engines" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			stub.gets++
		case http.MethodPut:
			stub.puts++
			raw, _ := io.ReadAll(r.Body)
			body := map[string]any{}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("PUT body is not JSON: %v (%s)", err, raw)
			}
			stub.last = botSearchHubPut{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body}
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

// botSearchApp returns a desktop app whose Hub is the given stub.
func botSearchApp(t *testing.T, hubURL string) *App {
	t.Helper()
	return &App{
		testHomeDir:      t.TempDir(),
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:       hubURL,
			RemoteMachineToken: "machine-token",
		},
	}
}

// app returns a desktop app whose Hub is the stub.
func (s *botSearchHubStub) app(t *testing.T) *App {
	t.Helper()
	return botSearchApp(t, s.server.URL)
}

// botSearchTestHubStub answers the probe route like the Hub does: it
// records what the GUI sent and returns the outcome of one probe.
type botSearchTestHubStub struct {
	server *httptest.Server
	last   botSearchHubPut
}

func newBotSearchTestHubStub(t *testing.T, response string, status int) *botSearchTestHubStub {
	t.Helper()
	stub := &botSearchTestHubStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/search-engines/test" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("POST body is not JSON: %v (%s)", err, raw)
		}
		stub.last = botSearchHubPut{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(stub.server.Close)
	return stub
}
func TestGetBotSearchEnginesReadsTheTeamSetting(t *testing.T) {
	stub := newBotSearchHubStub(t, `{"preset":"mainland","mode":"priority","engines":[{"id":"bing_cn","name":"Bing","enabled":true,"priority":1,"transport":"http_html","needs_api_key":false,"has_api_key":false},{"id":"brave","name":"Brave","enabled":true,"priority":2,"transport":"api_json","needs_api_key":true,"has_api_key":true}],"default_engine_ids":["bing_cn","baidu"]}`, http.StatusOK)
	app := stub.app(t)

	view, err := app.GetBotSearchEngines()
	if err != nil {
		t.Fatalf("GetBotSearchEngines: %v", err)
	}
	if stub.gets != 1 {
		t.Fatalf("gets = %d, want 1", stub.gets)
	}
	if view.Preset != "mainland" || view.Mode != "priority" {
		t.Fatalf("view = %+v", view)
	}
	if len(view.Engines) != 2 {
		t.Fatalf("engines = %+v", view.Engines)
	}
	first := view.Engines[0]
	if first.ID != "bing_cn" || first.Name != "Bing" || !first.Enabled || first.Priority != 1 || first.Transport != "http_html" {
		t.Fatalf("first engine = %+v", first)
	}
	if first.NeedsKey || first.HasKey {
		t.Fatalf("bing_cn must not need or have a key: %+v", first)
	}
	second := view.Engines[1]
	if second.ID != "brave" || second.Name != "Brave Search API" || !second.Enabled || second.Priority != 2 || second.Transport != "api_json" {
		t.Fatalf("second engine = %+v", second)
	}
	if !second.NeedsKey || !second.HasKey {
		t.Fatalf("brave must need a key and have one: %+v", second)
	}
	if len(view.DefaultEngineIDs) != 2 || view.DefaultEngineIDs[0] != "bing_cn" || view.DefaultEngineIDs[1] != "baidu" {
		t.Fatalf("default_engine_ids = %v", view.DefaultEngineIDs)
	}
}

// A key the Hub echoes back must not reach the frontend: the view has no
// field for it, so the answer is dropped on the way in.
func TestGetBotSearchEnginesDropsAnEchoedKey(t *testing.T) {
	stub := newBotSearchHubStub(t, `{"preset":"mainland","mode":"priority","engines":[{"id":"brave","name":"Brave","enabled":true,"priority":1,"transport":"api_json","needs_api_key":true,"has_api_key":true,"api_key":"sk-live-should-not-leak"}],"default_engine_ids":["brave"]}`, http.StatusOK)
	app := stub.app(t)

	view, err := app.GetBotSearchEngines()
	if err != nil {
		t.Fatalf("GetBotSearchEngines: %v", err)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-live-should-not-leak") {
		t.Fatalf("the view leaked the key: %s", raw)
	}
	if strings.Contains(string(raw), "\"api_key\":") {
		t.Fatalf("the view carries an api_key field: %s", raw)
	}
}

// The display name comes from the local name table, so an engine reads the
// same here as in the local 搜索设置 dialog. An id the table does not know
// keeps the name the Hub gave it.
func TestBotSearchEnginesUseTheLocalEngineNames(t *testing.T) {
	stub := newBotSearchHubStub(t, `{"preset":"mainland","mode":"priority","engines":[{"id":"brave","name":"Brave","enabled":true,"priority":1,"transport":"api_json","needs_api_key":true,"has_api_key":false},{"id":"new_engine","name":"New Engine","enabled":true,"priority":2,"transport":"api_json","needs_api_key":true,"has_api_key":false}],"default_engine_ids":["brave"]}`, http.StatusOK)
	app := stub.app(t)

	view, err := app.GetBotSearchEngines()
	if err != nil {
		t.Fatalf("GetBotSearchEngines: %v", err)
	}
	if len(view.Engines) != 2 {
		t.Fatalf("engines = %+v", view.Engines)
	}
	if view.Engines[0].Name != "Brave Search API" {
		t.Fatalf("brave name = %q, want the local table name", view.Engines[0].Name)
	}
	if view.Engines[1].Name != "New Engine" {
		t.Fatalf("an unknown id must keep the Hub name, got %q", view.Engines[1].Name)
	}
}

func TestSetBotSearchEnginesForwardsEnginesAndClearList(t *testing.T) {
	stub := newBotSearchHubStub(t, `{"preset":"mainland","mode":"priority","engines":[{"id":"brave","name":"Brave","enabled":true,"priority":1,"transport":"api_json","needs_api_key":true,"has_api_key":true},{"id":"bing_cn","name":"Bing","enabled":true,"priority":2,"transport":"http_html","needs_api_key":false,"has_api_key":false}],"default_engine_ids":["bing_cn"]}`, http.StatusOK)
	app := stub.app(t)

	view, err := app.SetBotSearchEngines(SaveBotSearchEnginesRequest{
		Engines: []BotSearchEngineSave{
			{ID: "brave", Enabled: true, Priority: 1, APIKey: "sk-live-brave-key"},
			{ID: "bing_cn", Enabled: true, Priority: 2},
		},
		ClearAPIKeyEngineIDs: []string{"tavily"},
	})
	if err != nil {
		t.Fatalf("SetBotSearchEngines: %v", err)
	}
	if stub.puts != 1 {
		t.Fatalf("puts = %d, want 1", stub.puts)
	}
	if stub.last.method != http.MethodPut || stub.last.path != "/api/v1/bots/search-engines" {
		t.Fatalf("put = %+v", stub.last)
	}
	if stub.last.auth != "Bearer machine-token" {
		t.Fatalf("authorization = %q", stub.last.auth)
	}
	engines, ok := stub.last.body["engines"].([]any)
	if !ok || len(engines) != 2 {
		t.Fatalf("put engines = %#v", stub.last.body["engines"])
	}
	first, _ := engines[0].(map[string]any)
	if first["id"] != "brave" || first["enabled"] != true || first["priority"] != float64(1) || first["api_key"] != "sk-live-brave-key" {
		t.Fatalf("put first engine = %#v", first)
	}
	second, _ := engines[1].(map[string]any)
	if second["id"] != "bing_cn" || second["enabled"] != true || second["priority"] != float64(2) {
		t.Fatalf("put second engine = %#v", second)
	}
	if key, _ := second["api_key"].(string); key != "" {
		t.Fatalf("an unchanged engine must send an empty key, got %q", key)
	}
	cleared, ok := stub.last.body["clear_api_key_engine_ids"].([]any)
	if !ok || len(cleared) != 1 || cleared[0] != "tavily" {
		t.Fatalf("clear_api_key_engine_ids = %#v", stub.last.body["clear_api_key_engine_ids"])
	}
	if len(view.Engines) != 2 || view.Engines[0].ID != "brave" || !view.Engines[0].HasKey {
		t.Fatalf("saved view = %+v", view)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-live-brave-key") {
		t.Fatalf("the saved view leaked the key: %s", raw)
	}
}

// A Hub failure surfaces as an error, and the key that was just sent does
// not travel back into the message the operator reads.
func TestBotSearchEnginesHubErrorHidesTheKey(t *testing.T) {
	stub := newBotSearchHubStub(t, `{"message":"invalid api key sk-live-brave-key"}`, http.StatusBadRequest)
	app := stub.app(t)

	_, err := app.SetBotSearchEngines(SaveBotSearchEnginesRequest{
		Engines: []BotSearchEngineSave{{ID: "brave", Enabled: true, Priority: 1, APIKey: "sk-live-brave-key"}},
	})
	if err == nil {
		t.Fatal("a Hub failure must surface as an error")
	}
	if strings.Contains(err.Error(), "sk-live-brave-key") {
		t.Fatalf("the error leaked the key: %v", err)
	}
	if !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("error = %v", err)
	}
}

// A Hub that has no such route answers 404; the GUI must learn that
// instead of pretending the setting is empty.
func TestGetBotSearchEnginesReportsAMissingRoute(t *testing.T) {
	stub := newBotSearchHubStub(t, "404 page not found", http.StatusNotFound)
	app := stub.app(t)

	if _, err := app.GetBotSearchEngines(); err == nil {
		t.Fatal("a missing Hub route must surface as an error")
	}
}

// The probe runs on the Hub because the Hub is where the key lives: the
// GUI sends the key to the Hub and only the outcome comes back.
func TestTestBotSearchEngineProbesOnTheHub(t *testing.T) {
	stub := newBotSearchTestHubStub(t, `{"engine_id":"brave","name":"Brave Search API","transport":"api","ok":true,"duration_ms":412,"result_count":3,"message":"Brave Search API test passed with 3 results","preview_title":"Go","preview_url":"https://go.dev/"}`, http.StatusOK)
	app := botSearchApp(t, stub.server.URL)

	result, err := app.TestBotSearchEngine(BotSearchEngineTestRequest{EngineID: "brave", APIKey: "sk-live-brave-key"})
	if err != nil {
		t.Fatalf("TestBotSearchEngine: %v", err)
	}
	if !result.OK || result.ResultCount != 3 {
		t.Fatalf("result = %+v", result)
	}
	if result.PreviewTitle != "Go" || result.PreviewURL != "https://go.dev/" {
		t.Fatalf("preview = %+v", result)
	}
	if stub.last.method != http.MethodPost || stub.last.path != "/api/v1/bots/search-engines/test" {
		t.Fatalf("post = %+v", stub.last)
	}
	if stub.last.auth != "Bearer machine-token" {
		t.Fatalf("authorization = %q", stub.last.auth)
	}
	if stub.last.body["engine_id"] != "brave" {
		t.Fatalf("engine_id = %#v", stub.last.body["engine_id"])
	}
	if key, _ := stub.last.body["api_key"].(string); key != "sk-live-brave-key" {
		t.Fatalf("api_key = %q", key)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-live-brave-key") {
		t.Fatalf("the result leaked the key: %s", raw)
	}
}

// A Hub failure surfaces as an error, and the key that was just sent does
// not travel back into the message the operator reads.
func TestTestBotSearchEngineHubErrorHidesTheKey(t *testing.T) {
	stub := newBotSearchTestHubStub(t, `{"message":"invalid api key sk-live-brave-key"}`, http.StatusBadRequest)
	app := botSearchApp(t, stub.server.URL)

	_, err := app.TestBotSearchEngine(BotSearchEngineTestRequest{EngineID: "brave", APIKey: "sk-live-brave-key"})
	if err == nil {
		t.Fatal("a Hub failure must surface as an error")
	}
	if strings.Contains(err.Error(), "sk-live-brave-key") {
		t.Fatalf("the error leaked the key: %v", err)
	}
}

func TestBotSearchEnginesNeedTheBackend(t *testing.T) {
	var app *App
	if _, err := app.GetBotSearchEngines(); err == nil {
		t.Fatal("a nil app must report the backend as unavailable")
	}
	if _, err := app.SetBotSearchEngines(SaveBotSearchEnginesRequest{}); err == nil {
		t.Fatal("a nil app must report the backend as unavailable")
	}
	if _, err := app.TestBotSearchEngine(BotSearchEngineTestRequest{EngineID: "brave"}); err == nil {
		t.Fatal("a nil app must report the backend as unavailable")
	}
}
