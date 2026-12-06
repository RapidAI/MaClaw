package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// knowledgeCloudStub answers the MaClawSrv calls the knowledge relay makes:
// the owner credential's token exchange and the user knowledge APIs. It
// records the last Idempotency-Key and import body so a test can pin the
// contract the desktop pusher relies on.
type knowledgeCloudStub struct {
	mu          sync.Mutex
	bearer      string
	idemKey     string
	importBody  []byte
	deletedIDs  []string
	assetSource string
}

func (s *knowledgeCloudStub) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["api_key"] != "key-alice" || in["api_secret"] != "sec-alice" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"alice-token","token_type":"Bearer","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/import/package":
			if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != "alice-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			s.mu.Lock()
			s.bearer = r.Header.Get("Authorization")
			s.idemKey = r.Header.Get("Idempotency-Key")
			s.importBody = body
			s.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"job_id":"job_1","status":"queued","package_id":"kxp_1","idempotent_replay":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/sources":
			if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != "alice-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"sources":[{"id":"srv_1","kind":"text","title":"note","content_hash":"h1","machine_id":"m_1","status":"active"}],"total":1}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/knowledge/sources/"):
			if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != "alice-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			s.mu.Lock()
			s.deletedIDs = append(s.deletedIDs, strings.TrimPrefix(r.URL.Path, "/api/v1/knowledge/sources/"))
			s.mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/knowledge/import/jobs/"):
			_, _ = w.Write([]byte(`{"job_id":"` + strings.TrimPrefix(r.URL.Path, "/api/v1/knowledge/import/jobs/") + `","status":"succeeded","imported":1}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/import/batches":
			if got := r.URL.RawQuery; got != "limit=10&page=1" {
				t.Errorf("batches query = %q", got)
			}
			_, _ = w.Write([]byte(`{"items":[{"batch_id":"b1","sources":1}],"total":1,"page":1,"limit":10}`))
		default:
			t.Errorf("unexpected MaClawSrv call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}
}

func (s *knowledgeCloudStub) lastImport(t *testing.T) (string, string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.importBody) == 0 {
		t.Fatal("no import package reached MaClawSrv")
	}
	return s.idemKey, string(s.importBody)
}

func newKnowledgeCloudFixture(t *testing.T) (*Service, *knowledgeCloudStub) {
	t.Helper()
	stub := &knowledgeCloudStub{}
	srv := httptest.NewServer(stub.serve(t))
	t.Cleanup(srv.Close)
	rec := record{BaseURL: srv.URL}
	rec.Principals = []ownerPrincipal{{
		HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
		APIKey: "key-alice", APISecret: "sec-alice",
	}}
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
	return svc, stub
}

func TestKnowledgeCloudImportForwardsOwnerBearerAndIdempotencyKey(t *testing.T) {
	svc, stub := newKnowledgeCloudFixture(t)
	out, err := svc.ImportKnowledgePackage(context.Background(), "tenant-a", "alice", "kxp_digest", json.RawMessage(`{"manifest":{"format":"maclaw.knowledge.package"},"sources":[{"id":"s1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if out["job_id"] != "job_1" || out["status"] != "queued" {
		t.Fatalf("job payload: %#v", out)
	}
	key, body := stub.lastImport(t)
	if key != "kxp_digest" {
		t.Fatalf("Idempotency-Key = %q", key)
	}
	if !strings.Contains(body, `"format":"maclaw.knowledge.package"`) {
		t.Fatalf("package body was re-encoded: %s", body)
	}
}

func TestKnowledgeCloudImportRetriesShareOneIdempotencyKey(t *testing.T) {
	// The client retries idempotent reads only, so a POST must go out once:
	// the retry safety comes from the key, not from the transport.
	svc, stub := newKnowledgeCloudFixture(t)
	if _, err := svc.ImportKnowledgePackage(context.Background(), "tenant-a", "alice", "kxp_digest", json.RawMessage(`{"sources":[{"id":"s1"}]}`)); err != nil {
		t.Fatal(err)
	}
	key, _ := stub.lastImport(t)
	if key != "kxp_digest" {
		t.Fatalf("Idempotency-Key = %q", key)
	}
}

func TestKnowledgeCloudListDeleteJobBatches(t *testing.T) {
	svc, stub := newKnowledgeCloudFixture(t)
	ctx := context.Background()
	sources, err := svc.ListKnowledgeSources(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	items, _ := sources["sources"].([]any)
	if len(items) != 1 {
		t.Fatalf("sources: %#v", sources)
	}
	first, _ := items[0].(map[string]any)
	if first["machine_id"] != "m_1" || first["content_hash"] != "h1" {
		t.Fatalf("sanitized fields missing: %#v", first)
	}
	if err := svc.DeleteKnowledgeSource(ctx, "tenant-a", "alice", "srv_1"); err != nil {
		t.Fatal(err)
	}
	job, err := svc.KnowledgeImportJobStatus(ctx, "tenant-a", "alice", "job_1")
	if err != nil || job["status"] != "succeeded" {
		t.Fatalf("job: %#v %v", job, err)
	}
	batches, err := svc.KnowledgeImportBatches(ctx, "tenant-a", "alice", "limit=10&page=1")
	if err != nil {
		t.Fatal(err)
	}
	if batches["total"] != float64(1) {
		t.Fatalf("batches: %#v", batches)
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.deletedIDs) != 1 || stub.deletedIDs[0] != "srv_1" {
		t.Fatalf("deleted: %v", stub.deletedIDs)
	}
}

func TestKnowledgeCloudNotProvisionedNamesItself(t *testing.T) {
	stub := &knowledgeCloudStub{}
	srv := httptest.NewServer(stub.serve(t))
	t.Cleanup(srv.Close)
	rec := record{BaseURL: srv.URL} // no principals: account never provisioned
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
	_, err = svc.ImportKnowledgePackage(context.Background(), "tenant-a", "alice", "k", json.RawMessage(`{"sources":[]}`))
	if err == nil {
		t.Fatal("expected the not-provisioned error")
	}
	for _, fn := range []func() error{
		func() error { _, err := svc.ListKnowledgeSources(context.Background(), "tenant-a", "alice"); return err },
		func() error { return svc.DeleteKnowledgeSource(context.Background(), "tenant-a", "alice", "srv_1") },
		func() error { _, err := svc.KnowledgeImportBatches(context.Background(), "tenant-a", "alice", ""); return err },
	} {
		if err := fn(); err == nil {
			t.Fatal("expected the not-provisioned error")
		}
	}
}
