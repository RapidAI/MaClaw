package guiapp

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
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

// 增量保存后，缩掉的尾部和改回普通气泡的行不能留下旧数据。
func TestBubaoChatStateSaveReplacesShrunkRows(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "one"},
			{ID: 2, Role: "assistant", Text: "two", Report: &BubaoChatReportRow{Key: "k2"}},
			{ID: 3, Role: "user", Text: "three"},
		},
		Archived: []BubaoChatMessageRow{
			{ID: 4, Role: "assistant", Text: "arch-1"},
			{ID: 5, Role: "assistant", Text: "arch-2"},
		},
	}); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "one"},
			{ID: 2, Role: "assistant", Text: "two edited"},
		},
		Archived: []BubaoChatMessageRow{
			{ID: 4, Role: "assistant", Text: "arch-1"},
		},
	}); err != nil {
		t.Fatalf("second save: %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState: %v", err)
	}
	if len(loaded.Messages) != 2 || loaded.Messages[1].Text != "two edited" {
		t.Fatalf("updated messages = %#v", loaded.Messages)
	}
	if loaded.Messages[1].Report != nil {
		t.Fatalf("stale report survived update: %#v", loaded.Messages[1].Report)
	}
	if len(loaded.Archived) != 1 || loaded.Archived[0].ID != 4 {
		t.Fatalf("stale archived row survived shrink: %#v", loaded.Archived)
	}
}

// taskKey 要活过重启：分道靠它，存不住就等于每次重启都回到一条大杂烩。
func TestBubaoChatStateKeepsTheTaskKey(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "安排周报", TaskKey: "d:/work/tasks/made"},
			{ID: 2, Role: "assistant", Text: "好。", TaskKey: "d:/work/tasks/made"},
			{ID: 3, Role: "user", Text: "今天天气怎么样"},
		},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 3 {
		t.Fatalf("Messages = %#v", loaded.Messages)
	}
	if loaded.Messages[0].TaskKey != "d:/work/tasks/made" {
		t.Fatalf("task key lost on roundtrip: %#v", loaded.Messages[0])
	}
	// 全局的话没有键：空就是空，别给它编一个。
	if loaded.Messages[2].TaskKey != "" {
		t.Fatalf("global line grew a task key: %#v", loaded.Messages[2])
	}
}

// 老库没有 task_key 列：读回来不能报错，不补这一句老存档就白屏。
func TestBubaoChatStateMigratesAnOlderDatabase(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	dbPath := filepath.Join(home, ".maclaw", "data", "bubao_chat_state.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// 造一个老库：表在，但没有 task_key 列。
	legacy := `CREATE TABLE IF NOT EXISTS bubao_chat_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bubao_chat_messages (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    report_json TEXT,
    PRIMARY KEY(location, position)
);
INSERT INTO bubao_chat_messages(location, position, message_id, role, content)
VALUES(0, 0, 1, 'user', '老库里的老话');
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("legacy db setup: %v", err)
	}

	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 1 || loaded.Messages[0].Text != "老库里的老话" {
		t.Fatalf("legacy transcript = %#v", loaded.Messages)
	}
	if loaded.Messages[0].TaskKey != "" {
		t.Fatalf("legacy row grew a task key: %#v", loaded.Messages[0])
	}
	// 迁移后能继续写：列补上了。
	if err := app.SaveBubaoChatState(BubaoChatState{
		Messages: []BubaoChatMessageRow{{ID: 2, Role: "user", Text: "新的一句", TaskKey: "d:/work/tasks/new"}},
	}); err != nil {
		t.Fatalf("SaveBubaoChatState() after migration error = %v", err)
	}
	again, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() after migration error = %v", err)
	}
	if len(again.Messages) != 1 || again.Messages[0].TaskKey != "d:/work/tasks/new" {
		t.Fatalf("post-migration transcript = %#v", again.Messages)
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
	// 互异的键：封顶测的是数量上限，去重由
	// TestBubaoChatStateDedupsSpokenKeys 单独测。
	keys := make([]string, 0, bubaoChatPersistSpokenKeysCap+5)
	for i := 0; i < bubaoChatPersistSpokenKeysCap+5; i++ {
		keys = append(keys, fmt.Sprintf("k%d", i))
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

// 一条读不懂的旧库 report_json 不拖垮整个存档：气泡还在，卡片内容丢，
// 加载不报错 —— 整个加载失败等于一屏空白，代价远大于一张卡片。
func TestBubaoChatStateUnreadableReportDoesNotSinkTheTranscript(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	dbPath := app.bubaoChatStateDBPath()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `
CREATE TABLE bubao_chat_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE bubao_chat_messages (
	location INTEGER NOT NULL,
	position INTEGER NOT NULL,
	message_id INTEGER NOT NULL,
	role TEXT NOT NULL,
	content TEXT NOT NULL DEFAULT '',
	report_json TEXT,
	task_key TEXT NOT NULL DEFAULT '',
	briefing_json TEXT,
	PRIMARY KEY(location, position)
);
INSERT INTO bubao_chat_meta(key, value) VALUES('last_seq', '2');
INSERT INTO bubao_chat_messages(location, position, message_id, role, content, report_json, task_key, briefing_json)
VALUES
	(0, 0, 1, 'user', '问题', NULL, '', NULL),
	(0, 1, 2, 'assistant', '回答', '{oops', '', NULL);
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup corrupt legacy report db: %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("the unreadable report sank the transcript: %#v", loaded.Messages)
	}
	if loaded.Messages[1].Report != nil {
		t.Fatalf("the unreadable report survived: %#v", loaded.Messages[1].Report)
	}
	if loaded.Messages[1].Text != "回答" || loaded.Messages[0].Text != "问题" {
		t.Fatalf("bubble texts lost: %#v", loaded.Messages)
	}
}

