package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

const skillUploadLeaseTimeout = 30 * time.Minute
const skillUploadQueueProcessInterval = 10 * time.Minute
const skillUploadQueueProcessLimit = 3

type SkillUploadQueueItem struct {
	ID              string                 `json:"id"`
	SkillName       string                 `json:"skill_name"`
	SkillDir        string                 `json:"skill_dir,omitempty"`
	LocalHash       string                 `json:"local_hash,omitempty"`
	Reason          string                 `json:"reason,omitempty"`
	Status          skillUploadStatus      `json:"status"`
	RuntimeStatus   agentruntime.JobStatus `json:"runtime_status"`
	Attempts        int                    `json:"attempts"`
	LastError       string                 `json:"last_error,omitempty"`
	NextAttemptAt   string                 `json:"next_attempt_at,omitempty"`
	CreatedAt       string                 `json:"created_at"`
	UpdatedAt       string                 `json:"updated_at"`
	SubmissionID    string                 `json:"submission_id,omitempty"`
	UploadedTargets map[string]string      `json:"uploaded_targets,omitempty"`
	QualityScore    int                    `json:"quality_score,omitempty"`
	RequireRuntime  bool                   `json:"require_runtime_proof"`
}

type skillUploadQueueFile struct {
	Items []SkillUploadQueueItem `json:"items"`
}

type SkillLifecycleManager struct {
	app          *App
	queuePath    string
	mu           sync.Mutex
	processMu    sync.Mutex
	workerMu     sync.Mutex
	workerStop   chan struct{}
	workerDone   chan struct{}
	workerCancel context.CancelFunc
}

type skillUploadBlockedError struct {
	Message string
	Score   int
}

func (e *skillUploadBlockedError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// skillEvolutionAdmissionError is a policy/integrity block, not a transient
// network failure. Queue processing must persist it as blocked (without
// incrementing retry attempts) until compensation recovery or operator review
// clears the condition.
type skillEvolutionAdmissionError struct {
	Message string
}

func (e *skillEvolutionAdmissionError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// skillUploadLocalStateError means every configured remote target accepted the
// package, but the local receipt could not be persisted. SubmissionID remains
// available to callers for support/reconciliation; it must not be reported as
// a fully completed local upload.
type skillUploadLocalStateError struct {
	SubmissionID string
	Err          error
}

func (e *skillUploadLocalStateError) Error() string {
	if e == nil {
		return "skill submitted, but local upload state was not persisted"
	}
	return fmt.Sprintf("skill submitted as %q, but local upload state was not persisted: %v", e.SubmissionID, e.Err)
}

func (e *skillUploadLocalStateError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ensureEvolutionUploadAdmission is the common fail-closed guard for every
// SkillMarket upload entry point (manual, automatic, and queue retry). A
// pending or unreadable evolution compensation queue means the durable Skill
// definition and its derived index cannot be proven consistent, so upload is
// forbidden until pipeline recovery has completed.
func (m *SkillLifecycleManager) ensureEvolutionUploadAdmission(skillName string) error {
	if m == nil || m.app == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	skillName = strings.TrimSpace(skillName)
	if skillName == "" {
		return fmt.Errorf("skill name is empty")
	}
	// Do not call ensureEvolutionPipeline here. Upload queue operations are
	// also used by tests and startup probes, and lazy-starting the pipeline from
	// this guard would create background workers as a side effect of a read-only
	// admission check. A short-lived, unstarted pipeline has the same
	// fail-closed queue reader and no goroutine lifecycle.
	pipeline := m.app.evolutionPipeline
	if pipeline == nil {
		pipeline = skill.NewEvolutionPipeline()
	}
	if pipeline.HasPendingCompensation(skillName) {
		return &skillEvolutionAdmissionError{Message: fmt.Sprintf("upload blocked: pending evolution compensation for skill %q", skillName)}
	}
	return nil
}

func NewSkillLifecycleManager(app *App) *SkillLifecycleManager {
	queuePath := ""
	if app != nil {
		queuePath = filepath.Join(app.GetDataDir(), "skill_upload_queue.json")
	}
	return &SkillLifecycleManager{
		app:       app,
		queuePath: queuePath,
	}
}

func (m *SkillLifecycleManager) StartBackgroundProcessing(ctx context.Context, interval time.Duration) {
	if m == nil || m.app == nil {
		return
	}
	if interval <= 0 {
		interval = skillUploadQueueProcessInterval
	}
	if ctx == nil {
		ctx = context.Background()
	}
	workerCtx, cancel := context.WithCancel(ctx)
	m.workerMu.Lock()
	if m.workerStop != nil {
		cancel()
		m.workerMu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	m.workerStop = stop
	m.workerDone = done
	m.workerCancel = cancel
	m.workerMu.Unlock()

	// Before the first processing pass, drop legacy "generated_upload" queue
	// items enqueued before the success-run threshold policy: those skills
	// were never really run and must not be uploaded after upgrade. A skill
	// that later reaches the threshold is re-enqueued by the run path.
	if n, err := m.PurgeLegacyGeneratedUploads(); err != nil {
		log.Printf("[skill-lifecycle] legacy generated_upload purge failed: %v", err)
	} else if n > 0 {
		log.Printf("[skill-lifecycle] purged %d legacy generated_upload queue item(s) enqueued before the success-run threshold policy", n)
	}

	go func() {
		defer close(done)
		// Startup: clean stale staging dirs and .prev backups older than 24h.
		skill.CleanupAllStale(24 * time.Hour)
		m.processUploadQueueInBackground(workerCtx, "startup")
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.processUploadQueueInBackground(workerCtx, "interval")
			case <-workerCtx.Done():
				return
			case <-stop:
				return
			}
		}
	}()
}

func (m *SkillLifecycleManager) StopBackgroundProcessing() {
	if m == nil {
		return
	}
	m.workerMu.Lock()
	stop := m.workerStop
	done := m.workerDone
	cancel := m.workerCancel
	m.workerStop = nil
	m.workerDone = nil
	m.workerCancel = nil
	m.workerMu.Unlock()
	if stop == nil {
		return
	}
	if cancel != nil {
		cancel()
	}
	close(stop)
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			log.Printf("[skill-lifecycle] upload queue worker did not stop within timeout")
		}
	}
}

func (m *SkillLifecycleManager) processUploadQueueInBackground(ctx context.Context, reason string) {
	if m == nil {
		return
	}
	if err := m.ProcessPendingUploads(ctx, skillUploadQueueProcessLimit); err != nil {
		log.Printf("[skill-lifecycle] background upload queue process failed reason=%s: %v", reason, err)
	}
}

