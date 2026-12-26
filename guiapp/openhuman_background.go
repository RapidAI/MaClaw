package guiapp

// openhuman_background.go wires the background engines (MemoryTree seal,
// Subconscious, AutoFetch) into the GUI App lifecycle.
//
// These engines run as background goroutines and are started after the
// interaction infrastructure is ready (not at cold startup).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/memory/tree"
	_ "modernc.org/sqlite"
)

// --- C1: Memory Tree Seal Scheduler ---

// startMemoryTreeSealScheduler runs daily/weekly/monthly seal jobs.
// Called from initOpenHumanModules after memory store is available.
func (a *App) startMemoryTreeSealScheduler() {
	// Wait for memory store to be available (it's lazy-initialized)
	for i := 0; i < 60; i++ {
		if a.memoryStore != nil {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if a.memoryStore == nil {
		log.Printf("[memory-tree] memory store not available after 5 minutes, seal scheduler not started")
		return
	}

	storePath := filepath.Join(corelib.MaclawDataDir(), "memory_tree")
	if err := os.MkdirAll(storePath, 0755); err != nil {
		log.Printf("[memory-tree] failed to create dir: %v", err)
		return
	}

	store, err := newSQLiteTreeStore(storePath)
	if err != nil {
		log.Printf("[memory-tree] failed to open sqlite store: %v", err)
		return
	}
	config := tree.DefaultSealConfig()

	// Use LLM summarizer if available, otherwise concatenate
	var summarizer tree.Summarizer
	if a.isMaclawLLMConfigured() {
		summarizer = func(content string) (string, error) {
			return a.llmSummarizeForTree(content)
		}
	}

	sealer := tree.NewSealer(store, summarizer, config)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		defer func() { _ = store.Close() }()
		// Initial seal on startup (catch up on missed seals)
		initTimer := time.NewTimer(2 * time.Minute)
		select {
		case <-ctx.Done():
			initTimer.Stop()
			return
		case <-initTimer.C:
		}

		yesterday := time.Now().Add(-24 * time.Hour)
		if n, err := sealer.SealDaily(yesterday); err == nil && n > 0 {
			log.Printf("[memory-tree] startup: sealed %d daily nodes for yesterday", n)
		}

		// Periodic seal: check every 6 hours
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			now := time.Now()
			// Daily seal for yesterday
			if n, _ := sealer.SealDaily(now.Add(-24 * time.Hour)); n > 0 {
				log.Printf("[memory-tree] sealed %d daily nodes", n)
			}
			// Weekly seal on Mondays
			if now.Weekday() == time.Monday {
				weekStart := now.Add(-7 * 24 * time.Hour)
				if n, _ := sealer.SealWeekly(weekStart); n > 0 {
					log.Printf("[memory-tree] sealed %d weekly nodes", n)
				}
			}
			// Monthly seal on 1st
			if now.Day() == 1 {
				monthStart := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, now.Location())
				if n, _ := sealer.SealMonthly(monthStart); n > 0 {
					log.Printf("[memory-tree] sealed %d monthly nodes", n)
				}
			}
		}
	}()
	log.Printf("[memory-tree] seal scheduler started")
}

