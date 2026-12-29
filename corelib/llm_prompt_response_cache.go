package corelib

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const llmPromptResponseCacheDBFile = "llm_prompt_response_cache.db"

const llmPromptResponseCacheSchema = `
CREATE TABLE IF NOT EXISTS llm_prompt_response_cache (
	key TEXT PRIMARY KEY,
	body BLOB NOT NULL,
	expires_at_ns INTEGER NOT NULL,
	last_used_ns INTEGER NOT NULL,
	size INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_llm_prompt_cache_expires ON llm_prompt_response_cache(expires_at_ns);
CREATE INDEX IF NOT EXISTS idx_llm_prompt_cache_lru ON llm_prompt_response_cache(last_used_ns);
`

type LLMPromptResponseCache struct {
	dir      string
	mu       sync.Mutex
	dbMu     sync.Mutex
	db       *sql.DB
	entries  map[string]*LLMPromptResponseCacheEntry
	inflight map[string]*llmPromptResponseCacheFlight
	hits     int64
	misses   int64
	// waiterHook, when set, runs after a caller attaches to an existing
	// flight and before it waits. Production leaves it nil. Tests use it
	// to release the leader only once the second caller is on that flight.
	waiterHook func()
	// lastMaintainUnix gates opportunistic background maintenance.
	lastMaintainUnix  int64
	legacyJSONClean   bool
	legacyTempCleaned atomic.Bool
}

type LLMPromptResponseCacheEntry struct {
	Key           string    `json:"key"`
	Body          []byte    `json:"body"`
	ExpiresAt     time.Time `json:"expires_at"`
	LastUsed      time.Time `json:"last_used"`
	Size          int64     `json:"size"`
	lastDiskTouch time.Time
}

// LLMPromptResponseCacheStatus reports local cache counters and occupancy.
type LLMPromptResponseCacheStatus struct {
	Dir           string `json:"dir"`
	MemoryEntries int    `json:"memory_entries"`
	MemoryBytes   int64  `json:"memory_bytes"`
	Hits          int64  `json:"hits"`
	Misses        int64  `json:"misses"`
}

type llmPromptResponseCacheFlight struct {
	done   chan struct{}
	body   []byte
	stored bool
	err    error
}

func NewLLMPromptResponseCache(dir string) *LLMPromptResponseCache {
	return &LLMPromptResponseCache{dir: dir, entries: make(map[string]*LLMPromptResponseCacheEntry), inflight: make(map[string]*llmPromptResponseCacheFlight)}
}

// Close releases the underlying SQLite handle if open.
func (c *LLMPromptResponseCache) Close() error {
	if c == nil {
		return nil
	}
	c.dbMu.Lock()
	db := c.db
	c.db = nil
	c.dbMu.Unlock()
	if db == nil {
		return nil
	}
	return db.Close()
}

func (c *LLMPromptResponseCache) diskDBPath() string {
	return filepath.Join(c.dir, llmPromptResponseCacheDBFile)
}

