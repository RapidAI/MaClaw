package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The cloud knowledge mirror keeps the person's own notes on the Hub, so a
// bot can read them while the computer they were written on cannot be
// reached. It is per owner, it merges what changed, and it keeps the
// computer every note was written on.

func knowledgeCloudTestEnvelope(sources []map[string]any, removed []string) map[string]any {
	return map[string]any{
		"machine_id":         "m_macmini",
		"published_at":       "2026-12-06T10:00:00Z",
		"removed_source_ids": removed,
		"package": map[string]any{
			"manifest": map[string]any{
				"format":       "maclaw.knowledge.package",
				"version":      1,
				"package_id":   "kxp_cloud",
				"title":        "maclaw knowledge mirror",
				"created_at":   "2026-12-06T10:00:00Z",
				"tenant_id":    "tenant_default",
				"owner_id":     "cloud-owner",
				"source_count": len(sources),
			},
			"sources": sources,
		},
	}
}

func knowledgeCloudTestSource(id, title, content, machine string) map[string]any {
	return map[string]any{
		"id":          id,
		"kind":        "text",
		"title":       title,
		"content":     content,
		"machine_id":  machine,
		"updated_at":  "2026-12-06T10:00:00Z",
		"content_hash": "hash-" + id,
	}
}

func TestKnowledgeCloudMirrorKeepsTheNotesOfTheOwner(t *testing.T) {
	_, identity, cloudDir := newKnowledgeShareHandlerTestDeps(t)
	token, _ := issueViewerToken(t, identity, "cloud-owner@example.com")

	publish := doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", token,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_1", "Mac mini 连接信息", "192.168.1.155", "m_macmini"),
			knowledgeCloudTestSource("ksrc_2", "另一台机器", "10.0.0.9", "m_zp"),
		}, nil))
	if publish.Code != http.StatusOK {
		t.Fatalf("publish status = %d body=%s", publish.Code, publish.Body.String())
	}
	var published map[string]any
	if err := json.Unmarshal(publish.Body.Bytes(), &published); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	digest, _ := published["digest"].(string)
	if digest == "" {
		t.Fatalf("publish did not return a digest: %s", publish.Body.String())
	}
	if count, _ := published["source_count"].(float64); count != 2 {
		t.Fatalf("source_count = %v", published["source_count"])
	}

	read := doKnowledgeShareJSON(t, GetKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodGet, "/api/knowledge/cloud/package", token, nil)
	if read.Code != http.StatusOK {
		t.Fatalf("read status = %d body=%s", read.Code, read.Body.String())
	}
	var env knowledgeCloudEnvelope
	if err := json.Unmarshal(read.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode mirror: %v", err)
	}
	if len(env.Package.Sources) != 2 {
		t.Fatalf("mirror holds %d sources", len(env.Package.Sources))
	}
	if env.MachineID != "m_macmini" {
		t.Fatalf("mirror machine = %q", env.MachineID)
	}
	// The computer a note was written on travels with the note.
	for _, source := range env.Package.Sources {
		if strings.TrimSpace(source.MachineID) == "" {
			t.Fatalf("source %s lost the computer it was written on", source.ID)
		}
	}
	if env.Package.Sources[0].Content != "192.168.1.155" {
		t.Fatalf("first source content = %q", env.Package.Sources[0].Content)
	}
	// The identity the mirrored notes belong to travels with them: the bot
	// asks the cloud half under that identity.
	if env.Package.Manifest.OwnerID != "cloud-owner" || env.Package.Manifest.TenantID != "tenant_default" {
		t.Fatalf("mirror identity = %s/%s", env.Package.Manifest.TenantID, env.Package.Manifest.OwnerID)
	}
	if env.Package.Sources[0].UpdatedAt == "" || env.Package.Sources[0].ContentHash == "" {
		t.Fatalf("the mirror lost the state of the note: %+v", env.Package.Sources[0])
	}

	// A desktop that already has this mirror does not download it again.
	req := httptest.NewRequest(http.MethodGet, "/api/knowledge/cloud/package", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("If-None-Match", digest)
	rec := httptest.NewRecorder()
	GetKnowledgeCloudPackageHandler(identity, cloudDir)(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("unchanged mirror status = %d", rec.Code)
	}
}

