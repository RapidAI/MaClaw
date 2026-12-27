package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	_ "modernc.org/sqlite"
)

// The cloud knowledge mirror, read side.
//
// The person's own computer publishes its notes to the Hub whenever they
// change (guiapp/knowledge_cloud_sync.go). This side pulls that mirror into
// the library the bots search, so a bot that cannot reach the computer still
// knows what the person wrote on it — which computer it was written on
// included.
//
// The pull is automatic and runs on a timer: nothing is imported by hand.
// A desktop that already has the current mirror does not download it again
// (the Hub answers "not modified"), and a note that did not change is not
// written again.

const (
	// knowledgeCloudSyncInterval is how often the mirror is pulled.
	knowledgeCloudSyncInterval = 60 * time.Second
	// knowledgeCloudSyncFirstDelay lets the service finish its startup
	// before the first pull.
	knowledgeCloudSyncFirstDelay = 45 * time.Second
	// knowledgeCloudSyncPath is the Hub route that keeps the mirror.
	knowledgeCloudSyncPath = "/api/knowledge/cloud/package"
	// knowledgeCloudSyncStateFile is the legacy JSON state filename (migrated once to SQLite).
	knowledgeCloudSyncStateFile = "knowledge_cloud_sync.json"
	// knowledgeCloudSyncDBFile stores mirror pull bookkeeping in SQLite relational tables.
	knowledgeCloudSyncDBFile = "knowledge_cloud_sync.db"
	// knowledgeCloudSyncDigestHeader carries the mirror digest.
	knowledgeCloudSyncDigestHeader = "X-Maclaw-Knowledge-Digest"
)

// knowledgeCloudSyncEnvelope is the wire shape of the mirror.
type knowledgeCloudEnvelope struct {
	MachineID   string           `json:"machine_id,omitempty"`
	PublishedAt string           `json:"published_at,omitempty"`
	Package     knowledgePackage `json:"package"`
}

// knowledgeCloudSyncState is what this desktop remembers about the mirror it
// already imported. Imported maps a source id to the state of that note when
// it was imported, so an unchanged note is not written again.
type knowledgeCloudSyncState struct {
	Digest    string            `json:"digest,omitempty"`
	Imported  map[string]string `json:"imported,omitempty"`
	UpdatedAt string            `json:"updated_at,omitempty"`
}

// knowledgeCloudSyncCoordinator pulls the mirror for every account that has
// Hub credentials.
type knowledgeCloudSyncCoordinator struct {
	svc      *agentservice.Service
	store    *knowledge.SQLiteStore
	stopCh   chan struct{}
	wg       sync.WaitGroup
	disabled bool

	mu           sync.Mutex
	running      bool
	lastRunAt    time.Time
	lastError    string
	lastImported int
}

// startKnowledgeCloudSync starts the puller. It is a no-op when the
// operator turned it off.
func startKnowledgeCloudSync(svc *agentservice.Service, store *knowledge.SQLiteStore) *knowledgeCloudSyncCoordinator {
	if svc == nil || store == nil {
		return nil
	}
	disabled := false
	if v := strings.TrimSpace(os.Getenv("MACLAW_KNOWLEDGE_CLOUD_SYNC")); v == "off" || v == "0" || strings.EqualFold(v, "false") {
		disabled = true
	}
	c := &knowledgeCloudSyncCoordinator{
		svc:      svc,
		store:    store,
		stopCh:   make(chan struct{}),
		disabled: disabled,
	}
	if disabled {
		log.Printf("[knowledge-cloud-sync] disabled via MACLAW_KNOWLEDGE_CLOUD_SYNC")
		return c
	}
	c.wg.Add(1)
	go c.loop()
	log.Printf("[knowledge-cloud-sync] started")
	return c
}

// Stop ends the puller.
func (c *knowledgeCloudSyncCoordinator) Stop() {
	if c == nil {
		return
	}
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}
	c.wg.Wait()
}

