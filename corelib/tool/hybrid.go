package tool

import (
	"container/list"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// ConcurrentEmbedder is an optional interface that embedders can implement
// to support lock-free concurrent inference (each call allocates its own scratch).
type ConcurrentEmbedder interface {
	EmbedConcurrent(text string) ([]float32, error)
}

// ---------------------------------------------------------------------------
// CosineSimilarity
// ---------------------------------------------------------------------------

// cosineSimilarityKnownNorm is CosineSimilarity with norm(a) already computed.
// It still derives b's norm exactly, so the result is identical for any input.
func cosineSimilarityKnownNorm(a, b []float32, normA float64) float64 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return 0.0
	}
	dot := float64(tensor.Dot(a, b))
	normB := float64(tensor.Dot(b, b))
	if normA == 0 || normB == 0 {
		return 0.0
	}
	if normA > 0.999 && normA < 1.001 && normB > 0.999 && normB < 1.001 {
		return dot
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// CosineSimilarity computes the cosine similarity between two float32 vectors.
// Returns 0.0 for nil, empty, mismatched-length, or zero-magnitude vectors.
// Uses SIMD-accelerated dot product and norm for performance.
// Fast path: if both vectors are already L2-normalized (norm ≈ 1.0),
// cosine similarity equals the dot product — skips the expensive norm/sqrt.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return 0.0
	}
	dot := float64(tensor.Dot(a, b))
	normA := float64(tensor.Dot(a, a))
	normB := float64(tensor.Dot(b, b))
	if normA == 0 || normB == 0 {
		return 0.0
	}
	// Fast path: both vectors are unit-length (L2-normalized).
	// Our embeddings are always L2-normalized, so this is the common case.
	if normA > 0.999 && normA < 1.001 && normB > 0.999 && normB < 1.001 {
		return dot
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

// ---------------------------------------------------------------------------
// ToolEmbeddingCache
// ---------------------------------------------------------------------------

// ToolEmbeddingCache caches embedding vectors for tool description texts.
// Keyed by SHA-256 hash of the description text.
// Supports disk persistence: embeddings are saved to <MaclawBaseDir>/cache/tool_embeddings.gob
// and restored on next startup if the model file hasn't changed.
type ToolEmbeddingCache struct {
	mu       sync.RWMutex
	embedder embedding.Embedder
	cache    map[string][]float32 // hash(description) → embedding
	dirty    bool                 // true when cache has new entries not yet persisted
	dirtyGen uint64               // monotonic generation incremented on every write
	modelID  string               // model file modtime fingerprint for cache invalidation

	saveMu   sync.Mutex    // serializes disk writes
	saveOnce sync.Once     // ensures only one debounce goroutine is active
	saveCh   chan struct{} // reset channel for debounce
}

const maxToolEmbeddingCacheSize = 2000 // upper bound to prevent unbounded growth

// diskCacheEnvelope is the on-disk format for persisted tool embeddings.
type diskCacheEnvelope struct {
	ModelID string               // model file fingerprint (modtime + size)
	EmbDim  int                  // embedding dimension at time of caching
	Entries map[string][]float32 // sha256(text) → embedding vector
}

// toolEmbeddingCachePathFn resolves the disk cache path; tests redirect it to
// a temp dir so SaveToDisk never touches the real user cache (and never races
// a running app that owns it).
var toolEmbeddingCachePathFn = toolEmbeddingCachePath

// toolEmbeddingCachePath returns <MaclawBaseDir>/cache/tool_embeddings.gob.
func toolEmbeddingCachePath() string {
	base := maclawBaseDirFallback()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "cache", "tool_embeddings.gob")
}

// modelFingerprint returns a string combining the model file's modtime and size.
// Returns "" if the file doesn't exist or can't be stat'd.
func modelFingerprint(modelPath string) string {
	fi, err := os.Stat(modelPath)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d_%d", fi.ModTime().UnixNano(), fi.Size())
}