// 汇报的产出物列表有数量与字符串护栏：一份失控的载荷不能把一行撑爆，
// 调用方自己的结构也不许被改动。
func TestBubaoChatStateCapsAttachments(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	attachments := make([]BubaoAttachmentRow, 0, bubaoChatPersistAttachmentsCap+20)
	longPath := strings.Repeat("p", bubaoChatPersistNameMaxRunes*3)
	for i := 0; i < bubaoChatPersistAttachmentsCap+20; i++ {
		attachments = append(attachments, BubaoAttachmentRow{Name: longPath, Path: longPath})
	}
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "assistant", Text: "交付了", Report: &BubaoChatReportRow{
				Key:         "k1",
				Attachments: attachments,
				Total:       len(attachments),
			}},
		},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	report := loaded.Messages[0].Report
	if report == nil || len(report.Attachments) != bubaoChatPersistAttachmentsCap {
		t.Fatalf("attachments cap not applied: %#v", report)
	}
	if got := len([]rune(report.Attachments[0].Path)); got > bubaoChatPersistNameMaxRunes+1 {
		t.Fatalf("attachment path not clipped: %d runes", got)
	}
	// 调用方的结构一个字节都没动。
	if len(state.Messages[0].Report.Attachments) != bubaoChatPersistAttachmentsCap+20 {
		t.Fatalf("the caller's own attachments were modified")
	}
	if len([]rune(state.Messages[0].Report.Attachments[0].Path)) != bubaoChatPersistNameMaxRunes*3 {
		t.Fatalf("the caller's own attachment strings were modified")
	}
}

