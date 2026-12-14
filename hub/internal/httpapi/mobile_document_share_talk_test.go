package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

func createPublicCompanionShare(t *testing.T, identity *auth.IdentityService, ownerToken string) (string, uint64) {
	t.Helper()
	return createPublicCompanionShareSeed(t, identity, ownerToken, ownerToken)
}

func createPublicCompanionShareSeed(t *testing.T, identity *auth.IdentityService, ownerToken, tokenSeed string) (string, uint64) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("visibility", "public")
	_ = writer.WriteField("days", "0")
	part, err := writer.CreateFormFile("file", "论文.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("%PDF-1.4 shared " + tokenSeed)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/mobile/documents/shares", &buf)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	CompanionDocumentSharesHandler(identity).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	token, _ := created["token"].(string)
	if !companionShareTokenPattern.MatchString(token) {
		t.Fatalf("token = %q", token)
	}
	companionSharePersistWG.Wait()
	companionDocShares.Lock()
	seq := companionDocShares.seq
	companionDocShares.Unlock()
	return token, seq
}

func postCompanionTalk(t *testing.T, identity *auth.IdentityService, token, viewer, id, text string, after int) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "text": text, "after": after})
	req := httptest.NewRequest(http.MethodPost, "/api/mobile/documents/shares/"+token+"/talk", bytes.NewReader(body))
	req.SetPathValue("token", token)
	if viewer != "" {
		req.Header.Set("Authorization", "Bearer "+viewer)
	}
	rec := httptest.NewRecorder()
	CompanionDocumentShareTalkHandler(identity).ServeHTTP(rec, req)
	return rec
}

func readShareIndex(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(companionDocShareStatePath())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCompanionTalkPostLeavesTheShareSequenceAlone(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, seq := createPublicCompanionShare(t, identity, ownerToken)
	before := readShareIndex(t)
	rec := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "这段我有不同看法", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	var posted map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &posted); err != nil {
		t.Fatal(err)
	}
	if posted["talk_revision"].(float64) != 1 || posted["reset"] != false {
		t.Fatalf("posted = %s", rec.Body.String())
	}
	messages := posted["messages"].([]any)
	if len(messages) != 1 || messages[0].(map[string]any)["text"] != "这段我有不同看法" {
		t.Fatalf("messages = %s", rec.Body.String())
	}
	if messages[0].(map[string]any)["author"] != "talk-owner@example.com" {
		t.Fatalf("author = %s", rec.Body.String())
	}
	companionDocShares.Lock()
	afterSeq := companionDocShares.seq
	companionDocShares.Unlock()
	if afterSeq != seq {
		t.Fatalf("seq = %d, want %d", afterSeq, seq)
	}
	if !bytes.Equal(before, readShareIndex(t)) {
		t.Fatal("talk rewrote the share index")
	}
	changes := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/mobile/documents/shares/changes", nil)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	CompanionDocumentShareChangesHandler(identity).ServeHTTP(changes, req)
	if changes.Code != http.StatusOK || !bytes.Contains(changes.Body.Bytes(), []byte(`"talk_revision":1`)) {
		t.Fatalf("changes: %d %s", changes.Code, changes.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(changes.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["seq"].(float64) != float64(seq) {
		t.Fatalf("changes seq = %v", payload["seq"])
	}
	viewReq := httptest.NewRequest(http.MethodGet, "/api/mobile/documents/shares/"+token, nil)
	share, found := companionShareByToken(token)
	if !found {
		t.Fatal("share missing")
	}
	view := companionShareView(share, viewReq)
	raw, _ := json.Marshal(view)
	if !bytes.Contains(raw, []byte(`"talk_revision":1`)) || bytes.Contains(raw, []byte("这段我有不同看法")) {
		t.Fatalf("view = %s", raw)
	}
	other, _ := createPublicCompanionShareSeed(t, identity, ownerToken, "other-room")
	if companionTalkPublished(other) != 0 {
		t.Fatalf("other room = %d", companionTalkPublished(other))
	}
}

func TestCompanionTalkStampIgnoresTalkRevision(t *testing.T) {
	share := map[string]any{"token": "cd_0123456789abcdef0123456789abcdef", "revision": 1, "notes_revision": 2, "marks_revision": 3, "chat_revision": 4}
	withTalk := map[string]any{"token": share["token"], "revision": 1, "notes_revision": 2, "marks_revision": 3, "chat_revision": 4, "talk_revision": 9}
	if companionRemoteShareStampLine(share) != companionRemoteShareStampLine(withTalk) {
		t.Fatalf("stamp moved for talk: %s vs %s", companionRemoteShareStampLine(share), companionRemoteShareStampLine(withTalk))
	}
}

func TestCompanionTalkPublishWaitsForTheRename(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	started := make(chan struct{})
	release := make(chan struct{})
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = func() error {
		if companionTalkPublished(token) != 0 {
			t.Errorf("published before rename")
		}
		close(started)
		<-release
		return nil
	}
	companionTalkRenameHook.mu.Unlock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先别发布", 0)
	}()
	<-started
	if companionTalkPublished(token) != 0 {
		t.Fatal("changes can already see the line")
	}
	replayDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		replayDone <- postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先别发布", 0)
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case rec := <-replayDone:
		t.Fatalf("replay returned before publish: %d %s", rec.Code, rec.Body.String())
	default:
	}
	close(release)
	replay := <-replayDone
	if replay.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	rec := <-done
	if rec.Code != http.StatusOK {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	if companionTalkPublished(token) != 1 {
		t.Fatalf("published = %d", companionTalkPublished(token))
	}
}

func TestCompanionTalkFailedWriteDoesNotConsumeTheGap(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = func() error { return errors.New("disk") }
	companionTalkRenameHook.mu.Unlock()
	failed := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "没写上", 0)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("failed write: %d %s", failed.Code, failed.Body.String())
	}
	if companionTalkPublished(token) != 0 {
		t.Fatalf("published = %d", companionTalkPublished(token))
	}
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = nil
	companionTalkRenameHook.mu.Unlock()
	again := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "没写上", 0)
	if again.Code != http.StatusOK {
		t.Fatalf("retry after a failed write: %d %s", again.Code, again.Body.String())
	}
	if companionTalkPublished(token) != 1 {
		t.Fatalf("published = %d", companionTalkPublished(token))
	}
}

