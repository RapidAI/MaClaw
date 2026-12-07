package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBubaoChatStateRoundtrip(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}

	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "帮我建个贪吃蛇"},
			{ID: 2, Role: "assistant", Text: "好，交给任务去做了。", Report: &BubaoChatReportRow{
				Reason:      "completed",
				ProjectPath: filepath.Join(home, "task"),
				Key:         "run1|completed",
				Name:        "贪吃蛇",
				Conclusion:  "游戏跑起来了。",
				Attachments: []BubaoAttachmentRow{{Name: "snake.py", Path: filepath.Join(home, "task", "snake.py")}},
				Total:       1,
			}},
		},
		Archived: []BubaoChatMessageRow{
			{ID: 3, Role: "user", Text: "更早的问题"},
		},
		SpokenKeys: []string{"run1|completed", "run2|failed"},
		Cleared:    true,
		LastSeq:    3,
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}

	wantPath := filepath.Join(home, ".maclaw", "data", "bubao_chat_state.db")
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("state db not written at %s: %v", wantPath, err)
	}

	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("Messages = %#v", loaded.Messages)
	}
	if loaded.Messages[0].Text != "帮我建个贪吃蛇" || loaded.Messages[0].ID != 1 {
		t.Fatalf("first row = %#v", loaded.Messages[0])
	}
	report := loaded.Messages[1].Report
	if report == nil {
		t.Fatalf("report lost on roundtrip")
	}
	if report.Reason != "completed" || report.Key != "run1|completed" || report.Name != "贪吃蛇" {
		t.Fatalf("report = %#v", report)
	}
	if len(report.Attachments) != 1 || report.Attachments[0].Name != "snake.py" {
		t.Fatalf("attachments = %#v", report.Attachments)
	}
	if len(loaded.Archived) != 1 || loaded.Archived[0].ID != 3 {
		t.Fatalf("Archived = %#v", loaded.Archived)
	}
	if !loaded.Cleared {
		t.Fatalf("Cleared = false, want true")
	}
	if loaded.LastSeq != 3 {
		t.Fatalf("LastSeq = %d, want 3", loaded.LastSeq)
	}
	if len(loaded.SpokenKeys) != 2 || loaded.SpokenKeys[0] != "run1|completed" {
		t.Fatalf("SpokenKeys = %#v", loaded.SpokenKeys)
	}
}

// 一个全新安装读存档不是错误：拿到的是空状态，前端照常从一片空白开始。
func TestBubaoChatStateEmptyDatabaseIsBlankNotError(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	state, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(state.Messages) != 0 || len(state.Archived) != 0 || state.Cleared || state.LastSeq != 0 {
		t.Fatalf("fresh load = %#v", state)
	}
}

// 清屏落盘的是 cleared 标志和说过的键，不是那批气泡。
func TestBubaoChatStateClearPersistsFlagAndKeys(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages:   []BubaoChatMessageRow{{ID: 1, Role: "assistant", Text: "x", Report: &BubaoChatReportRow{Key: "k1"}}},
		SpokenKeys: []string{"k1"},
		LastSeq:    1,
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages:   []BubaoChatMessageRow{},
		SpokenKeys: []string{"k1"},
		Cleared:    true,
		LastSeq:    1,
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() after clear error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 0 || !loaded.Cleared {
		t.Fatalf("clear did not persist: %#v", loaded)
	}
	if len(loaded.SpokenKeys) != 1 || loaded.SpokenKeys[0] != "k1" {
		t.Fatalf("spoken keys lost on clear: %#v", loaded.SpokenKeys)
	}
}

