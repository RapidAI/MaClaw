package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

func resetBugReportHubCenterProbeState(t *testing.T) {
	t.Helper()
	remote.ResetFailureMemory()
	remote.InvalidateCenterCache()
	t.Cleanup(func() {
		remote.ResetFailureMemory()
		remote.InvalidateCenterCache()
	})
}

func TestBugReportHubCenterSeedURLsOfficialExpansionAndCustomIsolation(t *testing.T) {
	origDefaults := remote.DefaultRemoteHubCenterURLs
	remote.DefaultRemoteHubCenterURLs = []string{
		"https://hubs.mypapers.top",
		"https://hubs.maclaw.top",
		"https://hubs2.maclaw.top",
	}
	t.Cleanup(func() { remote.DefaultRemoteHubCenterURLs = origDefaults })

	// Official center in config expands to all official HA peers, keeping configured first.
	gotOfficial := bugReportHubCenterSeedURLs(corelib.AppConfig{
		RemoteHubCenterURL: "https://hubs.maclaw.top",
	}, "")
	wantOfficial := []string{
		"https://hubs.maclaw.top",
		"https://hubs.mypapers.top",
		"https://hubs2.maclaw.top",
	}
	if !remote.StringSliceEqual(gotOfficial, wantOfficial) {
		t.Fatalf("official seeds = %v, want %v", gotOfficial, wantOfficial)
	}

	// Empty config falls back to official defaults.
	gotEmpty := bugReportHubCenterSeedURLs(corelib.AppConfig{}, "")
	if !remote.StringSliceEqual(gotEmpty, remote.DefaultRemoteHubCenterURLs) {
		t.Fatalf("empty seeds = %v, want %v", gotEmpty, remote.DefaultRemoteHubCenterURLs)
	}

	// Custom enterprise/private center must NOT inject public official defaults.
	gotCustom := bugReportHubCenterSeedURLs(corelib.AppConfig{
		RemoteHubCenterURL:  "https://hc1.corp.internal",
		RemoteHubCenterURLs: []string{"https://hc2.corp.internal"},
	}, "")
	wantCustom := []string{"https://hc1.corp.internal", "https://hc2.corp.internal"}
	if !remote.StringSliceEqual(gotCustom, wantCustom) {
		t.Fatalf("custom seeds = %v, want %v", gotCustom, wantCustom)
	}

	// Loopback dev/test server must NOT inject public official defaults.
	gotLoopback := bugReportHubCenterSeedURLs(corelib.AppConfig{
		RemoteHubCenterURL: "http://127.0.0.1:18080",
	}, "")
	wantLoopback := []string{"http://127.0.0.1:18080"}
	if !remote.StringSliceEqual(gotLoopback, wantLoopback) {
		t.Fatalf("loopback seeds = %v, want %v", gotLoopback, wantLoopback)
	}

	// Stale official SkillMarketSessionBaseURL must NOT leak private diagnostics
	// to official HubCenters after switching to a custom cluster.
	gotSwitched := bugReportHubCenterSeedURLs(corelib.AppConfig{
		RemoteHubCenterURL:        "https://hc1.corp.internal",
		SkillMarketSessionBaseURL: "https://hubs.maclaw.top",
	}, "")
	wantSwitched := []string{"https://hc1.corp.internal"}
	if !remote.StringSliceEqual(gotSwitched, wantSwitched) {
		t.Fatalf("switched custom seeds = %v, want %v", gotSwitched, wantSwitched)
	}
}

func TestBugReportSessionAndCandidatesFailsFastWithoutProbingWhenSignedOut(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	var probeHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probeHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	origDefaults := remote.DefaultRemoteHubCenterURLs
	remote.DefaultRemoteHubCenterURLs = []string{srv.URL, "http://127.0.0.1:1"}
	t.Cleanup(func() { remote.DefaultRemoteHubCenterURLs = origDefaults })

	app := NewApp()
	app.testHomeDir = t.TempDir()
	if err := app.SaveConfig(corelib.AppConfig{RemoteHubCenterURL: srv.URL}); err != nil {
		t.Fatal(err)
	}

	_, _, _, err := app.bugReportSessionAndCandidates(t.Context())
	if err != errHubCenterSignInRequired {
		t.Fatalf("err = %v, want errHubCenterSignInRequired", err)
	}
	if probeHits.Load() != 0 {
		t.Fatalf("expected 0 probe hits when signed out, got %d", probeHits.Load())
	}
}

