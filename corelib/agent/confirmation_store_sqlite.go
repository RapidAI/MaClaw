package agent

// confirmation_store_sqlite.go implements SQLite persistence for the
// pre-execution confirmation store. {name}.json is only the pre-migration
// file: the first successful read copies it once into the database and then
// removes it. Mutations persist per-item rows instead of rewriting one JSON
// document, so updates are incremental and fields are directly queryable.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/fileutil"

	_ "modernc.org/sqlite"
)

func confirmationStorePaths(storePath string) (jsonPath, dbPath string) {
	storePath = strings.TrimSpace(storePath)
	if storePath == "" {
		return "", ""
	}
	info, err := os.Stat(storePath)
	if err == nil && info.IsDir() {
		return "", filepath.Join(storePath, "confirmations.db")
	}
	if strings.EqualFold(filepath.Ext(storePath), ".json") {
		return storePath, strings.TrimSuffix(storePath, filepath.Ext(storePath)) + ".db"
	}
	return "", storePath
}

func openConfirmationDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	}
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS confirmations (
  user_id TEXT PRIMARY KEY,
  id TEXT NOT NULL DEFAULT '',
  original_text TEXT NOT NULL DEFAULT '',
  resume_text TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  task_type TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL DEFAULT '',
  last_project_path TEXT NOT NULL DEFAULT '',
  enhanced_summary TEXT NOT NULL DEFAULT '',
  enhanced_instruction TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS confirmation_lists (
  user_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  position INTEGER NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (user_id, kind, position)
);
CREATE TABLE IF NOT EXISTS confirmation_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);`); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func importConfirmationJSON(db *sql.DB, jsonPath string) error {
	var marker string
	err := db.QueryRow(`SELECT value FROM confirmation_meta WHERE key = 'legacy_import'`).Scan(&marker)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if marker == "1" {
		return nil
	}
	if jsonPath == "" {
		return markConfirmationsImported(db)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		if os.IsNotExist(err) {
			return markConfirmationsImported(db)
		}
		// Unreadable legacy JSON must not replace rows already stored.
		return nil
	}
	var snapshot confirmationSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		// A torn legacy file must not replace rows already stored.
		_ = os.Remove(jsonPath + ".tmp")
		return nil
	}
	if err := writeConfirmations(db, snapshot.Items, true); err != nil {
		return err
	}
	removeConfirmationJSON(jsonPath)
	return nil
}

func markConfirmationsImported(db *sql.DB) error {
	_, err := db.Exec(`INSERT INTO confirmation_meta(key, value) VALUES('legacy_import','1') ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
	return err
}

// confirmationLegacySeal reports whether this save may record the import and
// remove the pre-migration file. A readable file that has not been copied
// stays, so the next open can still import it.
func confirmationLegacySeal(db *sql.DB, jsonPath string) bool {
	var marker string
	err := db.QueryRow(`SELECT value FROM confirmation_meta WHERE key = 'legacy_import'`).Scan(&marker)
	if err == nil && marker == "1" {
		return true
	}
	return !confirmationLegacyPending(jsonPath)
}

func confirmationLegacyPending(path string) bool {
	return fileutil.LegacyImportPending(path, func(data []byte) bool {
		var snapshot confirmationSnapshot
		err := json.Unmarshal(data, &snapshot)
		return err == nil
	})
}

type confirmationRow struct {
	id                  string
	originalText        string
	resumeText          string
	summary             string
	taskType            string
	status              string
	createdAt           string
	updatedAt           string
	lastProjectPath     string
	enhancedSummary     string
	enhancedInstruction string
}

func confirmationStringsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeConfirmations(db *sql.DB, items map[string]*PendingConfirmation, mark bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}

	existing := make(map[string]confirmationRow)
	rows, err := tx.Query(`SELECT user_id, id, original_text, resume_text, summary, task_type, status, created_at, updated_at,
		last_project_path, enhanced_summary, enhanced_instruction FROM confirmations`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for rows.Next() {
		var userID string
		var row confirmationRow
		if err := rows.Scan(
			&userID, &row.id, &row.originalText, &row.resumeText, &row.summary, &row.taskType, &row.status,
			&row.createdAt, &row.updatedAt, &row.lastProjectPath, &row.enhancedSummary, &row.enhancedInstruction,
		); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return err
		}
		existing[userID] = row
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return err
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}

	existingLists := make(map[string]map[string][]string)
	listRows, err := tx.Query(`SELECT user_id, kind, value FROM confirmation_lists ORDER BY user_id, kind, position`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for listRows.Next() {
		var userID, kind, value string
		if err := listRows.Scan(&userID, &kind, &value); err != nil {
			_ = listRows.Close()
			_ = tx.Rollback()
			return err
		}
		byKind := existingLists[userID]
		if byKind == nil {
			byKind = make(map[string][]string)
			existingLists[userID] = byKind
		}
		byKind[kind] = append(byKind[kind], value)
	}
	if err := listRows.Err(); err != nil {
		_ = listRows.Close()
		_ = tx.Rollback()
		return err
	}
	if err := listRows.Close(); err != nil {
		_ = tx.Rollback()
		return err
	}

	kept := make(map[string]struct{}, len(items))
	var itemStmt *sql.Stmt
	var listDelKindStmt *sql.Stmt
	var listStmt *sql.Stmt
	defer func() {
		if itemStmt != nil {
			_ = itemStmt.Close()
		}
		if listDelKindStmt != nil {
			_ = listDelKindStmt.Close()
		}
		if listStmt != nil {
			_ = listStmt.Close()
		}
	}()

	for userID, item := range items {
		if item == nil || strings.TrimSpace(userID) == "" {
			continue
		}
		kept[userID] = struct{}{}
		want := confirmationRow{
			id:                  item.ID,
			originalText:        item.OriginalText,
			resumeText:          item.ResumeText,
			summary:             item.Summary,
			taskType:            item.TaskType,
			status:              item.Status.String(),
			createdAt:           formatConfirmationTime(item.CreatedAt),
			updatedAt:           formatConfirmationTime(item.UpdatedAt),
			lastProjectPath:     item.LastProjectPath,
			enhancedSummary:     item.EnhancedSummary,
			enhancedInstruction: item.EnhancedInstruction,
		}
		if prev, ok := existing[userID]; !ok || prev != want {
			if itemStmt == nil {
				itemStmt, err = tx.Prepare(`INSERT INTO confirmations(
					user_id, id, original_text, resume_text, summary, task_type, status, created_at, updated_at,
					last_project_path, enhanced_summary, enhanced_instruction) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
					ON CONFLICT(user_id) DO UPDATE SET
						id = excluded.id,
						original_text = excluded.original_text,
						resume_text = excluded.resume_text,
						summary = excluded.summary,
						task_type = excluded.task_type,
						status = excluded.status,
						created_at = excluded.created_at,
						updated_at = excluded.updated_at,
						last_project_path = excluded.last_project_path,
						enhanced_summary = excluded.enhanced_summary,
						enhanced_instruction = excluded.enhanced_instruction`)
				if err != nil {
					_ = tx.Rollback()
					return err
				}
			}
			if _, err := itemStmt.Exec(
				userID, want.id, want.originalText, want.resumeText, want.summary, want.taskType, want.status,
				want.createdAt, want.updatedAt, want.lastProjectPath, want.enhancedSummary, want.enhancedInstruction,
			); err != nil {
				_ = tx.Rollback()
				return err
			}
		}

		lists := []struct {
			kind   string
			values []string
		}{
			{"target_paths", item.TargetPaths},
			{"planned_actions", item.PlannedActions},
			{"risk_flags", item.RiskFlags},
			{"revision_hints", item.RevisionHints},
		}
		prevByKind := existingLists[userID]
		for _, list := range lists {
			if confirmationStringsEqual(prevByKind[list.kind], list.values) {
				continue
			}
			if len(prevByKind[list.kind]) > 0 {
				if listDelKindStmt == nil {
					listDelKindStmt, err = tx.Prepare(`DELETE FROM confirmation_lists WHERE user_id = ? AND kind = ?`)
					if err != nil {
						_ = tx.Rollback()
						return err
					}
				}
				if _, err := listDelKindStmt.Exec(userID, list.kind); err != nil {
					_ = tx.Rollback()
					return err
				}
			}
			for i, value := range list.values {
				if listStmt == nil {
					listStmt, err = tx.Prepare(`INSERT INTO confirmation_lists(user_id, kind, position, value) VALUES(?,?,?,?)`)
					if err != nil {
						_ = tx.Rollback()
						return err
					}
				}
				if _, err := listStmt.Exec(userID, list.kind, i, value); err != nil {
					_ = tx.Rollback()
					return err
				}
			}
		}
	}

	var deleteUserListsStmt *sql.Stmt
	var deleteUserStmt *sql.Stmt
	defer func() {
		if deleteUserListsStmt != nil {
			_ = deleteUserListsStmt.Close()
		}
		if deleteUserStmt != nil {
			_ = deleteUserStmt.Close()
		}
	}()
	for userID := range existingLists {
		if _, ok := kept[userID]; ok {
			continue
		}
		if deleteUserListsStmt == nil {
			deleteUserListsStmt, err = tx.Prepare(`DELETE FROM confirmation_lists WHERE user_id = ?`)
			if err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if _, err := deleteUserListsStmt.Exec(userID); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	for userID := range existing {
		if _, ok := kept[userID]; ok {
			continue
		}
		if deleteUserStmt == nil {
			deleteUserStmt, err = tx.Prepare(`DELETE FROM confirmations WHERE user_id = ?`)
			if err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if _, err := deleteUserStmt.Exec(userID); err != nil {
			_ = tx.Rollback()
			return err
		}
	}

	if mark {
		if _, err := tx.Exec(`INSERT INTO confirmation_meta(key, value) VALUES('legacy_import','1') ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func readConfirmations(db *sql.DB) (map[string]*PendingConfirmation, error) {
	rows, err := db.Query(`SELECT user_id, id, original_text, resume_text, summary, task_type, status, created_at, updated_at,
		last_project_path, enhanced_summary, enhanced_instruction FROM confirmations`)
	if err != nil {
		return nil, err
	}
	items := map[string]*PendingConfirmation{}
	for rows.Next() {
		var item PendingConfirmation
		var userID, status, created, updated string
		if err := rows.Scan(&userID, &item.ID, &item.OriginalText, &item.ResumeText, &item.Summary, &item.TaskType, &status, &created, &updated,
			&item.LastProjectPath, &item.EnhancedSummary, &item.EnhancedInstruction); err != nil {
			_ = rows.Close()
			return nil, err
		}
		item.UserID = userID
		item.Status = NormalizeConfirmationStatus(status)
		item.CreatedAt = parseConfirmationTime(created)
		item.UpdatedAt = parseConfirmationTime(updated)
		items[userID] = &item
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	listRows, err := db.Query(`SELECT user_id, kind, value FROM confirmation_lists ORDER BY user_id, kind, position`)
	if err != nil {
		return nil, err
	}
	defer listRows.Close()
	for listRows.Next() {
		var userID, kind, value string
		if err := listRows.Scan(&userID, &kind, &value); err != nil {
			return nil, err
		}
		item := items[userID]
		if item == nil {
			continue
		}
		switch kind {
		case "target_paths":
			item.TargetPaths = append(item.TargetPaths, value)
		case "planned_actions":
			item.PlannedActions = append(item.PlannedActions, value)
		case "risk_flags":
			item.RiskFlags = append(item.RiskFlags, value)
		case "revision_hints":
			item.RevisionHints = append(item.RevisionHints, value)
		}
	}
	return items, listRows.Err()
}

func saveConfirmations(storePath string, items map[string]*PendingConfirmation) error {
	_, dbPath := confirmationStorePaths(storePath)
	if dbPath == "" {
		return nil
	}
	db, err := openConfirmationDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	jsonPath, _ := confirmationStorePaths(storePath)
	seal := confirmationLegacySeal(db, jsonPath)
	if err := writeConfirmations(db, items, seal); err != nil {
		return err
	}
	if seal && jsonPath != "" {
		removeConfirmationJSON(jsonPath)
	}
	return nil
}

func loadConfirmations(storePath string) (map[string]*PendingConfirmation, error) {
	jsonPath, dbPath := confirmationStorePaths(storePath)
	if dbPath == "" {
		return nil, nil
	}
	if !confirmationFileExists(dbPath) && (jsonPath == "" || !confirmationFileExists(jsonPath)) {
		return nil, nil
	}
	db, err := openConfirmationDB(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	_ = importConfirmationJSON(db, jsonPath)
	return readConfirmations(db)
}

func removeConfirmationJSON(jsonPath string) {
	if err := os.Remove(jsonPath); err != nil && !os.IsNotExist(err) {
		return
	}
	_ = os.Remove(jsonPath + ".tmp")
}

func confirmationFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func formatConfirmationTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseConfirmationTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed
	}
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}