// 封顶在写侧再保一道：超量的行和空角色都不进库。
func TestBubaoChatStateNormalizeEnforcesCaps(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	hot := make([]BubaoChatMessageRow, 0, bubaoChatPersistHotCap+10)
	for i := 0; i < bubaoChatPersistHotCap+10; i++ {
		hot = append(hot, BubaoChatMessageRow{ID: int64(i + 1), Role: "user", Text: "x"})
	}
	archived := make([]BubaoChatMessageRow, 0, bubaoChatPersistArchiveCap+5)
	for i := 0; i < bubaoChatPersistArchiveCap+5; i++ {
		archived = append(archived, BubaoChatMessageRow{ID: int64(i + 1), Role: "assistant", Text: "y"})
	}
	keys := make([]string, 0, bubaoChatPersistSpokenKeysCap+5)
	for i := 0; i < bubaoChatPersistSpokenKeysCap+5; i++ {
		keys = append(keys, "k")
	}
	if err := app.SaveBubaoChatState(BubaoChatState{Messages: hot, Archived: archived, SpokenKeys: keys, LastSeq: 9999}); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != bubaoChatPersistHotCap {
		t.Fatalf("hot rows = %d, want %d", len(loaded.Messages), bubaoChatPersistHotCap)
	}
	if len(loaded.Archived) != bubaoChatPersistArchiveCap {
		t.Fatalf("archived rows = %d, want %d", len(loaded.Archived), bubaoChatPersistArchiveCap)
	}
	if len(loaded.SpokenKeys) != bubaoChatPersistSpokenKeysCap {
		t.Fatalf("keys = %d, want %d", len(loaded.SpokenKeys), bubaoChatPersistSpokenKeysCap)
	}
	// 封顶截断保留的是最近的：热窗口最后一行的 id 是总数那一条。
	if loaded.Messages[len(loaded.Messages)-1].ID != int64(bubaoChatPersistHotCap+10) {
		t.Fatalf("hot tail = %d, want %d", loaded.Messages[len(loaded.Messages)-1].ID, bubaoChatPersistHotCap+10)
	}
	// 空角色和超长角色词不是消息，直接丢。
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{{ID: 1, Role: "  ", Text: "a"}, {ID: 2, Role: "user", Text: "b"}},
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() bad roles error = %v", err)
	}
	loaded, err = app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() bad roles error = %v", err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Text != "b" {
		t.Fatalf("bad roles survived: %#v", loaded.Messages)
	}
}

// 数据目录变更后句柄重开到新路径：老库不动，新库从空白开始。
func TestBubaoChatStateReopensAfterDataDirChange(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{{ID: 7, Role: "user", Text: "旧目录的记录"}},
		LastSeq:  7,
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}

	replacement := filepath.Join(home, "replacement")
	if err := os.MkdirAll(filepath.Join(replacement, ".maclaw", "data"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	bubaoChatStateMu.Lock()
	app.testHomeDir = replacement
	path := app.bubaoChatStateDBPath()
	db, err := app.bubaoChatStateDBLocked()
	if err != nil {
		bubaoChatStateMu.Unlock()
		t.Fatalf("bubaoChatStateDBLocked() after change error = %v", err)
	}
	if db == nil || app.bubaoChatStateDB.path != path {
		bubaoChatStateMu.Unlock()
		t.Fatalf("handle did not reopen at %q", path)
	}
	bubaoChatStateMu.Unlock()
	if path != filepath.Join(replacement, ".maclaw", "data", "bubao_chat_state.db") {
		t.Fatalf("db path = %q", path)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() after change error = %v", err)
	}
	if len(loaded.Messages) != 0 {
		t.Fatalf("new data dir must start blank, got %#v", loaded.Messages)
	}
}

// 不认识的角色不进存档：工作台只画 user 与 assistant 两种气泡。
func TestBubaoChatStateDropsUnknownRoles(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "留"},
			{ID: 2, Role: "system", Text: "不留"},
			{ID: 3, Role: "assistant", Text: "也留"},
		},
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("messages = %#v", loaded.Messages)
	}
	for _, row := range loaded.Messages {
		if row.Role != "user" && row.Role != "assistant" {
			t.Fatalf("an unknown role stayed in the transcript: %#v", row)
		}
	}
}

// 一条失控的长文本不能让存档无限长：整表重写不便宜。
func TestBubaoChatStateTruncatesARunawayBubble(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	huge := strings.Repeat("字", bubaoChatPersistTextMaxRunes*2)
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "assistant", Text: huge, Report: &BubaoChatReportRow{Body: huge}},
		},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 1 {
		t.Fatalf("messages = %#v", loaded.Messages)
	}
	row := loaded.Messages[0]
	if len([]rune(row.Text)) > bubaoChatPersistTextMaxRunes+64 {
		t.Fatalf("the bubble was not cut down: %d runes", len([]rune(row.Text)))
	}
	if !strings.Contains(row.Text, "中间省略") {
		t.Fatalf("the cut does not say so")
	}
	if row.Report == nil || len([]rune(row.Report.Body)) > bubaoChatPersistTextMaxRunes+64 {
		t.Fatalf("the report body was not cut down: %#v", row.Report)
	}
	// 后端不改动调用方的结构。
	if len([]rune(state.Messages[0].Text)) != bubaoChatPersistTextMaxRunes*2 {
		t.Fatalf("the caller's own struct was modified")
	}
}

// nil App 不炸：绑定可以从零值 App 调（与其它布宝绑定同款防护）。
func TestBubaoChatStateNilApp(t *testing.T) {
	if _, err := (*App)(nil).LoadBubaoChatState(); err == nil {
		t.Fatalf("nil App LoadBubaoChatState() = nil error, want error")
	}
	if err := (*App)(nil).SaveBubaoChatState(BubaoChatState{}); err == nil {
		t.Fatalf("nil App SaveBubaoChatState() = nil error, want error")
	}
}
