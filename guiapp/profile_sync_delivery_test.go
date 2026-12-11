package guiapp

// 跨端那条路上的两处「看着在跑、其实没跑成」：
//
// 1. 批量抽取出来的画像只落盘、不上云 —— 批量抽取是「主力」采集路径
//    （沟通方式、办事偏好这些最该跨端的维度），抽出来的东西停在本地，
//    另一台机器看不到。
// 2. 推送期间发生的改动被这次推送的「成功」顺手清掉 —— 清掉了它就再也
//    不会上云，doctor 还会说「没有待推送」（§18.2 的反馈回路）。

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 批量抽出来的画像要排上推送。
func TestProfileBatchFlushSchedulesTheHubSync(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	handler := &IMMessageHandler{app: app}
	ownerID := user.DesktopOwnerID

	collector := handler.getEvidenceCollector(ownerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	// 一条会进批量队列的中文软信号（命中「简短」这个软维度）。
	if !collector.Analyze("以后回答简短点") {
		t.Fatal("分析没有改动画像")
	}

	// 批量抽出来的维度要跟关键词那条不是同一维度：会话上限是每维度一次
	// （单值维度），同一维度上的第二次更新本来就被挡掉了。
	applied, err := handler.flushEvidenceBatch(ownerID, func(text string) (string, error) {
		return "办事偏好: 先跑通", nil
	})
	if err != nil {
		t.Fatalf("flush failed: %v", err)
	}
	if applied == 0 {
		t.Fatal("批量抽取没有落进画像")
	}

	state := app.profileSyncStateFor(ownerID)
	app.profileSyncMu.Lock()
	dirty := state.dirty
	app.profileSyncMu.Unlock()
	if !dirty {
		t.Fatal("批量抽出来的画像没有排上推送 —— 另一台机器看不到")
	}
}

// 推送期间发生的改动不能被这次推送的「成功」顺手清掉。
func TestProfilePushDoesNotSwallowChangesMadeDuringThePush(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	hub := newProfileSyncFakeHub(t, nil)
	gate := make(chan struct{})
	hub.setGate(gate)

	ownerID := user.DesktopOwnerID
	done := make(chan error, 1)
	go func() {
		_, err := app.ProfileSyncPush(ProfileSyncRequest{
			HubURL:   hub.server.URL,
			HubToken: "test-token",
			Scope:    ownerID,
		})
		done <- err
	}()

	// 等这次推送真的进了服务端，再制造一处改动。
	<-hub.started
	app.ScheduleProfileSync(ownerID)
	close(gate)

	if err := <-done; err != nil {
		t.Fatalf("push failed: %v", err)
	}

	state := app.profileSyncStateFor(ownerID)
	app.profileSyncMu.Lock()
	dirty := state.dirty
	app.profileSyncMu.Unlock()
	if !dirty {
		t.Fatal("推送期间发生的改动被这次推送的「成功」清掉了 —— 它再也不会上云，doctor 还会说「没有待推送」")
	}
}
