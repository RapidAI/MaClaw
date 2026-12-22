package guiapp

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"hash"
	"hash/fnv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const (
	chatTaskLegacyMetaKey       = "legacy_import"
	chatTaskSnapshotGenKey      = "snapshot_gen"
	chatTaskFTSVersionMetaKey   = "fts_version"
	chatTaskFTSVersionCurrent   = "2"
	chatTaskArtifactLookupChunk = 500
)

const chatTaskColumnsSQL = `id, session_key, title, prompt, status, progress, question, result_text, error,
	where_we_are, next_step, open_problems, progress_path,
	created_at_unix, updated_at_unix, recovered`

const chatTaskFTSSchema = `
CREATE VIRTUAL TABLE IF NOT EXISTS chat_tasks_fts USING fts5(
    id UNINDEXED,
    title,
    prompt,
    result_text,
    progress,
    question,
    error,
    where_we_are,
    next_step,
    open_problems,
    tokenize='trigram'
);
`

const chatTaskSQLiteSchema = `
CREATE TABLE IF NOT EXISTS chat_tasks (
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
    created_at_unix INTEGER NOT NULL DEFAULT 0,
    updated_at_unix INTEGER NOT NULL DEFAULT 0,
    recovered INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS chat_tasks_updated_desc ON chat_tasks(updated_at_unix DESC, id DESC);
CREATE INDEX IF NOT EXISTS chat_tasks_session_updated ON chat_tasks(session_key, updated_at_unix DESC, id DESC);
DROP INDEX IF EXISTS chat_tasks_updated;
CREATE TABLE IF NOT EXISTS chat_task_artifacts (
    task_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY(task_id, position),
    FOREIGN KEY(task_id) REFERENCES chat_tasks(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS chat_task_artifacts_path ON chat_task_artifacts(path);
CREATE TABLE IF NOT EXISTS chat_task_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
` + chatTaskFTSSchema

func chatTaskDBPath(jsonPath string) string {
	ext := filepath.Ext(jsonPath)
	return strings.TrimSuffix(jsonPath, ext) + ".db"
}

func (r *chatTaskRegistry) openChatTaskDB() error {
	if r == nil || r.storePath == "" {
		return os.ErrInvalid
	}
	r.dbOnce.Do(func() {
		dbPath := chatTaskDBPath(r.storePath)
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			r.dbErr = err
			return
		}
		db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			r.dbErr = err
			return
		}
		db.SetMaxOpenConns(1)
		if testing.Testing() {
			db.SetMaxIdleConns(0)
		} else {
			db.SetMaxIdleConns(1)
		}
		if _, err := db.Exec(chatTaskSQLiteSchema); err != nil {
			_ = db.Close()
			r.dbErr = err
			return
		}
		if _, err := db.Exec(`DROP INDEX IF EXISTS chat_tasks_session_status`); err != nil {
			_ = db.Close()
			r.dbErr = err
			return
		}
		if err := migrateChatTaskRelationalSchema(db); err != nil {
			_ = db.Close()
			r.dbErr = err
			return
		}
		r.db = db
	})
	return r.dbErr
}