func (c *knowledgeCloudSyncCoordinator) loop() {
	defer c.wg.Done()
	timer := time.NewTimer(knowledgeCloudSyncFirstDelay)
	defer timer.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		stopWatchDone := make(chan struct{})
		go func() {
			select {
			case <-c.stopCh:
				cancel()
			case <-stopWatchDone:
			}
		}()
		if err := c.syncAll(ctx); err != nil {
			log.Printf("[knowledge-cloud-sync] cycle: %v", err)
		}
		close(stopWatchDone)
		cancel()
		select {
		case <-c.stopCh:
			return
		default:
		}
		timer.Reset(knowledgeCloudSyncInterval)
	}
}

// syncAll pulls the mirror for every account that has Hub credentials.
func (c *knowledgeCloudSyncCoordinator) syncAll(ctx context.Context) error {
	if c == nil || c.disabled {
		return nil
	}
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return nil
	}
	c.running = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.running = false
		c.lastRunAt = time.Now().UTC()
		c.mu.Unlock()
	}()

	users, err := c.svc.ListAllUsers(ctx, agentservice.ListAllUsersAdminInput{})
	if err != nil {
		c.setError(err)
		return err
	}
	var firstErr error
	imported := 0
	for _, u := range users {
		select {
		case <-c.stopCh:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if u.Status != agentservice.UserStatusActive {
			continue
		}
		p := agentservice.Principal{TenantID: u.TenantID, UserID: u.ID}
		count, err := c.syncUser(ctx, p)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			c.setError(err)
			continue
		}
		imported += count
	}
	c.mu.Lock()
	c.lastImported = imported
	if firstErr == nil {
		c.lastError = ""
	}
	c.mu.Unlock()
	return firstErr
}

func (c *knowledgeCloudSyncCoordinator) setError(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	c.lastError = err.Error()
	c.mu.Unlock()
}

// syncUser pulls the mirror of one account and writes the notes that changed
// into the local library. It returns how many notes were written.
func (c *knowledgeCloudSyncCoordinator) syncUser(ctx context.Context, p agentservice.Principal) (int, error) {
	if c == nil || c.svc == nil || c.store == nil {
		return 0, nil
	}
	cfg, err := c.svc.GetUserConfig(ctx, p)
	if err != nil {
		return 0, err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.AppConfig.RemoteHubURL), "/")
	token := strings.TrimSpace(cfg.AppConfig.RemoteViewerToken)
	if hubURL == "" || token == "" {
		// No Hub credentials: there is no mirror to read.
		return 0, nil
	}
	state := loadKnowledgeCloudSyncState(c.svc.UserDataRoot(p))

	env, digest, notModified, err := fetchKnowledgeCloudMirror(ctx, hubURL, token, state.Digest)
	if err != nil {
		return 0, err
	}
	if notModified {
		return 0, nil
	}
	if env == nil || (len(env.Package.Sources) == 0 && len(state.Imported) == 0) {
		return 0, nil
	}

	owner := knowledgeCloudMirrorOwner(env, cfg.AppConfig.RemoteTenantID, cfg.AppConfig.RemoteUserID)
	tenant := strings.TrimSpace(env.Package.Manifest.TenantID)
	if tenant == "" {
		tenant = strings.TrimSpace(cfg.AppConfig.RemoteTenantID)
	}

	// Only the notes that changed are written again. A mirror that is
	// re-imported whole every minute would rewrite the whole library every
	// minute.
	changed := make([]knowledge.PackageSource, 0, len(env.Package.Sources))
	live := make(map[string]bool, len(env.Package.Sources))
	for _, item := range env.Package.Sources {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		live[id] = true
		fingerprint := knowledgeCloudSourceFingerprint(item)
		if strings.TrimSpace(state.Imported[id]) == fingerprint {
			continue
		}
		changed = append(changed, knowledge.PackageSource{
			ID:               item.ID,
			Kind:             item.Kind,
			URI:              item.URI,
			CanonicalURI:     item.CanonicalURI,
			Title:            item.Title,
			TopicHint:        item.TopicHint,
			Labels:           item.Labels,
			Content:          item.Content,
			ContentTruncated: item.ContentTruncated,
			MachineID:        item.MachineID,
		})
	}

	// A note the person deleted must not keep answering the bot.
	removed := make([]string, 0)
	for id := range state.Imported {
		if !live[id] {
			removed = append(removed, id)
		}
	}
	sort.Strings(removed)
	hadDeleteFailure := false
	for _, id := range removed {
		if err := c.store.DeleteSource(ctx, id); err != nil {
			log.Printf("[knowledge-cloud-sync] could not remove the deleted note %s: %v", id, err)
			hadDeleteFailure = true
			continue
		}
		delete(state.Imported, id)
	}

	written := 0
	failedIDs := map[string]bool{}
	hadImportFailure := false
	if len(changed) > 0 {
		result := knowledge.ImportPackageSources(ctx, c.store, changed, knowledge.PackageImportOptions{
			OwnerID:          owner,
			TenantID:         tenant,
			TopicHint:        "knowledge cloud mirror",
			RootPath:         "cloud://knowledge-cloud-mirror",
			KeepSourceIDs:    true,
			PerSourceTimeout: 30 * time.Second,
		})
		written = result.Imported
		if result.Failed > 0 {
			hadImportFailure = true
			for _, failedID := range result.FailedSourceIDs {
				failedIDs[strings.TrimSpace(failedID)] = true
			}
		}
		for _, warning := range result.Warnings {
			log.Printf("[knowledge-cloud-sync] %s", warning)
		}
	}

	if state.Imported == nil {
		state.Imported = map[string]string{}
	}
	for _, item := range env.Package.Sources {
		id := strings.TrimSpace(item.ID)
		if id == "" || failedIDs[id] {
			continue
		}
		state.Imported[id] = knowledgeCloudSourceFingerprint(item)
	}
	// Only advance the mirror digest when every changed item and deletion succeeded;
	// otherwise keep the previous digest so the next pull retries failed notes.
	if !hadImportFailure && !hadDeleteFailure {
		state.Digest = digest
	}
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	saveKnowledgeCloudSyncState(c.svc.UserDataRoot(p), state)
	return written, nil
}

