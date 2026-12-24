package guiapp

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Milestone 4: 工作线轻量前置依赖 (depends_on) + 版本化产物交接 (rev/digest/role)
// + 敏感文件拦截（对齐 Multi-Bot 护栏）+ 排队晋升重绑定。

const (
	bubaoArtifactMaxBytes = 50 * 1024 * 1024 // 50 MB，对齐 multibot-design.md §2.5

	bubaoDepStatusWaiting       = "waiting"
	bubaoDepStatusReady         = "ready"
	bubaoDepStatusBlockedFailed = "blocked_failed"
)

const bubaoLineCollabSchema = `
CREATE TABLE IF NOT EXISTS bubao_line_deps (
    line_id TEXT NOT NULL,
    task_path TEXT NOT NULL,
    depends_on_path TEXT NOT NULL,
    required_rev INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'waiting',
    updated_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(line_id, task_path, depends_on_path)
);
CREATE INDEX IF NOT EXISTS idx_bubao_line_deps_upstream ON bubao_line_deps(depends_on_path);

CREATE TABLE IF NOT EXISTS bubao_line_feed (
    id TEXT PRIMARY KEY,
    line_id TEXT NOT NULL,
    task_path TEXT NOT NULL DEFAULT '',
    task_name TEXT NOT NULL DEFAULT '',
    speaker TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'report',
    text TEXT NOT NULL DEFAULT '',
    source_task_path TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bubao_line_feed_line ON bubao_line_feed(line_id, created_at);
`

// BubaoLineArtifactView 是带版本号与指纹的工作线产物视图。
type BubaoLineArtifactView struct {
	LineID           string   `json:"line_id"`
	TaskPath         string   `json:"task_path,omitempty"`
	FileName         string   `json:"file_name"`
	Path             string   `json:"path"`
	Role             string   `json:"role"` // input | artifact
	Rev              int      `json:"rev"`
	Digest           string   `json:"digest,omitempty"`
	Remote           bool     `json:"remote,omitempty"`
	Exists           bool     `json:"exists"`
	Updated          bool     `json:"updated,omitempty"`
	StaleDownstreams []string `json:"stale_downstreams,omitempty"`
	AddedAt          string   `json:"added_at,omitempty"`
}