// llmSummarizeForTree uses the configured LLM to summarize content for tree sealing.
func (a *App) llmSummarizeForTree(content string) (string, error) {
	cfg := a.GetMaclawLLMConfig()
	if cfg.URL == "" || cfg.Model == "" {
		return "", nil
	}
	// Truncate input to avoid exceeding context
	runes := []rune(content)
	if len(runes) > 8000 {
		content = string(runes[:8000]) + "\n...(truncated)"
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": agent.AppendResponseLanguageRules("你是一个知识摘要助手。请将以下内容压缩为简洁的摘要（≤500字），保留关键事实、决策和数据。", a.GetCurrentLanguage())},
		map[string]string{"role": "user", "content": content},
	}
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{Caller: "memory-tree-background"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, a.managers.HTTPClient(), 30*time.Second)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

// --- C2: Subconscious Engine Startup ---

// startSubconsciousEngine initializes and starts the background reflection engine.
func (a *App) startSubconsciousEngine() {
	// Wait for memory store to be available
	for i := 0; i < 60; i++ {
		if a.memoryStore != nil {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if a.memoryStore == nil {
		return
	}
	cfg := memory.DefaultSubconsciousConfig()
	engine := memory.NewSubconsciousEngine(a.memoryStore, cfg)
	// Subsystems will be wired when LLM-based implementations are available.
	// For now the engine runs but subsystems are nil (no-op ticks).
	engine.Start()
	a.ohModules.subconsciousEngine = engine
	log.Printf("[subconscious] engine started (interval=%s)", cfg.Interval)
}

// --- C3: AutoFetch Engine with RSS Connector ---

// startAutoFetchEngine initializes the auto-fetch engine with configured connectors.
func (a *App) startAutoFetchEngine() {
	cfg, err := a.LoadConfig()
	if err != nil || !cfg.AutoFetchEnabled {
		return
	}

	interval := 20 * time.Minute
	if cfg.AutoFetchIntervalMin > 0 {
		interval = time.Duration(cfg.AutoFetchIntervalMin) * time.Minute
	}

	sink := func(items []agent.DataItem) error {
		if a.memoryStore == nil {
			return nil
		}
		for _, item := range items {
			tags := append(append([]string{}, item.Tags...), "auto_fetch", item.Source)
			identityTagCount := len(tags)
			if strings.TrimSpace(item.URL) != "" {
				tags = append(tags, "url:"+strings.TrimSpace(item.URL))
				identityTagCount = 3
			}
			_, _ = a.memoryStore.UpsertProjectKnowledge(memory.ProjectKnowledgeUpsertOptions{
				Title:            item.Title,
				Content:          item.Title + "\n\n" + item.Content,
				Tags:             tags,
				IdentityTagCount: identityTagCount,
				Scope:            memory.ScopeProject,
				SourceType:       item.Source,
				SourceURL:        item.URL,
			})
		}
		return nil
	}

	engine := agent.NewAutoFetchEngine(sink, interval)

	// Add RSS connector if configured
	if len(cfg.AutoFetchRSSFeeds) > 0 {
		engine.AddConnector(&rssConnector{feeds: cfg.AutoFetchRSSFeeds})
	}

	// Add file watch connector if configured
	if len(cfg.AutoFetchWatchDirs) > 0 {
		engine.AddConnector(&fileWatchConnector{dirs: cfg.AutoFetchWatchDirs})
	}

	engine.Start()
	a.ohModules.autoFetchEngine = engine
	log.Printf("[auto-fetch] engine started (interval=%s, connectors=%d)", interval, len(cfg.AutoFetchRSSFeeds)+len(cfg.AutoFetchWatchDirs))
}

// --- RSS Connector ---

type rssConnector struct {
	feeds []string
}

func (c *rssConnector) Name() string       { return "rss" }
func (c *rssConnector) IsConfigured() bool { return len(c.feeds) > 0 }
func (c *rssConnector) FetchNew(ctx context.Context, since time.Time) ([]agent.DataItem, error) {
	// Minimal RSS fetch implementation — reads each feed URL and extracts items.
	// Full XML parsing would use encoding/xml; for now we do a simple title extraction.
	var items []agent.DataItem
	for _, feedURL := range c.feeds {
		fetched := fetchRSSFeed(ctx, feedURL, since)
		items = append(items, fetched...)
	}
	return items, nil
}

func fetchRSSFeed(ctx context.Context, feedURL string, since time.Time) []agent.DataItem {
	// Lightweight RSS fetch — uses the existing web fetch infrastructure.
	// In production this would use encoding/xml to parse RSS/Atom properly.
	// For now, return empty (connector is registered but passive until
	// a proper RSS parser is added).
	_ = ctx
	_ = feedURL
	_ = since
	return nil
}

// --- File Watch Connector ---

type fileWatchConnector struct {
	dirs []string
}

func (c *fileWatchConnector) Name() string       { return "file_watch" }
func (c *fileWatchConnector) IsConfigured() bool { return len(c.dirs) > 0 }
func (c *fileWatchConnector) FetchNew(ctx context.Context, since time.Time) ([]agent.DataItem, error) {
	var items []agent.DataItem
	for _, dir := range c.dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			info, err := entry.Info()
			if err != nil || info.ModTime().Before(since) {
				continue
			}
			// Only process text files
			name := entry.Name()
			if !isTextFile(name) {
				continue
			}
			path := filepath.Join(dir, name)
			content, err := os.ReadFile(path)
			if err != nil || len(content) == 0 {
				continue
			}
			// Truncate large files
			text := string(content)
			if len([]rune(text)) > 2000 {
				text = string([]rune(text)[:2000]) + "\n..."
			}
			items = append(items, agent.DataItem{
				Source:    "file_watch",
				Title:     name,
				Content:   text,
				Timestamp: info.ModTime(),
				Tags:      []string{filepath.Ext(name)},
			})
		}
	}
	return items, nil
}

func isTextFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".csv", ".log":
		return true
	}
	return false
}