// toolEmbeddingCacheModelID keys the disk cache on the embedder actually in
// use. Embedders that report a ModelID (Gemma, Qwen3: model name + dim +
// prompt recipe) use it, so a Qwen3-only install (no Gemma GGUF on disk) can
// restore its cache and a Gemma<->Qwen3 switch never mixes vectors. Others
// fall back to the legacy Gemma model-file fingerprint.
func toolEmbeddingCacheModelID(emb embedding.Embedder) string {
	if m, ok := emb.(interface{ ModelID() string }); ok && m != nil {
		if id := strings.TrimSpace(m.ModelID()); id != "" {
			if r := toolDocRole(emb); r != embedding.RoleNone {
				id += "|tooldoc-role=classification"
			}
			return "embedder:" + id
		}
	}
	return modelFingerprint(embedding.DefaultModelPath())
}

// ToolDocRoleEnv: "none" rolls tool-description embedding back to plain
// Embed() for Qwen3 (default: RoleClassification, see toolDocRole).
const ToolDocRoleEnv = "MACLAW_TOOL_DOC_ROLE"

// toolDocRole is the role Track A embeds tool descriptions with. For Qwen3
// the query side already reuses the intent L2 RoleClassification vector;
// embedding the descriptions with the same instruct (symmetric) lifted the
// Qwen3 Track A R@20 from 0.901 to 0.935 (alpha 0.6) on old 262, 0.840 to
// 0.893 on the independent 644, with the config chosen on tool_eval train 668
// only (replacement audit, REPORT §20). Gemma keeps plain Embed(): on the
// same dev set its best doc role was none.
func toolDocRole(emb embedding.Embedder) embedding.Role {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(ToolDocRoleEnv)), "none") {
		return embedding.RoleNone
	}
	if embedding.EmbedderFamily(emb) == embedding.FamilyQwen3 {
		return embedding.RoleClassification
	}
	return embedding.RoleNone
}

// embedDoc embeds one tool description with toolDocRole.
func (c *ToolEmbeddingCache) embedDoc(text string) ([]float32, error) {
	if r := toolDocRole(c.embedder); r != embedding.RoleNone {
		return embedding.EmbedAs(c.embedder, text, r)
	}
	return c.embedder.Embed(text)
}

// NewToolEmbeddingCache creates a new ToolEmbeddingCache and attempts to
// restore previously persisted embeddings from disk.
func NewToolEmbeddingCache(emb embedding.Embedder) *ToolEmbeddingCache {
	mid := toolEmbeddingCacheModelID(emb)

	c := &ToolEmbeddingCache{
		embedder: emb,
		cache:    make(map[string][]float32),
		modelID:  mid,
		saveCh:   make(chan struct{}, 1),
	}
	log.Printf("[ToolEmbeddingCache] init: modelID=%q", mid)
	c.loadFromDisk()
	return c
}