// BubaoLineDepView 是工作线内一条前置依赖边的视图。
type BubaoLineDepView struct {
	LineID        string `json:"line_id"`
	TaskPath      string `json:"task_path"`
	DependsOnPath string `json:"depends_on_path"`
	RequiredRev   int    `json:"required_rev,omitempty"`
	Status        string `json:"status"` // waiting | ready | blocked_failed
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// BubaoUnlockedDownstream 描述一个因上游完成而自动解锁的下游任务。
type BubaoUnlockedDownstream struct {
	LineID          string                  `json:"line_id"`
	TaskPath        string                  `json:"task_path"`
	Artifacts       []BubaoLineArtifactView `json:"artifacts,omitempty"`
	HandoffSummary  string                  `json:"handoff_summary,omitempty"`
}

// BubaoBlockedDownstream 描述一个因上游失败/取消而被阻断的下游任务。
type BubaoBlockedDownstream struct {
	LineID   string `json:"line_id"`
	TaskPath string `json:"task_path"`
}

// BubaoDepResolutionResult 是上游任务结束后的依赖结算结果。
type BubaoDepResolutionResult struct {
	UpstreamPath  string                    `json:"upstream_path"`
	Status        string                    `json:"status"`
	UnlockedTasks []BubaoUnlockedDownstream `json:"unlocked_tasks,omitempty"`
	BlockedTasks  []string                  `json:"blocked_tasks,omitempty"`
	BlockedItems  []BubaoBlockedDownstream  `json:"blocked_items,omitempty"`
}

func init() {
	// 注册 M3 排队晋升重绑定钩子：bubao-queue-<n> -> real project_path。
	registerBubaoQueuePromoteHook(func(a *App, oldQueueID, newProjectPath string) {
		if a == nil {
			return
		}
		_ = a.bubaoLineRebindTaskPath(oldQueueID, newProjectPath)
	})
}

// migrateBubaoLineCollabSchema 幂等扩展 bubao_lines.db，兼容既有老库。
func migrateBubaoLineCollabSchema(db *sql.DB) error {
	if _, err := db.Exec(bubaoLineCollabSchema); err != nil {
		return err
	}
	type colSpec struct {
		name string
		ddl  string
	}
	cols := []colSpec{
		{name: "rev", ddl: "ALTER TABLE bubao_line_materials ADD COLUMN rev INTEGER NOT NULL DEFAULT 1"},
		{name: "digest", ddl: "ALTER TABLE bubao_line_materials ADD COLUMN digest TEXT NOT NULL DEFAULT ''"},
		{name: "role", ddl: "ALTER TABLE bubao_line_materials ADD COLUMN role TEXT NOT NULL DEFAULT 'artifact'"},
	}
	for _, col := range cols {
		exists, err := sqliteColumnExists(db, "bubao_line_materials", col.name)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := db.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// bubaoIsSensitiveArtifactPath 复用 Multi-Bot 敏感文件外发拦截口径。
func bubaoIsSensitiveArtifactPath(filePath string) (bool, string) {
	cleaned := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/"))
	if cleaned == "" {
		return true, "文件路径为空"
	}
	blockedDirs := []string{"/.ssh/", "/.gnupg/", "/.aws/", "/.azure/", "/.kube/", "/.docker/"}
	for _, seg := range blockedDirs {
		if strings.Contains(cleaned, seg) {
			return true, "安全护栏：禁止共享敏感目录中的文件（" + strings.Trim(seg, "/") + "）"
		}
	}
	base := strings.ToLower(filepath.Base(cleaned))
	blockedNames := []string{".env", ".netrc", "id_rsa", "id_ed25519", "credentials"}
	for _, name := range blockedNames {
		if base == name || strings.HasPrefix(base, ".env.") || strings.Contains(base, "credentials") || strings.Contains(base, "secret") || strings.Contains(base, "token") {
			return true, "安全护栏：禁止共享疑似密钥/凭证文件（" + filepath.Base(filePath) + "）"
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	if ext == ".pem" || ext == ".key" || ext == ".p12" || ext == ".pfx" {
		return true, "安全护栏：禁止共享私钥或证书文件（" + filepath.Base(filePath) + "）"
	}
	if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
		if info.Size() > bubaoArtifactMaxBytes {
			return true, "安全护栏：文件超过 50MB 交付上限，禁止自动交接"
		}
	}
	return false, ""
}

func bubaoComputeFileDigest(filePath string) (string, bool) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return "", false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, bubaoArtifactMaxBytes)); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil))[:16], true
}

func bubaoNormalizeDepKey(path string) string {
	trimmed := strings.TrimSpace(path)
	if bubaoQueuePathIsQueued(trimmed) {
		return strings.ToLower(trimmed)
	}
	return normalizeProjectSessionPath(trimmed)
}

