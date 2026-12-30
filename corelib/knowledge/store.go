package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/rerank"
	_ "modernc.org/sqlite"
)

type ImportProgressFunc func(DirectoryImportResult)

// ScanProgressFunc reports precheck progress.
// phase is "walk" (discovery) or "hash" (content hashing).
// For "walk", total may be 0 (unknown). path is the current file when available.
type ScanProgressFunc func(phase string, done, total int, path string)

type SQLiteStore struct {
	db                         *sql.DB
	dbPath                     string // for background post-import work on a separate connection
	distiller                  CardDistiller
	progressMu                 sync.Mutex // serializes callback installation and delivery
	importProgress             ImportProgressFunc
	scanProgress               ScanProgressFunc
	embedder                   embedding.Embedder
	embedderMu                 sync.RWMutex
	reranker                   rerank.Reranker
	rerankerMu                 sync.RWMutex
	embedderGeneration         uint64 // invalidates in-flight writes after a model switch
	vectorANN                  *vectorANNStore
	vectorANNEnabled           bool // opt-in: exact scan remains the safe default
	imageAssets                *ImageAssetManager
	imageDescriber             ImageDescriber
	pdfOCR                     OCRProvider   // local OCR used only for scanned/mixed PDF pages
	pdfOCRMu                   sync.RWMutex  // protects live OCR-provider reconfiguration
	imageDescSem               chan struct{} // semaphore for concurrent image description calls
	bgWG                       sync.WaitGroup
	backgroundMu               sync.Mutex // serializes background starts, waits, and shutdown
	closed                     bool
	closeOnce                  sync.Once
	closeErr                   error
	embeddingRefreshMu         sync.Mutex
	embeddingRefreshCancel     context.CancelFunc
	embeddingRefreshGen        uint64       // prevents an older refresh from clearing a newer cancel handle
	embeddingRefreshIncomplete atomic.Bool  // last pass stopped on an error; missing rows are still unembedded
	embeddingRefreshRetryAt    atomic.Int64 // unix nano; searches do not resume a failure before this
	bgCancelMu                 sync.Mutex
	bgCancel                   context.CancelFunc
	bgCancelGen                uint64 // increments per schedule; clear only matches gen
	bgCancelRequested          bool   // set if CancelBackground raced ahead of schedule
	// desktopOwnerStamp, when set, writes an empty owner_id as that user.
	// It is stored before the store is shared. Empty means do not stamp.
	desktopOwnerStamp atomic.Value // string
	// machineStamp is the id of the computer this store belongs to. Every
	// source written through it is stamped with that computer, so a note
	// keeps the identity of the machine it was written on.
	machineStamp atomic.Value // string
	// dataOntologyEnabled is the dataset-ontology switch. False, the zero
	// value, does not create the ontology working tables.
	dataOntologyEnabled atomic.Bool
}

// sameKnowledgeEmbedder reports whether both embedders address one retrieval
// space. A repeat attach of that space must not cancel a refresh already writing it.
func sameKnowledgeEmbedder(current, next embedding.Embedder) bool {
	currentAbsent := current == nil || embedding.IsNoop(current)
	nextAbsent := next == nil || embedding.IsNoop(next)
	if currentAbsent || nextAbsent {
		return currentAbsent && nextAbsent
	}
	return embeddingModelIdentifier(current) == embeddingModelIdentifier(next) && current.Dim() == next.Dim()
}

// UseEmbedder attaches the model used to embed queries on this connection.
// It does not schedule a library refresh. Short-lived search connections use
// this so opening one cannot restart or wait out the shared index build.
func (s *SQLiteStore) UseEmbedder(emb embedding.Embedder) {
	if s == nil {
		return
	}
	s.embedderMu.Lock()
	if s.closed || sameKnowledgeEmbedder(s.embedder, emb) {
		s.embedderMu.Unlock()
		return
	}
	s.embedder = emb
	s.embedderGeneration++
	s.embedderMu.Unlock()
	s.invalidateVectorANN()
}

// libraryEmbeddingRefreshInflight counts full-library rebuilds. Interactive
// search skips query embedding while one is running so it does not wait behind
// the document batches.
var libraryEmbeddingRefreshInflight atomic.Int32

// LibraryEmbeddingRefreshActive reports whether a full-library rebuild is
// embedding documents right now.
func LibraryEmbeddingRefreshActive() bool {
	return libraryEmbeddingRefreshInflight.Load() > 0
}

// embeddingRefreshRetryDelay keeps a failed rebuild from being started again
// by every search. The model is shared with those searches.
var embeddingRefreshRetryDelay = 30 * time.Second

// EmbeddingRefreshIncomplete reports that the last library rebuild stopped
// before every missing row was embedded. A later SetEmbedder of the same
// model fills only those rows.
func (s *SQLiteStore) EmbeddingRefreshIncomplete() bool {
	return s != nil && s.embeddingRefreshIncomplete.Load()
}

// EmbeddingRefreshResumeDue reports that a failed rebuild may be started again.
// Immediately after a failure this is false, so interactive search does not
// relaunch the model on every query.
func (s *SQLiteStore) EmbeddingRefreshResumeDue() bool {
	if s == nil || !s.embeddingRefreshIncomplete.Load() {
		return false
	}
	return time.Now().UnixNano() >= s.embeddingRefreshRetryAt.Load()
}

// SetEmbedder sets the embedding model for vector search and, when the
// retrieval space changes, refreshes stored vectors in the background.
// Attaching the model that is already refreshing does not cancel that job.
// After it finishes, the same model starts another pass that only fills rows
// still missing its vectors.
func (s *SQLiteStore) SetEmbedder(emb embedding.Embedder) {
	if s == nil {
		return
	}
	s.embedderMu.Lock()
	if s.closed {
		s.embedderMu.Unlock()
		return
	}
	if sameKnowledgeEmbedder(s.embedder, emb) {
		generation := s.embedderGeneration
		s.embedderMu.Unlock()
		s.startEmbeddingRefresh(emb, generation, false)
		return
	}
	s.embedder = emb
	s.embedderGeneration++
	generation := s.embedderGeneration
	s.embedderMu.Unlock()
	s.invalidateVectorANN()
	if emb == nil || embedding.IsNoop(emb) || s.db == nil {
		s.replaceEmbeddingRefreshCancel(nil)
		return
	}
	// Model identity is persisted with every vector. Switching the embedder must
	// therefore refresh stale vectors instead of comparing incompatible spaces.
	// A generation check prevents stale writes, while cancellation stops stale
	// jobs from consuming further database and model capacity after a switch.
	// Finished batches stay on disk; there is no deadline that discards them.
	s.startEmbeddingRefresh(emb, generation, true)
}

// RestartEmbeddingRefresh cancels the library rebuild in progress and starts
// another pass with the embedder already attached. SetEmbedder leaves a
// same-model pass alone; that pass is useless when it began before the
// weights existed, and search would keep skipping vectors until it finished.
func (s *SQLiteStore) RestartEmbeddingRefresh() {
	if s == nil {
		return
	}
	s.embedderMu.Lock()
	if s.closed {
		s.embedderMu.Unlock()
		return
	}
	emb := s.embedder
	generation := s.embedderGeneration
	s.embedderMu.Unlock()
	if emb == nil || embedding.IsNoop(emb) {
		return
	}
	s.startEmbeddingRefresh(emb, generation, true)
}

// startEmbeddingRefresh launches a library rebuild. replace cancels the job
// already writing a previous model. A same-model call leaves that job alone
// and only starts when nothing is running.
func (s *SQLiteStore) startEmbeddingRefresh(emb embedding.Embedder, generation uint64, replace bool) {
	if s == nil || emb == nil || embedding.IsNoop(emb) || s.db == nil || generation == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	var refreshGen uint64
	if replace {
		refreshGen = s.replaceEmbeddingRefreshCancel(cancel)
	} else {
		s.embeddingRefreshMu.Lock()
		if s.embeddingRefreshCancel != nil {
			s.embeddingRefreshMu.Unlock()
			cancel()
			return
		}
		s.embeddingRefreshGen++
		refreshGen = s.embeddingRefreshGen
		s.embeddingRefreshCancel = cancel
		s.embeddingRefreshMu.Unlock()
	}
	if !s.startBackground(func() {
		libraryEmbeddingRefreshInflight.Add(1)
		incomplete := false
		defer func() {
			// Publish the failure only after this pass has dropped its cancel
			// handle, so the next same-model attach can start the resume.
			finished := ctx.Err() == nil
			s.clearEmbeddingRefreshCancel(refreshGen)
			cancel()
			libraryEmbeddingRefreshInflight.Add(-1)
			if finished {
				s.embeddingRefreshIncomplete.Store(incomplete)
				if incomplete {
					s.embeddingRefreshRetryAt.Store(time.Now().Add(embeddingRefreshRetryDelay).UnixNano())
				} else {
					s.embeddingRefreshRetryAt.Store(0)
				}
			}
		}()
		if err := s.backfillCardEmbeddingsForGeneration(ctx, emb, generation); err != nil && ctx.Err() == nil {
			incomplete = true
			fmt.Printf("[knowledge] card embedding refresh failed: %v\n", err)
		}
		if err := s.backfillNodeEmbeddingsForGeneration(ctx, emb, generation); err != nil && ctx.Err() == nil {
			incomplete = true
			fmt.Printf("[knowledge] node embedding refresh failed: %v\n", err)
		}
		if err := s.backfillTableRowEmbeddingsForGeneration(ctx, emb, generation); err != nil && ctx.Err() == nil {
			incomplete = true
			fmt.Printf("[knowledge] table-row embedding refresh failed: %v\n", err)
		}
	}) {
		cancel()
		s.clearEmbeddingRefreshCancel(refreshGen)
	}
}

// replaceEmbeddingRefreshCancel makes cancel the sole active full-store
// refresh. Import post-work owns a separate cancellation path so changing a
// retrieval model never aborts otherwise valid import/linking work.
func (s *SQLiteStore) replaceEmbeddingRefreshCancel(cancel context.CancelFunc) uint64 {
	if s == nil {
		return 0
	}
	s.embeddingRefreshMu.Lock()
	previous := s.embeddingRefreshCancel
	s.embeddingRefreshGen++
	generation := s.embeddingRefreshGen
	s.embeddingRefreshCancel = cancel
	s.embeddingRefreshMu.Unlock()
	if previous != nil {
		previous()
	}
	return generation
}

func (s *SQLiteStore) clearEmbeddingRefreshCancel(generation uint64) {
	if s == nil || generation == 0 {
		return
	}
	s.embeddingRefreshMu.Lock()
	if s.embeddingRefreshGen == generation {
		s.embeddingRefreshCancel = nil
	}
	s.embeddingRefreshMu.Unlock()
}

// HasEmbedder reports whether a non-noop embedding model is wired for hybrid search.
func (s *SQLiteStore) HasEmbedder() bool {
	emb := s.currentEmbedder()
	return emb != nil && !embedding.IsNoop(emb)
}

func (s *SQLiteStore) currentEmbedder() embedding.Embedder {
	emb, _ := s.currentEmbedderSnapshot()
	return emb
}

func (s *SQLiteStore) currentEmbedderSnapshot() (embedding.Embedder, uint64) {
	if s == nil {
		return nil, 0
	}
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	return s.embedder, s.embedderGeneration
}

func (s *SQLiteStore) isEmbedderGenerationCurrent(generation uint64) bool {
	if s == nil {
		return false
	}
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	return generation != 0 && s.embedderGeneration == generation
}

// SetApproximateVectorSearch enables the in-process LSH candidate index for
// vector retrieval. It is opt-in because exact SQLite scanning remains the
// correctness baseline; callers can shadow-test ANN before enabling it for a
// tenant or deployment.
func (s *SQLiteStore) SetApproximateVectorSearch(enabled bool) {
	if s == nil {
		return
	}
	s.embedderMu.Lock()
	s.vectorANNEnabled = enabled
	s.embedderMu.Unlock()
}

func (s *SQLiteStore) approximateVectorSearchEnabled() bool {
	if s == nil {
		return false
	}
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	return s.vectorANNEnabled
}

func knowledgeSQLiteDSN(dbPath string) string {
	return dbPath + "?_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)&_pragma=mmap_size(67108864)"
}

func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("knowledge sqlite: db path is required")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("knowledge sqlite: create parent: %w", err)
	}
	db, err := sql.Open("sqlite", knowledgeSQLiteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("knowledge sqlite open: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := applyPragmas(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureSchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureEmbeddingMetadataSchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("knowledge sqlite embedding metadata schema: %w", err)
	}
	store := &SQLiteStore{db: db, dbPath: dbPath, vectorANN: newVectorANNStore()}
	// Owners and projects become memberships. Empty owners stay empty until a
	// desktop open passes a stamp.
	if err := store.EnsureMembershipBackfill(context.Background(), ""); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *SQLiteStore) SetCardDistiller(distiller CardDistiller) {
	if s != nil {
		s.distiller = distiller
	}
}

func (s *SQLiteStore) SetImportProgressCallback(callback ImportProgressFunc) {
	if s != nil {
		s.progressMu.Lock()
		s.importProgress = callback
		s.progressMu.Unlock()
	}
}

func (s *SQLiteStore) SetScanProgressCallback(callback ScanProgressFunc) {
	if s != nil {
		s.progressMu.Lock()
		s.scanProgress = callback
		s.progressMu.Unlock()
	}
}

// emitImportProgress serializes callback invocation as well as callback reads.
// Directory import post-work intentionally continues in the background after
// the foreground function returns, so callers may otherwise observe their own
// progress state mutate concurrently. Callbacks run under this lock by design:
// progress is advisory and must remain ordered; they must not call a setter on
// the same store.
func (s *SQLiteStore) emitImportProgress(progress DirectoryImportResult) {
	if s == nil {
		return
	}
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	if s.importProgress != nil {
		s.importProgress(progress)
	}
}

func (s *SQLiteStore) hasImportProgressCallback() bool {
	if s == nil {
		return false
	}
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	return s.importProgress != nil
}

func (s *SQLiteStore) currentScanProgressCallback() ScanProgressFunc {
	if s == nil {
		return nil
	}
	return func(phase string, done, total int, path string) {
		s.progressMu.Lock()
		defer s.progressMu.Unlock()
		if s.scanProgress != nil {
			s.scanProgress(phase, done, total, path)
		}
	}
}