func TestCompanionTalkFailedWriteDoesNotKeepTheGapAfterAnEarlierLine(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先写上", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	now = now.Add(3 * time.Second)
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = func() error { return errors.New("disk") }
	companionTalkRenameHook.mu.Unlock()
	failed := postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "没写上", 0)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("failed write: %d %s", failed.Code, failed.Body.String())
	}
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = nil
	companionTalkRenameHook.mu.Unlock()
	again := postCompanionTalk(t, identity, token, ownerToken, "ct_aaaaaaaaaaaaaaaa", "再写上", 0)
	if again.Code != http.StatusOK {
		t.Fatalf("retry after a failed write: %d %s", again.Code, again.Body.String())
	}
	if !bytes.Contains(again.Body.Bytes(), []byte("先写上")) || !bytes.Contains(again.Body.Bytes(), []byte("再写上")) || bytes.Contains(again.Body.Bytes(), []byte("没写上")) {
		t.Fatalf("body = %s", again.Body.String())
	}
}

func TestCompanionTalkFailedWriteKeepsTheNextLine(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	var ticks atomic.Int64
	base := time.Unix(1_700_000_000, 0).UTC()
	companionTalkNow = func() time.Time {
		return base.Add(time.Duration(ticks.Add(1)) * 3 * time.Second)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = func() error {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			return errors.New("disk")
		}
		return nil
	}
	companionTalkRenameHook.mu.Unlock()
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先写的", 0)
	}()
	<-entered
	secondDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		secondDone <- postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "后写的", 0)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		room := companionTalkRoomFor(token)
		room.mu.Lock()
		queued := len(room.messages)
		room.mu.Unlock()
		if queued >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second line was not queued while the first write was in flight")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	first := <-firstDone
	second := <-secondDone
	if first.Code != http.StatusInternalServerError {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	if second.Code != http.StatusOK {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	if !bytes.Contains(second.Body.Bytes(), []byte("后写的")) || bytes.Contains(second.Body.Bytes(), []byte("先写的")) {
		t.Fatalf("second body = %s", second.Body.String())
	}
	if companionTalkPublished(token) == 0 {
		t.Fatal("next line was dropped with the failed write")
	}
}

func TestCompanionTalkFileDropsTheOldestLineWhenItWouldExceedTheCap(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "第一句", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	path, ok := companionTalkFilePath(token)
	if !ok {
		t.Fatal("talk path")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	companionTalkMaxFile = int(info.Size()) + 64
	now = now.Add(3 * time.Second)
	second := postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "第二句", 0)
	if second.Code != http.StatusOK {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	if bytes.Contains(second.Body.Bytes(), []byte("第一句")) || !bytes.Contains(second.Body.Bytes(), []byte("第二句")) {
		t.Fatalf("second body = %s", second.Body.String())
	}
	now = now.Add(3 * time.Second)
	third := postCompanionTalk(t, identity, token, ownerToken, "ct_aaaaaaaaaaaaaaaa", "第三句", 0)
	if third.Code != http.StatusOK {
		t.Fatalf("third: %d %s", third.Code, third.Body.String())
	}
	if bytes.Contains(third.Body.Bytes(), []byte("第二句")) || !bytes.Contains(third.Body.Bytes(), []byte("第三句")) {
		t.Fatalf("third body = %s", third.Body.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > companionTalkMaxFile {
		t.Fatalf("file is %d bytes, cap %d", len(raw), companionTalkMaxFile)
	}
}

func TestCompanionTalkFileRejectsALineThatCannotFit(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "第一句", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	path, ok := companionTalkFilePath(token)
	if !ok {
		t.Fatal("talk path")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	companionTalkMaxFile = 1
	now = now.Add(3 * time.Second)
	second := postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "第二句", 0)
	if second.Code != http.StatusInternalServerError {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("file changed:\n%s", after)
	}
	if companionTalkPublished(token) != 1 {
		t.Fatalf("published = %d", companionTalkPublished(token))
	}
}

func TestCompanionTalkFailedWriteKeepsTheLineTheCapWouldDrop(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	companionTalkMaxMessages = 1
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "第一句", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	path, ok := companionTalkFilePath(token)
	if !ok {
		t.Fatal("talk path")
	}
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = func() error { return errors.New("disk") }
	companionTalkRenameHook.mu.Unlock()
	now = now.Add(3 * time.Second)
	second := postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "第二句", 0)
	if second.Code != http.StatusInternalServerError {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	companionTalkRenameHook.mu.Lock()
	companionTalkRenameHook.fn = nil
	companionTalkRenameHook.mu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("第一句")) || bytes.Contains(raw, []byte("第二句")) {
		t.Fatalf("file after the failed write: %s", raw)
	}
	if companionTalkPublished(token) != 1 {
		t.Fatalf("published = %d", companionTalkPublished(token))
	}
	req := httptest.NewRequest(http.MethodGet, "/api/mobile/documents/shares/"+token+"/talk?after=0", nil)
	req.SetPathValue("token", token)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	rec := httptest.NewRecorder()
	CompanionDocumentShareTalkHandler(identity).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("第一句")) {
		t.Fatalf("get after failed write: %d %s", rec.Code, rec.Body.String())
	}
	now = now.Add(3 * time.Second)
	third := postCompanionTalk(t, identity, token, ownerToken, "ct_aaaaaaaaaaaaaaaa", "第三句", 0)
	if third.Code != http.StatusOK {
		t.Fatalf("third: %d %s", third.Code, third.Body.String())
	}
	if bytes.Contains(third.Body.Bytes(), []byte("第一句")) || !bytes.Contains(third.Body.Bytes(), []byte("第三句")) {
		t.Fatalf("third body = %s", third.Body.String())
	}
}

func TestCompanionTalkConcurrentPostsBothRemain(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	var ticks atomic.Int64
	companionTalkNow = func() time.Time {
		return time.Unix(1_700_000_000, 0).UTC().Add(time.Duration(ticks.Add(1)) * 3 * time.Second)
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]string, 2)
	wg.Add(2)
	for i, text := range []string{"甲", "乙"} {
		go func(i int, text string) {
			defer wg.Done()
			id := "ct_0123456789abcdef"
			if i == 1 {
				id = "ct_fedcba9876543210"
			}
			rec := postCompanionTalk(t, identity, token, ownerToken, id, text, 0)
			codes[i] = rec.Code
			bodies[i] = rec.Body.String()
		}(i, text)
	}
	wg.Wait()
	if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
		t.Fatalf("codes %d %d bodies %s | %s", codes[0], codes[1], bodies[0], bodies[1])
	}
	got := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "甲", 0)
	var payload map[string]any
	if err := json.Unmarshal(got.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["talk_revision"].(float64) != 2 {
		t.Fatalf("revision = %v", payload["talk_revision"])
	}
	seen := map[string]bool{}
	for _, item := range payload["messages"].([]any) {
		row := item.(map[string]any)
		seen[row["text"].(string)] = true
	}
	if !seen["甲"] || !seen["乙"] {
		t.Fatalf("messages = %s", got.Body.String())
	}
}

