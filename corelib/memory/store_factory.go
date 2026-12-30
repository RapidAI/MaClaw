package memory

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// StoreMode controls which backend and sync configuration to use.
type StoreMode string

const (
	// StoreModeJSON uses JSON file persistence (legacy, no cross-instance sync).
	// Kept for tests and for MACLAW_MEMORY_BACKEND=json. New hosts should not
	// select it: rows belong in SQLite with indexed fields.
	StoreModeJSON StoreMode = "json"

	// StoreModeSQLite uses SQLite WAL persistence with cross-instance sync.
	StoreModeSQLite StoreMode = "sqlite"

	// StoreModeAuto stores rows in SQLite. Set MACLAW_MEMORY_BACKEND=json to
	// keep the legacy single-file store.
	StoreModeAuto StoreMode = ""
)

// DataDirStoreDir returns the canonical long-term memory directory under a
// host data directory. GUI, TUI, and MaClawSrv should use this helper instead
// of spelling their own "memory" subdirectory convention.
func DataDirStoreDir(dataDir string) string {
	return filepath.Join(dataDir, "memory")
}

// OpenDataDirStore opens the canonical memory store for a host data directory.
// Optional legacy JSON paths are seeded into the canonical store when no shared
// store exists yet.
func OpenDataDirStore(dataDir string, mode StoreMode, legacyJSONPaths ...string) (*Store, error) {
	dir := DataDirStoreDir(dataDir)
	legacyJSONPaths = append([]string{filepath.Join(dataDir, "memories.json")}, legacyJSONPaths...)
	if err := prepareDataDirStoreDir(dataDir, dir, mode); err != nil {
		return nil, err
	}
	return NewStoreWithModeAndLegacyJSON(dir, mode, legacyJSONPaths...)
}

func prepareDataDirStoreDir(dataDir, dir string, mode StoreMode) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("memory: mkdir %s: %w", dir, err)
	}
	if mode == StoreModeJSON || canonicalStoreExists(dir) {
		return nil
	}
	return copyLegacySQLiteStore(dataDir, dir)
}

func canonicalStoreExists(dir string) bool {
	for _, name := range []string{"memory.db", "memories.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func copyLegacySQLiteStore(dataDir, dir string) error {
	legacyDB := filepath.Join(dataDir, "memory.db")
	if _, err := os.Stat(legacyDB); err != nil {
		return nil
	}
	if err := copyFileIfExists(legacyDB, filepath.Join(dir, "memory.db")); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := copyFileIfExists(legacyDB+suffix, filepath.Join(dir, "memory.db"+suffix)); err != nil {
			return err
		}
	}
	return nil
}

func copyFileIfExists(src, dst string) error {
	in, err := os.ReadFile(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("memory: read legacy store %s: %w", src, err)
	}
	if err := os.WriteFile(dst, in, 0o644); err != nil {
		return fmt.Errorf("memory: copy legacy store %s to %s: %w", src, dst, err)
	}
	return nil
}

// NewStoreWithMode creates a Store with the specified backend mode.
// For SQLite mode, the DB file is placed at {dir}/memory.db and sync is enabled.
// For JSON mode, the file is placed at {dir}/memories.json (legacy behavior).
//
// Parameters:
//   - dir: the directory for memory data (e.g. ~/.maclaw/memory/)
//   - mode: StoreModeJSON, StoreModeSQLite, or StoreModeAuto
//
// When mode is StoreModeAuto, SQLite is selected. MACLAW_MEMORY_BACKEND=json
// keeps the legacy file. An existing memory.db is always the live store when
// SQLite is selected; memories.json and partition files are imported once.
func NewStoreWithMode(dir string, mode StoreMode) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("memory: mkdir %s: %w", dir, err)
	}
	return newStoreWithPreparedDir(dir, mode)
}

// NewStoreWithModeAndLegacyJSON opens a managed memory store while seeding the
// canonical store directory from older JSON filenames when needed. This keeps
// host adapters such as GUI, TUI, and MaClawSrv on the same corelib StoreFactory
// without losing records written before the shared {dir}/memories.json or
// {dir}/memory.db layouts.
func NewStoreWithModeAndLegacyJSON(dir string, mode StoreMode, legacyJSONPaths ...string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("memory: mkdir %s: %w", dir, err)
	}
	if err := seedCanonicalJSONFromLegacy(dir, legacyJSONPaths...); err != nil {
		return nil, err
	}
	return newStoreWithPreparedDir(dir, mode)
}

func newStoreWithPreparedDir(dir string, mode StoreMode) (*Store, error) {
	resolvedMode := resolveMode(dir, mode)

	switch resolvedMode {
	case StoreModeSQLite:
		return newSQLiteStore(dir)
	default:
		return newJSONStore(dir)
	}
}

func seedCanonicalJSONFromLegacy(dir string, legacyJSONPaths ...string) error {
	if len(legacyJSONPaths) == 0 {
		return nil
	}
	jsonPath := filepath.Join(dir, "memories.json")
	if _, err := os.Stat(jsonPath); err == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.db")); err == nil {
		return nil
	}
	targetClean := filepath.Clean(jsonPath)
	for _, legacyPath := range legacyJSONPaths {
		legacyPath = filepath.Clean(legacyPath)
		if legacyPath == "" || legacyPath == "." || legacyPath == targetClean {
			continue
		}
		entries, err := loadLegacyJSON(legacyPath)
		if err != nil || len(entries) == 0 {
			continue
		}
		data, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return fmt.Errorf("memory: marshal legacy json %s: %w", legacyPath, err)
		}
		if err := os.WriteFile(jsonPath, data, 0o644); err != nil {
			return fmt.Errorf("memory: seed canonical json from %s: %w", legacyPath, err)
		}
		return nil
	}
	return nil
}

