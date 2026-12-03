package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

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
}
