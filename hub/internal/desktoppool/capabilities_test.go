package desktoppool

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCapabilitiesReadTheServiceReport(t *testing.T) {
	dockerd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer svc-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/capabilities" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(ServiceCapabilities{
			Docker: ServiceDockerCapability{OK: true, Version: "29.1.3", Arch: "amd64"},
			DesktopTypes: []ServiceDesktopType{
				{Type: "linux", Supported: true},
				{Type: "android_phone", Supported: false, Reason: "主机没有 adb"},
			},
			ADB: ServiceADBCapability{Available: false, Detail: "主机上没有 adb"},
			At:  "2026-12-07T07:32:38Z",
		})
	}))
	defer dockerd.Close()

	pool := New(&memSettings{}, memDir{})
	view, err := pool.CreateServer(context.Background(), "tenant-a", Server{
		Name: "d1", BaseURL: dockerd.URL, AccessToken: "svc-token", Image: "maclaw-gui:2",
	})
	if err != nil {
		t.Fatal(err)
	}
	caps, err := pool.Capabilities(context.Background(), "tenant-a", view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Docker.OK || len(caps.DesktopTypes) != 2 {
		t.Fatalf("capabilities = %+v", caps)
	}
	if caps.DesktopTypes[1].Supported || caps.DesktopTypes[1].Reason == "" {
		t.Fatalf("the kind that cannot run was not explained: %+v", caps.DesktopTypes[1])
	}
	if summary := CapabilitySummary(caps); summary == "" {
		t.Fatal("the summary is empty")
	}
	if !pool.ServiceTokenMatches(context.Background(), "tenant-a", view.ID, "svc-token") {
		t.Fatal("the service token did not match")
	}
	if pool.ServiceTokenMatches(context.Background(), "tenant-a", view.ID, "other-token") {
		t.Fatal("a wrong token matched the service")
	}

	report := ServiceCapabilities{At: "2026-12-07T08:00:00Z", ADB: ServiceADBCapability{Available: true, Version: "1.0.41"}}
	if err := pool.ReportCapabilities(context.Background(), "tenant-a", view.ID, report); err != nil {
		t.Fatal(err)
	}
	stored, ok := pool.StoredCapabilities(context.Background(), "tenant-a", view.ID)
	if !ok || !stored.ADB.Available || stored.At != report.At {
		t.Fatalf("stored = %+v ok = %v", stored, ok)
	}
	if _, ok := pool.StoredCapabilities(context.Background(), "tenant-a", "other-server"); ok {
		t.Fatal("a report was found for a service that never pushed one")
	}
}

// The capabilities of a node are kept for every desktop service that runs
// on it: the Hub does not have to know which service belongs to which node.
func TestCapabilitiesOfANodeAreStoredForItsServices(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "lab", BaseURL: NodeBaseURL("n1"), AccessToken: "desk-key", NodeID: "n1", Image: "maclaw-gui:2",
	})
	if err != nil {
		t.Fatal(err)
	}
	report := ServiceCapabilities{At: "2026-12-07T08:00:00Z", ADB: ServiceADBCapability{Available: true, Version: "1.0.41"}}
	stored, err := pool.ReportCapabilitiesForNode(ctx, "tenant-a", "n1", report)
	if err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("the report reached %d services", stored)
	}
	got, ok := pool.StoredCapabilities(ctx, "tenant-a", server.ID)
	if !ok || !got.ADB.Available || got.At != report.At {
		t.Fatalf("stored = %+v ok = %v", got, ok)
	}
	if stored, err := pool.ReportCapabilitiesForNode(ctx, "tenant-a", "other-node", report); err != nil || stored != 0 {
		t.Fatalf("a node without a service stored %d reports err=%v", stored, err)
	}
}

// The repair runs on the service itself, through the way the picture
// travels.
func TestRepairAsksTheServiceToFixIt(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	dockerd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "target": "binder", "path": "/dev/binderfs"})
	}))
	defer dockerd.Close()

	pool := New(&memSettings{}, memDir{})
	view, err := pool.CreateServer(context.Background(), "tenant-a", Server{
		Name: "d1", BaseURL: dockerd.URL, AccessToken: "svc-token", Image: "maclaw-gui:2",
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := pool.Repair(context.Background(), "tenant-a", view.ID, "binder", "")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/repair" {
		t.Fatalf("the repair went to %q", gotPath)
	}
	if gotAuth != "Bearer svc-token" {
		t.Fatalf("the repair carried %q", gotAuth)
	}
	if !strings.Contains(gotBody, "binder") {
		t.Fatalf("the repair body = %q", gotBody)
	}
	if out["target"] != "binder" {
		t.Fatalf("the answer = %+v", out)
	}
	if _, err := pool.Repair(context.Background(), "tenant-a", view.ID, "nuke", ""); err == nil {
		t.Fatal("an unknown repair target was accepted")
	}
}
