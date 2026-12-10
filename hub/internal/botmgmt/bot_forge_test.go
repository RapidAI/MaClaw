package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
)

// forgeSrvCall is one admin request the Hub made to MaClawSrv. Only the
// method and the path are kept: a token must never reach a test log.
type forgeSrvCall struct {
	Method string
	Path   string
}

// forgeSrvRecorder stands in for MaClawSrv. It answers the owner token
// exchange and records the forge-secret writes, so a test can see that the
// relay happened and that a failure kept the Hub row.
type forgeSrvRecorder struct {
	mu        sync.Mutex
	calls     []forgeSrvCall
	putStatus int
	delStatus int
	// tokenSeen says whether a relayed body carried a credential. The
	// value itself is dropped: a token must never reach a test log.
	tokenSeen bool
	// hostSeen is the host of the last relayed body. The host is not a
	// secret, so it can be compared in a failure message.
	hostSeen string
	// reposSeen is the approved repository scope of the last relayed body.
	// The scope is not a secret either: it is the person's own decision.
	reposSeen []string
}

func (r *forgeSrvRecorder) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/api/v1/auth/token":
			_, _ = io.WriteString(w, `{"access_token":"owner-bearer","expires_at":"2026-12-10T06:00:00Z","principal":{"user_id":"user_alice"}}`)
		case req.Method == http.MethodPut && strings.Contains(req.URL.Path, "/forge-secrets/"):
			var body struct {
				Host  string   `json:"host"`
				Token string   `json:"token"`
				Repos []string `json:"repos"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			r.record(http.MethodPut, req.URL.Path, strings.TrimSpace(body.Token) != "")
			r.recordHost(strings.TrimSpace(body.Host))
			r.recordRepos(body.Repos)
			if r.putStatus != http.StatusOK {
				w.WriteHeader(r.putStatus)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		case req.Method == http.MethodDelete && strings.Contains(req.URL.Path, "/forge-secrets/"):
			r.record(http.MethodDelete, req.URL.Path, false)
			if r.delStatus != http.StatusOK {
				w.WriteHeader(r.delStatus)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.NotFound(w, req)
		}
	}
}

func (r *forgeSrvRecorder) record(method, path string, tokenSeen bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, forgeSrvCall{Method: method, Path: path})
	if tokenSeen {
		r.tokenSeen = true
	}
}

// recordHost remembers the host of the last relayed body.
func (r *forgeSrvRecorder) recordHost(host string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostSeen = host
}

// recordRepos remembers the approved scope of the last relayed body.
func (r *forgeSrvRecorder) recordRepos(repos []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reposSeen = append([]string(nil), repos...)
}

// relayedRepos returns the approved scope of the last relayed body.
func (r *forgeSrvRecorder) relayedRepos() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.reposSeen...)
}

// relayedHost returns the host of the last relayed body.
func (r *forgeSrvRecorder) relayedHost() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hostSeen
}

// sawToken reports whether a relayed body carried a credential.
func (r *forgeSrvRecorder) sawToken() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tokenSeen
}

func (r *forgeSrvRecorder) snapshot() []forgeSrvCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]forgeSrvCall, len(r.calls))
	copy(out, r.calls)
	return out
}

func (r *forgeSrvRecorder) failPut(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.putStatus = status
}

func (r *forgeSrvRecorder) failDelete(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delStatus = status
}

// newForgeFixture is one tenant with an owner whose cloud MaClawSrv is the
// recorder above. The owner is already provisioned, so a grant reaches the
// srv instead of the provisioning path.
func newForgeFixture(t *testing.T) (*Service, *forgeSrvRecorder) {
	t.Helper()
	recorder := &forgeSrvRecorder{putStatus: http.StatusOK, delStatus: http.StatusOK}
	srv := httptest.NewServer(recorder.serve(t))
	t.Cleanup(srv.Close)
	rec := record{
		BaseURL:     srv.URL,
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	useDirectNodeDial(svc)
	svc.Now = func() time.Time { return time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC) }
	return svc, recorder
}

func TestOwnerForgeViewIsEmptyBeforeAGrant(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	view, err := svc.OwnerForgeView(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 0 {
		t.Fatalf("items = %#v", view.Items)
	}
	if len(recorder.snapshot()) != 0 {
		t.Fatalf("a read reached MaClawSrv: %#v", recorder.snapshot())
	}
}

// A grant is one redacted row on Hub plus one relay to the owner's cloud
// MaClawSrv. The Hub must not keep the token itself.
func TestOwnerForgeGrantStoresOneRowAndRelaysIt(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	ctx := context.Background()
	view, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Login: "alice", Token: "forge-token-value",
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Warning != "" {
		t.Fatalf("warning = %q", view.Warning)
	}
	if len(view.Items) != 1 {
		t.Fatalf("items = %#v", view.Items)
	}
	item := view.Items[0]
	if item.Service != botforge.GitHub || !item.Granted || item.Host != "https://github.com" || item.Login != "alice" || item.UpdatedAt == "" {
		t.Fatalf("item = %#v", item)
	}
	calls := recorder.snapshot()
	if len(calls) != 1 {
		t.Fatalf("srv calls = %#v", calls)
	}
	if calls[0].Method != http.MethodPut || calls[0].Path != "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/forge-secrets/github" {
		t.Fatalf("relay = %#v", calls[0])
	}
	if !recorder.sawToken() {
		t.Fatal("the relay carried no credential")
	}
	stored, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "forge-token-value") {
		t.Fatal("the hub record kept the forge token")
	}
}

// The items are listed by service name, so the panel does not reorder
// itself between two reads.
func TestOwnerForgeViewSortsTheRowsByService(t *testing.T) {
	svc, _ := newForgeFixture(t)
	ctx := context.Background()
	if _, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitLab, Host: "https://gitlab.example.com", Token: "gitlab-token-value",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: "github-token-value",
	}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.OwnerForgeView(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 2 {
		t.Fatalf("items = %#v", view.Items)
	}
	if view.Items[0].Service != botforge.GitHub || view.Items[1].Service != botforge.GitLab {
		t.Fatalf("items = %#v", view.Items)
	}
}

// A relay failure is a warning, not a failed grant: the person can repair
// the sync without granting the credential again.
func TestOwnerForgeGrantFailureWarnsAndKeepsTheRow(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	recorder.failPut(http.StatusInternalServerError)
	view, err := svc.GrantOwnerForge(context.Background(), "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: "forge-token-value",
	})
	if err != nil {
		t.Fatalf("a relay failure must not fail the grant: %v", err)
	}
	if view.Warning == "" {
		t.Fatal("a failed relay must leave a warning")
	}
	if strings.Contains(view.Warning, "forge-token-value") {
		t.Fatal("the warning carried the token")
	}
	if len(view.Items) != 1 || view.Items[0].Service != botforge.GitHub {
		t.Fatalf("items = %#v", view.Items)
	}
}

// The secret on the srv goes first. A runtime that still holds the
// credential must not be reported as a revoked one.
func TestOwnerForgeRevokeDeletesTheSecretOnSrvBeforeDroppingTheRow(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	ctx := context.Background()
	if _, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: "forge-token-value",
	}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.RevokeOwnerForge(ctx, "tenant-a", "alice", botforge.GitHub)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 0 {
		t.Fatalf("items = %#v", view.Items)
	}
	calls := recorder.snapshot()
	if len(calls) != 2 {
		t.Fatalf("srv calls = %#v", calls)
	}
	if calls[1].Method != http.MethodDelete || calls[1].Path != "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/forge-secrets/github" {
		t.Fatalf("revoke call = %#v", calls[1])
	}
}

// A revoke the runtime could not finish keeps the Hub row, so the person
// sees that the credential is still in use.
func TestOwnerForgeRevokeKeepsTheRowWhenTheSrvDeleteFails(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	ctx := context.Background()
	if _, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: "forge-token-value",
	}); err != nil {
		t.Fatal(err)
	}
	recorder.failDelete(http.StatusInternalServerError)
	if _, err := svc.RevokeOwnerForge(ctx, "tenant-a", "alice", botforge.GitHub); err == nil {
		t.Fatal("a failed delete must be reported")
	} else if !errors.Is(err, ErrSrv) {
		t.Fatalf("err = %v, want a srv failure", err)
	}
	view, err := svc.OwnerForgeView(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 1 {
		t.Fatalf("the hub row was dropped although the secret is still on the srv: %#v", view.Items)
	}
}

func TestOwnerForgeRejectsAnInvalidServiceTokenOrHost(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	cases := []struct {
		name string
		sync botforge.SyncRequest
	}{
		{name: "unknown service", sync: botforge.SyncRequest{Service: "bitbucket", Token: "forge-token-value"}},
		{name: "empty token", sync: botforge.SyncRequest{Service: botforge.GitHub, Token: "   "}},
		{name: "oversized token", sync: botforge.SyncRequest{Service: botforge.GitHub, Token: strings.Repeat("x", (256<<10)+1)}},
		{name: "plain http host", sync: botforge.SyncRequest{Service: botforge.GitHub, Host: "http://gitlab.example.com", Token: "forge-token-value"}},
		{name: "host with a path", sync: botforge.SyncRequest{Service: botforge.GitHub, Host: "https://gitlab.example.com/group", Token: "forge-token-value"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.GrantOwnerForge(context.Background(), "tenant-a", "alice", tc.sync)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want invalid input", err)
			}
		})
	}
	if calls := recorder.snapshot(); len(calls) != 0 {
		t.Fatalf("a rejected grant still reached MaClawSrv: %#v", calls)
	}
}

// A bare host is canonicalised instead of refused: a caller that sends
// "github.com" still lands on a host the runtime can use, and the stored row
// keeps the https origin the runtime expects.
func TestOwnerForgeCanonicalisesABareHost(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	view, err := svc.GrantOwnerForge(context.Background(), "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "github.com", Token: "forge-token-value",
	})
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if len(view.Items) != 1 || view.Items[0].Host != "https://github.com" {
		t.Fatalf("rows = %#v, want one https origin", view.Items)
	}
	calls := recorder.snapshot()
	if len(calls) != 1 || calls[0].Method != http.MethodPut {
		t.Fatalf("the grant was not relayed to MaClawSrv: %#v", calls)
	}
	// The runtime keeps the host in its own secret file, so the relayed
	// copy has to be the canonical origin as well.
	if host := recorder.relayedHost(); host != "https://github.com" {
		t.Fatalf("relayed host = %q, want the canonical https origin", host)
	}
}

// The person's approved repository scope is stored with the grant and
// relayed to the runtime, so the bots can only work inside it.
func TestOwnerForgeGrantStoresAndRelaysTheApprovedScope(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	ctx := context.Background()
	view, err := svc.GrantOwnerForge(ctx, "tenant-a", "alice", botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Login: "alice", Token: "forge-token-value",
		Repos: []string{" RapidAI/MaClaw ", "RapidAI/MaClaw", "RapidAI/RapidOCR"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 1 || len(view.Items[0].Repos) != 2 {
		t.Fatalf("items = %#v", view.Items)
	}
	if view.Items[0].Repos[0] != "RapidAI/MaClaw" || view.Items[0].Repos[1] != "RapidAI/RapidOCR" {
		t.Fatalf("repos = %#v", view.Items[0].Repos)
	}
	repos := recorder.relayedRepos()
	if len(repos) != 2 || repos[0] != "RapidAI/MaClaw" {
		t.Fatalf("relayed repos = %#v", repos)
	}
}

// A scope the runtime could not compare against is refused instead of
// silently widening or narrowing the team range.
func TestOwnerForgeRejectsAnInvalidApprovedScope(t *testing.T) {
	svc, recorder := newForgeFixture(t)
	cases := []struct {
		name  string
		repos []string
	}{
		{name: "empty entry", repos: []string{""}},
		{name: "traversal", repos: []string{"RapidAI/../secret"}},
		{name: "path with an empty part", repos: []string{"RapidAI/"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.GrantOwnerForge(context.Background(), "tenant-a", "alice", botforge.SyncRequest{
				Service: botforge.GitHub, Host: "https://github.com", Token: "forge-token-value",
				Repos: tc.repos,
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want invalid input", err)
			}
		})
	}
	if calls := recorder.snapshot(); len(calls) != 0 {
		t.Fatalf("a rejected scope still reached MaClawSrv: %#v", calls)
	}
}

// The empty owner and the missing store are the two refusals that are not
// about the credential itself.
func TestOwnerForgeViewRefusesAnEmptyOwnerAndAMissingStore(t *testing.T) {
	svc, _ := newForgeFixture(t)
	if _, err := svc.OwnerForgeView(context.Background(), "tenant-a", "  "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v, want invalid input", err)
	}
	var missing *Service
	if _, err := missing.OwnerForgeView(context.Background(), "tenant-a", "alice"); !errors.Is(err, ErrSettingsUnavailable) {
		t.Fatalf("err = %v, want the settings store error", err)
	}
}
