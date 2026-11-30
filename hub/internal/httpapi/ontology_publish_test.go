package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/hub/internal/digitalasset"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestOntologyPublishPackageHandlerACLAndPart(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	token, enroll := issueViewerToken(t, identity, "ontology-publish@example.com")
	svc := newDigitalAssetTestService(t, true)
	ctx := context.Background()
	lib, err := svc.CreateLibrary(ctx, digitalasset.CreateLibraryInput{
		TenantID: enroll.TenantID, Name: "Ontology", Actor: enroll.Email,
		ACL: digitalasset.ACL{Mode: digitalasset.ACLModeAllMembers},
	})
	if err != nil {
		t.Fatal(err)
	}
	ontology := map[string]any{
		"format": knowledge.OntologyPackageFormat, "revision": 1, "publisher_user_id": "pub",
		"metrics": []any{map[string]any{"name": "销售额", "source_content_hash": "abc", "sheet_key": "sheet"}},
	}
	rawOntology, err := json.Marshal(ontology)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "kn_http.json")
	pkg := map[string]any{
		"manifest": map[string]any{"format": "maclaw.knowledge.package", "version": 1, "package_id": "kxp_http", "title": "HTTP", "source_count": 1},
		"sources":  []any{map[string]any{"id": "src1", "kind": "text", "title": "HTTP", "content": "handler ontology body"}},
		"ontology": ontology,
	}
	raw, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	share := &store.KnowledgeShare{
		KnowledgeID: "kn_http", TenantID: enroll.TenantID, OwnerUserEmail: enroll.Email,
		VisibilityScope: "tenant", Status: "active", PublishedAt: time.Now().UTC(),
	}
	job, err := svc.ImportKnowledgeShare(ctx, ontologyPublishLoader{share: share, path: path}, digitalasset.ImportKnowledgeShareInput{
		TenantID: enroll.TenantID, LibraryID: lib.ID, ShareRef: "kn_http",
		ImportMode: "merge_namespace", Actor: enroll.Email, ActorEmail: enroll.Email,
		AllowAdminImportPrivate: true,
	})
	if err != nil || job.Status != "succeeded" {
		t.Fatalf("import status=%v err=%v", job, err)
	}
	imported, err := svc.GetLibrary(ctx, enroll.TenantID, lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	denied, err := svc.CreateLibrary(ctx, digitalasset.CreateLibraryInput{
		TenantID: enroll.TenantID, Name: "Closed", Actor: enroll.Email,
		ACL: digitalasset.ACL{Mode: digitalasset.ACLModeRestricted, Departments: []string{"nobody"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := svc.Repo.GetLibrary(ctx, enroll.TenantID, denied.ID)
	if err != nil || closed == nil {
		t.Fatalf("closed library: %v", err)
	}
	closed.ACLMode = digitalasset.ACLModeRestricted
	closed.ACLDepartmentsJSON = "[]"
	if err := svc.Repo.UpdateLibrary(ctx, closed); err != nil {
		t.Fatal(err)
	}
	handler := DigitalAssetSyncPackageHandler(svc, identity)
	rec := httptest.NewRecorder()
	req := ontologyPublishPackageRequest(token, denied.ID, 1, "")
	handler(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "NOT_FOUND") {
		t.Fatalf("acl status=%d body=%s", rec.Code, rec.Body.String())
	}
	rev := strconv.FormatInt(imported.ContentRev, 10)
	jsonl := httptest.NewRecorder()
	handler(jsonl, ontologyPublishPackageRequest(token, lib.ID, imported.ContentRev, ""))
	side := httptest.NewRecorder()
	handler(side, ontologyPublishPackageRequest(token, lib.ID, imported.ContentRev, "ontology"))
	if jsonl.Code != http.StatusOK || side.Code != http.StatusOK {
		t.Fatalf("jsonl=%d %s ontology=%d %s rev=%s", jsonl.Code, jsonl.Body.String(), side.Code, side.Body.String(), rev)
	}
	if jsonl.Body.String() == side.Body.String() || side.Body.String() != string(rawOntology) {
		t.Fatalf("jsonl=%s ontology=%s", jsonl.Body.String(), side.Body.String())
	}
	if strings.Contains(jsonl.Body.String(), knowledge.OntologyPackageFormat) {
		t.Fatal("default package bytes were the ontology sidecar")
	}
}

func ontologyPublishPackageRequest(token, libraryID string, rev int64, part string) *http.Request {
	target := "/api/digital-assets/libraries/" + libraryID + "/sync/packages/" + strconv.FormatInt(rev, 10)
	if part != "" {
		target += "?part=" + part
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.SetPathValue("id", libraryID)
	req.SetPathValue("rev", strconv.FormatInt(rev, 10))
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

type ontologyPublishLoader struct {
	share *store.KnowledgeShare
	path  string
}

func (m ontologyPublishLoader) Get(ctx context.Context, knowledgeID string) (*store.KnowledgeShare, error) {
	if m.share != nil && m.share.KnowledgeID == knowledgeID {
		return m.share, nil
	}
	return nil, nil
}

func (m ontologyPublishLoader) ResolvePackagePath(storageRef string) (string, bool) {
	if m.path != "" {
		return m.path, true
	}
	return "", false
}

func (m ontologyPublishLoader) IncrementImport(ctx context.Context, knowledgeID string) error {
	return nil
}
