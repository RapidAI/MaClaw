package guiapp

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestBubaoLineRelationalSchemaAndLegacyMigration(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	dbPath := app.bubaoLineDBPath()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}

	legacy := `
CREATE TABLE bubao_lines (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	goal TEXT NOT NULL DEFAULT '',
	projects_json TEXT NOT NULL DEFAULT '[]',
	brief TEXT NOT NULL DEFAULT '',
	brief_rev INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	manual_fields_json TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE bubao_line_tasks (
	task_path TEXT PRIMARY KEY,
	line_id TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT 'auto',
	assigned_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE bubao_line_materials (
	line_id TEXT NOT NULL,
	task_path TEXT NOT NULL DEFAULT '',
	file_name TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL,
	remote INTEGER NOT NULL DEFAULT 0,
	added_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(line_id, path)
);
INSERT INTO bubao_lines(id, name, goal, projects_json, brief, brief_rev, status, manual_fields_json, created_at, updated_at)
VALUES('line-legacy', '老工作线', '目标A', '["D:/proj/a","D:/proj/b"]', '简报内容', 3, 'active', '["brief","name"]', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z');
INSERT INTO bubao_line_tasks(task_path, line_id, source, assigned_at)
VALUES('d:/proj/a/task1', 'line-legacy', 'manual', '2026-01-02T00:00:00Z');
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup legacy bubao_lines.db: %v", err)
	}

	views := app.BubaoLines()
	if len(views) != 1 {
		t.Fatalf("got %d lines, want 1", len(views))
	}
	v := views[0]
	if v.ID != "line-legacy" || v.Name != "老工作线" || len(v.Projects) != 2 || v.Projects[0] != "D:/proj/a" || v.Projects[1] != "D:/proj/b" {
		t.Fatalf("migrated line projects mismatch: %#v", v)
	}
	if len(v.ManualFields) != 2 || !bubaoLineHasManual(v.ManualFields, "brief") || !bubaoLineHasManual(v.ManualFields, "name") {
		t.Fatalf("migrated manual fields mismatch: %#v", v.ManualFields)
	}
	if len(v.TaskPaths) != 1 || v.TaskPaths[0] != "d:/proj/a/task1" {
		t.Fatalf("migrated tasks mismatch: %#v", v.TaskPaths)
	}

	bubaoLineMu.Lock()
	db, err := app.bubaoLineDBLocked()
	if err != nil {
		bubaoLineMu.Unlock()
		t.Fatal(err)
	}
	hasProjJSON, err := sqliteColumnExists(db, "bubao_lines", "projects_json")
	if err != nil || hasProjJSON {
		bubaoLineMu.Unlock()
		t.Fatalf("legacy projects_json column should be removed: has=%v err=%v", hasProjJSON, err)
	}
	hasManualJSON, err := sqliteColumnExists(db, "bubao_lines", "manual_fields_json")
	if err != nil || hasManualJSON {
		bubaoLineMu.Unlock()
		t.Fatalf("legacy manual_fields_json column should be removed: has=%v err=%v", hasManualJSON, err)
	}
	single, err := bubaoLineViewsLocked(app, db, "line-legacy")
	bubaoLineMu.Unlock()
	if err != nil || len(single) != 1 || single[0].ID != "line-legacy" || len(single[0].TaskPaths) != 1 {
		t.Fatalf("on-demand single line view mismatch: single=%#v err=%v", single, err)
	}
}

func TestGitHubRepoMaintRelationalSchemaAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, githubRepoMaintDBName)

	legacy := `
CREATE TABLE rules (
	id TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	repo TEXT NOT NULL,
	repo_url TEXT NOT NULL,
	ghost_dir TEXT NOT NULL,
	enabled INTEGER NOT NULL,
	push_branch TEXT NOT NULL DEFAULT '',
	commands_json TEXT NOT NULL,
	kinds_json TEXT NOT NULL,
	hook_id INTEGER NOT NULL DEFAULT 0,
	hook_token TEXT NOT NULL DEFAULT '',
	auth_blocked INTEGER NOT NULL DEFAULT 0,
	delete_pending INTEGER NOT NULL DEFAULT 0,
	replay_mode TEXT NOT NULL DEFAULT 'none',
	replay_next_url TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);