// CancelBackground aborts in-flight import post-work (topic linking / node embeddings).
// File ingest already committed is not rolled back. Safe to call multiple times.
// If called before post-work is scheduled, the next schedule starts already cancelled.
func (s *SQLiteStore) CancelBackground() {
	if s == nil {
		return
	}
	s.bgCancelMu.Lock()
	s.bgCancelRequested = true
	cancel := s.bgCancel
	s.bgCancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// setBackgroundCancel installs cancel for the next post-work run and returns a
// generation token. clearBackgroundCancel(gen) only clears when gen still matches,
// so a finished older run cannot wipe a newer cancel handle.
func (s *SQLiteStore) setBackgroundCancel(cancel context.CancelFunc) uint64 {
	if s == nil {
		return 0
	}
	s.bgCancelMu.Lock()
	prev := s.bgCancel
	s.bgCancelGen++
	gen := s.bgCancelGen
	s.bgCancel = cancel
	if s.bgCancelRequested && cancel != nil {
		cancel()
	}
	s.bgCancelMu.Unlock()
	// Abort any overlapping prior post-work so its cancel handle is not leaked.
	if prev != nil {
		prev()
	}
	return gen
}

func (s *SQLiteStore) clearBackgroundCancel(gen uint64) {
	if s == nil {
		return
	}
	s.bgCancelMu.Lock()
	if gen == 0 || s.bgCancelGen == gen {
		s.bgCancel = nil
		s.bgCancelRequested = false
	}
	s.bgCancelMu.Unlock()
}

// SetImageAssetManager sets the image asset manager for storing extracted images.
func (s *SQLiteStore) SetImageAssetManager(mgr *ImageAssetManager) {
	if s != nil {
		s.imageAssets = mgr
	}
}

// SetImageDescriber sets the image description provider (Vision LLM + OCR).
func (s *SQLiteStore) SetImageDescriber(describer ImageDescriber) {
	if s != nil {
		s.imageDescriber = describer
		// Concurrent image descriptions (OCR/vision). Cap at 4 to avoid API stampede
		// while still utilizing multi-core OCR on multi-image documents.
		if s.imageDescSem == nil {
			n := 4
			if n > importParallelWorkers(8) {
				n = importParallelWorkers(8)
			}
			if n < 2 {
				n = 2
			}
			s.imageDescSem = make(chan struct{}, n)
		}
	}
}

// SetPDFOCRProvider configures the local OCR engine used to turn scanned PDF
// pages into searchable knowledge nodes. The provider is process-owned; this
// store only borrows it and never closes it.
func (s *SQLiteStore) SetPDFOCRProvider(provider OCRProvider) {
	if s != nil {
		s.pdfOCRMu.Lock()
		s.pdfOCR = provider
		s.pdfOCRMu.Unlock()
	}
}

// currentPDFOCRProvider returns one stable provider snapshot for an OCR job.
// The GUI may replace the shared runtime while imports are active, so callers
// must not read pdfOCR directly after this boundary.
func (s *SQLiteStore) currentPDFOCRProvider() OCRProvider {
	if s == nil {
		return nil
	}
	s.pdfOCRMu.RLock()
	provider := s.pdfOCR
	s.pdfOCRMu.RUnlock()
	return provider
}

// ImageAssets returns the configured image asset manager (may be nil).
func (s *SQLiteStore) ImageAssets() *ImageAssetManager {
	if s == nil {
		return nil
	}
	return s.imageAssets
}

// ImageAssetBaseDir returns the configured image asset root for consumers that
// need to build an in-process display thumbnail. It is intentionally only a
// local capability: HTTP/API callers must use authenticated image URLs instead
// of exposing this filesystem location.
func (s *SQLiteStore) ImageAssetBaseDir() string {
	if assets := s.ImageAssets(); assets != nil {
		return assets.BaseDir()
	}
	return ""
}

// FindImageAssetSource resolves an image asset to its owning source. This is
// used by authenticated HTTP handlers before serving a thumbnail or original.
// It supports canonical metadata-backed assets plus standalone image sources.
func (s *SQLiteStore) FindImageAssetSource(ctx context.Context, assetID string) (Source, error) {
	// Asset IDs are external lookup tokens at this boundary. Do not trim them:
	// otherwise a request for " asset-id " could authorize the distinct
	// managed asset named "asset-id".
	if s == nil || s.db == nil || !IsSafeImageAssetID(assetID) {
		return Source{}, sql.ErrNoRows
	}
	// Standalone images use source ID as the asset ID. They may also own embedded
	// assets from legacy image-source imports, so enforce the same ownership
	// relation as document-backed image nodes instead of treating the source ID
	// as an unconditional authorization token.
	if source, err := s.GetSource(ctx, assetID); err == nil && source.Kind == SourceKindImage {
		return source, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at
		FROM document_nodes n JOIN knowledge_sources s ON s.id = n.source_id
	WHERE n.type = ? AND n.image_asset_id = ?`, NodeTypeImage, assetID)
	if err != nil {
		return Source{}, err
	}
	defer rows.Close()
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return Source{}, err
		}
		if imageAssetBelongsToSource(assetID, source) {
			return source, nil
		}
	}
	if err := rows.Err(); err != nil {
		return Source{}, err
	}
	return Source{}, sql.ErrNoRows
}

// imageAssetBelongsToSource verifies the import-time asset ownership contract
// before a source is used for authorization. A standalone image owns the asset
// named after its source ID; embedded assets use the owning document source ID
// plus an underscore suffix. This prevents a malformed database node from
// borrowing another source's asset ID and bypassing source-level read scopes.
func imageAssetBelongsToSource(assetID string, source Source) bool {
	return ImageAssetIDBelongsToSourceID(assetID, source.ID)
}

// ImageAssetIDBelongsToSourceID is the common ownership rule for image
// authorization and filesystem lifecycle work. Keep it centralized so an
// untrusted metadata row cannot cause cleanup to delete a different source's
// asset even if lookup correctly rejects the same claim. It is also used by
// delivery layers before publishing a media reference for a search result.
func ImageAssetIDBelongsToSourceID(assetID, sourceID string) bool {
	return IsSafeImageAssetID(assetID) && IsSafeImageAssetID(sourceID) &&
		(assetID == sourceID || strings.HasPrefix(assetID, sourceID+"_"))
}

// WaitBackground blocks until async import post-work (linking/embedding) finishes.
// ImportDirectory returns before that work completes so the UI can unblock early;
// callers that need embeddings immediately should WaitBackground (or Close).
func (s *SQLiteStore) WaitBackground() {
	if s == nil {
		return
	}
	// Keep starts out of the zero-counter window while Wait is active. Besides
	// making this a stable flush point, this follows sync.WaitGroup's contract:
	// a positive Add after the counter reaches zero must happen before Wait.
	s.backgroundMu.Lock()
	s.bgWG.Wait()
	s.backgroundMu.Unlock()
}

func (s *SQLiteStore) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		// Close the launch gate before waiting, otherwise a concurrent model
		// switch can add a refresh while Close is draining the WaitGroup. Embedder
		// writers take this lock first, so no SetEmbedder can observe an open store
		// after shutdown has started.
		s.embedderMu.Lock()
		s.backgroundMu.Lock()
		s.closed = true
		s.backgroundMu.Unlock()
		s.embedderMu.Unlock()
		s.replaceEmbeddingRefreshCancel(nil)
		// Cancel then wait so shutdown does not block on full post-work.
		s.CancelBackground()
		s.WaitBackground()
		s.clearOntologyGenerations()
		if s.db != nil {
			s.closeErr = s.db.Close()
		}
	})
	return s.closeErr
}

// startBackground starts a tracked task unless shutdown has begun. The mutex
// also keeps Add from racing with WaitBackground/Close at a zero counter.
func (s *SQLiteStore) startBackground(run func()) bool {
	if s == nil || run == nil {
		return false
	}
	// Pair with Close: model updates take embedderMu before trying to launch a
	// task, and Close marks the launch gate closed while holding the same lock.
	s.embedderMu.RLock()
	defer s.embedderMu.RUnlock()
	s.backgroundMu.Lock()
	if s.closed {
		s.backgroundMu.Unlock()
		return false
	}
	s.bgWG.Add(1)
	s.backgroundMu.Unlock()
	go func() {
		defer s.bgWG.Done()
		run()
	}()
	return true
}

func applyPragmas(db *sql.DB) error {
	stmts := []string{
		`PRAGMA busy_timeout=5000`,
		`PRAGMA journal_mode=WAL`,
		`PRAGMA synchronous=NORMAL`,
		`PRAGMA foreign_keys=ON`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			if stmt == `PRAGMA journal_mode=WAL` && IsSQLiteLockedError(err) {
				continue
			}
			return fmt.Errorf("knowledge sqlite pragma %q: %w", stmt, err)
		}
	}
	return nil
}

func IsSQLiteLockedError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") || strings.Contains(message, "database table is locked") || strings.Contains(message, "sqlite_busy")
}

func isSQLiteLockedError(err error) bool {
	return IsSQLiteLockedError(err)
}

func createTables(db *sql.DB) error {
	stmts := []string{
		sourceMachinesTable,
		`CREATE TABLE IF NOT EXISTS knowledge_sources (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			uri TEXT NOT NULL,
			canonical_uri TEXT,
			title TEXT,
			author TEXT,
			site_name TEXT,
			published_at TEXT,
			fetched_at TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			owner_id TEXT,
			tenant_id TEXT,
			project_path TEXT,
			topic_hint TEXT,
			source_trust REAL DEFAULT 0.5,
			batch_id TEXT,
			relative_path TEXT,
			status TEXT NOT NULL,
			error_message TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_source_versions (
			id TEXT PRIMARY KEY,
			source_id TEXT NOT NULL,
			kind TEXT,
			uri TEXT,
			canonical_uri TEXT,
			title TEXT,
			content_hash TEXT,
			status TEXT,
			reason TEXT,
			fetched_at TEXT,
			node_count INTEGER DEFAULT 0,
			card_count INTEGER DEFAULT 0,
			fact_count INTEGER DEFAULT 0,
			created_at TEXT NOT NULL,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_source_labels (
			source_id TEXT NOT NULL,
			label TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY(source_id, label),
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_source_links (
			source_id TEXT NOT NULL,
			related_source_id TEXT NOT NULL,
			relation TEXT NOT NULL,
			score REAL DEFAULT 0,
			terms_json TEXT,
			evidence_json TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY(source_id, related_source_id, relation),
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE,
			FOREIGN KEY(related_source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_source_link_events (
			id TEXT PRIMARY KEY,
			source_id TEXT NOT NULL,
			related_source_id TEXT NOT NULL,
			relation TEXT NOT NULL,
			action TEXT NOT NULL,
			score REAL DEFAULT 0,
			terms_json TEXT,
			evidence_json TEXT,
			note TEXT,
			created_at TEXT NOT NULL,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE,
			FOREIGN KEY(related_source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS document_nodes (
			id TEXT PRIMARY KEY,
			source_id TEXT NOT NULL,
			parent_id TEXT,
			type TEXT NOT NULL,
			title TEXT,
			text TEXT,
			level INTEGER DEFAULT 0,
			page INTEGER DEFAULT 0,
			sheet_name TEXT,
			row_range TEXT,
			col_range TEXT,
			xpath TEXT,
			offset INTEGER DEFAULT 0,
			metadata_json TEXT,
			token_count INTEGER DEFAULT 0,
			image_asset_id TEXT NOT NULL DEFAULT '',
			chunk_index INTEGER NOT NULL DEFAULT 0,
			extractor TEXT NOT NULL DEFAULT '',
			language TEXT NOT NULL DEFAULT '',
			script TEXT NOT NULL DEFAULT '',
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS document_nodes_fts USING fts5(node_id UNINDEXED, title, text)`,
		`CREATE TABLE IF NOT EXISTS knowledge_cards (
			id TEXT PRIMARY KEY,
			source_id TEXT NOT NULL,
			node_id TEXT,
			title TEXT,
			claim TEXT NOT NULL,
			summary TEXT,
			entities_json TEXT,
			topics_json TEXT,
			tags_json TEXT,
			project_path TEXT,
			owner_id TEXT,
			tenant_id TEXT,
			valid_at TEXT,
			invalid_at TEXT,
			confidence REAL DEFAULT 0.5,
			importance REAL DEFAULT 1.0,
			source_trust REAL DEFAULT 0.5,
			embedding BLOB,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_cards_fts USING fts5(card_id UNINDEXED, title, claim, summary)`,
		`CREATE TABLE IF NOT EXISTS knowledge_facts (
			id TEXT PRIMARY KEY,
			card_id TEXT NOT NULL,
			source_id TEXT NOT NULL,
			subject TEXT NOT NULL,
			predicate TEXT NOT NULL,
			object TEXT NOT NULL,
			negated INTEGER DEFAULT 0,
			valid_at TEXT,
			invalid_at TEXT,
			confidence REAL DEFAULT 0.5,
			FOREIGN KEY(card_id) REFERENCES knowledge_cards(id) ON DELETE CASCADE,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_facts_fts USING fts5(fact_id UNINDEXED, subject, predicate, object)`,
		`CREATE TABLE IF NOT EXISTS knowledge_card_suppressions (
			card_id TEXT PRIMARY KEY,
			reason TEXT,
			created_at TEXT NOT NULL,
			FOREIGN KEY(card_id) REFERENCES knowledge_cards(id) ON DELETE CASCADE
		)`,
		// Lifecycle audit is intentionally bounded. Recall evidence needs its own
		// durable uniqueness boundary so an old callback cannot be counted again
		// after audit entries have been compacted.
		`CREATE TABLE IF NOT EXISTS coding_experience_recall_outcomes (
			experience_id TEXT NOT NULL,
			evidence_id TEXT NOT NULL,
			task_succeeded INTEGER NOT NULL,
			recorded_at TEXT NOT NULL,
			PRIMARY KEY(experience_id, evidence_id),
			FOREIGN KEY(experience_id) REFERENCES knowledge_sources(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_url_domain_policies (
			domain TEXT PRIMARY KEY,
			action TEXT NOT NULL,
			reason TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_import_batches (
			id TEXT PRIMARY KEY,
			root_path TEXT NOT NULL,
			owner_id TEXT,
			tenant_id TEXT,
			project_path TEXT,
			topic_hint TEXT,
			recursive INTEGER DEFAULT 1,
			include_exts_json TEXT,
			exclude_globs_json TEXT,
			max_file_bytes INTEGER DEFAULT 0,
			status TEXT NOT NULL,
			total_files INTEGER DEFAULT 0,
			queued_files INTEGER DEFAULT 0,
			imported_files INTEGER DEFAULT 0,
			skipped_files INTEGER DEFAULT 0,
			failed_files INTEGER DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_import_items (
			id TEXT PRIMARY KEY,
			batch_id TEXT NOT NULL,
			source_id TEXT,
			file_path TEXT NOT NULL,
			relative_path TEXT,
			file_hash TEXT,
			file_size INTEGER DEFAULT 0,
			kind TEXT,
			status TEXT NOT NULL,
			error_message TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY(batch_id) REFERENCES knowledge_import_batches(id) ON DELETE CASCADE,
			FOREIGN KEY(source_id) REFERENCES knowledge_sources(id) ON DELETE SET NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_document_nodes_type ON document_nodes(type)`,
		`CREATE INDEX IF NOT EXISTS idx_document_nodes_parent ON document_nodes(parent_id, offset, id)`,
		`CREATE INDEX IF NOT EXISTS idx_sources_scope ON knowledge_sources(tenant_id, owner_id, project_path, kind, status)`,
		`CREATE INDEX IF NOT EXISTS idx_sources_hash ON knowledge_sources(content_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_sources_batch ON knowledge_sources(batch_id, relative_path)`,
		`CREATE INDEX IF NOT EXISTS idx_source_versions_source ON knowledge_source_versions(source_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_source_labels_label ON knowledge_source_labels(label, source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_source_links_related ON knowledge_source_links(related_source_id, relation, score DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_source_link_events_source ON knowledge_source_link_events(source_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_source_link_events_related ON knowledge_source_link_events(related_source_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_cards_scope ON knowledge_cards(tenant_id, owner_id, project_path, updated_at)`,
		`CREATE INDEX IF NOT EXISTS idx_cards_source_id ON knowledge_cards(source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cards_node_id ON knowledge_cards(node_id) WHERE node_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_facts_subject ON knowledge_facts(subject)`,
		`CREATE INDEX IF NOT EXISTS idx_facts_object ON knowledge_facts(object)`,
		`CREATE INDEX IF NOT EXISTS idx_facts_card_id ON knowledge_facts(card_id)`,
		`CREATE INDEX IF NOT EXISTS idx_facts_source_id ON knowledge_facts(source_id)`,
		`CREATE INDEX IF NOT EXISTS idx_coding_experience_recall_outcomes_experience ON coding_experience_recall_outcomes(experience_id, recorded_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_import_items_batch ON knowledge_import_items(batch_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_import_items_source_id ON knowledge_import_items(source_id) WHERE source_id IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS idx_import_items_hash ON knowledge_import_items(file_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_url_domain_policies_action ON knowledge_url_domain_policies(action)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("knowledge sqlite schema: %w", err)
		}
	}
	if err := ensureDocumentNodeIndexedColumns(context.Background(), db); err != nil {
		return err
	}
	if err := ensureMembershipTable(context.Background(), db); err != nil {
		return err
	}
	if err := ensureKnowledgeOrganizationSchema(context.Background(), db); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteStore) SaveSource(ctx context.Context, source Source) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.insertSource(ctx, tx, source); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) SaveDocumentNode(ctx context.Context, node DocumentNode) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	if node.ID == "" {
		node.ID = NewID("kdn")
	}
	// This low-level write API is also used by callers that bypass the normal
	// parse/import builders. Apply the same normalization, language metadata and
	// bounded chunking here so those nodes remain first-class multilingual
	// retrieval evidence rather than an unindexed exception.
	prepared := annotateMultilingualNodes([]DocumentNode{node})
	if len(prepared) == 0 {
		return nil
	}
	// A stable caller-supplied ID represents one logical node. Replacing it
	// must remove its previous chunks and vector metadata first; otherwise an
	// old child remains searchable after the parent was rewritten as short text.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteDocumentNodeTreeTx(ctx, tx, node.ID); err != nil {
		return err
	}
	for _, current := range prepared {
		if err := saveDocumentNodeTx(ctx, tx, current); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateVectorANN()
	return nil
}

func deleteDocumentNodeTreeTx(ctx context.Context, tx *sql.Tx, rootID string) error {
	nodeIDs, _, err := inspectNodeTreeTx(ctx, tx, rootID)
	if err != nil {
		return err
	}
	return deleteNodesByIDsTx(ctx, tx, nodeIDs)
}

const fragmentDeleteIDChunk = 400

func deleteNodesByIDsTx(ctx context.Context, tx *sql.Tx, nodeIDs []string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	for start := 0; start < len(nodeIDs); start += fragmentDeleteIDChunk {
		end := start + fragmentDeleteIDChunk
		if end > len(nodeIDs) {
			end = len(nodeIDs)
		}
		chunk := nodeIDs[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		stmts := []string{
			`DELETE FROM knowledge_embedding_metadata WHERE entity_type = 'card' AND entity_id IN (SELECT id FROM knowledge_cards WHERE node_id IN (` + placeholders + `))`,
			`DELETE FROM knowledge_facts_fts WHERE fact_id IN (SELECT id FROM knowledge_facts WHERE card_id IN (SELECT id FROM knowledge_cards WHERE node_id IN (` + placeholders + `)))`,
			`DELETE FROM knowledge_cards_fts WHERE card_id IN (SELECT id FROM knowledge_cards WHERE node_id IN (` + placeholders + `))`,
			`DELETE FROM knowledge_facts WHERE card_id IN (SELECT id FROM knowledge_cards WHERE node_id IN (` + placeholders + `))`,
			`DELETE FROM knowledge_card_suppressions WHERE card_id IN (SELECT id FROM knowledge_cards WHERE node_id IN (` + placeholders + `))`,
			`DELETE FROM knowledge_cards WHERE node_id IN (` + placeholders + `)`,
			`DELETE FROM knowledge_embedding_metadata WHERE entity_type = 'node' AND entity_id IN (` + placeholders + `)`,
			`DELETE FROM document_nodes_fts WHERE node_id IN (` + placeholders + `)`,
			`DELETE FROM document_nodes WHERE id IN (` + placeholders + `)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return err
			}
		}
	}
	return nil
}

func documentNodeIndexedFields(meta map[string]string) (imageAssetID string, chunkIndex int, extractor, language, script string) {
	if len(meta) == 0 {
		return "", 0, "", "", ""
	}
	imageAssetID = meta[MetaImageAssetID]
	chunkIndex, _ = strconv.Atoi(strings.TrimSpace(meta["chunk_index"]))
	extractor = meta["extractor"]
	language = meta["language"]
	script = meta["script"]
	return imageAssetID, chunkIndex, extractor, language, script
}

func ensureDocumentNodeIndexedColumns(ctx context.Context, db *sql.DB) error {
	exists, err := tableExists(ctx, db, "document_nodes")
	if err != nil || !exists {
		return err
	}
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(document_nodes)`)
	if err != nil {
		return fmt.Errorf("inspect document_nodes schema: %w", err)
	}
	var hasImageAssetID, hasChunkIndex, hasExtractor, hasLanguage, hasScript bool
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("scan document_nodes schema: %w", err)
		}
		switch name {
		case "image_asset_id":
			hasImageAssetID = true
		case "chunk_index":
			hasChunkIndex = true
		case "extractor":
			hasExtractor = true
		case "language":
			hasLanguage = true
		case "script":
			hasScript = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate document_nodes schema: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	needAlter := !hasImageAssetID || !hasChunkIndex || !hasExtractor || !hasLanguage || !hasScript
	if needAlter {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin document_nodes migration: %w", err)
		}
		defer tx.Rollback()
		for _, col := range []struct {
			have bool
			ddl  string
			name string
		}{
			{hasImageAssetID, `ALTER TABLE document_nodes ADD COLUMN image_asset_id TEXT NOT NULL DEFAULT ''`, "image_asset_id"},
			{hasChunkIndex, `ALTER TABLE document_nodes ADD COLUMN chunk_index INTEGER NOT NULL DEFAULT 0`, "chunk_index"},
			{hasExtractor, `ALTER TABLE document_nodes ADD COLUMN extractor TEXT NOT NULL DEFAULT ''`, "extractor"},
			{hasLanguage, `ALTER TABLE document_nodes ADD COLUMN language TEXT NOT NULL DEFAULT ''`, "language"},
			{hasScript, `ALTER TABLE document_nodes ADD COLUMN script TEXT NOT NULL DEFAULT ''`, "script"},
		} {
			if !col.have {
				if _, err := tx.ExecContext(ctx, col.ddl); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
					return fmt.Errorf("add document_nodes.%s: %w", col.name, err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE document_nodes
			SET image_asset_id = CASE WHEN json_valid(metadata_json) AND json_type(metadata_json, '$.image_asset_id') = 'text' THEN COALESCE(json_extract(metadata_json, '$.image_asset_id'), '') ELSE '' END,
				chunk_index = CAST(CASE WHEN json_valid(metadata_json) THEN COALESCE(json_extract(metadata_json, '$.chunk_index'), '0') ELSE '0' END AS INTEGER),
				extractor = CASE WHEN json_valid(metadata_json) THEN COALESCE(json_extract(metadata_json, '$.extractor'), '') ELSE '' END,
				language = CASE WHEN json_valid(metadata_json) THEN COALESCE(json_extract(metadata_json, '$.language'), '') ELSE '' END,
				script = CASE WHEN json_valid(metadata_json) THEN COALESCE(json_extract(metadata_json, '$.script'), '') ELSE '' END
			WHERE metadata_json IS NOT NULL AND metadata_json != '' AND metadata_json != '{}'`); err != nil {
			return fmt.Errorf("backfill document_nodes indexed columns: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit document_nodes migration: %w", err)
		}
	}
	// CREATE INDEX takes the schema write lock even when the index already
	// exists. Probe sqlite_master in one query so an already-migrated database
	// does zero writes on open and does not block behind an active import writer.
	indexes := []struct {
		name string
		ddl  string
	}{
		{"idx_document_nodes_type_image_asset", `CREATE INDEX IF NOT EXISTS idx_document_nodes_type_image_asset ON document_nodes(type, image_asset_id) WHERE image_asset_id != ''`},
		{"idx_document_nodes_source_order", `CREATE INDEX IF NOT EXISTS idx_document_nodes_source_order ON document_nodes(source_id, offset, level, chunk_index, id)`},
		{"idx_document_nodes_parent_chunk", `CREATE INDEX IF NOT EXISTS idx_document_nodes_parent_chunk ON document_nodes(parent_id, chunk_index, offset, id)`},
		{"idx_document_nodes_language", `CREATE INDEX IF NOT EXISTS idx_document_nodes_language ON document_nodes(language)`},
		{"idx_document_nodes_script", `CREATE INDEX IF NOT EXISTS idx_document_nodes_script ON document_nodes(script)`},
	}
	existingIdx := make(map[string]bool, len(indexes))
	idxRows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name IN (
		'idx_document_nodes_type_image_asset',
		'idx_document_nodes_source_order',
		'idx_document_nodes_parent_chunk',
		'idx_document_nodes_language',
		'idx_document_nodes_script'
	)`)
	if err != nil {
		return fmt.Errorf("inspect document_nodes indexes: %w", err)
	}
	for idxRows.Next() {
		var name string
		if err := idxRows.Scan(&name); err != nil {
			idxRows.Close()
			return fmt.Errorf("scan document_nodes indexes: %w", err)
		}
		existingIdx[name] = true
	}
	if err := idxRows.Err(); err != nil {
		idxRows.Close()
		return fmt.Errorf("iterate document_nodes indexes: %w", err)
	}
	if err := idxRows.Close(); err != nil {
		return err
	}
	for _, idx := range indexes {
		if !existingIdx[idx.name] {
			if _, err := db.ExecContext(ctx, idx.ddl); err != nil {
				return fmt.Errorf("create document_nodes index %s: %w", idx.name, err)
			}
		}
	}
	return nil
}

func saveDocumentNodeTx(ctx context.Context, tx *sql.Tx, node DocumentNode) error {
	node = sanitizeSnapshotDocumentNode(node)
	meta, _ := json.Marshal(node.Metadata)
	imageAssetID, chunkIndex, extractor, language, script := documentNodeIndexedFields(node.Metadata)
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO document_nodes
		(id, source_id, parent_id, type, title, text, level, page, sheet_name, row_range, col_range, xpath, offset, metadata_json, token_count, image_asset_id, chunk_index, extractor, language, script)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		node.ID, node.SourceID, node.ParentID, node.Type, node.Title, node.Text, node.Level, node.Page, node.SheetName,
		node.RowRange, node.ColRange, node.XPath, node.Offset, string(meta), node.TokenCount, imageAssetID, chunkIndex, extractor, language, script,
	)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_nodes_fts WHERE node_id = ?`, node.ID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO document_nodes_fts(node_id, title, text) VALUES (?, ?, ?)`, node.ID, segmentTextForFTS(node.Title), segmentTextForFTS(node.Text))
	return err
}

func (s *SQLiteStore) SaveCard(ctx context.Context, card Card) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("knowledge store is nil")
	}
	if card.ID == "" {
		card.ID = NewID("kcard")
	}
	now := time.Now().UTC()
	if card.CreatedAt.IsZero() {
		card.CreatedAt = now
	}
	if card.UpdatedAt.IsZero() {
		card.UpdatedAt = now
	}
	if card.Confidence <= 0 {
		card.Confidence = 0.5
	}
	if card.Importance <= 0 {
		card.Importance = 1
	}
	if card.SourceTrust <= 0 {
		card.SourceTrust = 0.5
	}
	entitiesJSON, _ := json.Marshal(card.Entities)
	topicsJSON, _ := json.Marshal(card.Topics)
	tagsJSON, _ := json.Marshal(card.Tags)
	var embBlob interface{}
	if len(card.Embedding) > 0 {
		if !validEmbeddingVector(card.Embedding, 0) {
			return fmt.Errorf("card embedding is invalid")
		}
		embBlob = float32SliceToBytes(card.Embedding)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, insertCardSQL,
		card.ID, card.SourceID, nullableString(card.NodeID), card.Title, card.Claim, card.Summary, string(entitiesJSON), string(topicsJSON), string(tagsJSON),
		card.ProjectPath, card.OwnerID, card.TenantID, formatTime(card.ValidAt), formatTime(card.InvalidAt), card.Confidence, card.Importance,
		card.SourceTrust, embBlob, formatTime(card.CreatedAt), formatTime(card.UpdatedAt),
	); err != nil {
		return err
	}
	ftsSummary := cardFTSSummary(card)
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_cards_fts WHERE card_id = ?`, card.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO knowledge_cards_fts(card_id, title, claim, summary) VALUES (?, ?, ?, ?)`, card.ID, segmentTextForFTS(card.Title), segmentTextForFTS(card.Claim), segmentTextForFTS(ftsSummary)); err != nil {
		return err
	}
	if len(card.Embedding) > 0 {
		emb := s.currentEmbedder()
		// Directly supplied vectors are only searchable when they exactly match
		// the configured model's declared space. Never keep a former association
		// after accepting a differently shaped vector: it would make the row look
		// fresh to backfill even though cosine search must skip its blob.
		if emb != nil && emb.Dim() == len(card.Embedding) {
			if err := upsertEmbeddingMetadataTx(ctx, tx, embeddingEntityCard, card.ID, embeddingModelIdentifier(emb), len(card.Embedding)); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata WHERE entity_type = 'card' AND entity_id = ?`, card.ID); err != nil {
			return err
		}
	} else {
		// The upsert cleared the vector, so make the old model association
		// ineligible immediately; a later backfill may safely create a new one.
		if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata WHERE entity_type = 'card' AND entity_id = ?`, card.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateVectorANN()
	return nil
}

func (s *SQLiteStore) DistillAndSaveCards(ctx context.Context, tx *sql.Tx, source Source, nodes []DocumentNode) (Source, error) {
	return s.DistillAndSaveCardsWithMode(ctx, tx, source, nodes, DistillModeAuto)
}

func (s *SQLiteStore) DistillAndSaveCardsWithMode(ctx context.Context, tx *sql.Tx, source Source, nodes []DocumentNode, mode string) (Source, error) {
	// Single-file / multi-node fast path: parallel FTS + prepared inserts.
	return s.distillAndSaveCardsFast(ctx, tx, source, nodes, mode)
}

func (s *SQLiteStore) ListSources(ctx context.Context, opts ListSourcesOptions) ([]Source, error) {
	opts.OwnerID = strings.TrimSpace(opts.OwnerID)
	opts.TenantID = strings.TrimSpace(opts.TenantID)
	opts.BatchID = strings.TrimSpace(opts.BatchID)
	opts.ProjectPath = strings.TrimSpace(opts.ProjectPath)
	opts.SearchScope = strings.ToLower(strings.TrimSpace(opts.SearchScope))
	opts.Status = strings.ToLower(strings.TrimSpace(opts.Status))
	opts.Kind = strings.ToLower(strings.TrimSpace(opts.Kind))
	opts.Domain = strings.TrimSpace(opts.Domain)
	opts.Label = strings.TrimSpace(opts.Label)
	opts.Query = strings.TrimSpace(opts.Query)
	opts.CoverageFilter = strings.TrimSpace(opts.CoverageFilter)
	if opts.Limit <= 0 {
		opts.Limit = 100
	}
	if opts.Limit > 5000 {
		opts.Limit = 5000
	}
	if opts.Offset < 0 {
		opts.Offset = 0
	}
	where := []string{"1=1"}
	args := make([]interface{}, 0)
	if opts.TenantID != "" {
		where = append(where, "tenant_id = ?")
		args = append(args, opts.TenantID)
	}
	where, args = appendSourceOwnershipFilters(where, args, "", ownerScope{
		ID:            opts.OwnerID,
		Lineage:       opts.OwnerLineage,
		IncludeEmpty:  opts.IncludeEmptyOwner,
		UseMembership: opts.UseMembership,
	}, opts.SearchScope, opts.ProjectPath)
	if opts.BatchID != "" {
		where = append(where, "batch_id = ?")
		args = append(args, opts.BatchID)
	}
	sourceIDs := normalizeSearchIDs(append(append([]string{}, opts.SourceIDs...), opts.SourceID))
	if len(sourceIDs) == 1 {
		where = append(where, "id = ?")
		args = append(args, sourceIDs[0])
	} else if len(sourceIDs) > 1 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(sourceIDs)), ",")
		where = append(where, "id IN ("+placeholders+")")
		for _, id := range sourceIDs {
			args = append(args, id)
		}
	}
	if opts.Status != "" {
		where, args = appendSourceStatusFilter(where, args, opts.Status)
	} else if !opts.IncludeDisabled {
		where = append(where, "status != 'disabled'")
	}
	labels := normalizeSourceLabels(append(append([]string{}, opts.Labels...), opts.Label))
	for _, label := range labels {
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = knowledge_sources.id AND sl.label = ?)")
		args = append(args, label)
	}
	where, args = appendSourceDomainFilter(where, args, "", opts.Domain)
	switch normalizeCoverageFilter(opts.CoverageFilter) {
	case "missing_nodes":
		where = append(where, "status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id)")
	case "missing_cards":
		where = append(where, "status IN ('parsed', 'distilled', 'stale') AND EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id) AND NOT EXISTS (SELECT 1 FROM knowledge_cards c WHERE c.source_id = knowledge_sources.id)")
	case "missing_facts":
		where = append(where, "status IN ('distilled', 'stale') AND EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id) AND NOT EXISTS (SELECT 1 FROM knowledge_facts f WHERE f.source_id = knowledge_sources.id)")
	case "missing_links":
		where = append(where, "status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM knowledge_source_links l WHERE l.source_id = knowledge_sources.id)")
	case "complete":
		where = append(where, "EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id)")
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_cards c WHERE c.source_id = knowledge_sources.id)")
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_facts f WHERE f.source_id = knowledge_sources.id)")
	case "has_nodes":
		where = append(where, "EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id)")
	case "has_cards":
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_cards c WHERE c.source_id = knowledge_sources.id)")
	case "has_facts":
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_facts f WHERE f.source_id = knowledge_sources.id)")
	case "has_links":
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_source_links l WHERE l.source_id = knowledge_sources.id)")
	case "pdf_ocr_needed":
		where = append(where, "kind = 'pdf' AND status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = knowledge_sources.id AND length(trim(COALESCE(n.text, ''))) >= 40)")
	case "missing_labels":
		where = append(where, "status <> 'disabled' AND NOT EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = knowledge_sources.id)")
	}
	kinds := normalizeSearchStrings(append(append([]string{}, opts.SourceKinds...), opts.Kind))
	if len(kinds) == 1 {
		where = append(where, "kind = ?")
		args = append(args, kinds[0])
	} else if len(kinds) > 1 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(kinds)), ",")
		where = append(where, "kind IN ("+placeholders+")")
		for _, kind := range kinds {
			args = append(args, kind)
		}
	}
	if query := opts.Query; query != "" {
		pattern := "%" + strings.ToLower(query) + "%"
		where = append(where, "(LOWER(COALESCE(title, '')) LIKE ? OR LOWER(COALESCE(uri, '')) LIKE ? OR LOWER(COALESCE(canonical_uri, '')) LIKE ? OR LOWER(COALESCE(relative_path, '')) LIKE ? OR LOWER(COALESCE(topic_hint, '')) LIKE ? OR LOWER(COALESCE(error_message, '')) LIKE ? OR LOWER(COALESCE(batch_id, '')) LIKE ? OR EXISTS (SELECT 1 FROM knowledge_source_labels slq WHERE slq.source_id = knowledge_sources.id AND slq.label LIKE ?))")
		for i := 0; i < 8; i++ {
			args = append(args, pattern)
		}
	}
	args = append(args, opts.Limit, opts.Offset)
	// Tie-break on id so OFFSET pagination does not skip/duplicate rows with equal updated_at.
	q := `SELECT id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at
		FROM knowledge_sources WHERE ` + strings.Join(where, " AND ") + ` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make([]Source, 0)
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceCounts(ctx, sources); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceLabels(ctx, sources); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceMachines(ctx, sources); err != nil {
		return nil, err
	}
	return sources, nil
}

func (s *SQLiteStore) GetSource(ctx context.Context, id string) (Source, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Source{}, fmt.Errorf("source id is required")
	}
	q := `SELECT id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at
		FROM knowledge_sources WHERE id = ?`
	source, err := scanSource(s.db.QueryRowContext(ctx, q, id))
	if err != nil {
		if err == sql.ErrNoRows {
			return Source{}, fmt.Errorf("source %s not found", id)
		}
		return Source{}, err
	}
	sources := []Source{source}
	if err := s.hydrateSourceCounts(ctx, sources); err != nil {
		return Source{}, err
	}
	if err := s.hydrateSourceLabels(ctx, sources); err != nil {
		return Source{}, err
	}
	// The computer a note was written on is part of the note: a note that
	// mentions an intranet address only means something on the computer it
	// was written on.
	if err := s.hydrateSourceMachines(ctx, sources); err != nil {
		return Source{}, err
	}
	return sources[0], nil
}

func (s *SQLiteStore) UpdateSourceMetadata(ctx context.Context, req SourceUpdateRequest) (Source, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return Source{}, fmt.Errorf("source id is required")
	}
	existing, err := s.GetSource(ctx, id)
	if err != nil {
		return Source{}, err
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = existing.Title
	}
	topicHint := strings.TrimSpace(req.TopicHint)
	if topicHint == "" {
		topicHint = existing.TopicHint
	}
	trust := req.SourceTrust
	if trust < 0 {
		trust = existing.SourceTrust
	}
	if trust > 1 {
		trust = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE knowledge_sources
		SET title = ?, topic_hint = ?, source_trust = ?, updated_at = ?
		WHERE id = ?`,
		title, topicHint, trust, formatTime(time.Now().UTC()), id)
	if err != nil {
		return Source{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Source{}, err
	}
	if affected == 0 {
		return Source{}, fmt.Errorf("source %s not found", id)
	}
	if req.Labels != nil {
		if err := s.ReplaceSourceLabels(ctx, id, req.Labels); err != nil {
			return Source{}, err
		}
	}
	return s.GetSource(ctx, id)
}

// recordCodingExperienceRecallOutcome atomically claims an immutable Runtime
// outcome and saves the metadata resulting from that claim. The compact
// lifecycle audit is not a durable de-duplication ledger.
func (s *SQLiteStore) recordCodingExperienceRecallOutcome(ctx context.Context, experienceID, evidenceID string, taskSucceeded bool, topicHint string, labels []string) (bool, error) {
	experienceID = strings.TrimSpace(experienceID)
	evidenceID = strings.TrimSpace(evidenceID)
	if experienceID == "" || evidenceID == "" {
		return false, fmt.Errorf("coding recall outcome requires experience and evidence ids")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	succeeded := 0
	if taskSucceeded {
		succeeded = 1
	}
	now := time.Now().UTC()
	claim, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO coding_experience_recall_outcomes
		(experience_id, evidence_id, task_succeeded, recorded_at) VALUES (?, ?, ?, ?)`,
		experienceID, evidenceID, succeeded, formatTime(now))
	if err != nil {
		return false, err
	}
	claimed, err := claim.RowsAffected()
	if err != nil {
		return false, err
	}
	if claimed == 0 {
		return false, nil
	}

	updated, err := tx.ExecContext(ctx, `UPDATE knowledge_sources SET topic_hint = ?, updated_at = ? WHERE id = ?`, topicHint, formatTime(now), experienceID)
	if err != nil {
		return false, err
	}
	affected, err := updated.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, fmt.Errorf("source %s not found", experienceID)
	}
	if err := replaceSourceLabelsTx(ctx, tx, experienceID, labels); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) ReplaceSourceLabels(ctx context.Context, sourceID string, labels []string) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return fmt.Errorf("source id is required")
	}
	labels = normalizeSourceLabels(labels)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := replaceSourceLabelsTx(ctx, tx, sourceID, labels); err != nil {
		return err
	}
	return tx.Commit()
}

func addSourceLabelsTx(ctx context.Context, tx *sql.Tx, sourceID string, labels []string) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return fmt.Errorf("source id is required")
	}
	labels = normalizeSourceLabels(labels)
	if len(labels) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for _, label := range labels {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO knowledge_source_labels(source_id, label, created_at) VALUES (?, ?, ?)`, sourceID, label, formatTime(now)); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE knowledge_sources SET updated_at = ? WHERE id = ?`, formatTime(now), sourceID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("source %s not found", sourceID)
	}
	return nil
}

func replaceSourceLabelsTx(ctx context.Context, tx *sql.Tx, sourceID string, labels []string) error {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return fmt.Errorf("source id is required")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_source_labels WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	if len(normalizeSourceLabels(labels)) > 0 {
		return addSourceLabelsTx(ctx, tx, sourceID, labels)
	}
	res, err := tx.ExecContext(ctx, `UPDATE knowledge_sources SET updated_at = ? WHERE id = ?`, formatTime(time.Now().UTC()), sourceID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("source %s not found", sourceID)
	}
	return nil
}

func (s *SQLiteStore) ListSourceLabels(ctx context.Context, opts ListSourcesOptions) ([]SourceLabelSummary, error) {
	if opts.Limit <= 0 {
		opts.Limit = 1000
	}
	if opts.Limit > 5000 {
		opts.Limit = 5000
	}
	sources, err := s.ListSources(ctx, opts)
	if err != nil {
		return nil, err
	}
	return summarizeSourceLabels(sources), nil
}

func (s *SQLiteStore) UpdateSourceLabels(ctx context.Context, req SourceLabelUpdateRequest) (SourceLabelUpdateResult, error) {
	if req.Limit <= 0 {
		req.Limit = 1000
	}
	if req.Limit > 5000 {
		req.Limit = 5000
	}
	sources, err := s.sourcesForLabelUpdate(ctx, req)
	if err != nil {
		return SourceLabelUpdateResult{}, err
	}
	result := SourceLabelUpdateResult{
		Requested: len(sources),
		DryRun:    req.DryRun,
		Mode:      sourceLabelUpdateMode(req),
	}
	addLabels := normalizeSourceLabels(req.AddLabels)
	removeLabels := normalizeSourceLabels(req.RemoveLabels)
	replaceLabels := normalizeSourceLabels(req.ReplaceLabels)
	renameFrom := firstNormalizedSourceLabel(req.RenameFrom)
	renameTo := firstNormalizedSourceLabel(req.RenameTo)
	for _, source := range sources {
		if source.ID == "" {
			continue
		}
		before := normalizeSourceLabels(source.Labels)
		after := nextSourceLabels(before, addLabels, removeLabels, replaceLabels, renameFrom, renameTo, req)
		result.SourceIDs = append(result.SourceIDs, source.ID)
		result.LabelChanges = append(result.LabelChanges, SourceLabelChange{
			SourceID: source.ID,
			Before:   append([]string{}, before...),
			After:    append([]string{}, after...),
		})
		if req.DryRun {
			result.Updated++
			continue
		}
		if err := s.ReplaceSourceLabels(ctx, source.ID, after); err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceLabelUpdateFail{SourceID: source.ID, Error: err.Error()})
			continue
		}
		updated, err := s.GetSource(ctx, source.ID)
		if err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceLabelUpdateFail{SourceID: source.ID, Error: err.Error()})
			continue
		}
		result.Updated++
		if len(result.Sources) < 100 {
			result.Sources = append(result.Sources, updated)
		}
	}
	return result, nil
}

func (s *SQLiteStore) BackfillSourceAutoLabels(ctx context.Context, req SourceAutoLabelBackfillRequest) (SourceLabelUpdateResult, error) {
	if req.Limit <= 0 {
		req.Limit = 1000
	}
	if req.Limit > 5000 {
		req.Limit = 5000
	}
	sources, err := s.sourcesForLabelUpdate(ctx, SourceLabelUpdateRequest{
		SourceIDs: req.SourceIDs,
		Filter:    req.Filter,
		Limit:     req.Limit,
	})
	if err != nil {
		return SourceLabelUpdateResult{}, err
	}
	result := SourceLabelUpdateResult{
		Requested: len(sources),
		DryRun:    req.DryRun,
		Mode:      "backfill_auto_labels",
	}
	for _, source := range sources {
		if source.ID == "" {
			continue
		}
		before := normalizeSourceLabels(source.Labels)
		autoLabels := ingestLabelsForSource(source, nil, true)
		after := nextSourceLabels(before, autoLabels, nil, nil, "", "", SourceLabelUpdateRequest{})
		result.SourceIDs = append(result.SourceIDs, source.ID)
		result.LabelChanges = append(result.LabelChanges, SourceLabelChange{
			SourceID: source.ID,
			Before:   append([]string{}, before...),
			After:    append([]string{}, after...),
		})
		if stringSlicesEqual(before, after) {
			continue
		}
		if req.DryRun {
			result.Updated++
			continue
		}
		if err := s.ReplaceSourceLabels(ctx, source.ID, after); err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceLabelUpdateFail{SourceID: source.ID, Error: err.Error()})
			continue
		}
		updated, err := s.GetSource(ctx, source.ID)
		if err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceLabelUpdateFail{SourceID: source.ID, Error: err.Error()})
			continue
		}
		result.Updated++
		if len(result.Sources) < 100 {
			result.Sources = append(result.Sources, updated)
		}
	}
	return result, nil
}

func (s *SQLiteStore) sourcesForLabelUpdate(ctx context.Context, req SourceLabelUpdateRequest) ([]Source, error) {
	if len(req.SourceIDs) > 0 {
		ids := uniqueTrimmed(req.SourceIDs)
		if len(ids) > req.Limit {
			ids = ids[:req.Limit]
		}
		sources := make([]Source, 0, len(ids))
		for _, id := range ids {
			source, err := s.GetSource(ctx, id)
			if err != nil {
				return nil, err
			}
			sources = append(sources, source)
		}
		return sources, nil
	}
	opts := req.Filter
	if !hasListSourceFilters(opts) {
		if renameFrom := firstNormalizedSourceLabel(req.RenameFrom); renameFrom != "" {
			opts.Labels = []string{renameFrom}
		} else if labels := normalizeSourceLabels(req.RemoveLabels); len(labels) > 0 {
			opts.Labels = labels
		}
	}
	opts.Limit = req.Limit
	if opts.Status == "" {
		opts.IncludeDisabled = true
	}
	return s.ListSources(ctx, opts)
}

func (s *SQLiteStore) hydrateSourceCounts(ctx context.Context, sources []Source) error {
	if len(sources) == 0 {
		return nil
	}
	index := make(map[string]int, len(sources))
	ids := make([]string, 0, len(sources))
	for i, source := range sources {
		if source.ID == "" {
			continue
		}
		index[source.ID] = i
		ids = append(ids, source.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := s.hydrateSourceCountColumn(ctx, ids, "document_nodes", func(source *Source, count int) {
		source.NodeCount = count
	}, sources, index); err != nil {
		return err
	}
	if err := s.hydrateSourceCountColumn(ctx, ids, "knowledge_cards", func(source *Source, count int) {
		source.CardCount = count
	}, sources, index); err != nil {
		return err
	}
	return s.hydrateSourceCountColumn(ctx, ids, "knowledge_facts", func(source *Source, count int) {
		source.FactCount = count
	}, sources, index)
}

func (s *SQLiteStore) hydrateSourceLabels(ctx context.Context, sources []Source) error {
	if len(sources) == 0 {
		return nil
	}
	index := make(map[string]int, len(sources))
	ids := make([]string, 0, len(sources))
	for i, source := range sources {
		if source.ID == "" {
			continue
		}
		index[source.ID] = i
		ids = append(ids, source.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, label FROM knowledge_source_labels WHERE source_id IN (`+placeholders+`) ORDER BY label ASC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sourceID, label string
		if err := rows.Scan(&sourceID, &label); err != nil {
			return err
		}
		if i, ok := index[sourceID]; ok {
			sources[i].Labels = append(sources[i].Labels, label)
		}
	}
	return rows.Err()
}

func (s *SQLiteStore) hydrateSourceCountColumn(ctx context.Context, ids []string, table string, set func(*Source, int), sources []Source, index map[string]int) error {
	placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, COUNT(*) FROM `+table+` WHERE source_id IN (`+placeholders+`) GROUP BY source_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sourceID string
		var count int
		if err := rows.Scan(&sourceID, &count); err != nil {
			return err
		}
		if i, ok := index[sourceID]; ok {
			set(&sources[i], count)
		}
	}
	return rows.Err()
}

var canonicalCoverageFilters = []string{"missing_nodes", "missing_cards", "missing_facts", "missing_links", "complete", "has_nodes", "has_cards", "has_facts", "has_links", "pdf_ocr_needed", "missing_labels"}

var coverageFilterAliases = map[string]string{
	"without_nodes":            "missing_nodes",
	"no_nodes":                 "missing_nodes",
	"missingnodes":             "missing_nodes",
	"without_cards":            "missing_cards",
	"no_cards":                 "missing_cards",
	"missingcards":             "missing_cards",
	"rebuild_cards":            "missing_cards",
	"rebuildcards":             "missing_cards",
	"cards_rebuildable":        "missing_cards",
	"cardsrebuildable":         "missing_cards",
	"missing_cards_with_nodes": "missing_cards",
	"without_facts":            "missing_facts",
	"no_facts":                 "missing_facts",
	"missingfacts":             "missing_facts",
	"rebuild_facts":            "missing_facts",
	"rebuildfacts":             "missing_facts",
	"facts_rebuildable":        "missing_facts",
	"factsrebuildable":         "missing_facts",
	"missing_facts_with_nodes": "missing_facts",
	"without_links":            "missing_links",
	"no_links":                 "missing_links",
	"missinglinks":             "missing_links",
	"unlinked":                 "missing_links",
	"full":                     "complete",
	"with_nodes":               "has_nodes",
	"hasnodes":                 "has_nodes",
	"with_cards":               "has_cards",
	"hascards":                 "has_cards",
	"with_facts":               "has_facts",
	"hasfacts":                 "has_facts",
	"with_links":               "has_links",
	"haslinks":                 "has_links",
	"linked":                   "has_links",
	"pdfocrneeded":             "pdf_ocr_needed",
	"ocr_needed":               "pdf_ocr_needed",
	"needsocr":                 "pdf_ocr_needed",
	"needs_ocr":                "pdf_ocr_needed",
	"scanned_pdf":              "pdf_ocr_needed",
	"without_labels":           "missing_labels",
	"no_labels":                "missing_labels",
	"missinglabels":            "missing_labels",
	"unlabeled":                "missing_labels",
	"unlabelled":               "missing_labels",
}

func coverageFilters() []string {
	return append([]string(nil), canonicalCoverageFilters...)
}

func coverageAliases() map[string]string {
	out := make(map[string]string, len(coverageFilterAliases))
	for alias, canonical := range coverageFilterAliases {
		out[alias] = canonical
	}
	return out
}

func normalizeCoverageFilter(value string) string {
	normalized := normalizeCoverageFilterKey(value)
	for _, filter := range canonicalCoverageFilters {
		if normalized == filter {
			return filter
		}
	}
	return coverageFilterAliases[normalized]
}

func normalizeCoverageFilterKey(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	replacer := strings.NewReplacer("-", " ", "_", " ", ".", " ", "/", " ")
	normalized = replacer.Replace(normalized)
	return strings.Join(strings.Fields(normalized), "_")
}

func (s *SQLiteStore) ListNodesBySource(ctx context.Context, sourceID string, limit int) ([]DocumentNode, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source id is required")
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 10000 {
		limit = 10000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_id, COALESCE(parent_id, ''), type, COALESCE(title, ''), COALESCE(text, ''),
		level, page, COALESCE(sheet_name, ''), COALESCE(row_range, ''), COALESCE(col_range, ''), COALESCE(xpath, ''),
		offset, COALESCE(metadata_json, '{}'), token_count
		FROM document_nodes WHERE source_id = ? ORDER BY offset ASC, level ASC, chunk_index ASC, id ASC LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := make([]DocumentNode, 0)
	for rows.Next() {
		node, err := scanDocumentNode(rows)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}

const (
	maxSourceNodePreviewCount = 100
	maxSourceNodePreviewTitle = 512
	maxSourceNodePreviewRunes = 2_000
)

// ListNodePreviewsBySource returns an IPC-safe projection for the GUI source
// inspector. Unlike ListNodesBySource it never transfers arbitrary metadata
// or a full multi-megabyte node body. SQLite's length/substr functions operate
// on characters for TEXT values, preserving UTF-8 boundaries for the preview.
func (s *SQLiteStore) ListNodePreviewsBySource(ctx context.Context, sourceID string, limit int) ([]DocumentNodePreview, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source id is required")
	}
	if limit <= 0 || limit > maxSourceNodePreviewCount {
		limit = maxSourceNodePreviewCount
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, type,
		CASE WHEN length(COALESCE(title, '')) > ? THEN substr(COALESCE(title, ''), 1, ?) || '...' ELSE COALESCE(title, '') END,
		CASE WHEN length(COALESCE(text, '')) > ? THEN substr(COALESCE(text, ''), 1, ?) || '...' ELSE COALESCE(text, '') END,
		page, COALESCE(sheet_name, ''), offset,
		COALESCE(extractor, ''), COALESCE(image_asset_id, ''),
		CASE WHEN COALESCE(extractor, '') = '' OR (type = ? AND COALESCE(image_asset_id, '') = '') THEN COALESCE(metadata_json, '') ELSE '' END,
		CASE WHEN length(COALESCE(title, '')) > ? OR length(COALESCE(text, '')) > ? THEN 1 ELSE 0 END
		FROM document_nodes WHERE source_id = ? ORDER BY offset ASC, level ASC, id ASC LIMIT ?`,
		maxSourceNodePreviewTitle, maxSourceNodePreviewTitle,
		maxSourceNodePreviewRunes, maxSourceNodePreviewRunes,
		NodeTypeImage,
		maxSourceNodePreviewTitle, maxSourceNodePreviewRunes,
		sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previews := make([]DocumentNodePreview, 0)
	for rows.Next() {
		var preview DocumentNodePreview
		var rawAssetID, fallbackMetaJSON string
		var truncated int
		if err := rows.Scan(&preview.ID, &preview.Type, &preview.Title, &preview.Text, &preview.Page, &preview.SheetName, &preview.Offset, &preview.Extractor, &rawAssetID, &fallbackMetaJSON, &truncated); err != nil {
			return nil, err
		}
		if preview.Extractor == "" && fallbackMetaJSON != "" {
			preview.Extractor = extractMetadataValue(fallbackMetaJSON, "extractor")
		}
		if rawAssetID == "" && preview.Type == NodeTypeImage && fallbackMetaJSON != "" {
			rawAssetID = extractMetadataValue(fallbackMetaJSON, MetaImageAssetID)
		}
		if preview.Type == NodeTypeImage && ImageAssetIDBelongsToSourceID(rawAssetID, sourceID) {
			preview.ImageAssetID = rawAssetID
		}
		preview.Truncated = truncated != 0
		previews = append(previews, preview)
	}
	return previews, rows.Err()
}

func (s *SQLiteStore) ListSourceVersions(ctx context.Context, sourceID string, limit int) ([]SourceVersion, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source id is required")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_id, COALESCE(kind, ''), COALESCE(uri, ''), COALESCE(canonical_uri, ''), COALESCE(title, ''),
		COALESCE(content_hash, ''), COALESCE(status, ''), COALESCE(reason, ''), COALESCE(fetched_at, ''),
		node_count, card_count, fact_count, created_at
		FROM knowledge_source_versions WHERE source_id = ? ORDER BY created_at DESC LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]SourceVersion, 0)
	for rows.Next() {
		version, err := scanSourceVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}

func (s *SQLiteStore) ListCardsBySource(ctx context.Context, sourceID string, limit int) ([]Card, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source id is required")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_id, COALESCE(node_id, ''), title, claim, summary, entities_json, topics_json, tags_json,
		project_path, owner_id, tenant_id, valid_at, invalid_at, confidence, importance, source_trust, created_at, updated_at
		FROM knowledge_cards WHERE source_id = ? ORDER BY importance DESC, updated_at DESC LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := make([]Card, 0)
	for rows.Next() {
		card, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

func (s *SQLiteStore) ListFactsBySource(ctx context.Context, sourceID string, limit int) ([]Fact, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("source id is required")
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, card_id, source_id, subject, predicate, object, negated, valid_at, invalid_at, confidence
		FROM knowledge_facts WHERE source_id = ? ORDER BY confidence DESC, subject, predicate LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make([]Fact, 0)
	for rows.Next() {
		fact, err := scanFact(rows)
		if err != nil {
			return nil, err
		}
		facts = append(facts, fact)
	}
	return facts, rows.Err()
}

func (s *SQLiteStore) DeleteSource(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("source id is required")
	}
	assetIDs, err := s.imageAssetIDsForSources(ctx, []string{id})
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteSourceDerivedRows(ctx, tx, id); err != nil {
		return err
	}
	deleted, err := tx.ExecContext(ctx, `DELETE FROM knowledge_sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if rows, _ := deleted.RowsAffected(); rows > 0 {
		s.deleteImageAssetsForSources([]string{id}, assetIDs)
	}
	s.invalidateVectorANN()
	return nil
}

// DeleteFragment removes one search-hit fragment without deleting the source.
// It returns the document-node IDs removed when the target is a node tree, so
// callers can drop descendant hits that the original search row did not name.
func (s *SQLiteStore) DeleteFragment(ctx context.Context, result SearchResult) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("knowledge store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	kind, id, err := resolveFragmentDeleteTarget(result)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var nodeIDs []string
	var imageRefs []imageAssetRef
	if kind == "node" {
		nodeIDs, imageRefs, err = inspectNodeTreeTx(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if s.imageAssets == nil {
			imageRefs = nil
		}
	}
	switch kind {
	case "node":
		err = deleteNodesByIDsTx(ctx, tx, nodeIDs)
	case "card":
		err = deleteCardTx(ctx, tx, id)
	case "fact":
		err = deleteFactTx(ctx, tx, id)
	case "table_row":
		err = deleteTableRowTx(ctx, tx, id)
	default:
		err = fmt.Errorf("unsupported fragment type %q", kind)
	}
	if err != nil {
		return nil, err
	}
	resultType := strings.ToLower(strings.TrimSpace(result.ResultType))
	if kind != "card" {
		if cardID := strings.TrimSpace(result.CardID); cardID != "" && resultType != "fact" {
			if err := deleteCardTx(ctx, tx, cardID); err != nil {
				return nil, err
			}
		}
	}
	if kind != "fact" {
		if factID := strings.TrimSpace(result.FactID); factID != "" {
			if err := deleteFactTx(ctx, tx, factID); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.invalidateVectorANN()
	s.reclaimFragmentImageAssets(ctx, imageRefs)
	if nodeIDs == nil {
		nodeIDs = []string{}
	}
	return nodeIDs, nil
}

func resolveFragmentDeleteTarget(result SearchResult) (kind, id string, err error) {
	resultType := strings.ToLower(strings.TrimSpace(result.ResultType))
	nodeID := strings.TrimSpace(result.NodeID)
	cardID := strings.TrimSpace(result.CardID)
	factID := strings.TrimSpace(result.FactID)
	rowID := strings.TrimSpace(result.RowID)
	switch resultType {
	case "table_row":
		if rowID == "" {
			return "", "", fmt.Errorf("row id is required")
		}
		return "table_row", rowID, nil
	case "fact":
		// A fact id deletes that claim. A row_id on the same payload is the
		// body it describes, and the search row that shows the body uses
		// result_type table_row.
		if factID == "" {
			return "", "", fmt.Errorf("fact id is required")
		}
		return "fact", factID, nil
	case "card":
		if nodeID != "" {
			return "node", nodeID, nil
		}
		if rowID != "" {
			return "table_row", rowID, nil
		}
		if cardID == "" {
			return "", "", fmt.Errorf("card id is required")
		}
		return "card", cardID, nil
	case "node":
		if nodeID == "" {
			return "", "", fmt.Errorf("node id is required")
		}
		return "node", nodeID, nil
	}
	if rowID != "" {
		return "table_row", rowID, nil
	}
	if nodeID != "" {
		return "node", nodeID, nil
	}
	if cardID != "" {
		return "card", cardID, nil
	}
	if factID != "" {
		return "fact", factID, nil
	}
	return "", "", fmt.Errorf("fragment id is required")
}

func deleteCardTx(ctx context.Context, tx *sql.Tx, cardID string) error {
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata WHERE entity_type = 'card' AND entity_id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts_fts WHERE fact_id IN (SELECT id FROM knowledge_facts WHERE card_id = ?)`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts WHERE card_id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_card_suppressions WHERE card_id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_cards_fts WHERE card_id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_cards WHERE id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_facts_fts WHERE fact_id IN (SELECT id FROM kb_facts WHERE card_id = ?)`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_facts WHERE card_id = ?`, cardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_cards_fts WHERE card_id = ?`, cardID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM kb_cards WHERE id = ?`, cardID)
	return err
}

func deleteFactTx(ctx context.Context, tx *sql.Tx, factID string) error {
	factID = strings.TrimSpace(factID)
	if factID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts_fts WHERE fact_id = ?`, factID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts WHERE id = ?`, factID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_facts_fts WHERE fact_id = ?`, factID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM kb_facts WHERE id = ?`, factID)
	return err
}

func deleteTableRowTx(ctx context.Context, tx *sql.Tx, rowID string) error {
	rowID = strings.TrimSpace(rowID)
	if rowID == "" {
		return nil
	}
	var tableID string
	if err := tx.QueryRowContext(ctx, `SELECT table_id FROM kb_rows WHERE id = ?`, rowID).Scan(&tableID); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata
		WHERE (entity_type = 'table_row' AND entity_id = ?)
			OR (entity_type = 'card' AND entity_id IN (SELECT id FROM kb_cards WHERE row_id = ?))`, rowID, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_facts_fts WHERE fact_id IN (SELECT id FROM kb_facts WHERE row_id = ?)`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_facts WHERE row_id = ?`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_cards_fts WHERE card_id IN (SELECT id FROM kb_cards WHERE row_id = ?)`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_cards WHERE row_id = ?`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_cells WHERE row_id = ?`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_rows_fts WHERE row_id = ?`, rowID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_rows WHERE id = ?`, rowID); err != nil {
		return err
	}
	if strings.TrimSpace(tableID) == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE kb_tables SET row_count = CASE WHEN row_count > 0 THEN row_count - 1 ELSE 0 END, updated_at = ? WHERE id = ?`, formatTime(time.Now().UTC()), tableID)
	return err
}

type imageAssetRef struct {
	SourceID string
	AssetID  string
}

func inspectNodeTreeTx(ctx context.Context, tx *sql.Tx, rootID string) ([]string, []imageAssetRef, error) {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return nil, nil, nil
	}
	const nodeTreeCTE = `WITH RECURSIVE node_tree(id) AS (
		SELECT id FROM document_nodes WHERE id = ?
		UNION
		SELECT n.id FROM document_nodes n JOIN node_tree p ON n.parent_id = p.id
	)`
	rows, err := tx.QueryContext(ctx, nodeTreeCTE+`
		SELECT n.id, n.source_id, n.type, n.image_asset_id
		FROM document_nodes n
		WHERE n.id IN (SELECT id FROM node_tree)`, rootID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	nodeIDs := make([]string, 0)
	refs := make([]imageAssetRef, 0)
	for rows.Next() {
		var nodeID, sourceID, nodeType, assetID sql.NullString
		if err := rows.Scan(&nodeID, &sourceID, &nodeType, &assetID); err != nil {
			return nil, nil, err
		}
		if id := nodeID.String; id != "" {
			nodeIDs = append(nodeIDs, id)
		}
		ref := imageAssetRef{SourceID: sourceID.String, AssetID: assetID.String}
		if nodeType.String != NodeTypeImage || ref.SourceID == "" || ref.AssetID == "" || ref.AssetID == ref.SourceID || !ImageAssetIDBelongsToSourceID(ref.AssetID, ref.SourceID) {
			continue
		}
		refs = append(refs, ref)
	}
	return nodeIDs, refs, rows.Err()
}

func (s *SQLiteStore) reclaimFragmentImageAssets(ctx context.Context, refs []imageAssetRef) {
	if s == nil || s.imageAssets == nil || len(refs) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if _, ok := seen[ref.AssetID]; ok {
			continue
		}
		seen[ref.AssetID] = struct{}{}
		var remaining int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM document_nodes
			WHERE type = ? AND image_asset_id = ?`, NodeTypeImage, ref.AssetID).Scan(&remaining); err != nil || remaining > 0 {
			continue
		}
		if err := s.imageAssets.DeleteAssets(ref.AssetID); err != nil {
			log.Printf("[knowledge-image] delete fragment asset %s: %v", ref.AssetID, err)
		}
	}
}

// DeleteSourcesByIDPrefix deletes every knowledge_sources row whose id starts with prefix
// (and derived rows). Used by enterprise digital-asset purge for dal_{libraryID}_* cleanup.
// Unlike ListSources, this is not subject to the 5000-row list cap. IDs are deleted in
// batches so very large libraries do not materialize a single huge slice.
func (s *SQLiteStore) DeleteSourcesByIDPrefix(ctx context.Context, prefix string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("store not open")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return 0, fmt.Errorf("prefix required")
	}
	// Escape LIKE meta-characters so library IDs containing _ or % match literally.
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	like := esc + "%"
	const batch = 500
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM knowledge_sources WHERE id LIKE ? ESCAPE '\' LIMIT ?`, like, batch)
		if err != nil {
			return total, err
		}
		ids := make([]string, 0, batch)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return total, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return total, err
		}
		if err := rows.Close(); err != nil {
			return total, err
		}
		if len(ids) == 0 {
			break
		}
		assetIDs, err := s.imageAssetIDsForSources(ctx, ids)
		if err != nil {
			return total, err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return total, err
		}
		if err := deleteSourcesByIDsTx(ctx, tx, ids); err != nil {
			_ = tx.Rollback()
			return total, err
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
		s.deleteImageAssetsForSources(ids, assetIDs)
		total += len(ids)
		// Last partial batch means we are done.
		if len(ids) < batch {
			break
		}
	}
	if total > 0 {
		s.invalidateVectorANN()
	}
	return total, nil
}

// DeleteSourcesByFilter deletes all sources matching the given owner/tenant filter
// and their derived data (nodes, cards, facts, FTS entries) in a single transaction.
// Returns the number of sources deleted.
func (s *SQLiteStore) DeleteSourcesByFilter(ctx context.Context, opts ListSourcesOptions) (int, error) {
	ids, err := s.sourceIDsByFilter(ctx, opts)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	assetIDs, err := s.imageAssetIDsForSources(ctx, ids)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := deleteSourcesByIDsTx(ctx, tx, ids); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.deleteImageAssetsForSources(ids, assetIDs)
	s.invalidateVectorANN()
	return len(ids), nil
}

// deleteImageAssetsForSources runs only after the SQLite transaction has
// committed. Database state remains authoritative if filesystem cleanup fails;
// logging keeps any orphan visible to operators without reporting a
// rolled-back database operation.
type imageAssetIDQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *SQLiteStore) imageAssetIDsForSources(ctx context.Context, sourceIDs []string) (map[string][]string, error) {
	if s == nil || s.db == nil {
		return map[string][]string{}, nil
	}
	return imageAssetIDsForSourcesQuery(ctx, s.db, sourceIDs)
}

func imageAssetIDsForSourcesTx(ctx context.Context, tx *sql.Tx, sourceIDs []string) (map[string][]string, error) {
	if tx == nil {
		return map[string][]string{}, nil
	}
	return imageAssetIDsForSourcesQuery(ctx, tx, sourceIDs)
}

func imageAssetIDsForSourcesQuery(ctx context.Context, queryer imageAssetIDQueryer, sourceIDs []string) (map[string][]string, error) {
	result := make(map[string][]string, len(sourceIDs))
	if queryer == nil || len(sourceIDs) == 0 {
		return result, nil
	}
	const chunkSize = 400
	for start := 0; start < len(sourceIDs); start += chunkSize {
		end := start + chunkSize
		if end > len(sourceIDs) {
			end = len(sourceIDs)
		}
		ids := sourceIDs[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
		args := make([]interface{}, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		rows, err := queryer.QueryContext(ctx, `SELECT source_id, image_asset_id
			FROM document_nodes WHERE source_id IN (`+placeholders+`) AND type = ? AND image_asset_id != ''`, append(args, NodeTypeImage)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var sourceID, assetID string
			if err := rows.Scan(&sourceID, &assetID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if ImageAssetIDBelongsToSourceID(assetID, sourceID) {
				result[sourceID] = append(result[sourceID], assetID)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *SQLiteStore) deleteImageAssetsForSources(ids []string, assetIDs map[string][]string) {
	if s == nil || s.imageAssets == nil {
		return
	}
	for _, id := range ids {
		if err := s.imageAssets.DeleteAssetsForSource(id, assetIDs[id]...); err != nil {
			log.Printf("[knowledge-image] delete assets for source %s: %v", id, err)
		}
	}
}

// officeReadImageAssetIDs returns only opaque asset IDs generated from an
// OfficeRead rich payload in this transaction. It deliberately does not try
// to clean legacy or standalone image assets: those may retain historical
// deterministic IDs and could still be referenced if the transaction rolls
// back.
func officeReadImageAssetIDs(nodes []DocumentNode) []string {
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, node := range nodes {
		if node.Type != NodeTypeImage || node.Metadata == nil || node.Metadata["extractor"] != "officeread" {
			continue
		}
		assetID := node.Metadata[MetaImageAssetID]
		if !IsSafeImageAssetID(assetID) {
			continue
		}
		if _, ok := seen[assetID]; ok {
			continue
		}
		seen[assetID] = struct{}{}
		ids = append(ids, assetID)
	}
	return ids
}

// deleteProvisionalEmbeddedImageAssets reclaims assets that were created
// during an import transaction but have not been proven durable by a commit.
// It is intentionally best-effort: the database transaction remains the
// authority, while failures are logged for the image-asset doctor to surface.
func (s *SQLiteStore) deleteProvisionalEmbeddedImageAssets(assetIDs []string) {
	if s == nil || s.imageAssets == nil {
		return
	}
	seen := make(map[string]struct{}, len(assetIDs))
	for _, assetID := range assetIDs {
		if !IsSafeImageAssetID(assetID) {
			continue
		}
		if _, ok := seen[assetID]; ok {
			continue
		}
		seen[assetID] = struct{}{}
		if err := s.imageAssets.DeleteAssets(assetID); err != nil {
			log.Printf("[knowledge-image] delete provisional asset %s: %v", assetID, err)
		}
	}
}

// deleteSupersededImageAssets removes only embedded image asset IDs that
// belonged to a prior revision but are absent from the committed database
// rows. It is used by refresh and duplicate re-import, where a source stays
// in place and DeleteAssetsForSource would otherwise remove newly saved
// assets as well.
func (s *SQLiteStore) deleteSupersededImageAssets(ctx context.Context, sourceID string, oldAssetIDs []string) {
	if s == nil || s.imageAssets == nil || len(oldAssetIDs) == 0 {
		return
	}
	currentAssetIDs, err := s.imageAssetIDsForSources(ctx, []string{sourceID})
	if err != nil {
		log.Printf("[knowledge-image] inspect superseded assets for source %s: %v", sourceID, err)
		return
	}
	active := make(map[string]struct{}, len(currentAssetIDs[sourceID]))
	for _, assetID := range currentAssetIDs[sourceID] {
		active[assetID] = struct{}{}
	}
	stale := make([]string, 0, len(oldAssetIDs))
	for _, assetID := range oldAssetIDs {
		if !IsSafeImageAssetID(assetID) {
			continue
		}
		if _, retained := active[assetID]; !retained {
			stale = append(stale, assetID)
		}
	}
	if len(stale) == 0 {
		return
	}
	if err := s.imageAssets.DeleteAssetsForSource(sourceID, stale...); err != nil {
		log.Printf("[knowledge-image] delete superseded assets for source %s: %v", sourceID, err)
	}
}

func (s *SQLiteStore) sourceIDsByFilter(ctx context.Context, opts ListSourcesOptions) ([]string, error) {
	opts.TenantID = strings.TrimSpace(opts.TenantID)
	opts.OwnerID = strings.TrimSpace(opts.OwnerID)
	opts.BatchID = strings.TrimSpace(opts.BatchID)
	where := []string{"1=1"}
	args := make([]interface{}, 0)
	if opts.TenantID != "" {
		where = append(where, "tenant_id = ?")
		args = append(args, opts.TenantID)
	}
	if opts.OwnerID != "" {
		where = append(where, "owner_id = ?")
		args = append(args, opts.OwnerID)
	}
	if opts.BatchID != "" {
		where = append(where, "batch_id = ?")
		args = append(args, opts.BatchID)
	}
	if opts.TenantID == "" && opts.OwnerID == "" {
		return nil, fmt.Errorf("at least one of tenant_id or owner_id is required for bulk delete")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM knowledge_sources WHERE `+strings.Join(where, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func deleteSourcesByIDsTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	const maxDeleteSourceIDsPerStmt = 400
	for start := 0; start < len(ids); start += maxDeleteSourceIDsPerStmt {
		end := start + maxDeleteSourceIDsPerStmt
		if end > len(ids) {
			end = len(ids)
		}
		if err := deleteSourceIDChunkTx(ctx, tx, ids[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func deleteSourceIDChunkTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	deleteArgs := make([]interface{}, len(ids))
	for i, id := range ids {
		deleteArgs[i] = id
	}
	metadataDelete := `DELETE FROM knowledge_embedding_metadata
		WHERE (entity_type = 'node' AND entity_id IN (SELECT id FROM document_nodes WHERE source_id IN (` + placeholders + `)))
			OR (entity_type = 'card' AND entity_id IN (SELECT id FROM knowledge_cards WHERE source_id IN (` + placeholders + `)))
			OR (entity_type = 'table_row' AND entity_id IN (SELECT id FROM kb_rows WHERE source_id IN (` + placeholders + `)))`
	metadataArgs := append(append(append([]interface{}{}, deleteArgs...), deleteArgs...), deleteArgs...)
	if _, err := tx.ExecContext(ctx, metadataDelete, metadataArgs...); err != nil {
		return err
	}
	derivedDeletes := []string{
		`DELETE FROM kb_rows_fts WHERE row_id IN (SELECT id FROM kb_rows WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM kb_cards_fts WHERE card_id IN (SELECT id FROM kb_cards WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM kb_facts_fts WHERE fact_id IN (SELECT id FROM kb_facts WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM kb_facts WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM kb_cards WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM kb_cells WHERE table_id IN (SELECT id FROM kb_tables WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM kb_columns WHERE table_id IN (SELECT id FROM kb_tables WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM kb_rows WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM kb_tables WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM kb_sources WHERE id IN (` + placeholders + `)`,
		`DELETE FROM document_nodes_fts WHERE node_id IN (SELECT id FROM document_nodes WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM knowledge_cards_fts WHERE card_id IN (SELECT id FROM knowledge_cards WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM knowledge_facts_fts WHERE fact_id IN (SELECT id FROM knowledge_facts WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM knowledge_card_suppressions WHERE card_id IN (SELECT id FROM knowledge_cards WHERE source_id IN (` + placeholders + `))`,
		`DELETE FROM knowledge_facts WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_cards WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM document_nodes WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_source_link_events WHERE source_id IN (` + placeholders + `) OR related_source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_source_links WHERE source_id IN (` + placeholders + `) OR related_source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_source_labels WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_source_versions WHERE source_id IN (` + placeholders + `)`,
		`DELETE FROM knowledge_sources WHERE id IN (` + placeholders + `)`,
	}
	for _, stmt := range derivedDeletes {
		args := deleteArgs
		if strings.Contains(stmt, " OR related_source_id IN ") {
			args = append(append([]interface{}{}, deleteArgs...), deleteArgs...)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) DeleteImportBatch(ctx context.Context, req ImportBatchDeleteRequest) (ImportBatchDeleteResult, error) {
	req.BatchID = strings.TrimSpace(req.BatchID)
	req.OwnerID = strings.TrimSpace(req.OwnerID)
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.BatchID == "" {
		return ImportBatchDeleteResult{}, fmt.Errorf("batch id is required")
	}
	batch, err := s.GetImportBatch(ctx, req.BatchID)
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	if req.TenantID != "" && batch.TenantID != req.TenantID {
		return ImportBatchDeleteResult{}, sql.ErrNoRows
	}
	if req.OwnerID != "" && batch.OwnerID != req.OwnerID {
		return ImportBatchDeleteResult{}, sql.ErrNoRows
	}
	ids, err := s.sourceIDsByFilter(ctx, ListSourcesOptions{TenantID: batch.TenantID, OwnerID: batch.OwnerID, BatchID: batch.ID})
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	assetIDs, err := s.imageAssetIDsForSources(ctx, ids)
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	defer tx.Rollback()
	if err := deleteSourcesByIDsTx(ctx, tx, ids); err != nil {
		return ImportBatchDeleteResult{}, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM knowledge_import_batches WHERE id = ? AND tenant_id = ? AND owner_id = ?`, batch.ID, batch.TenantID, batch.OwnerID)
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	deletedBatches64, err := result.RowsAffected()
	if err != nil {
		return ImportBatchDeleteResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ImportBatchDeleteResult{}, err
	}
	s.deleteImageAssetsForSources(ids, assetIDs)
	s.invalidateVectorANN()
	return ImportBatchDeleteResult{BatchID: batch.ID, DeletedSources: len(ids), DeletedBatches: int(deletedBatches64)}, nil
}

func (s *SQLiteStore) DisableSource(ctx context.Context, id string) (Source, error) {
	return s.updateSourceStatus(ctx, id, StatusDisabled)
}

func (s *SQLiteStore) DisableSources(ctx context.Context, ids []string) SourceStatusUpdateResult {
	return s.updateSourcesStatus(ctx, ids, StatusDisabled)
}

func (s *SQLiteStore) DisableSourcesByFilter(ctx context.Context, opts ListSourcesOptions) (SourceStatusUpdateResult, error) {
	return s.updateSourcesStatusByFilter(ctx, opts, StatusDisabled)
}

func (s *SQLiteStore) EnableSource(ctx context.Context, id string) (Source, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Source{}, fmt.Errorf("source id is required")
	}
	var cardCount, nodeCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_cards WHERE source_id = ?`, id).Scan(&cardCount); err != nil {
		return Source{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM document_nodes WHERE source_id = ?`, id).Scan(&nodeCount); err != nil {
		return Source{}, err
	}
	status := StatusPending
	if cardCount > 0 {
		status = StatusDistilled
	} else if nodeCount > 0 {
		status = StatusParsed
	}
	return s.updateSourceStatus(ctx, id, status)
}

func (s *SQLiteStore) EnableSources(ctx context.Context, ids []string) SourceStatusUpdateResult {
	ids = uniqueTrimmed(ids)
	result := SourceStatusUpdateResult{Requested: len(ids)}
	for _, id := range ids {
		source, err := s.EnableSource(ctx, id)
		if err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceStatusUpdateFailure{SourceID: id, Error: err.Error()})
			continue
		}
		result.Updated++
		result.Sources = append(result.Sources, source)
	}
	return result
}

func (s *SQLiteStore) EnableSourcesByFilter(ctx context.Context, opts ListSourcesOptions) (SourceStatusUpdateResult, error) {
	opts = normalizeSourceStatusFilterOptions(opts)
	sources, err := s.ListSources(ctx, opts)
	if err != nil {
		return SourceStatusUpdateResult{}, err
	}
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		ids = append(ids, source.ID)
	}
	return s.EnableSources(ctx, ids), nil
}

func (s *SQLiteStore) updateSourceStatus(ctx context.Context, id string, status string) (Source, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Source{}, fmt.Errorf("source id is required")
	}
	status = strings.TrimSpace(status)
	if status == "" {
		return Source{}, fmt.Errorf("source status is required")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE knowledge_sources SET status = ?, error_message = '', updated_at = ? WHERE id = ?`, status, formatTime(time.Now().UTC()), id)
	if err != nil {
		return Source{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Source{}, err
	}
	if affected == 0 {
		return Source{}, fmt.Errorf("source %s not found", id)
	}
	return s.GetSource(ctx, id)
}

func (s *SQLiteStore) updateSourcesStatus(ctx context.Context, ids []string, status string) SourceStatusUpdateResult {
	ids = uniqueTrimmed(ids)
	result := SourceStatusUpdateResult{Requested: len(ids), Status: strings.TrimSpace(status)}
	for _, id := range ids {
		source, err := s.updateSourceStatus(ctx, id, status)
		if err != nil {
			result.Failed++
			result.Failures = append(result.Failures, SourceStatusUpdateFailure{SourceID: id, Error: err.Error()})
			continue
		}
		result.Updated++
		result.Sources = append(result.Sources, source)
	}
	return result
}

func (s *SQLiteStore) updateSourcesStatusByFilter(ctx context.Context, opts ListSourcesOptions, status string) (SourceStatusUpdateResult, error) {
	opts = normalizeSourceStatusFilterOptions(opts)
	sources, err := s.ListSources(ctx, opts)
	if err != nil {
		return SourceStatusUpdateResult{}, err
	}
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		ids = append(ids, source.ID)
	}
	return s.updateSourcesStatus(ctx, ids, status), nil
}

func normalizeSourceStatusFilterOptions(opts ListSourcesOptions) ListSourcesOptions {
	opts.Limit = sourceFilterLimit(opts, 100, 1000, 5000)
	// Status mutation filters must see disabled sources too (e.g. enable/disable by filter).
	if opts.Status == "" {
		opts.IncludeDisabled = true
	}
	return opts
}

// appendSourceStatusFilter translates semantic status aliases into SQL conditions.
// "active" = all non-disabled sources; "error" = alias for "failed";
// "all"/"any" = no status constraint (including disabled); others = exact match.
func appendSourceStatusFilter(where []string, args []interface{}, status string) ([]string, []interface{}) {
	switch status {
	case "active":
		where = append(where, "status != 'disabled'")
	case "error":
		where = append(where, "status = 'failed'")
	case "all", "any":
		// Explicitly unfiltered: keep disabled sources visible.
	default:
		where = append(where, "status = ?")
		args = append(args, status)
	}
	return where, args
}

func (s *SQLiteStore) Search(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	retrieval, err := canonicalKnowledgeRetrieval(opts.Retrieval)
	if err != nil {
		return nil, err
	}
	opts.Retrieval = retrieval
	if err := validateSearchResultTypes(opts.ResultTypes); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Query) == "" {
		setRerankNote(ctx, "rerank_off")
		return []SearchResult{}, nil
	}
	query := buildFTSQuerySegmented(opts.Query)
	if raw := strings.TrimSpace(opts.rawFTSQuery); raw != "" {
		query = raw
	}
	if opts.Limit <= 0 || opts.Limit > 100 {
		opts.Limit = 20
	}
	// vector skips the lexical scan unless the query is a strict name, which
	// must stay on the spans that actually occur in the text. An empty FTS
	// expression cannot run that scan, but a non-empty original query can
	// still be embedded.
	runLexical := query != "" && (retrieval != knowledgeRetrievalVector || QuerySuppressesEmbedding(opts.Query))
	if !runLexical && retrieval != knowledgeRetrievalVector {
		setRerankNote(ctx, "rerank_off")
		return []SearchResult{}, nil
	}

	results := make([]SearchResult, 0, opts.Limit)
	wideRetrievalOrder := false
	reranker := s.currentReranker()
	rerankNote := "rerank_off"
	wantWide := false
	if reranker != nil {
		rerankNote = "rerank_skipped"
		wantWide = knowledgeRerankPreGate(opts) && knowledgeQueryIsQuestion(opts.Query)
	}
	if runLexical {
		candidateLimit := knowledgeScanLimit(opts.Limit, wantWide)
		if containsNoSpaceScriptRunes(opts.Query) && candidateLimit < knowledgeRerankPool {
			candidateLimit = knowledgeRerankPool
		}
		// LIKE must score a wider candidate pool before the final limit; page order
		// is not a relevance order and can otherwise discard later high-quality hits.
		likeLimit := candidateLimit
		var lexErr error
		results, lexErr = s.collectLexicalResults(ctx, opts, query, candidateLimit, likeLimit)
		if lexErr != nil {
			return nil, lexErr
		}
		if reranker != nil && !wantWide && knowledgeRerankPreGate(opts) && len(results) > 0 && bestNonNodeSearchScore(results) < 2 {
			wantWide = true
			wideLimit := candidateLimit
			if wideLimit < knowledgeRerankPool {
				wideLimit = knowledgeRerankPool
			}
			// FTS may already be at the pool size while LIKE is still on the
			// final limit. Rescan only the side that is still short.
			needFTS := candidateLimit < wideLimit
			needLike := containsNoSpaceScriptRunes(opts.Query) && likeLimit < wideLimit
			if needFTS || needLike {
				ftsLimit := candidateLimit
				if needFTS {
					ftsLimit = wideLimit
				}
				nextLike := likeLimit
				if needLike {
					nextLike = wideLimit
				}
				wider, wideErr := s.collectLexicalResults(ctx, opts, query, ftsLimit, nextLike)
				// The first scan already read the library. A failed wider pass
				// only shrinks the rerank pool; it must not discard those hits.
				results = keepFirstLexicalPage(results, wider, wideErr)
			}
		}
	}
	if out, err, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, nil); stop {
		return out, err
	}

	// Vector retrieval is decided after the lexical scan. auto keeps the
	// historical heuristic, including the non-node score cutoff. Explicit
	// routes and strict names are handled in knowledgeRetrievalPlan.
	// A wide pool uses the same route decision, with auto and hybrid keeping
	// vectors even when the lexical score is already strong.
	// lexicalPage is the display page with stored node text, loaded before the
	// query embed. The original results keep their highlights so fusion can
	// still rerank that pool. Until the final page itself carries that text,
	// a caller context that ends returns this copy. A live SQL error is still
	// a failed read.
	var lexicalPage []SearchResult
	// storedExcerpt is filled by the pre-embed page. A later attach applies
	// those excerpts and reads only nodes that page did not include.
	var storedExcerpt map[string]string
	vectorsChanged := false
	pageReady := false
	if emb := s.currentEmbedder(); emb != nil && !embedding.IsNoop(emb) {
		decision := knowledgeRetrievalPlan(opts, results, true)
		searchLimit := knowledgeScanLimit(opts.Limit, wantWide)
		if wantWide {
			decision = knowledgeRerankRetrieval(opts, results, true)
		}
		if decision.runEmbedding {
			if runLexical && len(results) > 0 && (ctx == nil || ctx.Err() == nil) {
				storedExcerpt = make(map[string]string)
				page := finishSearchWithoutOptionalWork(opts, results)
				if err := s.attachStoredNodeText(ctx, opts.Query, page, storedExcerpt); err != nil {
					if ctx != nil && ctx.Err() != nil {
						setRerankNote(ctx, rerankNote)
						return page, nil
					}
					return nil, err
				}
				lexicalPage = page
			}
			searchOpts := opts
			searchOpts.Limit = searchLimit
			embResults, embErr := s.searchByEmbedding(ctx, searchOpts)
			if embErr != nil {
				// Vector-only has no lexical page. A busy slot or a model
				// error would otherwise look like an empty library.
				if !runLexical {
					if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, false, embErr); stop {
						return out, retErr
					}
				}
			} else if len(embResults) > 0 {
				vectorsChanged = true
				if decision.fuse && runLexical {
					results = rrfFuse(results, embResults, len(results)+len(embResults))
				} else {
					results = embResults
				}
				// A wide retrieval list is already in fusion or vector order.
				// A rerank miss keeps that order. The nil-reranker path still sorts.
				if wantWide {
					wideRetrievalOrder = true
				}
			}
			if out, err, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, nil); stop {
				return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, err, false)
			}
		}
	}
	if out, err, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, nil); stop {
		return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, err, false)
	}
	// Vectors that add nothing leave the pre-embed page as the answer. Rebuilding
	// it would read every stored node a second time. A wide rerank still needs
	// the highlight pool, so that path rebuilds.
	if lexicalPage != nil && !vectorsChanged && !wantWide {
		results = lexicalPage
		pageReady = true
	} else {
		if len(normalizeSearchResultTypes(opts.ResultTypes)) == 0 {
			results = collapseSearchBodies(results)
		}
	}
	if err := s.hydrateCollapsedBodyText(ctx, opts.Query, results); err != nil {
		if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
			return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, pageReady)
		}
	}
	if !pageReady {
		if wantWide && !wideRetrievalOrder && len(results) > knowledgeRerankPool {
			sortSearchResultsByBodyScore(results)
			results = results[:knowledgeRerankPool]
		}

		appliedRerank := false
		if wantWide && len(results) > opts.Limit {
			outcome := rerank.Apply(ctx, reranker, opts.Query, knowledgePassages(opts.Query, results), rerank.DefaultBudget)
			if outcome.Applied {
				results = orderKnowledgeResultsByRerank(opts, results, outcome.Scores)
				rerankNote = "rerank_applied"
				appliedRerank = true
			}
		}

		// Composite and unknown names keep only hits that contain each content span.
		results = retainEntityMentionEvidence(opts.Query, results)

		// A rerank miss on a wide fused or vector list keeps that retrieval order.
		// A short list, a lexical-only list, and a nil reranker sort by body score.
		if !appliedRerank && !(wideRetrievalOrder && len(results) > opts.Limit) {
			sortSearchResultsByBodyScore(results)
		}
		if len(results) > opts.Limit {
			results = results[:opts.Limit]
		}
	}
	setRerankNote(ctx, rerankNote)
	if err := s.hydrateSearchResultNodeMetadata(ctx, results); err != nil {
		if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
			return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, pageReady)
		}
	}
	// Only the page is rewritten. The candidate pool stays on its highlight so
	// rerank order does not change, and header search does not gain the
	// context-pack neighbor markers. The pre-embed page already has its text.
	if !pageReady {
		if err := s.attachStoredNodeText(ctx, opts.Query, results, storedExcerpt); err != nil {
			if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
				return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, false)
			}
		} else {
			pageReady = true
		}
	}
	if err := s.hydrateSearchResultSourceLabels(ctx, results); err != nil {
		if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
			return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, pageReady)
		}
	}
	if err := s.hydrateSearchResultLibraryIDs(ctx, results); err != nil {
		if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
			return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, pageReady)
		}
	}
	if err := s.hydrateSearchResultMachines(ctx, results); err != nil {
		if out, retErr, stop := endSearchIfCallerDone(ctx, opts, results, rerankNote, runLexical, err); stop {
			return commitSearchStop(ctx, rerankNote, lexicalPage, results, out, retErr, pageReady)
		}
	}
	return results, nil
}

// keepFirstLexicalPage keeps the finished scan when the wider rerank pass fails.
func keepFirstLexicalPage(first, wider []SearchResult, wideErr error) []SearchResult {
	if wideErr != nil {
		return first
	}
	return wider
}

// finishSearchWithoutOptionalWork returns the hits lexical retrieval already
// collected. Query embedding and the SQL that fills stored body text are
// enrichment. When the caller’s context ends during that work, those hits are
// the search result. An unread library still returns the lexical error.
// The page is a copy. A typed search skips collapse, and sorting the caller's
// slice in place would undo a rerank that page still holds.
func finishSearchWithoutOptionalWork(opts SearchOptions, results []SearchResult) []SearchResult {
	results = append([]SearchResult(nil), results...)
	if len(normalizeSearchResultTypes(opts.ResultTypes)) == 0 {
		results = collapseSearchBodies(results)
	}
	results = retainEntityMentionEvidence(opts.Query, results)
	sortSearchResultsByBodyScore(results)
	if opts.Limit > 0 && len(results) > opts.Limit {
		results = results[:opts.Limit]
	}
	return results
}

// commitSearchStop chooses the page a cancelled search may return. readyPage
// is the final page once it already carries stored node text, including a
// reranked one. The pre-embed snapshot is the fallback before that. A live
// error still fails the read.
func commitSearchStop(ctx context.Context, note string, snapshot, readyPage, fallback []SearchResult, err error, ready bool) ([]SearchResult, error) {
	if err != nil {
		return nil, err
	}
	setRerankNote(ctx, note)
	if ready && readyPage != nil {
		return readyPage, nil
	}
	if snapshot != nil {
		return snapshot, nil
	}
	return fallback, nil
}

// endSearchIfCallerDone commits a finished lexical read when ctx has ended.
// Vector-only retrieval has no lexical read, so a cancelled context stays an
// error. opErr is returned as-is while the context is still alive.
func endSearchIfCallerDone(ctx context.Context, opts SearchOptions, results []SearchResult, note string, lexicalDone bool, opErr error) ([]SearchResult, error, bool) {
	if opErr != nil && (ctx == nil || ctx.Err() == nil) {
		return nil, opErr, true
	}
	if ctx == nil || ctx.Err() == nil {
		return results, nil, false
	}
	if !lexicalDone {
		if opErr != nil {
			return nil, opErr, true
		}
		return nil, ctx.Err(), true
	}
	setRerankNote(ctx, note)
	return finishSearchWithoutOptionalWork(opts, results), nil, true
}

func markSearchResultIDs(seen map[string]struct{}, result SearchResult) {
	if key := searchResultEntityKey(result); key != "" {
		seen[key] = struct{}{}
	}
}

func searchResultIDsSeen(seen map[string]struct{}, result SearchResult) bool {
	key := searchResultEntityKey(result)
	if key == "" {
		return false
	}
	_, found := seen[key]
	return found
}

func searchResultEntityKey(result SearchResult) string {
	switch result.ResultType {
	case "table_row":
		if result.RowID != "" {
			return "row:" + result.RowID
		}
	case "fact":
		if result.FactID != "" {
			return "fact:" + result.FactID
		}
	case "card":
		if result.CardID != "" {
			return "card:" + result.CardID
		}
	case "node":
		if result.NodeID != "" {
			return "node:" + result.NodeID
		}
	}
	if result.RowID != "" {
		return "row:" + result.RowID
	}
	if result.FactID != "" {
		return "fact:" + result.FactID
	}
	if result.CardID != "" {
		return "card:" + result.CardID
	}
	if result.NodeID != "" {
		return "node:" + result.NodeID
	}
	return ""
}

// hydrateSearchResultNodeMetadata exposes the provenance carried by parsed
// chunks to all search result types. Cards and facts reference a node too, so
// doing this after candidate fusion keeps the SQL retrieval paths compact and
// applies the same metadata to lexical, LIKE, and vector results.
func (s *SQLiteStore) hydrateSearchResultNodeMetadata(ctx context.Context, results []SearchResult) error {
	if len(results) == 0 {
		return nil
	}
	var nodeIDs []string
	seen := make(map[string]struct{}, len(results))
	for i := range results {
		nodeID := strings.TrimSpace(results[i].NodeID)
		if nodeID == "" {
			continue
		}
		if _, ok := seen[nodeID]; !ok {
			seen[nodeID] = struct{}{}
			nodeIDs = append(nodeIDs, nodeID)
		}
	}
	if len(nodeIDs) == 0 {
		for i := range results {
			if results[i].Media == nil && results[i].Source.Kind == SourceKindImage && IsSafeImageAssetID(results[i].Source.ID) {
				results[i].Media = &SearchResultMedia{AssetID: results[i].Source.ID}
			}
		}
		return nil
	}
	type nodeMetaRow struct {
		parentID     string
		language     string
		script       string
		imageAssetID string
	}
	metaByID := make(map[string]nodeMetaRow, len(nodeIDs))
	for start := 0; start < len(nodeIDs); start += knowledgeHydrateBatchSize {
		end := start + knowledgeHydrateBatchSize
		if end > len(nodeIDs) {
			end = len(nodeIDs)
		}
		chunk := nodeIDs[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(parent_id, ''), COALESCE(metadata_json, '{}') FROM document_nodes WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, parentID, metadataJSON string
			if err := rows.Scan(&id, &parentID, &metadataJSON); err != nil {
				rows.Close()
				return err
			}
			var row nodeMetaRow
			row.parentID = parentID
			if metadataJSON != "" && metadataJSON != "{}" {
				metadata := make(map[string]string)
				_ = json.Unmarshal([]byte(metadataJSON), &metadata)
				row.language = metadata["language"]
				row.script = metadata["script"]
				row.imageAssetID = metadata[MetaImageAssetID]
			}
			metaByID[id] = row
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	for i := range results {
		nodeID := strings.TrimSpace(results[i].NodeID)
		if nodeID != "" {
			if meta, ok := metaByID[nodeID]; ok {
				results[i].ParentNodeID = meta.parentID
				results[i].Language = meta.language
				results[i].Script = meta.script
				if results[i].NodeType == NodeTypeImage {
					if assetID := meta.imageAssetID; ImageAssetIDBelongsToSourceID(assetID, results[i].Source.ID) {
						if results[i].Media == nil {
							results[i].Media = &SearchResultMedia{}
						}
						results[i].Media.AssetID = assetID
					}
				}
			}
		}
		if results[i].Media == nil && results[i].Source.Kind == SourceKindImage && IsSafeImageAssetID(results[i].Source.ID) {
			results[i].Media = &SearchResultMedia{AssetID: results[i].Source.ID}
		}
	}
	return nil
}

func (s *SQLiteStore) hydrateSearchResultSourceLabels(ctx context.Context, results []SearchResult) error {
	if len(results) == 0 {
		return nil
	}
	sourceByID := make(map[string]Source)
	sources := make([]Source, 0)
	for _, result := range results {
		if result.Source.ID == "" {
			continue
		}
		if _, ok := sourceByID[result.Source.ID]; ok {
			continue
		}
		sourceByID[result.Source.ID] = result.Source
		sources = append(sources, result.Source)
	}
	if len(sources) == 0 {
		return nil
	}
	if err := s.hydrateSourceLabels(ctx, sources); err != nil {
		return err
	}
	for _, source := range sources {
		sourceByID[source.ID] = source
	}
	for i := range results {
		if source, ok := sourceByID[results[i].Source.ID]; ok {
			results[i].Source.Labels = source.Labels
		}
	}
	return nil
}

func (s *SQLiteStore) Explain(ctx context.Context, opts SearchOptions) (ExplainResult, error) {
	query := strings.TrimSpace(opts.Query)
	if opts.Limit <= 0 || opts.Limit > 50 {
		opts.Limit = 8
	}
	noteCtx, noteBox := contextWithRerankNote(ctx)
	results, err := s.Search(noteCtx, opts)
	if err != nil {
		return ExplainResult{}, err
	}
	rerankNote := noteBox.note
	if rerankNote == "" {
		rerankNote = "rerank_off"
	}
	citations := make([]Citation, 0, len(results))
	seen := make(map[string]struct{})
	for i, result := range results {
		results[i] = ProjectImageSearchResultForTool(result)
		citation := citationFromResult(result)
		citation = ProjectImageCitationForTool(citation, result)
		key := citationKey(citation)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		citations = append(citations, citation)
	}
	return ExplainResult{
		Query:     query,
		Count:     len(results),
		Results:   results,
		Citations: citations,
		Notes:     []string{"local_fts_no_llm", "topic_context_rerank", "card_fact_node_candidates", rerankNote},
	}, nil
}

func (s *SQLiteStore) SearchFacets(ctx context.Context, opts SearchOptions) (SearchFacetsResult, error) {
	query := strings.TrimSpace(opts.Query)
	result := SearchFacetsResult{
		Query: query,
		Notes: []string{"local_search_facets_no_llm", "derived_from_search_results", "source_filtered"},
	}
	if buildFTSQuery(query) == "" {
		return s.SearchFacetsBrowse(ctx, opts)
	}
	if opts.Limit <= 0 || opts.Limit > 100 {
		opts.Limit = 100
	}
	results, err := s.Search(ctx, opts)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	result.Count = len(results)

	resultTypes := make(map[string]*SearchFacetBucket)
	sourceKinds := make(map[string]*SearchFacetBucket)
	domains := make(map[string]*SearchFacetBucket)
	labels := make(map[string]*SearchFacetBucket)
	sources := make(map[string]*SearchFacetBucket)
	entities := make(map[string]*SearchFacetBucket)
	predicates := make(map[string]*SearchFacetBucket)

	for _, hit := range results {
		example := facetExample(hit)
		if hit.ResultType != "" {
			addSearchFacetBucket(resultTypes, hit.ResultType, SearchFacetBucket{Label: hit.ResultType, Kind: "result_type"}, example)
		}
		if hit.Source.Kind != "" {
			addSearchFacetBucket(sourceKinds, hit.Source.Kind, SearchFacetBucket{Label: hit.Source.Kind, Kind: "source_kind"}, example)
		}
		domain := sourceFacetDomain(hit.Source)
		addSearchFacetBucket(domains, domain, SearchFacetBucket{Label: domain, Kind: "domain", Domain: domain}, example)
		for _, label := range hit.Source.Labels {
			addSearchFacetBucket(labels, label, SearchFacetBucket{Label: label, Kind: "label"}, example)
		}
		sourceLabel := sourceCitationLabel(hit.Source)
		addSearchFacetBucket(sources, hit.Source.ID, SearchFacetBucket{
			Label:      sourceLabel,
			Kind:       "source",
			SourceID:   hit.Source.ID,
			SourceKind: hit.Source.Kind,
			Domain:     domain,
		}, example)
	}

	factOpts := opts
	factOpts.ResultTypes = []string{"fact"}
	factOpts.Limit = 100
	factResults, err := s.Search(ctx, factOpts)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	for _, hit := range factResults {
		example := facetExample(hit)
		subject := cleanFactPart(hit.Subject)
		object := cleanFactPart(hit.Object)
		predicate := cleanFactPart(hit.Predicate)
		if subject != "" {
			addSearchFacetBucket(entities, subject, SearchFacetBucket{Label: subject, Kind: "entity"}, example)
		}
		if object != "" {
			addSearchFacetBucket(entities, object, SearchFacetBucket{Label: object, Kind: "entity"}, example)
		}
		if predicate != "" {
			addSearchFacetBucket(predicates, predicate, SearchFacetBucket{Label: predicate, Kind: "predicate"}, example)
		}
	}

	result.ResultTypes = searchFacetBuckets(resultTypes, 8)
	result.SourceKinds = searchFacetBuckets(sourceKinds, 12)
	result.Domains = searchFacetBuckets(domains, 12)
	result.Labels = searchFacetBuckets(labels, 20)
	result.Sources = searchFacetBuckets(sources, 20)
	result.Entities = searchFacetBuckets(entities, 20)
	result.Predicates = searchFacetBuckets(predicates, 20)
	collections, err := s.collectionFacetBucketsFromHits(ctx, opts, results)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	result.Collections = collections
	return result, nil
}

func (s *SQLiteStore) SearchFacetsBrowse(ctx context.Context, opts SearchOptions) (SearchFacetsResult, error) {
	if opts.Limit <= 0 || opts.Limit > 200 {
		opts.Limit = 100
	}
	result := SearchFacetsResult{
		Query: strings.TrimSpace(opts.Query),
		Notes: []string{"local_search_facets_no_llm", "browse_mode_no_query", "source_filtered"},
	}
	sourceKinds := make(map[string]*SearchFacetBucket)
	domains := make(map[string]*SearchFacetBucket)
	labels := make(map[string]*SearchFacetBucket)
	sources := make(map[string]*SearchFacetBucket)
	sourceWhere, sourceArgs := appendSearchFilters([]string{"1=1"}, nil, "s", opts)
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_sources s WHERE `+strings.Join(sourceWhere, " AND "), sourceArgs...).Scan(&result.Count); err != nil {
		return SearchFacetsResult{}, err
	}
	sourceKindRows, err := s.db.QueryContext(ctx, `SELECT COALESCE(s.kind, ''), COUNT(*)
		FROM knowledge_sources s
		WHERE `+strings.Join(sourceWhere, " AND ")+`
		GROUP BY COALESCE(s.kind, '')
		ORDER BY COUNT(*) DESC, LOWER(COALESCE(s.kind, ''))
		LIMIT 12`, sourceArgs...)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	for sourceKindRows.Next() {
		var kind string
		var count int
		if err := sourceKindRows.Scan(&kind, &count); err != nil {
			_ = sourceKindRows.Close()
			return SearchFacetsResult{}, err
		}
		kind = strings.TrimSpace(kind)
		if kind == "" || count <= 0 {
			continue
		}
		sourceKinds[strings.ToLower(kind)] = &SearchFacetBucket{Label: kind, Kind: "source_kind", Count: count}
	}
	if err := sourceKindRows.Close(); err != nil {
		return SearchFacetsResult{}, err
	}
	if err := sourceKindRows.Err(); err != nil {
		return SearchFacetsResult{}, err
	}
	if err := s.browseSourceDomainFacets(ctx, sourceWhere, sourceArgs, domains); err != nil {
		return SearchFacetsResult{}, err
	}
	if err := s.browseSourceLabelFacets(ctx, sourceWhere, sourceArgs, labels); err != nil {
		return SearchFacetsResult{}, err
	}
	collections, err := s.browseSourceCollectionFacets(ctx, collectionFacetOwner(opts), sourceWhere, sourceArgs)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	result.Collections = collections
	sourceListArgs := append([]interface{}{}, sourceArgs...)
	sourceListArgs = append(sourceListArgs, opts.Limit)
	sourceRows, err := s.db.QueryContext(ctx, `SELECT s.id, s.kind, s.uri, s.canonical_uri, s.title, s.site_name, s.relative_path
		FROM knowledge_sources s
		WHERE `+strings.Join(sourceWhere, " AND ")+`
		ORDER BY s.updated_at DESC, s.id DESC
		LIMIT ?`, sourceListArgs...)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	for sourceRows.Next() {
		var source Source
		if err := sourceRows.Scan(&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.SiteName, &source.RelativePath); err != nil {
			_ = sourceRows.Close()
			return SearchFacetsResult{}, err
		}
		example := sourceCitationLabel(source)
		domain := sourceFacetDomain(source)
		addSearchFacetBucket(sources, source.ID, SearchFacetBucket{
			Label:      example,
			Kind:       "source",
			SourceID:   source.ID,
			SourceKind: source.Kind,
			Domain:     domain,
		}, example)
	}
	if err := sourceRows.Close(); err != nil {
		return SearchFacetsResult{}, err
	}
	if err := sourceRows.Err(); err != nil {
		return SearchFacetsResult{}, err
	}
	result.SourceKinds = searchFacetBuckets(sourceKinds, 12)
	result.Domains = searchFacetBuckets(domains, 12)
	result.Labels = searchFacetBuckets(labels, 20)
	result.Sources = searchFacetBuckets(sources, 20)

	resultTypes, err := s.browseResultTypeFacets(ctx, opts)
	if err != nil {
		return SearchFacetsResult{}, err
	}
	result.ResultTypes = resultTypes
	entityIndex, err := s.FactIndex(ctx, FactIndexOptions{SearchOptions: opts, Kind: "entity"})
	if err != nil {
		return SearchFacetsResult{}, err
	}
	predicateIndex, err := s.FactIndex(ctx, FactIndexOptions{SearchOptions: opts, Kind: "predicate"})
	if err != nil {
		return SearchFacetsResult{}, err
	}
	result.Entities = factIndexItemsToSearchFacetBuckets(entityIndex.Items, 20)
	result.Predicates = factIndexItemsToSearchFacetBuckets(predicateIndex.Items, 20)
	return result, nil
}

func (s *SQLiteStore) browseSourceDomainFacets(ctx context.Context, sourceWhere []string, sourceArgs []interface{}, domains map[string]*SearchFacetBucket) error {
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.kind, s.uri, s.canonical_uri, s.title, s.site_name, s.relative_path
		FROM knowledge_sources s
		WHERE `+strings.Join(sourceWhere, " AND ")+`
		ORDER BY s.updated_at DESC, s.id DESC
		LIMIT 5000`, sourceArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var source Source
		if err := rows.Scan(&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.SiteName, &source.RelativePath); err != nil {
			return err
		}
		domain := sourceFacetDomain(source)
		addSearchFacetBucket(domains, domain, SearchFacetBucket{Label: domain, Kind: "domain", Domain: domain}, sourceCitationLabel(source))
	}
	return rows.Err()
}

func (s *SQLiteStore) browseSourceLabelFacets(ctx context.Context, sourceWhere []string, sourceArgs []interface{}, labels map[string]*SearchFacetBucket) error {
	rows, err := s.db.QueryContext(ctx, `SELECT sl.label, COUNT(DISTINCT s.id)
		FROM knowledge_sources s
		JOIN knowledge_source_labels sl ON sl.source_id = s.id
		WHERE `+strings.Join(sourceWhere, " AND ")+`
		GROUP BY sl.label
		ORDER BY COUNT(DISTINCT s.id) DESC, sl.label ASC
		LIMIT 20`, sourceArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var label string
		var count int
		if err := rows.Scan(&label, &count); err != nil {
			return err
		}
		label = strings.TrimSpace(label)
		if label == "" || count <= 0 {
			continue
		}
		labels[strings.ToLower(label)] = &SearchFacetBucket{Label: label, Kind: "label", Count: count}
	}
	return rows.Err()
}

func (s *SQLiteStore) browseResultTypeFacets(ctx context.Context, opts SearchOptions) ([]SearchFacetBucket, error) {
	resultTypes := make(map[string]*SearchFacetBucket)
	for _, spec := range []struct {
		label string
		query string
	}{
		{
			label: "card",
			query: `SELECT COUNT(*) FROM knowledge_cards c
				JOIN knowledge_sources s ON s.id = c.source_id
				WHERE NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id) AND `,
		},
		{
			label: "fact",
			query: `SELECT COUNT(*) FROM knowledge_facts f
				JOIN knowledge_cards c ON c.id = f.card_id
				JOIN knowledge_sources s ON s.id = f.source_id
				WHERE NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id) AND `,
		},
		{
			label: "node",
			query: `SELECT COUNT(*) FROM document_nodes n
				JOIN knowledge_sources s ON s.id = n.source_id
				WHERE `,
		},
	} {
		where, args := appendSearchFilters([]string{"1=1"}, nil, "s", opts)
		var count int
		if err := s.db.QueryRowContext(ctx, spec.query+strings.Join(where, " AND "), args...).Scan(&count); err != nil {
			return nil, err
		}
		if count > 0 {
			addSearchFacetBucket(resultTypes, spec.label, SearchFacetBucket{Label: spec.label, Kind: "result_type"}, "")
			resultTypes[strings.ToLower(spec.label)].Count = count
		}
	}
	return searchFacetBuckets(resultTypes, 8), nil
}

func factIndexItemsToSearchFacetBuckets(items []FactIndexItem, limit int) []SearchFacetBucket {
	buckets := make([]SearchFacetBucket, 0, len(items))
	for _, item := range items {
		buckets = append(buckets, SearchFacetBucket{
			Label:    item.Label,
			Kind:     item.Kind,
			Count:    item.Count,
			Examples: item.Examples,
		})
	}
	if limit > 0 && len(buckets) > limit {
		return buckets[:limit]
	}
	return buckets
}

func addSearchFacetBucket(buckets map[string]*SearchFacetBucket, key string, value SearchFacetBucket, example string) {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return
	}
	bucket, ok := buckets[key]
	if !ok {
		value.Label = strings.TrimSpace(value.Label)
		if value.Label == "" {
			value.Label = key
		}
		bucket = &value
		buckets[key] = bucket
	}
	bucket.Count++
	example = strings.TrimSpace(example)
	if example == "" || len(bucket.Examples) >= 4 {
		return
	}
	for _, existing := range bucket.Examples {
		if strings.EqualFold(existing, example) {
			return
		}
	}
	bucket.Examples = append(bucket.Examples, example)
}

func searchFacetBuckets(values map[string]*SearchFacetBucket, limit int) []SearchFacetBucket {
	if limit <= 0 {
		limit = len(values)
	}
	buckets := make([]SearchFacetBucket, 0, len(values))
	for _, bucket := range values {
		buckets = append(buckets, *bucket)
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Count != buckets[j].Count {
			return buckets[i].Count > buckets[j].Count
		}
		return strings.ToLower(buckets[i].Label) < strings.ToLower(buckets[j].Label)
	})
	if len(buckets) > limit {
		buckets = buckets[:limit]
	}
	return buckets
}

func sourceFacetDomain(source Source) string {
	if domain := normalizeURLPolicyDomain(source.SiteName); domain != "" {
		return domain
	}
	if strings.EqualFold(source.Kind, SourceKindURL) {
		for _, candidate := range []string{source.CanonicalURI, source.URI} {
			if domain := normalizeURLPolicyDomain(candidate); domain != "" {
				return domain
			}
		}
	}
	for _, candidate := range []string{source.CanonicalURI, source.URI} {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if !strings.HasPrefix(candidate, "http://") && !strings.HasPrefix(candidate, "https://") {
			continue
		}
		if domain := normalizeURLPolicyDomain(candidate); domain != "" {
			return domain
		}
	}
	return "local"
}

func facetExample(hit SearchResult) string {
	for _, candidate := range []string{hit.Citation, hit.Snippet, hit.Claim, hit.Summary, hit.NodeTitle, hit.CardTitle} {
		candidate = strings.TrimSpace(candidate)
		if hit.NodeType == NodeTypeImage || hit.Source.Kind == SourceKindImage {
			candidate = SafeImageDisplayText(candidate)
		}
		if candidate != "" {
			if len(candidate) > 160 {
				candidate = strings.TrimSpace(candidate[:160]) + "..."
			}
			return candidate
		}
	}
	return sourceCitationLabel(hit.Source)
}

func (s *SQLiteStore) FactGraph(ctx context.Context, opts SearchOptions) (FactGraphResult, error) {
	query := buildFTSQuerySegmented(opts.Query)
	if opts.Limit <= 0 || opts.Limit > 100 {
		opts.Limit = 40
	}
	where := []string{"NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)"}
	args := make([]interface{}, 0)
	from := `knowledge_facts f`
	order := `f.confidence DESC, f.id DESC`
	if query != "" {
		from = `knowledge_facts_fts JOIN knowledge_facts f ON f.id = knowledge_facts_fts.fact_id`
		where = append([]string{"knowledge_facts_fts MATCH ?"}, where...)
		args = append(args, query)
		order = `bm25(knowledge_facts_fts), f.confidence DESC`
	}
	entity := cleanFactPart(opts.Entity)
	if entity != "" {
		pattern := "%" + strings.ToLower(entity) + "%"
		where = append(where, "(LOWER(f.subject) = ? OR LOWER(f.object) = ? OR LOWER(f.subject) LIKE ? OR LOWER(f.object) LIKE ?)")
		args = append(args, strings.ToLower(entity), strings.ToLower(entity), pattern, pattern)
	}
	predicate := cleanFactPart(opts.Predicate)
	if predicate != "" {
		where = append(where, "LOWER(f.predicate) = ?")
		args = append(args, strings.ToLower(predicate))
	}
	where, args = appendSearchFilters(where, args, "s", opts)
	args = append(args, opts.Limit)
	q := `SELECT f.id, f.card_id, f.source_id, f.subject, f.predicate, f.object, f.confidence,
		c.title, c.claim,
		s.title, s.kind, s.uri, s.canonical_uri, s.relative_path
		FROM ` + from + `
		JOIN knowledge_cards c ON c.id = f.card_id
		JOIN knowledge_sources s ON s.id = f.source_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY ` + order + ` LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return FactGraphResult{}, err
	}
	defer rows.Close()
	result := FactGraphResult{
		Query:     strings.TrimSpace(opts.Query),
		Entity:    entity,
		Predicate: predicate,
		Notes:     []string{"local_fact_graph_no_llm", "facts_fts_or_recent", "source_filtered", "entity_predicate_drilldown"},
	}
	nodeIndex := make(map[string]int)
	entityCounts := make(map[string]int)
	predicateCounts := make(map[string]int)
	addNode := func(label, kind string) {
		label = cleanFactPart(label)
		if label == "" {
			return
		}
		key := kind + "\x00" + strings.ToLower(label)
		if idx, ok := nodeIndex[key]; ok {
			result.Nodes[idx].Count++
			return
		}
		nodeIndex[key] = len(result.Nodes)
		result.Nodes = append(result.Nodes, FactGraphNode{ID: NewID("kgnode"), Label: label, Kind: kind, Count: 1})
	}
	addCount := func(counts map[string]int, value string) {
		value = cleanFactPart(value)
		if value != "" {
			counts[value]++
		}
	}
	for rows.Next() {
		var factID, cardID, sourceID, subject, predicate, object string
		var confidence float64
		var cardTitle, claim, sourceTitle, sourceKind, uri, canonicalURI, relativePath string
		if err := rows.Scan(&factID, &cardID, &sourceID, &subject, &predicate, &object, &confidence, &cardTitle, &claim, &sourceTitle, &sourceKind, &uri, &canonicalURI, &relativePath); err != nil {
			return FactGraphResult{}, err
		}
		citation := sourceCitationLabel(Source{ID: sourceID, Kind: sourceKind, URI: uri, CanonicalURI: canonicalURI, Title: sourceTitle, RelativePath: relativePath})
		if cardTitle != "" && cardTitle != sourceTitle {
			citation += " | " + cardTitle
		}
		edge := FactGraphEdge{
			ID:          NewID("kgedge"),
			FactID:      factID,
			CardID:      cardID,
			SourceID:    sourceID,
			Subject:     subject,
			Predicate:   predicate,
			Object:      object,
			SourceTitle: sourceTitle,
			Citation:    citation,
			Confidence:  confidence,
		}
		result.Edges = append(result.Edges, edge)
		addNode(subject, "entity")
		addNode(object, "entity")
		addNode(predicate, "predicate")
		addCount(entityCounts, subject)
		addCount(entityCounts, object)
		addCount(predicateCounts, predicate)
	}
	if err := rows.Err(); err != nil {
		return FactGraphResult{}, err
	}
	kbEdges, err := s.kbFactGraphEdges(ctx, opts)
	if err != nil {
		return FactGraphResult{}, err
	}
	for _, edge := range kbEdges {
		result.Edges = append(result.Edges, edge)
		addNode(edge.Subject, "entity")
		addNode(edge.Object, "entity")
		addNode(edge.Predicate, "predicate")
		addCount(entityCounts, edge.Subject)
		addCount(entityCounts, edge.Object)
		addCount(predicateCounts, edge.Predicate)
	}
	result.Count = len(result.Edges)
	result.TopEntities = factGraphTopCounts(entityCounts, "entity", 12)
	result.TopPredicates = factGraphTopCounts(predicateCounts, "predicate", 12)
	return result, nil
}

func factGraphTopCounts(counts map[string]int, kind string, limit int) []FactGraphNode {
	if limit <= 0 {
		limit = len(counts)
	}
	nodes := make([]FactGraphNode, 0, len(counts))
	for label, count := range counts {
		nodes = append(nodes, FactGraphNode{ID: NewID("kgnode"), Label: label, Kind: kind, Count: count})
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Count != nodes[j].Count {
			return nodes[i].Count > nodes[j].Count
		}
		return strings.ToLower(nodes[i].Label) < strings.ToLower(nodes[j].Label)
	})
	if len(nodes) > limit {
		nodes = nodes[:limit]
	}
	return nodes
}

func (s *SQLiteStore) FactIndex(ctx context.Context, opts FactIndexOptions) (FactIndexResult, error) {
	if opts.Limit <= 0 || opts.Limit > 200 {
		opts.Limit = 60
	}
	kind := normalizeFactIndexKind(opts.Kind)
	where := []string{"NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)"}
	args := make([]interface{}, 0)
	where, args = appendSearchFilters(where, args, "s", opts.SearchOptions)
	valuesSQL := factIndexValuesSQL(kind)
	valueWhere := []string{"label <> ''"}
	valueArgs := make([]interface{}, 0)
	query := cleanFactPart(opts.Query)
	if query != "" {
		pattern := "%" + strings.ToLower(query) + "%"
		valueWhere = append(valueWhere, "(LOWER(label) LIKE ? OR LOWER(predicate) LIKE ? OR LOWER(related) LIKE ?)")
		valueArgs = append(valueArgs, pattern, pattern, pattern)
	}
	kbWhere := []string{"f.row_id IS NOT NULL", "c.origin_type = 'table_row'"}
	kbArgs := make([]interface{}, 0)
	kbWhere, kbArgs = appendKBSourceFilters(kbWhere, kbArgs, "s", ownerScopeFromSearch(opts.SearchOptions), opts.TenantID, opts.ProjectPath, opts.SearchScope, opts.SourceKinds, append(append([]string{}, opts.SourceIDs...), opts.SourceID), opts.IncludeDisabled)
	kbValueWhere := []string{"label <> ''"}
	kbValueArgs := make([]interface{}, 0)
	if query != "" {
		pattern := "%" + strings.ToLower(query) + "%"
		kbValueWhere = append(kbValueWhere, "(LOWER(label) LIKE ? OR LOWER(predicate) LIKE ? OR LOWER(related) LIKE ?)")
		kbValueArgs = append(kbValueArgs, pattern, pattern, pattern)
	}
	q := `WITH filtered_facts AS (
			SELECT f.id AS fact_id, f.card_id, f.source_id, f.subject, f.predicate, f.object
			FROM knowledge_facts f
			JOIN knowledge_cards c ON c.id = f.card_id
			JOIN knowledge_sources s ON s.id = f.source_id
			WHERE ` + strings.Join(where, " AND ") + `
		), fact_values AS (` + valuesSQL + `),
		kb_filtered_facts AS (
			SELECT f.id AS fact_id, f.card_id, f.source_id, f.subject, f.predicate, f.object
			FROM kb_facts f
			JOIN kb_cards c ON c.id = f.card_id
			JOIN knowledge_sources s ON s.id = f.source_id
			WHERE ` + strings.Join(kbWhere, " AND ") + `
		), kb_fact_values AS (` + strings.ReplaceAll(valuesSQL, "filtered_facts", "kb_filtered_facts") + `),
		combined_values AS (
			SELECT * FROM fact_values WHERE ` + strings.Join(valueWhere, " AND ") + `
			UNION ALL
			SELECT * FROM kb_fact_values WHERE ` + strings.Join(kbValueWhere, " AND ") + `
		)
		SELECT label, kind, COUNT(*) AS count, COUNT(DISTINCT source_id) AS source_count, COUNT(DISTINCT card_id) AS card_count,
			COALESCE(GROUP_CONCAT(DISTINCT predicate), ''), COALESCE(GROUP_CONCAT(DISTINCT related), '')
		FROM combined_values
		GROUP BY LOWER(label), kind
		ORDER BY count DESC, LOWER(label)
		LIMIT ?`
	args = append(args, kbArgs...)
	args = append(args, valueArgs...)
	args = append(args, kbValueArgs...)
	args = append(args, opts.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return FactIndexResult{}, err
	}
	defer rows.Close()
	result := FactIndexResult{
		Query: strings.TrimSpace(opts.Query),
		Kind:  kind,
		Notes: []string{"local_fact_index_no_llm", "derived_from_structured_facts", "source_filtered"},
	}
	for rows.Next() {
		var item FactIndexItem
		var predicates, examples string
		if err := rows.Scan(&item.Label, &item.Kind, &item.Count, &item.SourceCount, &item.CardCount, &predicates, &examples); err != nil {
			return FactIndexResult{}, err
		}
		item.Label = cleanFactPart(item.Label)
		item.Predicates = limitedCSVValues(predicates, 8)
		item.Examples = limitedCSVValues(examples, 8)
		result.Items = append(result.Items, item)
	}
	if err := rows.Err(); err != nil {
		return FactIndexResult{}, err
	}
	result.Count = len(result.Items)
	return result, nil
}

func normalizeFactIndexKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "predicate", "predicates", "relation", "relations", "edge", "edges":
		return "predicate"
	case "subject", "subjects":
		return "subject"
	case "object", "objects":
		return "object"
	default:
		return "entity"
	}
}

func factIndexValuesSQL(kind string) string {
	switch kind {
	case "predicate":
		return `SELECT predicate AS label, 'predicate' AS kind, source_id, card_id, predicate, subject || ' -> ' || object AS related FROM filtered_facts`
	case "subject":
		return `SELECT subject AS label, 'subject' AS kind, source_id, card_id, predicate, object AS related FROM filtered_facts`
	case "object":
		return `SELECT object AS label, 'object' AS kind, source_id, card_id, predicate, subject AS related FROM filtered_facts`
	default:
		return `SELECT subject AS label, 'entity' AS kind, source_id, card_id, predicate, object AS related FROM filtered_facts
			UNION ALL
			SELECT object AS label, 'entity' AS kind, source_id, card_id, predicate, subject AS related FROM filtered_facts`
	}
}

func limitedCSVValues(values string, limit int) []string {
	if limit <= 0 {
		limit = 8
	}
	parts := strings.Split(values, ",")
	capacity := len(parts)
	if capacity > limit {
		capacity = limit
	}
	result := make([]string, 0, capacity)
	seen := make(map[string]struct{})
	for _, part := range parts {
		part = cleanFactPart(part)
		if part == "" {
			continue
		}
		key := strings.ToLower(part)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, part)
		if len(result) >= limit {
			break
		}
	}
	return result
}

func (s *SQLiteStore) EntityProfile(ctx context.Context, opts SearchOptions) (EntityProfileResult, error) {
	entity := cleanFactPart(firstNonEmpty(opts.Entity, opts.Query))
	if entity == "" {
		return EntityProfileResult{}, fmt.Errorf("missing entity")
	}
	if opts.Limit <= 0 || opts.Limit > 100 {
		opts.Limit = 60
	}
	opts.Entity = entity
	graph, err := s.FactGraph(ctx, opts)
	if err != nil {
		return EntityProfileResult{}, err
	}
	result := EntityProfileResult{
		Entity: entity,
		Facts:  graph.Edges,
		Notes:  []string{"local_entity_profile_no_llm", "derived_from_fact_graph", "source_filtered"},
	}
	relatedCounts := make(map[string]int)
	relatedPredicates := make(map[string]map[string]struct{})
	relatedExamples := make(map[string]map[string]struct{})
	predicateCounts := make(map[string]int)
	predicateExamples := make(map[string]map[string]struct{})
	citationIndex := make(map[string]struct{})
	for _, edge := range graph.Edges {
		subject := cleanFactPart(edge.Subject)
		object := cleanFactPart(edge.Object)
		predicate := cleanFactPart(edge.Predicate)
		if predicate != "" {
			predicateCounts[predicate]++
			addProfileSet(predicateExamples, predicate, relatedExample(subject, object))
		}
		if entityMatches(subject, entity) && object != "" && !entityMatches(object, entity) {
			addRelatedProfileFact(relatedCounts, relatedPredicates, relatedExamples, object, predicate, subject)
		}
		if entityMatches(object, entity) && subject != "" && !entityMatches(subject, entity) {
			addRelatedProfileFact(relatedCounts, relatedPredicates, relatedExamples, subject, predicate, object)
		}
		if edge.Citation != "" {
			key := strings.Join([]string{edge.SourceID, edge.CardID, edge.FactID, edge.Citation}, "\x00")
			if _, ok := citationIndex[key]; !ok {
				citationIndex[key] = struct{}{}
				result.Citations = append(result.Citations, Citation{
					Label:       edge.Citation,
					SourceID:    edge.SourceID,
					SourceTitle: edge.SourceTitle,
					ResultType:  "fact",
					CardID:      edge.CardID,
					FactID:      edge.FactID,
				})
			}
		}
	}
	result.Count = len(result.Facts)
	result.RelatedEntities = profileItemsFromCounts(relatedCounts, relatedPredicates, relatedExamples, "entity", 16)
	result.Predicates = profileItemsFromCounts(predicateCounts, nil, predicateExamples, "predicate", 16)
	return result, nil
}

func (s *SQLiteStore) Suggest(ctx context.Context, opts KnowledgeSuggestOptions) (KnowledgeSuggestResult, error) {
	if opts.Limit <= 0 || opts.Limit > 80 {
		opts.Limit = 30
	}
	query := strings.TrimSpace(opts.Query)
	result := KnowledgeSuggestResult{
		Query: query,
		Notes: []string{"local_knowledge_suggest_no_llm", "source_filtered"},
	}
	kinds := normalizeSuggestKinds(opts.Kinds)
	if hasSuggestKind(kinds, "entity") {
		index, err := s.FactIndex(ctx, FactIndexOptions{SearchOptions: opts.SearchOptions, Kind: "entity"})
		if err != nil {
			return KnowledgeSuggestResult{}, err
		}
		for _, item := range index.Items {
			result.Items = append(result.Items, KnowledgeSuggestion{
				Label:    item.Label,
				Kind:     "entity",
				Count:    item.Count,
				Examples: item.Examples,
			})
			if len(result.Items) >= opts.Limit {
				break
			}
		}
	}
	if hasSuggestKind(kinds, "predicate") && len(result.Items) < opts.Limit {
		index, err := s.FactIndex(ctx, FactIndexOptions{SearchOptions: opts.SearchOptions, Kind: "predicate"})
		if err != nil {
			return KnowledgeSuggestResult{}, err
		}
		for _, item := range index.Items {
			result.Items = append(result.Items, KnowledgeSuggestion{
				Label:    item.Label,
				Kind:     "predicate",
				Count:    item.Count,
				Examples: item.Examples,
			})
			if len(result.Items) >= opts.Limit {
				break
			}
		}
	}
	if len(result.Items) < opts.Limit && (hasSuggestKind(kinds, "source") || hasSuggestKind(kinds, "domain") || hasSuggestKind(kinds, "source_kind") || hasSuggestKind(kinds, "label")) {
		sources, err := s.suggestionSources(ctx, opts.SearchOptions, 1000)
		if err != nil {
			return KnowledgeSuggestResult{}, err
		}
		if hasSuggestKind(kinds, "source") {
			for _, source := range sources {
				label := sourceSuggestionLabel(source)
				if !suggestionMatchesQuery(label, query) && !suggestionMatchesQuery(source.URI, query) && !suggestionMatchesQuery(source.CanonicalURI, query) && !suggestionMatchesQuery(source.RelativePath, query) && !suggestionMatchesQuery(source.TopicHint, query) {
					continue
				}
				result.Items = append(result.Items, KnowledgeSuggestion{
					Label:      label,
					Kind:       "source",
					Count:      source.NodeCount + source.CardCount + source.FactCount,
					SourceID:   source.ID,
					SourceKind: source.Kind,
					Domain:     sourceFacetDomain(source),
					URI:        fallbackText(source.CanonicalURI, source.URI),
					Examples:   compactSuggestionExamples(source.RelativePath, source.TopicHint, source.Status),
				})
				if len(result.Items) >= opts.Limit {
					break
				}
			}
		}
		if hasSuggestKind(kinds, "domain") && len(result.Items) < opts.Limit {
			for _, suggestion := range domainSuggestionsFromSources(sources, query, opts.Limit-len(result.Items)) {
				result.Items = append(result.Items, suggestion)
			}
		}
		if hasSuggestKind(kinds, "source_kind") && len(result.Items) < opts.Limit {
			for _, suggestion := range sourceKindSuggestionsFromSources(sources, query, opts.Limit-len(result.Items)) {
				result.Items = append(result.Items, suggestion)
			}
		}
		if hasSuggestKind(kinds, "label") && len(result.Items) < opts.Limit {
			for _, suggestion := range labelSuggestionsFromSources(sources, query, opts.Limit-len(result.Items)) {
				result.Items = append(result.Items, suggestion)
			}
		}
	}
	result.Count = len(result.Items)
	return result, nil
}

func normalizeSuggestKinds(values []string) map[string]struct{} {
	kinds := make(map[string]struct{})
	for _, value := range values {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "entity", "entities":
			kinds["entity"] = struct{}{}
		case "predicate", "predicates", "relation", "relations":
			kinds["predicate"] = struct{}{}
		case "source", "sources":
			kinds["source"] = struct{}{}
		case "domain", "domains":
			kinds["domain"] = struct{}{}
		case "source_kind", "source_kinds", "kind", "kinds":
			kinds["source_kind"] = struct{}{}
		case "label", "labels", "source_label", "source_labels":
			kinds["label"] = struct{}{}
		}
	}
	if len(kinds) == 0 {
		for _, value := range []string{"entity", "predicate", "source", "domain", "source_kind", "label"} {
			kinds[value] = struct{}{}
		}
	}
	return kinds
}

func hasSuggestKind(kinds map[string]struct{}, kind string) bool {
	_, ok := kinds[kind]
	return ok
}

func (s *SQLiteStore) suggestionSources(ctx context.Context, opts SearchOptions, limit int) ([]Source, error) {
	if limit <= 0 {
		limit = 1000
	}
	where := []string{"1=1"}
	args := make([]interface{}, 0)
	where, args = appendSearchFilters(where, args, "s", opts)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at
		FROM knowledge_sources s
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY updated_at DESC, title ASC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := make([]Source, 0)
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceCounts(ctx, sources); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceLabels(ctx, sources); err != nil {
		return nil, err
	}
	if err := s.hydrateSourceMachines(ctx, sources); err != nil {
		return nil, err
	}
	return sources, nil
}

func sourceSuggestionLabel(source Source) string {
	return fallbackText(source.Title, fallbackText(source.RelativePath, fallbackText(source.CanonicalURI, source.URI)))
}

func suggestionMatchesQuery(value, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(value)), query)
}

func compactSuggestionExamples(values ...string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, value)
	}
	return result
}

func domainSuggestionsFromSources(sources []Source, query string, limit int) []KnowledgeSuggestion {
	counts := make(map[string]int)
	examples := make(map[string][]string)
	for _, source := range sources {
		domain := sourceFacetDomain(source)
		if domain == "" || domain == "local" || !suggestionMatchesQuery(domain, query) {
			continue
		}
		counts[domain]++
		if len(examples[domain]) < 3 {
			examples[domain] = append(examples[domain], sourceSuggestionLabel(source))
		}
	}
	items := make([]KnowledgeSuggestion, 0, len(counts))
	for domain, count := range counts {
		items = append(items, KnowledgeSuggestion{Label: domain, Kind: "domain", Count: count, Domain: domain, Examples: examples[domain]})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Label < items[j].Label
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func sourceKindSuggestionsFromSources(sources []Source, query string, limit int) []KnowledgeSuggestion {
	counts := make(map[string]int)
	for _, source := range sources {
		kind := strings.TrimSpace(source.Kind)
		if kind == "" || !suggestionMatchesQuery(kind, query) {
			continue
		}
		counts[kind]++
	}
	items := make([]KnowledgeSuggestion, 0, len(counts))
	for kind, count := range counts {
		items = append(items, KnowledgeSuggestion{Label: kind, Kind: "source_kind", Count: count, SourceKind: kind})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Label < items[j].Label
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func labelSuggestionsFromSources(sources []Source, query string, limit int) []KnowledgeSuggestion {
	counts := make(map[string]int)
	examples := make(map[string][]string)
	for _, source := range sources {
		for _, label := range source.Labels {
			label = strings.TrimSpace(label)
			if label == "" || !suggestionMatchesQuery(label, query) {
				continue
			}
			counts[label]++
			if len(examples[label]) < 3 {
				examples[label] = append(examples[label], sourceSuggestionLabel(source))
			}
		}
	}
	items := make([]KnowledgeSuggestion, 0, len(counts))
	for label, count := range counts {
		items = append(items, KnowledgeSuggestion{Label: label, Kind: "label", Count: count, SourceLabel: label, Examples: examples[label]})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Label < items[j].Label
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func entityMatches(value, entity string) bool {
	value = strings.ToLower(cleanFactPart(value))
	entity = strings.ToLower(cleanFactPart(entity))
	return value != "" && entity != "" && (value == entity || strings.Contains(value, entity))
}

func addRelatedProfileFact(counts map[string]int, predicates map[string]map[string]struct{}, examples map[string]map[string]struct{}, label, predicate, example string) {
	label = cleanFactPart(label)
	if label == "" {
		return
	}
	counts[label]++
	addProfileSet(predicates, label, predicate)
	addProfileSet(examples, label, example)
}

func addProfileSet(values map[string]map[string]struct{}, label, value string) {
	if values == nil {
		return
	}
	label = cleanFactPart(label)
	value = cleanFactPart(value)
	if label == "" || value == "" {
		return
	}
	if values[label] == nil {
		values[label] = make(map[string]struct{})
	}
	values[label][value] = struct{}{}
}

func relatedExample(subject, object string) string {
	subject = cleanFactPart(subject)
	object = cleanFactPart(object)
	if subject == "" {
		return object
	}
	if object == "" {
		return subject
	}
	return subject + " -> " + object
}

func profileItemsFromCounts(counts map[string]int, predicates map[string]map[string]struct{}, examples map[string]map[string]struct{}, kind string, limit int) []FactIndexItem {
	items := make([]FactIndexItem, 0, len(counts))
	for label, count := range counts {
		item := FactIndexItem{
			Label: label,
			Kind:  kind,
			Count: count,
		}
		item.Predicates = sortedSetValues(predicates[label], 8)
		item.Examples = sortedSetValues(examples[label], 8)
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return strings.ToLower(items[i].Label) < strings.ToLower(items[j].Label)
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func sortedSetValues(values map[string]struct{}, limit int) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, 0, len(values))
	for value := range values {
		value = cleanFactPart(value)
		if value != "" {
			result = append(result, value)
		}
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i]) < strings.ToLower(result[j]) })
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result
}

func scoreSearchResult(result SearchResult, opts SearchOptions, base float64) float64 {
	score := base
	if score < 0 {
		score = 0
	}
	if result.Source.SourceTrust > 0 {
		score += result.Source.SourceTrust * 0.12
	}
	if opts.ProjectPath != "" && result.Source.ProjectPath == opts.ProjectPath {
		score += 0.15
	}
	terms := searchContextTerms(opts)
	if len(terms) > 0 {
		haystack := strings.ToLower(strings.Join([]string{
			result.Source.Title,
			result.Source.TopicHint,
			result.Source.RelativePath,
			result.CardTitle,
			result.NodeTitle,
			result.Claim,
			result.Summary,
			result.Subject,
			result.Predicate,
			result.Object,
			result.Snippet,
		}, "\n"))
		matches := 0
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				matches++
			}
		}
		if matches > 0 {
			score += 0.22 * float64(matches)
		}
	}
	return score
}

func searchContextTerms(opts SearchOptions) []string {
	values := make([]string, 0, 8+len(opts.ContextTerms))
	values = append(values, opts.TopicHint)
	values = append(values, opts.ContextTerms...)
	terms := make([]string, 0, len(values))
	seen := make(map[string]struct{})
	for _, value := range values {
		for _, term := range topicSplitter.Split(value, -1) {
			term = strings.ToLower(strings.TrimSpace(term))
			if len([]rune(term)) < 2 {
				continue
			}
			if _, ok := seen[term]; ok {
				continue
			}
			seen[term] = struct{}{}
			terms = append(terms, term)
			if len(terms) >= 12 {
				return terms
			}
		}
	}
	return terms
}

var searchTypePriority = map[string]int{"table_row": 0, "card": 1, "fact": 2, "node": 3}

func searchResultLess(a, b SearchResult) bool {
	pi, ok := searchTypePriority[a.ResultType]
	if !ok {
		pi = 9
	}
	pj, ok := searchTypePriority[b.ResultType]
	if !ok {
		pj = 9
	}
	if scoreDelta := a.Score - b.Score; scoreDelta > 0.35 || scoreDelta < -0.35 {
		return a.Score > b.Score
	}
	if pi != pj {
		return pi < pj
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.Citation < b.Citation
}

func sortSearchResults(results []SearchResult) {
	sort.SliceStable(results, func(i, j int) bool {
		return searchResultLess(results[i], results[j])
	})
}

func citationFromResult(result SearchResult) Citation {
	return Citation{
		Label:        formatResultCitation(result),
		SourceID:     result.Source.ID,
		SourceTitle:  result.Source.Title,
		SourceKind:   result.Source.Kind,
		URI:          fallbackText(result.Source.CanonicalURI, result.Source.URI),
		RelativePath: result.Source.RelativePath,
		ResultType:   result.ResultType,
		NodeID:       result.NodeID,
		CardID:       result.CardID,
		FactID:       result.FactID,
		Page:         result.Page,
		SheetName:    result.SheetName,
		RowRange:     result.RowRange,
		ColRange:     result.ColRange,
		Snippet:      result.Snippet,
		Score:        result.Score,
	}
}

func citationKey(citation Citation) string {
	return strings.Join([]string{citation.SourceID, citation.ResultType, citation.NodeID, citation.CardID, citation.FactID, citation.Label}, "\x00")
}

func formatResultCitation(result SearchResult) string {
	parts := []string{sourceCitationLabel(result.Source)}
	if result.Page > 0 {
		parts = append(parts, fmt.Sprintf("page %d", result.Page))
	}
	if result.SheetName != "" {
		parts = append(parts, "sheet "+result.SheetName)
	}
	if result.RowRange != "" {
		parts = append(parts, "rows "+result.RowRange)
	}
	if result.RowIndex > 0 && result.RowRange == "" {
		parts = append(parts, fmt.Sprintf("row %d", result.RowIndex))
	}
	if result.ColRange != "" {
		parts = append(parts, "cols "+result.ColRange)
	}
	if len(parts) == 1 && result.NodeTitle != "" && result.NodeTitle != result.Source.Title {
		parts = append(parts, result.NodeTitle)
	}
	switch result.ResultType {
	case "table_row":
		if result.TableID != "" {
			parts = append(parts, "table row")
		}
	case "fact":
		fact := strings.TrimSpace(strings.Join(nonEmptyStrings(result.Subject, result.Predicate, result.Object), " "))
		if fact != "" {
			parts = append(parts, "fact: "+fact)
		}
	case "card":
		if result.CardTitle != "" && result.CardTitle != result.Source.Title && result.CardTitle != result.NodeTitle {
			parts = append(parts, "card: "+result.CardTitle)
		}
	}
	return strings.Join(parts, " | ")
}

func sourceCitationLabel(source Source) string {
	if source.Kind == SourceKindImage {
		return FormatImageSourceLabel(SearchResult{Source: source})
	}
	for _, candidate := range []string{source.Title, source.RelativePath, source.CanonicalURI, source.URI, source.ID} {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" {
			return candidate
		}
	}
	return "unknown source"
}
func appendSearchFilters(where []string, args []interface{}, sourceAlias string, opts SearchOptions) ([]string, []interface{}) {
	prefix := ""
	if sourceAlias != "" {
		prefix = sourceAlias + "."
	}
	tenantID := strings.TrimSpace(opts.TenantID)
	projectPath := strings.TrimSpace(opts.ProjectPath)
	if tenantID != "" {
		where = append(where, prefix+"tenant_id = ?")
		args = append(args, tenantID)
	}
	where, args = appendSourceOwnershipFilters(where, args, sourceAlias, ownerScopeFromSearch(opts), opts.SearchScope, projectPath)
	kinds := normalizeSearchStrings(opts.SourceKinds)
	if len(kinds) == 1 {
		where = append(where, prefix+"kind = ?")
		args = append(args, kinds[0])
	} else if len(kinds) > 1 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(kinds)), ",")
		where = append(where, prefix+"kind IN ("+placeholders+")")
		for _, kind := range kinds {
			args = append(args, kind)
		}
	}
	sourceIDs := normalizeSearchIDs(append(append([]string{}, opts.SourceIDs...), opts.SourceID))
	if len(sourceIDs) == 1 {
		where = append(where, prefix+"id = ?")
		args = append(args, sourceIDs[0])
	} else if len(sourceIDs) > 1 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(sourceIDs)), ",")
		where = append(where, prefix+"id IN ("+placeholders+")")
		for _, sourceID := range sourceIDs {
			args = append(args, sourceID)
		}
	}
	labels := normalizeSourceLabels(opts.Labels)
	sourceIDExpr := prefix + "id"
	if sourceAlias == "" {
		sourceIDExpr = "knowledge_sources.id"
	}
	for _, label := range labels {
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = "+sourceIDExpr+" AND sl.label = ?)")
		args = append(args, label)
	}
	for _, collectionID := range normalizeSearchIDs(opts.CollectionIDs) {
		where = append(where, "EXISTS (SELECT 1 FROM knowledge_collection_members kcm WHERE kcm.source_id = "+sourceIDExpr+" AND kcm.collection_id = ?)")
		args = append(args, collectionID)
	}
	where, args = appendSourceDomainFilter(where, args, sourceAlias, opts.Domain)
	if !opts.IncludeDisabled {
		where = append(where, prefix+"status <> ?")
		args = append(args, StatusDisabled)
	}
	return where, args
}

