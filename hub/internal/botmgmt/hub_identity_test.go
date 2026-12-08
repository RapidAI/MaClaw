package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// hubIdentityTransport sends every call to one test server, whatever host
// the request names. A node srv is reached at srv.&lt;id&gt;.node.invalid,
// which does not resolve here.
type hubIdentityTransport struct {
	addr string
}

func (t hubIdentityTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = t.addr
	return http.DefaultTransport.RoundTrip(clone)
}

// hubIdentitySrv is a MaClawSrv that takes a Hub identity.
type hubIdentitySrv struct {
	mu       sync.Mutex
	requests []hubIdentityRequest
	secret   string
	status   int
}

type hubIdentityRequest struct {
	Method string
	Secret string
	Body   map[string]any
}

func (s *hubIdentitySrv) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.requests = append(s.requests, hubIdentityRequest{Method: r.Method, Secret: r.Header.Get("X-MaClaw-Admin-Secret"), Body: body})
	status := s.status
	s.mu.Unlock()
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"env file is not set"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hub_url":               body["hub_url"],
		"desktop_api_token_set": body["desktop_api_token"] != nil,
		"env_file":              "/etc/maclaw/maclawsrv.env",
		"applied":               true,
	})
}

func (s *hubIdentitySrv) last() (hubIdentityRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return hubIdentityRequest{}, false
	}
	return s.requests[len(s.requests)-1], true
}

func TestHubIdentityEnrollmentKeepsTheAddressAndHidesTheToken(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	views, err := svc.HubIdentityViews(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("HubIdentityViews: %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("views = %#v", views)
	}
	view := views[0]
	if view.Kind != "node" || view.Key != "node-node-1" {
		t.Fatalf("view = %#v", view)
	}
	if view.HubURL != "https://hub3.maclaw.top" || !view.DesktopTokenSet {
		t.Fatalf("view = %#v", view)
	}
	if view.State != hubIdentityPending {
		t.Fatalf("state = %q", view.State)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if strings.Contains(string(raw), "token-abc") {
		t.Fatalf("the token leaked into the view: %s", string(raw))
	}
}

func TestHubIdentityPushHandsTheIdentityToTheNodeSrv(t *testing.T) {
	srv := &hubIdentitySrv{}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: server.Listener.Addr().String()}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	view, err := svc.PushHubIdentity(ctx, "tenant-a", "node-node-1")
	if err != nil {
		t.Fatalf("PushHubIdentity: %v", err)
	}
	if view.State != hubIdentityDelivered {
		t.Fatalf("state = %q last error = %q", view.State, view.LastError)
	}
	got, ok := srv.last()
	if !ok {
		t.Fatal("the srv was not called")
	}
	if got.Method != http.MethodPut || got.Secret != "srv-admin" {
		t.Fatalf("request = %#v", got)
	}
	if got.Body["hub_url"] != "https://hub3.maclaw.top" {
		t.Fatalf("hub url = %v", got.Body["hub_url"])
	}
	if got.Body["desktop_api_token"] != "token-abc" {
		t.Fatalf("token = %v", got.Body["desktop_api_token"])
	}
	if view.Reported == nil || view.Reported.HubURL != "https://hub3.maclaw.top" {
		t.Fatalf("reported = %#v", view.Reported)
	}
	if view.ReportedHubURL != "https://hub3.maclaw.top" {
		t.Fatalf("reported hub url = %q", view.ReportedHubURL)
	}
	// The record keeps what the srv reported, so the admin page can show
	// the pairing the srv really has.
	stored, err := svc.HubIdentityViews(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("HubIdentityViews: %v", err)
	}
	if len(stored) != 1 || stored[0].ReportedHubURL != "https://hub3.maclaw.top" {
		t.Fatalf("stored = %#v", stored)
	}
}

func TestHubIdentityPushKeepsPendingWhileTheSrvIsUnreachable(t *testing.T) {
	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: "127.0.0.1:1"}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	view, err := svc.PushHubIdentity(ctx, "tenant-a", "node-node-1")
	if err == nil {
		t.Fatal("expected the push to fail")
	}
	if view.State != hubIdentityPending {
		t.Fatalf("state = %q", view.State)
	}
	if view.LastError == "" {
		t.Fatal("the reason is missing")
	}
}

func TestHubIdentityRefusedByTheSrvIsAFailure(t *testing.T) {
	srv := &hubIdentitySrv{status: http.StatusConflict}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: server.Listener.Addr().String()}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	view, err := svc.PushHubIdentity(ctx, "tenant-a", "node-node-1")
	if err == nil {
		t.Fatal("expected the push to fail")
	}
	if view.State != hubIdentityFailed {
		t.Fatalf("state = %q", view.State)
	}
	if !strings.Contains(view.LastError, "409") {
		t.Fatalf("last error = %q", view.LastError)
	}
}