func hashText(text string) string {
	// hex.EncodeToString produces exactly what fmt.Sprintf("%x", h) does for a
	// [32]byte, without the reflection/formatting path: ~32% faster, and this
	// runs once per candidate tool on every query.
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// WarmUpAsync pre-computes embeddings for a set of tool descriptions in the
// background. This eliminates cold-start latency on the first user query by
// ensuring all tool embeddings are cached before they're needed.
// Safe to call from app startup; does not block the caller.
func (c *ToolEmbeddingCache) WarmUpAsync(toolTexts map[string]string) {
	if len(toolTexts) == 0 {
		return
	}
	go func() {
		_, err := c.GetBatch(toolTexts)
		if err != nil {
			log.Printf("[ToolEmbeddingCache] warm-up error: %v", err)
		} else {
			log.Printf("[ToolEmbeddingCache] warm-up complete: %d tools", len(toolTexts))
		}
	}()
}

// loadFromDisk restores cached embeddings from the gob file.
// If the model fingerprint doesn't match, the disk cache is ignored.
func (c *ToolEmbeddingCache) loadFromDisk() {
	p := toolEmbeddingCachePathFn()
	if p == "" {
		return
	}
	f, err := os.Open(p)
	if err != nil {
		log.Printf("[ToolEmbeddingCache] load: no disk cache at %s (first run)", p)
		return // file doesn't exist yet — normal on first run
	}
	defer f.Close()

	var env diskCacheEnvelope
	if err := gob.NewDecoder(f).Decode(&env); err != nil {
		log.Printf("[ToolEmbeddingCache] disk cache decode error, ignoring: %v", err)
		return
	}

	// Validate: model fingerprint must match.
	if env.ModelID != c.modelID || c.modelID == "" {
		log.Printf("[ToolEmbeddingCache] model changed (disk=%q current=%q), discarding disk cache", env.ModelID, c.modelID)
		return
	}

	// Validate: embedding dimension must match the embedder's output dim.
	embDim := c.embedder.Dim()
	if embDim > 0 && env.EmbDim > 0 && env.EmbDim != embDim {
		log.Printf("[ToolEmbeddingCache] dim mismatch (disk=%d current=%d), discarding disk cache", env.EmbDim, embDim)
		return
	}

	c.cache = make(map[string][]float32, len(env.Entries))
	for k, v := range env.Entries {
		if len(v) > 0 {
			c.cache[k] = v
		}
	}
	log.Printf("[ToolEmbeddingCache] restored %d embeddings from disk cache", len(c.cache))
}

// toolEmbeddingDiskMu serializes read-modify-write across ToolEmbeddingCache
// instances. Every retriever embeds a different tool subset but they all share
// one on-disk file: with only the per-instance saveMu, two instances saving
// concurrently each wrote just their own entries and the second rename
// clobbered the first — observed in production as a ~7-entry save overwriting
// a 126-entry cache, forcing a full recompute on the next start.
// The lock is process-wide: two PROCESSES sharing the file (GUI + CLI) can
// still interleave read-modify-write, but the atomic .tmp+rename keeps the
// file itself consistent and the worst outcome is a lost warm entry —
// recompute, never corruption.
var toolEmbeddingDiskMu sync.Mutex

// readDiskEnvelopeQuietly decodes the on-disk cache without logging; ok=false
// covers a missing file, decode failure, and model-fingerprint/dim mismatch
// (the same validation loadFromDisk applies).
func readDiskEnvelopeQuietly(p, modelID string, embDim int) (*diskCacheEnvelope, bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	var env diskCacheEnvelope
	if err := gob.NewDecoder(f).Decode(&env); err != nil {
		return nil, false
	}
	if env.ModelID != modelID || modelID == "" {
		return nil, false
	}
	if embDim > 0 && env.EmbDim > 0 && env.EmbDim != embDim {
		return nil, false
	}
	return &env, true
}

// SaveToDisk persists the current in-memory cache to disk.
// Safe to call from any goroutine. No-op if nothing changed since last save.
// Serialized via saveMu to prevent concurrent writes; the file write is a
// read-modify-write merged under toolEmbeddingDiskMu so concurrent
// retrievers cannot drop each other's entries.
func (c *ToolEmbeddingCache) SaveToDisk() {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()

	c.mu.RLock()
	if !c.dirty {
		c.mu.RUnlock()
		return
	}
	// Snapshot under read lock.
	saveGen := c.dirtyGen
	entries := make(map[string][]float32, len(c.cache))
	for k, v := range c.cache {
		entries[k] = v
	}
	modelID := c.modelID
	c.mu.RUnlock()

	embDim := c.embedder.Dim()

	p := toolEmbeddingCachePathFn()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		log.Printf("[ToolEmbeddingCache] mkdir error: %v", err)
		return
	}

	toolEmbeddingDiskMu.Lock()
	defer toolEmbeddingDiskMu.Unlock()

	// Merge over whatever is on disk: this instance only knows its own tool
	// texts, and a smaller instance's save must not drop entries other
	// retrievers computed (they hash the same texts to the same keys, so the
	// union is exactly the warm-up the next process start wants).
	own := len(entries)
	if existing, ok := readDiskEnvelopeQuietly(p, modelID, embDim); ok {
		for k, v := range existing.Entries {
			if _, have := entries[k]; !have && len(v) > 0 {
				entries[k] = v
			}
		}
	}

	env := diskCacheEnvelope{
		ModelID: modelID,
		EmbDim:  embDim,
		Entries: entries,
	}

	tmp := p + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		log.Printf("[ToolEmbeddingCache] create tmp file error: %v", err)
		return
	}
	if err := gob.NewEncoder(f).Encode(&env); err != nil {
		f.Close()
		os.Remove(tmp)
		log.Printf("[ToolEmbeddingCache] encode error: %v", err)
		return
	}
	f.Close()

	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		log.Printf("[ToolEmbeddingCache] rename error: %v", err)
		return
	}

	c.mu.Lock()
	if c.dirtyGen == saveGen {
		c.dirty = false
	}
	c.mu.Unlock()

	log.Printf("[ToolEmbeddingCache] saved %d embeddings to disk cache (%d from this cache)", len(entries), own)
}