// 去重键名册同键只留一条，封顶截断保住最近的。
func TestBubaoChatStateDedupsSpokenKeys(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	keys := make([]string, 0, bubaoChatPersistSpokenKeysCap+10)
	for i := 0; i < bubaoChatPersistSpokenKeysCap+10; i++ {
		keys = append(keys, "dup")
	}
	if err := app.SaveBubaoChatState(BubaoChatState{SpokenKeys: keys, LastSeq: 1}); err != nil {
		t.Fatalf("SaveBubaoChatState() error = %v", err)
	}
	loaded, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if len(loaded.SpokenKeys) != 1 || loaded.SpokenKeys[0] != "dup" {
		t.Fatalf("spoken keys not deduped: %#v", loaded.SpokenKeys)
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

// execSQLiteForTest runs a script against a sqlite file. Tests use it to
// lay down an OLD database shape — one the current schema no longer creates.
func execSQLiteForTest(path string, script string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(script); err != nil {
		return err
	}
	return nil
}

// P0-2：场次快照、幂等、保留上限与只读删除。
func TestBubaoChatRotateSessionArchivesAndPrunes(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{
			{ID: 1, Role: "user", Text: "帮我建个贪吃蛇"},
			{ID: 2, Role: "assistant", Text: "好，交给任务去做了。", Report: &BubaoChatReportRow{Reason: "completed", Key: "run1|completed", Name: "贪吃蛇"}},
			{ID: 3, Role: "assistant", Briefing: &BubaoProfileBriefing{Key: "brief-1", Greeting: "早上好"}},
			{ID: 4, Role: "assistant", Text: "   "},
		},
		SpokenKeys: []string{"run1|completed"},
		LastSeq:    4,
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("save: %v", err)
	}
	first, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "startup"})
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if !first.Archived || first.SessionID == "" {
		t.Fatalf("rotate result = %+v", first)
	}
	// 幂等：同一场再快照一次不重复计。
	again, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "new"})
	if err != nil {
		t.Fatalf("rotate again: %v", err)
	}
	if again.Archived || again.SessionID != first.SessionID {
		t.Fatalf("second rotate = %+v, want idempotent %q", again, first.SessionID)
	}
	list := app.BubaoChatListSessions()
	if len(list) != 1 || list[0].SessionID != first.SessionID || list[0].MessageCount != 2 {
		t.Fatalf("sessions = %+v", list)
	}
	view, err := app.BubaoChatLoadSession(first.SessionID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(view.Messages) != 2 {
		t.Fatalf("snapshot messages = %+v (briefing/empty must be filtered)", view.Messages)
	}
	if view.Messages[0].Text != "帮我建个贪吃蛇" || view.Messages[1].Report == nil || view.Messages[1].Report.Key != "run1|completed" {
		t.Fatalf("snapshot rows = %+v", view.Messages)
	}
	if len(view.SpokenKeys) == 0 || view.SpokenKeys[0] != "run1|completed" {
		t.Fatalf("spoken keys = %+v", view.SpokenKeys)
	}
	// 当前 meta 不被快照改写。
	current, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if len(current.Messages) != 4 || current.LastSeq != 4 {
		t.Fatalf("snapshot mutated current state: %+v", current)
	}

	// 保留最近 10 场：再造 11 场，最旧的被淘汰。
	for i := 0; i < 11; i++ {
		next := BubaoChatState{Messages: []BubaoChatMessageRow{{ID: int64(100 + i), Role: "user", Text: fmt.Sprintf("第 %d 场", i)}}, LastSeq: int64(100 + i)}
		if err := app.SaveBubaoChatState(next); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		if _, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "new"}); err != nil {
			t.Fatalf("rotate %d: %v", i, err)
		}
	}
	kept := app.BubaoChatListSessions()
	if len(kept) != bubaoChatSessionKeep {
		t.Fatalf("kept sessions = %d, want %d", len(kept), bubaoChatSessionKeep)
	}
	foundOld := false
	for _, item := range kept {
		if item.SessionID == first.SessionID {
			foundOld = true
		}
	}
	if foundOld {
		t.Fatal("oldest session was not pruned")
	}
	if err := app.BubaoChatDeleteSession(kept[0].SessionID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := len(app.BubaoChatListSessions()); got != bubaoChatSessionKeep-1 {
		t.Fatalf("sessions after delete = %d", got)
	}
	if err := app.BubaoChatDeleteSession("no-such-session"); err == nil {
		t.Fatal("deleting an unknown session must fail")
	}
}

// 空场（只有画像卡/空气泡）不快照；老库打开后历史表自动建好。
func TestBubaoChatRotateSkipsEmptyAndMigratesOldDatabase(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	dbPath := filepath.Join(home, ".maclaw", "data", "bubao_chat_state.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`
		CREATE TABLE bubao_chat_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');
		CREATE TABLE bubao_chat_messages (location INTEGER NOT NULL, position INTEGER NOT NULL, message_id INTEGER NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL DEFAULT '', report_json TEXT, PRIMARY KEY(location, position));
		INSERT INTO bubao_chat_messages(location, position, message_id, role, content) VALUES(0, 0, 7, 'user', '老库里的话');
	`)
	if err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	_ = legacy.Close()
	r2, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "startup"})
	if err != nil {
		t.Fatalf("rotate on old database: %v", err)
	}
	if !r2.Archived || r2.SessionID == "" {
		t.Fatalf("old database rotate = %+v", r2)
	}
	// 只有画像卡的当前场不快照。
	if err := app.SaveBubaoChatState(BubaoChatState{Messages: []BubaoChatMessageRow{{ID: 8, Role: "assistant", Briefing: &BubaoProfileBriefing{Key: "brief"}}}}); err != nil {
		t.Fatal(err)
	}
	empty, err := app.BubaoChatRotateSession(BubaoChatRotateRequest{Reason: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Archived || empty.SessionID != "" {
		t.Fatalf("briefing-only session archived: %+v", empty)
	}
}
