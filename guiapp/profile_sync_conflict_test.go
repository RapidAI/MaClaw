package guiapp

// 跨端冲突：服务端 revision 变了 → 拉回来合并 → 再推一次（§6 跨端验收）。
//
// 这条链路以前只有「拉回来」没有「再推」：本机的改动永远上不了云，而且
// 过期的 revision 一直带着，下一次推送继续 409 —— 这台机器的画像就此停在
// 上云之前，还没有人看得见。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileSyncFakeHub 是画像同步的一个假 Hub：一份云端文档 + 一个 revision。
//
// revision 按 Hub 的口径算（文档字节的 sha256）—— 客户端不自己算，它只把
// 服务端报的那份存下来、下次推送时带回去。
type profileSyncFakeHub struct {
	server *httptest.Server

	mu           sync.Mutex
	document     []byte
	revision     string
	puts         int
	pulls        int
	conflicts    int
	firstIfMatch string
	lastIfMatch  string
	// gate 卡住每一次 PUT（测试用）：制造「推送期间又发生了改动」那一种现场。
	gate chan struct{}
	// started 在第一次 PUT 到达服务端时关闭（测试用）。
	started     chan struct{}
	startedOnce sync.Once
}

// newProfileSyncFakeHub 起一个假 Hub，云端先存着 document（空 = 还没有）。
func newProfileSyncFakeHub(t *testing.T, document []byte) *profileSyncFakeHub {
	t.Helper()
	hub := &profileSyncFakeHub{document: document, started: make(chan struct{})}
	if len(document) > 0 {
		hub.revision = profileSyncFakeRevision(document)
	}
	hub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/profile":
			hub.handlePut(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/profile":
			hub.handleGet(w)
		case r.Method == http.MethodGet && r.URL.Path == "/api/profile/status":
			hub.handleStatus(w)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(hub.server.Close)
	return hub
}

// setGate 卡住之后的每一次 PUT，直到那个 channel 被关掉。
func (h *profileSyncFakeHub) setGate(gate chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gate = gate
}

func (h *profileSyncFakeHub) handlePut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Payload         json.RawMessage `json:"payload"`
		IfMatchRevision string          `json:"if_match_revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// 闸门：先告诉测试「这次推送到了服务端」，再等它放行。
	h.mu.Lock()
	gate := h.gate
	h.mu.Unlock()
	h.startedOnce.Do(func() { close(h.started) })
	if gate != nil {
		<-gate
	}
	h.mu.Lock()
	h.puts++
	current := h.revision
	ifMatch := strings.TrimSpace(req.IfMatchRevision)
	h.lastIfMatch = ifMatch
	if h.puts == 1 {
		h.firstIfMatch = ifMatch
	}
	// 乐观并发（照 Hub 的规矩）：「*」= 只许创建；带 revision = 必须对上；
	// 空串 = 不检查（老客户端的宽松路径）。
	conflicted := false
	if current != "" {
		switch {
		case ifMatch == "*":
			conflicted = true
		case ifMatch != "" && ifMatch != current:
			conflicted = true
		}
	}
	if conflicted {
		h.conflicts++
		h.mu.Unlock()
		// Hub 的 409 带着当前状态，revision 就在里面。
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    "PROFILE_CONFLICT",
			"message": "cloud profile was updated on another device",
			"status":  map[string]any{"revision": current, "has_document": true},
		})
		return
	}
	h.document = append([]byte(nil), req.Payload...)
	h.revision = profileSyncFakeRevision(h.document)
	revision := h.revision
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"scope":        "desktop-user",
		"has_document": true,
		"revision":     revision,
	})
}

func (h *profileSyncFakeHub) handleGet(w http.ResponseWriter) {
	h.mu.Lock()
	h.pulls++
	doc := append([]byte(nil), h.document...)
	revision := h.revision
	h.mu.Unlock()
	if len(doc) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "PROFILE_NOT_FOUND"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Profile-Revision", revision)
	_, _ = w.Write(doc)
}

func (h *profileSyncFakeHub) handleStatus(w http.ResponseWriter) {
	h.mu.Lock()
	revision := h.revision
	has := len(h.document) > 0
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"scope":        "desktop-user",
		"has_document": has,
		"revision":     revision,
	})
}

// snapshot 读回假 Hub 的当前状态。
func (h *profileSyncFakeHub) snapshot() (document string, revision string, puts int, conflicts int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.document), h.revision, h.puts, h.conflicts
}

// firstPrecondition 读回第一次推送带的先决条件。
func (h *profileSyncFakeHub) firstPrecondition() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.firstIfMatch
}

func profileSyncFakeRevision(document []byte) string {
	sum := sha256.Sum256(document)
	return hex.EncodeToString(sum[:])
}

// profileSyncOtherDeviceDocument 造一份「另一台设备推上去的」云端文档。
//
// 用产品自己的序列化器造（profileSyncDocument），别手写 JSON —— 手写的容易
// 漏掉多值维度的 values 字段，合并时那条取值就悄悄丢了。
func profileSyncOtherDeviceDocument(t *testing.T, app *App) []byte {
	t.Helper()
	other, err := user.NewModelForOwner(app.userModelPath(), "desktop-user-other")
	if err != nil {
		t.Fatalf("other device model: %v", err)
	}
	defer other.Close()
	if err := other.CorrectDimension(user.DimensionPreferredLanguages, "Python"); err != nil {
		t.Fatalf("other device dimension: %v", err)
	}
	document, err := profileSyncDocument(other, user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("other device document: %v", err)
	}
	return document
}

// 跨端冲突：合并之后要重推 —— 只拉不推的话，本机的改动永远上不了云。
func TestProfileSyncConflictMergesThenPushesAgain(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	hub := newProfileSyncFakeHub(t, profileSyncOtherDeviceDocument(t, app))

	// 本机那份：用户亲口确认的沟通方式。
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	// 本机拿着过期的 revision（另一台设备已经推过一份）。
	// profileSyncStateFor 自己加锁：不能在外面再握着一把锁调它。
	state := app.profileSyncStateFor(user.DesktopOwnerID)
	app.profileSyncMu.Lock()
	state.revision = "stale-revision"
	app.profileSyncMu.Unlock()

	status, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push reported %q", status.Error)
	}

	document, revision, puts, conflicts := hub.snapshot()
	if conflicts == 0 {
		t.Fatal("the fake hub never saw a conflict")
	}
	if puts < 2 {
		t.Fatalf("puts = %d, want the conflict to be followed by a re-push", puts)
	}
	// 合并后两份都在：云端那台设备写的 + 本机写的（§6：改不同维度，两个都在）。
	if !strings.Contains(document, "preferred_languages") || !strings.Contains(document, "Python") {
		t.Fatalf("the cloud document lost the cloud side: %s", document)
	}
	if !strings.Contains(document, "communication_style") || !strings.Contains(document, "简短") {
		t.Fatalf("the cloud document lost the local side: %s", document)
	}
	// 本机记的 revision 要换成云端当前那份 —— 否则下一次推送继续 409。
	if got := app.profileSyncRevisionFor(user.DesktopOwnerID); got != revision {
		t.Fatalf("local revision = %q, want %q", got, revision)
	}
}

// 第一次推送（还不知道云端的 revision）不许把云端那份抹掉：拉回来合并再推。
//
// 这台设备刚开机（拉取还没回来）就改了画像，第一次推送带的 revision 是空的 ——
// 以前 Hub 直接让它落盘：另一台设备攒的画像当场没了，而且两边都不知道发生过
// 什么（§4.5：整份 last-write-wins 会让两台机器互相抹掉）。
func TestProfileSyncFirstPushDoesNotWipeTheCloudCopy(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	hub := newProfileSyncFakeHub(t, profileSyncOtherDeviceDocument(t, app))

	// 本机那份：用户亲口确认的沟通方式。
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	// 本机还不知道云端的 revision（第一次推送）。
	status, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push reported %q", status.Error)
	}

	document, _, puts, conflicts := hub.snapshot()
	if conflicts == 0 {
		t.Fatal("the cloud copy was overwritten without a conflict")
	}
	if puts < 2 {
		t.Fatalf("puts = %d, want the conflict to be followed by a re-push", puts)
	}
	// 第一次推送带的是「只许创建」的先决条件（照 virtual_repository_sync
	// 的规矩），不是空串 —— 空串在服务端等于「不检查」，那份推送会直接盖掉
	// 云端那份。
	if got := hub.firstPrecondition(); got != "*" {
		t.Fatalf("the first push carried %q, want the create-only precondition", got)
	}
	// 合并之后两份都在：云端那台设备写的 + 本机写的。
	if !strings.Contains(document, "Python") {
		t.Fatalf("the cloud document lost the cloud side: %s", document)
	}
	if !strings.Contains(document, "简短") {
		t.Fatalf("the cloud document lost the local side: %s", document)
	}
}

// 拉回来之后 revision 要换成云端当前那份：不换，下一次推送又是 409。
func TestProfileSyncPullRefreshesRevision(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	hub := newProfileSyncFakeHub(t, profileSyncOtherDeviceDocument(t, app))

	state := app.profileSyncStateFor(user.DesktopOwnerID)
	app.profileSyncMu.Lock()
	state.revision = "stale-revision"
	app.profileSyncMu.Unlock()

	if _, err := app.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("pull failed: %v", err)
	}
	_, revision, _, _ := hub.snapshot()
	if got := app.profileSyncRevisionFor(user.DesktopOwnerID); got != revision {
		t.Fatalf("revision after pull = %q, want %q", got, revision)
	}

	// 带着新的 revision 推送：不该再有冲突。
	status, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push reported %q", status.Error)
	}
	_, _, _, conflicts := hub.snapshot()
	if conflicts != 0 {
		t.Fatalf("conflicts = %d, want the refreshed revision to settle the push", conflicts)
	}
}
