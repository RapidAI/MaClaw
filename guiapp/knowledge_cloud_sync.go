package guiapp

// Knowledge cloud sync: the person's own knowledge base on this computer is
// pushed into the account's MaClawSrv library (knowledgeMgr.AgentStore()), so
// an MBot can answer from it while this computer is offline. The live relay
// (local_knowledge_search) keeps working as before; this is the copy that
// makes the cloud half of that search tell the truth about what the person
// saved here.
//
// The design rests on one authoritative book: a local source id → cloud
// source id mapping in cloud-push-state.json. Additions are local rows the
// book does not know; updates are rows whose content hash moved; deletions
// are book rows whose local source is gone. Cloud-side content drift (an URL
// MaClawSrv re-fetched) is deliberately invisible to this book: reconciliation
// never compares against cloud content, only against what this computer
// pushed.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

const (
	knowledgeCloudSyncSettingsFileName = "knowledge/cloud-sync-settings.json"
	knowledgeCloudSyncStateFileName    = "knowledge/cloud-push-state.json"
	// knowledgeCloudSyncBodyLimit is how much of a hub relay answer this
	// client reads. MaClawSrv caps one scope at 5000 sanitized sources, so
	// the list can reach several megabytes.
	knowledgeCloudSyncBodyLimit = 24 << 20
	// knowledgeCloudSyncMinInterval batches bursts: a folder-watch import
	// lands as a wave of writes, and one reconcile after the wave is enough.
	knowledgeCloudSyncMinInterval = 2 * time.Minute
	// Backoff after failures: 5 minutes doubling to the cap.
	knowledgeCloudSyncRetryFloor = 5 * time.Minute
	knowledgeCloudSyncRetryCap   = 30 * time.Minute
	// Push pace: a few batches per cycle keeps the sync background-gentle on
	// a first run of a large library.
	knowledgeCloudSyncMaxBatchesPerCycle = 4
	knowledgeCloudSyncMaxSourcesPerBatch = 50
	knowledgeCloudSyncMaxBatchBytes      = 16 << 20
	// One source may map only if the cloud row carries this computer's name;
	// rows the store never named are not claimed (see the three-case origin
	// rule in AGENTS.md).
	knowledgeCloudSyncStateVersion = 1
)

// errKnowledgeCloudNotProvisioned says the Hub account has no MaClawSrv
// principal yet. It is a steady state, not an outage: the syncer waits and
// tries again on the next trigger.
var errKnowledgeCloudNotProvisioned = errors.New("云端知识库尚未开通（账号还没有 MaClawSrv 空间）")

// KnowledgeCloudSyncStatus is what the settings page shows.
type KnowledgeCloudSyncStatus struct {
	Enabled         bool      `json:"enabled"`
	MachineID       string    `json:"machine_id,omitempty"`
	Running         bool      `json:"running"`
	Mapped          int       `json:"mapped"`
	PendingPush     int       `json:"pending_push"`
	PendingDelete   int       `json:"pending_delete"`
	LastSyncAt      time.Time `json:"last_sync_at,omitempty"`
	LastReconcileAt time.Time `json:"last_reconcile_at,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
	LastErrorAt     time.Time `json:"last_error_at,omitempty"`
}

// knowledgeCloudSyncSettings is the persisted switch. A missing file means
// enabled: the sync is the default behaviour, and the settings file exists to
// turn it off.
type knowledgeCloudSyncSettings struct {
	Enabled bool `json:"enabled"`
}

// knowledgeCloudMapping is one line of the book: what this computer pushed
// and where it landed in the cloud library.
type knowledgeCloudMapping struct {
	CloudID     string    `json:"cloud_id"`
	ContentHash string    `json:"content_hash"`
	PushedAt    time.Time `json:"pushed_at"`
}

// knowledgeCloudHold is one copy the person removed from the shared library.
// The local note stays. Sync must not put that exact content back; a later
// edit (a different hash) is a different copy and syncs again.
type knowledgeCloudHold struct {
	ContentHash string `json:"content_hash"`
}

// knowledgeCloudTombstone is written when a cloud id leaves the list, before
// that mapping is deleted. It is not a hold. A later delete of the same cloud
// id consults it, and only the same local note with the same content hash
// becomes a hold. A disappearance the person did not withdraw still re-queues
// the push.
type knowledgeCloudTombstone struct {
	LocalID     string `json:"local_id"`
	ContentHash string `json:"content_hash"`
}

// knowledgeCloudSyncState is the book plus the status fields the settings
// page shows after a restart.
type knowledgeCloudSyncState struct {
	Version         int                              `json:"version"`
	MachineID       string                           `json:"machine_id"`
	Mappings        map[string]knowledgeCloudMapping `json:"mappings"`
	LastReconcileAt time.Time                        `json:"last_reconcile_at,omitempty"`
	LastSyncAt      time.Time                        `json:"last_sync_at,omitempty"`
	LastError       string                           `json:"last_error,omitempty"`
	LastErrorAt     time.Time                        `json:"last_error_at,omitempty"`
	PendingPush     int                              `json:"pending_push,omitempty"`
	PendingDelete   int                              `json:"pending_delete,omitempty"`
	// Holds is local source id → the content hash the person withdrew from
	// the shared library. Old books omit it.
	Holds map[string]knowledgeCloudHold `json:"holds,omitempty"`
	// LastCloud is cloud id → the local note that mapping named, written at
	// prune time. Old books omit it. It is not itself a hold.
	LastCloud map[string]knowledgeCloudTombstone `json:"last_cloud,omitempty"`
}

func (a *App) knowledgeCloudSyncSettingsPath() string {
	return filepath.Join(a.GetDataDir(), knowledgeCloudSyncSettingsFileName)
}

func (a *App) knowledgeCloudSyncStatePath() string {
	return filepath.Join(a.GetDataDir(), knowledgeCloudSyncStateFileName)
}

// rememberKnowledgeCloudWithdrawal writes the hold before the cloud row is
// deleted. The book is the only place a cloud id meets a local note. When
// prune has already dropped that line, the tombstone plus this computer's
// own notes is what still names the copy. A row this computer never mapped
// records nothing. Opening the library is required: a store error stops the
// delete, so a withdrawal is not lost as "nothing to hold".
func (a *App) rememberKnowledgeCloudWithdrawal(cloudID string) error {
	if a == nil {
		return nil
	}
	locals, err := a.knowledgeCloudWithdrawalLocals()
	if err != nil {
		return err
	}
	a.knowledgeCloudBookMu.Lock()
	defer a.knowledgeCloudBookMu.Unlock()
	path := a.knowledgeCloudSyncStatePath()
	state := loadKnowledgeCloudSyncState(path)
	if !knowledgeCloudNoteWithdrawal(&state, cloudID, locals) {
		return nil
	}
	return saveKnowledgeCloudSyncState(path, state)
}

// knowledgeCloudWithdrawalLocals lists the notes this computer can name.
// An empty machine id names nothing. Notes of another computer stay out.
func (a *App) knowledgeCloudWithdrawalLocals() ([]knowledge.Source, error) {
	store, err := a.openKnowledgeStore()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	machine := strings.TrimSpace(a.knowledgeMachineID())
	if machine == "" {
		return nil, nil
	}
	sources, machines, err := knowledgeCloudLocalSources(a.knowledgeContext(), store, nil, knowledgeCloudLocalPageSize)
	if err != nil {
		return nil, err
	}
	ours := make([]knowledge.Source, 0, len(sources))
	for _, source := range sources {
		named := strings.TrimSpace(source.MachineID)
		if named == "" {
			named = strings.TrimSpace(machines[source.ID])
		}
		if named != machine {
			continue
		}
		ours = append(ours, source)
	}
	return ours, nil
}

func loadKnowledgeCloudSyncSettings(path string) knowledgeCloudSyncSettings {
	enabled := knowledgeCloudSyncSettings{Enabled: true}
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		return enabled
	}
	if raw, readErr := os.ReadFile(path); readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		var parsed knowledgeCloudSyncSettings
		if json.Unmarshal(raw, &parsed) == nil {
			if writeKnowledgeCloudSyncSettingsSQLite(db, parsed) == nil {
				_ = os.Rename(path, path+".migrated")
			}
			return parsed
		}
	}
	if s, ok := readKnowledgeCloudSyncSettingsSQLite(db); ok {
		return s
	}
	return enabled
}

func saveKnowledgeCloudSyncSettings(path string, settings knowledgeCloudSyncSettings) error {
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		return err
	}
	return writeKnowledgeCloudSyncSettingsSQLite(db, settings)
}

func loadKnowledgeCloudSyncState(path string) knowledgeCloudSyncState {
	state := knowledgeCloudSyncState{Version: knowledgeCloudSyncStateVersion, Mappings: map[string]knowledgeCloudMapping{}}
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		return state
	}
	if raw, readErr := os.ReadFile(path); readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		var parsed knowledgeCloudSyncState
		if json.Unmarshal(raw, &parsed) == nil {
			if parsed.Mappings == nil {
				parsed.Mappings = map[string]knowledgeCloudMapping{}
			}
			if writeKnowledgeCloudSyncStateSQLite(db, parsed) == nil {
				_ = os.Rename(path, path+".migrated")
			}
			return parsed
		}
	}
	loaded, err := readKnowledgeCloudSyncStateSQLite(db)
	if err != nil {
		return state
	}
	return loaded
}

func saveKnowledgeCloudSyncState(path string, state knowledgeCloudSyncState) error {
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		return err
	}
	state.Version = knowledgeCloudSyncStateVersion
	return writeKnowledgeCloudSyncStateSQLite(db, state)
}

// knowledgeCloudSourceRow is one sanitized cloud source row. The relay strips
// content and file paths; id, machine attribution, hash, and status survive,
// and those are all the book needs.
type knowledgeCloudSourceRow struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	Title       string `json:"title,omitempty"`
	URI         string `json:"uri,omitempty"`
	Status      string `json:"status,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	MachineID   string `json:"machine_id,omitempty"`
}