func migrateChatTaskRelationalSchema(db *sql.DB) error {
	if db == nil {
		return os.ErrInvalid
	}
	hasLegacyArtifacts, err := sqliteColumnExists(db, "chat_tasks", "artifact_paths")
	if err != nil {
		return err
	}
	if hasLegacyArtifacts {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()

		type legacyArtifacts struct {
			id    string
			paths []string
		}
		var migrated []legacyArtifacts
		rows, err := tx.Query(`SELECT id, artifact_paths FROM chat_tasks WHERE artifact_paths <> '' AND artifact_paths <> '[]'`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, raw string
			if err := rows.Scan(&id, &raw); err != nil {
				_ = rows.Close()
				return err
			}
			var paths []string
			if json.Unmarshal([]byte(raw), &paths) == nil && len(paths) > 0 {
				migrated = append(migrated, legacyArtifacts{id: id, paths: paths})
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		if _, err := tx.Exec(`
CREATE TABLE chat_tasks_v2 (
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
    created_at_unix INTEGER NOT NULL DEFAULT 0,
    updated_at_unix INTEGER NOT NULL DEFAULT 0,
    recovered INTEGER NOT NULL DEFAULT 0
);
INSERT INTO chat_tasks_v2 (
    ` + chatTaskColumnsSQL + `
)
SELECT
    ` + chatTaskColumnsSQL + `
FROM chat_tasks;
DROP TABLE chat_tasks;
ALTER TABLE chat_tasks_v2 RENAME TO chat_tasks;
CREATE INDEX IF NOT EXISTS chat_tasks_updated_desc ON chat_tasks(updated_at_unix DESC, id DESC);
CREATE INDEX IF NOT EXISTS chat_tasks_session_updated ON chat_tasks(session_key, updated_at_unix DESC, id DESC);
`); err != nil {
			return err
		}

		for _, item := range migrated {
			if err := replaceChatTaskArtifactsTx(tx, item.id, item.paths); err != nil {
				return err
			}
		}

		if err := tx.Commit(); err != nil {
			return err
		}
	}

	hasFTSQuestion, err := sqliteColumnExists(db, "chat_tasks_fts", "question")
	if err != nil {
		return err
	}
	rebuiltFTSTable := false
	if !hasFTSQuestion {
		if _, err := db.Exec(`DROP TABLE IF EXISTS chat_tasks_fts`); err != nil {
			return err
		}
		if _, err := db.Exec(chatTaskFTSSchema); err != nil {
			return err
		}
		rebuiltFTSTable = true
	}

	var ftsVersion string
	_ = db.QueryRow(`SELECT value FROM chat_task_meta WHERE key=?`, chatTaskFTSVersionMetaKey).Scan(&ftsVersion)
	needFTSRebuild := hasLegacyArtifacts || rebuiltFTSTable || ftsVersion != chatTaskFTSVersionCurrent
	if !needFTSRebuild {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM chat_tasks_fts`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO chat_tasks_fts(
    id, title, prompt, result_text, progress, question, error, where_we_are, next_step, open_problems
)
SELECT
    id, title, prompt, result_text, progress, question, error, where_we_are, next_step, open_problems
FROM chat_tasks`); err != nil {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO chat_task_meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		chatTaskFTSVersionMetaKey, chatTaskFTSVersionCurrent,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *chatTaskRegistry) chatTaskLegacyImported() bool {
	if r == nil || r.db == nil {
		return false
	}
	var value string
	err := r.db.QueryRow(`SELECT value FROM chat_task_meta WHERE key=?`, chatTaskLegacyMetaKey).Scan(&value)
	return err == nil && value == "1"
}

func (r *chatTaskRegistry) setChatTaskMeta(key, value string) error {
	if r == nil || r.db == nil {
		return os.ErrInvalid
	}
	_, err := r.db.Exec(`INSERT INTO chat_task_meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

type chatTaskQueryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

type chatTaskRowsQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func chatTaskMetaInt(q chatTaskQueryer, key string) (int64, error) {
	var raw string
	err := q.QueryRow(`SELECT value FROM chat_task_meta WHERE key=?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}

func (r *chatTaskRegistry) chatSnapshotGen() (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	return chatTaskMetaInt(r.db, chatTaskSnapshotGenKey)
}

func (r *chatTaskRegistry) chatTasksPresent() bool {
	if r == nil || r.db == nil {
		return false
	}
	var id string
	err := r.db.QueryRow(`SELECT id FROM chat_tasks LIMIT 1`).Scan(&id)
	return err == nil && id != ""
}

type chatTaskSig struct {
	sum uint64
}

func replaceChatTaskArtifactsTx(tx *sql.Tx, taskID string, paths []string) error {
	if _, err := tx.Exec(`DELETE FROM chat_task_artifacts WHERE task_id=?`, taskID); err != nil {
		return err
	}
	paths = normalizeChatTaskArtifacts(paths)
	for i, p := range paths {
		if _, err := tx.Exec(
			`INSERT INTO chat_task_artifacts(task_id, position, path) VALUES(?,?,?)`,
			taskID, i, p,
		); err != nil {
			return err
		}
	}
	return nil
}


func (r *chatTaskRegistry) persistSQLite(tasks []AIAssistantChatTask, gen int64) error {
	if err := r.openChatTaskDB(); err != nil {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	known := r.taskSig
	if !r.taskSigReady {
		loaded, err := loadChatTaskRows(tx)
		if err != nil {
			return err
		}
		known = make(map[string]chatTaskSig, len(loaded))
		for id, task := range loaded {
			known[id] = chatTaskSignature(task)
		}
	}
	keep := make(map[string]struct{}, len(tasks))
	next := make(map[string]chatTaskSig, len(tasks))
	var (
		upsertTaskStmt *sql.Stmt
		delArtStmt     *sql.Stmt
		insArtStmt     *sql.Stmt
		delFTSStmt     *sql.Stmt
		insFTSStmt     *sql.Stmt
	)
	for _, task := range tasks {
		if task.ID == "" {
			continue
		}
		task.ArtifactPaths = normalizeChatTaskArtifacts(task.ArtifactPaths)
		keep[task.ID] = struct{}{}
		sig := chatTaskSignature(task)
		next[task.ID] = sig
		prev, ok := known[task.ID]
		if ok && prev == sig {
			continue
		}
		if upsertTaskStmt == nil {
			var prepErr error
			upsertTaskStmt, prepErr = tx.Prepare(`INSERT INTO chat_tasks(` + chatTaskColumnsSQL + `)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(id) DO UPDATE SET
				session_key=excluded.session_key, title=excluded.title, prompt=excluded.prompt,
				status=excluded.status, progress=excluded.progress, question=excluded.question,
				result_text=excluded.result_text, error=excluded.error, where_we_are=excluded.where_we_are,
				next_step=excluded.next_step, open_problems=excluded.open_problems,
				progress_path=excluded.progress_path,
				created_at_unix=excluded.created_at_unix, updated_at_unix=excluded.updated_at_unix,
				recovered=excluded.recovered`)
			if prepErr != nil {
				return prepErr
			}
			defer upsertTaskStmt.Close()
			delArtStmt, prepErr = tx.Prepare(`DELETE FROM chat_task_artifacts WHERE task_id=?`)
			if prepErr != nil {
				return prepErr
			}
			defer delArtStmt.Close()
			insArtStmt, prepErr = tx.Prepare(`INSERT INTO chat_task_artifacts(task_id, position, path) VALUES(?,?,?)`)
			if prepErr != nil {
				return prepErr
			}
			defer insArtStmt.Close()
			delFTSStmt, prepErr = tx.Prepare(`DELETE FROM chat_tasks_fts WHERE id=?`)
			if prepErr != nil {
				return prepErr
			}
			defer delFTSStmt.Close()
			insFTSStmt, prepErr = tx.Prepare(`INSERT INTO chat_tasks_fts(id, title, prompt, result_text, progress, question, error, where_we_are, next_step, open_problems)
				VALUES(?,?,?,?,?,?,?,?,?,?)`)
			if prepErr != nil {
				return prepErr
			}
			defer insFTSStmt.Close()
		}
		recovered := 0
		if task.Recovered {
			recovered = 1
		}
		if _, err := upsertTaskStmt.Exec(
			task.ID, task.SessionKey, task.Title, task.Prompt, task.Status, task.Progress, task.Question,
			task.ResultText, task.Error, task.WhereWeAre, task.NextStep, task.OpenProblems, task.ProgressPath,
			task.CreatedAtUnix, task.UpdatedAtUnix, recovered); err != nil {
			return err
		}
		if _, err := delArtStmt.Exec(task.ID); err != nil {
			return err
		}
		for i, p := range task.ArtifactPaths {
			if _, err := insArtStmt.Exec(task.ID, i, p); err != nil {
				return err
			}
		}
		if _, err := delFTSStmt.Exec(task.ID); err != nil {
			return err
		}
		if _, err := insFTSStmt.Exec(
			task.ID, task.Title, task.Prompt, task.ResultText, task.Progress,
			task.Question, task.Error, task.WhereWeAre, task.NextStep, task.OpenProblems,
		); err != nil {
			return err
		}
	}
	var delTaskStmt *sql.Stmt
	for id := range known {
		if _, ok := keep[id]; ok {
			continue
		}
		if delArtStmt == nil {
			var prepErr error
			delArtStmt, prepErr = tx.Prepare(`DELETE FROM chat_task_artifacts WHERE task_id=?`)
			if prepErr != nil {
				return prepErr
			}
			defer delArtStmt.Close()
		}
		if delFTSStmt == nil {
			var prepErr error
			delFTSStmt, prepErr = tx.Prepare(`DELETE FROM chat_tasks_fts WHERE id=?`)
			if prepErr != nil {
				return prepErr
			}
			defer delFTSStmt.Close()
		}
		if delTaskStmt == nil {
			var prepErr error
			delTaskStmt, prepErr = tx.Prepare(`DELETE FROM chat_tasks WHERE id=?`)
			if prepErr != nil {
				return prepErr
			}
			defer delTaskStmt.Close()
		}
		if _, err := delArtStmt.Exec(id); err != nil {
			return err
		}
		if _, err := delFTSStmt.Exec(id); err != nil {
			return err
		}
		if _, err := delTaskStmt.Exec(id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO chat_task_meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, chatTaskLegacyMetaKey, "1"); err != nil {
		return err
	}
	current, err := chatTaskMetaInt(tx, chatTaskSnapshotGenKey)
	if err != nil {
		return err
	}
	if gen <= current {
		gen = current + 1
	}
	if _, err := tx.Exec(`INSERT INTO chat_task_meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, chatTaskSnapshotGenKey, strconv.FormatInt(gen, 10)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.taskSig = next
	r.taskSigReady = true
	return nil
}

func chatTaskSignature(task AIAssistantChatTask) chatTaskSig {
	sum := fnv.New64a()
	hashChatParts(sum, task.Title, task.Prompt, task.ResultText, task.Progress, task.SessionKey, task.Status, task.Question, task.Error, task.WhereWeAre, task.NextStep, task.OpenProblems, task.ProgressPath)
	paths := normalizeChatTaskArtifacts(task.ArtifactPaths)
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(len(paths)))
	_, _ = sum.Write(buf[:])
	hashChatParts(sum, paths...)
	binary.LittleEndian.PutUint64(buf[:], uint64(task.CreatedAtUnix))
	_, _ = sum.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], uint64(task.UpdatedAtUnix))
	_, _ = sum.Write(buf[:])
	if task.Recovered {
		_, _ = sum.Write([]byte{1})
	} else {
		_, _ = sum.Write([]byte{0})
	}
	return chatTaskSig{sum: sum.Sum64()}
}

func hashChatParts(h hash.Hash, parts ...string) {
	var buf [8]byte
	var chunk [256]byte
	for _, part := range parts {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(part)))
		_, _ = h.Write(buf[:])
		for offset := 0; offset < len(part); {
			n := copy(chunk[:], part[offset:])
			_, _ = h.Write(chunk[:n])
			offset += n
		}
	}
}

func loadChatTaskArtifactsByIDs(q chatTaskRowsQueryer, ids []string) (map[string][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make(map[string][]string, len(ids))
	for start := 0; start < len(ids); start += chatTaskArtifactLookupChunk {
		end := start + chatTaskArtifactLookupChunk
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := q.Query(
			`SELECT task_id, path FROM chat_task_artifacts WHERE task_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY task_id, position`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var taskID, p string
			if err := rows.Scan(&taskID, &p); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[taskID] = append(out[taskID], p)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

func attachChatTaskArtifacts(q chatTaskRowsQueryer, tasks []AIAssistantChatTask) error {
	if len(tasks) == 0 {
		return nil
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	byID, err := loadChatTaskArtifactsByIDs(q, ids)
	if err != nil {
		return err
	}
	for i := range tasks {
		tasks[i].ArtifactPaths = normalizeChatTaskArtifacts(byID[tasks[i].ID])
	}
	return nil
}

func scanChatTaskRow(scanner interface{ Scan(dest ...any) error }) (AIAssistantChatTask, error) {
	var task AIAssistantChatTask
	var recovered int
	if err := scanner.Scan(
		&task.ID, &task.SessionKey, &task.Title, &task.Prompt, &task.Status, &task.Progress,
		&task.Question, &task.ResultText, &task.Error, &task.WhereWeAre, &task.NextStep, &task.OpenProblems,
		&task.ProgressPath, &task.CreatedAtUnix, &task.UpdatedAtUnix, &recovered,
	); err != nil {
		return AIAssistantChatTask{}, err
	}
	task.Recovered = recovered != 0
	return task, nil
}

func collectChatTaskRows(q chatTaskRowsQueryer, rows *sql.Rows) ([]AIAssistantChatTask, error) {
	defer rows.Close()
	var out []AIAssistantChatTask
	for rows.Next() {
		task, err := scanChatTaskRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := attachChatTaskArtifacts(q, out); err != nil {
		return nil, err
	}
	return out, nil
}

func loadChatTaskRows(tx *sql.Tx) (map[string]AIAssistantChatTask, error) {
	rows, err := tx.Query(`SELECT ` + chatTaskColumnsSQL + ` FROM chat_tasks`)
	if err != nil {
		return nil, err
	}
	list, err := collectChatTaskRows(tx, rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]AIAssistantChatTask, len(list))
	for _, task := range list {
		out[task.ID] = task
	}
	return out, nil
}

func normalizeChatTaskArtifacts(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	return paths
}

func (r *chatTaskRegistry) selectChatTasks() ([]AIAssistantChatTask, error) {
	rows, err := r.db.Query(`SELECT ` + chatTaskColumnsSQL + ` FROM chat_tasks ORDER BY updated_at_unix, id`)
	if err != nil {
		return nil, err
	}
	return collectChatTaskRows(r.db, rows)
}

// GetTaskByID loads a single chat task and its artifacts directly from SQLite.
func (r *chatTaskRegistry) GetTaskByID(taskID string) (AIAssistantChatTask, bool, error) {
	if r == nil || strings.TrimSpace(taskID) == "" {
		return AIAssistantChatTask{}, false, nil
	}
	if err := r.openChatTaskDB(); err != nil {
		return AIAssistantChatTask{}, false, err
	}
	task, err := scanChatTaskRow(r.db.QueryRow(`SELECT `+chatTaskColumnsSQL+` FROM chat_tasks WHERE id = ?`, taskID))
	if err == sql.ErrNoRows {
		return AIAssistantChatTask{}, false, nil
	}
	if err != nil {
		return AIAssistantChatTask{}, false, err
	}
	list := []AIAssistantChatTask{task}
	if err := attachChatTaskArtifacts(r.db, list); err != nil {
		return AIAssistantChatTask{}, false, err
	}
	return list[0], true, nil
}

// ListTasksPage loads a bounded page of chat tasks directly from SQLite using
// indexed ordering (newest first), optionally scoped to sessionKey.
func (r *chatTaskRegistry) ListTasksPage(sessionKey string, limit, offset int) ([]AIAssistantChatTask, int, error) {
	if r == nil {
		return nil, 0, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	if err := r.openChatTaskDB(); err != nil {
		return nil, 0, err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()

	var total int
	var rows *sql.Rows
	if sessionKey != "" {
		if err = tx.QueryRow(`SELECT COUNT(*) FROM chat_tasks WHERE session_key = ?`, sessionKey).Scan(&total); err != nil {
			return nil, 0, err
		}
		rows, err = tx.Query(
			`SELECT `+chatTaskColumnsSQL+` FROM chat_tasks WHERE session_key = ?
			 ORDER BY updated_at_unix DESC, id DESC LIMIT ? OFFSET ?`,
			sessionKey, limit, offset,
		)
	} else {
		if err = tx.QueryRow(`SELECT COUNT(*) FROM chat_tasks`).Scan(&total); err != nil {
			return nil, 0, err
		}
		rows, err = tx.Query(
			`SELECT `+chatTaskColumnsSQL+` FROM chat_tasks
			 ORDER BY updated_at_unix DESC, id DESC LIMIT ? OFFSET ?`,
			limit, offset,
		)
	}
	if err != nil {
		return nil, 0, err
	}
	out, err := collectChatTaskRows(tx, rows)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func escapeSQLiteLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (r *chatTaskRegistry) searchSQLite(query string, limit int) ([]AIAssistantChatTask, error) {
	if err := r.openChatTaskDB(); err != nil {
		return nil, err
	}
	var rows *sql.Rows
	var err error
	if utf8.RuneCountInString(query) >= 3 {
		ftsQuery := `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
		rows, err = r.db.Query(`SELECT t.id, t.session_key, t.title, t.prompt, t.status, t.progress, t.question, t.result_text, t.error,
			t.where_we_are, t.next_step, t.open_problems, t.progress_path,
			t.created_at_unix, t.updated_at_unix, t.recovered
			FROM chat_tasks t
			INNER JOIN chat_tasks_fts f ON f.id = t.id
			WHERE chat_tasks_fts MATCH ?
			ORDER BY t.updated_at_unix DESC, t.id DESC
			LIMIT ?`, ftsQuery, limit)
	} else {
		pattern := "%" + escapeSQLiteLike(strings.ToLower(query)) + "%"
		rows, err = r.db.Query(`SELECT `+chatTaskColumnsSQL+`
			FROM chat_tasks
			WHERE lower(title) LIKE ? ESCAPE '\'
			   OR lower(prompt) LIKE ? ESCAPE '\'
			   OR lower(result_text) LIKE ? ESCAPE '\'
			   OR lower(progress) LIKE ? ESCAPE '\'
			   OR lower(question) LIKE ? ESCAPE '\'
			   OR lower(error) LIKE ? ESCAPE '\'
			   OR lower(where_we_are) LIKE ? ESCAPE '\'
			   OR lower(next_step) LIKE ? ESCAPE '\'
			   OR lower(open_problems) LIKE ? ESCAPE '\'
			ORDER BY updated_at_unix DESC, id DESC
			LIMIT ?`,
			pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, limit)
	}
	if err != nil {
		return nil, err
	}
	return collectChatTaskRows(r.db, rows)
}

// Search finds tasks by title, prompt, result, progress, question, error, or
// the where/next/open notes directly via SQLite (FTS5 trigram index for 3+
// rune queries and parameterized SQL LIKE for shorter queries), falling back
// to in-memory scanning only when SQLite storage is unavailable.
func (r *chatTaskRegistry) Search(query string, limit int) []AIAssistantChatTask {
	if r == nil {
		return nil
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	if found, err := r.searchSQLite(query, limit); err == nil {
		return found
	}
	needle := strings.ToLower(query)
	var out []AIAssistantChatTask
	for _, task := range r.List("") {
		blob := strings.ToLower(strings.Join([]string{task.Title, task.Prompt, task.ResultText, task.Progress, task.Question, task.Error, task.WhereWeAre, task.NextStep, task.OpenProblems}, "\n"))
		if strings.Contains(blob, needle) {
			out = append(out, task)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}
