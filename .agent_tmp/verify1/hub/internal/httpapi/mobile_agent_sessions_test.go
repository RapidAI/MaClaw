package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// House harness for the assistant session store: a fresh Mobile state
// database per test plus a real viewer token.

func mobileAgentSessionTestState(t *testing.T) {
	t.Helper()
	resetMobilePurgeState(t)
	t.Cleanup(mobileResetKnowledgePurgeStateForTest)
	setMobileStatePathForTest(t, filepath.Join(t.TempDir(), "mobile", "state.json"))
}

func mobileAgentSessionTestViewer(t *testing.T, email string) (*auth.IdentityService, string, *auth.ViewerPrincipal) {
	t.Helper()
	identity, _, _ := newHTTPAPITestServices(t)
	token, _ := issueViewerToken(t, identity, email)
	principal, err := identity.AuthenticateViewer(context.Background(), token)
	if err != nil {
		t.Fatalf("authenticate viewer: %v", err)
	}
	if principal == nil || principal.UserID == "" {
		t.Fatalf("viewer principal is empty: %#v", principal)
	}
	return identity, token, principal
}

func mobileAgentSessionDo(
	t *testing.T,
	handler http.HandlerFunc,
	method, path, token, body string,
	pathValues map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range pathValues {
		req.SetPathValue(key, value)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

type mobileAgentSessionTestList struct {
	Sessions        []map[string]any `json:"sessions"`
	Count           int              `json:"count"`
	ActiveSessionID string           `json:"active_session_id"`
}

type mobileAgentSessionTestMessages struct {
	Messages []map[string]any `json:"messages"`
	Count    int              `json:"count"`
	HasMore  bool             `json:"has_more"`
}

func mobileAgentSessionTestDecode(t *testing.T, rec *httptest.ResponseRecorder, out any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
}

func mobileAgentSessionTestErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]any
	mobileAgentSessionTestDecode(t, rec, &body)
	code, _ := body["code"].(string)
	return code
}

func mobileAgentSessionTestCreate(t *testing.T, identity *auth.IdentityService, token, title string) map[string]any {
	t.Helper()
	body := "{}"
	if title != "" {
		raw, err := json.Marshal(map[string]string{"title": title})
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
	}
	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodPost, "/api/mobile/agent/sessions", token, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create session status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Session map[string]any `json:"session"`
	}
	mobileAgentSessionTestDecode(t, rec, &created)
	if created.Session == nil {
		t.Fatalf("create session returned no session: %s", rec.Body.String())
	}
	return created.Session
}

func TestMobileAgentSessionMainIsCreatedOnFirstListAndProtected(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "mobile-session-main@example.com")

	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 1 || len(list.Sessions) != 1 {
		t.Fatalf("sessions=%#v count=%d, want exactly one main session", list.Sessions, list.Count)
	}
	main := list.Sessions[0]
	if main["id"] != mobileAgentSessionMainID {
		t.Fatalf("main session id=%#v", main["id"])
	}
	if main["is_main"] != true {
		t.Fatalf("main session is_main=%#v", main["is_main"])
	}
	if main["title"] != mobileAgentSessionDefaultTitle {
		t.Fatalf("main session title=%#v want %q", main["title"], mobileAgentSessionDefaultTitle)
	}
	if main["message_count"].(float64) != 0 || main["active_tasks"].(float64) != 0 {
		t.Fatalf("fresh main session counters=%#v", main)
	}
	if list.ActiveSessionID != mobileAgentSessionMainID {
		t.Fatalf("active_session_id=%#v", list.ActiveSessionID)
	}

	// A second list must not create a second main session.
	rec = mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 1 {
		t.Fatalf("second list count=%d want 1", list.Count)
	}

	// The main session can be renamed but never deleted.
	rec = mobileAgentSessionDo(t, MobileAgentSessionHandler(identity), http.MethodDelete,
		"/api/mobile/agent/sessions/main", token, "", map[string]string{"sessionId": mobileAgentSessionMainID})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete main status=%d body=%s", rec.Code, rec.Body.String())
	}
	if code := mobileAgentSessionTestErrorCode(t, rec); code != "MAIN_SESSION_PROTECTED" {
		t.Fatalf("delete main code=%q", code)
	}
}

