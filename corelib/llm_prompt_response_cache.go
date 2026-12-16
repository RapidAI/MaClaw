package corelib

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LLMPromptResponseCache struct {
	dir      string
	mu       sync.Mutex
	entries  map[string]*LLMPromptResponseCacheEntry
	inflight map[string]*llmPromptResponseCacheFlight
	hits     int64
	misses   int64
	// waiterHook, when set, runs after a caller attaches to an existing
	// flight and before it waits. Production leaves it nil. Tests use it
	// to release the leader only once the second caller is on that flight.
	waiterHook func()
	// lastMaintainUnix gates opportunistic background maintenance.
	lastMaintainUnix int64
}

type LLMPromptResponseCacheEntry struct {
	Key       string    `json:"key"`
	Body      []byte    `json:"body"`
	ExpiresAt time.Time `json:"expires_at"`
	LastUsed  time.Time `json:"last_used"`
	Size      int64     `json:"size"`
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

func (c *LLMPromptResponseCache) Get(key string, cfg LLMPromptCacheConfig) ([]byte, bool) {
	cfg = cfg.WithDefaults()
	now := time.Now()
	c.mu.Lock()
	if entry := c.entries[key]; entry != nil {
		if now.Before(entry.ExpiresAt) {
			shouldTouch := now.Sub(entry.LastUsed) > time.Second
			entry.LastUsed = now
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
	c.mu.Unlock()
	if strings.TrimSpace(c.dir) == "" {
		return deleted
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return deleted
	}
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		path := filepath.Join(c.dir, file.Name())
		entry, ok := readLLMPromptResponseCacheDiskFile(path, "")
		if !ok || now.After(entry.ExpiresAt) {
			if err := os.Remove(path); err == nil {
				deleted++
			}
		}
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
	entry := &LLMPromptResponseCacheEntry{Key: key, Body: append([]byte(nil), body...), ExpiresAt: now.Add(time.Duration(cfg.TTLSeconds) * time.Second), LastUsed: now, Size: int64(len(body))}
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
	path := c.path(key)
	entry, ok := readLLMPromptResponseCacheDiskFile(path, key)
	if !ok {
		_ = os.Remove(path)
	}
	return entry, ok
}

func (c *LLMPromptResponseCache) touchDisk(key string, ts time.Time) {
	if !c.hasDir() {
		return
	}
	if err := os.Chtimes(c.path(key), ts, ts); err != nil && !os.IsNotExist(err) {
		log.Printf("[llm_cache] touch failed: %v", err)
	}
}

func (c *LLMPromptResponseCache) writeDisk(entry *LLMPromptResponseCacheEntry, cfg LLMPromptCacheConfig) bool {
	if !c.hasDir() {
		return false
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		log.Printf("[llm_cache] mkdir failed: %v", err)
		return false
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return false
	}
	if cfg.DiskMaxBytes > 0 && int64(len(data)) > cfg.DiskMaxBytes {
		// The serialized envelope can exceed the body budget. Do not write an
		// entry that the prune pass would immediately have to evict.
		return false
	}
	if err := writeLLMPromptResponseCacheFileAtomic(c.path(entry.Key), data); err != nil {
		log.Printf("[llm_cache] write failed: %v", err)
		return false
	}
	c.pruneDisk(cfg, c.path(entry.Key))
	if _, err := os.Stat(c.path(entry.Key)); err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[llm_cache] stat after prune failed: %v", err)
		}
		return false
	}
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

func (c *LLMPromptResponseCache) pruneDisk(cfg LLMPromptCacheConfig, protectedPath string) {
	if !c.hasDir() {
		return
	}
	files, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type diskItem struct {
		path string
		mod  time.Time
		size int64
	}
	items := make([]diskItem, 0, len(files))
	var total int64
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		name := file.Name()
		path := filepath.Join(c.dir, name)
		if isLLMPromptResponseCacheTempFile(name) {
			// A concurrent Set creates its temp file before renaming it into
			// place. Only remove leftovers old enough that no live writer can
			// still own them; deleting a fresh temp file makes that write fail.
			info, err := file.Info()
			if err != nil || time.Since(info.ModTime()) > llmPromptResponseCacheTempStaleAfter {
				_ = os.Remove(path)
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		size := info.Size()
		total += size
		if protectedPath != "" && path == protectedPath {
			// The entry just written by this Set must never be the victim of
			// its own prune pass, even when a coarse mtime makes it look oldest.
			continue
		}
		items = append(items, diskItem{path: path, mod: info.ModTime(), size: size})
	}
	if total <= cfg.DiskMaxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	for total > cfg.DiskMaxBytes && len(items) > 0 {
		victim := items[0]
		items = items[1:]
		if err := os.Remove(victim.path); err == nil {
			total -= victim.size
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
	copied := 0
	now := time.Now()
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
		toPath := filepath.Join(toDir, entry.Name())
		if _, err := os.Stat(toPath); err == nil {
			continue
		} else if err != nil && !os.IsNotExist(err) {
			return copied, err
		}
		if err := copyLLMPromptResponseCacheFile(fromPath, toPath); err != nil {
			return copied, err
		}
		copied++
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

func copyLLMPromptResponseCacheFile(fromPath, toPath string) error {
	in, err := os.Open(fromPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(toPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(toPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(toPath)
		return closeErr
	}
	return nil
}