CREATE TABLE jobs (
	id TEXT PRIMARY KEY,
	rule_id TEXT NOT NULL,
	delivery_id TEXT NOT NULL DEFAULT '',
	event_kind TEXT NOT NULL,
	object_id TEXT NOT NULL,
	ghost_dir TEXT NOT NULL,
	status TEXT NOT NULL,
	task_project_path TEXT NOT NULL DEFAULT '',
	session_user_id TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	event_json TEXT NOT NULL DEFAULT ''
);
INSERT INTO rules(id, owner, repo, repo_url, ghost_dir, enabled, push_branch, commands_json, kinds_json, hook_id, hook_token, updated_at)
VALUES('rule-1', 'acme', 'demo', 'https://github.com/acme/demo', 'D:/ghost/demo', 1, 'main', '{"issues.opened":"处理issue","push":"检查提交"}', '{"issues.opened":true,"push":false}', 42, 'tok', '2026-01-01T00:00:00Z');
INSERT INTO jobs(id, rule_id, delivery_id, event_kind, object_id, ghost_dir, status, created_at, updated_at, event_json)
VALUES('job-1', 'rule-1', 'del-1', 'issues.opened', 'issue:7', 'D:/ghost/demo', 'queued', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z',
	'{"delivery_id":"del-1","rule_id":"rule-1","event_kind":"issues.opened","object_id":"issue:7","owner":"acme","repo":"demo","number":7,"title":"Fix bug","labels":["bug","p1"],"pr_numbers":[12,15]}');
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup legacy github-repo-maint.db: %v", err)
	}

	db, err := openRepoMaintDB(dbPath)
	if err != nil {
		t.Fatalf("openRepoMaintDB() error = %v", err)
	}
	defer db.Close()

	for _, col := range []struct{ tbl, name string }{
		{"rules", "commands_json"},
		{"rules", "kinds_json"},
		{"jobs", "event_json"},
	} {
		exists, err := sqliteColumnExists(db, col.tbl, col.name)
		if err != nil || exists {
			t.Fatalf("legacy column %s.%s should be removed: exists=%v err=%v", col.tbl, col.name, exists, err)
		}
	}

	rule, err := loadRepoMaintRuleFromQueryer(db, "rule-1")
	if err != nil {
		t.Fatalf("loadRepoMaintRuleFromQueryer() error = %v", err)
	}
	if rule.Commands["issues.opened"] != "处理issue" || !rule.Kinds["issues.opened"] || rule.Kinds["push"] {
		t.Fatalf("migrated rule configs mismatch: commands=%#v kinds=%#v", rule.Commands, rule.Kinds)
	}

	ev, ok, err := loadRepoMaintJobEvent(db, "job-1")
	if err != nil || !ok {
		t.Fatalf("loadRepoMaintJobEvent() ok=%v err=%v", ok, err)
	}
	if ev.Title != "Fix bug" || ev.Number != 7 || len(ev.Labels) != 2 || ev.Labels[1] != "p1" || len(ev.PRNumbers) != 2 || ev.PRNumbers[1] != 15 {
		t.Fatalf("migrated job event mismatch: %#v", ev)
	}
}