func (m *SkillLifecycleManager) HasRunnableUploadItems(now time.Time) (bool, error) {
	if m == nil {
		return false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return false, err
	}
	for _, item := range q.Items {
		switch item.Status {
		case skillUploadStatusPending:
			if uploadQueueItemDue(item, now) {
				return true, nil
			}
		case skillUploadStatusFailed:
			if uploadQueueItemDue(item, now) {
				return true, nil
			}
		case skillUploadStatusRemoteSubmitted:
			if uploadQueueItemDue(item, now) {
				return true, nil
			}
		case skillUploadStatusUploading:
			updatedAt, err := time.Parse(time.RFC3339, item.UpdatedAt)
			if err != nil || now.Sub(updatedAt) >= skillUploadLeaseTimeout {
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *SkillLifecycleManager) NormalizeInstalled(entry *corelib.NLSkillEntry) *corelib.NLSkillEntry {
	if m == nil || m.app == nil {
		return entry
	}
	return normalizeInstalledSkillEntry(entry, m.app)
}

func (m *SkillLifecycleManager) EnqueueUpload(ctx context.Context, skillName, skillDir, reason string, requireRuntimeProof bool, processNow bool) (*SkillUploadQueueItem, error) {
	if m == nil || m.app == nil {
		return nil, fmt.Errorf("skill lifecycle manager not initialized")
	}
	skillName = strings.TrimSpace(skillName)
	if skillName == "" {
		return nil, fmt.Errorf("skill name is empty")
	}
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return nil, &skillEvolutionAdmissionError{Message: fmt.Sprintf("upload blocked: evolution compensation queue unavailable: %v", err)}
	}
	// Resolve aliases only when the executor is already initialized. This
	// admission path is also used by startup probes and must not lazily create
	// infrastructure just to inspect queue health.
	if m.app.skillExecutor != nil {
		if registered := m.findRegisteredSkill(skillName); registered != nil && strings.TrimSpace(registered.Name) != "" {
			skillName = strings.TrimSpace(registered.Name)
		}
	}
	entry, err := m.resolveSkillEntry(skillName, skillDir)
	if err != nil {
		return nil, err
	}
	if entry != nil {
		if canonicalName := strings.TrimSpace(entry.Name); canonicalName != "" {
			skillName = canonicalName
		}
	}
	if err := m.ensureEvolutionUploadAdmission(skillName); err != nil {
		return nil, err
	}
	if strings.TrimSpace(skillDir) == "" && entry != nil {
		skillDir = entry.SkillDir
	}
	localHash := ""
	if strings.TrimSpace(skillDir) != "" {
		localHash = skillDirHash(skillDir)
		if uploaded, ok, lookupErr := m.findUploadedQueueItem(skillName, localHash); lookupErr != nil {
			return nil, lookupErr
		} else if ok {
			return uploaded, nil
		}
	}
	var quality skillQualityReport
	if strings.TrimSpace(skillDir) != "" {
		_, report, prepErr := prepareSkillDirForMarket(skillDir, true, m.app)
		if prepErr != nil {
			item := m.recordBlocked(skillName, skillDir, reason, localHash, requireRuntimeProof, "portability preparation failed: "+prepErr.Error(), 0)
			return item, prepErr
		}
		canonicalHash := skillDirHash(skillDir)
		if canonicalHash != "" {
			localHash = canonicalHash
		}
		if uploaded, ok, lookupErr := m.findUploadedQueueItem(skillName, localHash); lookupErr != nil {
			return nil, lookupErr
		} else if ok {
			return uploaded, nil
		}
		if reloaded, loadErr := loadMarketPackageSkillEntry(skillDir, entry); loadErr == nil {
			if strings.TrimSpace(reloaded.Name) == "" {
				reloaded.Name = skillName
			}
			reloaded.SkillDir = skillDir
			entry = m.mergeRegisteredRuntimeStats(reloaded)
		}
		quality = evaluateSkillQuality(entry, report, requireRuntimeProof)
		// Portability preparation may have taken long enough for another
		// transaction to enqueue a compensation. Do not persist quality evidence
		// from a stale admission snapshot.
		if err := m.ensureEvolutionUploadAdmission(skillName); err != nil {
			return nil, err
		}
		writeSkillQualityStatus(skillDir, entry, quality, reasonStage(reason), requireRuntimeProof)
		if !quality.MarketReady {
			msg := fmt.Sprintf("quality gate blocked upload: score=%d reasons=%s", quality.Score, strings.Join(quality.Reasons, "; "))
			item := m.recordBlocked(skillName, skillDir, reason, localHash, requireRuntimeProof, msg, quality.Score)
			return item, errors.New(msg)
		}
	}

	if err := m.ensureEvolutionUploadAdmission(skillName); err != nil {
		return nil, err
	}
	item, err := m.upsertPending(skillName, skillDir, localHash, reason, requireRuntimeProof, quality.Score)
	if err != nil {
		return nil, err
	}
	if processNow {
		if err := m.ProcessPendingUploads(ctx, 1); err != nil {
			log.Printf("[skill-lifecycle] process upload queue failed: %v", err)
		}
	}
	return item, nil
}

func (m *SkillLifecycleManager) UploadNow(ctx context.Context, skillName, reason string, requireRuntimeProof bool) (string, error) {
	return m.UploadNowWithCompletedTargets(ctx, skillName, reason, requireRuntimeProof, nil)
}

func (m *SkillLifecycleManager) UploadNowWithCompletedTargets(ctx context.Context, skillName, reason string, requireRuntimeProof bool, completedTargets map[string]string) (string, error) {
	if m == nil || m.app == nil {
		return "", fmt.Errorf("skill lifecycle manager not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.app.ensureInteractionInfra()
	if m.app.skillExecutor == nil {
		return "", fmt.Errorf("skill executor not initialized")
	}
	// Re-check after executor initialization so aliases resolve to the
	// canonical registered Skill while direct/manual upload calls remain
	// protected by the same queue gate as enqueue and retry paths.
	canonicalSkillName := skillName
	if target := m.findRegisteredSkill(skillName); target != nil {
		canonicalSkillName = target.Name
	}
	if err := m.ensureEvolutionUploadAdmission(canonicalSkillName); err != nil {
		return "", err
	}
	m.app.ensureSkillMarketClient()
	if m.app.skillMarketClient == nil {
		return "", fmt.Errorf("skill market client not initialized")
	}

	// Pre-package: auto-fix portability issues on the SOURCE directory so that
	// fixes persist across uploads. Previously auto-fix only ran on the tmpDir
	// copy (which was deleted after upload), causing the same issues to reappear
	// on every upload attempt.
	if target := m.findRegisteredSkill(skillName); target != nil && strings.TrimSpace(target.SkillDir) != "" {
		if prepErr := m.prepareUploadSourceWithCheckedIndex(canonicalSkillName, target.SkillDir); prepErr != nil {
			return "", prepErr
		}
	}

	zipPath, tmpDir, err := m.app.packageSkillForMarketWithDirForOutbound(skillName)
	if err != nil {
		return "", fmt.Errorf("package skill: %w", err)
	}
	defer os.Remove(zipPath)
	defer os.RemoveAll(tmpDir)

	// Validate the packaged copy (auto-fix disabled since source was already fixed above).
	preflight, err := skill.PrepareSkillForUploadWithOptions(tmpDir, skill.UploadPreflightOptions{AutoFix: false})
	if err != nil {
		return "", fmt.Errorf("upload preflight failed: %w", err)
	}
	if !preflight.Portable() {
		return "", &skillUploadBlockedError{Message: skill.FormatUploadPreflight(preflight), Score: 0}
	}
	report := preflight.Report
	if report == nil {
		return "", fmt.Errorf("upload preflight produced no portability report")
	}
	target := m.findRegisteredSkill(skillName)
	qualityEntry, loadErr := loadMarketPackageSkillEntry(tmpDir, target)
	if loadErr != nil {
		return "", fmt.Errorf("load packaged skill entry: %w", loadErr)
	}
	quality := evaluateSkillQualityForDir(qualityEntry, report, requireRuntimeProof, tmpDir)
	if target != nil && strings.TrimSpace(target.SkillDir) != "" {
		// The quality status is a persisted upload decision, so it is also
		// fenced by the latest compensation admission rather than relying only
		// on the check performed before source portability preparation.
		if err := m.ensureEvolutionUploadAdmission(canonicalSkillName); err != nil {
			return "", err
		}
		writeSkillQualityStatus(target.SkillDir, qualityEntry, quality, reasonStage(reason), requireRuntimeProof)
	}
	if !quality.MarketReady {
		msg := fmt.Sprintf("upload blocked by quality gate: score=%d reasons=%s", quality.Score, strings.Join(quality.Reasons, "; "))
		return "", &skillUploadBlockedError{Message: msg, Score: quality.Score}
	}
	cfg, err := m.app.LoadConfig()
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	email := strings.TrimSpace(cfg.RemoteEmail)
	if email == "" {
		return "", fmt.Errorf("remote_email is not configured")
	}
	// Preparation, quality evaluation and packaging happen outside a durable
	// transaction lock. Re-check the compensation queue immediately before the
	// remote submission so a newly pending recovery cannot be bypassed by a
	// stale admission decision.
	if err := m.ensureEvolutionUploadAdmission(canonicalSkillName); err != nil {
		return "", err
	}
	submissionID, err := m.app.skillMarketClient.SubmitSkillToConfiguredTargetsWithCompleted(ctx, zipPath, email, completedTargets)
	if err != nil {
		return "", fmt.Errorf("submit skill: %w", err)
	}
	if err := m.persistUploadedSkillReceipt(canonicalSkillName, "", submissionID); err != nil {
		return submissionID, &skillUploadLocalStateError{SubmissionID: submissionID, Err: err}
	}
	return submissionID, nil
}

// prepareUploadSourceWithCheckedIndex applies upload portability fixes to the
// authoritative source while serializing the mutation with other Skill writes.
// Any checked index failure restores both the source directory and derived
// indexes before returning, so callers never upload an unroutable revision.
func (m *SkillLifecycleManager) prepareUploadSourceWithCheckedIndex(skillName, skillDir string) error {
	if m == nil || m.app == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	if m.app.skillExecutor != nil {
		m.app.skillExecutor.suspendStatusOverlayPersistence()
		defer m.app.skillExecutor.resumeStatusOverlayPersistence()
	}
	m.app.installMutex.Lock()
	defer m.app.installMutex.Unlock()
	// Admission was checked by UploadNow before entering this helper, but the
	// call may have waited behind another transaction.  Re-check under the lock
	// before snapshotting or rewriting the authoritative source directory.
	if err := m.ensureEvolutionUploadAdmission(skillName); err != nil {
		return err
	}
	snapshotDir, cleanupSnapshot, snapshotErr := snapshotSkillDirForRollback(skillDir)
	if snapshotErr != nil {
		return fmt.Errorf("snapshot source skill before upload preflight: %w", snapshotErr)
	}
	defer cleanupSnapshot()
	preflight, fixErr := skill.PrepareSkillForUpload(skillDir)
	if fixErr != nil {
		restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir)
		if restoreErr != nil {
			return fmt.Errorf("source upload preflight failed: %w; rollback failed: %v", fixErr, restoreErr)
		}
		return fmt.Errorf("source upload preflight failed; changes rolled back: %w", fixErr)
	}
	if preflight == nil || len(preflight.AutoFixed) == 0 {
		return nil
	}
	if indexErr := m.app.refreshSkillIndexesAfterMutationChecked(skillName); indexErr != nil {
		restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir)
		if restoreErr == nil {
			var restored []corelib.NLSkillEntry
			if m.app.skillExecutor != nil {
				restored = m.app.skillExecutor.loadSkills()
			}
			restoreErr = m.app.refreshSkillIndexesAfterRollbackChecked(skillName, restored)
		}
		if restoreErr != nil {
			return fmt.Errorf("source upload preflight index refresh failed: %w; rollback failed: %v", indexErr, restoreErr)
		}
		return fmt.Errorf("source upload preflight index refresh failed; changes rolled back: %w", indexErr)
	}
	return nil
}

// persistUploadedSkillReceipt records a completed remote submission locally.
// Registered skills must use SkillExecutor so config overlays and scanner
// state stay aligned. An ad-hoc directory has no registry entry to update, so
// it persists the same atomic receipt directly beside skill.yaml.
func (m *SkillLifecycleManager) persistUploadedSkillReceipt(skillName, skillDir, submissionID string) error {
	if m == nil || m.app == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	if m.app.skillExecutor != nil {
		if registered := m.findRegisteredSkill(skillName); registered != nil {
			return m.app.skillExecutor.MarkUploaded(registered.Name, submissionID)
		}
	}
	if strings.TrimSpace(skillDir) == "" {
		return fmt.Errorf("submitted skill %q is no longer registered and has no source directory for its upload receipt", skillName)
	}
	// Ad-hoc directory uploads do not pass through SkillExecutor.MarkUploaded,
	// so enforce the same durable compensation admission and process-wide
	// serialization before writing upload_status.json.  Re-check after waiting
	// for the lock to close the race with a transaction that becomes pending
	// while this remote-submission callback is queued.
	if err := ensureSkillEvolutionMutationAdmission(m.app, skillName); err != nil {
		return err
	}
	if m.app.skillExecutor != nil {
		m.app.skillExecutor.suspendStatusOverlayPersistence()
		defer m.app.skillExecutor.resumeStatusOverlayPersistence()
	}
	m.app.installMutex.Lock()
	defer m.app.installMutex.Unlock()
	if err := ensureSkillEvolutionMutationAdmission(m.app, skillName); err != nil {
		return err
	}
	return writeSkillUploadStatusAtomic(skillDir, submissionID)
}

func (m *SkillLifecycleManager) uploadQueueItem(ctx context.Context, item SkillUploadQueueItem) (string, error) {
	if strings.TrimSpace(item.SkillDir) == "" {
		return m.UploadNowWithCompletedTargets(ctx, item.SkillName, item.Reason, item.RequireRuntime, item.UploadedTargets)
	}
	return m.UploadDirNowWithCompletedTargets(ctx, item.SkillName, item.SkillDir, item.Reason, item.RequireRuntime, item.UploadedTargets)
}

func (m *SkillLifecycleManager) UploadDirNow(ctx context.Context, skillName, skillDir, reason string, requireRuntimeProof bool) (string, error) {
	return m.UploadDirNowWithCompletedTargets(ctx, skillName, skillDir, reason, requireRuntimeProof, nil)
}

func (m *SkillLifecycleManager) UploadDirNowWithCompletedTargets(ctx context.Context, skillName, skillDir, reason string, requireRuntimeProof bool, completedTargets map[string]string) (string, error) {
	if m == nil || m.app == nil {
		return "", fmt.Errorf("skill lifecycle manager not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	skillDir = strings.TrimSpace(skillDir)
	if skillDir == "" {
		return "", fmt.Errorf("skill directory is empty")
	}
	// Resolve a name from the package definition only when the caller omitted
	// one; this read-only probe lets the queue gate run before any portability
	// auto-fix or runtime/client setup can write state. UploadDirNow is also used
	// by queue retries, so an unreadable compensation log must block before
	// prepareSkillDirForMarket mutates skill.yaml in place.
	skillName = strings.TrimSpace(skillName)
	if skillName == "" {
		candidate, loadErr := loadMarketPackageSkillEntry(skillDir, nil)
		if loadErr != nil {
			return "", fmt.Errorf("load skill entry for upload admission: %w", loadErr)
		}
		if candidate != nil {
			skillName = strings.TrimSpace(candidate.Name)
		}
	}
	if skillName == "" {
		return "", fmt.Errorf("skill name is empty")
	}
	// This must precede PrepareSkillDirForMarket: that helper may persist
	// portability fixes to the authoritative directory. A pending or unreadable
	// evolution queue is a global integrity failure and therefore forbids even
	// that pre-upload mutation.
	if err := m.ensureEvolutionUploadAdmission(skillName); err != nil {
		return "", err
	}
	m.app.ensureSkillMarketClient()
	if m.app.skillMarketClient == nil {
		return "", fmt.Errorf("skill market client not initialized")
	}

	_, report, err := prepareSkillDirForMarket(skillDir, true, m.app)
	if err != nil {
		return "", fmt.Errorf("prepare skill dir: %w", err)
	}
	entry, err := loadMarketPackageSkillEntry(skillDir, nil)
	if err != nil {
		return "", fmt.Errorf("load skill entry: %w", err)
	}
	if strings.TrimSpace(entry.Name) == "" {
		entry.Name = skillName
	}
	if err := m.ensureEvolutionUploadAdmission(entry.Name); err != nil {
		return "", err
	}
	entry.SkillDir = skillDir
	registered := m.findRegisteredSkill(entry.Name)
	if registered != nil {
		mergeSkillPackagingRuntimeFields(entry, registered)
	}
	quality := evaluateSkillQuality(entry, report, requireRuntimeProof)
	writeSkillQualityStatus(skillDir, entry, quality, reasonStage(reason), requireRuntimeProof)
	if !quality.MarketReady {
		msg := fmt.Sprintf("upload blocked by quality gate: score=%d reasons=%s", quality.Score, strings.Join(quality.Reasons, "; "))
		return "", &skillUploadBlockedError{Message: msg, Score: quality.Score}
	}
	cfg, err := m.app.LoadConfig()

	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	email := strings.TrimSpace(cfg.RemoteEmail)
	if email == "" {
		return "", fmt.Errorf("remote_email is not configured")
	}
	tmpDir, err := os.MkdirTemp("", "skill-package-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	if err := copyDirContents(skillDir, tmpDir); err != nil {
		return "", fmt.Errorf("copy skill dir for package: %w", err)
	}
	if err := writePackageViewSkillYAML(tmpDir, entry); err != nil {
		return "", err
	}
	tmpPreflight, err := skill.PrepareSkillForUpload(tmpDir)
	if err != nil {
		return "", fmt.Errorf("validate skill package: %w", err)
	}
	if !tmpPreflight.Portable() {
		return "", &skillUploadBlockedError{Message: skill.FormatUploadPreflight(tmpPreflight), Score: 0}
	}
	tmpReport := tmpPreflight.Report
	if tmpReport == nil {
		return "", fmt.Errorf("validate skill package: upload preflight produced no portability report")
	}
	packageQuality := evaluateSkillQualityForDir(entry, tmpReport, requireRuntimeProof, tmpDir)
	if !packageQuality.MarketReady {
		msg := fmt.Sprintf("upload blocked by package quality gate: score=%d reasons=%s", packageQuality.Score, strings.Join(packageQuality.Reasons, "; "))
		return "", &skillUploadBlockedError{Message: msg, Score: packageQuality.Score}
	}
	if err := scanSkillDirForOutboundPackage(tmpDir, m.app); err != nil {
		return "", err
	}
	if err := writeSkillPackageManifest(tmpDir, entry, packageQuality, reasonStage(reason), requireRuntimeProof); err != nil {
		return "", fmt.Errorf("write skill package manifest: %w", err)
	}
	// Re-check immediately before crossing the remote side-effect boundary.
	// Preparation and packaging can take long enough for another transaction to
	// enqueue a compensation; never submit a package using an admission snapshot
	// that is no longer current.
	if err := m.ensureEvolutionUploadAdmission(entry.Name); err != nil {
		return "", err
	}
	tempDir := m.app.GetTempDir()
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare temp dir for skill package: %w", err)
	}
	zipFile, err := os.CreateTemp(tempDir, fmt.Sprintf("skill-%s-*.zip", toKebabCase(entry.Name)))
	if err != nil {
		return "", fmt.Errorf("create temp zip path for skill package: %w", err)
	}
	zipPath := zipFile.Name()
	_ = zipFile.Close()
	defer os.Remove(zipPath)
	if err := zipDirectory(tmpDir, zipPath); err != nil {
		return "", fmt.Errorf("package skill dir: %w", err)
	}

	submissionID, err := m.app.skillMarketClient.SubmitSkillToConfiguredTargetsWithCompleted(ctx, zipPath, email, completedTargets)
	if err != nil {
		return "", fmt.Errorf("submit skill: %w", err)
	}
	if err := m.persistUploadedSkillReceipt(entry.Name, skillDir, submissionID); err != nil {
		return submissionID, &skillUploadLocalStateError{SubmissionID: submissionID, Err: err}
	}
	return submissionID, nil
}

func (m *SkillLifecycleManager) ProcessPendingUploads(ctx context.Context, limit int) error {
	return m.processPendingUploads(ctx, limit, "", false)
}

func (m *SkillLifecycleManager) processPendingUploads(ctx context.Context, limit int, skillName string, forceReady bool) error {
	if m == nil || m.app == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.processMu.Lock()
	defer m.processMu.Unlock()
	// Check once before selecting queue items. A malformed/unsupported
	// compensation queue is a system-wide integrity failure, not an ordinary
	// upload retry; stop without mutating upload attempts or statuses.
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return &skillEvolutionAdmissionError{Message: fmt.Sprintf("upload blocked: evolution compensation queue unavailable: %v", err)}
	}
	processed := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if limit > 0 && processed >= limit {
			return nil
		}
		item, ok, err := m.nextPendingItemMatching(time.Now(), skillName, forceReady)
		if err != nil || !ok {
			return err
		}
		processed++
		if item.Status == skillUploadStatusRemoteSubmitted {
			if err := m.persistUploadedSkillReceipt(item.SkillName, item.SkillDir, item.SubmissionID); err != nil {
				m.markUploadFailed(item.ID, &skillUploadLocalStateError{SubmissionID: item.SubmissionID, Err: err})
				continue
			}
			m.markUploaded(item.ID, item.SubmissionID)
			continue
		}
		if err := m.ensureEvolutionUploadAdmission(item.SkillName); err != nil {
			m.markUploadFailed(item.ID, err)
			continue
		}
		submissionID, uploadErr := m.uploadQueueItem(ctx, item)
		if uploadErr != nil {
			m.markUploadFailed(item.ID, uploadErr)
			continue
		}
		m.markUploaded(item.ID, submissionID)
	}
}

func (m *SkillLifecycleManager) EvaluateInstalledSkills(requireRuntimeProof bool) ([]SkillQualityStatus, error) {
	if m == nil || m.app == nil {
		return nil, fmt.Errorf("skill lifecycle manager not initialized")
	}
	// Quality auditing persists quality_status.json and may apply portability
	// fixes through prepareSkillDirForMarket. Treat it as a governed mutation:
	// an unreadable queue or a pending compensation must stop the entire audit
	// before the first authoritative Skill directory is touched.
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return nil, fmt.Errorf("skill quality audit blocked: evolution compensation queue unavailable: %w", err)
	}
	m.app.ensureInteractionInfra()
	if m.app.skillExecutor == nil {
		return nil, fmt.Errorf("skill executor not initialized")
	}
	skills := append([]corelib.NLSkillEntry(nil), m.app.skillExecutor.loadSkills()...)

	statuses := make([]SkillQualityStatus, 0, len(skills))
	for i := range skills {
		entry := &skills[i]
		if err := m.ensureEvolutionUploadAdmission(entry.Name); err != nil {
			return nil, err
		}
		if strings.TrimSpace(entry.SkillDir) == "" {
			quality := evaluateSkillQuality(entry, nil, requireRuntimeProof)
			statuses = append(statuses, buildSkillQualityStatus("", entry, quality, "audit", requireRuntimeProof))
			continue
		}
		_, report, err := prepareSkillDirForMarket(entry.SkillDir, true, m.app)
		if err != nil {
			quality := skillQualityReport{Score: 0, MarketReady: false, Reasons: []string{"portability preparation failed: " + err.Error()}}
			writeSkillQualityStatus(entry.SkillDir, entry, quality, "audit", requireRuntimeProof)
			statuses = append(statuses, buildSkillQualityStatus(entry.SkillDir, entry, quality, "audit", requireRuntimeProof))
			continue
		}
		qualityEntry := entry
		if reloaded, err := loadMarketPackageSkillEntry(entry.SkillDir, entry); err == nil {
			qualityEntry = reloaded
		}
		quality := evaluateSkillQuality(qualityEntry, report, requireRuntimeProof)
		writeSkillQualityStatus(entry.SkillDir, qualityEntry, quality, "audit", requireRuntimeProof)
		statuses = append(statuses, buildSkillQualityStatus(entry.SkillDir, qualityEntry, quality, "audit", requireRuntimeProof))
	}
	return statuses, nil
}