// knowledgeCloudMirrorOwner is the identity the mirrored notes belong to.
// The notes are the person's own, so they are filed under the person's Hub
// account — the identity the bot's cloud search asks under.
func knowledgeCloudMirrorOwner(env *knowledgeCloudEnvelope, fallbackTenant, fallbackUser string) string {
	if env != nil {
		if owner := strings.TrimSpace(env.Package.Manifest.OwnerID); owner != "" {
			return owner
		}
	}
	return strings.TrimSpace(fallbackUser)
}

// knowledgeCloudSourceFingerprint says whether a note changed.
func knowledgeCloudSourceFingerprint(item knowledgePackageSource) string {
	return strings.TrimSpace(item.UpdatedAt) + "|" + strings.TrimSpace(item.ContentHash) + "|" + strings.TrimSpace(item.Title)
}

// fetchKnowledgeCloudMirror reads the mirror of one account. It answers
// "not modified" when this desktop already has the current mirror.
func fetchKnowledgeCloudMirror(ctx context.Context, hubURL, token, digest string) (*knowledgeCloudEnvelope, string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+knowledgeCloudSyncPath, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", knowledgeShareAuthorizationHeader(token, ""))
	if strings.TrimSpace(digest) != "" {
		req.Header.Set("If-None-Match", digest)
	}
	client := remote.NewHubHTTPClient()
	client.Timeout = 60 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, digest, true, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		// Nothing published yet: the person has no mirror.
		return nil, "", false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, "", false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", false, fmt.Errorf("hub returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var env knowledgeCloudEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, "", false, fmt.Errorf("decode the knowledge cloud mirror: %w", err)
	}
	newDigest := strings.TrimSpace(resp.Header.Get(knowledgeCloudSyncDigestHeader))
	if newDigest == "" {
		newDigest = digest
	}
	return &env, newDigest, false, nil
}