func TestBubaoChatStateRelationalSchemaAndLegacyMigration(t *testing.T) {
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
CREATE TABLE bubao_chat_sessions (
	session_id TEXT PRIMARY KEY,
	started_at TEXT NOT NULL DEFAULT '',
	ended_at TEXT NOT NULL DEFAULT '',
	message_count INTEGER NOT NULL DEFAULT 0,
	summary TEXT NOT NULL DEFAULT '',
	spoken_keys_json TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE bubao_chat_session_messages (
	session_id TEXT NOT NULL,
	position INTEGER NOT NULL,
	message_id INTEGER NOT NULL,
	role TEXT NOT NULL,
	content TEXT NOT NULL DEFAULT '',
	report_json TEXT,
	task_key TEXT NOT NULL DEFAULT '',
	briefing_json TEXT,
	PRIMARY KEY(session_id, position)
);
CREATE TABLE bubao_chat_digest (
	session_id TEXT PRIMARY KEY,
	payload_json TEXT NOT NULL DEFAULT ''
);
INSERT INTO bubao_chat_meta(key, value) VALUES('last_seq', '9'), ('spoken_keys', '["k1","k2"]');
INSERT INTO bubao_chat_messages(location, position, message_id, role, content, report_json, task_key, briefing_json)
VALUES
	(0, 0, 1, 'assistant', '汇报', '{"key":"rep-1","name":"构建","attachments":[{"name":"log.txt","path":"D:/log.txt"}]}', 'task-a', NULL),
	(0, 1, 2, 'assistant', '早安卡', NULL, '', '{"key":"2026-04-01|projA","day":"2026-04-01","greeting":"你好","picked":"选1","picked_paths":["D:/Work/A"],"free_text_used":true}'),
	(1, 0, 3, 'user', '归档1', NULL, '', NULL),
	(1, 1, 4, 'assistant', '归档2', NULL, '', NULL),
	(1, 2, 5, 'user', '归档3', NULL, '', NULL);
INSERT INTO bubao_chat_sessions(session_id, started_at, ended_at, message_count, summary, spoken_keys_json)
VALUES('sess-1', '2026-04-01T08:00:00Z', '2026-04-01T09:00:00Z', 1, '摘要', '["sk1"]');
INSERT INTO bubao_chat_session_messages(session_id, position, message_id, role, content, report_json, task_key, briefing_json)
VALUES('sess-1', 0, 10, 'assistant', '历史汇报', '{"key":"rep-old","name":"测试"}', 'task-old', NULL);
INSERT INTO bubao_chat_digest(session_id, payload_json)
VALUES('current', '{"session_id":"current","from_id":1,"to_id":5,"rev":2,"sections":{"decisions":["采用关系表"],"preferences":["简洁"],"open_questions":[],"files":["a.go"],"task_names":["重构"]},"prompt_version":"bubao-chat-digest-v1","updated_at":"2026-04-01T10:00:00Z"}');
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup legacy bubao_chat_state.db: %v", err)
	}

	state, err := app.LoadBubaoChatState()
	if err != nil {
		t.Fatalf("LoadBubaoChatState() error = %v", err)
	}
	if state.LastSeq != 9 || len(state.SpokenKeys) != 2 || state.SpokenKeys[1] != "k2" {
		t.Fatalf("migrated meta/spoken keys mismatch: %#v", state)
	}
	if len(state.Messages) != 2 || state.Messages[0].Report == nil || state.Messages[0].Report.Key != "rep-1" || len(state.Messages[0].Report.Attachments) != 1 {
		t.Fatalf("migrated report mismatch: %#v", state.Messages)
	}
	if state.Messages[1].Briefing == nil || state.Messages[1].Briefing.Key != "2026-04-01|projA" || !state.Messages[1].Briefing.FreeTextUsed {
		t.Fatalf("migrated briefing mismatch: %#v", state.Messages[1].Briefing)
	}

	// Indexed briefing spent lookup (no JSON scan)
	spent := app.loadBubaoChatBriefingSpentState("2026-04-01|projA", "2026-04-01")
	if spent.Picked != "选1" || !spent.FreeText || !spent.Paths["d:/work/a"] {
		t.Fatalf("indexed briefing spent lookup mismatch: %#v", spent)
	}

	// On-demand paginated archive query
	page, err := app.LoadBubaoChatArchivePage(2, 1)
	if err != nil || len(page) != 2 || page[0].Text != "归档2" || page[1].Text != "归档3" {
		t.Fatalf("LoadBubaoChatArchivePage(2, 1) = %#v err=%v", page, err)
	}

	// Migrated session + report
	sess, err := app.BubaoChatLoadSession("sess-1")
	if err != nil || len(sess.SpokenKeys) != 1 || sess.SpokenKeys[0] != "sk1" || len(sess.Messages) != 1 || sess.Messages[0].Report == nil || sess.Messages[0].Report.Key != "rep-old" {
		t.Fatalf("migrated session mismatch: %#v err=%v", sess, err)
	}

	// Migrated digest
	digest := app.BubaoChatDigestGet("current")
	if digest.Rev != 2 || len(digest.Sections.Decisions) != 1 || digest.Sections.Decisions[0] != "采用关系表" || len(digest.Sections.Files) != 1 {
		t.Fatalf("migrated digest mismatch: %#v", digest)
	}

	// Verify all legacy JSON columns were dropped
	bubaoChatStateMu.Lock()
	db, err := app.bubaoChatStateDBLocked()
	if err != nil {
		bubaoChatStateMu.Unlock()
		t.Fatal(err)
	}
	for _, col := range []struct{ tbl, name string }{
		{"bubao_chat_messages", "report_json"},
		{"bubao_chat_messages", "briefing_json"},
		{"bubao_chat_sessions", "spoken_keys_json"},
		{"bubao_chat_session_messages", "report_json"},
		{"bubao_chat_session_messages", "briefing_json"},
		{"bubao_chat_digest", "payload_json"},
	} {
		exists, err := sqliteColumnExists(db, col.tbl, col.name)
		if err != nil || exists {
			bubaoChatStateMu.Unlock()
			t.Fatalf("legacy column %s.%s should be removed: exists=%v err=%v", col.tbl, col.name, exists, err)
		}
	}
	bubaoChatStateMu.Unlock()
}

