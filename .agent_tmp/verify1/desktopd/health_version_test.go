package desktopd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
)

func TestHealthReportsBuildVersion(t *testing.T) {
	SetBuildInfo("12758", "abc123", "2026-01-02T03:04:05Z")
	t.Cleanup(func() { SetBuildInfo("", "", "") })

	h := Handler(nil, "primary-token", "", nil, nil)
	srv := httptest.NewServer(h)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/health", nil)
	req.Header.Set("Authorization", "Bearer primary-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		OK              bool   `json:"ok"`
		Component       string `json:"component"`
		Version         string `json:"version"`
		ProtocolVersion int    `json:"protocol_version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !body.OK || body.Component != versioncheck.ComponentDesktopd || body.Version != "12758" {
		t.Fatalf("unexpected body: %+v", body)
	}
	if body.ProtocolVersion != versioncheck.ProtocolVersion {
		t.Fatalf("protocol = %d, want %d", body.ProtocolVersion, versioncheck.ProtocolVersion)
	}
}