func (c *LLMPromptResponseCache) openDiskDB(create bool) (*sql.DB, error) {
	if !c.hasDir() {
		return nil, os.ErrInvalid
	}
	c.dbMu.Lock()
	defer c.dbMu.Unlock()
	if c.db != nil {
		return c.db, nil
	}
	dbPath := c.diskDBPath()
	if !create {
		if _, err := os.Stat(dbPath); err != nil {
			return nil, err
		}
	} else {
		if err := os.MkdirAll(c.dir, 0o755); err != nil {
			return nil, err
		}
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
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
	if _, err := db.Exec(llmPromptResponseCacheSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	c.db = db
	return db, nil
}

func (c *LLMPromptResponseCache) Get(key string, cfg LLMPromptCacheConfig) ([]byte, bool) {
	cfg = cfg.WithDefaults()
	now := time.Now()
	c.mu.Lock()
	if entry := c.entries[key]; entry != nil {
		if now.Before(entry.ExpiresAt) {
			lastTouch := entry.lastDiskTouch
			if lastTouch.IsZero() || entry.LastUsed.Before(lastTouch) {
				lastTouch = entry.LastUsed
			}
			shouldTouch := now.Sub(lastTouch) > 30*time.Second
			entry.LastUsed = now
			if shouldTouch {
				entry.lastDiskTouch = now
			}
			body := append([]byte(nil), entry.Body...)
			c.hits++
			c.mu.Unlock()
			if shouldTouch {
				c.touchDisk(key, now)
			}
			return body, true
		}
		delete(c.entries, key)
	}
	c.mu.Unlock()
	entry, ok := c.readDisk(key)
	if !ok {
		c.mu.Lock()
		c.misses++
		c.mu.Unlock()
		return nil, false
	}
	if now.After(entry.ExpiresAt) {
		c.Delete(key)
		c.mu.Lock()
		c.misses++
		c.mu.Unlock()
		return nil, false
	}
	entry.LastUsed = now
	entry.lastDiskTouch = now
	c.touchDisk(key, now)
	c.mu.Lock()
	c.entries[key] = entry
	c.hits++
	c.pruneMemoryLocked(cfg)
	c.mu.Unlock()
	return append([]byte(nil), entry.Body...), true
}

// Status returns memory occupancy and hit/miss counters.
func (c *LLMPromptResponseCache) Status() LLMPromptResponseCacheStatus {
	if c == nil {
		return LLMPromptResponseCacheStatus{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var bytes int64
	for _, entry := range c.entries {
		if entry != nil {
			bytes += entry.Size
		}
	}
	return LLMPromptResponseCacheStatus{
		Dir:           c.dir,
		MemoryEntries: len(c.entries),
		MemoryBytes:   bytes,
		Hits:          c.hits,
		Misses:        c.misses,
	}
}

// DeleteExpired removes expired entries from memory and disk. Returns deleted count.
func (c *LLMPromptResponseCache) DeleteExpired(cfg LLMPromptCacheConfig) int {
	if c == nil {
		return 0
	}
	_ = cfg.WithDefaults()
	now := time.Now()
	deleted := 0
	c.mu.Lock()
	for key, entry := range c.entries {
		if entry == nil || !now.Before(entry.ExpiresAt) {
			delete(c.entries, key)
			deleted++
		}
	}
	skipLegacyScan := c.legacyJSONClean
	c.mu.Unlock()
	if strings.TrimSpace(c.dir) == "" {
		return deleted
	}
	if db, err := c.openDiskDB(false); err == nil {
		if res, err := db.Exec(`DELETE FROM llm_prompt_response_cache WHERE expires_at_ns <= ?`, now.UnixNano()); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				deleted += int(n)
			}
		}
	}
	if skipLegacyScan {
		return deleted
	}
	// Opportunistically purge any leftover legacy .json cache files.
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return deleted
	}
	remainingLegacy := 0
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(c.dir, file.Name())
		entry, ok := readLLMPromptResponseCacheDiskFile(path, "")
		if !ok || now.After(entry.ExpiresAt) {
			if err := os.Remove(path); err == nil {
				deleted++
				continue
			}
		}
		remainingLegacy++
	}
	if remainingLegacy == 0 {
		c.mu.Lock()
		c.legacyJSONClean = true
		c.mu.Unlock()
	}
	return deleted
}

// Maintain runs expiration cleanup and disk size prune.
func (c *LLMPromptResponseCache) Maintain(cfg LLMPromptCacheConfig) int {
	if c == nil {
		return 0
	}
	cfg = cfg.WithDefaults()
	deleted := c.DeleteExpired(cfg)
	c.pruneDisk(cfg, "")
	return deleted
}

// MaybeMaintain runs Maintain at most once per minInterval (default 60s).
// Safe to call on hot paths; work is skipped when recently run.
func (c *LLMPromptResponseCache) MaybeMaintain(cfg LLMPromptCacheConfig, minInterval time.Duration) {
	if c == nil {
		return
	}
	if minInterval <= 0 {
		minInterval = 60 * time.Second
	}
	now := time.Now().Unix()
	minSec := int64(minInterval / time.Second)
	if minSec < 1 {
		minSec = 1
	}
	last := atomic.LoadInt64(&c.lastMaintainUnix)
	if now-last < minSec {
		return
	}
	if !atomic.CompareAndSwapInt64(&c.lastMaintainUnix, last, now) {
		return
	}
	cfg = cfg.WithDefaults()
	_ = c.Maintain(cfg)
}

func (c *LLMPromptResponseCache) Set(key string, body []byte, cfg LLMPromptCacheConfig) bool {
	if len(body) == 0 {
		return false
	}
	// Keep one local entry within the shared single-response ceiling used by
	// Hub/HubCenter/CodegenProxy. Larger responses are served but never cached.
	if len(body) > DefaultLLMPromptCacheMaxResponseBytes {
		return false
	}
	cfg = cfg.WithDefaults()
	now := time.Now()
	entry := &LLMPromptResponseCacheEntry{Key: key, Body: append([]byte(nil), body...), ExpiresAt: now.Add(time.Duration(cfg.TTLSeconds) * time.Second), LastUsed: now, Size: int64(len(body)), lastDiskTouch: now}
	stored := false
	if entry.Size <= cfg.MemoryMaxBytes && cfg.MemoryMaxEntries > 0 {
		c.mu.Lock()
		c.entries[key] = entry
		c.pruneMemoryLocked(cfg)
		c.mu.Unlock()
		stored = true
	}
	if entry.Size <= cfg.DiskMaxBytes {
		stored = c.writeDisk(entry, cfg) || stored
	}
	if stored {
		c.MaybeMaintain(cfg, 60*time.Second)
	}
	return stored
}