func appendSourceDomainFilter(where []string, args []interface{}, sourceAlias string, rawDomain string) ([]string, []interface{}) {
	domain := normalizeURLPolicyDomain(rawDomain)
	if domain == "" {
		return where, args
	}
	prefix := ""
	if sourceAlias != "" {
		prefix = sourceAlias + "."
	}
	where = append(where, "(LOWER(COALESCE("+prefix+"site_name, '')) = ? OR LOWER(COALESCE("+prefix+"site_name, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) IN (?, ?) OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"canonical_uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) IN (?, ?) OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ? OR LOWER(COALESCE("+prefix+"uri, '')) LIKE ?)")
	args = append(args,
		domain, "%."+domain,
		"http://"+domain, "https://"+domain,
		"http://"+domain+"/%", "https://"+domain+"/%",
		"http://%."+domain, "https://%."+domain,
		"http://%."+domain+"/%", "https://%."+domain+"/%",
		"http://"+domain, "https://"+domain,
		"http://"+domain+"/%", "https://"+domain+"/%",
		"http://%."+domain, "https://%."+domain,
		"http://%."+domain+"/%", "https://%."+domain+"/%",
	)
	return where, args
}

func validateSearchResultTypes(input []string) error {
	for _, value := range input {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "", "card", "cards", "knowledge_card", "fact", "facts", "knowledge_fact",
			"node", "nodes", "document_node", "source_node", "table_row", "table_rows", "row", "rows", "spreadsheet_row":
		default:
			return fmt.Errorf("unknown knowledge result type %q", value)
		}
	}
	return nil
}