func (m *SkillLifecycleManager) RetryBlockedAndProcess(ctx context.Context, skillName string, limit int) error {
	if err := m.RetryBlocked(skillName); err != nil {
		return err
	}
	return m.processPendingUploads(ctx, limit, skillName, strings.TrimSpace(skillName) != "")
}

func (m *SkillLifecycleManager) RetryBlocked(skillName string) error {
	if m == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	// Moving a blocked item back to pending is itself an upload admission
	// decision. Do not let the manual retry endpoint bypass the same durable
	// compensation/integrity gate enforced by enqueue and queue processing.
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return &skillEvolutionAdmissionError{Message: fmt.Sprintf("upload blocked: evolution compensation queue unavailable: %v", err)}
	}
	skillName = strings.TrimSpace(skillName)
	if skillName != "" {
		var pipeline *skill.EvolutionPipeline
		if m.app != nil {
			pipeline = m.app.evolutionPipeline
		}
		if pipeline == nil {
			pipeline = skill.NewEvolutionPipeline()
		}
		if pipeline.HasPendingCompensation(skillName) {
			return &skillEvolutionAdmissionError{Message: fmt.Sprintf("upload blocked: pending evolution compensation for skill %q", skillName)}
		}
	}
	// Snapshot matching blocked items under m.mu, then run portability/scan
	// re-evaluation outside m.mu so m.mu is never held across app.installMutex
	// or slow filesystem work.
	m.mu.Lock()
	snap, err := m.loadQueueLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)
	reEvaluated := make(map[string]SkillUploadQueueItem)
	for _, item := range snap.Items {
		if item.Status != skillUploadStatusBlocked {
			continue
		}
		if skillName != "" && !strings.EqualFold(item.SkillName, skillName) {
			continue
		}
		origID := item.ID
		// Retry-all must apply the same per-Skill admission as a named retry.
		// Otherwise a pending compensation for one blocked item could be hidden
		// simply by omitting the optional skill name and the re-evaluation below
		// would rewrite its authoritative directory/quality status.
		if m.app != nil {
			if admissionErr := m.ensureEvolutionUploadAdmission(item.SkillName); admissionErr != nil {
				item.LastError = admissionErr.Error()
				item.UpdatedAt = now
				reEvaluated[origID] = item
				continue
			}
		}
		if strings.TrimSpace(item.SkillDir) != "" {
			updated, _ := m.reevaluateBlockedUploadItem(item, now)
			reEvaluated[origID] = updated
		} else {
			item.Status = skillUploadStatusPending
			item.LastError = ""
			item.NextAttemptAt = ""
			item.UpdatedAt = now
			reEvaluated[origID] = item
		}
	}
	if len(reEvaluated) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return err
	}
	changed := false
	for i := range q.Items {
		if q.Items[i].Status != skillUploadStatusBlocked {
			continue
		}
		if updated, ok := reEvaluated[q.Items[i].ID]; ok {
			q.Items[i] = updated
			changed = true
		}
	}
	if !changed {
		return nil
	}
	q.Items = dedupeSkillUploadQueueItems(q.Items)
	return m.saveQueueLocked(q)
}