func TestProjectTabConversationRelationalSchemaAndMigration(t *testing.T) {
	persist := NewProjectTabSessionPersistForBaseDir(t.TempDir())
	defer persist.Close()

	dir, err := persist.sessionsDir()
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, sessionDBFileName)
	legacy := `
CREATE TABLE tab_conversation_state (
	tab_id TEXT PRIMARY KEY,
	version INTEGER NOT NULL DEFAULT 0,
	hot_ids_json TEXT NOT NULL DEFAULT '[]',
	archive_ids_json TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE tab_conversation_messages (
	tab_id TEXT NOT NULL,
	message_id TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	PRIMARY KEY (tab_id, message_id)
);
INSERT INTO tab_conversation_state(tab_id, version, hot_ids_json, archive_ids_json, updated_at)
VALUES('tab-1', 5, '["id:m1","id:m2"]', '["id:a1","id:a2","id:a3"]', 1000);
INSERT INTO tab_conversation_messages(tab_id, message_id, payload_json) VALUES
	('tab-1', 'id:m1', '{"id":"m1","role":"user","text":"hello"}'),
	('tab-1', 'id:m2', '{"id":"m2","role":"assistant","text":"world","meta":{"tokens":42}}'),
	('tab-1', 'id:a1', '{"id":"a1","role":"user","text":"old-1"}'),
	('tab-1', 'id:a2', '{"id":"a2","role":"assistant","text":"old-2"}'),
	('tab-1', 'id:a3', '{"id":"a3","role":"user","text":"old-3"}');
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup legacy sessions.db: %v", err)
	}

	msgs, ver, archiveCount, _, exists, err := persist.LoadVersionedConversationSnapshot("tab-1")
	if err != nil || !exists || ver != 5 || archiveCount != 3 || len(msgs) != 2 {
		t.Fatalf("migrated snapshot mismatch: exists=%v ver=%d archiveCount=%d len=%d err=%v", exists, ver, archiveCount, len(msgs), err)
	}
	m2, ok := msgs[1].(map[string]interface{})
	if !ok || m2["text"] != "world" {
		t.Fatalf("migrated message 2 mismatch: %#v", msgs[1])
	}

	// Verify on-demand paginated archive query
	page, err := persist.LoadConversationArchivePage("tab-1", 2, 1)
	if err != nil || len(page) != 2 {
		t.Fatalf("LoadConversationArchivePage(2, 1) len=%d err=%v", len(page), err)
	}
	p0, _ := page[0].(map[string]interface{})
	p1, _ := page[1].(map[string]interface{})
	if p0["id"] != "a2" || p1["id"] != "a3" {
		t.Fatalf("archive page mismatch: %#v", page)
	}

	// Verify legacy JSON columns were removed
	err = persist.withSessionDB(func(db *sql.DB) error {
		for _, col := range []struct{ tbl, name string }{
			{"tab_conversation_state", "hot_ids_json"},
			{"tab_conversation_state", "archive_ids_json"},
			{"tab_conversation_messages", "payload_json"},
		} {
			exists, err := sqliteColumnExists(db, col.tbl, col.name)
			if err != nil || exists {
				t.Fatalf("legacy column %s.%s should be removed: exists=%v err=%v", col.tbl, col.name, exists, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestChatTaskRelationalSchemaLegacyMigrationAndOnDemandSearch(t *testing.T) {
	dir := t.TempDir()
	dbPath := chatTaskDBPath(filepath.Join(dir, chatTaskStoreFile))
	legacy := `