func normalizeSearchResultTypes(input []string) map[string]struct{} {
	result := make(map[string]struct{})
	for _, value := range input {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "card", "cards", "knowledge_card":
			result["card"] = struct{}{}
		case "fact", "facts", "knowledge_fact":
			result["fact"] = struct{}{}
		case "node", "nodes", "document_node", "source_node":
			result["node"] = struct{}{}
		case "table_row", "table_rows", "row", "rows", "spreadsheet_row":
			result["table_row"] = struct{}{}
		}
	}
	return result
}

func wantsSearchType(types map[string]struct{}, typ string) bool {
	if len(types) == 0 {
		return true
	}
	_, ok := types[typ]
	return ok
}

func normalizeSearchStrings(input []string) []string {
	seen := make(map[string]struct{})
	result := make([]string, 0, len(input))
	for _, value := range input {
		for _, part := range strings.FieldsFunc(value, isKnowledgeListSeparator) {
			part = strings.ToLower(strings.TrimSpace(part))
			if part == "" {
				continue
			}
			if _, ok := seen[part]; ok {
				continue
			}
			seen[part] = struct{}{}
			result = append(result, part)
		}
	}
	return result
}

func normalizeSearchIDs(input []string) []string {
	seen := make(map[string]struct{})
	result := make([]string, 0, len(input))
	for _, value := range input {
		for _, part := range strings.FieldsFunc(value, isKnowledgeListSeparator) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if _, ok := seen[part]; ok {
				continue
			}
			seen[part] = struct{}{}
			result = append(result, part)
		}
	}
	return result
}
func isKnowledgeListSeparator(r rune) bool {
	return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == '\uFF0C' || r == '\uFF1B' || r == '\u3001'
}