// bubaoLineRebindTaskPath 在排队项晋升成真实任务路径时原子迁移工作线与依赖引用。
func (a *App) bubaoLineRebindTaskPath(oldPath, newPath string) error {
	oldKey := bubaoNormalizeDepKey(oldPath)
	newKey := bubaoNormalizeDepKey(newPath)
	if a == nil || oldKey == "" || newKey == "" || strings.EqualFold(oldKey, newKey) {
		return nil
	}
	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`UPDATE OR IGNORE bubao_line_tasks SET task_path = ? WHERE LOWER(task_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_line_tasks WHERE LOWER(task_path) = LOWER(?)`, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE OR IGNORE bubao_line_deps SET task_path = ? WHERE LOWER(task_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_line_deps WHERE LOWER(task_path) = LOWER(?)`, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE OR IGNORE bubao_line_deps SET depends_on_path = ? WHERE LOWER(depends_on_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_line_deps WHERE LOWER(depends_on_path) = LOWER(?)`, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE bubao_line_materials SET task_path = ? WHERE LOWER(task_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE bubao_line_feed SET task_path = ? WHERE LOWER(task_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE bubao_line_feed SET source_task_path = ? WHERE LOWER(source_task_path) = LOWER(?)`, newKey, oldKey); err != nil {
		return err
	}
	return tx.Commit()
}

// BubaoLineRegisterArtifact 登记或更新一件工作线产物（自动计算版本 rev 与 digest，
// 并返回依赖该上游任务的受影响下游列表）。
func (a *App) BubaoLineRegisterArtifact(lineID, taskPath, filePath, role string) (BubaoLineArtifactView, error) {
	lineID = strings.TrimSpace(lineID)
	filePath = strings.TrimSpace(filePath)
	if a == nil || lineID == "" || filePath == "" {
		return BubaoLineArtifactView{}, errors.New("缺少工作线 ID 或产物路径")
	}
	if blocked, reason := bubaoIsSensitiveArtifactPath(filePath); blocked {
		return BubaoLineArtifactView{}, errors.New(reason)
	}
	filePath = filepath.Clean(filePath)
	role = strings.ToLower(strings.TrimSpace(role))
	if role != "input" {
		role = "artifact"
	}
	taskKey := bubaoNormalizeDepKey(taskPath)
	digest, exists := bubaoComputeFileDigest(filePath)
	nowStr := time.Now().UTC().Format(time.RFC3339)
	fileName := filepath.Base(filePath)

	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return BubaoLineArtifactView{}, err
	}

	var prevRev int
	var prevDigest string
	rowErr := db.QueryRow(
		`SELECT rev, digest FROM bubao_line_materials WHERE line_id = ? AND path = ?`,
		lineID, filePath,
	).Scan(&prevRev, &prevDigest)

	rev := 1
	updated := false
	if rowErr == nil {
		rev = prevRev
		if rev < 1 {
			rev = 1
		}
		if digest != "" && digest != prevDigest {
			rev++
			updated = true
		}
		_, err = db.Exec(
			`UPDATE bubao_line_materials SET task_path = ?, file_name = ?, rev = ?, digest = ?, role = ?, added_at = ? WHERE line_id = ? AND path = ?`,
			taskKey, fileName, rev, digest, role, nowStr, lineID, filePath,
		)
	} else {
		_, err = db.Exec(
			`INSERT INTO bubao_line_materials(line_id, task_path, file_name, path, remote, added_at, rev, digest, role) VALUES(?, ?, ?, ?, 0, ?, ?, ?, ?)`,
			lineID, taskKey, fileName, filePath, nowStr, rev, digest, role,
		)
	}
	if err != nil {
		return BubaoLineArtifactView{}, err
	}

	var stale []string
	if updated && taskKey != "" {
		rows, qErr := db.Query(
			`SELECT task_path FROM bubao_line_deps WHERE line_id = ? AND LOWER(depends_on_path) = LOWER(?)`,
			lineID, taskKey,
		)
		if qErr == nil {
			defer rows.Close()
			for rows.Next() {
				var down string
				if rows.Scan(&down) == nil && strings.TrimSpace(down) != "" {
					stale = append(stale, down)
				}
			}
		}
	}

	return BubaoLineArtifactView{
		LineID:           lineID,
		TaskPath:         taskKey,
		FileName:         fileName,
		Path:             filePath,
		Role:             role,
		Rev:              rev,
		Digest:           digest,
		Exists:           exists,
		Updated:          updated,
		StaleDownstreams: stale,
		AddedAt:          nowStr,
	}, nil
}

// BubaoLineArtifacts 列出工作线内所有版本化产物。
func (a *App) BubaoLineArtifacts(lineID string) ([]BubaoLineArtifactView, error) {
	lineID = strings.TrimSpace(lineID)
	if a == nil || lineID == "" {
		return nil, errors.New("缺少工作线 ID")
	}
	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(
		`SELECT task_path, file_name, path, remote, added_at, rev, digest, role FROM bubao_line_materials WHERE line_id = ? ORDER BY added_at DESC`,
		lineID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BubaoLineArtifactView
	for rows.Next() {
		var item BubaoLineArtifactView
		var remoteInt int
		if err := rows.Scan(&item.TaskPath, &item.FileName, &item.Path, &remoteInt, &item.AddedAt, &item.Rev, &item.Digest, &item.Role); err != nil {
			continue
		}
		item.LineID = lineID
		item.Remote = remoteInt != 0
		if !item.Remote {
			_, statErr := os.Stat(item.Path)
			item.Exists = statErr == nil
		}
		out = append(out, item)
	}
	return out, nil
}

// bubaoLineDepsHasCycle 检测把 taskPath -> deps 写入后是否形成环。
func bubaoLineDepsHasCycle(edges map[string][]string, taskPath string, newDeps []string) bool {
	adj := make(map[string][]string, len(edges)+1)
	for k, v := range edges {
		adj[strings.ToLower(k)] = append([]string(nil), v...)
	}
	tKey := strings.ToLower(taskPath)
	adj[tKey] = nil
	for _, d := range newDeps {
		dKey := strings.ToLower(d)
		if dKey == tKey {
			return true
		}
		adj[tKey] = append(adj[tKey], dKey)
	}
	// DFS 检测从 tKey 出发能否回到 tKey。
	visited := map[string]bool{}
	var dfs func(node string) bool
	dfs = func(node string) bool {
		for _, next := range adj[node] {
			if next == tKey {
				return true
			}
			if !visited[next] {
				visited[next] = true
				if dfs(next) {
					return true
				}
			}
		}
		return false
	}
	return dfs(tKey)
}

// BubaoLineSetDeps 为工作线中的一件任务设置前置依赖（含环检测）。
func (a *App) BubaoLineSetDeps(lineID, taskPath string, dependsOn []string) ([]BubaoLineDepView, error) {
	lineID = strings.TrimSpace(lineID)
	taskKey := bubaoNormalizeDepKey(taskPath)
	if a == nil || lineID == "" || taskKey == "" {
		return nil, errors.New("缺少工作线 ID 或任务路径")
	}
	cleanedDeps := make([]string, 0, len(dependsOn))
	seen := map[string]bool{}
	for _, d := range dependsOn {
		k := bubaoNormalizeDepKey(d)
		if k == "" || seen[strings.ToLower(k)] {
			continue
		}
		seen[strings.ToLower(k)] = true
		cleanedDeps = append(cleanedDeps, k)
	}

	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return nil, err
	}

	// 读取当前工作线全部依赖边做环检测。
	existing := map[string][]string{}
	rows, err := db.Query(`SELECT task_path, depends_on_path FROM bubao_line_deps WHERE line_id = ?`, lineID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tp, dp string
		if rows.Scan(&tp, &dp) == nil {
			existing[strings.ToLower(tp)] = append(existing[strings.ToLower(tp)], strings.ToLower(dp))
		}
	}
	rows.Close()

	if bubaoLineDepsHasCycle(existing, taskKey, cleanedDeps) {
		return nil, errors.New("检测到循环依赖，无法保存（请调整前置任务关系）")
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM bubao_line_deps WHERE line_id = ? AND LOWER(task_path) = LOWER(?)`, lineID, taskKey); err != nil {
		return nil, err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	out := make([]BubaoLineDepView, 0, len(cleanedDeps))
	for _, dep := range cleanedDeps {
		if _, err := tx.Exec(
			`INSERT INTO bubao_line_deps(line_id, task_path, depends_on_path, required_rev, status, updated_at) VALUES(?, ?, ?, 0, ?, ?)`,
			lineID, taskKey, dep, bubaoDepStatusWaiting, nowStr,
		); err != nil {
			return nil, err
		}
		out = append(out, BubaoLineDepView{
			LineID:        lineID,
			TaskPath:      taskKey,
			DependsOnPath: dep,
			Status:        bubaoDepStatusWaiting,
			UpdatedAt:     nowStr,
		})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// BubaoLineListDeps 列出工作线内所有前置依赖关系。
func (a *App) BubaoLineListDeps(lineID string) ([]BubaoLineDepView, error) {
	lineID = strings.TrimSpace(lineID)
	if a == nil || lineID == "" {
		return nil, errors.New("缺少工作线 ID")
	}
	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(
		`SELECT task_path, depends_on_path, required_rev, status, updated_at FROM bubao_line_deps WHERE line_id = ? ORDER BY task_path, depends_on_path`,
		lineID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BubaoLineDepView
	for rows.Next() {
		var d BubaoLineDepView
		d.LineID = lineID
		if rows.Scan(&d.TaskPath, &d.DependsOnPath, &d.RequiredRev, &d.Status, &d.UpdatedAt) == nil {
			out = append(out, d)
		}
	}
	return out, nil
}

// BubaoLineOnUpstreamSettled 在上游任务结束时结算所有依赖它的下游任务：
//   - completed: 标记该边 ready；若下游所有前置边都 ready，则列入 UnlockedTasks 并挂载上游产物摘要
//   - failed / cancelled: 标记该边 blocked_failed，暂停下游并列入 BlockedTasks 等待人工决策
func (a *App) BubaoLineOnUpstreamSettled(upstreamPath, status string) (BubaoDepResolutionResult, error) {
	upKey := bubaoNormalizeDepKey(upstreamPath)
	normStatus := strings.ToLower(strings.TrimSpace(status))
	res := BubaoDepResolutionResult{UpstreamPath: upKey, Status: normStatus}
	if a == nil || upKey == "" {
		return res, nil
	}

	bubaoLineMu.Lock()
	defer bubaoLineMu.Unlock()
	db, err := a.bubaoLineDBLocked()
	if err != nil {
		return res, err
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	newEdgeStatus := bubaoDepStatusBlockedFailed
	if normStatus == mcpStatusCompleted || normStatus == "done" {
		newEdgeStatus = bubaoDepStatusReady
	}

	// 查所有直接受影响的 (line_id, task_path)。
	type pair struct {
		lineID   string
		taskPath string
	}
	var affected []pair
	rows, err := db.Query(
		`SELECT line_id, task_path FROM bubao_line_deps WHERE LOWER(depends_on_path) = LOWER(?)`,
		upKey,
	)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var p pair
		if rows.Scan(&p.lineID, &p.taskPath) == nil {
			affected = append(affected, p)
		}
	}
	rows.Close()
	if len(affected) == 0 {
		return res, nil
	}

	if _, err := db.Exec(
		`UPDATE bubao_line_deps SET status = ?, updated_at = ? WHERE LOWER(depends_on_path) = LOWER(?)`,
		newEdgeStatus, nowStr, upKey,
	); err != nil {
		return res, err
	}

	if newEdgeStatus == bubaoDepStatusBlockedFailed {
		for _, p := range affected {
			res.BlockedTasks = append(res.BlockedTasks, p.taskPath)
			res.BlockedItems = append(res.BlockedItems, BubaoBlockedDownstream{
				LineID:   p.lineID,
				TaskPath: p.taskPath,
			})
		}
		return res, nil
	}

	// 检查每个受影响的下游是否所有前置依赖都已 ready。
	for _, p := range affected {
		var unready int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM bubao_line_deps WHERE line_id = ? AND LOWER(task_path) = LOWER(?) AND status != ?`,
			p.lineID, p.taskPath, bubaoDepStatusReady,
		).Scan(&unready); err != nil || unready > 0 {
			continue
		}
		// 收集本工作线上游已登记的产物，生成交接摘要。
		var artifacts []BubaoLineArtifactView
		aRows, aErr := db.Query(
			`SELECT task_path, file_name, path, rev, digest, role, added_at FROM bubao_line_materials WHERE line_id = ? AND role = 'artifact' ORDER BY added_at DESC LIMIT 12`,
			p.lineID,
		)
		if aErr == nil {
			for aRows.Next() {
				var art BubaoLineArtifactView
				art.LineID = p.lineID
				if aRows.Scan(&art.TaskPath, &art.FileName, &art.Path, &art.Rev, &art.Digest, &art.Role, &art.AddedAt) == nil {
					if blocked, _ := bubaoIsSensitiveArtifactPath(art.Path); !blocked {
						artifacts = append(artifacts, art)
					}
				}
			}
			aRows.Close()
		}
		var lines []string
		for _, art := range artifacts {
			lines = append(lines, fmt.Sprintf("- %s (v%d): %s", art.FileName, art.Rev, art.Path))
		}
		summary := ""
		if len(lines) > 0 {
			summary = "上游交付产物（只读参考）：\n" + strings.Join(lines, "\n")
		}
		res.UnlockedTasks = append(res.UnlockedTasks, BubaoUnlockedDownstream{
			LineID:         p.lineID,
			TaskPath:       p.taskPath,
			Artifacts:      artifacts,
			HandoffSummary: summary,
		})
	}
	return res, nil
}
