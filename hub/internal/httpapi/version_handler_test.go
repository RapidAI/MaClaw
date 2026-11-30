package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
	"github.com/RapidAI/CodeClaw/hub/internal/buildinfo"
)

func TestVersionHandlerReportsBuildInfo(t *testing.T) {
	buildinfo.Set("12758", "abc123", "2026-01-02T03:04:05Z")
	t.Cleanup(func() { buildinfo.Set("", "", "") })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	VersionHandler()(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		OK              bool   `json:"ok"`
		Component       string `json:"component"`
		Version         string `json:"version"`
		ProtocolVersion int    `json:"protocol_version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !body.OK || body.Component != versioncheck.ComponentHub || body.Version != "12758" {
		t.Fatalf("unexpected body: %+v", body)
	}
	if body.ProtocolVersion != versioncheck.ProtocolVersion {
		t.Fatalf("protocol = %d, want %d", body.ProtocolVersion, versioncheck.ProtocolVersion)
	}
}