// scheduleSave triggers an async disk save with proper debounce.
// Only one debounce goroutine is ever active; subsequent calls reset the timer.
func (c *ToolEmbeddingCache) scheduleSave() {
	// Non-blocking signal to reset the debounce timer.
	select {
	case c.saveCh <- struct{}{}:
	default:
	}

	c.saveOnce.Do(func() {
		go func() {
			for {
				// Wait for a save signal.
				<-c.saveCh
				// Debounce: keep draining signals for 2 seconds.
				timer := time.NewTimer(2 * time.Second)
			drain:
				for {
					select {
					case <-c.saveCh:
						timer.Reset(2 * time.Second)
					case <-timer.C:
						break drain
					}
				}
				c.SaveToDisk()
			}
		}()
	})
}

// evictIfNeeded removes random entries when cache exceeds maxToolEmbeddingCacheSize.
// Must be called with c.mu held for writing.
func (c *ToolEmbeddingCache) evictIfNeeded() {
	if len(c.cache) <= maxToolEmbeddingCacheSize {
		return
	}
	// Remove oldest entries. Since map iteration is random in Go, this is
	// effectively random eviction — good enough for a warm cache.
	excess := len(c.cache) - maxToolEmbeddingCacheSize
	log.Printf("[ToolEmbeddingCache] evict: cache size %d exceeds limit %d, removing %d entries", len(c.cache), maxToolEmbeddingCacheSize, excess)
	for k := range c.cache {
		if excess <= 0 {
			break
		}
		delete(c.cache, k)
		excess--
	}
}

// Get returns the cached embedding for text, or computes and caches a new one.
// On embed error the returned vector is nil and the error is propagated.
func (c *ToolEmbeddingCache) Get(text string) ([]float32, error) {
	key := hashText(text)

	c.mu.RLock()
	if vec, ok := c.cache[key]; ok {
		c.mu.RUnlock()
		return vec, nil
	}
	c.mu.RUnlock()

	vec, err := c.embedDoc(text)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	// Double-check: another goroutine may have computed this while we were embedding.
	if existing, ok := c.cache[key]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	c.cache[key] = vec
	c.dirty = true
	c.dirtyGen++
	c.evictIfNeeded()
	c.mu.Unlock()

	c.scheduleSave()
	return vec, nil
}

