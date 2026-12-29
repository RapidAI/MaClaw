package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestDesktopEnvOwnedByDoesNotTreatForeignNodesAsOwn(t *testing.T) {
	foreign := edgenode.Node{BoundAccount: "bob", OwnerUserID: "carol"}
	if desktopEnvOwnedBy(foreign, "alice") {
		t.Fatal("another user's node must not be deletable")
	}
	if desktopEnvOwnedBy(edgenode.Node{}, "") {
		t.Fatal("blank user must not match a blank node")
	}
	if !desktopEnvOwnedBy(edgenode.Node{BoundAccount: "Alice"}, "alice") {
		t.Fatal("bound account should match case-insensitively")
	}
	if !desktopEnvOwnedBy(edgenode.Node{OwnerUserID: "alice"}, "alice") {
		t.Fatal("owner should match")
	}
}

func TestDesktopEnvCodeIsAccountBoundOneTimeAndExpiring(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	book := desktopenv.NewCodeBook()
	issued, err := book.Issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := book.Spend(issued.Code, "bob"); err != desktopenv.ErrCodeAccount {
		t.Fatalf("other account %v", err)
	}
	if _, err := book.Spend(issued.Code, "alice"); err != desktopenv.ErrCodeUsed {
		t.Fatalf("wrong account must spend the code: %v", err)
	}
	fresh, err := book.Issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := book.Spend(fresh.Code, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := book.Spend(fresh.Code, "alice"); err != desktopenv.ErrCodeUsed {
		t.Fatalf("reuse %v", err)
	}
}

func TestDesktopEnvEnrollSpendsCodeBeforeEdge(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)
	book := desktopEnvBook("tenant-a")
	issued, err := book.Issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := book.Issue("alice")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"code": wrong.Code, "account": "bob", "tenant_id": "tenant-a", "desktopd_key": "key-1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("wrong account status %d %s", rec.Code, rec.Body.String())
	}
	body, _ = json.Marshal(map[string]any{
		"code": issued.Code, "account": "alice", "tenant_id": "tenant-a", "desktopd_key": "key-1",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(body))
	req = req.WithContext(context.Background())
	rec = httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("enroll %d %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("node_secret")) {
		t.Fatalf("missing secret %s", rec.Body.String())
	}
	again := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(again, httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(body)))
	if again.Code != http.StatusConflict {
		t.Fatalf("second enroll %d %s", again.Code, again.Body.String())
	}
	var created struct {
		NodeID string `json:"node_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(context.Background(), created.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.BoundAccount != "alice" || node.OwnerUserID != "alice" || node.TenantID == "" {
		t.Fatalf("enroll did not bind account %+v", node)
	}
}

type desktopEnvDeleteAuth map[string]string

func (a desktopEnvDeleteAuth) AuthenticateMachine(_ context.Context, machineID, token string) (*auth.MachinePrincipal, error) {
	user, ok := a[token]
	if !ok {
		return nil, errors.New("bad token")
	}
	return &auth.MachinePrincipal{TenantID: "tenant-a", UserID: user, MachineID: machineID}, nil
}

func (a desktopEnvDeleteAuth) AuthenticateViewer(context.Context, string) (*auth.ViewerPrincipal, error) {
	return nil, errors.New("no viewer")
}

func TestDesktopEnvDeleteRejectsAnotherAccountWhenOwnerIsEmpty(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	code, err := reg.IssueDesktopEnvCode(context.Background(), "tenant-a", "alice", "Desktop environment")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(context.Background(), code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	// GUI desktop-env nodes keep the account on BoundAccount. OwnerUserID is
	// often empty, which is the shape the old delete check treated as public.
	if err := reg.UpdateNode(context.Background(), enrolled.NodeID, "", strPtr("")); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(context.Background(), enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.BoundAccount != "alice" || node.OwnerUserID != "" {
		t.Fatalf("gui node shape bound=%q owner=%q", node.BoundAccount, node.OwnerUserID)
	}
	authn := desktopEnvDeleteAuth{"tok-bob": "bob", "tok-alice": "alice"}
	h := DeleteDesktopEnvHandler(reg, nil, nil, nil, authn)
	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/self-desktop-env/"+enrolled.NodeID, nil)
		req.SetPathValue("node_id", enrolled.NodeID)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Machine-ID", "machine-1")
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	bob := call("tok-bob")
	if bob.Code != http.StatusNotFound {
		t.Fatalf("other account status %d %s", bob.Code, bob.Body.String())
	}
	if _, err := reg.Lookup(context.Background(), enrolled.NodeID); err != nil {
		t.Fatalf("other account removed the node: %v", err)
	}
	alice := call("tok-alice")
	if alice.Code != http.StatusOK {
		t.Fatalf("owner delete %d %s", alice.Code, alice.Body.String())
	}
	if _, err := reg.Lookup(context.Background(), enrolled.NodeID); err == nil {
		t.Fatal("owner delete left the node registered")
	}
}

func strPtr(s string) *string { return &s }

func TestDesktopEnvEnrollCrossHubForeignTenant(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)

	book := desktopEnvBook("tenant-target")
	issued, err := book.Issue("alice@example.com")
	if err != nil {
		t.Fatal(err)
	}

	// Cross-Hub caller sends either an empty tenant_id or another Hub's tenant_id.
	body, _ := json.Marshal(map[string]any{
		"code":         issued.Code,
		"account":      "alice@example.com",
		"tenant_id":    "tenant-other-hub",
		"desktopd_key": "desk-secret",
		"version":      "gui-desktopd",
		"name":         "DESKTOP-CROSS",
		"platform":     "windows",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(body))
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("cross-hub enroll status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		NodeID   string `json:"node_id"`
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.NodeID == "" || out.TenantID != "tenant-target" {
		t.Fatalf("unexpected enroll result: %+v", out)
	}
	// Anti-DoS guarantee: foreign tenant_id must not create a new code book.
	if desktopEnvBookIfExists("tenant-other-hub") != nil {
		t.Fatal("foreign tenant_id unexpectedly created a code book")
	}
}

func TestDesktopEnvEnrollAdminEdgeCodeAndSelfDelete(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)

	// Admin issues a node code directly from the Hub admin panel.
	adminCode, err := reg.IssueCodeBy(context.Background(), "tenant-mypapers", "DESKTOP-IOJ9BTN", "root")
	if err != nil {
		t.Fatal(err)
	}
	identity := desktopClaimAuth{
		tenantID: "tenant-mypapers",
		userID:   "u-364479",
		users: desktopClaimUsers{
			items: []*store.User{{ID: "u-364479", TenantID: "tenant-mypapers", Email: "364479@qq.com"}},
		},
	}

	// Nonexistent account must be rejected without burning the admin code.
	missingBody, _ := json.Marshal(map[string]any{
		"code":         adminCode.Code,
		"account":      "nobody@qq.com",
		"tenant_id":    "",
		"desktopd_key": "desk-secret-admin",
		"version":      "gui-desktopd",
		"name":         "DESKTOP-IOJ9BTN",
		"platform":     "windows",
	})
	recMissing := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil, identity).ServeHTTP(recMissing, httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(missingBody)))
	if recMissing.Code != http.StatusBadRequest {
		t.Fatalf("missing account should fail, got %d: %s", recMissing.Code, recMissing.Body.String())
	}

	body, _ := json.Marshal(map[string]any{
		"code":         adminCode.Code,
		"account":      "364479@qq.com",
		"tenant_id":    "",
		"desktopd_key": "desk-secret-admin",
		"version":      "gui-desktopd",
		"name":         "DESKTOP-IOJ9BTN",
		"platform":     "windows",
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(body))
	PostDesktopEnvEnrollHandler(reg, pool, nil, identity).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin edge code enroll status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		NodeID     string `json:"node_id"`
		NodeSecret string `json:"node_secret"`
		TenantID   string `json:"tenant_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.NodeID == "" || out.NodeSecret == "" {
		t.Fatalf("missing credentials: %+v", out)
	}
	node, err := reg.Lookup(context.Background(), out.NodeID)
	if err != nil {
		t.Fatalf("lookup enrolled node: %v", err)
	}
	if node.HostKind != "gui" || node.Platform != "windows" {
		t.Fatalf("expected gui/windows node, got host_kind=%q platform=%q", node.HostKind, node.Platform)
	}
	if node.OwnerUserID != "u-364479" || node.BoundAccount != "u-364479" {
		t.Fatalf("expected exclusive owner u-364479, got owner=%q bound=%q", node.OwnerUserID, node.BoundAccount)
	}
	view, err := pool.View(context.Background(), "tenant-mypapers")
	if err != nil || len(view.Servers) != 1 || view.Servers[0].OwnerID != "u-364479" {
		t.Fatalf("expected 1 owned desktop pool server for u-364479, got err=%v servers=%+v", err, view.Servers)
	}

	// Self-unregister using X-Node-Id + Bearer <node_secret> must remove both
	// the node and its shared desktop pool server row.
	delRec := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/self-desktop-env/"+out.NodeID, nil)
	delReq.SetPathValue("node_id", out.NodeID)
	delReq.Header.Set("X-Node-Id", out.NodeID)
	delReq.Header.Set("Authorization", "Bearer "+out.NodeSecret)
	DeleteDesktopEnvHandler(reg, nil, pool, nil, nil).ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("self-delete status %d: %s", delRec.Code, delRec.Body.String())
	}
	if _, err := reg.Lookup(context.Background(), out.NodeID); err == nil {
		t.Fatal("node still registered after self-delete")
	}
	viewAfter, err := pool.View(context.Background(), "tenant-mypapers")
	if err != nil || len(viewAfter.Servers) != 0 {
		t.Fatalf("expected 0 desktop pool servers after self-delete, got err=%v count=%d", err, len(viewAfter.Servers))
	}
}