func (m *SkillLifecycleManager) reevaluateBlockedUploadItem(item SkillUploadQueueItem, now string) (SkillUploadQueueItem, bool) {
	// This helper mutates the source directory (portability auto-fix) and writes
	// quality_status.json. Keep a second admission fence here so future callers
	// cannot accidentally invoke it without the RetryBlocked loop's guard.
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		item.LastError = "upload blocked: evolution compensation queue unavailable: " + err.Error()
		item.UpdatedAt = now
		return item, false
	}
	if m.app != nil {
		if err := m.ensureEvolutionUploadAdmission(item.SkillName); err != nil {
			item.LastError = err.Error()
			item.UpdatedAt = now
			return item, false
		}
	}
	_, report, err := prepareSkillDirForMarket(item.SkillDir, true, m.app)
	if err != nil {
		item.LastError = "portability preparation failed: " + err.Error()
		item.QualityScore = 0
		item.UpdatedAt = now
		return item, false
	}
	entry, err := loadMarketPackageSkillEntry(item.SkillDir, nil)
	if err != nil {
		item.LastError = "load skill entry failed: " + err.Error()
		item.QualityScore = 0
		item.UpdatedAt = now
		return item, false
	}
	if strings.TrimSpace(entry.Name) == "" {
		entry.Name = item.SkillName
	}
	entry.SkillDir = item.SkillDir
	entry = m.mergeRegisteredRuntimeStats(entry)
	quality := evaluateSkillQuality(entry, report, item.RequireRuntime)
	// The preparation/read phase can be long enough for a new compensation to
	// appear. Do not persist quality evidence or move the queue back to pending
	// using that stale admission snapshot.
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		item.LastError = "upload blocked: evolution compensation queue unavailable: " + err.Error()
		item.UpdatedAt = now
		return item, false
	}
	if m.app != nil {
		if err := m.ensureEvolutionUploadAdmission(entry.Name); err != nil {
			item.LastError = err.Error()
			item.UpdatedAt = now
			return item, false
		}
	}
	writeSkillQualityStatus(item.SkillDir, entry, quality, reasonStage(item.Reason), item.RequireRuntime)
	localHash := skillDirHash(item.SkillDir)
	item.SkillName = entry.Name
	item.LocalHash = localHash
	item.ID = skillUploadQueueID(entry.Name, localHash)
	item.QualityScore = quality.Score
	item.UpdatedAt = now
	if !quality.MarketReady {
		item.Status = skillUploadStatusBlocked
		item.LastError = fmt.Sprintf("quality gate blocked upload: score=%d reasons=%s", quality.Score, strings.Join(quality.Reasons, "; "))
		return item, false
	}
	item.Status = skillUploadStatusPending
	item.LastError = ""
	item.NextAttemptAt = ""
	return item, true
}