func TestMobileAgentSessionCreateRenamePinAndListOrder(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "mobile-session-order@example.com")

	// The client lists first: that creates the main session.
	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial list status=%d body=%s", rec.Code, rec.Body.String())
	}

	first := mobileAgentSessionTestCreate(t, identity, token, "周报")
	time.Sleep(2 * time.Millisecond)
	second := mobileAgentSessionTestCreate(t, identity, token, "会议纪要")
	firstID, _ := first["id"].(string)
	secondID, _ := second["id"].(string)
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("session ids=%q %q", firstID, secondID)
	}
	if first["title"] != "周报" {
		t.Fatalf("created title=%#v", first["title"])
	}
	if first["is_main"] != false || first["pinned"] != false {
		t.Fatalf("created session flags=%#v", first)
	}

	// Rename and pin the older session.
	rec = mobileAgentSessionDo(t, MobileAgentSessionHandler(identity), http.MethodPatch,
		"/api/mobile/agent/sessions/"+firstID, token, `{"title":"周报（归档）","pinned":true}`,
		map[string]string{"sessionId": firstID})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Session map[string]any `json:"session"`
	}
	mobileAgentSessionTestDecode(t, rec, &patched)
	if patched.Session["title"] != "周报（归档）" || patched.Session["pinned"] != true {
		t.Fatalf("patched session=%#v", patched.Session)
	}

	// Pinned first, then by updated_at descending: the renamed session was
	// touched last, so it leads the unpinned ones.
	rec = mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 3 {
		t.Fatalf("count=%d want 3 (main + 2)", list.Count)
	}
	order := make([]string, 0, len(list.Sessions))
	for _, session := range list.Sessions {
		id, _ := session["id"].(string)
		order = append(order, id)
	}
	if order[0] != firstID {
		t.Fatalf("session order=%#v want the pinned session first", order)
	}
	if order[1] != secondID || order[2] != mobileAgentSessionMainID {
		t.Fatalf("session order=%#v want newest updated_at first", order)
	}
	if list.Sessions[0]["pinned"] != true {
		t.Fatalf("first session is not pinned: %#v", list.Sessions[0])
	}
}

func TestMobileAgentSessionRecordsTurnAndDerivesTitle(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, principal := mobileAgentSessionTestViewer(t, "mobile-session-turn@example.com")

	mobileRecordSessionTurn(
		principal.TenantID, principal.UserID, "",
		"本周有哪些风险？",
		"共有三项风险。",
		[]map[string]string{{"title": "公告", "url": "https://example.test/a", "snippet": "片段"}},
	)

	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 1 {
		t.Fatalf("count=%d want 1 (the turn created the main session)", list.Count)
	}
	main := list.Sessions[0]
	if main["id"] != mobileAgentSessionMainID {
		t.Fatalf("turn landed in session %#v, want the main session", main["id"])
	}
	if main["title"] != "本周有哪些风险？" {
		t.Fatalf("title=%#v want the first question", main["title"])
	}
	if main["message_count"].(float64) != 2 {
		t.Fatalf("message_count=%#v want 2", main["message_count"])
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity), http.MethodGet,
		"/api/mobile/agent/sessions/main/messages", token, "", map[string]string{"sessionId": mobileAgentSessionMainID})
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", rec.Code, rec.Body.String())
	}
	var messages mobileAgentSessionTestMessages
	mobileAgentSessionTestDecode(t, rec, &messages)
	if messages.Count != 2 || messages.HasMore {
		t.Fatalf("messages=%#v", messages)
	}
	user := messages.Messages[0]
	if user["role"] != "user" || user["text"] != "本周有哪些风险？" || user["session_id"] != mobileAgentSessionMainID {
		t.Fatalf("user message=%#v", user)
	}
	if id, _ := user["id"].(string); !strings.HasPrefix(id, "mobmsg_") {
		t.Fatalf("message id=%q", id)
	}
	assistant := messages.Messages[1]
	if assistant["role"] != "assistant" || assistant["text"] != "共有三项风险。" {
		t.Fatalf("assistant message=%#v", assistant)
	}
	sources, ok := assistant["sources"].([]any)
	if !ok || len(sources) != 1 {
		t.Fatalf("assistant sources=%#v", assistant["sources"])
	}
	source, _ := sources[0].(map[string]any)
	if source["url"] != "https://example.test/a" {
		t.Fatalf("source=%#v", source)
	}
}