func (c *LLMPromptResponseCache) Delete(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
	if !c.hasDir() {
		return
	}
	if db, err := c.openDiskDB(false); err == nil {
		_, _ = db.Exec(`DELETE FROM llm_prompt_response_cache WHERE key = ?`, key)
	}
	_ = os.Remove(c.path(key))
}

func (c *LLMPromptResponseCache) DoSingleflight(ctx context.Context, key string, cfg LLMPromptCacheConfig, fn func() ([]byte, error)) ([]byte, error) {
	body, _, err := c.DoSingleflightWithShared(ctx, key, cfg, fn)
	return body, err
}

func (c *LLMPromptResponseCache) DoSingleflightWithShared(ctx context.Context, key string, cfg LLMPromptCacheConfig, fn func() ([]byte, error)) ([]byte, bool, error) {
	body, shared, _, err := c.DoSingleflightWithSharedStore(ctx, key, cfg, func() ([]byte, bool, error) {
		body, err := fn()
		return body, true, err
	})
	return body, shared, err
}

func (c *LLMPromptResponseCache) DoSingleflightWithSharedStore(ctx context.Context, key string, cfg LLMPromptCacheConfig, fn func() ([]byte, bool, error)) ([]byte, bool, bool, error) {
	cfg = cfg.WithDefaults()
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, false, err
		}
		c.mu.Lock()
		flight := c.inflight[key]
		if flight == nil {
			flight = &llmPromptResponseCacheFlight{done: make(chan struct{})}
			c.inflight[key] = flight
			c.mu.Unlock()
			body, store, err := fn()
			stored := false
			if err == nil && store {
				stored = c.Set(key, body, cfg)
			}
			c.mu.Lock()
			flight.body = append([]byte(nil), body...)
			flight.stored = stored
			flight.err = err
			delete(c.inflight, key)
			close(flight.done)
			c.mu.Unlock()
			return body, false, stored, err
		}
		wait := time.Duration(cfg.SingleflightWaitTimeoutMS) * time.Millisecond
		done := flight.done
		hook := c.waiterHook
		c.mu.Unlock()
		if hook != nil {
			hook()
		}
		select {
		case <-done:
			if flight.err == nil {
				return append([]byte(nil), flight.body...), true, flight.stored, nil
			}
			// The leader failed (cancelled client, upstream error). Loop instead
			// of every waiter stampeding upstream at once: one waiter becomes the
			// next leader and the rest join that fill. Each caller still gets its
			// own attempt if the previous leader failed.
			continue
		case <-ctx.Done():
			return nil, false, false, ctx.Err()
		case <-time.After(wait):
			// Timed out waiting on the leader; fill independently.
			body, store, err := fn()
			stored := false
			if err == nil && store {
				stored = c.Set(key, body, cfg)
			}
			return body, false, stored, err
		}
	}
}

func (c *LLMPromptResponseCache) pruneMemoryLocked(cfg LLMPromptCacheConfig) {
	var total int64
	for _, entry := range c.entries {
		total += entry.Size
	}
	if len(c.entries) <= cfg.MemoryMaxEntries && total <= cfg.MemoryMaxBytes {
		return
	}
	items := make([]*LLMPromptResponseCacheEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		items = append(items, entry)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].LastUsed.Before(items[j].LastUsed) })
	for len(c.entries) > cfg.MemoryMaxEntries || total > cfg.MemoryMaxBytes {
		if len(items) == 0 {
			break
		}
		victim := items[0]
		items = items[1:]
		delete(c.entries, victim.Key)
		total -= victim.Size
	}
}

func (c *LLMPromptResponseCache) path(key string) string {
	return filepath.Join(c.dir, llmPromptResponseCacheFileName(key)+".json")
}