func dedupeSkillUploadQueueItems(items []SkillUploadQueueItem) []SkillUploadQueueItem {
	seen := make(map[string]int, len(items))
	out := make([]SkillUploadQueueItem, 0, len(items))
	for _, item := range items {
		if idx, ok := seen[item.ID]; ok {
			if uploadQueueItemRank(item) >= uploadQueueItemRank(out[idx]) {
				out[idx] = item
			}
			continue
		}
		seen[item.ID] = len(out)
		out = append(out, item)
	}
	return out
}

func uploadQueueItemRank(item SkillUploadQueueItem) int {
	switch item.Status {
	case skillUploadStatusUploaded:
		return 6
	case skillUploadStatusRemoteSubmitted:
		return 5
	case skillUploadStatusUploading:
		return 4
	case skillUploadStatusPending:
		return 3
	case skillUploadStatusFailed:
		return 2
	case skillUploadStatusBlocked:
		return 1
	default:
		return 0
	}
}

func (m *SkillLifecycleManager) ListUploadQueue() ([]SkillUploadQueueItem, error) {
	if m == nil {
		return nil, fmt.Errorf("skill lifecycle manager not initialized")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return nil, err
	}
	return append([]SkillUploadQueueItem(nil), q.Items...), nil
}

// PurgeLegacyGeneratedUploads removes pending/failed queue items enqueued by
// the retired generation-time auto upload (reason "generated_upload"). Those
// skills were queued without any real run and must not be uploaded under the
// success-run threshold policy. Blocked items are kept for manual review, and
// a skill that later reaches the threshold is re-enqueued by the run path
// with reason "auto_upload".
func (m *SkillLifecycleManager) PurgeLegacyGeneratedUploads() (int, error) {
	if m == nil {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return 0, err
	}
	kept := make([]SkillUploadQueueItem, 0, len(q.Items))
	purged := 0
	for _, item := range q.Items {
		if item.Reason == "generated_upload" &&
			(item.Status == skillUploadStatusPending || item.Status == skillUploadStatusFailed) {
			purged++
			continue
		}
		kept = append(kept, item)
	}
	if purged == 0 {
		return 0, nil
	}
	q.Items = kept
	if err := m.saveQueueLocked(q); err != nil {
		return 0, err
	}
	return purged, nil
}