// knowledgeCloudSourceList is the owner's cloud source list plus what the
// server said about its completeness. A truncated list is not evidence that
// the rows it does not show are gone.
type knowledgeCloudSourceList struct {
	Rows      []knowledgeCloudSourceRow
	Truncated bool
}

// knowledgeCloudJobStatus is the relay's view of one import job. Its result
// carries the cloud ids the package entries landed on: the server's own
// answer to "which cloud row is this note now".
type knowledgeCloudJobStatus struct {
	Status string `json:"status"`
	Result struct {
		Imported          int      `json:"imported"`
		Skipped           int      `json:"skipped"`
		Failed            int      `json:"failed"`
		Total             int      `json:"total"`
		ImportedSourceIDs []string `json:"imported_source_ids"`
		SkippedSourceIDs  []string `json:"skipped_source_ids"`
		FailedSourceIDs   []string `json:"failed_source_ids"`
		RetrySourceIDs    []string `json:"retry_source_ids"`
	} `json:"result"`
}

// knowledgeCloudSyncAPI is the hub relay surface. Tests stub it; production
// runs knowledgeCloudHubAPI over the viewer-authenticated hub routes.
type knowledgeCloudSyncAPI interface {
	ListSources(ctx context.Context) (knowledgeCloudSourceList, error)
	ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (jobID string, err error)
	JobStatus(ctx context.Context, jobID string) (knowledgeCloudJobStatus, error)
	DeleteSource(ctx context.Context, cloudID string) error
}

// knowledgeCloudHubAPI runs the relay calls against this app's Hub.
type knowledgeCloudHubAPI struct {
	app *App
}

func (k knowledgeCloudHubAPI) call(ctx context.Context, method, path, idempotencyKey string, body []byte, dest any) error {
	hub, viewer, err := k.app.fileCompanionHubLogin()
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, hub+path, reader)
	if err != nil {
		return err
	}
	fileCompanionShareAuthorize(req, viewer, "")
	req.Header.Set("X-Machine-Id", k.app.knowledgeMachineID())
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := fileCompanionDirectClient(90 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, knowledgeCloudSyncBodyLimit))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusPreconditionFailed {
			return errKnowledgeCloudNotProvisioned
		}
		msg := strings.TrimSpace(string(respBody))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return fmt.Errorf("hub 中继返回 %d: %s", resp.StatusCode, msg)
	}
	if dest == nil || len(respBody) == 0 {
		return nil
	}
	return json.Unmarshal(respBody, dest)
}

func (k knowledgeCloudHubAPI) ListSources(ctx context.Context) (knowledgeCloudSourceList, error) {
	var out struct {
		Sources   []knowledgeCloudSourceRow `json:"sources"`
		Truncated bool                      `json:"truncated"`
	}
	if err := k.call(ctx, http.MethodGet, "/api/v1/knowledge/cloud/sources", "", nil, &out); err != nil {
		return knowledgeCloudSourceList{}, err
	}
	return knowledgeCloudSourceList{Rows: out.Sources, Truncated: out.Truncated}, nil
}

func (k knowledgeCloudHubAPI) ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (string, error) {
	var out struct {
		JobID string `json:"job_id"`
	}
	if err := k.call(ctx, http.MethodPost, "/api/v1/knowledge/cloud/import/package", idempotencyKey, pkg, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.JobID) == "" {
		return "", errors.New("hub 没有返回导入任务 id")
	}
	return out.JobID, nil
}

func (k knowledgeCloudHubAPI) JobStatus(ctx context.Context, jobID string) (knowledgeCloudJobStatus, error) {
	var out knowledgeCloudJobStatus
	path := "/api/v1/knowledge/cloud/import/jobs/" + url.PathEscape(jobID)
	if err := k.call(ctx, http.MethodGet, path, "", nil, &out); err != nil {
		return knowledgeCloudJobStatus{}, err
	}
	out.Status = strings.ToLower(strings.TrimSpace(out.Status))
	return out, nil
}