func llmPromptResponseCacheFileName(key string) string {
	if key != "" && isSafeLLMPromptResponseCacheKey(key) {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return "llm_resp_" + hex.EncodeToString(sum[:])
}

func isSafeLLMPromptResponseCacheKey(key string) bool {
	if key == "." || key == ".." || strings.ContainsAny(key, `/\`) {
		return false
	}
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func (c *LLMPromptResponseCache) hasDir() bool {
	return c != nil && strings.TrimSpace(c.dir) != ""
}

func (c *LLMPromptResponseCache) readDisk(key string) (*LLMPromptResponseCacheEntry, bool) {
	if !c.hasDir() {
		return nil, false
	}
	if db, err := c.openDiskDB(false); err == nil {
		var body []byte
		var expiresNS, lastUsedNS, size int64
		err := db.QueryRow(`SELECT body, expires_at_ns, last_used_ns, size FROM llm_prompt_response_cache WHERE key = ?`, key).
			Scan(&body, &expiresNS, &lastUsedNS, &size)
		if err == nil && len(body) > 0 && size == int64(len(body)) {
			return &LLMPromptResponseCacheEntry{
				Key:       key,
				Body:      body,
				ExpiresAt: time.Unix(0, expiresNS),
				LastUsed:  time.Unix(0, lastUsedNS),
				Size:      size,
			}, true
		}
	}
	// One-time fallback to legacy per-key .json file if present.
	path := c.path(key)
	entry, ok := readLLMPromptResponseCacheDiskFile(path, key)
	if !ok {
		_ = os.Remove(path)
		return nil, false
	}
	if db, err := c.openDiskDB(true); err == nil {
		if _, err := db.Exec(`INSERT OR REPLACE INTO llm_prompt_response_cache(key, body, expires_at_ns, last_used_ns, size) VALUES(?,?,?,?,?)`,
			entry.Key, entry.Body, entry.ExpiresAt.UnixNano(), entry.LastUsed.UnixNano(), entry.Size); err == nil {
			_ = os.Remove(path)
		}
	}
	return entry, true
}

func (c *LLMPromptResponseCache) touchDisk(key string, ts time.Time) {
	if !c.hasDir() {
		return
	}
	if db, err := c.openDiskDB(false); err == nil {
		if _, err := db.Exec(`UPDATE llm_prompt_response_cache SET last_used_ns = ? WHERE key = ?`, ts.UnixNano(), key); err != nil {
			log.Printf("[llm_cache] touch failed: %v", err)
		}
	}
}

func (c *LLMPromptResponseCache) writeDisk(entry *LLMPromptResponseCacheEntry, cfg LLMPromptCacheConfig) bool {
	if !c.hasDir() {
		return false
	}
	if cfg.DiskMaxBytes > 0 && entry.Size > cfg.DiskMaxBytes {
		return false
	}
	db, err := c.openDiskDB(true)
	if err != nil {
		log.Printf("[llm_cache] open db failed: %v", err)
		return false
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO llm_prompt_response_cache(key, body, expires_at_ns, last_used_ns, size) VALUES(?,?,?,?,?)`,
		entry.Key, entry.Body, entry.ExpiresAt.UnixNano(), entry.LastUsed.UnixNano(), entry.Size); err != nil {
		log.Printf("[llm_cache] write failed: %v", err)
		return false
	}
	c.pruneDisk(cfg, entry.Key)
	return true
}

func writeLLMPromptResponseCacheFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".llm_resp_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// pruneDisk keeps the cache directory within DiskMaxBytes using only file
// metadata. It no longer reads and JSON-decodes every entry on each write:
// expiration repair stays in DeleteExpired/Maintain and on-demand Get, while
// the hot write path only stats files and evicts oldest by modification time
// when the directory is actually over budget.
const llmPromptResponseCacheTempStaleAfter = time.Hour

func (c *LLMPromptResponseCache) pruneDisk(cfg LLMPromptCacheConfig, protectedKey string) {
	if !c.hasDir() {
		return
	}
	if db, err := c.openDiskDB(false); err == nil && cfg.DiskMaxBytes > 0 {
		var total int64
		if err := db.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM llm_prompt_response_cache`).Scan(&total); err == nil && total > cfg.DiskMaxBytes {
			rows, err := db.Query(`SELECT key, size FROM llm_prompt_response_cache WHERE key != ? ORDER BY last_used_ns ASC`, protectedKey)
			if err == nil {
				var victims []string
				for rows.Next() && total > cfg.DiskMaxBytes {
					var k string
					var sz int64
					if rows.Scan(&k, &sz) == nil {
						victims = append(victims, k)
						total -= sz
					}
				}
				_ = rows.Close()
				if len(victims) > 0 {
					if tx, err := db.Begin(); err == nil {
						if stmt, err := tx.Prepare(`DELETE FROM llm_prompt_response_cache WHERE key = ?`); err == nil {
							for _, k := range victims {
								_, _ = stmt.Exec(k)
							}
							_ = stmt.Close()
						}
						_ = tx.Commit()
					}
				}
			}
		}
	}
	// Clean up stale legacy temp files once per cache instance (avoiding an
	// os.ReadDir scan on every hot-path Set).
	if c.legacyTempCleaned.CompareAndSwap(false, true) {
		if files, err := os.ReadDir(c.dir); err == nil {
			for _, file := range files {
				if file.IsDir() || !isLLMPromptResponseCacheTempFile(file.Name()) {
					continue
				}
				info, err := file.Info()
				if err != nil || time.Since(info.ModTime()) > llmPromptResponseCacheTempStaleAfter {
					_ = os.Remove(filepath.Join(c.dir, file.Name()))
				}
			}
		}
	}
}

func isLLMPromptResponseCacheTempFile(name string) bool {
	return strings.HasPrefix(name, ".llm_resp_") && strings.HasSuffix(name, ".tmp")
}

func readLLMPromptResponseCacheDiskFile(path string, expectedKey string) (*LLMPromptResponseCacheEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry LLMPromptResponseCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil || len(entry.Body) == 0 || strings.TrimSpace(entry.Key) == "" || entry.Size != int64(len(entry.Body)) {
		return nil, false
	}
	if expectedKey != "" && entry.Key != expectedKey {
		return nil, false
	}
	if filepath.Base(path) != llmPromptResponseCacheFileName(entry.Key)+".json" {
		return nil, false
	}
	return &entry, true
}

func (c *LLMPromptResponseCache) String() string {
	return fmt.Sprintf("LLMPromptResponseCache(%s)", c.dir)
}

func MigrateLLMPromptResponseCacheDir(fromDir, toDir string) (int, error) {
	fromDir = ExpandLLMPromptCacheDir(fromDir)
	toDir = ExpandLLMPromptCacheDir(toDir)
	if sameDirPath(fromDir, toDir) {
		return 0, nil
	}
	entries, err := os.ReadDir(fromDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if err := os.MkdirAll(toDir, 0o755); err != nil {
		return 0, err
	}
	dest := NewLLMPromptResponseCache(toDir)
	defer dest.Close()
	destDB, err := dest.openDiskDB(true)
	if err != nil {
		return 0, err
	}
	copied := 0
	now := time.Now()
	nowNS := now.UnixNano()
	insertIfAbsent := func(e *LLMPromptResponseCacheEntry) error {
		// Preserve any existing legacy .json file at destination as well.
		if _, statErr := os.Stat(dest.path(e.Key)); statErr == nil {
			return nil
		}
		res, err := destDB.Exec(`INSERT OR IGNORE INTO llm_prompt_response_cache(key, body, expires_at_ns, last_used_ns, size) VALUES(?,?,?,?,?)`,
			e.Key, e.Body, e.ExpiresAt.UnixNano(), e.LastUsed.UnixNano(), e.Size)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			copied++
		}
		return nil
	}
	// 1. Copy non-expired rows from source SQLite DB if present.
	src := NewLLMPromptResponseCache(fromDir)
	defer src.Close()
	if srcDB, err := src.openDiskDB(false); err == nil {
		rows, err := srcDB.Query(`SELECT key, body, expires_at_ns, last_used_ns, size FROM llm_prompt_response_cache WHERE expires_at_ns > ?`, nowNS)
		if err == nil {
			for rows.Next() {
				var k string
				var body []byte
				var expNS, usedNS, sz int64
				if rows.Scan(&k, &body, &expNS, &usedNS, &sz) == nil && len(body) > 0 && sz == int64(len(body)) {
					if err := insertIfAbsent(&LLMPromptResponseCacheEntry{
						Key:       k,
						Body:      body,
						ExpiresAt: time.Unix(0, expNS),
						LastUsed:  time.Unix(0, usedNS),
						Size:      sz,
					}); err != nil {
						_ = rows.Close()
						return copied, err
					}
				}
			}
			_ = rows.Close()
		}
	}
	// 2. Copy valid non-expired legacy .json files into destination SQLite DB.
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || !isSafeLLMPromptResponseCacheKey(strings.TrimSuffix(entry.Name(), ".json")) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		fromPath := filepath.Join(fromDir, entry.Name())
		diskEntry, ok := readLLMPromptResponseCacheDiskFile(fromPath, "")
		if !ok || now.After(diskEntry.ExpiresAt) {
			continue
		}
		if err := insertIfAbsent(diskEntry); err != nil {
			return copied, err
		}
	}
	return copied, nil
}

func sameDirPath(a, b string) bool {
	aAbs, aErr := filepath.Abs(a)
	bAbs, bErr := filepath.Abs(b)
	if aErr == nil {
		a = aAbs
	}
	if bErr == nil {
		b = bAbs
	}
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
