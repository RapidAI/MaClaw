package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestUserDataPurgerCleansPhoneOnlyProfileDirs(t *testing.T) {
	base := t.TempDir()
	principal := &auth.ViewerPrincipal{
		TenantID: "tenant-a",
		UserID:   "user-phone-1",
		Email:    "phone:13800001111",
	}
	if err := saveProfileSyncDocument(base, principal, "desktop-user", []byte(`{"dimensions":{"preferred_languages":{"value":"Go"}}}`), &profileSyncMeta{
		OwnerUserID:    principal.UserID,
		OwnerUserEmail: principal.Email,
		TenantID:       principal.TenantID,
		Scope:          "desktop-user",
		Revision:       "rev-1",
	}); err != nil {
		t.Fatalf("saveProfileSyncDocument: %v", err)
	}
	userDir := profileUserDir(base, principal)
	if _, err := os.Stat(userDir); err != nil {
		t.Fatalf("expected profile dir to exist before purge: %v", err)
	}

	purger := &UserDataPurger{ProfileSyncDir: base}
	if _, err := purger.PurgeAll(context.Background(), &store.User{
		ID:       "user-phone-1",
		TenantID: "tenant-a",
		Email:    "phone:13800001111",
	}); err != nil {
		t.Fatalf("PurgeAll: %v", err)
	}
	if _, err := os.Stat(userDir); !os.IsNotExist(err) {
		t.Fatalf("phone-only user profile dir survived account deletion: %s (err=%v)", userDir, err)
	}
}

func TestUploadProfileRejectsInvalidDimensionsAndDeletedIfMatch(t *testing.T) {
	st, identity, base := newKnowledgeShareHandlerTestDeps(t)
	_, token := newProfileSyncTestPrincipal(t, st, "alice-r86@example.com")
	put := UploadProfileHandler(identity, base)
	del := DeleteProfileHandler(identity, base)

	// Non-object dimensions must be rejected with 400.
	bad := doKnowledgeShareJSON(t, put, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload": map[string]any{"dimensions": "not-an-object"},
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("non-object dimensions status = %d, want 400 (body=%s)", bad.Code, bad.Body.String())
	}

	// Upload -> Delete -> Push with stale if_match_revision must 409, not resurrect.
	first := doKnowledgeShareJSON(t, put, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload": map[string]any{"dimensions": map[string]any{"preferred_languages": map[string]any{"value": "Go"}}},
	})
	if first.Code != http.StatusOK {
		t.Fatalf("initial upload failed: %d %s", first.Code, first.Body.String())
	}
	var view ProfileSyncView
	if err := json.Unmarshal(first.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode ProfileSyncView: %v", err)
	}
	if view.Revision == "" {
		t.Fatal("missing revision on initial upload")
	}

	deleted := doKnowledgeShareJSON(t, del, http.MethodDelete, "/api/profile?scope=desktop-user", token, nil)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", deleted.Code, deleted.Body.String())
	}

	stale := doKnowledgeShareJSON(t, put, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"if_match_revision": view.Revision,
		"payload":           map[string]any{"dimensions": map[string]any{"preferred_languages": map[string]any{"value": "Rust"}}},
	})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale if_match after delete status = %d, want 409 (body=%s)", stale.Code, stale.Body.String())
	}
}
