package guiapp

// 复查轮三：shadow 对照记录这一层（切 on 的核对面）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 注入类记录**每轮**都写一条：同一份画像，每轮注入的内容一模一样（布宝
// 通道与 MBot 通道还交替着写）。不收的话，核对面板上 50 条里 48 条是同一
// 句话 —— 真正要看的「本该改哪条建议」被挤出去，§17.1 的「逐条看过」就
// 做不下去。
//
// 收的是**读法**，不是文件：文件里一条不少（那是「shadow 跑了多久」的证据）。
func TestProfileShadowLogCollapsesRepeatedRecords(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	for i := 0; i < 6; i++ {
		user.RecordShadow(user.ShadowEvent{
			Kind:    user.ShadowKindPromptProfile,
			Payload: "同一段画像",
		})
	}
	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindSuggestion,
		Payload: "本该改哪一条",
	})

	records, err := app.ProfileShadowLog(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (the repeated one collapses)", len(records))
	}
	var repeated ProfileShadowRecord
	for _, record := range records {
		if record.Kind == user.ShadowKindPromptProfile {
			repeated = record
		}
	}
	if repeated.Count != 6 {
		t.Fatalf("count = %d, want 6", repeated.Count)
	}
	if repeated.FirstAt == "" || repeated.At == "" {
		t.Fatalf("collapsed record lost its time range: %+v", repeated)
	}
	// 文件里一条不少：doctor 的计数是「shadow 跑了多久」的判据。
	if state := user.CurrentSyncState(); state.ShadowEvents != 7 {
		t.Fatalf("shadow events = %d, want 7", state.ShadowEvents)
	}
}

// 内容不同的记录不许被收成一条：那是两件事。
func TestProfileShadowLogKeepsDifferentRecordsApart(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	user.RecordShadow(user.ShadowEvent{Kind: user.ShadowKindSuggestion, Payload: "第一条"})
	user.RecordShadow(user.ShadowEvent{Kind: user.ShadowKindSuggestion, Payload: "第二条"})
	user.RecordShadow(user.ShadowEvent{Kind: user.ShadowKindTaskSuggestions, Payload: "第一条"})

	records, err := app.ProfileShadowLog(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("records = %d, want 3", len(records))
	}
	for _, record := range records {
		if record.Count != 1 {
			t.Fatalf("different records collapsed: %+v", record)
		}
	}
}

// 两个偏好通道各记各的：注入的是同一份画像，但**去处不同** —— 核对面上
// 要分得开哪一路会带上画像。
func TestProfileShadowSeparatesTheTwoPreferenceChannels(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "以后回答简短点", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if got := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindPreferenceOverlay, 600); got != "" {
		t.Fatalf("shadow mode injected the human layer: %q", got)
	}
	if got := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindDesktopBot, 300); got != "" {
		t.Fatalf("shadow mode injected the human layer: %q", got)
	}
	if _, ok := user.LastShadowEvent(user.ShadowKindPreferenceOverlay); !ok {
		t.Fatal("the 布宝 preference channel recorded nothing")
	}
	if _, ok := user.LastShadowEvent(user.ShadowKindDesktopBot); !ok {
		t.Fatal("the MBot channel recorded nothing")
	}
}

// 合并后的候选也要进对照记录：机层那条与人层那条落在同一件事上时会并成
// 一条，并完那条的来路仍是机层 —— 按来路判就会漏掉它，而它恰恰是画像
// 真正改变了的那一条。
func TestProfileShadowSuggestionIncludesMergedCandidates(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profile := stage4Profile()
	facts := bubaoProfileHumanFacts{Goals: []string{"报表工具"}}
	pool := bubaoProfileRecallCandidates(profile, facts, "")
	app.bubaoProfileRecordShadowSuggestion(pool)

	event, ok := user.LastShadowEvent(user.ShadowKindSuggestion)
	if !ok {
		t.Fatal("no shadow suggestion record")
	}
	if !strings.Contains(event.Payload, "报表工具") {
		t.Fatalf("payload = %q, want the merged candidate", event.Payload)
	}
}