func TestMobileAgentSessionMessagesPagination(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, principal := mobileAgentSessionTestViewer(t, "mobile-session-page@example.com")

	mobileRecordSessionTurn(principal.TenantID, principal.UserID, mobileAgentSessionMainID, "第一问", "第一答", nil)
	time.Sleep(5 * time.Millisecond)
	cutoff := time.Now().UTC()
	time.Sleep(2 * time.Millisecond)
	mobileRecordSessionTurn(principal.TenantID, principal.UserID, mobileAgentSessionMainID, "第二问", "第二答", nil)

	// The newest page holds the second turn only.
	rec := mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity), http.MethodGet,
		"/api/mobile/agent/sessions/main/messages?limit=2", token, "", map[string]string{"sessionId": mobileAgentSessionMainID})
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", rec.Code, rec.Body.String())
	}
	var page mobileAgentSessionTestMessages
	mobileAgentSessionTestDecode(t, rec, &page)
	if page.Count != 2 || !page.HasMore {
		t.Fatalf("page=%#v want 2 messages and has_more", page)
	}
	if page.Messages[0]["text"] != "第二问" || page.Messages[1]["text"] != "第二答" {
		t.Fatalf("page order=%#v", page.Messages)
	}

	// before is exclusive: only strictly older messages are returned.
	rec = mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity), http.MethodGet,
		"/api/mobile/agent/sessions/main/messages?limit=2&before="+cutoff.Format(time.RFC3339Nano),
		token, "", map[string]string{"sessionId": mobileAgentSessionMainID})
	if rec.Code != http.StatusOK {
		t.Fatalf("older page status=%d body=%s", rec.Code, rec.Body.String())
	}
	var older mobileAgentSessionTestMessages
	mobileAgentSessionTestDecode(t, rec, &older)
	if older.Count != 2 || older.HasMore {
		t.Fatalf("older page=%#v", older)
	}
	if older.Messages[0]["text"] != "第一问" || older.Messages[1]["text"] != "第一答" {
		t.Fatalf("older page order=%#v", older.Messages)
	}
}