func (k knowledgeCloudHubAPI) DeleteSource(ctx context.Context, cloudID string) error {
	path := "/api/v1/knowledge/cloud/sources/" + url.PathEscape(cloudID)
	return k.call(ctx, http.MethodDelete, path, "", nil, nil)
}

// knowledgeCloudSyncBudget bounds one reconcile. Production uses the
// constants; tests shrink them.
type knowledgeCloudSyncBudget struct {
	MaxBatchesPerCycle int
	MaxSourcesPerBatch int
	MaxBatchBytes      int
	// LocalPageSize is how many local sources one page reads. The store
	// caps a page, so a library larger than this is read page by page.
	LocalPageSize   int
	JobPollInterval time.Duration
	JobPollTimeout  time.Duration
}

func defaultKnowledgeCloudSyncBudget() knowledgeCloudSyncBudget {
	return knowledgeCloudSyncBudget{
		MaxBatchesPerCycle: knowledgeCloudSyncMaxBatchesPerCycle,
		MaxSourcesPerBatch: knowledgeCloudSyncMaxSourcesPerBatch,
		MaxBatchBytes:      knowledgeCloudSyncMaxBatchBytes,
		LocalPageSize:      knowledgeCloudLocalPageSize,
		JobPollInterval:    2 * time.Second,
		JobPollTimeout:     3 * time.Minute,
	}
}

// knowledgeCloudSyncCycle carries one reconcile's inputs. The state is
// mutated in place; the caller persists it.
type knowledgeCloudSyncCycle struct {
	API       knowledgeCloudSyncAPI
	Store     *knowledge.SQLiteStore
	Cfg       corelib.AppConfig
	MachineID string
	State     *knowledgeCloudSyncState
	Budget    knowledgeCloudSyncBudget
	Now       func() time.Time
	// RefreshHolds re-reads withdrawals recorded while this cycle was
	// already running. Nil in tests: the state they pass is the book.
	RefreshHolds func() map[string]knowledgeCloudHold
	// LiveLocals are the local notes this cycle saw. The caller uses them
	// after the cycle: the merge of a withdrawal saved during the cycle
	// must not bring back the ones the cycle dropped because their note
	// is gone.
	LiveLocals map[string]knowledge.Source
}

func (c *knowledgeCloudSyncCycle) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// knowledgeCloudSyncResult is what one reconcile did, for logs and status.
type knowledgeCloudSyncResult struct {
	Pushed   int
	Deleted  int
	Pruned   int
	Warnings []string
}

// runKnowledgeCloudSyncCycle reconciles one round: deletions, then pushes,
// then the mapping prune. Every network failure leaves the book untouched for
// the rows it concerned, so a retried cycle re-does exactly the missing part.
func runKnowledgeCloudSyncCycle(ctx context.Context, cycle *knowledgeCloudSyncCycle) (knowledgeCloudSyncResult, error) {
	var result knowledgeCloudSyncResult
	if cycle.API == nil || cycle.Store == nil || cycle.State == nil {
		return result, errors.New("knowledge cloud sync is not wired")
	}
	if strings.TrimSpace(cycle.MachineID) == "" {
		return result, errors.New("尚未登录 Hub，云端知识库不知道这台电脑的名字")
	}
	now := cycle.now()
	cloudList, err := cycle.API.ListSources(ctx)
	if err != nil {
		return result, err
	}
	cloudRows := cloudList.Rows
	cloudByID := make(map[string]knowledgeCloudSourceRow, len(cloudRows))
	for _, row := range cloudRows {
		cloudByID[strings.TrimSpace(row.ID)] = row
	}

	localSources, machines, err := knowledgeCloudLocalSources(ctx, cycle.Store, knowledgeCloudMappedLocalIDs(cycle.State.Mappings), cycle.Budget.LocalPageSize)
	if err != nil {
		return result, err
	}
	// Ours are the rows this computer can name as its own. A row with no
	// machine on record is an origin-unknown import: pushing it here would
	// claim it, and the three-case rule forbids the guess.
	localByID := make(map[string]knowledge.Source, len(localSources))
	var ours []knowledge.Source
	var unknownOrigin int
	for _, source := range localSources {
		localByID[source.ID] = source
		machine := source.MachineID
		if machine == "" {
			machine = machines[source.ID]
		}
		switch machine {
		case "":
			unknownOrigin++
		case cycle.MachineID:
			ours = append(ours, source)
		}
	}
	if unknownOrigin > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%d 条来源不明的笔记没有推送（不冒认归属）", unknownOrigin))
	}
	// A withdrawal outlives the local note it named. Once that note is gone
	// there is nothing to keep out of the cloud.
	cycle.LiveLocals = localByID
	dropKnowledgeCloudHoldsForMissingLocals(cycle.State, localByID)

	// Deletions: book rows whose local source is gone. The local list was
	// confirmed above, so a source that is not in it really is gone. A cloud
	// row that is already missing deletes as success — the goal is only that
	// it is gone.
	failedDeletes := 0
	for localID, mapping := range cycle.State.Mappings {
		if _, ok := localByID[localID]; ok {
			continue
		}
		// A truncated list cannot prove the cloud row is gone, so the delete
		// is asked for anyway: the server treats a row that is already gone
		// as deleted.
		if _, ok := cloudByID[mapping.CloudID]; !ok && !cloudList.Truncated {
			delete(cycle.State.Mappings, localID)
			continue
		}
		if err := cycle.API.DeleteSource(ctx, mapping.CloudID); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("删除云端 %s 失败：%v", mapping.CloudID, err))
			failedDeletes++
			continue
		}
		delete(cycle.State.Mappings, localID)
		result.Deleted++
	}

	// Prune: book rows whose cloud row vanished (deleted on the server, or a
	// database restore). Removing the line re-queues the push below, except
	// a copy the person withdrew: that hold is what keeps it from coming
	// back. A truncated list cannot prove that a row vanished — it may
	// simply be past the page the server showed — so nothing is pruned
	// while the list is incomplete.
	for localID, mapping := range cycle.State.Mappings {
		if _, ok := cloudByID[mapping.CloudID]; !ok && !cloudList.Truncated {
			// Record the cloud id before the line goes. A later delete can
			// still find this local note. The tombstone does not stop the
			// re-push below.
			noteKnowledgeCloudTombstone(cycle.State, mapping.CloudID, localID, mapping.ContentHash)
			delete(cycle.State.Mappings, localID)
			result.Pruned++
		}
	}

	// Push list: sources the book does not know, and sources whose content
	// moved since the push. A copy the person withdrew from the shared
	// library stays withdrawn until its content changes. Pruning a vanished
	// mapping would otherwise queue that same copy again.
	cycle.refreshHolds(localByID)
	var pending []knowledge.Source
	for _, source := range ours {
		if knowledgeCloudHeld(cycle.State, source) {
			continue
		}
		mapping, ok := cycle.State.Mappings[source.ID]
		if !ok || mapping.ContentHash != source.ContentHash {
			pending = append(pending, source)
		}
	}
	cycle.State.PendingPush = len(pending)
	cycle.State.PendingDelete = failedDeletes
	if len(pending) > 0 {
		pushed, warnings, err := cycle.pushPending(ctx, pending, now)
		result.Pushed = pushed
		result.Warnings = append(result.Warnings, warnings...)
		// The status reads the persisted book: keep the leftover count true
		// for this cycle (batches that failed or hit the per-cycle cap).
		// A withdrawal recorded during the upload is not leftover work.
		cycle.State.PendingPush = knowledgeCloudStillPending(cycle.State, pending)
		if err != nil {
			return result, err
		}
	} else {
		cycle.State.PendingPush = 0
	}

	cycle.State.LastReconcileAt = now
	if result.Pushed > 0 || result.Deleted > 0 {
		cycle.State.LastSyncAt = now
	}
	return result, nil
}