func resolveMode(_ string, mode StoreMode) StoreMode {
	if mode == StoreModeSQLite || mode == StoreModeJSON {
		return mode
	}
	if os.Getenv("MACLAW_MEMORY_BACKEND") == "json" {
		return StoreModeJSON
	}
	return StoreModeSQLite
}

func newSQLiteStore(dir string) (*Store, error) {
	dbPath := filepath.Join(dir, "memory.db")

	backend, err := NewSQLiteBackend(dbPath)
	if err != nil {
		return nil, fmt.Errorf("memory: sqlite backend: %w", err)
	}

	// Load entries from SQLite.
	entries, err := backend.LoadAll()
	if err != nil {
		backend.Close()
		return nil, fmt.Errorf("memory: load from sqlite: %w", err)
	}

	// Check if there's a legacy JSON file to migrate.
	jsonPath := filepath.Join(dir, "memories.json")
	if len(entries) == 0 {
		if legacyEntries, migErr := loadLegacyJSON(jsonPath); migErr == nil && len(legacyEntries) > 0 {
			// Migrate legacy entries to SQLite in a batch transaction.
			ptrs := make([]*Entry, len(legacyEntries))
			for i := range legacyEntries {
				ptrs[i] = &legacyEntries[i]
			}
			if err := backend.UpdateEntries(ptrs); err != nil {
				backend.Close()
				return nil, fmt.Errorf("memory: migrate entries: %w", err)
			}
			entries = legacyEntries
			// Rename legacy file.
			_ = os.Rename(jsonPath, jsonPath+".migrated")
			fmt.Printf("[memory] migrated %d entries from JSON to SQLite\n", len(entries))
		}
	}

	// Also check partition files.
	if len(entries) == 0 {
		pm := newPartitionManager(dir)
		if partEntries, ok := pm.loadPartitions(); ok && len(partEntries) > 0 {
			ptrs := make([]*Entry, len(partEntries))
			for i := range partEntries {
				ptrs[i] = &partEntries[i]
			}
			if err := backend.UpdateEntries(ptrs); err != nil {
				backend.Close()
				return nil, fmt.Errorf("memory: migrate partition entries: %w", err)
			}
			entries = partEntries
			// Rename partition files.
			for _, g := range partitionGroups {
				p := filepath.Join(dir, g.FileName)
				_ = os.Rename(p, p+".migrated")
			}
			fmt.Printf("[memory] migrated %d entries from partition files to SQLite\n", len(entries))
		}
	}

	// Create the Store with pre-loaded entries (skip the normal load path),
	// sharing sqliteBackend's single *sql.DB with ProjectIndex.
	store, err := newStoreFromEntries(dir, entries, backend.DB())
	if err != nil {
		backend.Close()
		return nil, err
	}

	// Wire up backend + sync.
	store.SetBackend(backend, SyncConfig{
		Enabled:    true,
		Interval:   DefaultSyncInterval,
		InstanceID: generateInstanceID(),
	})

	return store, nil
}

func newJSONStore(dir string) (*Store, error) {
	jsonPath := filepath.Join(dir, "memories.json")
	return NewStore(jsonPath)
}

// newStoreFromEntries creates a Store with pre-loaded entries, skipping
// the normal file-based load. Used by the SQLite path where entries are
// already loaded from the database.
func newStoreFromEntries(dir string, entries []Entry, sharedDB ...*sql.DB) (*Store, error) {
	// Use a dummy path (won't be used for persistence since backend handles it).
	dummyPath := filepath.Join(dir, "memories.json")

	var projIndex *ProjectIndex
	if len(sharedDB) > 0 && sharedDB[0] != nil {
		projIndex = NewProjectIndexWithDB(sharedDB[0], dir)
	} else {
		projIndex = NewProjectIndex(dir)
	}

	s := &Store{
		entries:        entries,
		path:           dummyPath,
		saveCh:         make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
		maxItems:       2000,
		bm25:           newBM25Index(),
		vecIndex:       newVectorIndex(),
		graph:          newMemoryGraph(),
		tmt:            NewTemporalTree(),
		projIndex:      projIndex,
		semanticGraph:  NewSemanticGraph(),
		entityIndex:    NewEntityIndex(),
		themeManager:   NewThemeManager(),
		queryEmbCache:  make(map[string]queryEmbeddingCacheEntry),
		queryEmbFlight: make(map[string]*queryEmbeddingFlight),
	}

	// Build indices from loaded entries.
	s.rebuildDerivedIndexesAtStartupLocked(false)

	// Initialize archive store.
	archivePath := filepath.Join(dir, "archive.json")
	archive, err := NewArchiveStore(archivePath)
	if err != nil {
		return nil, fmt.Errorf("memory: init archive: %w", err)
	}
	s.archive = archive
	if removed, err := s.ReconcileArchiveDuplicates(); err != nil {
		fmt.Printf("[memory] WARNING: reconcile archive duplicates: %v\n", err)
	} else if removed > 0 {
		fmt.Printf("[memory] reconciled %d active/archive duplicate entries\n", removed)
	}

	// SQLite stores still use the Store-level dirty/debounce loop for
	// maintenance paths that update several entries at once. flush() routes
	// dirty state through the configured backend instead of JSON files.
	go s.persistLoop()

	return s, nil
}

// loadLegacyJSON loads entries from a legacy memories.json file.
func loadLegacyJSON(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	var entries []Entry
	if err := jsonUnmarshalEntries(data, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func jsonUnmarshalEntries(data []byte, entries *[]Entry) error {
	return json.Unmarshal(data, entries)
}

// generateInstanceID creates a short random instance identifier.
func generateInstanceID() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("inst-%d", os.Getpid())
	}
	return "inst-" + hex.EncodeToString(buf[:])
}