func (s *SQLiteStore) Stats(ctx context.Context) (Stats, error) {
	var stats Stats
	queries := []struct {
		q   string
		dst *int
	}{
		{`SELECT COUNT(*) FROM knowledge_sources`, &stats.Sources},
		{`SELECT COUNT(*) FROM document_nodes`, &stats.DocumentNodes},
		{`SELECT COUNT(*) FROM knowledge_cards`, &stats.Cards},
		{`SELECT COUNT(*) FROM knowledge_facts`, &stats.Facts},
		{`SELECT COUNT(*) FROM knowledge_source_links`, &stats.SourceLinks},
		{`SELECT COUNT(*) FROM knowledge_source_link_events`, &stats.SourceLinkEvents},
		{`SELECT COUNT(*) FROM knowledge_import_batches`, &stats.Batches},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = s.id)`, &stats.SourcesWithoutNodes},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM knowledge_cards c WHERE c.source_id = s.id)`, &stats.SourcesWithoutCards},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM knowledge_facts f WHERE f.source_id = s.id)`, &stats.SourcesWithoutFacts},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('parsed', 'distilled', 'stale') AND EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = s.id) AND NOT EXISTS (SELECT 1 FROM knowledge_cards c WHERE c.source_id = s.id)`, &stats.SourcesRebuildCards},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('distilled', 'stale') AND EXISTS (SELECT 1 FROM document_nodes n WHERE n.source_id = s.id) AND NOT EXISTS (SELECT 1 FROM knowledge_facts f WHERE f.source_id = s.id)`, &stats.SourcesRebuildFacts},
		{`SELECT COUNT(*) FROM knowledge_sources s WHERE s.status IN ('parsed', 'distilled', 'stale') AND NOT EXISTS (SELECT 1 FROM knowledge_source_links l WHERE l.source_id = s.id)`, &stats.SourcesWithoutLinks},
	}
	for _, item := range queries {
		if err := s.db.QueryRowContext(ctx, item.q).Scan(item.dst); err != nil {
			return Stats{}, err
		}
	}
	var err error
	if stats.SourcesByKind, err = s.countBy(ctx, `SELECT COALESCE(kind, ''), COUNT(*) FROM knowledge_sources GROUP BY kind`); err != nil {
		return Stats{}, err
	}
	if stats.SourcesByStatus, err = s.countBy(ctx, `SELECT COALESCE(status, ''), COUNT(*) FROM knowledge_sources GROUP BY status`); err != nil {
		return Stats{}, err
	}
	if stats.SourcesByDomain, err = s.countBy(ctx, `SELECT LOWER(COALESCE(site_name, '')), COUNT(*) FROM knowledge_sources WHERE COALESCE(site_name, '') <> '' GROUP BY LOWER(site_name)`); err != nil {
		return Stats{}, err
	}
	if stats.SourcesByLabel, err = s.countBy(ctx, `SELECT label, COUNT(DISTINCT source_id) FROM knowledge_source_labels GROUP BY label`); err != nil {
		return Stats{}, err
	}
	if stats.LinkEventsByAction, err = s.countBy(ctx, `SELECT COALESCE(action, ''), COUNT(*) FROM knowledge_source_link_events GROUP BY action`); err != nil {
		return Stats{}, err
	}
	if stats.BatchesByStatus, err = s.countBy(ctx, `SELECT COALESCE(status, ''), COUNT(*) FROM knowledge_import_batches GROUP BY status`); err != nil {
		return Stats{}, err
	}
	if stats.ImportItemsByStatus, err = s.countBy(ctx, `SELECT COALESCE(status, ''), COUNT(*) FROM knowledge_import_items GROUP BY status`); err != nil {
		return Stats{}, err
	}
	if stats.Languages, err = s.countNodeMetadataField(ctx, "language"); err != nil {
		return Stats{}, err
	}
	if stats.Scripts, err = s.countNodeMetadataField(ctx, "script"); err != nil {
		return Stats{}, err
	}
	stats.VectorIndex = s.VectorIndexStats()
	return stats, nil
}

func (s *SQLiteStore) countNodeMetadataField(ctx context.Context, field string) (map[string]int, error) {
	col := ""
	switch field {
	case "language":
		col = "language"
	case "script":
		col = "script"
	default:
		return nil, fmt.Errorf("unsupported node metadata count field %q", field)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(NULLIF(`+col+`, ''), 'und'), COUNT(*) FROM document_nodes GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]int)
	for rows.Next() {
		var key string
		var count int
		if err := rows.Scan(&key, &count); err != nil {
			return nil, err
		}
		result[key] = count
	}
	return result, rows.Err()
}

func (s *SQLiteStore) countBy(ctx context.Context, q string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]int)
	for rows.Next() {
		var key string
		var count int
		if err := rows.Scan(&key, &count); err != nil {
			return nil, err
		}
		key = strings.TrimSpace(key)
		if key == "" {
			key = "unknown"
		}
		result[key] = count
	}
	return result, rows.Err()
}

func (s *SQLiteStore) KnownContentHashes(ctx context.Context, req DirectoryImportRequest) (map[string]struct{}, error) {
	where := []string{"content_hash <> ''"}
	args := make([]interface{}, 0)
	if req.TenantID != "" {
		where = append(where, "tenant_id = ?")
		args = append(args, req.TenantID)
	}
	ownerID := s.ownerForExistingSourceLookup(req.OwnerID)
	if clause, ownerArgs := contentHashOwnerFilter(ownerID); clause != "" {
		where = append(where, clause)
		args = append(args, ownerArgs...)
	}
	if clause, projectArgs := contentHashProjectFilter(ownerID, req.ProjectPath, req.SaveScope); clause != "" {
		where = append(where, clause)
		args = append(args, projectArgs...)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT content_hash FROM knowledge_sources WHERE `+strings.Join(where, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]struct{})
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		if hash != "" {
			result[hash] = struct{}{}
		}
	}
	return result, rows.Err()
}

func (s *SQLiteStore) ScanDirectory(ctx context.Context, req DirectoryImportRequest) (DirectoryImportResult, error) {
	req = NormalizeDirectoryImportRequest(req)
	// Hash files first, then look up only those hashes (avoids loading entire KB hash set).
	result, items, err := ScanDirectoryProgress(ctx, req, nil, s.currentScanProgressCallback())
	if err != nil {
		return result, err
	}
	result, _, err = s.markExistingContentDuplicates(ctx, req, result, items)
	return result, err
}

func (s *SQLiteStore) ListImportBatches(ctx context.Context, limit int) ([]ImportBatch, error) {
	page, err := s.ListImportBatchesPage(ctx, ListImportBatchesOptions{Limit: limit})
	if err != nil {
		return nil, err
	}
	return page.Batches, nil
}