// pushPending builds idempotent packages from the pending list and waits for
// each import job. The book only records a batch after its job succeeded, so
// a crash between import and record re-pushes the same batch under the same
// key, and MaClawSrv replays it.
func (c *knowledgeCloudSyncCycle) pushPending(ctx context.Context, pending []knowledge.Source, now time.Time) (int, []string, error) {
	warnings := []string{}
	batches, err := c.chunkPending(ctx, pending)
	if err != nil {
		return 0, warnings, err
	}
	pushed := 0
	sentBatches := 0
	authoritative := map[string]string{}
	sent := make([]knowledge.Source, 0, len(pending))
	for _, batch := range batches {
		// A withdrawal can land while an earlier batch of this cycle is
		// still uploading. Re-read it before this batch leaves. A batch
		// that is entirely withdrawn does not spend the cycle's batch cap.
		c.refreshHolds(nil)
		batch = knowledgeSourcesNotHeld(c.State, batch)
		if len(batch) == 0 {
			continue
		}
		if sentBatches >= c.Budget.MaxBatchesPerCycle {
			warnings = append(warnings, fmt.Sprintf("本轮推送了 %d 批，剩余 %d 条下轮继续", sentBatches, len(pending)-pushed))
			break
		}
		job, err := c.pushOneBatch(ctx, batch)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("第 %d 批推送失败：%v", sentBatches+1, err))
			// Stop pushing further batches, but still record mappings for any
			// earlier batch that already succeeded so the book does not lose them.
			break
		}
		sentBatches++
		pushed += len(batch)
		sent = append(sent, batch...)
		for localID, cloudID := range knowledgeCloudJobMapping(batch, job) {
			authoritative[localID] = cloudID
		}
	}
	// Give every pushed source its cloud id. The import job says where each
	// note landed; only the notes the job could not speak for are looked up
	// in the cloud list.
	if pushed > 0 {
		warnings = append(warnings, c.assignMappings(ctx, sent, authoritative)...)
	}
	return pushed, warnings, nil
}

// chunkPending splits the pending list under both the source-count and the
// content-byte budget, so one huge document gets a batch of its own instead
// of squeezing later sources past the packager's truncation budget.
func (c *knowledgeCloudSyncCycle) chunkPending(ctx context.Context, pending []knowledge.Source) ([][]knowledge.Source, error) {
	ids := make([]string, 0, len(pending))
	for _, source := range pending {
		ids = append(ids, source.ID)
	}
	sizes, err := c.Store.SourceContentSizes(ctx, ids)
	if err != nil {
		return nil, err
	}
	batches := [][]knowledge.Source{}
	var current []knowledge.Source
	var currentBytes int
	flush := func() {
		if len(current) > 0 {
			batches = append(batches, current)
			current = nil
			currentBytes = 0
		}
	}
	for _, source := range pending {
		size := sizes[source.ID]
		if len(current) >= c.Budget.MaxSourcesPerBatch ||
			(len(current) > 0 && currentBytes+size > c.Budget.MaxBatchBytes) {
			flush()
		}
		current = append(current, source)
		currentBytes += size
	}
	flush()
	return batches, nil
}

func (c *knowledgeCloudSyncCycle) pushOneBatch(ctx context.Context, batch []knowledge.Source) (knowledgeCloudJobStatus, error) {
	pkg, warnings, err := buildGUIKnowledgePackage(ctx, c.Store, c.Cfg, "Knowledge Cloud Sync", "Automatic sync from the person's computer", batch, false, false)
	if err != nil {
		return knowledgeCloudJobStatus{}, err
	}
	for _, warning := range warnings {
		// Truncated content is a real loss for a sync copy; anything else is
		// bookkeeping noise worth a log line only.
		if strings.Contains(warning, "truncated") || strings.Contains(warning, "budget") {
			return knowledgeCloudJobStatus{}, fmt.Errorf("知识包超出预算：%s", warning)
		}
	}
	// Stabilize manifest fields derived from wall-clock time so retries of the
	// same batch produce the exact same package_id, package digest, and JSON
	// bytes that MaClawSrv hashes for job idempotency.
	pkg.Manifest.PackageID = knowledgeCloudIdempotencyKey(c.MachineID, batch)
	pkg.Manifest.CreatedAt = knowledgeCloudBatchCreatedAt(batch)
	raw, err := json.Marshal(pkg)
	if err != nil {
		return knowledgeCloudJobStatus{}, err
	}
	key := knowledgeCloudPackageIdempotencyKey(c.MachineID, raw)
	jobID, err := c.API.ImportPackage(ctx, key, raw)
	if err != nil {
		return knowledgeCloudJobStatus{}, err
	}
	return c.waitJob(ctx, jobID)
}

func (c *knowledgeCloudSyncCycle) waitJob(ctx context.Context, jobID string) (knowledgeCloudJobStatus, error) {
	deadline := time.Now().Add(c.Budget.JobPollTimeout)
	for {
		status, err := c.API.JobStatus(ctx, jobID)
		if err == nil {
			switch status.Status {
			case "succeeded":
				return status, nil
			case "failed", "canceled", "unknown", "":
				return status, fmt.Errorf("云端导入任务 %s 结束于 %s", jobID, status.Status)
			}
		} else if ctx.Err() != nil {
			return status, ctx.Err()
		}
		// A poll error is retried until the deadline: the job may still be
		// running while the relay blinks.
		if time.Now().After(deadline) {
			return status, fmt.Errorf("等待云端导入任务 %s 超时", jobID)
		}
		timer := time.NewTimer(c.Budget.JobPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return status, ctx.Err()
		case <-timer.C:
		}
	}
}

