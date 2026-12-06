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