CREATE TABLE chat_tasks (
	id TEXT PRIMARY KEY,
	session_key TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	prompt TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	progress TEXT NOT NULL DEFAULT '',
	question TEXT NOT NULL DEFAULT '',
	result_text TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	where_we_are TEXT NOT NULL DEFAULT '',
	next_step TEXT NOT NULL DEFAULT '',
	open_problems TEXT NOT NULL DEFAULT '',
	progress_path TEXT NOT NULL DEFAULT '',
	artifact_paths TEXT NOT NULL DEFAULT '[]',
	created_at_unix INTEGER NOT NULL DEFAULT 0,
	updated_at_unix INTEGER NOT NULL DEFAULT 0,
	recovered INTEGER NOT NULL DEFAULT 0
);
CREATE VIRTUAL TABLE chat_tasks_fts USING fts5(
	id UNINDEXED,
	title,
	prompt,
	result_text,
	progress,
	tokenize='trigram'
);
CREATE TABLE chat_task_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
INSERT INTO chat_task_meta(key, value) VALUES('legacy_import', '1');
INSERT INTO chat_tasks(id, session_key, title, prompt, status, question, result_text, where_we_are, artifact_paths, created_at_unix, updated_at_unix) VALUES
	('t1', 'sess-a', '兰州天气简报', '查询兰州天气', 'done', '', '明天有小雨', '', '["/tmp/a.pdf","/tmp/b.png"]', 100, 300),
	('t2', 'sess-a', '代码审查', '审查 SQLite 层', 'done', '需要确认兰州天气依赖吗', '已完成', '等待合并', '["/tmp/report.md"]', 100, 200),
	('t3', 'sess-b', '周报整理', '汇总本周进展', 'done', '', '已发送', '下周跟进', '[]', 100, 100);
