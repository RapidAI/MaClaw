package guiapp

// 拉回来合并之后，本机与云端还差着的那部分没人负责推上去。

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 合并赢下的本机那条结论要跟着推上去。
//
// 拉回来只是把**云端**那份收进本机：本机赢下的结论、多值并集出来的那几条、
// 用户在本机删掉的那一条，仍然只在本地 —— 合并不会把它们送上去。
// 不补一次推送的话那部分永远停在本地：拉取看着成功了，两边其实不一致
// （§4.4「本地画像有更新 → 推一次」）。
func TestProfilePullPushesBackWhatTheMergeKeptLocal(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	ownerID := user.DesktopOwnerID
	model := app.userModelForOwner(ownerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 本机这条：置信度 0.5（UpdateDimension 首条取值从 0.5 起步）。
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "本机推断", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatal(err)
	}

	// 云端那份：同一维度，值不同、置信度更低 → 合并时**本机赢**（§4.5）。
	document := profileSyncCloudDocument(t, app, user.DimensionCommunicationStyle, "详细", 0.2)
	hub := newProfileSyncFakeHub(t, document)

	if _, err := app.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    ownerID,
	}); err != nil {
		t.Fatalf("pull failed: %v", err)
	}

	// 合并之后本机仍然是本机那条 → 与云端不一致 → 那部分必须被推上去。
	after, ok := model.DimensionSnapshot(user.DimensionCommunicationStyle)
	if !ok {
		t.Fatal("dimension snapshot missing")
	}
	if got := after.DisplayValue(); got != "简短" {
		t.Fatalf("the local value did not win the merge: %q", got)
	}

	state := app.profileSyncStateFor(ownerID)
	app.profileSyncMu.Lock()
	pending := state.pending
	dirty := state.dirty
	app.profileSyncMu.Unlock()
	if !pending {
		t.Fatal("拉回来合并之后本机与云端不一致，却没有排推送 —— 那部分改动永远停在本地")
	}
	if !dirty {
		t.Fatal("拉回来合并之后，「本机有改动还没上云」这条记账没有重算")
	}
}

// 两边本来就是同一份：合并之后没有差异 → 不该排推送。
//
// 这一条是上一条的护栏：补推不能变成「每 30 分钟一次的无谓往返」。
func TestProfilePullDoesNotPushWhenTheMergeConverged(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	ownerID := user.DesktopOwnerID
	model := app.userModelForOwner(ownerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "本机推断", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatal(err)
	}

	document := profileSyncCloudDocument(t, app, user.DimensionCommunicationStyle, "简短", 0.5)
	hub := newProfileSyncFakeHub(t, document)

	if _, err := app.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    ownerID,
	}); err != nil {
		t.Fatalf("pull failed: %v", err)
	}

	state := app.profileSyncStateFor(ownerID)
	app.profileSyncMu.Lock()
	pending := state.pending
	app.profileSyncMu.Unlock()
	if pending {
		t.Fatal("两边本来就一致，却排了一次推送 —— 每 30 分钟一次的无谓往返")
	}
}

// 冲突链里已经要重推一次了：拉取那一步不该再多排一次推送。
func TestProfileSyncConflictDoesNotQueueASecondPush(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	ownerID := user.DesktopOwnerID
	// 云端那份：同一维度，值不同、置信度更低 → 合并时**本机赢**（§4.5）
	// → 合并之后本机与云端不一致 → 补推那条路本来会被触发。
	document := profileSyncCloudDocument(t, app, user.DimensionCommunicationStyle, "详细", 0.2)
	hub := newProfileSyncFakeHub(t, document)

	model := app.userModelForOwner(ownerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "本机推断", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	// 本机拿着过期的 revision → 服务端回 409 → 拉回来合并 → 再推一次。
	state := app.profileSyncStateFor(ownerID)
	app.profileSyncMu.Lock()
	state.revision = "stale-revision"
	app.profileSyncMu.Unlock()

	if _, err := app.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    ownerID,
	}); err != nil {
		t.Fatalf("push failed: %v", err)
	}

	app.profileSyncMu.Lock()
	pending := state.pending
	app.profileSyncMu.Unlock()
	if pending {
		t.Fatal("冲突链里已经要重推一次了：拉取那一步又多排了一次推送")
	}
}

// profileSyncCloudDocument 造一份「云端那份」。
//
// 用产品的序列化器造（profileSyncDocument），别手写 JSON —— 手写的容易
// 漏掉多值维度的 values 字段，合并时那条取值就悄悄丢了。置信度按给的写：
// UpdateDimension 首条取值从 0.5 起步，要更低的得自己改。
func profileSyncCloudDocument(t *testing.T, app *App, dimension, value string, confidence float64) []byte {
	t.Helper()
	other, err := user.NewModelForOwner(app.userModelPath(), "desktop-user-cloud")
	if err != nil {
		t.Fatalf("cloud model: %v", err)
	}
	defer other.Close()
	if err := other.UpdateDimension(dimension, value, user.Evidence{
		Observation: "cloud", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatalf("cloud dimension: %v", err)
	}
	snapshot, ok := other.DimensionSnapshot(dimension)
	if !ok {
		t.Fatalf("cloud dimension snapshot missing")
	}
	snapshot.Confidence = confidence
	if err := other.SetDimension(dimension, snapshot); err != nil {
		t.Fatalf("cloud set dimension: %v", err)
	}
	document, err := profileSyncDocument(other, user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("cloud document: %v", err)
	}
	return document
}