// assignMappings gives every pushed source its cloud id.
//
// The import job is the authority: it names the cloud row each note landed
// on, so a note whose content changed moves to the new row instead of
// staying on the stale one. Only the notes the job could not speak for are
// looked up in the cloud list, where the row is claimed by the same content
// (text) or the same address shape (an URL MaClawSrv may have re-fetched).
func (c *knowledgeCloudSyncCycle) assignMappings(ctx context.Context, pushed []knowledge.Source, authoritative map[string]string) []string {
	var warnings []string
	claimed := map[string]bool{}
	// A source does not claim the row it already owns: a note whose content
	// changed must find its NEW row, not the old copy it is leaving behind.
	for _, localID := range pushedIDs(pushed) {
		if existing, ok := c.State.Mappings[localID]; ok && existing.CloudID != "" {
			claimed[existing.CloudID] = true
		}
	}
	now := c.now()
	needLookup := false
	for _, source := range pushed {
		localID := strings.TrimSpace(source.ID)
		cloudID := strings.TrimSpace(authoritative[localID])
		if cloudID == "" {
			needLookup = true
			continue
		}
		claimed[cloudID] = true
		warnings = append(warnings, c.recordMapping(ctx, localID, cloudID, source, now)...)
	}
	if !needLookup {
		return warnings
	}
	cloudRows, err := c.API.ListSources(ctx)
	if err != nil {
		return append(warnings, fmt.Sprintf("推送成功但回读云端清单失败，下轮补记映射：%v", err))
	}
	for _, source := range pushed {
		localID := strings.TrimSpace(source.ID)
		if strings.TrimSpace(authoritative[localID]) != "" {
			continue
		}
		row, ok := claimKnowledgeCloudRow(cloudRows.Rows, source, c.MachineID, claimed)
		if !ok {
			continue
		}
		claimed[row.ID] = true
		warnings = append(warnings, c.recordMapping(ctx, localID, row.ID, source, now)...)
	}
	return warnings
}

// recordMapping writes one line of the book. A mapping that MOVES to a new
// cloud id deletes the old cloud row first, so refreshes do not leak
// orphaned copies server-side.
func (c *knowledgeCloudSyncCycle) recordMapping(ctx context.Context, localID, cloudID string, source knowledge.Source, now time.Time) []string {
	var warnings []string
	if existing, mapped := c.State.Mappings[localID]; mapped && existing.CloudID != "" && existing.CloudID != cloudID {
		if err := c.API.DeleteSource(ctx, existing.CloudID); err != nil {
			// The stale row survives this cycle; the mapping moved, so it
			// is no longer reachable from the book — leave a warning.
			warnings = append(warnings, fmt.Sprintf("清理旧云端副本 %s 失败：%v", existing.CloudID, err))
		}
	}
	c.State.Mappings[localID] = knowledgeCloudMapping{
		CloudID:     cloudID,
		ContentHash: source.ContentHash,
		PushedAt:    now,
	}
	// The withdrawal named the previous bytes. This mapping is a newer copy.
	// The same hash stays held, so a push that raced the withdrawal does
	// not erase it. The tombstone for this local note is spent either way:
	// the book line is the mapping again.
	if hold, ok := c.State.Holds[localID]; ok && hold.ContentHash != source.ContentHash {
		delete(c.State.Holds, localID)
	}
	dropKnowledgeCloudTombstonesForLocal(c.State, localID)
	return warnings
}

// knowledgeCloudNoteWithdrawal records that the person removed this cloud
// row from the shared library. The local note stays. A live mapping is
// enough on its own. After prune has deleted that line, locals is the
// only way to see that the same local note still has the tombstone's
// hash. locals is matched by local id, never by scanning content hashes.
// Nil locals leaves an unknown id, and a tombstone, unheld.
func knowledgeCloudNoteWithdrawal(state *knowledgeCloudSyncState, cloudID string, locals []knowledge.Source) bool {
	cloudID = strings.TrimSpace(cloudID)
	if state == nil || cloudID == "" {
		return false
	}
	noted := false
	for localID, mapping := range state.Mappings {
		if strings.TrimSpace(mapping.CloudID) != cloudID {
			continue
		}
		hash := strings.TrimSpace(mapping.ContentHash)
		if localID == "" || hash == "" {
			continue
		}
		if state.Holds == nil {
			state.Holds = map[string]knowledgeCloudHold{}
		}
		state.Holds[localID] = knowledgeCloudHold{ContentHash: hash}
		noted = true
	}
	if noted {
		delete(state.LastCloud, cloudID)
		return true
	}
	return knowledgeCloudHoldFromTombstone(state, cloudID, locals)
}

func knowledgeCloudHoldFromTombstone(state *knowledgeCloudSyncState, cloudID string, locals []knowledge.Source) bool {
	tomb, ok := state.LastCloud[cloudID]
	if !ok {
		return false
	}
	localID := strings.TrimSpace(tomb.LocalID)
	hash := strings.TrimSpace(tomb.ContentHash)
	if localID == "" || hash == "" {
		return false
	}
	for _, source := range locals {
		if strings.TrimSpace(source.ID) != localID {
			continue
		}
		if strings.TrimSpace(source.ContentHash) != hash {
			return false
		}
		if state.Holds == nil {
			state.Holds = map[string]knowledgeCloudHold{}
		}
		state.Holds[localID] = knowledgeCloudHold{ContentHash: hash}
		delete(state.LastCloud, cloudID)
		return true
	}
	return false
}

func noteKnowledgeCloudTombstone(state *knowledgeCloudSyncState, cloudID, localID, hash string) {
	cloudID = strings.TrimSpace(cloudID)
	localID = strings.TrimSpace(localID)
	hash = strings.TrimSpace(hash)
	if state == nil || cloudID == "" || localID == "" || hash == "" {
		return
	}
	if state.LastCloud == nil {
		state.LastCloud = map[string]knowledgeCloudTombstone{}
	}
	state.LastCloud[cloudID] = knowledgeCloudTombstone{LocalID: localID, ContentHash: hash}
}

func dropKnowledgeCloudTombstonesForLocal(state *knowledgeCloudSyncState, localID string) {
	if state == nil || localID == "" {
		return
	}
	for cloudID, tomb := range state.LastCloud {
		if tomb.LocalID == localID {
			delete(state.LastCloud, cloudID)
		}
	}
}

func knowledgeCloudHeld(state *knowledgeCloudSyncState, source knowledge.Source) bool {
	if state == nil || len(state.Holds) == 0 {
		return false
	}
	hold, ok := state.Holds[source.ID]
	return ok && hold.ContentHash != "" && hold.ContentHash == source.ContentHash
}

func knowledgeSourcesNotHeld(state *knowledgeCloudSyncState, batch []knowledge.Source) []knowledge.Source {
	kept := make([]knowledge.Source, 0, len(batch))
	for _, source := range batch {
		if knowledgeCloudHeld(state, source) {
			continue
		}
		kept = append(kept, source)
	}
	return kept
}

func knowledgeCloudStillPending(state *knowledgeCloudSyncState, pending []knowledge.Source) int {
	n := 0
	for _, source := range pending {
		if knowledgeCloudHeld(state, source) {
			continue
		}
		mapping, ok := state.Mappings[source.ID]
		if ok && mapping.ContentHash == source.ContentHash {
			continue
		}
		n++
	}
	return n
}