func TestUploadBugReportAutoDiscoversHealthyOfficialPeerWhenPreferredIsDown(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	// Start and immediately close a server to simulate an unreachable official node.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	var qualityHits, uploadHits atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			qualityHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":95,"routable":true,"service_status":"ok","features":{"can_resolve":true}}`))
		case "/api/client/hubcenters":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"urls": []string{deadURL},
			})
		case "/api/v1/problem-reports":
			uploadHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"BR-official-failover"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer healthy.Close()

	origDefaults := remote.DefaultRemoteHubCenterURLs
	remote.DefaultRemoteHubCenterURLs = []string{deadURL, healthy.URL}
	t.Cleanup(func() { remote.DefaultRemoteHubCenterURLs = origDefaults })

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	archive := filepath.Join(app.GetTempDir(), "maclaw-diagnostics-test.zip")
	if err := os.WriteFile(archive, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Config only lists the dead official node (matching real-world config).
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:        deadURL,
		SkillMarketSessionToken:   "test-token",
		SkillMarketSessionBaseURL: deadURL,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := app.uploadBugReportArchive(archive, 1, "Windows 11", "tls timeout failover", nil, "")
	if err != nil {
		t.Fatalf("upload should have failed over to healthy peer: %v", err)
	}
	if res["id"] != "BR-official-failover" {
		t.Fatalf("result id = %v, want BR-official-failover", res["id"])
	}
	if qualityHits.Load() == 0 {
		t.Fatalf("expected quality probe against healthy official peer")
	}
	if uploadHits.Load() != 1 {
		t.Fatalf("upload hits on healthy peer = %d, want 1", uploadHits.Load())
	}
}

func TestUploadBugReportFailsOverWhenFirstCenterReturns5xx(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":99,"routable":true,"service_status":"ok"}`))
		case "/api/v1/problem-reports":
			firstHits.Add(1)
			http.Error(w, "upstream overloaded", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer first.Close()

	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":80,"routable":true,"service_status":"ok"}`))
		case "/api/v1/problem-reports":
			secondHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"BR-second-ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer second.Close()

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	archive := filepath.Join(app.GetTempDir(), "maclaw-diagnostics-test.zip")
	if err := os.WriteFile(archive, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      first.URL,
		RemoteHubCenterURLs:     []string{second.URL},
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}

	res, err := app.uploadBugReportArchive(archive, 1, "Windows 11", "502 failover", nil, "")
	if err != nil {
		t.Fatalf("upload should have failed over after 502: %v", err)
	}
	if res["id"] != "BR-second-ok" {
		t.Fatalf("result id = %v, want BR-second-ok", res["id"])
	}
	if firstHits.Load() != 1 || secondHits.Load() != 1 {
		t.Fatalf("hits first=%d second=%d, want 1 and 1", firstHits.Load(), secondHits.Load())
	}
}

func TestUploadBugReportFailoverRemintsOnHealthyPeerAfter401(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	var loginHits, reportHits atomic.Int32
	var acceptedAuth string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":90,"routable":true,"service_status":"ok"}`))
		case "/api/v1/auth/machine-login":
			loginHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"session_token":"minted-on-peer","user_id":"u_current"}`))
		case "/api/v1/problem-reports":
			if reportHits.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"HubCenter sign-in required"}`))
				return
			}
			acceptedAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"BR-peer-remint"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	archive := filepath.Join(app.GetTempDir(), "maclaw-diagnostics-test.zip")
	if err := os.WriteFile(archive, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := testSkillMarketSignedToken("u_current", "phone:13301168516", time.Now().Add(time.Hour))
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.RemoteHubCenterURL = deadURL
		cfg.RemoteHubCenterURLs = []string{peer.URL}
		cfg.RemoteHubID = "hub-test"
		cfg.RemoteUserID = "u_current"
		cfg.RemoteMobile = "13301168516"
		cfg.RemoteMachineID = "m_test"
		cfg.RemoteViewerToken = "viewer-token"
		cfg.SkillMarketSessionToken = token
		cfg.SkillMarketSessionBaseURL = deadURL
	}); err != nil {
		t.Fatal(err)
	}

	res, err := app.uploadBugReportArchive(archive, 1, "Windows 11", "peer remint", nil, "")
	if err != nil {
		t.Fatalf("upload with peer remint failed: %v", err)
	}
	if res["id"] != "BR-peer-remint" {
		t.Fatalf("result id = %v, want BR-peer-remint", res["id"])
	}
	if loginHits.Load() != 1 || reportHits.Load() != 2 {
		t.Fatalf("loginHits=%d reportHits=%d, want 1 and 2", loginHits.Load(), reportHits.Load())
	}
	if acceptedAuth != "Bearer minted-on-peer" {
		t.Fatalf("accepted auth = %q, want Bearer minted-on-peer", acceptedAuth)
	}
}

