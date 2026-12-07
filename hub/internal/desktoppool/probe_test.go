package desktoppool

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPictureDiagnosisTellsTheAdminWhatBreaks(t *testing.T) {
	kind, ready, reason := pictureDiagnosis("dn_lab", NodeBaseURL("dn_lab"), true)
	if kind != PictureOriginNode || !ready || reason != PictureReasonOK {
		t.Fatalf("node online = %q %v %q", kind, ready, reason)
	}
	kind, ready, reason = pictureDiagnosis("dn_lab", NodeBaseURL("dn_lab"), false)
	if kind != PictureOriginNode || ready || reason != PictureReasonNodeOffline {
		t.Fatalf("node offline = %q %v %q", kind, ready, reason)
	}
	kind, ready, reason = pictureDiagnosis("", "https://desktopd.example", true)
	if kind != PictureOriginDirect || ready || reason != PictureReasonNoNode {
		t.Fatalf("direct = %q %v %q", kind, ready, reason)
	}
	kind, ready, reason = pictureDiagnosis("", "http://127.0.0.1:18081", true)
	if kind != PictureOriginDirect || ready || reason != PictureReasonBaseUndiallable {
		t.Fatalf("loopback base = %q %v %q", kind, ready, reason)
	}
}

func TestBindServerNodeMovesTheServiceOntoTheTunnel(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "desk", BaseURL: "https://desktopd.example", AccessToken: "tok",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := pool.BindServerNode(ctx, "tenant-a", view.ID, "dn_lab")
	if err != nil {
		t.Fatal(err)
	}
	if bound.NodeID != "dn_lab" || bound.BaseURL != NodeBaseURL("dn_lab") {
		t.Fatalf("bound = %+v", bound)
	}
	if bound.OriginKind != PictureOriginNode || bound.PictureReady || bound.PictureReason != PictureReasonNodeOffline {
		t.Fatalf("bound diagnosis = %+v", bound)
	}
	// The virtual host belongs to the node: a service that keeps it would
	// point at a name that never resolves.
	if _, err := pool.BindServerNode(ctx, "tenant-a", view.ID, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unbind without a real address = %v", err)
	}
	// A loopback address is the Hub itself, not the desktop, so the picture
	// cannot arrive through it either.
	if _, err := pool.UpdateServer(ctx, "tenant-a", view.ID, Server{
		Name: "desk", BaseURL: "http://127.0.0.1:18081", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.BindServerNode(ctx, "tenant-a", view.ID, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unbind onto a loopback address = %v", err)
	}
	if _, err := pool.UpdateServer(ctx, "tenant-a", view.ID, Server{
		Name: "desk", BaseURL: "https://desktopd.example", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	}, false); err != nil {
		t.Fatal(err)
	}
	freed, err := pool.BindServerNode(ctx, "tenant-a", view.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if freed.NodeID != "" || freed.BaseURL != "https://desktopd.example" {
		t.Fatalf("unbound = %+v", freed)
	}
	if freed.OriginKind != PictureOriginDirect || freed.PictureReason != PictureReasonNoNode {
		t.Fatalf("unbound diagnosis = %+v", freed)
	}
}

func TestProbeServerReadsThePublishedAddress(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" {
			t.Errorf("probe called %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("probe token = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"ok":true,"version":"9.9.9","commit":"abc123","built_at":"2026-12-07T00:00:00Z","publish":{"public_base":"http://127.0.0.1:18081","intranet":true,"publishable":true}}`))
	}))
	defer upstream.Close()
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "desk", BaseURL: upstream.URL, AccessToken: "tok",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	health, err := pool.ProbeServer(ctx, "tenant-a", view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !health.Reachable || health.Version != "9.9.9" {
		t.Fatalf("health = %+v", health)
	}
	if health.PublishedBase != "http://127.0.0.1:18081" || !health.PublishIntranet {
		t.Fatalf("publish = %+v", health)
	}
	// The desktopd hands out a loopback address and nothing rewrites it
	// onto a node tunnel: the picture cannot arrive.
	if health.PictureReady || health.Reason != PictureReasonPublishedUndiallable || health.OriginDialable {
		t.Fatalf("loopback publish = %+v", health)
	}
	if health.EffectiveOrigin != "http://127.0.0.1:18081" {
		t.Fatalf("effective origin = %q", health.EffectiveOrigin)
	}
}

// The tunnel is opened with the tenant the service belongs to. A probe
// that lost the tenant reads the node of every other tenant as offline.
func TestProbeServerReachesANodeServiceInItsOwnTenant(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	var seen []string
	pool.Nodes = func(_ context.Context, tenantID, nodeID, target string) *http.Client {
		seen = append(seen, "nodes:"+tenantID+":"+nodeID)
		return &http.Client{Transport: guiNodeRT(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"version":"9.9.9"}`)),
				Request:    r,
			}, nil
		})}
	}
	pool.NodeOnline = func(_ context.Context, tenantID, nodeID string) bool {
		seen = append(seen, "online:"+tenantID+":"+nodeID)
		return true
	}
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "lab", BaseURL: NodeBaseURL("dn_lab"), AccessToken: "tok", NodeID: "dn_lab",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	health, err := pool.ProbeServer(ctx, "tenant-a", view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !health.Reachable || health.Version != "9.9.9" {
		t.Fatalf("health = %+v", health)
	}
	if !health.PictureReady || health.Reason != PictureReasonOK {
		t.Fatalf("a node that answers is ready = %+v", health)
	}
	if health.EffectiveOrigin != NodeBaseURL("dn_lab") {
		t.Fatalf("effective origin = %q", health.EffectiveOrigin)
	}
	for _, call := range seen {
		if !strings.Contains(call, ":tenant-a:") {
			t.Fatalf("the probe lost the tenant: %v", seen)
		}
	}
}

func TestProbeServerReportsADesktopThatDoesNotAnswer(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer upstream.Close()
	view, err := pool.CreateServer(ctx, "tenant-a", Server{
		Name: "desk", BaseURL: upstream.URL, AccessToken: "tok",
		Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	health, err := pool.ProbeServer(ctx, "tenant-a", view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if health.Reachable || health.Reason != PictureReasonUnreachable || health.Detail == "" {
		t.Fatalf("health = %+v", health)
	}
}