func TestMobileAgentSessionDeleteRemovesMessages(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, principal := mobileAgentSessionTestViewer(t, "mobile-session-delete@example.com")

	session := mobileAgentSessionTestCreate(t, identity, token, "待删除")
	sessionID, _ := session["id"].(string)
	mobileRecordSessionTurn(principal.TenantID, principal.UserID, sessionID, "问题", "答案", nil)

	rec := mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity), http.MethodGet,
		"/api/mobile/agent/sessions/"+sessionID+"/messages", token, "", map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionHandler(identity), http.MethodDelete,
		"/api/mobile/agent/sessions/"+sessionID, token, "", map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var deleted map[string]any
	mobileAgentSessionTestDecode(t, rec, &deleted)
	if deleted["deleted"] != true {
		t.Fatalf("delete body=%#v", deleted)
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity), http.MethodGet,
		"/api/mobile/agent/sessions/"+sessionID+"/messages", token, "", map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("messages after delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if code := mobileAgentSessionTestErrorCode(t, rec); code != mobileAgentSessionNotFoundCode {
		t.Fatalf("messages after delete code=%q", code)
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	for _, item := range list.Sessions {
		if id, _ := item["id"].(string); id == sessionID {
			t.Fatalf("deleted session still listed: %#v", item)
		}
	}

	// The messages are gone from the store as well.
	db, err := mobileAgentSessionStore()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM mobile_agent_messages WHERE tenant_id=? AND owner_id=? AND session_id=?`,
		mobileMeetingRecordingTenantID(principal.TenantID), principal.UserID, sessionID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleted session kept %d messages", count)
	}
}

func TestMobileAgentSessionOtherOwnerCannotReachForeignSession(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "mobile-session-owner-a@example.com")
	otherIdentity, otherToken, _ := mobileAgentSessionTestViewer(t, "mobile-session-owner-b@example.com")

	session := mobileAgentSessionTestCreate(t, identity, token, "私有会话")
	sessionID, _ := session["id"].(string)

	// The other owner only sees its own main session.
	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(otherIdentity), http.MethodGet, "/api/mobile/agent/sessions", otherToken, "", nil)
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 1 {
		t.Fatalf("other owner list count=%d want 1", list.Count)
	}
	if id, _ := list.Sessions[0]["id"].(string); id != mobileAgentSessionMainID {
		t.Fatalf("other owner sees session %#v", list.Sessions[0])
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(otherIdentity), http.MethodGet,
		"/api/mobile/agent/sessions/"+sessionID+"/messages", otherToken, "", map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign messages status=%d body=%s", rec.Code, rec.Body.String())
	}
	if code := mobileAgentSessionTestErrorCode(t, rec); code != mobileAgentSessionNotFoundCode {
		t.Fatalf("foreign messages code=%q", code)
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionHandler(otherIdentity), http.MethodDelete,
		"/api/mobile/agent/sessions/"+sessionID, otherToken, "", map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign delete status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = mobileAgentSessionDo(t, MobileAgentSessionHandler(otherIdentity), http.MethodPatch,
		"/api/mobile/agent/sessions/"+sessionID, otherToken, `{"title":"劫持"}`,
		map[string]string{"sessionId": sessionID})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign patch status=%d body=%s", rec.Code, rec.Body.String())
	}

	// The owner keeps its session.
	rec = mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	mobileAgentSessionTestDecode(t, rec, &list)
	found := false
	for _, item := range list.Sessions {
		if id, _ := item["id"].(string); id == sessionID {
			found = true
			if item["title"] != "私有会话" {
				t.Fatalf("session was renamed by another owner: %#v", item)
			}
		}
	}
	if !found {
		t.Fatalf("owner lost its session: %#v", list.Sessions)
	}
}

func TestMobileAgentSessionPurgeDeletesOwnerRows(t *testing.T) {
	mobileAgentSessionTestState(t)
	_, _, principal := mobileAgentSessionTestViewer(t, "mobile-session-purge@example.com")

	mobileRecordSessionTurn(principal.TenantID, principal.UserID, mobileAgentSessionMainID, "问题", "答案", nil)
	db, err := mobileAgentSessionStore()
	if err != nil {
		t.Fatal(err)
	}
	count := func(table string) int {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM `+table+` WHERE tenant_id=? AND owner_id=?`,
			mobileMeetingRecordingTenantID(principal.TenantID), principal.UserID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("mobile_agent_sessions") == 0 || count("mobile_agent_messages") == 0 {
		t.Fatalf("session rows missing before purge: %d/%d",
			count("mobile_agent_sessions"), count("mobile_agent_messages"))
	}

	// The durable owner purge empties the session tables as well.
	mobilePersistPurgeLocked(principal.TenantID, map[string]struct{}{principal.UserID: {}})

	if got := count("mobile_agent_sessions"); got != 0 {
		t.Fatalf("purge kept %d session rows", got)
	}
	if got := count("mobile_agent_messages"); got != 0 {
		t.Fatalf("purge kept %d message rows", got)
	}
}

func TestMobileAgentSessionTurnWithoutSessionIDLandsInMain(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, principal := mobileAgentSessionTestViewer(t, "mobile-session-default@example.com")

	mobileRecordSessionTurn(principal.TenantID, principal.UserID, "", "没有会话号的问题", "没有会话号的答案", nil)

	rec := mobileAgentSessionDo(t, MobileAgentSessionsHandler(identity), http.MethodGet, "/api/mobile/agent/sessions", token, "", nil)
	var list mobileAgentSessionTestList
	mobileAgentSessionTestDecode(t, rec, &list)
	if list.Count != 1 {
		t.Fatalf("count=%d want 1 (a turn without session id must not create a session)", list.Count)
	}
	main := list.Sessions[0]
	if id, _ := main["id"].(string); id != mobileAgentSessionMainID {
		t.Fatalf("session id=%#v want %q", main["id"], mobileAgentSessionMainID)
	}
	if main["title"] != "没有会话号的问题" {
		t.Fatalf("title=%#v", main["title"])
	}
	if main["message_count"].(float64) != 2 {
		t.Fatalf("message_count=%#v want 2", main["message_count"])
	}
}
