package guiapp

// 用户画像：shadow 对照记录的落盘与读回（切 on 前的核对面）。

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileShadowLogPersistsAndReadsBack(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindSuggestion,
		OwnerID: "desktop-user",
		Payload: "本该改这一条建议",
	})

	path := profileShadowLogPath(app)
	if path == "" {
		t.Fatal("shadow log path missing")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("shadow log not written: %v", err)
	}

	records, err := app.ProfileShadowLog(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	if records[0].Kind != user.ShadowKindSuggestion {
		t.Fatalf("kind = %q", records[0].Kind)
	}
	if records[0].Payload != "本该改这一条建议" {
		t.Fatalf("payload = %q", records[0].Payload)
	}
	if records[0].OwnerID != "desktop-user" {
		t.Fatalf("owner = %q", records[0].OwnerID)
	}
	if records[0].At == "" {
		t.Fatal("record has no timestamp")
	}
}

// 读回只给最近的几条：核对面板要的是最新的对照。
func TestProfileShadowLogKeepsTheLastRecords(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	for i := 0; i < 5; i++ {
		user.RecordShadow(user.ShadowEvent{
			Kind:    user.ShadowKindTaskSuggestions,
			Payload: "第 " + string(rune('A'+i)) + " 条",
		})
	}

	records, err := app.ProfileShadowLog(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if !strings.Contains(records[1].Payload, "E") {
		t.Fatalf("last record = %q, want the newest one", records[1].Payload)
	}
}

// 文件有上限：超了留后一半，且留下的每行都是完整的一条。
func TestProfileShadowLogTrimsTheFile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	original := profileShadowLogMaxBytes
	profileShadowLogMaxBytes = 220
	t.Cleanup(func() { profileShadowLogMaxBytes = original })

	for i := 0; i < 12; i++ {
		user.RecordShadow(user.ShadowEvent{
			Kind:    user.ShadowKindPromptProfile,
			Payload: "对照记录 " + strings.Repeat("x", 24) + " " + string(rune('A'+i)),
		})
	}

	path := profileShadowLogPath(app)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > int64(profileShadowLogMaxBytes*2) {
		t.Fatalf("file not trimmed: %d bytes", info.Size())
	}
	records, err := readProfileShadowLog(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatal("trimmed file lost every record")
	}
	for _, record := range records {
		if record.Payload == "" {
			t.Fatalf("half-written record survived: %+v", record)
		}
	}
}

// 并发落盘不丢记录、不写半截：这份记录正是切 on 之前核对用的（§17.1）。
//
// 记录来自好几个 goroutine（对话轮次、开机那张卡、欢迎页）：落盘与裁剪要
// 串行，否则一个 goroutine 正在裁剪文件，另一个刚追加进去的那条就被抹掉。
func TestProfileShadowLogSurvivesConcurrentWriters(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	original := profileShadowLogMaxBytes
	profileShadowLogMaxBytes = 1024
	t.Cleanup(func() { profileShadowLogMaxBytes = original })

	const writers = 40
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			user.RecordShadow(user.ShadowEvent{
				Kind:    user.ShadowKindPromptProfile,
				Payload: fmt.Sprintf("并发记录 %02d", index),
			})
		}(i)
	}
	wg.Wait()

	path := profileShadowLogPath(app)
	records, err := readProfileShadowLog(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatal("concurrent writers lost every record")
	}
	for _, record := range records {
		if record.Payload == "" || record.Kind != user.ShadowKindPromptProfile {
			t.Fatalf("half-written record survived: %+v", record)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > int64(profileShadowLogMaxBytes*2) {
		t.Fatalf("file not trimmed: %d bytes", info.Size())
	}
}

// 没有记录时读回是空的，不是错误。
func TestProfileShadowLogWithoutFileIsEmpty(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	records, err := app.ProfileShadowLog(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %d, want none", len(records))
	}
}

// doctor 要能看到「shadow 跑了多少条」——切 on 的判据靠它。
func TestProfileShadowLogUpdatesTheDoctorCounters(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })

	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindSuggestion,
		Payload: "本该改哪一条",
		At:      time.Now(),
	})

	state := user.CurrentSyncState()
	if state.ShadowEvents != 1 {
		t.Fatalf("shadow events = %d, want 1", state.ShadowEvents)
	}
	if state.ShadowLastKind != user.ShadowKindSuggestion {
		t.Fatalf("last kind = %q", state.ShadowLastKind)
	}
}