func (m *SkillLifecycleManager) mergeRegisteredRuntimeStats(entry *corelib.NLSkillEntry) *corelib.NLSkillEntry {
	if entry == nil {
		return nil
	}
	registered := m.findRegisteredSkill(entry.Name)
	if registered == nil && strings.TrimSpace(entry.SkillDir) != "" {
		registered = m.findRegisteredSkill(filepath.Base(entry.SkillDir))
	}
	if registered == nil {
		return entry
	}
	entry.UsageCount = registered.UsageCount
	entry.SuccessCount = registered.SuccessCount
	entry.FailureCount = registered.FailureCount
	entry.WorkaroundCount = registered.WorkaroundCount
	entry.LastUsedAt = registered.LastUsedAt
	entry.LastError = registered.LastError
	entry.RepairAttemptCount = registered.RepairAttemptCount
	entry.LastRepairAt = registered.LastRepairAt
	entry.RepairHistory = append([]corelib.SkillRepairRecord(nil), registered.RepairHistory...)
	return entry
}

func (m *SkillLifecycleManager) resolveSkillEntry(skillName, skillDir string) (*corelib.NLSkillEntry, error) {
	if strings.TrimSpace(skillDir) != "" {
		entry, err := loadImportedSkillEntry(skillDir)
		if err == nil {
			if strings.TrimSpace(entry.Name) == "" {
				entry.Name = skillName
			}
			entry.SkillDir = skillDir
			return entry, nil
		}
	}
	if entry := m.findRegisteredSkill(skillName); entry != nil {
		return entry, nil
	}
	return nil, fmt.Errorf("skill %q not found", skillName)
}