func TestCompanionTalkReplayStillReturnsTheLineWhenAfterIsNewer(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	companionTalkNow = func() time.Time { return now }
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先一句", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	now = now.Add(3 * time.Second)
	second := postCompanionTalk(t, identity, token, ownerToken, "ct_fedcba9876543210", "后一句", 0)
	if second.Code != http.StatusOK {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	replay := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "先一句", 2)
	if replay.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	if !bytes.Contains(replay.Body.Bytes(), []byte("先一句")) || !bytes.Contains(replay.Body.Bytes(), []byte("后一句")) {
		t.Fatalf("replay body = %s", replay.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(replay.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["talk_revision"].(float64) != 2 || payload["reset"] == true {
		t.Fatalf("replay = %s", replay.Body.String())
	}
	again := postCompanionTalk(t, identity, token, ownerToken, "ct_aaaaaaaaaaaaaaaa", "太快", 0)
	if again.Code != http.StatusTooManyRequests {
		t.Fatalf("replay consumed the gap: %d %s", again.Code, again.Body.String())
	}
}

func TestCompanionTalkReplayDoesNotAdvanceOrCount(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	base := time.Unix(1_700_000_000, 0).UTC()
	companionTalkNow = func() time.Time { return base }
	first := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "一句", 0)
	if first.Code != http.StatusOK {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	again := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "一句", 0)
	if again.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", again.Code, again.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(again.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["talk_revision"].(float64) != 1 {
		t.Fatalf("replay advanced revision: %s", again.Body.String())
	}
	fast := postCompanionTalk(t, identity, token, ownerToken, "ct_abcdef0123456789", "太快", 0)
	if fast.Code != http.StatusTooManyRequests {
		t.Fatalf("limit: %d %s", fast.Code, fast.Body.String())
	}
	var ticks atomic.Int64
	companionTalkNow = func() time.Time {
		return base.Add(time.Duration(ticks.Add(1)) * 3 * time.Second)
	}
	for i := 0; i < 18; i++ {
		rec := postCompanionTalk(t, identity, token, ownerToken, "ct_"+leftPad(i+16), "m", 0)
		if rec.Code != http.StatusOK {
			t.Fatalf("post %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	replay := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "一句", 0)
	if replay.Code != http.StatusOK {
		t.Fatalf("replay inside the window: %d %s", replay.Code, replay.Body.String())
	}
	var replayed map[string]any
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if replayed["talk_revision"].(float64) != 19 {
		t.Fatalf("replay counted as a new line: %s", replay.Body.String())
	}
	last := postCompanionTalk(t, identity, token, ownerToken, "ct_"+leftPad(200), "末", 0)
	if last.Code != http.StatusOK {
		t.Fatalf("twentieth fresh line: %d %s", last.Code, last.Body.String())
	}
	over := postCompanionTalk(t, identity, token, ownerToken, "ct_"+leftPad(201), "超", 0)
	if over.Code != http.StatusTooManyRequests {
		t.Fatalf("window: %d %s", over.Code, over.Body.String())
	}
}

func TestCompanionTalkRejectsEmptyLongExpiredAndStrangers(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	otherToken, _ := issueViewerToken(t, identity, "talk-other@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	empty := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "   ", 0)
	if empty.Code != http.StatusBadRequest || !bytes.Contains(empty.Body.Bytes(), []byte("请填写内容")) {
		t.Fatalf("empty: %d %s", empty.Code, empty.Body.String())
	}
	long := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", string(bytes.Repeat([]byte("字"), 401)), 0)
	if long.Code != http.StatusBadRequest || !bytes.Contains(long.Body.Bytes(), []byte("内容过长")) {
		t.Fatalf("long: %d %s", long.Code, long.Body.String())
	}
	stranger := postCompanionTalk(t, identity, token, otherToken, "ct_0123456789abcdef", "别人", 0)
	if stranger.Code != http.StatusForbidden {
		t.Fatalf("stranger: %d %s", stranger.Code, stranger.Body.String())
	}
	companionDocShares.Lock()
	share := companionDocShares.items[token]
	share.ExpiresAt = time.Now().UTC().Add(-time.Hour)
	companionDocShares.items[token] = share
	companionDocShares.Unlock()
	expired := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "过期", 0)
	if expired.Code != http.StatusGone {
		t.Fatalf("expired: %d %s", expired.Code, expired.Body.String())
	}
}

func TestCompanionTalkDeleteRemovesTheLog(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	if rec := postCompanionTalk(t, identity, token, ownerToken, "ct_0123456789abcdef", "留下", 0); rec.Code != http.StatusOK {
		t.Fatalf("post: %d %s", rec.Code, rec.Body.String())
	}
	path, _ := companionTalkFilePath(token)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	del := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/mobile/documents/shares/"+token, nil)
	req.SetPathValue("token", token)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	CompanionDocumentShareDeleteHandler(identity).ServeHTTP(del, req)
	if del.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", del.Code, del.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("talk file still there: %v", err)
	}
	again := postCompanionTalk(t, identity, token, ownerToken, "ct_abcdef0123456789", "还想说", 0)
	if again.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d %s", again.Code, again.Body.String())
	}
}

func TestCompanionTalkResetAndOldest(t *testing.T) {
	resetCompanionDocShares(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "talk-owner@example.com")
	token, _ := createPublicCompanionShare(t, identity, ownerToken)
	var ticks atomic.Int64
	companionTalkNow = func() time.Time {
		// Each line starts a fresh window, so the 20-per-10-minutes cap does
		// not stop the tail from rolling past 200.
		return time.Unix(1_700_000_000, 0).UTC().Add(time.Duration(ticks.Add(1)) * 11 * time.Minute)
	}
	for i := 0; i < companionTalkMaxMessages+1; i++ {
		id := "ct_" + leftPad(i)
		rec := postCompanionTalk(t, identity, token, ownerToken, id, "m", 0)
		if rec.Code != http.StatusOK {
			t.Fatalf("post %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/mobile/documents/shares/"+token+"/talk?after=0", nil)
	req.SetPathValue("token", token)
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	rec := httptest.NewRecorder()
	CompanionDocumentShareTalkHandler(identity).ServeHTTP(rec, req)
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if int(payload["oldest_seq"].(float64)) != 2 || len(payload["messages"].([]any)) != companionTalkMaxMessages {
		t.Fatalf("tail = oldest %v len %d", payload["oldest_seq"], len(payload["messages"].([]any)))
	}
	late := httptest.NewRequest(http.MethodGet, "/api/mobile/documents/shares/"+token+"/talk?after=1000", nil)
	late.SetPathValue("token", token)
	late.Header.Set("Authorization", "Bearer "+ownerToken)
	lateRec := httptest.NewRecorder()
	CompanionDocumentShareTalkHandler(identity).ServeHTTP(lateRec, late)
	if err := json.Unmarshal(lateRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["reset"] != true {
		t.Fatalf("reset = %s", lateRec.Body.String())
	}
}

func leftPad(n int) string {
	const alphabet = "0123456789abcdef"
	buf := make([]byte, 16)
	for i := 15; i >= 0; i-- {
		buf[i] = alphabet[n%16]
		n /= 16
	}
	return string(buf)
}
