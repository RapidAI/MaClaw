package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// A desktop service tells the Hub what this machine can do. The report is
// kept for the services that run on that node, so an operator sees it even
// while the service is unreachable.
func TestNodeCapabilityReportIsStoredForItsDesktopService(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	ctx := context.Background()

	code, err := reg.IssueCode(ctx, "tenant-a", "lab")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	server, err := pool.CreateServer(ctx, enrolled.TenantID, desktoppool.Server{
		Name:        "lab",
		BaseURL:     desktoppool.NodeBaseURL(enrolled.NodeID),
		AccessToken: "desk-key",
		NodeID:      enrolled.NodeID,
		Image:       "maclaw-gui:2",
	})
	if err != nil {
		t.Fatal(err)
	}

	post := func(body, secret string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/capabilities", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-Node-Id", enrolled.NodeID)
		rec := httptest.NewRecorder()
		PostEdgeCapabilitiesHandler(reg, pool).ServeHTTP(rec, req)
		return rec
	}

	report := `{"capabilities":{"desktop_types":[{"type":"android_phone","supported":false,"reason":"no binderfs"}],"adb":{"available":false},"at":"2026-12-07T08:00:00Z"}}`
	if rec := post(report, enrolled.NodeSecret); rec.Code != http.StatusOK {
		t.Fatalf("the report got %d %s", rec.Code, rec.Body.String())
	}
	stored, ok := pool.StoredCapabilities(ctx, enrolled.TenantID, server.ID)
	if !ok {
		t.Fatal("the report was not stored")
	}
	if len(stored.DesktopTypes) != 1 || stored.DesktopTypes[0].Supported {
		t.Fatalf("the stored report = %+v", stored)
	}
	if stored.ADB.Available {
		t.Fatalf("the stored report says adb is there: %+v", stored)
	}
	if rec := post(report, "not-the-secret"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong secret got %d", rec.Code)
	}
	if rec := post(`{"capabilities":`+`{"at":"x"}}`, enrolled.NodeSecret); rec.Code != http.StatusOK {
		t.Fatalf("a partial report got %d", rec.Code)
	}
	var answered map[string]any
	if err := json.Unmarshal([]byte(`{"ok":true}`), &answered); err != nil {
		t.Fatal(err)
	}
}