func (m *SkillLifecycleManager) findRegisteredSkill(skillName string) *corelib.NLSkillEntry {
	if m == nil || m.app == nil {
		return nil
	}
	if m.app.skillExecutor == nil {
		m.app.ensureRemoteInfra()
	}
	if m.app.skillExecutor == nil {
		return nil
	}
	for _, s := range m.app.skillExecutor.loadSkills() {
		if s.MatchesName(skillName) {
			cp := s
			return &cp
		}
	}
	return nil
}

func (m *SkillLifecycleManager) recordBlocked(skillName, skillDir, reason, localHash string, requireRuntimeProof bool, msg string, score int) *SkillUploadQueueItem {
	item := SkillUploadQueueItem{
		ID:             skillUploadQueueID(skillName, localHash),
		SkillName:      skillName,
		SkillDir:       skillDir,
		LocalHash:      localHash,
		Reason:         reason,
		Status:         skillUploadStatusBlocked,
		LastError:      msg,
		QualityScore:   score,
		RequireRuntime: requireRuntimeProof,
		CreatedAt:      time.Now().Format(time.RFC3339),
		UpdatedAt:      time.Now().Format(time.RFC3339),
	}
	if err := m.saveOrReplace(item); err != nil {
		log.Printf("[skill-lifecycle] persist blocked queue item failed: %v", err)
	}
	return &item
}

func (m *SkillLifecycleManager) findUploadedQueueItem(skillName, localHash string) (*SkillUploadQueueItem, bool, error) {
	if strings.TrimSpace(localHash) == "" {
		return nil, false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return nil, false, err
	}
	id := skillUploadQueueID(skillName, localHash)
	for i := range q.Items {
		if q.Items[i].ID == id && q.Items[i].Status == skillUploadStatusUploaded {
			item := q.Items[i]
			return &item, true, nil
		}
	}
	return nil, false, nil
}

func (m *SkillLifecycleManager) upsertPending(skillName, skillDir, localHash, reason string, requireRuntimeProof bool, score int) (*SkillUploadQueueItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now().Format(time.RFC3339)
	id := skillUploadQueueID(skillName, localHash)
	for i := range q.Items {
		if q.Items[i].ID == id {
			if q.Items[i].Status == skillUploadStatusUploaded || q.Items[i].Status == skillUploadStatusRemoteSubmitted {
				return &q.Items[i], nil
			}
			q.Items[i].SkillDir = skillDir
			q.Items[i].Reason = reason
			q.Items[i].Status = skillUploadStatusPending
			q.Items[i].LastError = ""
			q.Items[i].NextAttemptAt = ""
			q.Items[i].QualityScore = score
			q.Items[i].RequireRuntime = requireRuntimeProof
			q.Items[i].UpdatedAt = now
			if err := m.saveQueueLocked(q); err != nil {
				return nil, err
			}
			return &q.Items[i], nil
		}
	}
	item := SkillUploadQueueItem{
		ID:             id,
		SkillName:      skillName,
		SkillDir:       skillDir,
		LocalHash:      localHash,
		Reason:         reason,
		Status:         skillUploadStatusPending,
		QualityScore:   score,
		RequireRuntime: requireRuntimeProof,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	q.Items = append(q.Items, item)
	if err := m.saveQueueLocked(q); err != nil {
		return nil, err
	}
	return &item, nil
}

func (m *SkillLifecycleManager) nextPendingItem(now time.Time) (SkillUploadQueueItem, bool, error) {
	return m.nextPendingItemMatching(now, "", false)
}

func (m *SkillLifecycleManager) nextPendingItemMatching(now time.Time, skillName string, forceReady bool) (SkillUploadQueueItem, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return SkillUploadQueueItem{}, false, err
	}
	filter := strings.TrimSpace(skillName)
	forceNamedRetry := forceReady && filter != ""
	for i := range q.Items {
		if filter != "" && !strings.EqualFold(q.Items[i].SkillName, filter) {
			continue
		}
		status := q.Items[i].Status
		if status == skillUploadStatusRemoteSubmitted {
			if !forceNamedRetry && !uploadQueueItemDue(q.Items[i], now) {
				continue
			}
			q.Items[i].UpdatedAt = now.Format(time.RFC3339)
			item := q.Items[i]
			if err := m.saveQueueLocked(q); err != nil {
				return SkillUploadQueueItem{}, false, err
			}
			return item, true, nil
		}
		if status == skillUploadStatusUploading {
			updatedAt, err := time.Parse(time.RFC3339, q.Items[i].UpdatedAt)
			if err == nil && now.Sub(updatedAt) < skillUploadLeaseTimeout {
				continue
			}
			q.Items[i].Status = skillUploadStatusFailed
			q.Items[i].LastError = "upload lease expired; retrying"
			q.Items[i].NextAttemptAt = ""
		} else if status != skillUploadStatusPending && status != skillUploadStatusFailed {
			continue
		}
		if !forceNamedRetry && !uploadQueueItemDue(q.Items[i], now) {
			continue
		}
		q.Items[i].Status = skillUploadStatusUploading
		q.Items[i].UpdatedAt = now.Format(time.RFC3339)
		item := q.Items[i]
		if err := m.saveQueueLocked(q); err != nil {
			return SkillUploadQueueItem{}, false, err
		}
		return item, true, nil
	}
	return SkillUploadQueueItem{}, false, nil
}

func uploadQueueItemDue(item SkillUploadQueueItem, now time.Time) bool {
	if strings.TrimSpace(item.NextAttemptAt) == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, item.NextAttemptAt)
	return err != nil || !now.Before(t)
}