func TestHubIdentityCopiesANodeTokenOnTheHub(t *testing.T) {
	srv := &hubIdentitySrv{}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.HTTP = server.Client()
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	link, err := svc.SaveSrvLink(ctx, "tenant-a", SrvLinkInput{Name: "public", BaseURL: server.URL, AdminSecret: hubIdentityStrPtr("public-secret")})
	if err != nil {
		t.Fatalf("SaveSrvLink: %v", err)
	}
	view, err := svc.SaveHubIdentity(ctx, "tenant-a", "link-"+link.ID, HubIdentityInput{
		HubURL:            "https://hub3.maclaw.top",
		CopyTokenFromNode: "node-1",
	})
	if err != nil {
		t.Fatalf("SaveHubIdentity: %v", err)
	}
	if view.State != hubIdentityDelivered {
		t.Fatalf("state = %q last error = %q", view.State, view.LastError)
	}
	got, ok := srv.last()
	if !ok {
		t.Fatal("the srv was not called")
	}
	if got.Body["desktop_api_token"] != "token-abc" {
		t.Fatalf("token = %v", got.Body["desktop_api_token"])
	}
	if got.Secret != "public-secret" {
		t.Fatalf("secret = %q", got.Secret)
	}
}

// TestHubIdentitySaveKeepsTheChangeWhenTheSrvIsUnreachable pins that a
// delivery that did not happen is not a failed save: the change is stored
// and the view says the srv has not taken it yet.
func TestHubIdentitySaveKeepsTheChangeWhenTheSrvIsUnreachable(t *testing.T) {
	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: "127.0.0.1:1"}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	view, err := svc.SaveHubIdentity(ctx, "tenant-a", "node-node-1", HubIdentityInput{HubURL: "https://hub4.maclaw.top"})
	if err != nil {
		t.Fatalf("a srv that is offline is not a failed save: %v", err)
	}
	if view.State != hubIdentityPending {
		t.Fatalf("state = %q", view.State)
	}
	if view.LastError == "" {
		t.Fatal("the reason is missing")
	}
	stored, err := svc.HubIdentityViews(ctx, "tenant-a")
	if err != nil {
		t.Fatalf("HubIdentityViews: %v", err)
	}
	if len(stored) != 1 || stored[0].HubURL != "https://hub4.maclaw.top" {
		t.Fatalf("the change was not kept: %#v", stored)
	}
}

// TestHubIdentityPendingPushSkipsANodeWithoutAnIdentity pins that a node
// which enrolled before this Hub could hand out identities is not called
// over and over: it has no pairing to wait for.
func TestHubIdentityPendingPushSkipsANodeWithoutAnIdentity(t *testing.T) {
	srv := &hubIdentitySrv{}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: server.Listener.Addr().String()}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	svc.PushPendingHubIdentity(ctx, "tenant-a", "node-1")
	srv.mu.Lock()
	calls := len(srv.requests)
	srv.mu.Unlock()
	if calls != 0 {
		t.Fatalf("a node without an identity was called %d times", calls)
	}
}

func TestHubIdentitySaveRefusesAnUnknownSrv(t *testing.T) {
	svc := NewService(&memSettings{})
	if _, err := svc.SaveHubIdentity(context.Background(), "tenant-a", "node-missing", HubIdentityInput{HubURL: "https://hub3.maclaw.top"}); err == nil {
		t.Fatal("expected the save to be refused")
	}
}

func hubIdentityStrPtr(v string) *string {
	return &v
}
func TestHubIdentitySaveAsksTheSrvToRestart(t *testing.T) {
	srv := &hubIdentitySrv{}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: server.Listener.Addr().String()}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	if _, err := svc.SaveHubIdentity(ctx, "tenant-a", "node-node-1", HubIdentityInput{Restart: true}); err != nil {
		t.Fatalf("SaveHubIdentity: %v", err)
	}
	got, ok := srv.last()
	if !ok {
		t.Fatal("the srv was not called")
	}
	if got.Body["restart"] != true {
		t.Fatalf("restart = %v", got.Body["restart"])
	}
}

func TestHubIdentityPendingPushSkipsASrvThatAlreadyTookIt(t *testing.T) {
	srv := &hubIdentitySrv{}
	server := httptest.NewServer(srv)
	defer server.Close()

	svc := NewService(&memSettings{})
	svc.NodeHTTP = func(nodeID string) *http.Client {
		return &http.Client{Transport: hubIdentityTransport{addr: server.Listener.Addr().String()}}
	}
	ctx := context.Background()
	if err := svc.AttachNodeSrv(ctx, "tenant-a", "node-1", "http://srv.node-1.node.invalid", "srv-admin"); err != nil {
		t.Fatalf("AttachNodeSrv: %v", err)
	}
	if err := svc.SetNodeHubIdentity(ctx, "tenant-a", "node-1", "https://hub3.maclaw.top", "token-abc"); err != nil {
		t.Fatalf("SetNodeHubIdentity: %v", err)
	}
	if _, err := svc.PushHubIdentity(ctx, "tenant-a", "node-node-1"); err != nil {
		t.Fatalf("PushHubIdentity: %v", err)
	}
	srv.mu.Lock()
	afterFirst := len(srv.requests)
	srv.mu.Unlock()
	svc.PushPendingHubIdentity(ctx, "tenant-a", "node-1")
	srv.mu.Lock()
	afterSecond := len(srv.requests)
	srv.mu.Unlock()
	if afterSecond != afterFirst {
		t.Fatalf("a delivered srv was called again: %d then %d", afterFirst, afterSecond)
	}
}
