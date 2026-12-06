package digitalasset

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func importOntologyPublishShare(t *testing.T, svc *Service, tenant, libraryID, knowledgeID string, pkg map[string]any) *store.DigitalAssetLibrary {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, knowledgeID+".json")
	raw, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	share := &store.KnowledgeShare{
		KnowledgeID: knowledgeID, TenantID: tenant, OwnerUserEmail: "user@x.com",
		VisibilityScope: "tenant", Status: "active", StorageRef: "local:knowledge-packages/" + knowledgeID + ".json",
		PublishedAt: time.Now().UTC(),
	}
	job, err := svc.ImportKnowledgeShare(ctx, memShareLoader{share: share, path: path}, ImportKnowledgeShareInput{
		TenantID: tenant, LibraryID: libraryID, ShareRef: knowledgeID,
		ImportMode: "merge_namespace", Actor: "admin@x.com", ActorEmail: "admin@x.com",
		AllowAdminImportPrivate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "succeeded" {
		t.Fatalf("status=%s err=%s", job.Status, job.ErrorMessage)
	}
	lib, err := svc.GetLibrary(ctx, tenant, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func ontologyPublishLibrary(t *testing.T, svc *Service) *store.DigitalAssetLibrary {
	t.Helper()
	lib, err := svc.CreateLibrary(context.Background(), CreateLibraryInput{
		TenantID: "tenant_a", Name: "Ontology", Actor: "admin@x.com",
		ACL: ACL{Mode: ACLModeAllMembers},
	})
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func TestOntologyPublishPayloadSurvivesPackageUpdate(t *testing.T) {
	svc, _ := newTestService(t)
	lib := ontologyPublishLibrary(t, svc)
	imported := importOntologyPublishShare(t, svc, "tenant_a", lib.ID, "kn_payload", map[string]any{
		"manifest": map[string]any{"format": "maclaw.knowledge.package", "version": 1, "package_id": "kxp_payload", "title": "Note", "source_count": 1},
		"sources":  []any{map[string]any{"id": "src1", "kind": "text", "title": "Note", "content": "payload stays"}},
	})
	ctx := context.Background()
	row, err := svc.Repo.GetChangelog(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil || row == nil {
		t.Fatalf("changelog rev=%d err=%v", imported.ContentRev, err)
	}
	if strings.TrimSpace(row.PayloadJSON) != "{}" {
		t.Fatalf("payload without ontology = %s", row.PayloadJSON)
	}
	payload := `{"ontology_status":"ready","ontology_ref":"packages/rev_1.ontology.json"}`
	if err := svc.Repo.UpdateChangelogPayloadJSON(ctx, "tenant_a", lib.ID, imported.ContentRev, payload); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := svc.Repo.UpdateChangelogPackage(ctx, "tenant_a", lib.ID, imported.ContentRev, "ready", row.PackageRef, row.PackageSHA256, row.PackageBytes, row.ContentHash, "", &now); err != nil {
		t.Fatal(err)
	}
	again, err := svc.Repo.GetChangelog(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil || again == nil {
		t.Fatal(err)
	}
	if again.PayloadJSON != payload {
		t.Fatalf("payload cleared: %s", again.PayloadJSON)
	}
}

func TestOntologyPublishShareWithoutOntologyStillImports(t *testing.T) {
	svc, _ := newTestService(t)
	lib := ontologyPublishLibrary(t, svc)
	imported := importOntologyPublishShare(t, svc, "tenant_a", lib.ID, "kn_plain", map[string]any{
		"manifest": map[string]any{"format": "maclaw.knowledge.package", "version": 1, "package_id": "kxp_plain", "title": "Plain", "source_count": 1},
		"sources":  []any{map[string]any{"id": "src1", "kind": "text", "title": "Plain", "content": "plain knowledge body ontology-absent"}},
	})
	if imported.ContentRev < 1 {
		t.Fatalf("content_rev=%d", imported.ContentRev)
	}
	row, err := svc.Repo.GetChangelog(context.Background(), "tenant_a", lib.ID, imported.ContentRev)
	if err != nil || row == nil || strings.TrimSpace(row.PayloadJSON) != "{}" {
		t.Fatalf("row=%+v err=%v", row, err)
	}
	hits, err := svc.SearchLibrary(context.Background(), "tenant_a", lib.ID, "ontology-absent", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("package without ontology did not import the knowledge text")
	}
}

func TestOntologyPublishTooLargeSidecarSkipsFile(t *testing.T) {
	svc, _ := newTestService(t)
	lib := ontologyPublishLibrary(t, svc)
	pad := strings.Repeat("x", knowledge.MaxPublishedOntologyBytes+32)
	imported := importOntologyPublishShare(t, svc, "tenant_a", lib.ID, "kn_big", map[string]any{
		"manifest": map[string]any{"format": "maclaw.knowledge.package", "version": 1, "package_id": "kxp_big", "title": "Big", "source_count": 1},
		"sources":  []any{map[string]any{"id": "src1", "kind": "text", "title": "Big", "content": "big sidecar knowledge"}},
		"ontology": map[string]any{"format": knowledge.OntologyPackageFormat, "revision": 1, "terms": []any{map[string]any{"name": "销售额", "description": pad}}},
	})
	ctx := context.Background()
	row, err := svc.Repo.GetChangelog(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	if !strings.Contains(row.PayloadJSON, `"ontology_status":"too_large"`) {
		t.Fatalf("payload = %s", row.PayloadJSON)
	}
	if _, err := os.Stat(filepath.Join(svc.Host.PackagesDir("tenant_a", lib.ID), "rev_"+strconv.FormatInt(imported.ContentRev, 10)+".ontology.json")); !os.IsNotExist(err) {
		t.Fatalf("oversized sidecar stat err=%v", err)
	}
	pkgPath, err := svc.PackagePathForRev(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pkgBytes), pad[:64]) || row.PackageStatus != "ready" {
		t.Fatalf("jsonl absorbed the ontology or status=%s", row.PackageStatus)
	}
	if _, err := svc.OntologyPathForRev(ctx, "tenant_a", lib.ID, imported.ContentRev); err == nil {
		t.Fatal("too_large sidecar was served")
	}
}

func TestOntologyPublishPartOntologyBytesMatchSidecar(t *testing.T) {
	svc, _ := newTestService(t)
	lib := ontologyPublishLibrary(t, svc)
	ontology := map[string]any{
		"format": knowledge.OntologyPackageFormat, "revision": 2, "publisher_user_id": "pub",
		"metrics": []any{map[string]any{"name": "销售额", "source_content_hash": "abc", "sheet_key": "sheet", "grain": map[string]any{"group_by": []any{}}, "expr": map[string]any{"op": "sum"}}},
	}
	rawOntology, err := json.Marshal(ontology)
	if err != nil {
		t.Fatal(err)
	}
	imported := importOntologyPublishShare(t, svc, "tenant_a", lib.ID, "kn_side", map[string]any{
		"manifest": map[string]any{"format": "maclaw.knowledge.package", "version": 1, "package_id": "kxp_side", "title": "Side", "source_count": 1},
		"sources":  []any{map[string]any{"id": "src1", "kind": "text", "title": "Side", "content": "sidecar knowledge body"}},
		"ontology": ontology,
	})
	ctx := context.Background()
	ontPath, err := svc.OntologyPathForRev(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(ontPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(rawOntology) {
		t.Fatalf("sidecar = %s", got)
	}
	pkgPath, err := svc.PackagePathForRev(ctx, "tenant_a", lib.ID, imported.ContentRev)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkgBytes) == string(got) || strings.Contains(string(pkgBytes), knowledge.OntologyPackageFormat) {
		t.Fatal("package bytes were the ontology sidecar")
	}
	_, ops, err := svc.Pull(ctx, "tenant_a", lib.ID, "admin@x.com", "user", "dev", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 || !strings.Contains(ops[0].OntologyURL, "part=ontology") || ops[0].OntologySHA256 == "" || ops[0].PackageURL == ops[0].OntologyURL {
		t.Fatalf("ops = %#v", ops)
	}
}