// GetBatch returns embeddings for a batch of tool descriptions.
// When the embedder supports ConcurrentEmbedder, missing embeddings are
// computed in parallel across CPU cores, dramatically reducing cold-start time.
func (c *ToolEmbeddingCache) GetBatch(texts map[string]string) (map[string][]float32, error) {
	result := make(map[string][]float32, len(texts))

	type needEmbed struct {
		toolID string
		text   string
		key    string
	}
	var missing []needEmbed

	c.mu.RLock()
	for toolID, text := range texts {
		key := hashText(text)
		if vec, ok := c.cache[key]; ok {
			result[toolID] = vec
		} else {
			missing = append(missing, needEmbed{toolID: toolID, text: text, key: key})
		}
	}
	c.mu.RUnlock()

	if len(missing) == 0 {
		return result, nil
	}

	// Packed batch first: the embedder chunks internally (packed GPU forwards,
	// or its own worker pool on the CPU). Measured on 100 tool docs with the
	// Qwen3 classification role: 9.0s per-doc vs 4.6s packed, and it replaces
	// ~100 GPU submits with a handful.
	if len(missing) > 1 {
		batch := make([]string, len(missing))
		for i, m := range missing {
			batch[i] = m.text
		}
		var vecs [][]float32
		var err error
		if r := toolDocRole(c.embedder); r != embedding.RoleNone {
			vecs, err = embedding.EmbedBatchAs(c.embedder, batch, r)
		} else {
			vecs, err = c.embedder.EmbedBatch(batch)
		}
		if err == nil && len(vecs) == len(missing) {
			c.mu.Lock()
			for i, m := range missing {
				c.cache[m.key] = vecs[i]
				result[m.toolID] = vecs[i]
			}
			c.dirty = true
			c.dirtyGen++
			c.evictIfNeeded()
			c.mu.Unlock()
			c.scheduleSave()
			return result, nil
		}
	}

	// Try concurrent path if embedder supports it and there are multiple items.
	ce, hasConcurrent := c.embedder.(ConcurrentEmbedder)
	hasConcurrent = hasConcurrent && toolDocRole(c.embedder) == embedding.RoleNone
	log.Printf("[ToolEmbeddingCache] GetBatch: total=%d cached=%d missing=%d hasConcurrent=%v", len(texts), len(texts)-len(missing), len(missing), hasConcurrent)
	if hasConcurrent && len(missing) > 1 {
		type embedResult struct {
			idx int
			vec []float32
		}
		results := make([]embedResult, len(missing))
		errs := make([]error, len(missing))

		maxWorkers := runtime.NumCPU()
		if maxWorkers > 8 {
			maxWorkers = 8
		}
		if maxWorkers > len(missing) {
			maxWorkers = len(missing)
		}

		sem := make(chan struct{}, maxWorkers)
		var wg sync.WaitGroup

		for i, m := range missing {
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, text string) {
				defer wg.Done()
				defer func() { <-sem }()
				vec, err := ce.EmbedConcurrent(text)
				if err != nil {
					errs[idx] = err
				} else {
					results[idx] = embedResult{idx: idx, vec: vec}
				}
			}(i, m.text)
		}
		wg.Wait()

		c.mu.Lock()
		for i, m := range missing {
			if errs[i] != nil {
				result[m.toolID] = nil
				continue
			}
			c.cache[m.key] = results[i].vec
			result[m.toolID] = results[i].vec
		}
		c.dirty = true
		c.dirtyGen++
		c.evictIfNeeded()
		c.mu.Unlock()

		c.scheduleSave()
		return result, nil
	}

	// Sequential fallback.
	computed := false
	for _, m := range missing {
		vec, err := c.embedDoc(m.text)
		if err != nil {
			result[m.toolID] = nil
			continue
		}
		c.mu.Lock()
		c.cache[m.key] = vec
		c.dirty = true
		c.dirtyGen++
		c.evictIfNeeded()
		c.mu.Unlock()
		result[m.toolID] = vec
		computed = true
	}

	if computed {
		c.scheduleSave()
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// QueryEmbeddingCache
// ---------------------------------------------------------------------------

// queryEntry holds a cached query embedding with its creation timestamp.
type queryEntry struct {
	vec       []float32
	createdAt time.Time
	query     string // stored for O(1) eviction
}

// QueryEmbeddingCache is an LRU cache with TTL for user query embeddings.
// Uses container/list + map for O(1) get/put/evict operations.
type QueryEmbeddingCache struct {
	mu       sync.Mutex
	embedder embedding.Embedder
	items    map[string]*list.Element // query → list element
	order    *list.List               // front = oldest, back = newest
	maxSize  int
	ttl      time.Duration
}

// NewQueryEmbeddingCache creates a new QueryEmbeddingCache.
func NewQueryEmbeddingCache(emb embedding.Embedder, maxSize int, ttl time.Duration) *QueryEmbeddingCache {
	return &QueryEmbeddingCache{
		embedder: emb,
		items:    make(map[string]*list.Element, maxSize),
		order:    list.New(),
		maxSize:  maxSize,
		ttl:      ttl,
	}
}

// Get returns the cached embedding for query, or computes and caches a new one.
// Expired entries are treated as cache misses.
func (c *QueryEmbeddingCache) Get(query string) ([]float32, error) {
	c.mu.Lock()
	now := time.Now()

	if elem, ok := c.items[query]; ok {
		entry := elem.Value.(*queryEntry)
		if now.Sub(entry.createdAt) < c.ttl {
			// Move to back (most recent) — O(1)
			c.order.MoveToBack(elem)
			vec := entry.vec
			c.mu.Unlock()
			return vec, nil
		}
		// Expired — remove and recompute.
		c.order.Remove(elem)
		delete(c.items, query)
	}
	c.mu.Unlock()

	// Prefer RoleClassification so Track A shares the intent L2/L3 query
	// space (and PutQuery of the L2 vector is a cache hit). Tool descriptions
	// stay on Embed() (RoleNone); measured Qwen3 Track A used this asymmetric
	// protocol (ZZ_QROLE=classification).
	vec, err := embedding.EmbedAs(c.embedder, query, embedding.RoleClassification)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Double-check: another goroutine may have computed this while we were embedding.
	if elem, ok := c.items[query]; ok {
		entry := elem.Value.(*queryEntry)
		c.order.MoveToBack(elem)
		return entry.vec, nil
	}

	// Evict LRU if at capacity — O(1)
	if len(c.items) >= c.maxSize {
		front := c.order.Front()
		if front != nil {
			evicted := c.order.Remove(front).(*queryEntry)
			delete(c.items, evicted.query)
		}
	}

	entry := &queryEntry{vec: vec, createdAt: time.Now(), query: query}
	elem := c.order.PushBack(entry)
	c.items[query] = elem
	return vec, nil
}

// ---------------------------------------------------------------------------
// HybridRetriever
// ---------------------------------------------------------------------------

// HybridRetriever combines BM25 sparse scores with dense vector cosine
// similarity scores using weighted linear fusion.
type HybridRetriever struct {
	embedder   embedding.Embedder
	toolCache  *ToolEmbeddingCache
	queryCache *QueryEmbeddingCache
	alpha      float64 // fusion weight: alpha*BM25 + (1-alpha)*cosine
}

// NewHybridRetriever creates a new HybridRetriever with default alpha=0.6,
// query cache maxSize=64, and TTL=30s.
func NewHybridRetriever(emb embedding.Embedder) *HybridRetriever {
	return &HybridRetriever{
		embedder:   emb,
		toolCache:  NewToolEmbeddingCache(emb),
		queryCache: NewQueryEmbeddingCache(emb, 64, 30*time.Second),
		alpha:      0.6,
	}
}

// WarmUp pre-computes tool embeddings in the background to eliminate cold-start latency.
// Call this at app startup with all known tool descriptions.
func (h *HybridRetriever) WarmUp(toolTexts map[string]string) {
	h.toolCache.WarmUpAsync(toolTexts)
}

// FuseScores combines BM25 scores with vector cosine similarity scores.
//
// Parameters:
//   - query: the user query text
//   - bm25Scores: map of tool ID → raw BM25 score
//   - toolTexts: map of tool ID → description text for embedding
//
// Returns a map of tool ID → fused score.
//
// If the embedder is a NoopEmbedder, returns bm25Scores unchanged.
// On query embed error, falls back to pure BM25 scores.
func (h *HybridRetriever) FuseScores(
	query string,
	bm25Scores map[string]float64,
	toolTexts map[string]string,
) map[string]float64 {
	return h.FuseScoresWithQueryVec(query, nil, bm25Scores, toolTexts)
}

// FuseScoresWithQueryVec is FuseScores with an optional precomputed query
// vector (intent L2 RoleClassification). A non-empty queryVec is used as-is
// and also seeded into the query cache; nil falls back to Put/Get.
func (h *HybridRetriever) FuseScoresWithQueryVec(
	query string,
	queryVec []float32,
	bm25Scores map[string]float64,
	toolTexts map[string]string,
) map[string]float64 {
	if embedding.IsNoop(h.embedder) {
		return bm25Scores
	}
	if len(queryVec) == 0 {
		var err error
		queryVec, err = h.queryCache.Get(query)
		if err != nil || queryVec == nil {
			return bm25Scores
		}
	} else {
		h.PutQuery(query, queryVec)
	}

	// Get tool embeddings in batch.
	toolVecs, err := h.toolCache.GetBatch(toolTexts)
	if err != nil {
		return bm25Scores
	}

	// Min-max normalize BM25 scores.
	normBM25 := normalizeRetrievalScores(bm25Scores)

	// Compute fused scores over ALL candidates, not just BM25 hits. The whole
	// point of the dense channel is to rescue semantically relevant tools that
	// keyword scoring misses (e.g. a Chinese query against English tool
	// descriptions). Iterating only over bm25Scores keys would silently drop
	// every tool without token overlap — the failure mode behind git_status
	// outranking web_fetch for a weather query in production.
	// The query vector is the same for every candidate: compute its norm once
	// instead of once per tool (CosineSimilarity recomputes both norms).
	queryNorm := float64(tensor.Dot(queryVec, queryVec))
	fused := make(map[string]float64, len(toolTexts))
	for toolID := range toolTexts {
		normScore := normBM25[toolID] // 0 when the tool had no BM25 hit
		vec := toolVecs[toolID]
		if vec == nil {
			// No embedding available — use only normalized BM25 score.
			fused[toolID] = normScore
			continue
		}
		cosSim := cosineSimilarityKnownNorm(queryVec, vec, queryNorm)
		fused[toolID] = h.alpha*normScore + (1-h.alpha)*cosSim
	}

	return fused
}

// normalizeRetrievalScores scales retrieval scores by dividing by the maximum
// value, mapping the top score to 1.0 while keeping "no signal" at 0.
//
// This deliberately avoids min-max normalization: subtracting the minimum
// zeroes the weakest genuine hit (the tool ranked last among the matches) and,
// when all scores tie at a positive value (e.g. a single BM25 hit), collapses
// the only relevant tool to 0 as well. Both failure modes make downstream
// selection gates (MinCandidateRouteScore) silently drop tools that did match.
func normalizeRetrievalScores(scores map[string]float64) map[string]float64 {
	if len(scores) == 0 {
		return scores
	}

	maxVal := math.Inf(-1)
	for _, s := range scores {
		if s > maxVal {
			maxVal = s
		}
	}

	result := make(map[string]float64, len(scores))
	if maxVal <= 0 {
		// No positive signal at all: everything normalizes to 0 so selection
		// gates treat every tool as unmatched.
		for k := range scores {
			result[k] = 0.0
		}
		return result
	}

	for k, s := range scores {
		result[k] = s / maxVal
	}
	return result
}

// PutQuery seeds the query cache with a precomputed vector (e.g. the intent
// L2 RoleClassification vector). FuseScores then reuses it instead of calling
// Embed again. The vector is copied.
func (h *HybridRetriever) PutQuery(query string, vec []float32) {
	if h == nil || h.queryCache == nil || strings.TrimSpace(query) == "" || len(vec) == 0 {
		return
	}
	h.queryCache.Put(query, append([]float32(nil), vec...))
}

// Put stores a precomputed embedding for query (copied). Used to hand the
// intent L2 classification vector to Track A without a second forward pass.
func (c *QueryEmbeddingCache) Put(query string, vec []float32) {
	if c == nil || query == "" || len(vec) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[query]; ok {
		c.order.Remove(elem)
		delete(c.items, query)
	}
	if len(c.items) >= c.maxSize {
		if front := c.order.Front(); front != nil {
			evicted := c.order.Remove(front).(*queryEntry)
			delete(c.items, evicted.query)
		}
	}
	entry := &queryEntry{vec: append([]float32(nil), vec...), createdAt: time.Now(), query: query}
	c.items[query] = c.order.PushBack(entry)
}
