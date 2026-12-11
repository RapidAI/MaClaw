package httpapi

// revision 说的是**内容**是哪一版，不是正文是哪一份（§4.2）。
//
// 正文里带着「这份是几点生成的」（updated_at）：客户端每次推送都带上新的
// 时间戳，于是同一份画像每次推送算出来的 revision 都不一样 —— 「云端已经
// 是这份文档」那条分支就永远进不去（两份内容一样的文档被判成冲突，客户端
// 白跑一趟「拉回来合并再推」，而重推只给一次机会）。

import (
	"encoding/json"
	"net/http"
	"testing"
)

// 两份内容一样的画像（只有时间戳不同）要认成同一份：不是冲突。
func TestUploadProfileSameContentWithAFreshTimestampIsNotAConflict(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	_, token := newProfileSyncTestPrincipal(t, st, "profile-revision@example.com")
	handler := UploadProfileHandler(identity, baseDir)

	first := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"communication_style":{"value":"简短"}},"updated_at":"2026-12-11T00:00:00Z"}`),
		"if_match_revision": profileSyncCreateOnlyRevision,
	})
	if first.Code != http.StatusOK {
		t.Fatalf("first push = %d: %s", first.Code, first.Body.String())
	}
	var view ProfileSyncView
	if err := json.Unmarshal(first.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Revision == "" {
		t.Fatal("the push returned no revision")
	}

	// 同一份内容，只是时间戳换了 —— 还是同一份。
	again := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"communication_style":{"value":"简短"}},"updated_at":"2026-12-11T09:00:00Z"}`),
		"if_match_revision": profileSyncCreateOnlyRevision,
	})
	if again.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: 内容一样的两份画像不该判成冲突", again.Code)
	}
	var second ProfileSyncView
	if err := json.Unmarshal(again.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Revision != view.Revision {
		t.Fatalf("revision = %q, want %q: revision 说的是内容是哪一版，不是正文是哪一份", second.Revision, view.Revision)
	}
}