func TestUploadBugReportDoesNotFailOverOnClient400Rejection(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":99,"routable":true,"service_status":"ok"}`))
		case "/api/v1/problem-reports":
			firstHits.Add(1)
			http.Error(w, "invalid description", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer first.Close()

	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":80,"routable":true,"service_status":"ok"}`))
		case "/api/v1/problem-reports":
			secondHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"BR-should-not-run"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer second.Close()

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	archive := filepath.Join(app.GetTempDir(), "maclaw-diagnostics-test.zip")
	if err := os.WriteFile(archive, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      first.URL,
		RemoteHubCenterURLs:     []string{second.URL},
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}

	_, err := app.uploadBugReportArchive(archive, 1, "Windows 11", "bad request", nil, "")
	if err == nil || !strings.Contains(err.Error(), "invalid description") {
		t.Fatalf("err = %v, want 400 rejection", err)
	}
	if firstHits.Load() != 1 || secondHits.Load() != 0 {
		t.Fatalf("hits first=%d second=%d, want 1 and 0", firstHits.Load(), secondHits.Load())
	}
}

func TestListMyBugReportsFailsOverToHealthyPeer(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/quality":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"quality_score":95,"routable":true,"service_status":"ok"}`))
		case "/api/v1/problem-reports/mine":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"reports":[{"id":"BR-mine-1"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer healthy.Close()

	origDefaults := remote.DefaultRemoteHubCenterURLs
	remote.DefaultRemoteHubCenterURLs = []string{deadURL, healthy.URL}
	t.Cleanup(func() { remote.DefaultRemoteHubCenterURLs = origDefaults })

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      deadURL,
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}

	res, err := app.ListMyBugReports()
	if err != nil {
		t.Fatalf("ListMyBugReports failed: %v", err)
	}
	reports, ok := res["reports"].([]interface{})
	if !ok || len(reports) != 1 {
		t.Fatalf("reports = %#v, want 1 item", res["reports"])
	}
}

func TestListMyBugReportsExcludesArchived(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/problem-reports/mine":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"BR-1","status":"pending"},{"id":"BR-2","status":"fixed"},{"id":"BR-3","status":"archived"}],"total":3}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      srv.URL,
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}

	res, err := app.ListMyBugReports()
	if err != nil {
		t.Fatalf("ListMyBugReports failed: %v", err)
	}
	items, ok := res["items"].([]interface{})
	if !ok || len(items) != 2 {
		t.Fatalf("items = %#v, want 2 non-archived items", res["items"])
	}
	if total, _ := res["total"].(float64); total != 2 {
		t.Fatalf("total = %v, want 2", res["total"])
	}
}

func TestUploadBugReportReportsAllTriedCandidatesWhenEveryCenterFails(t *testing.T) {
	resetBugReportHubCenterProbeState(t)

	dead1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	dead1URL := dead1.URL
	dead1.Close()

	dead2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	dead2URL := dead2.URL
	dead2.Close()

	app := NewApp()
	app.testHomeDir = t.TempDir()
	t.Cleanup(closeLogSinks)
	archive := filepath.Join(app.GetTempDir(), "maclaw-diagnostics-test.zip")
	if err := os.WriteFile(archive, []byte("diagnostics"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveConfig(corelib.AppConfig{
		RemoteHubCenterURL:      dead1URL,
		RemoteHubCenterURLs:     []string{dead2URL},
		SkillMarketSessionToken: "test-token",
	}); err != nil {
		t.Fatal(err)
	}

	_, err := app.uploadBugReportArchive(archive, 1, "Windows 11", "all down", nil, "")
	if err == nil {
		t.Fatal("expected error when all candidates fail")
	}
	msg := err.Error()
	if !strings.Contains(msg, "all 2 HubCenter endpoints failed") || !strings.Contains(msg, dead1URL) || !strings.Contains(msg, dead2URL) {
		t.Fatalf("err = %q, want summary listing both tried endpoints", msg)
	}
}