func (s *SQLiteStore) ListImportBatchesPage(ctx context.Context, opts ListImportBatchesOptions) (ImportBatchPage, error) {
	if opts.Limit <= 0 || opts.Limit > 200 {
		opts.Limit = 50
	}
	if opts.Offset < 0 {
		opts.Offset = 0
	}
	where := make([]string, 0, 2)
	args := make([]any, 0, 4)
	if strings.TrimSpace(opts.TenantID) != "" {
		where = append(where, "tenant_id = ?")
		args = append(args, strings.TrimSpace(opts.TenantID))
	}
	if strings.TrimSpace(opts.OwnerID) != "" {
		where = append(where, "owner_id = ?")
		args = append(args, strings.TrimSpace(opts.OwnerID))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_import_batches`+whereSQL, args...).Scan(&total); err != nil {
		return ImportBatchPage{}, err
	}
	queryArgs := append(append([]any{}, args...), opts.Limit, opts.Offset)
	rows, err := s.db.QueryContext(ctx, `SELECT id, root_path, owner_id, tenant_id, project_path, topic_hint, recursive, include_exts_json, exclude_globs_json, max_file_bytes,
		status, total_files, queued_files, imported_files, skipped_files, failed_files, created_at, updated_at
		FROM knowledge_import_batches`+whereSQL+` ORDER BY updated_at DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return ImportBatchPage{}, err
	}
	defer rows.Close()
	batches := make([]ImportBatch, 0)
	for rows.Next() {
		batch, err := scanImportBatch(rows)
		if err != nil {
			return ImportBatchPage{}, err
		}
		batches = append(batches, batch)
	}
	if err := rows.Err(); err != nil {
		return ImportBatchPage{}, err
	}
	return ImportBatchPage{Batches: batches, Total: total, Limit: opts.Limit, Offset: opts.Offset}, nil
}

func (s *SQLiteStore) GetImportBatch(ctx context.Context, batchID string) (ImportBatch, error) {
	batchID = strings.TrimSpace(batchID)
	if batchID == "" {
		return ImportBatch{}, fmt.Errorf("batch id is required")
	}
	return scanImportBatch(s.db.QueryRowContext(ctx, `SELECT id, root_path, owner_id, tenant_id, project_path, topic_hint, recursive, include_exts_json, exclude_globs_json, max_file_bytes,
		status, total_files, queued_files, imported_files, skipped_files, failed_files, created_at, updated_at
		FROM knowledge_import_batches WHERE id = ?`, batchID))
}

func (s *SQLiteStore) ListImportItems(ctx context.Context, batchID string, limit int) ([]ImportItem, error) {
	batchID = strings.TrimSpace(batchID)
	if batchID == "" {
		return nil, fmt.Errorf("batch id is required")
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, batch_id, COALESCE(source_id, ''), file_path, relative_path, file_hash, file_size, kind, status, error_message, created_at, updated_at
		FROM knowledge_import_items WHERE batch_id = ? ORDER BY updated_at DESC LIMIT ?`, batchID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ImportItem, 0)
	for rows.Next() {
		item, err := scanImportItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *SQLiteStore) RetryImportBatch(ctx context.Context, req ImportRetryRequest) (DirectoryImportResult, error) {
	req.BatchID = strings.TrimSpace(req.BatchID)
	if req.BatchID == "" {
		return DirectoryImportResult{}, fmt.Errorf("batch id is required")
	}
	batch, err := s.GetImportBatch(ctx, req.BatchID)
	if err != nil {
		return DirectoryImportResult{}, err
	}
	items, err := s.listImportItemsUnbounded(ctx, batch.ID)
	if err != nil {
		return DirectoryImportResult{}, err
	}
	selected := retryImportFilePaths(items, req)
	if len(selected) == 0 {
		return DirectoryImportResult{
			Status:   ImportStatusCompleted,
			RootPath: batch.RootPath,
			Warnings: []string{
				"no retryable import items matched the request",
			},
		}, nil
	}
	importReq := DirectoryImportRequest{
		RootPath:         batch.RootPath,
		OwnerID:          batch.OwnerID,
		TenantID:         batch.TenantID,
		ProjectPath:      batch.ProjectPath,
		TopicHint:        firstNonEmpty(strings.TrimSpace(req.TopicHint), batch.TopicHint),
		DistillMode:      req.DistillMode,
		SaveScope:        SaveScopeProject,
		Recursive:        batch.Recursive,
		IncludeExts:      batch.IncludeExts,
		ExcludeGlobs:     batch.ExcludeGlobs,
		MaxFileBytes:     batch.MaxFileBytes,
		OfficeReadConfig: agent.CloneOfficeReadConfigPtr(req.OfficeReadConfig),
	}
	if len(req.IncludeExts) > 0 {
		importReq.IncludeExts = req.IncludeExts
	}
	if req.MaxFileBytes > 0 {
		importReq.MaxFileBytes = req.MaxFileBytes
	}
	importReq = NormalizeDirectoryImportRequest(importReq)
	// Empty existingHashes: within-batch dedupe only; then targeted DB lookup.
	result, scanned, err := ScanFiles(ctx, importReq, selected, map[string]struct{}{})
	if err != nil {
		return result, err
	}
	result, scanned, err = s.markExistingContentDuplicates(ctx, importReq, result, scanned)
	if err != nil {
		return result, err
	}
	result.Warnings = append(result.Warnings, "retry_from_batch:"+batch.ID)
	return s.importScannedItems(ctx, importReq, result, scanned)
}

func (s *SQLiteStore) listImportItemsUnbounded(ctx context.Context, batchID string) ([]ImportItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, batch_id, COALESCE(source_id, ''), file_path, relative_path, file_hash, file_size, kind, status, error_message, created_at, updated_at
		FROM knowledge_import_items WHERE batch_id = ? ORDER BY updated_at DESC`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ImportItem, 0)
	for rows.Next() {
		item, err := scanImportItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func retryImportFilePaths(items []ImportItem, req ImportRetryRequest) []string {
	itemIDs := make(map[string]struct{})
	for _, id := range req.ItemIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			itemIDs[id] = struct{}{}
		}
	}
	statuses := make(map[string]struct{})
	for _, status := range req.Statuses {
		status = strings.TrimSpace(status)
		if status != "" {
			statuses[status] = struct{}{}
		}
	}
	if len(statuses) == 0 {
		statuses[ItemStatusFailed] = struct{}{}
		if req.IncludeSkipped {
			statuses[ItemStatusSkippedType] = struct{}{}
			statuses[ItemStatusSkippedTooLarge] = struct{}{}
			statuses[ItemStatusSkippedDuplicate] = struct{}{}
		}
	}
	seen := make(map[string]struct{})
	filePaths := make([]string, 0)
	for _, item := range items {
		if len(itemIDs) > 0 {
			if _, ok := itemIDs[item.ID]; !ok {
				continue
			}
		} else if _, ok := statuses[item.Status]; !ok {
			continue
		}
		path := strings.TrimSpace(item.FilePath)
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		filePaths = append(filePaths, path)
	}
	return filePaths
}

func (s *SQLiteStore) ScanFiles(ctx context.Context, req DirectoryImportRequest, filePaths []string) (DirectoryImportResult, error) {
	if len(req.IncludeExts) == 0 {
		req.IncludeExts = append(append([]string(nil), DefaultIncludeExts...), ImageIncludeExts...)
	}
	req = NormalizeDirectoryImportRequest(req)
	result, items, err := ScanFilesProgress(ctx, req, filePaths, nil, s.currentScanProgressCallback())
	if err != nil {
		return result, err
	}
	result, _, err = s.markExistingContentDuplicates(ctx, req, result, items)
	return result, err
}

func (s *SQLiteStore) ImportDirectory(ctx context.Context, req DirectoryImportRequest) (DirectoryImportResult, error) {
	req = NormalizeDirectoryImportRequest(req)
	if err := rejectSaveScopeSession(req.SaveScope); err != nil {
		return DirectoryImportResult{}, err
	}
	// Targeted DB hash lookup after scanning — do not load all content hashes.
	result, items, err := ScanDirectoryProgress(ctx, req, nil, s.currentScanProgressCallback())
	if err != nil {
		return result, err
	}
	result, items, err = s.markExistingContentDuplicates(ctx, req, result, items)
	if err != nil {
		return result, err
	}
	return s.importScannedItems(ctx, req, result, items)
}

func (s *SQLiteStore) ImportFiles(ctx context.Context, req DirectoryImportRequest, filePaths []string) (DirectoryImportResult, error) {
	if len(req.IncludeExts) == 0 {
		req.IncludeExts = append(append([]string(nil), DefaultIncludeExts...), ImageIncludeExts...)
	}
	req = NormalizeDirectoryImportRequest(req)
	if err := rejectSaveScopeSession(req.SaveScope); err != nil {
		return DirectoryImportResult{}, err
	}
	result, items, err := ScanFilesProgress(ctx, req, filePaths, nil, s.currentScanProgressCallback())
	if err != nil {
		return result, err
	}
	result, items, err = s.markExistingContentDuplicates(ctx, req, result, items)
	if err != nil {
		return result, err
	}
	return s.importScannedItems(ctx, req, result, items)
}

// markExistingContentDuplicates looks up only hashes from the current scan batch
// instead of SELECT-ing every content_hash in the knowledge base.
func (s *SQLiteStore) markExistingContentDuplicates(ctx context.Context, req DirectoryImportRequest, result DirectoryImportResult, items []ImportItem) (DirectoryImportResult, []ImportItem, error) {
	hashes := make([]string, 0, len(items))
	for _, item := range items {
		if item.Status == ItemStatusQueued && item.FileHash != "" {
			hashes = append(hashes, item.FileHash)
		}
	}
	if len(hashes) == 0 {
		return result, items, nil
	}
	existing, err := s.lookupContentHashes(ctx, req, hashes)
	if err != nil {
		return result, items, err
	}
	if len(existing) == 0 {
		return result, items, nil
	}
	if err := s.adoptUnownedHashSources(ctx, s.ownerForExistingSourceLookup(req.OwnerID), existing); err != nil {
		return result, items, err
	}
	blocked, localUpdate, err := s.pathsBlockingHashSkip(ctx, req, items, existing)
	if err != nil {
		return result, items, err
	}
	if err := s.addCrossProjectHashMembership(ctx, s.ownerForExistingSourceLookup(req.OwnerID), req, hashesToLink(items, existing, blocked, localUpdate)); err != nil {
		return result, items, err
	}
	result, items = requeueBlockedHashSkips(result, items, blocked)
	result, items = applyExistingHashSkips(result, items, existing, blocked, localUpdate)
	return result, items, nil
}

// pathsBlockingHashSkip reports files this project already stores at the same
// path with different bytes. A project membership counts as well as the
// project_path column. localUpdate maps an incoming hash to that local source
// id. A same-batch copy of the new bytes skips onto this id, and the hash is
// not attached to another project's source.
func (s *SQLiteStore) pathsBlockingHashSkip(ctx context.Context, req DirectoryImportRequest, items []ImportItem, existing map[string]string) (map[string]struct{}, map[string]string, error) {
	blocked := map[string]struct{}{}
	localUpdate := map[string]string{}
	if len(existing) == 0 {
		return blocked, localUpdate, nil
	}
	ownerSQL, ownerArgs := sourceOwnerMatchSQL(s.ownerForExistingSourceLookup(req.OwnerID))
	byKind := map[string][]ImportItem{}
	for _, item := range items {
		if strings.TrimSpace(item.FilePath) == "" || item.FileHash == "" {
			continue
		}
		if item.Status != ItemStatusQueued && item.Status != ItemStatusSkippedDuplicate {
			continue
		}
		if strings.TrimSpace(existing[item.FileHash]) == "" {
			continue
		}
		byKind[item.Kind] = append(byKind[item.Kind], item)
	}
	const batch = 80
	projectPath := strings.TrimSpace(req.ProjectPath)
	projectSQL, projectArgs := projectPathMatchSQL(projectPath)
	type storedPathHash struct {
		id, hash, project string
	}
	for kind, group := range byKind {
		for start := 0; start < len(group); start += batch {
			end := start + batch
			if end > len(group) {
				end = len(group)
			}
			chunk := group[start:end]
			args := make([]any, 0, len(ownerArgs)+len(projectArgs)+len(chunk)+2)
			args = append(args, kind)
			args = append(args, ownerArgs...)
			args = append(args, req.TenantID)
			args = append(args, projectArgs...)
			for _, item := range chunk {
				args = append(args, item.FilePath)
			}
			rows, err := s.db.QueryContext(ctx, `SELECT id, uri, COALESCE(content_hash, ''), COALESCE(project_path, '') FROM knowledge_sources
				WHERE kind = ? AND `+ownerSQL+` AND COALESCE(tenant_id, '') = ? AND `+projectSQL+`
				AND uri IN (`+placeholders(len(chunk))+`)`, args...)
			if err != nil {
				return nil, nil, err
			}
			found := map[string]storedPathHash{}
			for rows.Next() {
				var id, uri, hash, project string
				if err := rows.Scan(&id, &uri, &hash, &project); err != nil {
					_ = rows.Close()
					return nil, nil, err
				}
				hit := storedPathHash{id: strings.TrimSpace(id), hash: strings.TrimSpace(hash), project: strings.TrimSpace(project)}
				if hit.id == "" {
					continue
				}
				current, ok := found[uri]
				if !ok || projectMatchRank(hit.project, projectPath) < projectMatchRank(current.project, projectPath) {
					found[uri] = hit
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, nil, err
			}
			for _, item := range chunk {
				hit, ok := found[item.FilePath]
				if !ok || hit.hash == item.FileHash {
					continue
				}
				blocked[item.FilePath] = struct{}{}
				if localUpdate[item.FileHash] == "" {
					localUpdate[item.FileHash] = hit.id
				}
			}
		}
	}
	return blocked, localUpdate, nil
}

func hashesToLink(items []ImportItem, existing map[string]string, blocked map[string]struct{}, localUpdate map[string]string) map[string]string {
	link := make(map[string]string)
	for _, item := range items {
		if _, ok := blocked[item.FilePath]; ok {
			continue
		}
		if item.Status != ItemStatusQueued && item.Status != ItemStatusSkippedDuplicate {
			continue
		}
		// This batch will update a local source to this hash. Do not also
		// attach another project's copy.
		if strings.TrimSpace(localUpdate[item.FileHash]) != "" {
			continue
		}
		id := strings.TrimSpace(existing[item.FileHash])
		if id == "" {
			continue
		}
		link[item.FileHash] = id
	}
	return link
}

// lastItemProgressFields maps a finished ImportItem into frontend log fields.
// Empty path means the item is not a completed per-file event (e.g. initial progress).
func lastItemProgressFields(item ImportItem) (path, status, reason string) {
	path = item.RelativePath
	if path == "" {
		path = item.FilePath
	}
	if path == "" || item.Status == "" || item.Status == ItemStatusQueued {
		return "", "", ""
	}
	switch item.Status {
	case ItemStatusImported:
		status = "imported"
	case ItemStatusFailed:
		status = "failed"
	default:
		// skipped_* and other non-queued terminal statuses
		status = "skipped"
	}
	return path, status, item.ErrorMessage
}

func (s *SQLiteStore) importScannedItems(ctx context.Context, req DirectoryImportRequest, result DirectoryImportResult, items []ImportItem) (out DirectoryImportResult, err error) {
	batchID := NewID("kbatch")
	result.BatchID = batchID
	result.Status = ImportStatusRunning

	now := time.Now().UTC()
	batch := ImportBatch{
		ID:           batchID,
		RootPath:     result.RootPath,
		OwnerID:      req.OwnerID,
		TenantID:     req.TenantID,
		ProjectPath:  req.ProjectPath,
		TopicHint:    req.TopicHint,
		Recursive:    req.Recursive,
		IncludeExts:  req.IncludeExts,
		ExcludeGlobs: req.ExcludeGlobs,
		MaxFileBytes: req.MaxFileBytes,
		Status:       ImportStatusRunning,
		TotalFiles:   result.TotalFiles,
		QueuedFiles:  result.QueuedFiles,
		Skipped:      result.SkippedFiles,
		Failed:       result.FailedFiles,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	imported := 0
	failed := result.FailedFiles
	processed := 0
	// durable* is the last successful commit. The open transaction is rolled
	// back when this function returns an error, so a partial import must report
	// the committed counts rather than the in-flight ones.
	durableImported := 0
	durableFailed := result.FailedFiles
	durableProcessed := 0
	var failedItems []ImportFailedItem
	var durableFailedItems []ImportFailedItem
	const maxFailedItems = 20

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	// Embedded image files are written before their nodes can be inserted: image
	// decoding and optional descriptions must not hold a SQLite write lock. Keep
	// their opaque IDs until the transaction that inserts their nodes commits, so
	// a later failure cannot leave assets that no committed node can reference.
	committed := false
	provisionalImageAssetIDs := make([]string, 0)
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
			tx = nil
		}
		if committed {
			return
		}
		s.deleteProvisionalEmbeddedImageAssets(provisionalImageAssetIDs)
		result.ImportedFiles = durableImported
		result.FailedFiles = durableFailed
		result.ProcessedFiles = durableProcessed
		if len(durableFailedItems) > 0 {
			result.FailedItems = append([]ImportFailedItem(nil), durableFailedItems...)
		}
		result.Status = ImportStatusFailed
		out = result
		// Per-file commits can leave the batch row running when a later file
		// returns. Mark that row failed, with the committed counts, once this
		// connection is free.
		if s != nil && s.db != nil {
			_, _ = s.db.ExecContext(context.Background(), `UPDATE knowledge_import_batches
				SET status = ?, imported_files = ?, failed_files = ?, updated_at = ?
				WHERE id = ? AND status = ?`,
				ImportStatusFailed, durableImported, durableFailed, formatTime(time.Now().UTC()), batchID, ImportStatusRunning)
		}
	}()
	if err := insertBatch(ctx, tx, batch); err != nil {
		return result, err
	}

	importedSourceIDs := make([]string, 0)
	supersededAssets := make(map[string][]string)
	replacementPending := false
	// release commits the open chunk and leaves the store connection free.
	// Parse, OCR, image decode, and LLM distillation run in that gap.
	// nodesCommitted drops provisional image IDs whose nodes this commit made
	// durable. Superseded assets are deleted only after commit, while no
	// transaction holds the single store connection. ensure begins the next
	// transaction immediately before the next SQL statement.
	release := func(nodesCommitted bool) error {
		if tx == nil {
			return nil
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		tx = nil
		durableImported = imported
		durableFailed = failed
		durableProcessed = processed
		durableFailedItems = append([]ImportFailedItem(nil), failedItems...)
		if nodesCommitted {
			provisionalImageAssetIDs = nil
		}
		if replacementPending {
			for sourceID, oldAssetIDs := range supersededAssets {
				s.deleteSupersededImageAssets(ctx, sourceID, oldAssetIDs)
			}
			supersededAssets = make(map[string][]string)
			replacementPending = false
		}
		return nil
	}
	ensure := func() error {
		if tx != nil {
			return nil
		}
		next, beginErr := s.db.BeginTx(ctx, nil)
		if beginErr != nil {
			return beginErr
		}
		tx = next
		return nil
	}
	recordFailedItem := func(item ImportItem) {
		if len(failedItems) >= maxFailedItems {
			return
		}
		path := item.RelativePath
		if path == "" {
			path = item.FilePath
		}
		failedItems = append(failedItems, ImportFailedItem{
			FilePath: path,
			Error:    item.ErrorMessage,
		})
	}
	emitImportProgress := func(current ImportItem) {
		if s == nil || !s.hasImportProgressCallback() {
			return
		}
		snapshot := result
		snapshot.Status = ImportStatusRunning
		snapshot.ImportedFiles = imported
		snapshot.FailedFiles = failed
		snapshot.ProcessedFiles = processed
		snapshot.CurrentFile = current.RelativePath
		if snapshot.CurrentFile == "" {
			snapshot.CurrentFile = current.FilePath
		}
		// Clear step fields when file is fully processed
		snapshot.CurrentStep = ""
		snapshot.StepProgress = 0
		snapshot.TotalSteps = 0
		snapshot.CurrentStepNum = 0
		snapshot.Items = nil
		snapshot.FailedItems = failedItems
		// Fill last-item fields for per-file frontend log (path/status/reason).
		if path, status, reason := lastItemProgressFields(current); path != "" {
			snapshot.LastItemPath = path
			snapshot.LastItemStatus = status
			snapshot.LastItemReason = reason
		}
		s.emitImportProgress(snapshot)
	}
	emitStepProgress := func(current ImportItem, stepName string, stepNum, totalSteps int) {
		if s == nil || !s.hasImportProgressCallback() {
			return
		}
		snapshot := result
		snapshot.Status = ImportStatusRunning
		snapshot.ImportedFiles = imported
		snapshot.FailedFiles = failed
		snapshot.ProcessedFiles = processed
		snapshot.CurrentFile = current.RelativePath
		if snapshot.CurrentFile == "" {
			snapshot.CurrentFile = current.FilePath
		}
		snapshot.CurrentStep = stepName
		snapshot.CurrentStepNum = stepNum
		snapshot.TotalSteps = totalSteps
		snapshot.StepProgress = (stepNum - 1) * 100 / totalSteps // progress at start of step N = (N-1)/total
		snapshot.Items = nil
		s.emitImportProgress(snapshot)
	}
	markImportItemProcessed := func(index int, item ImportItem) {
		items[index] = item
		processed++
		emitImportProgress(item)
	}
	emitImportProgress(ImportItem{})
	// Warm CJK segmenter early for multi-file imports (used heavily by FTS prep).
	if result.QueuedFiles > 1 {
		bm25.PrewarmDict()
	}
	// Process documents before standalone images so Markdown/HTML image
	// references from the same batch can enrich standalone image descriptions.
	if hasQueuedStandaloneImage(items) {
		nonImages := make([]ImportItem, 0, len(items))
		images := make([]ImportItem, 0)
		for _, it := range items {
			if it.Status == ItemStatusQueued && it.Kind == SourceKindImage {
				images = append(images, it)
			} else {
				nonImages = append(nonImages, it)
			}
		}
		items = append(nonImages, images...)
	}
	imageRefsBuilt := false
	var imageRefMap map[string][]ImageReference

	for i := 0; i < len(items); {
		// Commit the previous file before the next one starts. Folder-watch
		// imports are one batch transaction per file, not one transaction for
		// the whole directory. Begin again only for this file's SQL.
		if err := release(true); err != nil {
			return result, err
		}
		if err := ensure(); err != nil {
			return result, err
		}
		item := items[i]
		var preParsedPDFNodes []DocumentNode
		var preParsedPDFErr error
		preParsedPDF := false
		var preParsedOffice *officeReadImportParse
		var preParsedOfficeErr error
		item.BatchID = batchID
		if item.Status != ItemStatusQueued {
			if item.Status == ItemStatusFailed {
				recordFailedItem(item)
			}
			if err := insertImportItem(ctx, tx, item); err != nil {
				return result, err
			}
			markImportItemProcessed(i, item)
			i++
			continue
		}

		// Parallel path for small markdown/text files: CPU prep on all cores,
		// then sequential SQLite writes with prepared statements.
		if canParallelLightImport(item.Kind, req) {
			end := i + 1
			for end < len(items) && end-i < importLightBatchMax {
				next := items[end]
				if next.Status != ItemStatusQueued || !canParallelLightImport(next.Kind, req) {
					break
				}
				end++
			}
			if err := s.importLightItemsBatch(
				ctx, &tx, req, batchID, items, i, end,
				&imported, &failed, &importedSourceIDs,
				recordFailedItem, markImportItemProcessed, emitStepProgress,
			); err != nil {
				return result, err
			}
			// Phase 3 left the batch's inserts open. Commit them before the
			// next file so the write lock does not span batches. The next
			// iteration begins its own transaction.
			if err := release(true); err != nil {
				return result, err
			}
			i = end
			continue
		}

		source := BuildSourceFromImport(req, batchID, item)
		replaceExisting := false
		replacementBound := false
		verifiedContentHash := ""
		var preparedSpreadsheet *spreadsheetPreparedImport
		// bindReplacement deletes the previous derived rows in the same
		// transaction that inserts the replacement. It runs after parse, OCR,
		// and image decoding, so that work does not hold the connection, and a
		// crash during it leaves the previous rows in place.
		// Spreadsheet replacement keeps table and column ids. Markdown and
		// plain text still delete every derived row.
		bindReplacement := func() error {
			if !replaceExisting || replacementBound {
				return nil
			}
			if err := ensure(); err != nil {
				return err
			}
			oldAssets, assetErr := imageAssetIDsForSourcesTx(ctx, tx, []string{source.ID})
			if assetErr != nil {
				return assetErr
			}
			if ids := oldAssets[source.ID]; len(ids) > 0 {
				supersededAssets[source.ID] = ids
			}
			if isSpreadsheetKind(source.Kind) && preparedSpreadsheet != nil {
				if err := alignSpreadsheetIdentity(ctx, tx, source.ID, preparedSpreadsheet); err != nil {
					return err
				}
			} else if err := deleteSourceDerivedRows(ctx, tx, source.ID); err != nil {
				return err
			}
			replacementPending = true
			replacementBound = true
			if err := s.insertSource(ctx, tx, source); err != nil {
				return err
			}
			return addSourceLabelsTx(ctx, tx, source.ID, ingestLabelsForSource(source, req.Labels, req.AutoLabels))
		}
		distillNow := func(docNodes []DocumentNode) (Source, error) {
			if err := release(true); err != nil {
				return source, err
			}
			// Cards copy owner_id from the source. Stamp first so that copy matches
			// the source row this import will write.
			source = s.applyDesktopOwnerStamp(source)
			prepared, prepErr := s.prepareDistilledCards(ctx, source, docNodes, req.DistillMode)
			if prepErr != nil {
				return source, prepErr
			}
			if err := ensure(); err != nil {
				return source, err
			}
			if prepared == nil {
				return source, nil
			}
			return s.writeDistilledCards(ctx, tx, source, prepared)
		}
		emitStepProgress(item, "preparing", 1, 5)
		if existingSource, ok, err := findExistingSourceForImport(ctx, tx, req, item, s.ownerForExistingSourceLookup(req.OwnerID)); err != nil {
			return result, err
		} else if ok {
			source.ID = existingSource.ID
			source.CreatedAt = existingSource.CreatedAt
			if source.Title == "" {
				source.Title = existingSource.Title
			}
			if source.SourceTrust == 0 {
				source.SourceTrust = existingSource.SourceTrust
			}
			source = preserveStoredOwner(source, existingSource)
			source = preserveStoredProjectPath(source, existingSource)
			// The lookup above is a read. Commit it and drop the connection
			// before parse and OCR. The replacement delete runs later, in the
			// transaction that inserts the new rows.
			if err := release(false); err != nil {
				return result, err
			}
			// A changed Office file must be bound to its verified private snapshot
			// before this re-import deletes the existing derived rows. The scan
			// hash is also a duplicate decision; if the live file changed after
			// scanning, reject it rather than replacing an existing source with
			// bytes that were never eligible for this import batch.
			if isSnapshotBoundKnowledgeKind(item.Kind) {
				preParsedOffice, preParsedOfficeErr = parseDocumentNodesForOfficeReadImportWithOfficeReadConfig(source, item.FilePath, item.Kind, req.OfficeReadConfig)
				if preParsedOffice != nil && preParsedOffice.contentHash != item.FileHash {
					preParsedOffice.close()
					preParsedOffice = nil
					preParsedOfficeErr = agent.ErrOfficeReadSourceChanged
				}
				// A scanned PDF has no native text by design. Keep that partial
				// result until the OCR merge below can either recover every content
				// page or return its own actionable failure.
				if preParsedOfficeErr != nil && item.Kind != SourceKindPDF {
					item.SourceID = source.ID
					item.Status = ItemStatusFailed
					item.ErrorMessage = sanitizeKnowledgeParseError(item.Kind, preParsedOfficeErr).Error()
					item.UpdatedAt = time.Now().UTC()
					failed++
					recordFailedItem(item)
					if err := ensure(); err != nil {
						return result, err
					}
					if err := insertImportItem(ctx, tx, item); err != nil {
						return result, err
					}
					markImportItemProcessed(i, item)
					i++
					continue
				}
			}
			// A changed PDF is a replacement of the existing source. Parse and OCR
			// it before deleting any existing derived rows so a temporary OCR,
			// renderer, or parser failure cannot destroy searchable content.
			if item.Kind == SourceKindPDF {
				item.SourceID = source.ID
				item.Status = ItemStatusImported
				item.UpdatedAt = time.Now().UTC()
				preParsedPDF = true
				// PDF is snapshot-bound too: its native reader, inspector, renderer,
				// and OCR must all consume the verified bytes accepted for this
				// re-import. Re-parsing item.FilePath here would reopen a mutable path
				// and could combine nodes from version A with OCR from version B.
				if preParsedOffice != nil {
					preParsedPDFNodes = preParsedOffice.nodes
					preParsedPDFErr = preParsedOfficeErr
				} else {
					preParsedPDFNodes, _, _, preParsedPDFErr = parseDocumentNodesWithOfficeReadRichContent(source, item.FilePath, item.Kind)
				}
				ocrPath := item.FilePath
				if preParsedOffice != nil && preParsedOffice.input != nil {
					ocrPath = preParsedOffice.input.path
				}
				ocr, ocrErr := s.extractPDFOCRNodesWithNativeFallback(ctx, source, ocrPath, preParsedPDFNodes, preParsedPDFErr, true)
				if ocrErr != nil {
					preParsedPDFErr = ocrErr
				} else {
					preParsedPDFNodes, preParsedPDFErr = mergePDFNodes(preParsedPDFNodes, preParsedPDFErr, ocr)
				}
				if preParsedPDFErr != nil {
					preParsedOffice.close()
					item.Status = ItemStatusFailed
					item.ErrorMessage = preParsedPDFErr.Error()
					failed++
					recordFailedItem(item)
					if err := ensure(); err != nil {
						return result, err
					}
					if err := insertImportItem(ctx, tx, item); err != nil {
						return result, err
					}
					markImportItemProcessed(i, item)
					i++
					continue
				}
			}
			replaceExisting = true
		} else if isSnapshotBoundKnowledgeKind(item.Kind) {
			if err := release(false); err != nil {
				return result, err
			}
			// First-time imports are subject to the same scan-to-parse identity
			// rule. Without this check a file replaced after scanning could evade
			// duplicate qualification merely because there is no older Source to
			// protect yet.
			preParsedOffice, preParsedOfficeErr = parseDocumentNodesForOfficeReadImportWithOfficeReadConfig(source, item.FilePath, item.Kind, req.OfficeReadConfig)
			if preParsedOffice != nil && preParsedOffice.contentHash != item.FileHash {
				preParsedOffice.close()
				preParsedOffice = nil
				preParsedOfficeErr = agent.ErrOfficeReadSourceChanged
			}
		}
		item.SourceID = source.ID
		item.Status = ItemStatusImported
		item.UpdatedAt = time.Now().UTC()
		emitStepProgress(item, "saving", 2, 5)
		// A replacement keeps its previous rows until the new nodes are ready.
		// Writing the new source hash here and committing it would make a crash
		// during OCR or image decoding look like the new file was already imported.
		if !replaceExisting {
			if err := ensure(); err != nil {
				preParsedOffice.close()
				return result, err
			}
			if err := s.insertSource(ctx, tx, source); err != nil {
				preParsedOffice.close()
				item.Status = ItemStatusFailed
				item.ErrorMessage = err.Error()
				failed++
				recordFailedItem(item)
				if err := ensure(); err != nil {
					return result, err
				}
				if err := insertImportItem(ctx, tx, item); err != nil {
					return result, err
				}
				markImportItemProcessed(i, item)
				i++
				continue
			}
			if err := addSourceLabelsTx(ctx, tx, source.ID, ingestLabelsForSource(source, req.Labels, req.AutoLabels)); err != nil {
				preParsedOffice.close()
				item.Status = ItemStatusFailed
				item.ErrorMessage = err.Error()
				failed++
				recordFailedItem(item)
				if err := ensure(); err != nil {
					return result, err
				}
				if err := insertImportItem(ctx, tx, item); err != nil {
					return result, err
				}
				markImportItemProcessed(i, item)
				i++
				continue
			}
		}

		if isImmediatelyParsedKind(item.Kind) {
			// Commit the new source row, if this transaction holds one, so
			// parsing, OCR, and image decoding do not check out the connection.
			if err := release(false); err != nil {
				preParsedOffice.close()
				return result, err
			}
			emitStepProgress(item, "parsing", 3, 5)
			var nodes []DocumentNode
			var richOfficeContent agent.OfficeReadRichContent
			var richOfficeContentAvailable bool
			parseErr := preParsedOfficeErr
			officeImportParse := preParsedOffice
			imageParsePath := item.FilePath
			// The source row is inserted before parsing so failures can be
			// recorded. Hold the verified Office digest separately and persist it
			// only after the parser has bound its input to the private snapshot.
			// This prevents an intermediate source write from claiming live-path
			// bytes that were replaced after the scan hash.
			verifiedContentHash = ""
			if item.Kind == SourceKindPDF && preParsedPDF {
				nodes = preParsedPDFNodes
				// The changed-PDF pre-parse above owns the same verified snapshot
				// used by native text and OCR. Embedded-image extraction is another
				// PDF parser phase, so it must not reopen item.FilePath after a
				// replacement has already been accepted for this import.
				if preParsedOffice != nil && preParsedOffice.input != nil {
					imageParsePath = preParsedOffice.input.path
				}
			} else if officeImportParse != nil {
				nodes = officeImportParse.nodes
				richOfficeContent = officeImportParse.content
				richOfficeContentAvailable = officeImportParse.richEnabled
				verifiedContentHash = officeImportParse.contentHash
				if officeImportParse.input != nil {
					imageParsePath = officeImportParse.input.path
				}
			} else if officeImportParse == nil && parseErr == nil {
				officeImportParse, parseErr = parseDocumentNodesForOfficeReadImportWithOfficeReadConfig(source, item.FilePath, item.Kind, req.OfficeReadConfig)
				if officeImportParse != nil {
					nodes = officeImportParse.nodes
					richOfficeContent = officeImportParse.content
					richOfficeContentAvailable = officeImportParse.richEnabled
					if officeImportParse.contentHash != "" {
						verifiedContentHash = officeImportParse.contentHash
					}
					if officeImportParse.input != nil {
						imageParsePath = officeImportParse.input.path
					}
				}
			}
			if verifiedContentHash != "" {
				// Keep the verified digest on the source value. It is written with
				// the node transaction, or with the version row when the file has
				// no nodes, so OCR and image decoding stay off the connection.
				source.ContentHash = verifiedContentHash
			}
			// Classify PDFs after native extraction. Text pages retain the existing
			// GoPDF2 path; only the selected scanned/mixed pages are rendered and
			// recognized through the configured built-in OCR engine.
			if item.Kind == SourceKindPDF && !preParsedPDF {
				ocrPath := item.FilePath
				if officeImportParse != nil && officeImportParse.input != nil {
					ocrPath = officeImportParse.input.path
				}
				ocr, ocrErr := s.extractPDFOCRNodesWithNativeFallback(ctx, source, ocrPath, nodes, parseErr, true)
				if ocrErr != nil {
					// Never silently omit scanned pages from a mixed PDF. A PDF that
					// needs OCR must wait until the configured local OCR path can
					// complete, even when native extraction found partial text.
					parseErr = ocrErr
				} else {
					nodes, parseErr = mergePDFNodes(nodes, parseErr, ocr)
				}
			}
			if parseErr != nil && replaceExisting {
				// The previous revision is still intact. Record the item and leave
				// that revision in place.
				officeImportParse.close()
				if err := ensure(); err != nil {
					return result, err
				}
				persistedParseErr := sanitizeKnowledgeParseError(item.Kind, parseErr)
				item.Status = ItemStatusFailed
				item.ErrorMessage = persistedParseErr.Error()
				failed++
				recordFailedItem(item)
				if err := insertImportItem(ctx, tx, item); err != nil {
					return result, err
				}
				markImportItemProcessed(i, item)
				i++
				continue
			}
			if parseErr != nil {
				// A parse error never reaches the later spreadsheet row-import
				// phase. Close the private Office snapshot here for every format;
				// otherwise an XLS/XLSX rich-parse failure can return early with a
				// temporary plaintext snapshot still retained. Successful spreadsheet
				// imports deliberately keep it open until that later phase finishes.
				officeImportParse.close()
				if err := ensure(); err != nil {
					return result, err
				}
				if IsUnsupportedParserError(parseErr) {
					source.Status = StatusPending
					if err := s.insertSource(ctx, tx, source); err != nil {
						return result, err
					}
				} else {
					persistedParseErr := sanitizeKnowledgeParseError(item.Kind, parseErr)
					source.Status = StatusFailed
					source.ErrorMessage = persistedParseErr.Error()
					if err := s.insertSource(ctx, tx, source); err != nil {
						return result, err
					}
					item.Status = ItemStatusFailed
					item.ErrorMessage = persistedParseErr.Error()
					failed++
					recordFailedItem(item)
					if err := insertImportItem(ctx, tx, item); err != nil {
						return result, err
					}
					markImportItemProcessed(i, item)
					i++
					continue
				}
			}
			if len(nodes) == 0 && parseErr == nil && item.Kind != SourceKindImage && (!isSpreadsheetKind(item.Kind) || richOfficeContentAvailable) {
				if imageNodes := s.extractAndProcessDocumentImagesUsingRichOfficeContent(ctx, source, imageParsePath, item.Kind, nil, richOfficeContent, richOfficeContentAvailable); len(imageNodes) > 0 {
					provisionalImageAssetIDs = append(provisionalImageAssetIDs, officeReadImageAssetIDs(imageNodes)...)
					nodes = append(nodes, imageNodes...)
				}
			}
			if len(nodes) > 0 {
				// Extract embedded images from the document. For explicitly enabled
				// OfficeRead rich content this consumes the payload already captured
				// with the text parse, including XLS/XLSX, so a spreadsheet's images
				// become searchable without reopening its container before the
				// authoritative table import. Legacy spreadsheet imports retain their
				// established no-image behavior because richContentAvailable is false.
				if (!isSpreadsheetKind(item.Kind) || richOfficeContentAvailable) && len(provisionalImageAssetIDs) == 0 {
					if imageNodes := s.extractAndProcessDocumentImagesUsingRichOfficeContent(ctx, source, imageParsePath, item.Kind, nodes, richOfficeContent, richOfficeContentAvailable); len(imageNodes) > 0 {
						provisionalImageAssetIDs = append(provisionalImageAssetIDs, officeReadImageAssetIDs(imageNodes)...)
						nodes = append(nodes, imageNodes...)
					}
				}
				// The spreadsheet row importer still needs the private snapshot
				// below. Every other kind has completed all pathname-based parser
				// phases once its images are collected.
				if !isSpreadsheetKind(item.Kind) {
					officeImportParse.close()
				}
				// Parser nodes are already normalized/chunked; this also brings
				// extracted image nodes onto the same metadata and token policy.
				nodes = annotateMultilingualNodes(nodes)
				source.NodeCount = len(nodes)
				emitStepProgress(item, "indexing", 4, 5)
				// Workbook IO and row text stay off the write transaction. The
				// replacement delete and these rows still commit together.
				if isSpreadsheetKind(item.Kind) {
					var prepErr error
					preparedSpreadsheet, prepErr = prepareSpreadsheetImport(ctx, imageParsePath, item.Kind, source)
					if prepErr != nil {
						officeImportParse.close()
						persistedParseErr := sanitizeKnowledgeParseError(item.Kind, prepErr)
						if err := ensure(); err != nil {
							return result, err
						}
						if !replaceExisting {
							source.Status = StatusFailed
							source.ErrorMessage = persistedParseErr.Error()
							if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
								return result, saveErr
							}
						}
						item.Status = ItemStatusFailed
						item.ErrorMessage = persistedParseErr.Error()
						failed++
						recordFailedItem(item)
						if err := insertImportItem(ctx, tx, item); err != nil {
							return result, err
						}
						markImportItemProcessed(i, item)
						i++
						continue
					}
				}
				if err := ensure(); err != nil {
					officeImportParse.close()
					return result, err
				}
				if err := bindReplacement(); err != nil {
					officeImportParse.close()
					return result, err
				}
				if !replaceExisting && verifiedContentHash != "" {
					if err := s.insertSource(ctx, tx, source); err != nil {
						officeImportParse.close()
						return result, err
					}
				}
				if err := insertDocumentNodes(ctx, tx, nodes); err != nil {
					officeImportParse.close()
					// This item's nodes will not be committed. Remove only its newly
					// generated embedded assets now; the outer defer also protects the
					// batch-wide rollback path.
					s.deleteProvisionalEmbeddedImageAssets(officeReadImageAssetIDs(nodes))
					provisionalImageAssetIDs = nil
					nodeErr := err
					if replacementPending {
						// Roll back the replacement delete with the failed insert so
						// the previous revision stays searchable.
						replacementPending = false
						replacementBound = false
						delete(supersededAssets, source.ID)
						if tx != nil {
							_ = tx.Rollback()
							tx = nil
						}
					} else {
						source.Status = StatusFailed
						source.ErrorMessage = nodeErr.Error()
						if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
							return result, saveErr
						}
					}
					if err := ensure(); err != nil {
						return result, err
					}
					item.Status = ItemStatusFailed
					item.ErrorMessage = nodeErr.Error()
					failed++
					recordFailedItem(item)
					if err := insertImportItem(ctx, tx, item); err != nil {
						return result, err
					}
					markImportItemProcessed(i, item)
					i++
					continue
				}
				if isSpreadsheetKind(item.Kind) {
					if nextSource, err := writePreparedSpreadsheet(ctx, tx, source, preparedSpreadsheet, func(processedRows, totalRows int) {
						if s == nil || !s.hasImportProgressCallback() {
							return
						}
						snapshot := result
						snapshot.Status = ImportStatusRunning
						snapshot.ImportedFiles = imported
						snapshot.FailedFiles = failed
						snapshot.ProcessedFiles = processed
						snapshot.CurrentFile = item.RelativePath
						if snapshot.CurrentFile == "" {
							snapshot.CurrentFile = item.FilePath
						}
						snapshot.CurrentStep = "indexing_rows"
						snapshot.TotalSteps = 5
						snapshot.CurrentStepNum = 4
						snapshot.StepProgress = (processedRows * 100) / totalRows
						snapshot.Items = nil
						s.emitImportProgress(snapshot)
					}); err != nil {
						officeImportParse.close()
						persistedParseErr := sanitizeKnowledgeParseError(item.Kind, err)
						if replacementPending {
							replacementPending = false
							replacementBound = false
							delete(supersededAssets, source.ID)
							if tx != nil {
								_ = tx.Rollback()
								tx = nil
							}
						} else {
							source.Status = StatusFailed
							source.ErrorMessage = persistedParseErr.Error()
							if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
								return result, saveErr
							}
						}
						if err := ensure(); err != nil {
							return result, err
						}
						item.Status = ItemStatusFailed
						item.ErrorMessage = persistedParseErr.Error()
						failed++
						recordFailedItem(item)
						if err := insertImportItem(ctx, tx, item); err != nil {
							return result, err
						}
						markImportItemProcessed(i, item)
						i++
						continue
					} else {
						source = nextSource
					}
					officeImportParse.close()
				}
				emitStepProgress(item, "distilling", 5, 5)
				// Card distillation calls the model outside a transaction. The
				// node rows are already committed; the card writes begin after
				// the model returns.
				nextSource, err := distillNow(nodes)
				if err != nil {
					if ensureErr := ensure(); ensureErr != nil {
						return result, ensureErr
					}
					source.Status = StatusFailed
					source.ErrorMessage = err.Error()
					if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
						return result, saveErr
					}
					item.Status = ItemStatusFailed
					item.ErrorMessage = err.Error()
					failed++
					recordFailedItem(item)
					if err := insertImportItem(ctx, tx, item); err != nil {
						return result, err
					}
					markImportItemProcessed(i, item)
					i++
					continue
				}
				source = nextSource
			} else {
				officeImportParse.close()
				if item.Kind == SourceKindImage && parseErr == nil {
					// Standalone image: build two-pass Markdown/HTML references once
					// from earlier text documents in this batch, then process image.
					if !imageRefsBuilt {
						imageRefsBuilt = true
						imageRefMap = s.buildBatchImageReferenceMap(ctx, importedSourceIDs, result.RootPath)
					}
					emitStepProgress(item, "processing image", 4, 5)
					imageNodes := s.ProcessStandaloneImage(ctx, source, item.FilePath, imageRefMap[filepath.Clean(item.FilePath)])
					if len(imageNodes) == 0 {
						if err := ensure(); err != nil {
							return result, err
						}
						imageErr := "failed to decode or store image asset"
						if s.imageAssets == nil {
							imageErr = "image asset storage is not configured"
						} else if ctx.Err() != nil {
							imageErr = ctx.Err().Error()
						}
						if !replaceExisting {
							source.Status = StatusFailed
							source.ErrorMessage = imageErr
							if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
								return result, saveErr
							}
						}
						item.Status = ItemStatusFailed
						item.ErrorMessage = imageErr
						failed++
						recordFailedItem(item)
						if err := insertImportItem(ctx, tx, item); err != nil {
							return result, err
						}
						markImportItemProcessed(i, item)
						i++
						continue
					}
					if err := ensure(); err != nil {
						return result, err
					}
					if err := bindReplacement(); err != nil {
						return result, err
					}
					if err := insertDocumentNodes(ctx, tx, imageNodes); err != nil {
						nodeErr := err
						if replacementPending {
							replacementPending = false
							replacementBound = false
							delete(supersededAssets, source.ID)
							if tx != nil {
								_ = tx.Rollback()
								tx = nil
							}
						} else {
							source.Status = StatusFailed
							source.ErrorMessage = nodeErr.Error()
							if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
								return result, saveErr
							}
						}
						if err := ensure(); err != nil {
							return result, err
						}
						item.Status = ItemStatusFailed
						item.ErrorMessage = nodeErr.Error()
						failed++
						recordFailedItem(item)
						if err := insertImportItem(ctx, tx, item); err != nil {
							return result, err
						}
						markImportItemProcessed(i, item)
						i++
						continue
					}
					source.NodeCount = len(imageNodes)
					emitStepProgress(item, "distilling", 5, 5)
					nextSource, err := distillNow(imageNodes)
					if err != nil {
						if ensureErr := ensure(); ensureErr != nil {
							return result, ensureErr
						}
						source.Status = StatusFailed
						source.ErrorMessage = err.Error()
						if saveErr := s.insertSource(ctx, tx, source); saveErr != nil {
							return result, saveErr
						}
						item.Status = ItemStatusFailed
						item.ErrorMessage = err.Error()
						failed++
						recordFailedItem(item)
						if err := insertImportItem(ctx, tx, item); err != nil {
							return result, err
						}
						markImportItemProcessed(i, item)
						i++
						continue
					}
					source = nextSource
				}
			}
		}

		if err := ensure(); err != nil {
			return result, err
		}
		if err := bindReplacement(); err != nil {
			preParsedOffice.close()
			return result, err
		}
		if !replaceExisting && verifiedContentHash != "" {
			if err := s.insertSource(ctx, tx, source); err != nil {
				return result, err
			}
		}
		if err := insertSourceVersionTx(ctx, tx, source, "import"); err != nil {
			return result, err
		}
		imported++
		importedSourceIDs = append(importedSourceIDs, source.ID)
		if err := insertImportItem(ctx, tx, item); err != nil {
			return result, err
		}
		markImportItemProcessed(i, item)
		i++
	}

	result.ImportedFiles = imported
	result.FailedFiles = failed
	result.ProcessedFiles = processed
	result.FailedItems = failedItems
	result.CurrentFile = ""
	result.LastItemPath = ""
	result.LastItemStatus = ""
	result.LastItemReason = ""
	if failed > 0 {
		result.Status = ImportStatusFailed
		batch.Status = ImportStatusFailed
	} else {
		result.Status = ImportStatusCompleted
		batch.Status = ImportStatusCompleted
	}
	batch.Imported = imported
	batch.Failed = failed
	batch.UpdatedAt = time.Now().UTC()
	if err := ensure(); err != nil {
		return result, err
	}
	if err := updateBatchCompletion(ctx, tx, batch); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	tx = nil
	committed = true
	s.rebindPublishedOntologyAfterSpreadsheetCommit(ctx, importedSourceIDs)
	for sourceID, oldAssetIDs := range supersededAssets {
		s.deleteSupersededImageAssets(ctx, sourceID, oldAssetIDs)
	}
	s.invalidateVectorANN()
	// File ingest is done. Post-work (linking + node embeddings) runs in the
	// background with status "indexing" so the UI can show
	// "已完成文件 · 后台索引中" without blocking the import loop return.
	result.Items = items
	terminalStatus := result.Status // completed or failed (batch outcome)
	if len(importedSourceIDs) == 0 {
		if s.hasImportProgressCallback() {
			finalSnapshot := result
			finalSnapshot.CurrentFile = ""
			finalSnapshot.CurrentStep = ""
			finalSnapshot.StepProgress = 0
			finalSnapshot.TotalSteps = 0
			finalSnapshot.CurrentStepNum = 0
			finalSnapshot.Items = nil
			s.emitImportProgress(finalSnapshot)
		}
		return result, nil
	}

	base := result
	base.CurrentFile = ""
	base.CurrentStep = "linking"
	base.StepProgress = 0
	base.TotalSteps = 0
	base.CurrentStepNum = 0
	base.Items = nil

	emitPost := func(phase string, progress int) {
		if s == nil || !s.hasImportProgressCallback() {
			return
		}
		snap := base
		// Keep indexing while post-work runs (even if some files failed).
		snap.Status = ImportStatusIndexing
		snap.CurrentStep = phase
		if progress < 0 {
			progress = 0
		}
		if progress > 100 {
			progress = 100
		}
		snap.StepProgress = progress
		s.emitImportProgress(snap)
	}
	emitDone := func() {
		if s == nil || !s.hasImportProgressCallback() {
			return
		}
		snap := base
		snap.Status = terminalStatus
		if snap.Status == "" {
			snap.Status = ImportStatusCompleted
		}
		snap.CurrentStep = ""
		snap.StepProgress = 0
		s.emitImportProgress(snap)
	}

	if s.hasImportProgressCallback() {
		// Surface indexing state before returning so the job is not toasted as done yet.
		result.Status = ImportStatusIndexing
		emitPost("linking", 0)
		s.scheduleImportPostWork(importedSourceIDs, emitPost, emitDone)
	} else {
		// Tests / headless: run post-work and report terminal batch status.
		s.scheduleImportPostWork(importedSourceIDs, nil, nil)
		s.WaitBackground()
		result.Status = terminalStatus
	}
	return result, nil
}

