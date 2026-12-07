package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// A desktop service that publishes a loopback address keeps its picture
// away from the browser. The admin page has to be able to say that, and to
// bind the service to a node that carries it.
func TestDesktopServiceProbeAndNodeBinding(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"version":"9.9.9","commit":"abc123","publish":{"public_base":"http://127.0.0.1:18081","intranet":true,"publishable":true}}`))
	}))
	defer upstream.Close()
	pool := desktoppool.New(newDesktopSettingsMem(), nil)
	view, err := pool.CreateServer(context.Background(), "tenant-a", desktoppool.Server{
		Name: "desk", BaseURL: upstream.URL, AccessToken: "tok", Memory: "3g", CPUs: "1.5", ShmSize: "1g",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	probeReq := adminRequest(http.MethodPost, "/api/admin/desktop-services/"+view.ID+"/probe", "")
	probeReq.SetPathValue("id", view.ID)
	PostDesktopServiceProbeAdminHandler(pool).ServeHTTP(rec, probeReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe status=%d body=%s", rec.Code, rec.Body.String())
	}
	var health desktoppool.ServerHealth
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if !health.Reachable || health.Version != "9.9.9" {
		t.Fatalf("health = %+v", health)
	}
	if health.PictureReady || health.Reason != desktoppool.PictureReasonPublishedUndiallable {
		t.Fatalf("a loopback publish must not look ready = %+v", health)
	}

	reg := edgenode.NewRegistry(&edgeMemSettings{})
	body := `{"name":"desk","base_url":"https://desktopd.example","memory":"3g","cpus":"1.5","shm_size":"1g","node_id":"dn_missing"}`
	rec = httptest.NewRecorder()
	missingReq := adminRequest(http.MethodPatch, "/api/admin/desktop-services/"+view.ID, body)
	missingReq.SetPathValue("id", view.ID)
	PatchDesktopServiceAdminHandler(pool, reg).ServeHTTP(rec, missingReq)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown node status=%d body=%s", rec.Code, rec.Body.String())
	}

	code, err := reg.IssueCodeBy(context.Background(), "tenant-a", "lab", "admin")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(context.Background(), code.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	body = `{"name":"desk","base_url":"https://desktopd.example","memory":"3g","cpus":"1.5","shm_size":"1g","node_id":"` + enrolled.NodeID + `"}`
	rec = httptest.NewRecorder()
	bindReq := adminRequest(http.MethodPatch, "/api/admin/desktop-services/"+view.ID, body)
	bindReq.SetPathValue("id", view.ID)
	PatchDesktopServiceAdminHandler(pool, reg).ServeHTTP(rec, bindReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("bind status=%d body=%s", rec.Code, rec.Body.String())
	}
	var bound desktoppool.ServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &bound); err != nil {
		t.Fatal(err)
	}
	if bound.NodeID != enrolled.NodeID || bound.BaseURL != desktoppool.NodeBaseURL(enrolled.NodeID) {
		t.Fatalf("bound = %+v", bound)
	}
	if bound.OriginKind != desktoppool.PictureOriginNode {
		t.Fatalf("bound origin = %+v", bound)
	}

	// Taking the service off the node needs a real address. A loopback one
	// is the Hub itself, so the request is refused and the record keeps the
	// binding it had.
	body = `{"name":"desk","base_url":"http://127.0.0.1:18081","memory":"3g","cpus":"1.5","shm_size":"1g","node_id":""}`
	rec = httptest.NewRecorder()
	unbindReq := adminRequest(http.MethodPatch, "/api/admin/desktop-services/"+view.ID, body)
	unbindReq.SetPathValue("id", view.ID)
	PatchDesktopServiceAdminHandler(pool, reg).ServeHTTP(rec, unbindReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unbind onto a loopback address status=%d body=%s", rec.Code, rec.Body.String())
	}
	after, err := pool.View(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range after.Servers {
		if item.ID != view.ID {
			continue
		}
		if item.NodeID != enrolled.NodeID || item.BaseURL != desktoppool.NodeBaseURL(enrolled.NodeID) {
			t.Fatalf("a refused unbind changed the record = %+v", item)
		}
		return
	}
	t.Fatalf("the desktop service is gone")
}