`
	if err := execSQLiteForTest(dbPath, legacy); err != nil {
		t.Fatalf("setup legacy chat_tasks.db: %v", err)
	}

	reg := newChatTaskRegistry(nil, dir)
	if err := reg.openChatTaskDB(); err != nil {
		t.Fatalf("openChatTaskDB: %v", err)
	}

	// Verify legacy artifact_paths column was removed and FTS5 was upgraded & backfilled
	hasLegacyCol, err := sqliteColumnExists(reg.db, "chat_tasks", "artifact_paths")
	if err != nil || hasLegacyCol {
		t.Fatalf("chat_tasks.artifact_paths should be removed: exists=%v err=%v", hasLegacyCol, err)
	}
	hasFTSQuestion, err := sqliteColumnExists(reg.db, "chat_tasks_fts", "question")
	if err != nil || !hasFTSQuestion {
		t.Fatalf("chat_tasks_fts.question should exist: exists=%v err=%v", hasFTSQuestion, err)
	}

	// Verify on-demand single-row lookup with artifacts
	got, ok, err := reg.GetTaskByID("t1")
	if err != nil || !ok || len(got.ArtifactPaths) != 2 || got.ArtifactPaths[0] != "/tmp/a.pdf" || got.ArtifactPaths[1] != "/tmp/b.png" {
		t.Fatalf("GetTaskByID(t1) = %+v ok=%v err=%v", got, ok, err)
	}

	// Verify on-demand paginated listing scoped by session_key
	page, total, err := reg.ListTasksPage("sess-a", 1, 1)
	if err != nil || total != 2 || len(page) != 1 || page[0].ID != "t2" || len(page[0].ArtifactPaths) != 1 || page[0].ArtifactPaths[0] != "/tmp/report.md" {
		t.Fatalf("ListTasksPage(sess-a, 1, 1) = %+v total=%d err=%v", page, total, err)
	}

	// Clear in-memory map to prove Search queries SQLite directly (FTS5 + LIKE)
	reg.mu.Lock()
	reg.tasks = map[string]*chatTaskRecord{}
	reg.mu.Unlock()

	ftsFound := reg.Search("兰州天气", 10)
	if len(ftsFound) != 2 {
		t.Fatalf("FTS5 search expected 2 matches (t1 title + t2 question), got %+v", ftsFound)
	}
	shortFound := reg.Search("小雨", 10)
	if len(shortFound) != 1 || shortFound[0].ID != "t1" {
		t.Fatalf("short LIKE search expected t1, got %+v", shortFound)
	}

	// Verify FTS version marker is persisted
	var ftsVersion string
	if err := reg.db.QueryRow(`SELECT value FROM chat_task_meta WHERE key=?`, chatTaskFTSVersionMetaKey).Scan(&ftsVersion); err != nil || ftsVersion != chatTaskFTSVersionCurrent {
		t.Fatalf("fts_version = %q err=%v, want %q", ftsVersion, err, chatTaskFTSVersionCurrent)
	}

	// Verify chunked artifact lookup works beyond chatTaskArtifactLookupChunk (500)
	manyIDs := make([]string, chatTaskArtifactLookupChunk+25)
	for i := range manyIDs {
		manyIDs[i] = "missing-id"
	}
	manyIDs[0] = "t1"
	manyIDs[len(manyIDs)-1] = "t2"
	byID, err := loadChatTaskArtifactsByIDs(reg.db, manyIDs)
	if err != nil {
		t.Fatalf("chunked loadChatTaskArtifactsByIDs: %v", err)
	}
	if len(byID["t1"]) != 2 || len(byID["t2"]) != 1 || byID["t2"][0] != "/tmp/report.md" {
		t.Fatalf("chunked artifacts mismatch: t1=%v t2=%v", byID["t1"], byID["t2"])
	}
}

func TestSQLiteValueFieldsSlashColonAndRootArraySafety(t *testing.T) {
	input := map[string]interface{}{
		"D:/workprj/aicoder": map[string]interface{}{
			"https://example.com/a/b": []interface{}{
				map[string]interface{}{
					"application/json": true,
					"":                 "empty-key",
					"中文/路径:键":          float64(42),
				},
			},
		},
		"openai/gpt-4": "model",
	}
	fields, err := flattenSQLiteValueFields(input)
	if err != nil {
		t.Fatalf("flattenSQLiteValueFields: %v", err)
	}
	got, err := unflattenSQLiteValueFields(fields)
	if err != nil {
		t.Fatalf("unflattenSQLiteValueFields: %v", err)
	}
	if got["openai/gpt-4"] != "model" {
		t.Fatalf("got openai/gpt-4 = %#v, want model", got["openai/gpt-4"])
	}
	nested, ok := got["D:/workprj/aicoder"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing D:/workprj/aicoder nested map: %#v", got)
	}
	arr, ok := nested["https://example.com/a/b"].([]interface{})
	if !ok || len(arr) != 1 {
		t.Fatalf("missing url array: %#v", nested)
	}
	item, ok := arr[0].(map[string]interface{})
	if !ok || item["application/json"] != true || item[""] != "empty-key" || item["中文/路径:键"] != float64(42) {
		t.Fatalf("nested item mismatch: %#v", arr[0])
	}

	// Ensure invalid root array segment returns an error instead of panicking.
	if _, err := unflattenSQLiteValueFields([]sqliteValueField{{Path: "/a0", Kind: "s", Text: "bad"}}); err == nil {
		t.Fatal("expected error for root array segment /a0, got nil")
	}
}