func TestDesktopEnvEnrollRejectsBadPreconditionsAndOwnedNonGUICodes(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	pool := desktoppool.New(settings, nil)

	// 1. Missing desktopd_key must fail BEFORE mutating HostKind on an admin code.
	adminCode, err := reg.IssueCodeBy(context.Background(), "tenant-check", "linux-box", "root")
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := json.Marshal(map[string]any{
		"code":     adminCode.Code,
		"account":  "alice@example.com",
		"platform": "windows",
	})
	rec := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(badBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing desktopd_key status %d: %s", rec.Code, rec.Body.String())
	}
	// Enrolling the same code as a container node must still leave HostKind empty.
	enrolled, err := reg.Enroll(context.Background(), adminCode.Code, "container-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatalf("container enroll after rejected GUI attempt failed: %v", err)
	}
	node, err := reg.Lookup(context.Background(), enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.HostKind != "" {
		t.Fatalf("rejected GUI attempt mutated admin code HostKind to %q", node.HostKind)
	}

	// 2. An owned non-GUI code (e.g. personal botnode) must not be adopted by desktop-env enroll.
	ownedCode, err := reg.IssueOwnedCode(context.Background(), "tenant-check", "u-bob", "bob-srv")
	if err != nil {
		t.Fatal(err)
	}
	ownedBody, _ := json.Marshal(map[string]any{
		"code":         ownedCode.Code,
		"account":      "alice@example.com",
		"desktopd_key": "desk-key",
		"platform":     "windows",
	})
	rec2 := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, pool, nil).ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(ownedBody)))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("owned non-GUI code should be rejected, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