func dropKnowledgeCloudHoldsForMissingLocals(state *knowledgeCloudSyncState, localByID map[string]knowledge.Source) {
	// A nil list is "the notes are unknown", not "there are no notes". The
	// empty list is the truth that drops the withdrawals.
	if state == nil || localByID == nil {
		return
	}
	for localID := range state.Holds {
		if _, ok := localByID[localID]; !ok {
			delete(state.Holds, localID)
		}
	}
	for cloudID, tomb := range state.LastCloud {
		if _, ok := localByID[strings.TrimSpace(tomb.LocalID)]; !ok {
			delete(state.LastCloud, cloudID)
		}
	}
}

// refreshHolds merges withdrawals that were saved after this cycle loaded
// the book. live, when set, ignores a hold whose local note is already gone.
func (c *knowledgeCloudSyncCycle) refreshHolds(live map[string]knowledge.Source) {
	if c == nil || c.State == nil || c.RefreshHolds == nil {
		return
	}
	fresh := c.RefreshHolds()
	if len(fresh) == 0 {
		return
	}
	if c.State.Holds == nil {
		c.State.Holds = map[string]knowledgeCloudHold{}
	}
	for id, hold := range fresh {
		id = strings.TrimSpace(id)
		hold.ContentHash = strings.TrimSpace(hold.ContentHash)
		if id == "" || hold.ContentHash == "" {
			continue
		}
		if live != nil {
			if _, ok := live[id]; !ok {
				continue
			}
		}
		// This cycle already published a newer copy of the same note.
		if mapping, ok := c.State.Mappings[id]; ok && mapping.ContentHash != "" && mapping.ContentHash != hold.ContentHash {
			continue
		}
		c.State.Holds[id] = hold
	}
}

// knowledgeCloudWriteBack merges the withdrawals saved while the cycle was
// on the network into the book the cycle produced.
//
// The merge can bring back a withdrawal whose local note is gone: the cycle
// dropped it, the file still has it. The drop therefore runs after the merge,
// so a withdrawal dies with its note — otherwise the book keeps a hold for a
// note that no longer exists, and the next cycle brings it back again.
func knowledgeCloudWriteBack(state, fresh *knowledgeCloudSyncState, live map[string]knowledge.Source) {
	if state == nil {
		return
	}
	if fresh != nil {
		mergeKnowledgeCloudHolds(state, fresh)
	}
	dropKnowledgeCloudHoldsForMissingLocals(state, live)
}

func mergeKnowledgeCloudHolds(dst, src *knowledgeCloudSyncState) {
	if dst == nil || src == nil {
		return
	}
	for id, hold := range src.Holds {
		id = strings.TrimSpace(id)
		hold.ContentHash = strings.TrimSpace(hold.ContentHash)
		if id == "" || hold.ContentHash == "" {
			continue
		}
		if mapping, ok := dst.Mappings[id]; ok && mapping.ContentHash != "" && mapping.ContentHash != hold.ContentHash {
			continue
		}
		if dst.Holds == nil {
			dst.Holds = map[string]knowledgeCloudHold{}
		}
		dst.Holds[id] = hold
	}
}

func pushedIDs(pushed []knowledge.Source) []string {
	out := make([]string, 0, len(pushed))
	for _, source := range pushed {
		out = append(out, source.ID)
	}
	return out
}

// claimKnowledgeCloudRow finds the cloud row a pushed source landed on.
// Text matches on the content hash both sides compute the same way; an URL
// matches on scheme://host/path because MaClawSrv re-fetches the page and its
// content hash then differs from the local snapshot by design.
func claimKnowledgeCloudRow(cloudRows []knowledgeCloudSourceRow, source knowledge.Source, machineID string, claimed map[string]bool) (knowledgeCloudSourceRow, bool) {
	wantShape := knowledgeCloudURIShape(source.URI)
	if wantShape == "" {
		wantShape = knowledgeCloudURIShape(source.CanonicalURI)
	}
	for _, row := range cloudRows {
		if claimed[row.ID] || row.MachineID != machineID {
			continue
		}
		if row.ContentHash != "" && row.ContentHash == source.ContentHash {
			return row, true
		}
		if wantShape != "" && knowledgeCloudURIShape(row.URI) == wantShape {
			return row, true
		}
	}
	// A note the server rewrote on the way in matches neither rule above: a
	// file note becomes a conversation row with a new hash and a new
	// address, so the hash moved and there is no http shape to compare. The
	// title is what survives the trip, so it is the last way to claim the
	// row — but only when it is UNAMBIGUOUS. Two rows with the same title
	// are two notes, and guessing which one is ours would let a later
	// deletion remove the wrong row.
	wantTitle := strings.TrimSpace(source.Title)
	if wantTitle != "" {
		match := knowledgeCloudSourceRow{}
		found := 0
		for _, row := range cloudRows {
			if claimed[row.ID] || row.MachineID != machineID {
				continue
			}
			if strings.TrimSpace(row.Title) != wantTitle {
				continue
			}
			found++
			match = row
		}
		if found == 1 {
			return match, true
		}
	}
	return knowledgeCloudSourceRow{}, false
}

// knowledgeCloudJobMapping reads the authoritative local→cloud mapping out
// of the import job's result: the server says which cloud row each package
// entry landed on, so the book does not have to guess it from titles.
//
// The correspondence is only trusted when the whole batch landed. A skipped,
// failed or cancelled entry leaves the imported list shorter than the batch,
// and the remaining ids would then be read against the wrong notes — so the
// claim in the cloud list stays the fallback for those.
func knowledgeCloudJobMapping(batch []knowledge.Source, job knowledgeCloudJobStatus) map[string]string {
	result := job.Result
	if result.Imported != len(batch) || result.Total != len(batch) {
		return nil
	}
	if result.Skipped != 0 || result.Failed != 0 {
		return nil
	}
	if len(result.SkippedSourceIDs) != 0 || len(result.FailedSourceIDs) != 0 || len(result.RetrySourceIDs) != 0 {
		return nil
	}
	if len(result.ImportedSourceIDs) != len(batch) {
		return nil
	}
	out := make(map[string]string, len(batch))
	for i, source := range batch {
		localID := strings.TrimSpace(source.ID)
		cloudID := strings.TrimSpace(result.ImportedSourceIDs[i])
		if localID == "" || cloudID == "" {
			return nil
		}
		out[localID] = cloudID
	}
	return out
}

// knowledgeCloudLocalPageSize is how many local sources one page reads. The
// store caps a page, so a library larger than that is read page by page.
const knowledgeCloudLocalPageSize = 1000

// knowledgeCloudLocalConfirmBatchSize is how many ids one targeted query
// asks about.
const knowledgeCloudLocalConfirmBatchSize = 500