const insertSourceSQL = `INSERT INTO knowledge_sources
	(id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash, owner_id, tenant_id,
	 project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		kind = excluded.kind,
		uri = excluded.uri,
		canonical_uri = excluded.canonical_uri,
		title = excluded.title,
		author = excluded.author,
		site_name = excluded.site_name,
		published_at = excluded.published_at,
		fetched_at = excluded.fetched_at,
		content_hash = excluded.content_hash,
		owner_id = excluded.owner_id,
		tenant_id = excluded.tenant_id,
		project_path = excluded.project_path,
		topic_hint = excluded.topic_hint,
		source_trust = excluded.source_trust,
		batch_id = excluded.batch_id,
		relative_path = excluded.relative_path,
		status = excluded.status,
		error_message = excluded.error_message,
		created_at = knowledge_sources.created_at,
		updated_at = excluded.updated_at`

const insertFactSQL = `INSERT OR REPLACE INTO knowledge_facts
	(id, card_id, source_id, subject, predicate, object, negated, valid_at, invalid_at, confidence)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

const insertCardSQL = `INSERT INTO knowledge_cards
	(id, source_id, node_id, title, claim, summary, entities_json, topics_json, tags_json, project_path, owner_id, tenant_id,
	 valid_at, invalid_at, confidence, importance, source_trust, embedding, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		source_id = excluded.source_id,
		node_id = excluded.node_id,
		title = excluded.title,
		claim = excluded.claim,
		summary = excluded.summary,
		entities_json = excluded.entities_json,
		topics_json = excluded.topics_json,
		tags_json = excluded.tags_json,
		project_path = excluded.project_path,
		owner_id = excluded.owner_id,
		tenant_id = excluded.tenant_id,
		valid_at = excluded.valid_at,
		invalid_at = excluded.invalid_at,
		confidence = excluded.confidence,
		importance = excluded.importance,
		source_trust = excluded.source_trust,
		embedding = excluded.embedding,
		created_at = knowledge_cards.created_at,
		updated_at = excluded.updated_at`

func insertSource(ctx context.Context, tx *sql.Tx, source Source) error {
	return writeInsertedSource(ctx, tx, nil, source)
}

func (s *SQLiteStore) insertSource(ctx context.Context, tx *sql.Tx, source Source) error {
	return writeInsertedSource(ctx, tx, s, source)
}

func writeInsertedSource(ctx context.Context, tx *sql.Tx, store *SQLiteStore, source Source) error {
	source = normalizeSource(source)
	source = store.applyDesktopOwnerStamp(source)
	// The computer the note says it came from. A source that states it is
	// the truth and replaces a wrong one; a source that states nothing gets
	// this store's own computer, which never replaces a computer that is
	// already on record.
	authoritative := source.machineKnown
	source = store.applyMachineStamp(source)
	_, err := tx.ExecContext(ctx, insertSourceSQL,
		source.ID, source.Kind, source.URI, source.CanonicalURI, source.Title, source.Author, source.SiteName,
		formatTime(source.PublishedAt), formatTime(source.FetchedAt), source.ContentHash, source.OwnerID, source.TenantID,
		source.ProjectPath, source.TopicHint, source.SourceTrust, source.BatchID, source.RelativePath, source.Status,
		source.ErrorMessage, formatTime(source.CreatedAt), formatTime(source.UpdatedAt),
	)
	if err != nil {
		return err
	}
	if err := writeSourceMachine(ctx, tx, source.ID, source.MachineID, authoritative); err != nil {
		return err
	}
	return assignSourceMembershipsTx(ctx, tx, source)
}

func insertDocumentNode(ctx context.Context, tx *sql.Tx, node DocumentNode) error {
	if node.ID == "" {
		node.ID = NewID("kdn")
	}
	node = sanitizeSnapshotDocumentNode(node)
	meta, _ := json.Marshal(node.Metadata)
	imageAssetID, chunkIndex, extractor, language, script := documentNodeIndexedFields(node.Metadata)
	var existed int
	_ = tx.QueryRowContext(ctx, `SELECT 1 FROM document_nodes WHERE id = ?`, node.ID).Scan(&existed)
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO document_nodes
		(id, source_id, parent_id, type, title, text, level, page, sheet_name, row_range, col_range, xpath, offset, metadata_json, token_count, image_asset_id, chunk_index, extractor, language, script)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		node.ID, node.SourceID, node.ParentID, node.Type, node.Title, node.Text, node.Level, node.Page, node.SheetName,
		node.RowRange, node.ColRange, node.XPath, node.Offset, string(meta), node.TokenCount, imageAssetID, chunkIndex, extractor, language, script,
	)
	if err != nil {
		return err
	}
	if existed == 1 {
		_, _ = tx.ExecContext(ctx, `DELETE FROM document_nodes_fts WHERE node_id = ?`, node.ID)
	}
	_, _ = tx.ExecContext(ctx, `INSERT INTO document_nodes_fts(node_id, title, text) VALUES (?, ?, ?)`, node.ID, segmentTextForFTS(node.Title), segmentTextForFTS(node.Text))
	return nil
}

func insertDocumentNodes(ctx context.Context, tx *sql.Tx, nodes []DocumentNode) error {
	// Parallel FTS prep + prepared statements (single large files benefit most).
	return insertDocumentNodesFast(ctx, tx, nodes)
}

func insertCard(ctx context.Context, tx *sql.Tx, card Card) error {
	isNewID := card.ID == ""
	if isNewID {
		card.ID = NewID("kcard")
	}
	var existed int
	if !isNewID {
		_ = tx.QueryRowContext(ctx, `SELECT 1 FROM knowledge_cards WHERE id = ?`, card.ID).Scan(&existed)
	}
	now := time.Now().UTC()
	if card.CreatedAt.IsZero() {
		card.CreatedAt = now
	}
	if card.UpdatedAt.IsZero() {
		card.UpdatedAt = now
	}
	if card.Confidence <= 0 {
		card.Confidence = 0.5
	}
	if card.Importance <= 0 {
		card.Importance = 1
	}
	if card.SourceTrust <= 0 {
		card.SourceTrust = 0.5
	}
	entitiesJSON, _ := json.Marshal(card.Entities)
	topicsJSON, _ := json.Marshal(card.Topics)
	tagsJSON, _ := json.Marshal(card.Tags)
	var embBlob interface{}
	if len(card.Embedding) > 0 {
		embBlob = float32SliceToBytes(card.Embedding)
	}
	_, err := tx.ExecContext(ctx, insertCardSQL,
		card.ID, card.SourceID, nullableString(card.NodeID), card.Title, card.Claim, card.Summary, string(entitiesJSON), string(topicsJSON), string(tagsJSON),
		card.ProjectPath, card.OwnerID, card.TenantID, formatTime(card.ValidAt), formatTime(card.InvalidAt), card.Confidence, card.Importance,
		card.SourceTrust, embBlob, formatTime(card.CreatedAt), formatTime(card.UpdatedAt),
	)
	if err != nil {
		return err
	}
	ftsSummary := cardFTSSummary(card)
	if existed == 1 {
		_, _ = tx.ExecContext(ctx, `DELETE FROM knowledge_cards_fts WHERE card_id = ?`, card.ID)
	}
	_, _ = tx.ExecContext(ctx, `INSERT INTO knowledge_cards_fts(card_id, title, claim, summary) VALUES (?, ?, ?, ?)`, card.ID, segmentTextForFTS(card.Title), segmentTextForFTS(card.Claim), segmentTextForFTS(ftsSummary))
	return nil
}

func insertFact(ctx context.Context, tx *sql.Tx, fact Fact) error {
	isNewID := fact.ID == ""
	if isNewID {
		fact.ID = NewID("kfact")
	}
	var existed int
	if !isNewID {
		_ = tx.QueryRowContext(ctx, `SELECT 1 FROM knowledge_facts WHERE id = ?`, fact.ID).Scan(&existed)
	}
	if fact.Confidence <= 0 {
		fact.Confidence = 0.5
	}
	_, err := tx.ExecContext(ctx, insertFactSQL,
		fact.ID, fact.CardID, fact.SourceID, fact.Subject, fact.Predicate, fact.Object, boolInt(fact.Negated),
		formatTime(fact.ValidAt), formatTime(fact.InvalidAt), fact.Confidence,
	)
	if err != nil {
		return err
	}
	if existed == 1 {
		_, _ = tx.ExecContext(ctx, `DELETE FROM knowledge_facts_fts WHERE fact_id = ?`, fact.ID)
	}
	_, _ = tx.ExecContext(ctx, `INSERT INTO knowledge_facts_fts(fact_id, subject, predicate, object) VALUES (?, ?, ?, ?)`, fact.ID, segmentTextForFTS(fact.Subject), segmentTextForFTS(fact.Predicate), segmentTextForFTS(fact.Object))
	return nil
}

func cardFTSSummary(card Card) string {
	parts := []string{card.Summary}
	if len(card.Entities) > 0 {
		parts = append(parts, strings.Join(card.Entities, " "))
	}
	if len(card.Topics) > 0 {
		parts = append(parts, strings.Join(card.Topics, " "))
	}
	if len(card.Tags) > 0 {
		parts = append(parts, strings.Join(card.Tags, " "))
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func deleteSourceDerivedRows(ctx context.Context, tx *sql.Tx, sourceID string) error {
	if err := deleteSourceDerivedValues(ctx, tx, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_columns WHERE table_id IN (SELECT id FROM kb_tables WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_tables WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	return nil
}

// deleteSourceDerivedValues removes nodes, cards, facts, and spreadsheet rows
// for one source. kb_tables and kb_columns stay so a spreadsheet refresh can
// reuse their ids.
func deleteSourceDerivedValues(ctx context.Context, tx *sql.Tx, sourceID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata
		WHERE (entity_type = 'node' AND entity_id IN (SELECT id FROM document_nodes WHERE source_id = ?))
			OR (entity_type = 'card' AND entity_id IN (SELECT id FROM knowledge_cards WHERE source_id = ?))
			OR (entity_type = 'table_row' AND entity_id IN (SELECT id FROM kb_rows WHERE source_id = ?))`, sourceID, sourceID, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kb_rows_fts WHERE row_id IN (SELECT id FROM kb_rows WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_nodes_fts WHERE node_id IN (SELECT id FROM document_nodes WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	// A refresh must not leave the previous snapshot's rows or cells behind
	// (2026-11-11 CSV refresh regression).
	if err := deleteSpreadsheetValueRows(ctx, tx, sourceID); err != nil {
		return err
	}
	if err := deleteSourceCardsAndFacts(ctx, tx, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_nodes WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	return nil
}

func deleteSourceCardsAndFacts(ctx context.Context, tx *sql.Tx, sourceID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_embedding_metadata
		WHERE entity_type = 'card' AND entity_id IN (SELECT id FROM knowledge_cards WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_cards_fts WHERE card_id IN (SELECT id FROM knowledge_cards WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts_fts WHERE fact_id IN (SELECT id FROM knowledge_facts WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_card_suppressions WHERE card_id IN (SELECT id FROM knowledge_cards WHERE source_id = ?)`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_facts WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_cards WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	return nil
}

func findExistingSourceForImport(ctx context.Context, tx *sql.Tx, req DirectoryImportRequest, item ImportItem, ownerID string) (Source, bool, error) {
	path := strings.TrimSpace(item.FilePath)
	if path == "" {
		return Source{}, false, nil
	}
	ownerSQL, ownerArgs := sourceOwnerMatchSQL(ownerID)
	projectPath := strings.TrimSpace(req.ProjectPath)
	projectSQL, projectArgs := projectPathMatchSQL(projectPath)
	q := `SELECT id, kind, uri, canonical_uri, title, author, site_name, published_at, fetched_at, content_hash,
		owner_id, tenant_id, project_path, topic_hint, source_trust, batch_id, relative_path, status, error_message, created_at, updated_at
		FROM knowledge_sources
		WHERE uri = ? AND kind = ? AND ` + ownerSQL + ` AND COALESCE(tenant_id, '') = ? AND ` + projectSQL + `
		ORDER BY CASE WHEN COALESCE(project_path, '') = ? THEN 0 ELSE 1 END, ` + sourceOwnerMatchOrder + ` LIMIT 1`
	args := []any{path, item.Kind}
	args = append(args, ownerArgs...)
	args = append(args, req.TenantID)
	args = append(args, projectArgs...)
	args = append(args, projectPath, ownerID)
	source, err := scanSource(tx.QueryRowContext(ctx, q, args...))
	if err != nil {
		if err == sql.ErrNoRows {
			return Source{}, false, nil
		}
		return Source{}, false, err
	}
	return source, true, nil
}

func insertBatch(ctx context.Context, tx *sql.Tx, batch ImportBatch) error {
	includeJSON, _ := json.Marshal(batch.IncludeExts)
	excludeJSON, _ := json.Marshal(batch.ExcludeGlobs)
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO knowledge_import_batches
		(id, root_path, owner_id, tenant_id, project_path, topic_hint, recursive, include_exts_json, exclude_globs_json, max_file_bytes,
		 status, total_files, queued_files, imported_files, skipped_files, failed_files, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		batch.ID, batch.RootPath, batch.OwnerID, batch.TenantID, batch.ProjectPath, batch.TopicHint, boolInt(batch.Recursive), string(includeJSON), string(excludeJSON), batch.MaxFileBytes,
		batch.Status, batch.TotalFiles, batch.QueuedFiles, batch.Imported, batch.Skipped, batch.Failed, formatTime(batch.CreatedAt), formatTime(batch.UpdatedAt),
	)
	return err
}

func updateBatchCompletion(ctx context.Context, tx *sql.Tx, batch ImportBatch) error {
	_, err := tx.ExecContext(ctx, `UPDATE knowledge_import_batches
		SET status = ?, imported_files = ?, failed_files = ?, updated_at = ? WHERE id = ?`,
		batch.Status, batch.Imported, batch.Failed, formatTime(batch.UpdatedAt), batch.ID,
	)
	return err
}

func insertImportItem(ctx context.Context, tx *sql.Tx, item ImportItem) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO knowledge_import_items
		(id, batch_id, source_id, file_path, relative_path, file_hash, file_size, kind, status, error_message, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.BatchID, nullableString(item.SourceID), item.FilePath, item.RelativePath, item.FileHash, item.FileSize, item.Kind, item.Status, item.ErrorMessage,
		formatTime(item.CreatedAt), formatTime(item.UpdatedAt),
	)
	return err
}

// CreateImportBatch implements BatchCreator by wrapping insertBatch in a transaction.
func (s *SQLiteStore) CreateImportBatch(ctx context.Context, batch ImportBatch) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertBatch(ctx, tx, batch); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateImportBatch implements BatchCreator by executing an UPDATE on knowledge_import_batches.
func (s *SQLiteStore) UpdateImportBatch(ctx context.Context, batch ImportBatch) error {
	_, err := s.db.ExecContext(ctx, `UPDATE knowledge_import_batches
		SET status=?, imported_files=?, skipped_files=?, failed_files=?, total_files=?, updated_at=?
		WHERE id=?`,
		batch.Status, batch.Imported, batch.Skipped, batch.Failed, batch.TotalFiles, formatTime(batch.UpdatedAt), batch.ID)
	return err
}

// CreateImportItem implements BatchCreator by wrapping insertImportItem in a transaction.
func (s *SQLiteStore) CreateImportItem(ctx context.Context, item ImportItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertImportItem(ctx, tx, item); err != nil {
		return err
	}
	return tx.Commit()
}

func insertSourceVersionTx(ctx context.Context, tx *sql.Tx, source Source, reason string) error {
	source = normalizeSource(source)
	now := time.Now().UTC()
	nodeCount, err := countSourceRowsTx(ctx, tx, "document_nodes", source.ID)
	if err != nil {
		return err
	}
	cardCount, err := countSourceRowsTx(ctx, tx, "knowledge_cards", source.ID)
	if err != nil {
		return err
	}
	factCount, err := countSourceRowsTx(ctx, tx, "knowledge_facts", source.ID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO knowledge_source_versions
		(id, source_id, kind, uri, canonical_uri, title, content_hash, status, reason, fetched_at, node_count, card_count, fact_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		NewID("ksver"), source.ID, source.Kind, source.URI, source.CanonicalURI, source.Title, source.ContentHash,
		source.Status, strings.TrimSpace(reason), formatTime(source.FetchedAt), nodeCount, cardCount, factCount, formatTime(now),
	)
	return err
}

func insertSourceVersionRecordTx(ctx context.Context, tx *sql.Tx, version SourceVersion) error {
	version.ID = strings.TrimSpace(version.ID)
	version.SourceID = strings.TrimSpace(version.SourceID)
	if version.ID == "" {
		version.ID = NewID("ksver")
	}
	if version.SourceID == "" {
		return fmt.Errorf("source version source id is required")
	}
	if version.CreatedAt.IsZero() {
		version.CreatedAt = time.Now().UTC()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO knowledge_source_versions
		(id, source_id, kind, uri, canonical_uri, title, content_hash, status, reason, fetched_at, node_count, card_count, fact_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			source_id = excluded.source_id,
			kind = excluded.kind,
			uri = excluded.uri,
			canonical_uri = excluded.canonical_uri,
			title = excluded.title,
			content_hash = excluded.content_hash,
			status = excluded.status,
			reason = excluded.reason,
			fetched_at = excluded.fetched_at,
			node_count = excluded.node_count,
			card_count = excluded.card_count,
			fact_count = excluded.fact_count,
			created_at = excluded.created_at`,
		version.ID, version.SourceID, version.Kind, version.URI, version.CanonicalURI, version.Title, version.ContentHash,
		version.Status, version.Reason, formatTime(version.FetchedAt), version.NodeCount, version.CardCount, version.FactCount, formatTime(version.CreatedAt),
	)
	return err
}

func countSourceRowsTx(ctx context.Context, tx *sql.Tx, table string, sourceID string) (int, error) {
	switch table {
	case "document_nodes", "knowledge_cards", "knowledge_facts":
	default:
		return 0, fmt.Errorf("unsupported source count table %q", table)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE source_id = ?`, sourceID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func normalizeSourceLabels(values []string) []string {
	seen := map[string]struct{}{}
	labels := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.FieldsFunc(value, isKnowledgeListSeparator) {
			label := strings.ToLower(strings.TrimSpace(part))
			if label == "" {
				continue
			}
			label = normalizeWhitespace(label)
			runes := []rune(label)
			if len(runes) > 64 {
				label = string(runes[:64])
			}
			if _, ok := seen[label]; ok {
				continue
			}
			seen[label] = struct{}{}
			labels = append(labels, label)
		}
	}
	return labels
}

func sourceLabelUpdateMode(req SourceLabelUpdateRequest) string {
	if req.ClearLabels {
		return "clear"
	}
	if firstNormalizedSourceLabel(req.RenameFrom) != "" && firstNormalizedSourceLabel(req.RenameTo) != "" {
		return "rename"
	}
	if len(req.ReplaceLabels) > 0 {
		return "replace"
	}
	if len(req.AddLabels) > 0 && len(req.RemoveLabels) > 0 {
		return "add_remove"
	}
	if len(req.AddLabels) > 0 {
		return "add"
	}
	if len(req.RemoveLabels) > 0 {
		return "remove"
	}
	return "noop"
}

func nextSourceLabels(before []string, addLabels []string, removeLabels []string, replaceLabels []string, renameFrom string, renameTo string, req SourceLabelUpdateRequest) []string {
	if req.ClearLabels {
		return []string{}
	}
	if len(req.ReplaceLabels) > 0 {
		return replaceLabels
	}
	if renameFrom != "" && renameTo != "" {
		removeLabels = append(removeLabels, renameFrom)
		addLabels = append(addLabels, renameTo)
	}
	remove := make(map[string]struct{}, len(removeLabels))
	for _, label := range removeLabels {
		remove[label] = struct{}{}
	}
	next := make([]string, 0, len(before)+len(addLabels))
	seen := map[string]struct{}{}
	for _, label := range before {
		if _, drop := remove[label]; drop {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		next = append(next, label)
	}
	for _, label := range addLabels {
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		next = append(next, label)
	}
	return next
}

func firstNormalizedSourceLabel(value string) string {
	labels := normalizeSourceLabels([]string{value})
	if len(labels) == 0 {
		return ""
	}
	return labels[0]
}

func stringSlicesEqual(a, b []string) bool {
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

func hasListSourceFilters(opts ListSourcesOptions) bool {
	return strings.TrimSpace(opts.OwnerID) != "" ||
		strings.TrimSpace(opts.TenantID) != "" ||
		strings.TrimSpace(opts.BatchID) != "" ||
		strings.TrimSpace(opts.SearchScope) != "" ||
		strings.TrimSpace(opts.ProjectPath) != "" ||
		strings.TrimSpace(opts.Status) != "" ||
		strings.TrimSpace(opts.Kind) != "" ||
		len(opts.SourceKinds) > 0 ||
		strings.TrimSpace(opts.Domain) != "" ||
		strings.TrimSpace(opts.Label) != "" ||
		len(opts.Labels) > 0 ||
		strings.TrimSpace(opts.Query) != "" ||
		strings.TrimSpace(opts.CoverageFilter) != ""
}

func summarizeSourceLabels(sources []Source) []SourceLabelSummary {
	index := map[string]int{}
	summaries := make([]SourceLabelSummary, 0)
	for _, source := range sources {
		for _, label := range normalizeSourceLabels(source.Labels) {
			i, ok := index[label]
			if !ok {
				index[label] = len(summaries)
				summaries = append(summaries, SourceLabelSummary{Label: label})
				i = len(summaries) - 1
			}
			summaries[i].Count++
			if len(summaries[i].SourceIDs) < 5 {
				summaries[i].SourceIDs = append(summaries[i].SourceIDs, source.ID)
			}
			name := strings.TrimSpace(source.Title)
			if name == "" {
				name = strings.TrimSpace(source.RelativePath)
			}
			if name == "" {
				name = strings.TrimSpace(source.CanonicalURI)
			}
			if name == "" {
				name = strings.TrimSpace(source.URI)
			}
			if name != "" && len(summaries[i].SourceNames) < 5 {
				summaries[i].SourceNames = append(summaries[i].SourceNames, name)
			}
		}
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].Count != summaries[j].Count {
			return summaries[i].Count > summaries[j].Count
		}
		return summaries[i].Label < summaries[j].Label
	})
	return summaries
}

func nullableString(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}

type sourceScanner interface {
	Scan(dest ...interface{}) error
}

func scanImportBatch(row sourceScanner) (ImportBatch, error) {
	var batch ImportBatch
	var recursive int
	var includeJSON, excludeJSON string
	var createdAt, updatedAt string
	err := row.Scan(&batch.ID, &batch.RootPath, &batch.OwnerID, &batch.TenantID, &batch.ProjectPath, &batch.TopicHint, &recursive, &includeJSON, &excludeJSON, &batch.MaxFileBytes,
		&batch.Status, &batch.TotalFiles, &batch.QueuedFiles, &batch.Imported, &batch.Skipped, &batch.Failed, &createdAt, &updatedAt)
	if err != nil {
		return ImportBatch{}, err
	}
	batch.Recursive = recursive != 0
	_ = json.Unmarshal([]byte(includeJSON), &batch.IncludeExts)
	_ = json.Unmarshal([]byte(excludeJSON), &batch.ExcludeGlobs)
	batch.CreatedAt = parseTime(createdAt)
	batch.UpdatedAt = parseTime(updatedAt)
	return batch, nil
}

func scanImportItem(row sourceScanner) (ImportItem, error) {
	var item ImportItem
	var createdAt, updatedAt string
	err := row.Scan(&item.ID, &item.BatchID, &item.SourceID, &item.FilePath, &item.RelativePath, &item.FileHash, &item.FileSize, &item.Kind, &item.Status, &item.ErrorMessage, &createdAt, &updatedAt)
	if err != nil {
		return ImportItem{}, err
	}
	item.CreatedAt = parseTime(createdAt)
	item.UpdatedAt = parseTime(updatedAt)
	return item, nil
}

func scanDocumentNode(row sourceScanner) (DocumentNode, error) {
	var node DocumentNode
	var metadataJSON string
	err := row.Scan(&node.ID, &node.SourceID, &node.ParentID, &node.Type, &node.Title, &node.Text, &node.Level, &node.Page,
		&node.SheetName, &node.RowRange, &node.ColRange, &node.XPath, &node.Offset, &metadataJSON, &node.TokenCount)
	if err != nil {
		return DocumentNode{}, err
	}
	metadataJSON = strings.TrimSpace(metadataJSON)
	if metadataJSON != "" && metadataJSON != "null" {
		_ = json.Unmarshal([]byte(metadataJSON), &node.Metadata)
	}
	// Rows may be inserted by a restored snapshot, an older binary, or direct
	// maintenance tooling after the open-time migration has run. Reapply the
	// persistence boundary on every read so those values cannot reach a GUI,
	// export, or agent projection as a malformed image lookup token.
	node.Metadata = sanitizeDocumentNodeMetadata(node.Metadata)
	return node, nil
}

func scanCard(row sourceScanner) (Card, error) {
	var card Card
	var entitiesJSON, topicsJSON, tagsJSON string
	var validAt, invalidAt, createdAt, updatedAt string
	err := row.Scan(&card.ID, &card.SourceID, &card.NodeID, &card.Title, &card.Claim, &card.Summary, &entitiesJSON, &topicsJSON, &tagsJSON,
		&card.ProjectPath, &card.OwnerID, &card.TenantID, &validAt, &invalidAt, &card.Confidence, &card.Importance, &card.SourceTrust, &createdAt, &updatedAt)
	if err != nil {
		return Card{}, err
	}
	_ = json.Unmarshal([]byte(entitiesJSON), &card.Entities)
	_ = json.Unmarshal([]byte(topicsJSON), &card.Topics)
	_ = json.Unmarshal([]byte(tagsJSON), &card.Tags)
	card.ValidAt = parseTime(validAt)
	card.InvalidAt = parseTime(invalidAt)
	card.CreatedAt = parseTime(createdAt)
	card.UpdatedAt = parseTime(updatedAt)
	return card, nil
}

func scanFact(row sourceScanner) (Fact, error) {
	var fact Fact
	var negated int
	var validAt, invalidAt string
	err := row.Scan(&fact.ID, &fact.CardID, &fact.SourceID, &fact.Subject, &fact.Predicate, &fact.Object, &negated, &validAt, &invalidAt, &fact.Confidence)
	if err != nil {
		return Fact{}, err
	}
	fact.Negated = negated != 0
	fact.ValidAt = parseTime(validAt)
	fact.InvalidAt = parseTime(invalidAt)
	return fact, nil
}

func scanSource(row sourceScanner) (Source, error) {
	var s Source
	var publishedAt, fetchedAt, createdAt, updatedAt string
	err := row.Scan(&s.ID, &s.Kind, &s.URI, &s.CanonicalURI, &s.Title, &s.Author, &s.SiteName, &publishedAt, &fetchedAt,
		&s.ContentHash, &s.OwnerID, &s.TenantID, &s.ProjectPath, &s.TopicHint, &s.SourceTrust, &s.BatchID, &s.RelativePath,
		&s.Status, &s.ErrorMessage, &createdAt, &updatedAt)
	if err != nil {
		return Source{}, err
	}
	s.PublishedAt = parseTime(publishedAt)
	s.FetchedAt = parseTime(fetchedAt)
	s.CreatedAt = parseTime(createdAt)
	s.UpdatedAt = parseTime(updatedAt)
	return s, nil
}

func scanSourceVersion(row sourceScanner) (SourceVersion, error) {
	var version SourceVersion
	var fetchedAt, createdAt string
	err := row.Scan(&version.ID, &version.SourceID, &version.Kind, &version.URI, &version.CanonicalURI, &version.Title,
		&version.ContentHash, &version.Status, &version.Reason, &fetchedAt,
		&version.NodeCount, &version.CardCount, &version.FactCount, &createdAt)
	if err != nil {
		return SourceVersion{}, err
	}
	version.FetchedAt = parseTime(fetchedAt)
	version.CreatedAt = parseTime(createdAt)
	return version, nil
}

func scanSourceWithPrefix(row sourceScanner, nodeID, nodeTitle, nodeType, snippet *string, rank *float64) (Source, error) {
	var s Source
	var publishedAt, fetchedAt, createdAt, updatedAt string
	err := row.Scan(nodeID, nodeTitle, nodeType,
		&s.ID, &s.Kind, &s.URI, &s.CanonicalURI, &s.Title, &s.Author, &s.SiteName, &publishedAt, &fetchedAt,
		&s.ContentHash, &s.OwnerID, &s.TenantID, &s.ProjectPath, &s.TopicHint, &s.SourceTrust, &s.BatchID, &s.RelativePath,
		&s.Status, &s.ErrorMessage, &createdAt, &updatedAt, snippet, rank)
	if err != nil {
		return Source{}, err
	}
	s.PublishedAt = parseTime(publishedAt)
	s.FetchedAt = parseTime(fetchedAt)
	s.CreatedAt = parseTime(createdAt)
	s.UpdatedAt = parseTime(updatedAt)
	return s, nil
}

func buildFTSQuery(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	terms := strings.Fields(query)
	if len(terms) <= 1 {
		return quoteFTSTerm(query)
	}
	parts := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term != "" {
			parts = append(parts, quoteFTSTerm(term))
		}
	}
	return strings.Join(parts, " AND ")
}

func buildFTSQueryOR(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	terms := strings.Fields(query)
	if len(terms) <= 1 {
		return ""
	}
	parts := make([]string, 0, len(terms))
	seen := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		term = strings.Trim(strings.TrimSpace(term), `"'()[]{}.,;:!?`)
		if len([]rune(term)) < 2 {
			continue
		}
		key := strings.ToLower(term)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		parts = append(parts, quoteFTSTerm(term))
	}
	if len(parts) <= 1 {
		return ""
	}
	return strings.Join(parts, " OR ")
}

func quoteFTSTerm(term string) string {
	term = strings.ReplaceAll(term, `"`, `""`)
	return `"` + term + `"`
}

// searchLatinLikeFallback supplements FTS for non-CJK queries when substring
// identifiers (e.g. "auth" matching "auth_token"), source filenames/titles,
// or source labels were not matched by unicode61 whole-token FTS.
func (s *SQLiteStore) searchLatinLikeFallback(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, nil
	}
	terms := extractLatinLikeTerms(query)
	if len(terms) == 0 {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 5
	}
	resultTypes := normalizeSearchResultTypes(opts.ResultTypes)
	if !wantsSearchType(resultTypes, "node") {
		return nil, nil
	}
	searchCols := []string{"n.text", "n.title", "COALESCE(s.title, '')", "COALESCE(s.relative_path, '')", "COALESCE(s.topic_hint, '')"}
	conditions := make([]string, 0, len(terms))
	patternArgs := make([]interface{}, 0, len(terms)*(len(searchCols)+1))
	rankExprs := make([]string, 0, len(terms))
	rankArgs := make([]interface{}, 0, len(terms)*(len(searchCols)+1))
	for _, term := range terms {
		pattern := "%" + escapeLikePattern(term) + "%"
		termConds := make([]string, 0, len(searchCols)+1)
		for _, col := range searchCols {
			termConds = append(termConds, col+" LIKE ? ESCAPE '\\'")
			patternArgs = append(patternArgs, pattern)
		}
		termConds = append(termConds, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = s.id AND sl.label LIKE ? ESCAPE '\\')")
		patternArgs = append(patternArgs, pattern)
		group := "(" + strings.Join(termConds, " OR ") + ")"
		conditions = append(conditions, group)
		rankExprs = append(rankExprs, "CASE WHEN "+group+" THEN 1 ELSE 0 END")
		for range searchCols {
			rankArgs = append(rankArgs, pattern)
		}
		rankArgs = append(rankArgs, pattern)
	}
	nodeWhere := []string{"(" + strings.Join(conditions, " OR ") + ")"}
	nodeArgs := append([]interface{}{}, patternArgs...)
	nodeWhere, nodeArgs = appendSearchFilters(nodeWhere, nodeArgs, "s", opts)
	nodeArgs = append(nodeArgs, rankArgs...)
	nodeArgs = append(nodeArgs, limit)
	nodeQuery := `SELECT n.id, COALESCE(n.title, ''), n.type, COALESCE(n.text, ''), n.page,
		s.id, s.kind, s.uri, COALESCE(s.canonical_uri, ''), COALESCE(s.title, ''), COALESCE(s.author, ''), COALESCE(s.site_name, ''), COALESCE(s.published_at, ''), s.fetched_at, s.content_hash,
		COALESCE(s.owner_id, ''), COALESCE(s.tenant_id, ''), COALESCE(s.project_path, ''), COALESCE(s.topic_hint, ''), s.source_trust, COALESCE(s.batch_id, ''), COALESCE(s.relative_path, ''), s.status, COALESCE(s.error_message, ''), s.created_at, s.updated_at
		FROM document_nodes n
		JOIN knowledge_sources s ON s.id = n.source_id
		WHERE ` + strings.Join(nodeWhere, " AND ") + ` ORDER BY (` + strings.Join(rankExprs, " + ") + `) DESC, n.page ASC, n.id ASC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, nodeQuery, nodeArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]SearchResult, 0, limit)
	for rows.Next() {
		var result SearchResult
		var source Source
		var publishedAt, fetchedAt, createdAt, updatedAt string
		var nodeText string
		if err := rows.Scan(&result.NodeID, &result.NodeTitle, &result.NodeType, &nodeText, &result.Page,
			&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
			&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
			&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		source.PublishedAt = parseTime(publishedAt)
		source.FetchedAt = parseTime(fetchedAt)
		source.CreatedAt = parseTime(createdAt)
		source.UpdatedAt = parseTime(updatedAt)
		result.Source = source
		result.ResultType = "node"
		result.Snippet = nodeText
		haystack := strings.ToLower(strings.Join([]string{nodeText, result.NodeTitle, source.Title, source.RelativePath, source.TopicHint}, "\n"))
		matchCount := 0
		for _, term := range terms {
			if strings.Contains(haystack, strings.ToLower(term)) {
				matchCount++
			}
		}
		// Keep LIKE fallback below strong exact FTS hits while still rewarding multi-term matches.
		base := 0.8 + float64(matchCount)*0.35
		result.Score = scoreSearchResult(result, opts, base)
		result.Citation = formatResultCitation(result)
		results = append(results, result)
	}
	return results, rows.Err()
}

func extractLatinLikeTerms(query string) []string {
	seen := make(map[string]struct{})
	terms := make([]string, 0, 8)
	for _, field := range strings.Fields(query) {
		field = strings.Trim(strings.TrimSpace(field), `"'()[]{}.,;:!?`)
		if len([]rune(field)) < 2 {
			continue
		}
		key := strings.ToLower(field)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		terms = append(terms, field)
		if len(terms) >= 8 {
			break
		}
	}
	if len(terms) == 0 && len([]rune(strings.TrimSpace(query))) >= 2 {
		terms = append(terms, strings.TrimSpace(query))
	}
	return terms
}

// searchCJKLikeFallback performs a LIKE-based search when FTS misses CJK text,
// source titles/filenames, or source labels.
// Term priority: multi-char gse compound words & Latin/alphanumeric tokens FIRST
// (most specific), then distinctive single CJK characters within the term cap.
func (s *SQLiteStore) searchCJKLikeFallback(ctx context.Context, opts SearchOptions) ([]SearchResult, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, nil
	}

	entityAnchors, entityStrict := bm25.QueryAnchors(normalizeKnowledgeLexicalText(query))
	if !entityStrict {
		entityAnchors = nil
	}

	var terms []string
	const maxTotalTerms = 12
	if len(entityAnchors) > 0 {
		// Name-like queries search the anchors themselves. Single-character OR
		// would treat 奇 from 奇安信 as evidence for 奇强.
		terms = append(terms, entityAnchors...)
	} else if containsNoSpaceScriptRunes(query) {
		seen := make(map[string]struct{})
		addTerm := func(t string) bool {
			t = strings.TrimSpace(t)
			if t == "" {
				return false
			}
			key := strings.ToLower(t)
			if _, ok := seen[key]; ok {
				return false
			}
			seen[key] = struct{}{}
			terms = append(terms, t)
			return len(terms) >= maxTotalTerms
		}

		// Source 1 (highest priority): Latin/alphanumeric words in mixed queries
		// plus gse multi-char compound words and CJK bigrams from the query.
		queryLower := strings.ToLower(query)
		for _, field := range strings.Fields(query) {
			field = strings.Trim(field, `"'()[]{}.,;:!?，。；：！？`)
			if len([]rune(field)) >= 2 && !containsNoSpaceScriptRunes(field) {
				if addTerm(field) {
					break
				}
			}
		}
		if len(terms) < maxTotalTerms {
			tokens := append(bm25.Tokenize(query), scriptNGrams(query, 2)...)
			for _, t := range tokens {
				t = strings.TrimSpace(t)
				if t == "" || len([]rune(t)) < 2 {
					continue
				}
				if !strings.Contains(queryLower, strings.ToLower(t)) {
					continue
				}
				if addTerm(t) {
					break
				}
			}
		}

		// Source 2 (recall net): individual non-stop CJK characters so LIKE '%书%'
		// still matches "书籍" when compound words don't match verbatim.
		if len(terms) < maxTotalTerms {
			for _, r := range query {
				if isNoSpaceScriptRune(r) && !isCJKStopChar(r) {
					if addTerm(string(r)) {
						break
					}
				}
			}
		}
	}
	if len(terms) == 0 {
		terms = []string{query}
	}
	if len(terms) > maxTotalTerms {
		terms = terms[:maxTotalTerms]
	}

	// Split terms by length for precision control:
	// - multiCharTerms (≥2 chars): higher precision, used for cards/facts LIKE
	// - allTerms (including single CJK chars): higher recall, used for nodes LIKE
	var multiCharTerms []string
	for _, t := range terms {
		if len([]rune(t)) >= 2 {
			multiCharTerms = append(multiCharTerms, t)
		}
	}
	if len(multiCharTerms) == 0 {
		multiCharTerms = terms
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 5
	}

	results := make([]SearchResult, 0, limit)
	resultTypes := normalizeSearchResultTypes(opts.ResultTypes)

	// Build OR-based LIKE conditions for given terms and columns.
	// Entity anchors are ANDed: every span must occur, while each span may
	// sit in any of the searched columns (or source labels).
	buildLikeWhereWith := func(columns []string, termsToUse []string, includeLabels bool) (string, []interface{}) {
		if len(entityAnchors) > 0 {
			return likeAllAnchorsWhereWithLabels(columns, entityAnchors, includeLabels)
		}
		var conditions []string
		var args []interface{}
		for _, term := range termsToUse {
			pattern := "%" + escapeLikePattern(term) + "%"
			for _, col := range columns {
				conditions = append(conditions, col+" LIKE ? ESCAPE '\\'")
				args = append(args, pattern)
			}
			if includeLabels {
				conditions = append(conditions, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = s.id AND sl.label LIKE ? ESCAPE '\\')")
				args = append(args, pattern)
			}
		}
		return "(" + strings.Join(conditions, " OR ") + ")", args
	}

	// Search cards by claim/title/summary/source metadata LIKE — use multi-char terms only
	if wantsSearchType(resultTypes, "card") {
		committed := len(results)
		likeExpr, likeArgs := buildLikeWhereWith([]string{"c.claim", "c.title", "c.summary", "COALESCE(s.title, '')", "COALESCE(s.relative_path, '')"}, multiCharTerms, true)
		cardWhere := []string{likeExpr, "NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)", "COALESCE(c.invalid_at, '') = ''"}
		cardArgs := append([]interface{}{}, likeArgs...)
		cardWhere, cardArgs = appendSearchFilters(cardWhere, cardArgs, "s", opts)
		cardArgs = append(cardArgs, limit)
		cardQuery := `SELECT c.id, COALESCE(c.node_id, ''), c.title, c.claim, c.summary,
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at
		FROM knowledge_cards c
		JOIN knowledge_sources s ON s.id = c.source_id
		WHERE ` + strings.Join(cardWhere, " AND ") + ` ORDER BY c.importance DESC, c.updated_at DESC, c.id ASC LIMIT ?`
		rows, err := s.db.QueryContext(ctx, cardQuery, cardArgs...)
		if err != nil {
			return finishedRecall(results[:committed], err)
		}
		for rows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			if err := rows.Scan(&result.CardID, &result.NodeID, &result.CardTitle, &result.Claim, &result.Summary,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
				_ = rows.Close()
				return finishedRecall(results[:committed], err)
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "card"
			result.Snippet = result.Claim
			result.Score = 2.0 // LIKE fallback gets a fixed moderate score
			result.Citation = formatResultCitation(result)
			results = append(results, result)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return finishedRecall(results[:committed], err)
		}
	}

	// Search facts by subject/object LIKE — use multi-char terms only for precision
	if wantsSearchType(resultTypes, "fact") {
		committed := len(results)
		likeExpr, likeArgs := buildLikeWhereWith([]string{"f.subject", "f.object"}, multiCharTerms, false)
		factWhere := []string{likeExpr, "NOT EXISTS (SELECT 1 FROM knowledge_card_suppressions kcs WHERE kcs.card_id = c.id)", "COALESCE(f.invalid_at, '') = ''"}
		factArgs := append([]interface{}{}, likeArgs...)
		factWhere, factArgs = appendSearchFilters(factWhere, factArgs, "s", opts)
		factArgs = append(factArgs, limit)
		factQuery := `SELECT f.id, f.card_id, f.subject, f.predicate, f.object, c.title, COALESCE(c.node_id, ''), c.claim, c.summary,
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at
		FROM knowledge_facts f
		JOIN knowledge_cards c ON c.id = f.card_id
		JOIN knowledge_sources s ON s.id = f.source_id
		WHERE ` + strings.Join(factWhere, " AND ") + ` ORDER BY f.confidence DESC, f.id ASC LIMIT ?`
		rows, err := s.db.QueryContext(ctx, factQuery, factArgs...)
		if err != nil {
			return finishedRecall(results[:committed], err)
		}
		for rows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			if err := rows.Scan(&result.FactID, &result.CardID, &result.Subject, &result.Predicate, &result.Object, &result.CardTitle, &result.NodeID, &result.Claim, &result.Summary,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
				_ = rows.Close()
				return finishedRecall(results[:committed], err)
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "fact"
			result.Snippet = strings.TrimSpace(result.Subject + " " + result.Predicate + " " + result.Object)
			result.Score = 2.0
			result.Citation = formatResultCitation(result)
			results = append(results, result)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return finishedRecall(results[:committed], err)
		}
	}

	// Search nodes by text/title/source metadata/labels LIKE — rank in SQL by
	// weighted term matches (multi-char = 3, single-char = 1) so LIMIT never
	// cuts off strong multi-term hits behind arbitrary page-1 single-char hits.
	if wantsSearchType(resultTypes, "node") {
		committed := len(results)
		nodeLimit := limit
		if nodeLimit < 3 {
			nodeLimit = 3
		}
		nodeCols := []string{"n.text", "n.title", "COALESCE(s.title, '')", "COALESCE(s.relative_path, '')", "COALESCE(s.topic_hint, '')"}
		likeExpr, likeArgs := buildLikeWhereWith(nodeCols, terms, true)
		nodeWhere := []string{likeExpr}
		nodeArgs := append([]interface{}{}, likeArgs...)
		nodeWhere, nodeArgs = appendSearchFilters(nodeWhere, nodeArgs, "s", opts)
		orderExpr := "n.page ASC, n.id ASC"
		if len(entityAnchors) == 0 && len(terms) > 1 {
			rankExprs := make([]string, 0, len(terms)*2)
			for _, term := range terms {
				pattern := "%" + escapeLikePattern(term) + "%"
				nodeW := 2
				metaW := 1
				if len([]rune(term)) >= 2 {
					nodeW = 6
					metaW = 2
				}
				rankExprs = append(rankExprs, "CASE WHEN (n.text LIKE ? ESCAPE '\\' OR n.title LIKE ? ESCAPE '\\') THEN "+strconv.Itoa(nodeW)+" ELSE 0 END")
				nodeArgs = append(nodeArgs, pattern, pattern)
				rankExprs = append(rankExprs, "CASE WHEN (COALESCE(s.title, '') LIKE ? ESCAPE '\\' OR COALESCE(s.relative_path, '') LIKE ? ESCAPE '\\' OR COALESCE(s.topic_hint, '') LIKE ? ESCAPE '\\' OR EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = s.id AND sl.label LIKE ? ESCAPE '\\')) THEN "+strconv.Itoa(metaW)+" ELSE 0 END")
				nodeArgs = append(nodeArgs, pattern, pattern, pattern, pattern)
			}
			orderExpr = "(" + strings.Join(rankExprs, " + ") + ") DESC, n.page ASC, n.id ASC"
		}
		nodeArgs = append(nodeArgs, nodeLimit)
		nodeQuery := `SELECT n.id, n.title, n.type, n.text, n.page,
		s.id, s.kind, s.uri, s.canonical_uri, s.title, s.author, s.site_name, s.published_at, s.fetched_at, s.content_hash,
		s.owner_id, s.tenant_id, s.project_path, s.topic_hint, s.source_trust, s.batch_id, s.relative_path, s.status, s.error_message, s.created_at, s.updated_at
		FROM document_nodes n
		JOIN knowledge_sources s ON s.id = n.source_id
		WHERE ` + strings.Join(nodeWhere, " AND ") + ` ORDER BY ` + orderExpr + ` LIMIT ?`
		rows, err := s.db.QueryContext(ctx, nodeQuery, nodeArgs...)
		if err != nil {
			return finishedRecall(results[:committed], err)
		}
		for rows.Next() {
			var result SearchResult
			var source Source
			var publishedAt, fetchedAt, createdAt, updatedAt string
			var nodeText string
			if err := rows.Scan(&result.NodeID, &result.NodeTitle, &result.NodeType, &nodeText, &result.Page,
				&source.ID, &source.Kind, &source.URI, &source.CanonicalURI, &source.Title, &source.Author, &source.SiteName, &publishedAt, &fetchedAt,
				&source.ContentHash, &source.OwnerID, &source.TenantID, &source.ProjectPath, &source.TopicHint, &source.SourceTrust, &source.BatchID, &source.RelativePath,
				&source.Status, &source.ErrorMessage, &createdAt, &updatedAt); err != nil {
				_ = rows.Close()
				return finishedRecall(results[:committed], err)
			}
			source.PublishedAt = parseTime(publishedAt)
			source.FetchedAt = parseTime(fetchedAt)
			source.CreatedAt = parseTime(createdAt)
			source.UpdatedAt = parseTime(updatedAt)
			result.Source = source
			result.ResultType = "node"
			result.Snippet = nodeText
			nodeHaystack := strings.ToLower(nodeText + "\n" + result.NodeTitle)
			metaHaystack := strings.ToLower(strings.Join([]string{source.Title, source.RelativePath, source.TopicHint}, "\n"))
			matchScore := 0.0
			for _, term := range terms {
				lt := strings.ToLower(term)
				if strings.Contains(nodeHaystack, lt) {
					if len([]rune(term)) >= 2 {
						matchScore += 0.30
					} else {
						matchScore += 0.08
					}
				} else if strings.Contains(metaHaystack, lt) {
					if len([]rune(term)) >= 2 {
						matchScore += 0.08
					} else {
						matchScore += 0.02
					}
				}
			}
			if matchScore > 0.90 {
				matchScore = 0.90
			}
			result.Score = 1.0 + matchScore
			result.Citation = formatResultCitation(result)
			results = append(results, result)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return finishedRecall(results[:committed], err)
		}
	}

	return results, nil
}

func likeAllAnchorsWhereWithLabels(columns, anchors []string, includeLabels bool) (string, []interface{}) {
	groups := make([]string, 0, len(anchors))
	args := make([]interface{}, 0, len(anchors)*(len(columns)+1))
	for _, anchor := range anchors {
		conds := make([]string, 0, len(columns)+1)
		pattern := "%" + escapeLikePattern(anchor) + "%"
		for _, col := range columns {
			conds = append(conds, col+" LIKE ? ESCAPE '\\'")
			args = append(args, pattern)
		}
		if includeLabels {
			conds = append(conds, "EXISTS (SELECT 1 FROM knowledge_source_labels sl WHERE sl.source_id = s.id AND sl.label LIKE ? ESCAPE '\\')")
			args = append(args, pattern)
		}
		groups = append(groups, "("+strings.Join(conds, " OR ")+")")
	}
	if len(groups) == 0 {
		return "", nil
	}
	return strings.Join(groups, " AND "), args
}

// escapeLikePattern makes a user-supplied term literal in a SQLite LIKE
// expression whose escape character is backslash. It is intentionally kept
// separate from SQL parameter binding: binding prevents injection, but LIKE
// still assigns wildcard meaning to '%' and '_'.
func likeAllAnchorsWhere(columns, anchors []string) (string, []interface{}) {
	groups := make([]string, 0, len(anchors))
	args := make([]interface{}, 0, len(anchors)*len(columns))
	for _, anchor := range anchors {
		conds := make([]string, 0, len(columns))
		pattern := "%" + escapeLikePattern(anchor) + "%"
		for _, col := range columns {
			conds = append(conds, col+" LIKE ? ESCAPE '\\'")
			args = append(args, pattern)
		}
		groups = append(groups, "("+strings.Join(conds, " OR ")+")")
	}
	if len(groups) == 0 {
		return "", nil
	}
	return strings.Join(groups, " AND "), args
}

func escapeLikePattern(term string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(term)
}

// extractLikeSnippet extracts a context window around the first occurrence of any
// search term in the full text. Returns up to windowRunes characters centered on
// the match. This provides the LLM with relevant evidence from the original
// document text that may have been lost during distillation into cards/facts.
func extractLikeSnippet(text string, terms []string, windowRunes int) string {
	if text == "" || len(terms) == 0 {
		return ""
	}
	textLower := strings.ToLower(text)
	textRunes := []rune(text)
	bestPos := -1
	for _, term := range terms {
		pos := strings.Index(textLower, strings.ToLower(term))
		if pos >= 0 {
			// Convert byte position to rune position
			runePos := len([]rune(text[:pos]))
			if bestPos < 0 || runePos < bestPos {
				bestPos = runePos
			}
		}
	}
	if bestPos < 0 {
		// No term found in text — return tail as fallback (often has summary info)
		if len(textRunes) <= windowRunes {
			return text
		}
		start := len(textRunes) - windowRunes
		return "..." + string(textRunes[start:])
	}
	// Center the window around the match position
	half := windowRunes / 2
	start := bestPos - half
	if start < 0 {
		start = 0
	}
	end := start + windowRunes
	if end > len(textRunes) {
		end = len(textRunes)
		start = end - windowRunes
		if start < 0 {
			start = 0
		}
	}
	snippet := string(textRunes[start:end])
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(textRunes) {
		snippet = snippet + "..."
	}
	return snippet
}

func normalizeSource(source Source) Source {
	now := time.Now().UTC()
	if source.ID == "" {
		source.ID = NewID("ksrc")
	}
	if source.Kind == "" {
		source.Kind = SourceKindText
	}
	if source.Status == "" {
		source.Status = StatusPending
	}
	if source.ContentHash == "" {
		source.ContentHash = sha256String(source.URI + "\x00" + source.Kind)
	}
	if source.FetchedAt.IsZero() {
		source.FetchedAt = now
	}
	if source.CreatedAt.IsZero() {
		source.CreatedAt = now
	}
	if source.UpdatedAt.IsZero() {
		source.UpdatedAt = now
	}
	if source.SourceTrust <= 0 {
		source.SourceTrust = 0.5
	}
	return source
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, value)
	return t
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