func (m *SkillLifecycleManager) markUploadFailed(id string, uploadErr error) {
	if m == nil || uploadErr == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		log.Printf("[skill-lifecycle] load queue after failure failed: %v", err)
		return
	}
	now := time.Now()
	var blocked *skillUploadBlockedError
	var admission *skillEvolutionAdmissionError
	var partial *skillSubmitPartialError
	var localState *skillUploadLocalStateError
	for i := range q.Items {
		if q.Items[i].ID != id {
			continue
		}
		if errors.As(uploadErr, &blocked) {
			q.Items[i].Status = skillUploadStatusBlocked
			q.Items[i].LastError = blocked.Error()
			q.Items[i].QualityScore = blocked.Score
			q.Items[i].NextAttemptAt = ""
			q.Items[i].UpdatedAt = now.Format(time.RFC3339)
			break
		}
		if errors.As(uploadErr, &admission) {
			q.Items[i].Status = skillUploadStatusBlocked
			q.Items[i].LastError = admission.Error()
			q.Items[i].QualityScore = 0
			q.Items[i].NextAttemptAt = ""
			q.Items[i].UpdatedAt = now.Format(time.RFC3339)
			break
		}
		if errors.As(uploadErr, &localState) && strings.TrimSpace(localState.SubmissionID) != "" {
			q.Items[i].Attempts++
			q.Items[i].Status = skillUploadStatusRemoteSubmitted
			q.Items[i].SubmissionID = strings.TrimSpace(localState.SubmissionID)
			if parsed := m.parseUploadedTargetResults(localState.SubmissionID); len(parsed) > 0 {
				if q.Items[i].UploadedTargets == nil {
					q.Items[i].UploadedTargets = map[string]string{}
				}
				for target, targetSubmissionID := range parsed {
					q.Items[i].UploadedTargets[target] = targetSubmissionID
				}
			}
			q.Items[i].LastError = localState.Error()
			q.Items[i].UpdatedAt = now.Format(time.RFC3339)
			q.Items[i].NextAttemptAt = now.Add(skillUploadBackoff(q.Items[i].Attempts)).Format(time.RFC3339)
			break
		}
		if errors.As(uploadErr, &partial) && len(partial.Completed) > 0 {
			if q.Items[i].UploadedTargets == nil {
				q.Items[i].UploadedTargets = map[string]string{}
			}
			for target, submissionID := range normalizedSkillSubmitTargetResults(partial.Completed) {
				q.Items[i].UploadedTargets[target] = submissionID
			}
		}
		q.Items[i].Attempts++
		q.Items[i].Status = skillUploadStatusFailed
		q.Items[i].LastError = uploadErr.Error()
		q.Items[i].UpdatedAt = now.Format(time.RFC3339)
		q.Items[i].NextAttemptAt = now.Add(skillUploadBackoff(q.Items[i].Attempts)).Format(time.RFC3339)
		break
	}
	if err := m.saveQueueLocked(q); err != nil {
		log.Printf("[skill-lifecycle] save queue after failure failed: %v", err)
	}
}

func (m *SkillLifecycleManager) markUploaded(id, submissionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		log.Printf("[skill-lifecycle] load queue after upload failed: %v", err)
		return
	}
	now := time.Now().Format(time.RFC3339)
	for i := range q.Items {
		if q.Items[i].ID != id {
			continue
		}
		q.Items[i].Status = skillUploadStatusUploaded
		q.Items[i].SubmissionID = submissionID
		q.Items[i].UploadedTargets = map[string]string{}
		for target, targetSubmissionID := range m.parseUploadedTargetResults(submissionID) {
			q.Items[i].UploadedTargets[target] = targetSubmissionID
		}
		q.Items[i].LastError = ""
		q.Items[i].NextAttemptAt = ""
		q.Items[i].UpdatedAt = now
		break
	}
	if err := m.saveQueueLocked(q); err != nil {
		log.Printf("[skill-lifecycle] save queue after upload failed: %v", err)
	}
}

func (m *SkillLifecycleManager) parseUploadedTargetResults(submissionID string) map[string]string {
	if strings.Contains(submissionID, "=") || strings.Contains(submissionID, ";") {
		return parseSkillSubmitTargetResults(submissionID)
	}
	if m == nil || m.app == nil {
		return parseSkillSubmitTargetResults(submissionID)
	}
	cfg, err := m.app.LoadConfig()
	if err != nil {
		return parseSkillSubmitTargetResults(submissionID)
	}
	hasEnterpriseHub := strings.TrimSpace(cfg.RemoteHubURL) != "" && strings.TrimSpace(cfg.RemoteViewerToken) != ""
	targets := cfg.CapabilityMarketPolicy.UploadTargets(hasEnterpriseHub)
	if len(targets) == 1 && strings.TrimSpace(submissionID) != "" {
		return map[string]string{targets[0]: strings.TrimSpace(submissionID)}
	}
	return parseSkillSubmitTargetResults(submissionID)
}

func (m *SkillLifecycleManager) saveOrReplace(item SkillUploadQueueItem) error {
	if m == nil {
		return fmt.Errorf("skill lifecycle manager not initialized")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	q, err := m.loadQueueLocked()
	if err != nil {
		return err
	}
	for i := range q.Items {
		if q.Items[i].ID == item.ID {
			if q.Items[i].Status == skillUploadStatusUploaded || q.Items[i].Status == skillUploadStatusRemoteSubmitted {
				return nil
			}
			if q.Items[i].CreatedAt != "" {
				item.CreatedAt = q.Items[i].CreatedAt
			}
			q.Items[i] = item
			return m.saveQueueLocked(q)
		}
	}
	q.Items = append(q.Items, item)
	return m.saveQueueLocked(q)
}

func (m *SkillLifecycleManager) loadQueueLocked() (skillUploadQueueFile, error) {
	var q skillUploadQueueFile
	if strings.TrimSpace(m.queuePath) == "" {
		return q, fmt.Errorf("skill upload queue path is empty")
	}
	data, err := os.ReadFile(m.queuePath)
	if os.IsNotExist(err) {
		return q, nil
	}
	if err != nil {
		return q, err
	}
	if len(data) == 0 {
		return q, nil
	}
	if err := json.Unmarshal(data, &q); err != nil {
		return q, err
	}
	return q, nil
}

func (m *SkillLifecycleManager) saveQueueLocked(q skillUploadQueueFile) error {
	if strings.TrimSpace(m.queuePath) == "" {
		return fmt.Errorf("skill upload queue path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(m.queuePath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.AtomicWriteFile(m.queuePath, data, 0o644)
}

func skillUploadQueueID(skillName, localHash string) string {
	key := strings.ToLower(strings.TrimSpace(skillName)) + "\x00" + strings.TrimSpace(localHash)
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("suq_%x", sum[:8])
}

func skillUploadBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > 6 {
		attempts = 6
	}
	return time.Duration(1<<uint(attempts-1)) * time.Minute
}

func reasonStage(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "upload_queue"
	}
	return reason
}