// knowledgeCloudMappedLocalIDs lists the local sources the book knows about.
func knowledgeCloudMappedLocalIDs(mappings map[string]knowledgeCloudMapping) []string {
	out := make([]string, 0, len(mappings))
	for localID := range mappings {
		if id := strings.TrimSpace(localID); id != "" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// knowledgeCloudLocalSources reads every local source, page by page, and
// confirms the mapped ids the pages did not show.
//
// A local library that outgrows one page must not look like a library whose
// notes were deleted: the pages are read by offset, and a note written while
// the pages were read can slip between them. Every mapped id the pages did
// not show is therefore asked about directly before the cloud copy of a
// "missing" note is deleted. Deleting the cloud copy of a note that still
// exists is worse than pushing it twice.
func knowledgeCloudLocalSources(ctx context.Context, store *knowledge.SQLiteStore, mappedIDs []string, pageSize int) ([]knowledge.Source, map[string]string, error) {
	if pageSize <= 0 {
		pageSize = knowledgeCloudLocalPageSize
	}
	sources := []knowledge.Source{}
	seen := map[string]bool{}
	for offset := 0; ; offset += pageSize {
		page, err := store.ListSources(ctx, knowledge.ListSourcesOptions{Limit: pageSize, Offset: offset, IncludeDisabled: true})
		if err != nil {
			return nil, nil, err
		}
		for _, source := range page {
			if seen[source.ID] {
				continue
			}
			seen[source.ID] = true
			sources = append(sources, source)
		}
		if len(page) < pageSize {
			break
		}
	}
	machines, err := knowledgeCloudSourceMachines(ctx, store, sources)
	if err != nil {
		return nil, nil, err
	}
	var missing []string
	for _, id := range mappedIDs {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	for start := 0; start < len(missing); start += knowledgeCloudLocalConfirmBatchSize {
		end := start + knowledgeCloudLocalConfirmBatchSize
		if end > len(missing) {
			end = len(missing)
		}
		chunk := missing[start:end]
		found, err := store.ListSources(ctx, knowledge.ListSourcesOptions{SourceIDs: chunk, Limit: len(chunk), IncludeDisabled: true})
		if err != nil {
			return nil, nil, err
		}
		if len(found) == 0 {
			continue
		}
		extra, err := knowledgeCloudSourceMachines(ctx, store, found)
		if err != nil {
			return nil, nil, err
		}
		for id, machine := range extra {
			machines[id] = machine
		}
		for _, source := range found {
			if seen[source.ID] {
				continue
			}
			seen[source.ID] = true
			sources = append(sources, source)
		}
	}
	return sources, machines, nil
}

// knowledgeCloudSourceMachines reads the computer every source was written
// on.
func knowledgeCloudSourceMachines(ctx context.Context, store *knowledge.SQLiteStore, sources []knowledge.Source) (map[string]string, error) {
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		if id := strings.TrimSpace(source.ID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	return store.SourceMachines(ctx, ids)
}

// knowledgeCloudURIShape reduces an URI to scheme://host/path. It mirrors the
// shape MaClawSrv's sanitizer keeps for http(s) endpoints, so the pusher can
// match its own rows through the sanitized list.
func knowledgeCloudURIShape(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Host)
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	return scheme + "://" + host + path
}

// knowledgeCloudIdempotencyKey is stable per batch content: the same batch
// pushed again after a lost answer admits once on MaClawSrv.
func knowledgeCloudIdempotencyKey(machineID string, batch []knowledge.Source) string {
	digest := sha256.New()
	digest.Write([]byte(machineID))
	for _, source := range batch {
		digest.Write([]byte("\n" + source.ID + "@" + source.ContentHash))
	}
	return "kcx_" + hex.EncodeToString(digest.Sum(nil))[:32]
}

// knowledgeCloudBatchCreatedAt returns a deterministic manifest timestamp for a
// batch instead of wall-clock time.Now(), keeping package digests identical
// across retries.
func knowledgeCloudBatchCreatedAt(batch []knowledge.Source) string {
	var latest time.Time
	for _, source := range batch {
		candidate := source.UpdatedAt
		if candidate.IsZero() {
			candidate = source.CreatedAt
		}
		if candidate.After(latest) {
			latest = candidate
		}
	}
	if latest.IsZero() {
		return ""
	}
	return latest.UTC().Format(time.RFC3339)
}

// knowledgeCloudPackageIdempotencyKey hashes the stabilized package payload so
// two different payloads can never collide under the same Idempotency-Key. The
// kcx2_ prefix also avoids colliding with older kcx_ jobs poisoned by random
// package_id/created_at values before stabilization.
func knowledgeCloudPackageIdempotencyKey(machineID string, raw []byte) string {
	digest := sha256.New()
	digest.Write([]byte("kcx2\n" + machineID + "\n"))
	digest.Write(raw)
	return "kcx2_" + hex.EncodeToString(digest.Sum(nil))[:32]
}

// --- App wiring: loop, triggers, bindings ---

func (a *App) knowledgeCloudSyncEnabled() bool {
	if a == nil {
		return false
	}
	return loadKnowledgeCloudSyncSettings(a.knowledgeCloudSyncSettingsPath()).Enabled
}

// ensureKnowledgeCloudSyncLoop starts the one sync goroutine. It wakes on
// triggers, not on a timer: a quiet knowledge base costs nothing. Under the
// test binary the loop never starts — write triggers fire in unit tests with
// half-built Apps, and a reconcile here would read the real data directory's
// knowledge.db (the same guard as startCompanionProcess).
func (a *App) ensureKnowledgeCloudSyncLoop() {
	if a == nil || testing.Testing() {
		return
	}
	a.knowledgeCloudSyncMu.Lock()
	defer a.knowledgeCloudSyncMu.Unlock()
	if a.knowledgeCloudSyncStarted {
		return
	}
	a.knowledgeCloudSyncStarted = true
	a.knowledgeCloudSyncWake = make(chan struct{}, 1)
	a.knowledgeCloudSyncRunning.Store(false)
	go a.runKnowledgeCloudSyncLoop()
}

// triggerKnowledgeCloudSync asks for a reconcile after a local write. It is
// safe to call from any goroutine and never blocks the writer.
func (a *App) triggerKnowledgeCloudSync() {
	if a == nil {
		return
	}
	a.ensureKnowledgeCloudSyncLoop()
	a.knowledgeCloudSyncMu.Lock()
	wake := a.knowledgeCloudSyncWake
	a.knowledgeCloudSyncMu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (a *App) runKnowledgeCloudSyncLoop() {
	for range a.knowledgeCloudSyncWake {
		a.runKnowledgeCloudSyncGuarded(false)
	}
}

// runKnowledgeCloudSyncGuarded runs one reconcile under the pace rules. A
// forced run (立即同步) skips the interval but keeps the failure backoff off
// when the user asks explicitly.
func (a *App) runKnowledgeCloudSyncGuarded(force bool) {
	if !a.knowledgeCloudSyncEnabled() {
		return
	}
	a.knowledgeCloudSyncMu.Lock()
	now := time.Now()
	if !force && now.Before(a.knowledgeCloudSyncNextAllowedAt) {
		a.knowledgeCloudSyncMu.Unlock()
		return
	}
	if a.knowledgeCloudSyncRunning.Load() {
		a.knowledgeCloudSyncMu.Unlock()
		return
	}
	a.knowledgeCloudSyncRunning.Store(true)
	a.knowledgeCloudSyncMu.Unlock()
	defer a.knowledgeCloudSyncRunning.Store(false)

	err := a.runKnowledgeCloudSyncOnce(context.Background())
	a.knowledgeCloudSyncMu.Lock()
	if err == nil {
		a.knowledgeCloudSyncFailures = 0
		a.knowledgeCloudSyncNextAllowedAt = time.Now().Add(knowledgeCloudSyncMinInterval)
	} else if errors.Is(err, errKnowledgeCloudNotProvisioned) {
		a.knowledgeCloudSyncNextAllowedAt = time.Now().Add(knowledgeCloudSyncRetryCap)
	} else {
		a.knowledgeCloudSyncFailures++
		delay := knowledgeCloudSyncRetryFloor << (a.knowledgeCloudSyncFailures - 1)
		if delay > knowledgeCloudSyncRetryCap || delay <= 0 {
			delay = knowledgeCloudSyncRetryCap
		}
		a.knowledgeCloudSyncNextAllowedAt = time.Now().Add(delay)
	}
	a.knowledgeCloudSyncMu.Unlock()
	a.emitKnowledgeCloudSyncStatus()
}

// runKnowledgeCloudSyncOnce runs the reconcile with the production API and
// persists the book.
func (a *App) runKnowledgeCloudSyncOnce(ctx context.Context) error {
	if a == nil {
		return errors.New("app 未就绪")
	}
	statePath := a.knowledgeCloudSyncStatePath()
	a.knowledgeCloudBookMu.Lock()
	state := loadKnowledgeCloudSyncState(statePath)
	a.knowledgeCloudBookMu.Unlock()
	machine := a.knowledgeMachineID()
	freshBook := false
	if state.MachineID != machine || state.Version != knowledgeCloudSyncStateVersion {
		// A machine id change (re-registration) starts a fresh book: the
		// cloud rows of the old id stay (that computer still owns them), and
		// MaClawSrv dedupes the re-push by URI and content hash.
		state = knowledgeCloudSyncState{Version: knowledgeCloudSyncStateVersion, Mappings: map[string]knowledgeCloudMapping{}}
		state.MachineID = machine
		freshBook = true
	}
	store, err := a.openKnowledgeStore()
	if err != nil {
		return err
	}
	defer store.Close()
	cycle := knowledgeCloudSyncCycle{
		API:       knowledgeCloudHubAPI{app: a},
		Store:     store,
		Cfg:       a.peekConfigOrEmpty(),
		MachineID: machine,
		State:     &state,
		Budget:    defaultKnowledgeCloudSyncBudget(),
	}
	if !freshBook {
		cycle.RefreshHolds = func() map[string]knowledgeCloudHold {
			a.knowledgeCloudBookMu.Lock()
			defer a.knowledgeCloudBookMu.Unlock()
			fresh := loadKnowledgeCloudSyncState(statePath)
			if fresh.MachineID != machine {
				return nil
			}
			return fresh.Holds
		}
	}
	result, err := runKnowledgeCloudSyncCycle(ctx, &cycle)
	state.LastError = ""
	state.LastErrorAt = time.Time{}
	if err != nil {
		state.LastError = err.Error()
		state.LastErrorAt = time.Now()
	}
	a.knowledgeCloudBookMu.Lock()
	var fresh *knowledgeCloudSyncState
	if !freshBook {
		// A withdrawal saved while this cycle was on the network has to
		// survive the write-back. A re-registration starts empty on purpose.
		loaded := loadKnowledgeCloudSyncState(statePath)
		if loaded.MachineID == machine {
			fresh = &loaded
		}
	}
	knowledgeCloudWriteBack(&state, fresh, cycle.LiveLocals)
	saveErr := saveKnowledgeCloudSyncState(statePath, state)
	a.knowledgeCloudBookMu.Unlock()
	if err != nil {
		if saveErr != nil {
			a.log("knowledge cloud sync: " + err.Error() + "; state save failed: " + saveErr.Error())
		}
		return err
	}
	if saveErr != nil {
		a.log("knowledge cloud sync: state save failed: " + saveErr.Error())
	}
	if len(result.Warnings) > 0 {
		a.log("knowledge cloud sync: " + strings.Join(result.Warnings, "; "))
	}
	if result.Pushed > 0 || result.Deleted > 0 || result.Pruned > 0 {
		a.log(fmt.Sprintf("knowledge cloud sync: pushed %d, deleted %d, pruned %d", result.Pushed, result.Deleted, result.Pruned))
	}
	return nil
}

// KnowledgeCloudSyncStatus is the settings-page binding.
func (a *App) KnowledgeCloudSyncStatus() KnowledgeCloudSyncStatus {
	if a == nil {
		return KnowledgeCloudSyncStatus{}
	}
	enabled := a.knowledgeCloudSyncEnabled()
	state := loadKnowledgeCloudSyncState(a.knowledgeCloudSyncStatePath())
	status := KnowledgeCloudSyncStatus{
		Enabled:         enabled,
		MachineID:       a.knowledgeMachineID(),
		Running:         a.knowledgeCloudSyncRunning.Load(),
		Mapped:          len(state.Mappings),
		PendingPush:     state.PendingPush,
		PendingDelete:   state.PendingDelete,
		LastSyncAt:      state.LastSyncAt,
		LastReconcileAt: state.LastReconcileAt,
		LastError:       state.LastError,
		LastErrorAt:     state.LastErrorAt,
	}
	return status
}

// KnowledgeCloudSyncSetEnabled flips the persisted switch. Turning it on
// wakes the loop immediately.
func (a *App) KnowledgeCloudSyncSetEnabled(enabled bool) error {
	if a == nil {
		return errors.New("app 未就绪")
	}
	if err := saveKnowledgeCloudSyncSettings(a.knowledgeCloudSyncSettingsPath(), knowledgeCloudSyncSettings{Enabled: enabled}); err != nil {
		return err
	}
	if enabled {
		a.triggerKnowledgeCloudSync()
	}
	a.emitKnowledgeCloudSyncStatus()
	return nil
}

// KnowledgeCloudSyncNow runs one reconcile immediately, skipping the pace
// interval but not the running guard.
func (a *App) KnowledgeCloudSyncNow() error {
	if a == nil {
		return errors.New("app 未就绪")
	}
	if !a.knowledgeCloudSyncEnabled() {
		return errors.New("云端知识库同步已关闭")
	}
	a.ensureKnowledgeCloudSyncLoop()
	go a.runKnowledgeCloudSyncGuarded(true)
	return nil
}

func (a *App) emitKnowledgeCloudSyncStatus() {
	if a == nil {
		return
	}
	a.emitEvent("knowledge:cloud-sync-status", a.KnowledgeCloudSyncStatus())
}
