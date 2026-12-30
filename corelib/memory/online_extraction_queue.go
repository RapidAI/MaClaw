package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	onlineExtractionBatchSize          = 20
	onlineExtractionMaxAttempts        = 5
	onlineExtractionPreemptDelay       = 10 * time.Second
	onlineExtractionMaxBackoff         = 15 * time.Minute
	onlineExtractionQueueDBFilename    = "online_extraction_queue.db"
	onlineExtractionLegacyJSONFilename = "online-extraction-queue.json"
)

type onlineExtractionRequest struct {
	OwnerID       string                `json:"owner_id"`
	Messages      []ConversationMessage `json:"messages"`
	Summary       string                `json:"summary,omitempty"`
	ReferenceTime time.Time             `json:"reference_time"`
	WriteContext  WriteContext          `json:"write_context"`
	NotBefore     time.Time             `json:"not_before"`
	Attempts      int                   `json:"attempts,omitempty"`
	PreemptCount  int                   `json:"preempt_count,omitempty"`
	LastError     string                `json:"last_error,omitempty"`
	CreatedAt     time.Time             `json:"created_at,omitempty"`
}

type onlineExtractionQueueDisk struct {
	Requests map[string]*onlineExtractionRequest `json:"requests"`
}

type onlineExtractionQueue struct {
	extractor      *OnlineExtractor
	legacyJSONPath string
	db             *sql.DB
	ownsDB         bool

	mu             sync.Mutex
	pending        map[string]*onlineExtractionRequest
	pause          func(ownerID string) bool
	batchTimeout   time.Duration
	retryBackoff   func(attempt int) time.Duration
	preemptBackoff time.Duration
	running        bool
	stopped        bool
	wake           chan struct{}
	stopCh         chan struct{}
	done           chan struct{}
	attemptCancel  context.CancelFunc
	stopOnce       sync.Once
}

func (oe *OnlineExtractor) extractionQueue() *onlineExtractionQueue {
	oe.mu.Lock()
	defer oe.mu.Unlock()
	if oe.queue != nil {
		return oe.queue
	}
	var sharedDB *sql.DB
	legacyPath := ""
	if oe.store != nil {
		sharedDB = oe.store.sqliteDB()
		if strings.TrimSpace(oe.store.Path()) != "" {
			legacyPath = filepath.Join(filepath.Dir(oe.store.Path()), onlineExtractionLegacyJSONFilename)
		}
	}
	oe.queue = newOnlineExtractionQueue(oe, sharedDB, legacyPath)
	return oe.queue
}

func newOnlineExtractionQueue(extractor *OnlineExtractor, sharedDB *sql.DB, legacyJSONPath string) *onlineExtractionQueue {
	queue := &onlineExtractionQueue{
		extractor:      extractor,
		legacyJSONPath: legacyJSONPath,
		pending:        make(map[string]*onlineExtractionRequest),
		wake:           make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
	}
	if sharedDB != nil {
		queue.db = sharedDB
		queue.ownsDB = false
	} else if legacyJSONPath != "" {
		dbPath := filepath.Join(filepath.Dir(legacyJSONPath), onlineExtractionQueueDBFilename)
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err == nil {
			dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint(1000)"
			if db, err := sql.Open("sqlite", dsn); err == nil {
				db.SetMaxOpenConns(1)
				db.SetMaxIdleConns(1)
				queue.db = db
				queue.ownsDB = true
			} else {
				log.Printf("[online_extraction_queue] open sqlite failed: %v", err)
			}
		}
	}
	if queue.db != nil {
		if err := ensureOnlineExtractionQueueSchema(queue.db); err != nil {
			log.Printf("[online_extraction_queue] schema init failed: %v", err)
		}
	}
	queue.load()
	return queue
}

func ensureOnlineExtractionQueueSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS online_extraction_queue (
			request_key TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT '',
			project_path TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			turn_id TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			reference_time TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			preempt_count INTEGER NOT NULL DEFAULT 0,
			not_before TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE IF NOT EXISTS online_extraction_queue_messages (
			request_key TEXT NOT NULL,
			seq INTEGER NOT NULL,
			msg_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(request_key, seq)
		);
		CREATE TABLE IF NOT EXISTS online_extraction_dead_letters (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			request_key TEXT NOT NULL DEFAULT '',
			owner_id TEXT NOT NULL DEFAULT '',
			project_path TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			turn_id TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			reference_time TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			message_count INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT '',
			dead_lettered_at TEXT NOT NULL DEFAULT ''
		);
		CREATE TABLE IF NOT EXISTS online_extraction_dead_letter_messages (
			dead_letter_id INTEGER NOT NULL,
			seq INTEGER NOT NULL,
			msg_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(dead_letter_id, seq)
		);
	`)
	return err
}

func onlineExtractionRequestKey(ownerID, projectPath string) string {
	return strings.TrimSpace(ownerID) + "\x00" + semanticNormalizeProjectPath(projectPath)
}

func (oe *OnlineExtractor) EnqueueExtraction(
	ctx context.Context,
	messages []ConversationMessage,
	summary string,
	referenceTime time.Time,
	ownerID string,
	writeContexts ...WriteContext,
) error {
	if oe == nil || len(messages) == 0 {
		return nil
	}
	writeContext := WriteContext{OwnerID: strings.TrimSpace(ownerID), Source: "online_extraction"}
	if len(writeContexts) > 0 {
		writeContext = writeContexts[0]
		if writeContext.OwnerID == "" {
			writeContext.OwnerID = strings.TrimSpace(ownerID)
		}
		if writeContext.Source == "" {
			writeContext.Source = "online_extraction"
		}
	}
	now := time.Now()
	request := &onlineExtractionRequest{
		OwnerID:       strings.TrimSpace(ownerID),
		Messages:      append([]ConversationMessage(nil), messages...),
		Summary:       summary,
		ReferenceTime: referenceTime,
		WriteContext:  writeContext,
		NotBefore:     now,
		CreatedAt:     now,
	}
	if request.OwnerID == "" {
		request.OwnerID = writeContext.OwnerID
	}
	request.WriteContext.OwnerID = request.OwnerID
	queue := oe.extractionQueue()
	if err := queue.enqueue(request); err != nil {
		return err
	}
	queue.start()
	return nil
}

func (oe *OnlineExtractor) SetQueuePauseChecker(checker func(ownerID string) bool) {
	if oe == nil {
		return
	}
	queue := oe.extractionQueue()
	queue.mu.Lock()
	queue.pause = checker
	queue.mu.Unlock()
	queue.start()
}

func (oe *OnlineExtractor) Stop() {
	if oe == nil {
		return
	}
	oe.mu.Lock()
	queue := oe.queue
	oe.mu.Unlock()
	if queue != nil {
		queue.stop()
	}
}

func (q *onlineExtractionQueue) enqueue(request *onlineExtractionRequest) error {
	if q == nil || request == nil || len(request.Messages) == 0 {
		return nil
	}
	key := onlineExtractionRequestKey(request.OwnerID, request.WriteContext.ProjectPath)
	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()
		return fmt.Errorf("online extraction queue is stopped")
	}
	current := q.pending[key]
	if current == nil {
		if request.CreatedAt.IsZero() {
			request.CreatedAt = time.Now()
		}
		for i := range request.Messages {
			request.Messages[i].ID = extractionMessageID(request.Messages[i], i)
		}
		q.pending[key] = request
	} else {
		current.Messages = mergeExtractionMessages(current.Messages, request.Messages)
		if request.Summary != "" {
			current.Summary = request.Summary
		}
		if request.ReferenceTime.After(current.ReferenceTime) {
			current.ReferenceTime = request.ReferenceTime
		}
		current.WriteContext = request.WriteContext
		if request.NotBefore.Before(current.NotBefore) {
			current.NotBefore = request.NotBefore
		}
	}
	err := q.persistKeyLocked(key)
	q.mu.Unlock()
	q.signal()
	return err
}

func mergeExtractionMessages(existing, incoming []ConversationMessage) []ConversationMessage {
	out := append([]ConversationMessage(nil), existing...)
	seen := make(map[string]struct{}, len(out))
	for i := range out {
		out[i].ID = extractionMessageID(out[i], i)
		seen[out[i].ID] = struct{}{}
	}
	for i, message := range incoming {
		message.ID = extractionMessageID(message, len(out)+i)
		if _, ok := seen[message.ID]; ok {
			continue
		}
		seen[message.ID] = struct{}{}
		out = append(out, message)
	}
	return out
}

func ConversationMessageID(existing string, timestamp int64, index int, role, content string) string {
	if id := strings.TrimSpace(existing); id != "" {
		return id
	}
	seed := strings.Join([]string{strconv.FormatInt(timestamp, 10), strconv.Itoa(index), role, content}, "\x00")
	digest := sha256.Sum256([]byte(seed))
	return "legacy-" + hex.EncodeToString(digest[:])
}

func extractionMessageID(message ConversationMessage, index int) string {
	if id := strings.TrimSpace(message.ID); id != "" {
		return id
	}
	return "content-" + computeContentHash(fmt.Sprintf("%d\x00%s\x00%s", index, message.Role, message.Content))
}

func (q *onlineExtractionQueue) start() {
	if q == nil {
		return
	}
	q.mu.Lock()
	if q.running || q.stopped || len(q.pending) == 0 || !q.extractor.configured() {
		q.mu.Unlock()
		return
	}
	q.running = true
	q.done = make(chan struct{})
	q.mu.Unlock()
	go q.run()
}

func (oe *OnlineExtractor) configured() bool {
	oe.mu.Lock()
	defer oe.mu.Unlock()
	return oe.llm != nil && oe.llm.IsConfigured()
}

func (oe *OnlineExtractor) cooldownDuration() time.Duration {
	oe.mu.Lock()
	defer oe.mu.Unlock()
	return oe.cooldown
}

func (q *onlineExtractionQueue) batchTimeoutDuration() time.Duration {
	q.mu.Lock()
	d := q.batchTimeout
	q.mu.Unlock()
	if d <= 0 {
		return defaultOnlineExtractionBatchTimeout
	}
	return d
}

func (q *onlineExtractionQueue) preemptDelayDuration() time.Duration {
	q.mu.Lock()
	d := q.preemptBackoff
	q.mu.Unlock()
	if d > 0 {
		return d
	}
	return onlineExtractionPreemptDelay
}

func (q *onlineExtractionQueue) retryDelayDuration(attempt int) time.Duration {
	q.mu.Lock()
	fn := q.retryBackoff
	q.mu.Unlock()
	if fn != nil {
		return fn(attempt)
	}
	return exponentialExtractionBackoff(attempt, q.extractor.cooldownDuration())
}

func exponentialExtractionBackoff(attempt int, cooldown time.Duration) time.Duration {
	schedule := []time.Duration{
		30 * time.Second,
		1 * time.Minute,
		2 * time.Minute,
		5 * time.Minute,
		15 * time.Minute,
	}
	idx := attempt - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(schedule) {
		idx = len(schedule) - 1
	}
	delay := schedule[idx]
	if cooldown > 0 && cooldown < delay && cooldown < 5*time.Second {
		// Allow fast tests with explicit tiny cooldowns if no retryBackoff hook is set.
		return cooldown
	}
	if delay > onlineExtractionMaxBackoff {
		return onlineExtractionMaxBackoff
	}
	return delay
}

func (q *onlineExtractionQueue) run() {
	defer q.finish()
	for {
		request, key := q.next()
		if request == nil {
			return
		}
		if q.shouldPause(request.OwnerID) {
			if !q.wait(time.Second) {
				return
			}
			continue
		}
		if wait := time.Until(request.NotBefore); wait > 0 {
			if !q.wait(wait) {
				return
			}
			continue
		}
		batch := request.Messages
		batchLimit := onlineExtractionBatchSize
		if q.extractor != nil && q.extractor.store != nil && isEmbedderCPUFallback(q.extractor.store.Embedder()) {
			if half := onlineExtractionBatchSize / 2; half > 0 {
				batchLimit = half
			}
		}
		if len(batch) > batchLimit {
			batch = batch[:batchLimit]
		}
		ctx, cancel := context.WithTimeout(context.Background(), q.batchTimeoutDuration())
		q.mu.Lock()
		q.attemptCancel = cancel
		q.mu.Unlock()
		result := q.extractor.extractAndIntegrate(
			ctx,
			batch,
			request.Summary,
			request.ReferenceTime,
			request.OwnerID,
			false,
			false,
			request.WriteContext,
		)
		ctxErr := ctx.Err()
		cancel()
		q.mu.Lock()
		q.attemptCancel = nil
		stopped := q.stopped
		q.mu.Unlock()

		succeeded := result != nil &&
			!result.Aborted &&
			result.Errors == 0 &&
			result.ProcessedFacts == result.ExtractedFacts &&
			ctxErr == nil

		preempted := false
		reason := ""
		if !succeeded {
			if stopped {
				reason = "stopped"
			} else if (result != nil && result.AbortReason == "preempted") || errors.Is(ctxErr, context.Canceled) {
				preempted = true
				reason = "preempted"
			} else if result != nil && result.AbortReason != "" {
				reason = result.AbortReason
			} else if errors.Is(ctxErr, context.DeadlineExceeded) {
				reason = "deadline_exceeded"
			} else {
				reason = "error"
			}
		}
		q.complete(key, batch, succeeded, preempted, stopped, reason)
	}
}

func (q *onlineExtractionQueue) finish() {
	q.mu.Lock()
	q.running = false
	done := q.done
	restart := len(q.pending) > 0 && !q.stopped && q.extractor.configured()
	q.mu.Unlock()
	if done != nil {
		close(done)
	}
	if restart {
		q.start()
	}
}

func (q *onlineExtractionQueue) next() (*onlineExtractionRequest, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped || len(q.pending) == 0 || !q.extractor.configured() {
		return nil, ""
	}
	keys := make([]string, 0, len(q.pending))
	for key := range q.pending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	selected := keys[0]
	for _, key := range keys[1:] {
		if q.pending[key].NotBefore.Before(q.pending[selected].NotBefore) {
			selected = key
		}
	}
	request := q.pending[selected]
	clone := *request
	clone.Messages = append([]ConversationMessage(nil), request.Messages...)
	return &clone, selected
}

func subtractProcessedMessages(all, processed []ConversationMessage) []ConversationMessage {
	processedIDs := make(map[string]struct{}, len(processed))
	for i, message := range processed {
		processedIDs[extractionMessageID(message, i)] = struct{}{}
	}
	remaining := make([]ConversationMessage, 0, len(all))
	for i, message := range all {
		if _, ok := processedIDs[extractionMessageID(message, i)]; ok {
			continue
		}
		remaining = append(remaining, message)
	}
	return remaining
}

func (q *onlineExtractionQueue) complete(key string, processed []ConversationMessage, success, preempted, stopped bool, reason string) {
	q.mu.Lock()
	request := q.pending[key]
	if request == nil {
		q.mu.Unlock()
		return
	}
	if !success {
		if stopped {
			// Shutting down: retain request without burning an attempt.
			_ = q.persistKeyLocked(key)
			q.mu.Unlock()
			return
		}
		if preempted {
			request.PreemptCount++
			request.LastError = "preempted"
			delay := q.preemptDelayDurationUnlocked()
			request.NotBefore = time.Now().Add(delay)
			ownerID, preemptCount := request.OwnerID, request.PreemptCount
			_ = q.persistKeyLocked(key)
			q.mu.Unlock()
			log.Printf("[online_extraction_queue] deferred preempted request owner=%q preempt_count=%d retry=%s", ownerID, preemptCount, delay)
			return
		}

		request.Attempts++
		request.LastError = reason
		ownerID, attempts := request.OwnerID, request.Attempts
		if attempts >= onlineExtractionMaxAttempts {
			// Dead-letter only the failed processed batch; keep any newer
			// messages appended concurrently during this attempt.
			remaining := subtractProcessedMessages(request.Messages, processed)
			deadReq := *request
			deadReq.Messages = append([]ConversationMessage(nil), processed...)
			if len(remaining) == 0 {
				delete(q.pending, key)
			} else {
				request.Messages = remaining
				request.Attempts = 0
				request.PreemptCount = 0
				request.LastError = ""
				request.NotBefore = time.Now()
			}
			_ = q.deadLetterAndPersistLocked(key, &deadReq, q.pending[key])
			q.mu.Unlock()
			log.Printf("[online_extraction_queue] dead-lettered failed request owner=%q attempts=%d reason=%s messages=%d remaining=%d",
				ownerID, attempts, reason, len(processed), len(remaining))
			return
		}

		delay := q.retryDelayDurationUnlocked(attempts)
		request.NotBefore = time.Now().Add(delay)
		_ = q.persistKeyLocked(key)
		q.mu.Unlock()
		log.Printf("[online_extraction_queue] retained failed request owner=%q attempts=%d reason=%s retry=%s", ownerID, attempts, reason, delay)
		return
	}

	remaining := subtractProcessedMessages(request.Messages, processed)
	request.Messages = remaining
	if len(request.Messages) == 0 {
		delete(q.pending, key)
	} else {
		request.NotBefore = time.Now().Add(q.extractor.cooldownDuration())
		request.Attempts = 0
		request.PreemptCount = 0
		request.LastError = ""
	}
	_ = q.persistKeyLocked(key)
	q.mu.Unlock()
}

func (q *onlineExtractionQueue) preemptDelayDurationUnlocked() time.Duration {
	if q.preemptBackoff > 0 {
		return q.preemptBackoff
	}
	return onlineExtractionPreemptDelay
}

func (q *onlineExtractionQueue) retryDelayDurationUnlocked(attempt int) time.Duration {
	if q.retryBackoff != nil {
		return q.retryBackoff(attempt)
	}
	return exponentialExtractionBackoff(attempt, q.extractor.cooldownDuration())
}


func (q *onlineExtractionQueue) shouldPause(ownerID string) bool {
	q.mu.Lock()
	pause := q.pause
	q.mu.Unlock()
	return pause != nil && pause(ownerID)
}

func (q *onlineExtractionQueue) wait(duration time.Duration) bool {
	if duration <= 0 {
		return true
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-q.wake:
		return true
	case <-q.stopCh:
		return false
	}
}

func (q *onlineExtractionQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *onlineExtractionQueue) stop() {
	if q == nil {
		return
	}
	q.stopOnce.Do(func() {
		q.mu.Lock()
		q.stopped = true
		done := q.done
		running := q.running
		cancel := q.attemptCancel
		close(q.stopCh)
		q.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		q.signal()
		if running && done != nil {
			<-done
		}
		q.mu.Lock()
		if q.ownsDB && q.db != nil {
			_, _ = q.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
			_ = q.db.Close()
			q.db = nil
		}
		q.mu.Unlock()
	})
}

func (q *onlineExtractionQueue) pendingCount() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

func (q *onlineExtractionQueue) deadLetterCount() int {
	if q == nil || q.db == nil {
		return 0
	}
	var count int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM online_extraction_dead_letters`).Scan(&count); err != nil {
		return 0
	}
	return count
}

func formatQueueTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseQueueTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func (q *onlineExtractionQueue) persistKeyLocked(key string) error {
	if q.db == nil {
		return nil
	}
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeQueueKeyTx(tx, key, q.pending[key]); err != nil {
		return err
	}
	return tx.Commit()
}

func (q *onlineExtractionQueue) deadLetterAndPersistLocked(key string, dead *onlineExtractionRequest, remaining *onlineExtractionRequest) error {
	if q.db == nil {
		return nil
	}
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := tx.Exec(`
		INSERT INTO online_extraction_dead_letters(
			request_key, owner_id, project_path, source, session_id, turn_id,
			summary, reference_time, attempts, last_error, message_count, created_at, dead_lettered_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		key,
		dead.OwnerID,
		dead.WriteContext.ProjectPath,
		dead.WriteContext.Source,
		dead.WriteContext.SessionID,
		dead.WriteContext.TurnID,
		dead.Summary,
		formatQueueTime(dead.ReferenceTime),
		dead.Attempts,
		dead.LastError,
		len(dead.Messages),
		formatQueueTime(dead.CreatedAt),
		now,
	)
	if err != nil {
		return err
	}
	dlID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for seq, msg := range dead.Messages {
		if _, err := tx.Exec(`
			INSERT INTO online_extraction_dead_letter_messages(dead_letter_id, seq, msg_id, role, content)
			VALUES (?, ?, ?, ?, ?)`,
			dlID, seq, extractionMessageID(msg, seq), msg.Role, msg.Content,
		); err != nil {
			return err
		}
	}

	if err := writeQueueKeyTx(tx, key, remaining); err != nil {
		return err
	}
	return tx.Commit()
}

func writeQueueKeyTx(tx *sql.Tx, key string, req *onlineExtractionRequest) error {
	if _, err := tx.Exec(`DELETE FROM online_extraction_queue_messages WHERE request_key = ?`, key); err != nil {
		return err
	}
	if req == nil || len(req.Messages) == 0 {
		_, err := tx.Exec(`DELETE FROM online_extraction_queue WHERE request_key = ?`, key)
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	created := formatQueueTime(req.CreatedAt)
	if created == "" {
		created = now
	}
	if _, err := tx.Exec(`
		INSERT INTO online_extraction_queue(
			request_key, owner_id, project_path, source, session_id, turn_id,
			summary, reference_time, attempts, preempt_count, not_before, last_error, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(request_key) DO UPDATE SET
			owner_id = excluded.owner_id,
			project_path = excluded.project_path,
			source = excluded.source,
			session_id = excluded.session_id,
			turn_id = excluded.turn_id,
			summary = excluded.summary,
			reference_time = excluded.reference_time,
			attempts = excluded.attempts,
			preempt_count = excluded.preempt_count,
			not_before = excluded.not_before,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at`,
		key,
		req.OwnerID,
		req.WriteContext.ProjectPath,
		req.WriteContext.Source,
		req.WriteContext.SessionID,
		req.WriteContext.TurnID,
		req.Summary,
		formatQueueTime(req.ReferenceTime),
		req.Attempts,
		req.PreemptCount,
		formatQueueTime(req.NotBefore),
		req.LastError,
		created,
		now,
	); err != nil {
		return err
	}
	for seq, msg := range req.Messages {
		if _, err := tx.Exec(`
			INSERT INTO online_extraction_queue_messages(request_key, seq, msg_id, role, content)
			VALUES (?, ?, ?, ?, ?)`,
			key, seq, extractionMessageID(msg, seq), msg.Role, msg.Content,
		); err != nil {
			return err
		}
	}
	return nil
}

func (q *onlineExtractionQueue) load() {
	if q == nil || q.db == nil {
		return
	}
	q.migrateLegacyJSON()

	rows, err := q.db.Query(`
		SELECT request_key, owner_id, project_path, source, session_id, turn_id,
			summary, reference_time, attempts, preempt_count, not_before, last_error, created_at
		FROM online_extraction_queue`)
	if err != nil {
		return
	}
	loaded := make(map[string]*onlineExtractionRequest)
	for rows.Next() {
		var (
			key, ownerID, projectPath, source, sessionID, turnID string
			summary, refTimeStr, notBeforeStr, lastError, createdStr string
			attempts, preemptCount int
		)
		if err := rows.Scan(
			&key, &ownerID, &projectPath, &source, &sessionID, &turnID,
			&summary, &refTimeStr, &attempts, &preemptCount, &notBeforeStr, &lastError, &createdStr,
		); err != nil {
			continue
		}
		notBefore := parseQueueTime(notBeforeStr)
		if notBefore.IsZero() || notBefore.After(time.Now()) {
			notBefore = time.Now()
		}
		loaded[key] = &onlineExtractionRequest{
			OwnerID:       ownerID,
			Summary:       summary,
			ReferenceTime: parseQueueTime(refTimeStr),
			WriteContext: WriteContext{
				OwnerID:     ownerID,
				ProjectPath: projectPath,
				Source:      source,
				SessionID:   sessionID,
				TurnID:      turnID,
			},
			NotBefore:    notBefore,
			Attempts:     attempts,
			PreemptCount: preemptCount,
			LastError:    lastError,
			CreatedAt:    parseQueueTime(createdStr),
		}
	}
	_ = rows.Close()

	msgRows, err := q.db.Query(`
		SELECT request_key, msg_id, role, content
		FROM online_extraction_queue_messages
		ORDER BY request_key ASC, seq ASC`)
	if err == nil {
		for msgRows.Next() {
			var key, msgID, role, content string
			if err := msgRows.Scan(&key, &msgID, &role, &content); err != nil {
				continue
			}
			if req := loaded[key]; req != nil {
				req.Messages = append(req.Messages, ConversationMessage{
					ID:      msgID,
					Role:    role,
					Content: content,
				})
			}
		}
		_ = msgRows.Close()
	}

	for key, req := range loaded {
		if len(req.Messages) == 0 {
			continue
		}
		for i := range req.Messages {
			req.Messages[i].ID = extractionMessageID(req.Messages[i], i)
		}
		q.pending[key] = req
	}
}

func (q *onlineExtractionQueue) migrateLegacyJSON() {
	if q.legacyJSONPath == "" || q.db == nil {
		return
	}
	data, err := os.ReadFile(q.legacyJSONPath)
	if err != nil {
		return
	}
	var disk onlineExtractionQueueDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return
	}
	tx, err := q.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for key, req := range disk.Requests {
		if req == nil || len(req.Messages) == 0 {
			continue
		}
		for i := range req.Messages {
			req.Messages[i].ID = extractionMessageID(req.Messages[i], i)
		}
		if req.NotBefore.After(time.Now()) {
			req.NotBefore = time.Now()
		}
		if err := writeQueueKeyTx(tx, key, req); err != nil {
			return
		}
	}
	if err := tx.Commit(); err != nil {
		return
	}
	_ = os.Rename(q.legacyJSONPath, q.legacyJSONPath+".migrated")
}