// knowledgeCloudSyncStatePath is the legacy JSON state path (one-time migration source).
func knowledgeCloudSyncStatePath(dataRoot string) string {
	return filepath.Join(dataRoot, knowledgeCloudSyncStateFile)
}

func knowledgeCloudSyncDBPath(dataRoot string) string {
	return filepath.Join(dataRoot, knowledgeCloudSyncDBFile)
}

func openKnowledgeCloudSyncDB(dataRoot string) (*sql.DB, error) {
	path := knowledgeCloudSyncDBPath(dataRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`PRAGMA busy_timeout=5000`,
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_items (
			source_id TEXT PRIMARY KEY,
			fingerprint TEXT NOT NULL
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return db, nil
}

// loadKnowledgeCloudSyncState reads the mirror bookkeeping from SQLite,
// migrating a legacy knowledge_cloud_sync.json file once if present.
func loadKnowledgeCloudSyncState(dataRoot string) knowledgeCloudSyncState {
	state := knowledgeCloudSyncState{Imported: map[string]string{}}
	if strings.TrimSpace(dataRoot) == "" {
		return state
	}
	db, err := openKnowledgeCloudSyncDB(dataRoot)
	if err != nil {
		return state
	}
	defer db.Close()

	hasData := false
	metaRows, err := db.Query(`SELECT key, value FROM knowledge_cloud_sync_meta`)
	if err == nil {
		for metaRows.Next() {
			var k, v string
			if scanErr := metaRows.Scan(&k, &v); scanErr == nil {
				hasData = true
				switch k {
				case "digest":
					state.Digest = v
				case "updated_at":
					state.UpdatedAt = v
				}
			}
		}
		_ = metaRows.Close()
	}
	itemRows, err := db.Query(`SELECT source_id, fingerprint FROM knowledge_cloud_sync_items`)
	if err == nil {
		for itemRows.Next() {
			var id, fp string
			if scanErr := itemRows.Scan(&id, &fp); scanErr == nil && strings.TrimSpace(id) != "" {
				hasData = true
				state.Imported[id] = fp
			}
		}
		_ = itemRows.Close()
	}
	if hasData {
		return state
	}
	// One-time read-only migration from legacy JSON file, then archive it.
	legacyPath := knowledgeCloudSyncStatePath(dataRoot)
	raw, readErr := os.ReadFile(legacyPath)
	if readErr != nil {
		return state
	}
	var legacy knowledgeCloudSyncState
	if unmarshalErr := json.Unmarshal(raw, &legacy); unmarshalErr != nil {
		return state
	}
	if legacy.Imported == nil {
		legacy.Imported = map[string]string{}
	}
	if saveErr := saveKnowledgeCloudSyncStateToDB(db, legacy); saveErr == nil {
		_ = os.Rename(legacyPath, legacyPath+".migrated")
	}
	return legacy
}

// saveKnowledgeCloudSyncState writes the mirror bookkeeping into SQLite relational tables.
func saveKnowledgeCloudSyncState(dataRoot string, state knowledgeCloudSyncState) {
	if strings.TrimSpace(dataRoot) == "" {
		return
	}
	if state.Imported == nil {
		state.Imported = map[string]string{}
	}
	db, err := openKnowledgeCloudSyncDB(dataRoot)
	if err != nil {
		log.Printf("[knowledge-cloud-sync] could not open mirror state db: %v", err)
		return
	}
	defer db.Close()
	if err := saveKnowledgeCloudSyncStateToDB(db, state); err != nil {
		log.Printf("[knowledge-cloud-sync] could not save the mirror state: %v", err)
	}
}

func saveKnowledgeCloudSyncStateToDB(db *sql.DB, state knowledgeCloudSyncState) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO knowledge_cloud_sync_meta(key, value) VALUES ('digest', ?), ('updated_at', ?)`, state.Digest, state.UpdatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM knowledge_cloud_sync_items`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO knowledge_cloud_sync_items(source_id, fingerprint) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, fp := range state.Imported {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, err := stmt.Exec(id, fp); err != nil {
			return err
		}
	}
	return tx.Commit()
}