// --- SQLite-based relational TreeStore implementation (replaces legacy per-file JSON scans) ---

type sqliteTreeStore struct {
	mu sync.Mutex
	db *sql.DB
}

func newSQLiteTreeStore(dir string) (*sqliteTreeStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "memory_tree.db")
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS memory_tree_nodes (
			id TEXT PRIMARY KEY,
			level INTEGER NOT NULL DEFAULT 0,
			content TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL DEFAULT '',
			parent_id TEXT NOT NULL DEFAULT '',
			created_at_ns INTEGER NOT NULL DEFAULT 0,
			sealed_at_ns INTEGER NOT NULL DEFAULT 0,
			token_count INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS memory_tree_children (
			node_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			child_id TEXT NOT NULL,
			PRIMARY KEY (node_id, seq),
			FOREIGN KEY (node_id) REFERENCES memory_tree_nodes(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS memory_tree_tags (
			node_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			tag TEXT NOT NULL,
			PRIMARY KEY (node_id, seq),
			FOREIGN KEY (node_id) REFERENCES memory_tree_nodes(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_tree_nodes_level_created ON memory_tree_nodes(level, created_at_ns)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_tree_nodes_parent ON memory_tree_nodes(parent_id)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("memory tree schema: %w", err)
		}
	}
	s := &sqliteTreeStore{db: db}
	s.migrateLegacyJSONFiles(dir)
	return s, nil
}

func (s *sqliteTreeStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// migrateLegacyJSONFiles imports any pre-existing per-node .json files into
// SQLite once and renames them to .json.migrated so subsequent startups are O(1).
func (s *sqliteTreeStore) migrateLegacyJSONFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var node tree.TreeNode
		if err := json.Unmarshal(data, &node); err != nil || strings.TrimSpace(node.ID) == "" {
			continue
		}
		if err := s.Save(&node); err == nil {
			_ = os.Rename(path, path+".migrated")
		}
	}
}

func (s *sqliteTreeStore) Save(node *tree.TreeNode) error {
	if s == nil || s.db == nil || node == nil || strings.TrimSpace(node.ID) == "" {
		return fmt.Errorf("invalid tree node")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var createdNS, sealedNS int64
	if !node.CreatedAt.IsZero() {
		createdNS = node.CreatedAt.UTC().UnixNano()
	}
	if !node.SealedAt.IsZero() {
		sealedNS = node.SealedAt.UTC().UnixNano()
	}
	if _, err := tx.Exec(`INSERT INTO memory_tree_nodes
		(id, level, content, source, topic, parent_id, created_at_ns, sealed_at_ns, token_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			level=excluded.level,
			content=excluded.content,
			source=excluded.source,
			topic=excluded.topic,
			parent_id=excluded.parent_id,
			created_at_ns=excluded.created_at_ns,
			sealed_at_ns=excluded.sealed_at_ns,
			token_count=excluded.token_count`,
		node.ID, int(node.Level), node.Content, node.Source, node.Topic, node.ParentID,
		createdNS, sealedNS, node.TokenCount); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM memory_tree_children WHERE node_id = ?`, node.ID); err != nil {
		return err
	}
	if len(node.Children) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO memory_tree_children(node_id, seq, child_id) VALUES (?, ?, ?)`)
		if err != nil {
			return err
		}
		for i, cid := range node.Children {
			if _, err := stmt.Exec(node.ID, i, cid); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if _, err := tx.Exec(`DELETE FROM memory_tree_tags WHERE node_id = ?`, node.ID); err != nil {
		return err
	}
	if len(node.Tags) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO memory_tree_tags(node_id, seq, tag) VALUES (?, ?, ?)`)
		if err != nil {
			return err
		}
		for i, tag := range node.Tags {
			if _, err := stmt.Exec(node.ID, i, tag); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

func (s *sqliteTreeStore) hydrateNodes(nodes []*tree.TreeNode) error {
	if len(nodes) == 0 {
		return nil
	}
	byID := make(map[string]*tree.TreeNode, len(nodes))
	args := make([]any, 0, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
		args = append(args, n.ID)
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(args)), ",")
	cRows, err := s.db.Query(`SELECT node_id, child_id FROM memory_tree_children WHERE node_id IN (`+placeholders+`) ORDER BY node_id, seq`, args...)
	if err != nil {
		return err
	}
	for cRows.Next() {
		var nid, cid string
		if err := cRows.Scan(&nid, &cid); err != nil {
			_ = cRows.Close()
			return err
		}
		if n := byID[nid]; n != nil {
			n.Children = append(n.Children, cid)
		}
	}
	_ = cRows.Close()

	tRows, err := s.db.Query(`SELECT node_id, tag FROM memory_tree_tags WHERE node_id IN (`+placeholders+`) ORDER BY node_id, seq`, args...)
	if err != nil {
		return err
	}
	for tRows.Next() {
		var nid, tag string
		if err := tRows.Scan(&nid, &tag); err != nil {
			_ = tRows.Close()
			return err
		}
		if n := byID[nid]; n != nil {
			n.Tags = append(n.Tags, tag)
		}
	}
	_ = tRows.Close()
	return nil
}

func (s *sqliteTreeStore) queryNodes(query string, args ...any) ([]*tree.TreeNode, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var out []*tree.TreeNode
	for rows.Next() {
		var n tree.TreeNode
		var level int
		var createdNS, sealedNS int64
		if err := rows.Scan(&n.ID, &level, &n.Content, &n.Source, &n.Topic, &n.ParentID, &createdNS, &sealedNS, &n.TokenCount); err != nil {
			_ = rows.Close()
			return nil, err
		}
		n.Level = tree.TreeLevel(level)
		if createdNS != 0 {
			n.CreatedAt = time.Unix(0, createdNS).UTC()
		}
		if sealedNS != 0 {
			n.SealedAt = time.Unix(0, sealedNS).UTC()
		}
		out = append(out, &n)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if err := s.hydrateNodes(out); err != nil {
		return nil, err
	}
	return out, nil
}

const memoryTreeSelectCols = `id, level, content, source, topic, parent_id, created_at_ns, sealed_at_ns, token_count`

func (s *sqliteTreeStore) Get(id string) (*tree.TreeNode, error) {
	nodes, err := s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, os.ErrNotExist
	}
	return nodes[0], nil
}

func (s *sqliteTreeStore) ListByLevel(level tree.TreeLevel) ([]*tree.TreeNode, error) {
	return s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE level = ? ORDER BY created_at_ns`, int(level))
}

func (s *sqliteTreeStore) ListByLevelAndDate(level tree.TreeLevel, from, to time.Time) ([]*tree.TreeNode, error) {
	return s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE level = ? AND created_at_ns >= ? AND created_at_ns < ? ORDER BY created_at_ns`,
		int(level), from.UTC().UnixNano(), to.UTC().UnixNano())
}

func (s *sqliteTreeStore) ListChildren(parentID string) ([]*tree.TreeNode, error) {
	return s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE parent_id = ? ORDER BY created_at_ns`, parentID)
}

func (s *sqliteTreeStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM memory_tree_nodes WHERE id = ?`, id)
	return err
}

func (s *sqliteTreeStore) Search(query string, maxResults int) ([]*tree.TreeNode, error) {
	like := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
	if maxResults > 0 {
		return s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE lower(content) LIKE ? ORDER BY created_at_ns DESC LIMIT ?`, like, maxResults)
	}
	return s.queryNodes(`SELECT `+memoryTreeSelectCols+` FROM memory_tree_nodes WHERE lower(content) LIKE ? ORDER BY created_at_ns DESC`, like)
}

// --- C4: ForkContext integration for CodingSubAgent ---
// The ForkableContext is created once per orchestrator run (shared system prompt
// + tool definitions), and each task gets a Fork with its own conversation.
// This enables KV-cache reuse across tasks when the LLM provider supports it.

// buildCodingSubAgentForkablePrefix constructs the shared prefix for coding tasks.
// This includes the coding system prompt and tool definitions — content that is
// identical across all tasks in an orchestrator run.
func buildCodingSubAgentForkablePrefix(systemPrompt string) []interface{} {
	return []interface{}{
		map[string]string{"role": "system", "content": systemPrompt},
	}
}