func TestKnowledgeCloudMirrorMergesChangesAndRemovals(t *testing.T) {
	_, identity, cloudDir := newKnowledgeShareHandlerTestDeps(t)
	token, _ := issueViewerToken(t, identity, "cloud-merge@example.com")

	publish := doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", token,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_1", "Mac mini", "192.168.1.155", "m_macmini"),
			knowledgeCloudTestSource("ksrc_2", "会删掉的笔记", "bye", "m_macmini"),
		}, nil))
	if publish.Code != http.StatusOK {
		t.Fatalf("first publish = %d body=%s", publish.Code, publish.Body.String())
	}

	// The second publish changes one note and says the other is gone.
	publish = doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", token,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_1", "Mac mini", "192.168.1.156", "m_macmini"),
		}, []string{"ksrc_2"}))
	if publish.Code != http.StatusOK {
		t.Fatalf("second publish = %d body=%s", publish.Code, publish.Body.String())
	}

	read := doKnowledgeShareJSON(t, GetKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodGet, "/api/knowledge/cloud/package", token, nil)
	if read.Code != http.StatusOK {
		t.Fatalf("read = %d body=%s", read.Code, read.Body.String())
	}
	var env knowledgeCloudEnvelope
	if err := json.Unmarshal(read.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode mirror: %v", err)
	}
	if len(env.Package.Sources) != 1 {
		t.Fatalf("mirror holds %d sources, want 1", len(env.Package.Sources))
	}
	if env.Package.Sources[0].ID != "ksrc_1" {
		t.Fatalf("mirror holds %q", env.Package.Sources[0].ID)
	}
	if env.Package.Sources[0].Content != "192.168.1.156" {
		t.Fatalf("changed note content = %q", env.Package.Sources[0].Content)
	}
}

func TestKnowledgeCloudMirrorIsPrivateToItsOwner(t *testing.T) {
	_, identity, cloudDir := newKnowledgeShareHandlerTestDeps(t)
	ownerToken, _ := issueViewerToken(t, identity, "cloud-owner@example.com")
	otherToken, _ := issueViewerToken(t, identity, "cloud-other@example.com")

	publish := doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", ownerToken,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_1", "Mac mini", "192.168.1.155", "m_macmini"),
		}, nil))
	if publish.Code != http.StatusOK {
		t.Fatalf("publish = %d body=%s", publish.Code, publish.Body.String())
	}

	// Another account reads its own mirror: it must not see this one.
	read := doKnowledgeShareJSON(t, GetKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodGet, "/api/knowledge/cloud/package", otherToken, nil)
	if read.Code != http.StatusNotFound {
		t.Fatalf("other account read = %d body=%s", read.Code, read.Body.String())
	}

	// And it cannot write into this account's mirror either: the mirror is
	// filed under the account that published it.
	publish = doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", otherToken,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_9", "别人的笔记", "nope", "m_other"),
		}, nil))
	if publish.Code != http.StatusOK {
		t.Fatalf("other publish = %d body=%s", publish.Code, publish.Body.String())
	}
	read = doKnowledgeShareJSON(t, GetKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodGet, "/api/knowledge/cloud/package", ownerToken, nil)
	if read.Code != http.StatusOK {
		t.Fatalf("owner read = %d body=%s", read.Code, read.Body.String())
	}
	var env knowledgeCloudEnvelope
	if err := json.Unmarshal(read.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode mirror: %v", err)
	}
	for _, source := range env.Package.Sources {
		if source.ID == "ksrc_9" {
			t.Fatalf("another account wrote into this mirror: %+v", env.Package.Sources)
		}
	}
}

func TestKnowledgeCloudMirrorDeleteRemovesIt(t *testing.T) {
	_, identity, cloudDir := newKnowledgeShareHandlerTestDeps(t)
	token, _ := issueViewerToken(t, identity, "cloud-delete@example.com")

	publish := doKnowledgeShareJSON(t, PublishKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodPut, "/api/knowledge/cloud/package", token,
		knowledgeCloudTestEnvelope([]map[string]any{
			knowledgeCloudTestSource("ksrc_1", "Mac mini", "192.168.1.155", "m_macmini"),
		}, nil))
	if publish.Code != http.StatusOK {
		t.Fatalf("publish = %d body=%s", publish.Code, publish.Body.String())
	}

	del := doKnowledgeShareJSON(t, DeleteKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodDelete, "/api/knowledge/cloud/package", token, nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete = %d body=%s", del.Code, del.Body.String())
	}
	read := doKnowledgeShareJSON(t, GetKnowledgeCloudPackageHandler(identity, cloudDir), http.MethodGet, "/api/knowledge/cloud/package", token, nil)
	if read.Code != http.StatusNotFound {
		t.Fatalf("read after delete = %d body=%s", read.Code, read.Body.String())
	}
}