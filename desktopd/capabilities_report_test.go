package desktopd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// The service tells the Hub what this machine can do, with the node
// secret it already has. The Hub keeps the report, so an operator sees it
// while the service is unreachable.
func TestCapabilitiesAreReportedToTheHub(t *testing.T) {
	var gotPath, gotNode, gotAuth string
	var gotBody map[string]any
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotNode = r.Header.Get("X-Node-Id")
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer hub.Close()

	link := &HubLink{Key: "desk-key"}
	link.creds = edgelink.Credentials{NodeID: "node-1", NodeSecret: "node-secret", HubURL: hub.URL}
	err := link.ReportCapabilities(context.Background(), Capabilities{Capabilities: desktop.Capabilities{
		DesktopTypes: []desktop.DesktopTypeCapability{{Type: "android_phone", Supported: false, Reason: "\u4e3b\u673a\u6ca1\u6709 binderfs"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/edge/capabilities" {
		t.Fatalf("the report went to %q", gotPath)
	}
	if gotNode != "node-1" {
		t.Fatalf("the report named the node %q", gotNode)
	}
	if gotAuth != "Bearer node-secret" {
		t.Fatalf("the report carried %q", gotAuth)
	}
	caps, _ := gotBody["capabilities"].(map[string]any)
	if caps == nil {
		t.Fatalf("the report carried no document: %+v", gotBody)
	}
	types, _ := caps["desktop_types"].([]any)
	if len(types) != 1 {
		t.Fatalf("the document did not arrive: %+v", caps)
	}
}

// A desktop without a hub link has nobody to report to, and says nothing.
func TestCapabilitiesAreNotReportedWithoutALink(t *testing.T) {
	link := &HubLink{}
	if err := link.ReportCapabilities(context.Background(), Capabilities{}); err != nil {
		t.Fatalf("a desktop without a hub link reported an error: %v", err)
	}
}
