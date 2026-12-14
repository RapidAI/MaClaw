package session

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type SessionSummary struct {
	SessionID       string             `json:"session_id"`
	MachineID       string             `json:"machine_id"`
	Tool            string             `json:"tool"`
	Title           string             `json:"title"`
	Status          string             `json:"status"`
	Severity        string             `json:"severity"`
	WaitingForUser  bool               `json:"waiting_for_user"`
	CurrentTask     string             `json:"current_task"`
	ProgressSummary string             `json:"progress_summary"`
	LastResult      string             `json:"last_result"`
	SuggestedAction string             `json:"suggested_action"`
	ImportantFiles  []string           `json:"important_files"`
	LastCommand     string             `json:"last_command"`
	TokenUsage      *SessionTokenUsage `json:"token_usage,omitempty"`
	UpdatedAt       int64              `json:"updated_at"`
}

type SessionTokenUsage struct {
	// Diagnostic usage reported by a remote coding tool session. This is not
	// Maclaw LLM provider usage and must not feed billing or credit counters.
	InputTokens       int `json:"input_tokens,omitempty"`
	OutputTokens      int `json:"output_tokens,omitempty"`
	CachedInputTokens int `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int `json:"cache_write_tokens,omitempty"`
}

type SessionPreview struct {
	SessionID    string   `json:"session_id"`
	OutputSeq    int64    `json:"output_seq"`
	PreviewLines []string `json:"preview_lines"`
	UpdatedAt    int64    `json:"updated_at"`
}

type SessionPreviewDelta struct {
	SessionID   string   `json:"session_id"`
	OutputSeq   int64    `json:"output_seq"`
	AppendLines []string `json:"append_lines"`
	UpdatedAt   int64    `json:"updated_at"`
}

type ImportantEvent struct {
	EventID     string `json:"event_id"`
	SessionID   string `json:"session_id"`
	MachineID   string `json:"machine_id"`
	Type        string `json:"type"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	RelatedFile string `json:"related_file,omitempty"`
	Command     string `json:"command,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

type SessionCacheEntry struct {
	SessionID     string
	TenantID      string
	MachineID     string
	UserID        string
	ExecutionMode string
	Source        string
	Summary       SessionSummary
	Preview       SessionPreview
	RecentEvents  []ImportantEvent
	HostOnline    bool
	UpdatedAt     time.Time
}

type Cache = ShardedCache

type Event struct {
	Type         string
	TenantID     string
	SessionID    string
	MachineID    string
	UserID       string
	Summary      *SessionSummary
	PreviewDelta *SessionPreviewDelta
	Important    *ImportantEvent
	ImageData    *SessionImage
	Payload      map[string]any
}

// SessionImage carries a base64-encoded image from a session for delivery
// to listeners (e.g. Feishu notifier).
type SessionImage struct {
	ImageID   string `json:"image_id"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"` // base64-encoded
}

type Listener func(Event)

type Service struct {
	cache     *ShardedCache
	sessions  store.SessionRepository
	mu        sync.RWMutex
	nextID    int
	listeners map[int]Listener
	stopReap  chan struct{}

	// previewDBThrottle tracks the last DB write time per session to avoid
	// writing preview text to the database on every delta. The in-memory
	// cache is always updated immediately; only the DB write is throttled.
	previewDBMu        sync.Mutex
	previewDBLastWrite map[string]time.Time

	// deltaDebounce merges follow-up preview lines into the open window.
	// The first line of a quiet window is emitted immediately. Later lines
	// share that window and do not restart it, so a steady stream still
	// publishes instead of waiting for a gap. deltaDebounceFlushing is set
	// only while a merged batch is being emitted, so a line that arrives
	// mid-emit joins the next window instead of publishing ahead of it.
	deltaDebounceMu       sync.Mutex
	deltaDebounceCond     *sync.Cond
	deltaDebounceBuf      map[string]*SessionPreviewDelta // session_id -> merged follow-ups
	deltaDebounceTimers   map[string]*time.Timer          // session_id -> flush timer
	deltaDebounceFlushing map[string]bool
	deltaDebounceClosing  map[string]bool // session_id -> close is emitting the tail
}

// deltaDebounceInterval is the viewer merge window for session.preview_delta.
// It is the same length as the desktop preview burst (guiapp
// previewBurstInterval). Both start when the first line of a quiet session
// is published, and neither is restarted by later lines, so the two holds
// overlap. A longer window here waits out a second period after the desktop
// frame has already left. Tests may widen it; the production value stays 16ms.
var deltaDebounceInterval = 16 * time.Millisecond

// previewDBWriteInterval is the minimum interval between DB writes for
// preview text of the same session. Viewers receive real-time updates via
// WebSocket from the in-memory cache, so the DB is only for persistence.
const previewDBWriteInterval = 2 * time.Second

// terminalStatuses lists session statuses that indicate the session is no
// longer running.  Sessions in these states are eligible for reaping after
// the stale-session TTL expires.
//
// IMPORTANT: keep in sync with the canonical list in
//   - frontend/src/components/remote/types.ts  -> TERMINAL_SESSION_STATUSES
var terminalStatuses = map[string]bool{
	"stopped":    true,
	"finished":   true,
	"failed":     true,
	"killed":     true,
	"exited":     true,
	"closed":     true,
	"done":       true,
	"error":      true,
	"completed":  true,
	"terminated": true,
}

// staleSessionTTL is the duration after which a terminal session is removed
// from the in-memory cache and excluded from list results.
const staleSessionTTL = 5 * time.Minute

func NewService(cache *ShardedCache, sessions store.SessionRepository) *Service {
	svc := &Service{
		cache:                 cache,
		sessions:              sessions,
		listeners:             map[int]Listener{},
		stopReap:              make(chan struct{}),
		previewDBLastWrite:    make(map[string]time.Time),
		deltaDebounceBuf:      make(map[string]*SessionPreviewDelta),
		deltaDebounceTimers:   make(map[string]*time.Timer),
		deltaDebounceFlushing: make(map[string]bool),
		deltaDebounceClosing:  make(map[string]bool),
	}
	svc.deltaDebounceCond = sync.NewCond(&svc.deltaDebounceMu)
	go svc.reapLoop()
	return svc
}

func NewCache() *ShardedCache {
	return NewShardedCache()
}

func (s *Service) SummarizeUserDurations(ctx context.Context, tenantID string, start, end, now time.Time) ([]store.UserDurationSummary, error) {
	if s == nil || s.sessions == nil {
		return []store.UserDurationSummary{}, nil
	}
	return s.sessions.SummarizeUserDurations(ctx, tenantID, start, end, now)
}

func (s *Service) SummarizeUserTokenUsage(ctx context.Context, tenantID string, start, end time.Time) ([]store.UserTokenSummary, error) {
	if s == nil || s.sessions == nil {
		return []store.UserTokenSummary{}, nil
	}
	return s.sessions.SummarizeUserTokenUsage(ctx, tenantID, start, end)
}

func (s *Service) RegisterListener(listener Listener) func() {
	s.mu.Lock()
	defer s.mu.Unlock()

	id := s.nextID
	s.nextID++
	s.listeners[id] = listener

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.listeners, id)
	}
}

func (s *Service) OnSessionCreated(ctx context.Context, machineID, userID, sessionID string, payload map[string]any) error {
	tool, _ := payload["tool"].(string)
	title, _ := payload["title"].(string)
	projectPath, _ := payload["project_path"].(string)
	status, _ := payload["status"].(string)
	executionMode, _ := payload["execution_mode"].(string)
	source, _ := payload["source"].(string)
	tenantID, _ := payload["tenant_id"].(string)
	if strings.TrimSpace(tenantID) == "" {
		tenantID = store.TenantIDFromContext(ctx)
	} else {
		tenantID = store.NormalizeTenantID(tenantID)
	}

	entry := &SessionCacheEntry{
		SessionID:     sessionID,
		TenantID:      tenantID,
		MachineID:     machineID,
		UserID:        userID,
		ExecutionMode: executionMode,
		Source:        source,
		Summary: SessionSummary{
			SessionID: sessionID,
			MachineID: machineID,
			Tool:      tool,
			Title:     title,
			Status:    status,
			Severity:  "info",
			UpdatedAt: time.Now().Unix(),
		},
		Preview:    SessionPreview{SessionID: sessionID, PreviewLines: []string{}, UpdatedAt: time.Now().Unix()},
		HostOnline: true,
		UpdatedAt:  time.Now(),
	}
	s.set(sessionID, entry)

	if s.sessions != nil {
		if err := s.sessions.Create(ctx, &store.Session{
			ID:          sessionID,
			TenantID:    tenantID,
			MachineID:   machineID,
			UserID:      userID,
			Tool:        tool,
			Title:       title,
			ProjectPath: projectPath,
			Status:      status,
			SummaryJSON: "{}",
			PreviewText: "",
			OutputSeq:   0,
			HostOnline:  true,
			StartedAt:   time.Now(),
			UpdatedAt:   time.Now(),
		}); err != nil {
			return err
		}
	}

	s.emit(Event{Type: "session.created", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, Payload: payload})
	return nil
}

func (s *Service) OnSessionSummary(ctx context.Context, machineID, userID, sessionID string, summary SessionSummary) error {
	summary.SessionID = sessionID
	summary.MachineID = machineID
	tenantID := s.eventTenantID(sessionID, ctx)

	var finalSummary SessionSummary
	s.cache.Modify(sessionID, func() *SessionCacheEntry {
		return &SessionCacheEntry{SessionID: sessionID, TenantID: tenantID, MachineID: machineID, UserID: userID, HostOnline: true, UpdatedAt: time.Now()}
	}, func(entry *SessionCacheEntry) {
		if entry.TenantID == "" {
			entry.TenantID = tenantID
		}
		// Prevent a stale summary from reverting an already-exited session back to running/busy.
		if entry.Summary.Status == "exited" && summary.Status != "exited" && summary.Status != "error" {
			summary.Status = "exited"
		}
		entry.Summary = summary
		entry.HostOnline = true
		entry.UpdatedAt = time.Now()
		finalSummary = summary
	})

	if s.sessions != nil {
		data, err := json.Marshal(finalSummary)
		if err != nil {
			return err
		}
		if err := s.sessions.UpdateSummary(ctx, sessionID, string(data), finalSummary.Status, time.Now()); err != nil {
			return err
		}
	}

	s.emit(Event{Type: "session.summary", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, Summary: &finalSummary})
	return nil
}

func (s *Service) RecordUserTokenUsageSnapshot(ctx context.Context, tenantID, sourceID, userID string, usage store.UserTokenUsage, observedAt time.Time) error {
	return s.sessions.RecordUserTokenUsageSnapshot(store.WithTenant(ctx, tenantID), tenantID, sourceID, userID, usage, observedAt)
}

func (s *Service) RecordHeartbeat(ctx context.Context, tenantID, machineID, userID string, at time.Time) error {
	if s == nil || s.sessions == nil {
		return nil
	}
	return s.sessions.RecordHeartbeat(store.WithTenant(ctx, tenantID), tenantID, machineID, userID, at)
}

func (s *Service) OnSessionPreviewDelta(ctx context.Context, machineID, userID, sessionID string, delta SessionPreviewDelta) error {
	// Atomically update the cache entry under the shard lock to prevent
	// concurrent delta appends from losing lines.
	var previewSnapshot string
	var outputSeq int64
	var shouldWriteDB bool
	tenantID := s.eventTenantID(sessionID, ctx)

	// Decide before acquiring the cache shard lock whether this delta will
	// trigger a throttled DB persist, so we skip joining up to 500 preview
	// lines on ~99% of incoming WebSocket frames.
	var persistNow, lastWrite time.Time
	if s.sessions != nil {
		persistNow = time.Now()
		s.previewDBMu.Lock()
		lastWrite = s.previewDBLastWrite[sessionID]
		shouldWriteDB = persistNow.Sub(lastWrite) >= previewDBWriteInterval
		if shouldWriteDB {
			s.previewDBLastWrite[sessionID] = persistNow
		}
		s.previewDBMu.Unlock()
	}

	s.cache.Modify(sessionID, func() *SessionCacheEntry {
		return &SessionCacheEntry{SessionID: sessionID, TenantID: tenantID, MachineID: machineID, UserID: userID, HostOnline: true, UpdatedAt: time.Now()}
	}, func(entry *SessionCacheEntry) {
		if entry.TenantID == "" {
			entry.TenantID = tenantID
		}
		entry.Preview.SessionID = sessionID
		entry.Preview.OutputSeq = delta.OutputSeq
		entry.Preview.PreviewLines = append(entry.Preview.PreviewLines, delta.AppendLines...)
		if len(entry.Preview.PreviewLines) > 500 {
			entry.Preview.PreviewLines = entry.Preview.PreviewLines[len(entry.Preview.PreviewLines)-500:]
		}
		entry.Preview.UpdatedAt = time.Now().Unix()
		entry.HostOnline = true
		entry.UpdatedAt = time.Now()

		// Only join preview lines when a throttled DB write is actually due.
		if shouldWriteDB {
			outputSeq = entry.Preview.OutputSeq
			previewSnapshot = strings.Join(entry.Preview.PreviewLines, "\n")
		}
	})

	// Throttle DB writes: the in-memory cache is always up-to-date for
	// real-time WebSocket delivery. The DB write is only for persistence
	// and can be deferred.
	if shouldWriteDB {
		if err := s.sessions.UpdatePreview(ctx, sessionID, previewSnapshot, outputSeq, persistNow); err != nil {
			// The cache already has the line. A persist failure must not
			// skip the broadcast, and must not keep the throttle stamp:
			// the next delta retries. Returning the error here also
			// tears down the machine websocket.
			s.previewDBMu.Lock()
			if s.previewDBLastWrite[sessionID].Equal(persistNow) {
				if lastWrite.IsZero() {
					delete(s.previewDBLastWrite, sessionID)
				} else {
					s.previewDBLastWrite[sessionID] = lastWrite
				}
			}
			s.previewDBMu.Unlock()
			log.Printf("[session] preview persist failed session_id=%s: %v", sessionID, err)
		}
	}

	// An empty append still updated the cache above. It must not open or
	// restart a broadcast window.
	if len(delta.AppendLines) == 0 {
		return nil
	}

	// Publish the first line of a quiet window now. Follow-ups merge until
	// that window ends. Do not restart the timer: the desktop already sends
	// about once per interval, and resetting here held session.preview_delta
	// until the tool paused.
	s.deltaDebounceMu.Lock()
	_, armed := s.deltaDebounceTimers[sessionID]
	pending := s.deltaDebounceBuf[sessionID] != nil
	flushing := s.deltaDebounceFlushing[sessionID]
	closing := s.deltaDebounceClosing[sessionID]
	var lead *SessionPreviewDelta
	if !armed && !pending && !flushing && !closing {
		s.armPreviewDebounceLocked(sessionID, machineID, userID)
		cloned := clonePreviewDelta(delta)
		lead = &cloned
	} else {
		s.mergePreviewDeltaLocked(sessionID, delta)
		// A flush already in flight, or a close emitting its tail, owns the
		// order. Arming now would let this line pass that batch. The flush
		// arms the next window when it finishes and finds lines waiting;
		// close drains the buffer itself.
		if !flushing && !closing {
			if _, ok := s.deltaDebounceTimers[sessionID]; !ok {
				s.armPreviewDebounceLocked(sessionID, machineID, userID)
			}
		}
	}
	s.deltaDebounceMu.Unlock()
	if lead != nil {
		s.emitPreviewDelta(sessionID, machineID, userID, lead)
	}
	return nil
}

func (s *Service) armPreviewDebounceLocked(sessionID, machineID, userID string) {
	if _, ok := s.deltaDebounceTimers[sessionID]; ok {
		return
	}
	s.deltaDebounceTimers[sessionID] = time.AfterFunc(deltaDebounceInterval, func() {
		s.flushDebouncedDelta(sessionID, machineID, userID)
	})
}

func (s *Service) mergePreviewDeltaLocked(sessionID string, delta SessionPreviewDelta) {
	cloned := clonePreviewDelta(delta)
	existing := s.deltaDebounceBuf[sessionID]
	if existing == nil {
		s.deltaDebounceBuf[sessionID] = &cloned
		return
	}
	existing.AppendLines = append(existing.AppendLines, cloned.AppendLines...)
	existing.OutputSeq = cloned.OutputSeq
	existing.UpdatedAt = cloned.UpdatedAt
}

func clonePreviewDelta(delta SessionPreviewDelta) SessionPreviewDelta {
	if len(delta.AppendLines) > 0 {
		delta.AppendLines = append([]string(nil), delta.AppendLines...)
	}
	return delta
}

func appendPreviewDelta(base, extra *SessionPreviewDelta) *SessionPreviewDelta {
	if extra == nil || len(extra.AppendLines) == 0 {
		return base
	}
	cloned := clonePreviewDelta(*extra)
	if base == nil || len(base.AppendLines) == 0 {
		return &cloned
	}
	cloned.AppendLines = append(append([]string(nil), base.AppendLines...), cloned.AppendLines...)
	return &cloned
}

// flushDebouncedDelta emits the merged follow-up preview lines for a session.
func (s *Service) flushDebouncedDelta(sessionID, machineID, userID string) {
	s.deltaDebounceMu.Lock()
	merged := s.deltaDebounceBuf[sessionID]
	delete(s.deltaDebounceBuf, sessionID)
	delete(s.deltaDebounceTimers, sessionID)
	if merged == nil || len(merged.AppendLines) == 0 {
		s.deltaDebounceMu.Unlock()
		return
	}
	// Keep the quiet window closed until emit returns. A line that arrives
	// now merges into the next window instead of publishing first.
	s.deltaDebounceFlushing[sessionID] = true
	s.deltaDebounceMu.Unlock()

	defer s.finishPreviewFlush(sessionID, machineID, userID)
	s.emitPreviewDelta(sessionID, machineID, userID, merged)
}

// finishPreviewFlush clears the in-flight mark and wakes a close that is
// waiting for this batch. A panic in a listener must still clear the mark,
// or later lines for the session stay buffered with no timer.
func (s *Service) finishPreviewFlush(sessionID, machineID, userID string) {
	s.deltaDebounceMu.Lock()
	defer s.deltaDebounceMu.Unlock()
	s.deltaDebounceFlushing[sessionID] = false
	if s.deltaDebounceBuf[sessionID] == nil {
		delete(s.deltaDebounceFlushing, sessionID)
	} else if !s.deltaDebounceClosing[sessionID] {
		if _, armed := s.deltaDebounceTimers[sessionID]; !armed {
			s.armPreviewDebounceLocked(sessionID, machineID, userID)
		}
	}
	s.deltaDebounceCond.Broadcast()
}

func (s *Service) emitPreviewDelta(sessionID, machineID, userID string, delta *SessionPreviewDelta) {
	if delta == nil || len(delta.AppendLines) == 0 {
		return
	}
	tenantID := s.eventTenantID(sessionID, context.Background())
	s.emit(Event{Type: "session.preview_delta", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, PreviewDelta: delta})
}

func (s *Service) OnSessionImportantEvent(ctx context.Context, machineID, userID, sessionID string, event ImportantEvent) error {
	tenantID := s.eventTenantID(sessionID, ctx)
	event.SessionID = sessionID
	event.MachineID = machineID

	s.cache.Modify(sessionID, func() *SessionCacheEntry {
		return &SessionCacheEntry{SessionID: sessionID, TenantID: tenantID, MachineID: machineID, UserID: userID, HostOnline: true, UpdatedAt: time.Now()}
	}, func(entry *SessionCacheEntry) {
		if entry.TenantID == "" {
			entry.TenantID = tenantID
		}
		entry.RecentEvents = append(entry.RecentEvents, event)
		if len(entry.RecentEvents) > 50 {
			entry.RecentEvents = entry.RecentEvents[len(entry.RecentEvents)-50:]
		}
		entry.HostOnline = true
		entry.UpdatedAt = time.Now()
	})

	s.emit(Event{Type: "session.important_event", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, Important: &event})
	return nil
}

func (s *Service) OnSessionClosed(ctx context.Context, machineID, userID, sessionID string, payload map[string]any) error {
	status, _ := payload["status"].(string)
	exitCode := extractExitCode(payload["exit_code"])
	endedAt := extractUnixTime(payload["ended_at"], time.Now())
	tenantID := s.eventTenantID(sessionID, ctx)

	var previewLines []string
	var outputSeq int64

	s.cache.Modify(sessionID, func() *SessionCacheEntry {
		return &SessionCacheEntry{SessionID: sessionID, TenantID: tenantID, MachineID: machineID, UserID: userID, HostOnline: true, UpdatedAt: time.Now()}
	}, func(entry *SessionCacheEntry) {
		if entry.TenantID == "" {
			entry.TenantID = tenantID
		}
		entry.Summary.Status = status
		entry.Summary.UpdatedAt = endedAt.Unix()
		entry.UpdatedAt = endedAt
		// Capture preview snapshot for DB flush.
		previewLines = append([]string(nil), entry.Preview.PreviewLines...)
		outputSeq = entry.Preview.OutputSeq
	})

	var closeErr error
	if s.sessions != nil {
		// Flush any throttled preview data to DB before closing
		if len(previewLines) > 0 {
			_ = s.sessions.UpdatePreview(ctx, sessionID, strings.Join(previewLines, "\n"), outputSeq, endedAt)
		}
		closeErr = s.sessions.Close(ctx, sessionID, exitCode, endedAt, status)
	}

	// Clean up throttle tracking. Viewer delivery still runs when the row
	// update failed: the desktop already stopped the session.
	s.previewDBMu.Lock()
	delete(s.previewDBLastWrite, sessionID)
	s.previewDBMu.Unlock()

	// Flush any pending debounced delta before emitting the close event,
	// so listeners see the final output before the session ends. An emit
	// already in flight has to finish first. Lines that arrive while that
	// tail is being sent stay buffered until it returns, then go out before
	// session.closed.
	s.deltaDebounceMu.Lock()
	if s.deltaDebounceClosing == nil {
		s.deltaDebounceClosing = make(map[string]bool)
	}
	s.deltaDebounceClosing[sessionID] = true
	var pendingDelta *SessionPreviewDelta
	for {
		if extra := s.deltaDebounceBuf[sessionID]; extra != nil && len(extra.AppendLines) > 0 {
			pendingDelta = appendPreviewDelta(pendingDelta, extra)
			delete(s.deltaDebounceBuf, sessionID)
		}
		if t, ok := s.deltaDebounceTimers[sessionID]; ok {
			t.Stop()
			delete(s.deltaDebounceTimers, sessionID)
		}
		if s.deltaDebounceFlushing[sessionID] {
			s.deltaDebounceCond.Wait()
			continue
		}
		if pendingDelta != nil && len(pendingDelta.AppendLines) > 0 {
			batch := pendingDelta
			pendingDelta = nil
			s.deltaDebounceMu.Unlock()
			s.emit(Event{Type: "session.preview_delta", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, PreviewDelta: batch})
			s.deltaDebounceMu.Lock()
			continue
		}
		break
	}
	s.deltaDebounceMu.Unlock()

	s.emit(Event{Type: "session.closed", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, Payload: payload})

	s.deltaDebounceMu.Lock()
	delete(s.deltaDebounceClosing, sessionID)
	if extra := s.deltaDebounceBuf[sessionID]; extra != nil && len(extra.AppendLines) > 0 {
		delete(s.deltaDebounceBuf, sessionID)
		s.deltaDebounceMu.Unlock()
		s.emit(Event{Type: "session.preview_delta", TenantID: tenantID, SessionID: sessionID, MachineID: machineID, UserID: userID, PreviewDelta: extra})
	} else {
		s.deltaDebounceMu.Unlock()
	}
	return closeErr
}

// OnSessionImage dispatches a session.image event to listeners. The image
// data is not persisted - it is only forwarded to real-time consumers such
// as the Feishu notifier.
func (s *Service) OnSessionImage(ctx context.Context, machineID, userID, sessionID string, img SessionImage) {
	tenantID := s.eventTenantID(sessionID, ctx)
	s.emit(Event{
		Type:      "session.image",
		TenantID:  tenantID,
		SessionID: sessionID,
		MachineID: machineID,
		UserID:    userID,
		ImageData: &img,
	})
}

func (s *Service) MarkMachineOffline(ctx context.Context, machineID string) error {
	// Collect session IDs belonging to this machine.
	type sessionMeta struct {
		sessionID string
		tenantID  string
		userID    string
	}
	var targets []sessionMeta
	s.cache.Range(func(_ string, entry *SessionCacheEntry) bool {
		if entry.MachineID == machineID {
			targets = append(targets, sessionMeta{sessionID: entry.SessionID, tenantID: store.NormalizeTenantID(entry.TenantID), userID: entry.UserID})
		}
		return true
	})

	now := time.Now()
	for _, t := range targets {
		var summaryCopy SessionSummary
		s.cache.Modify(t.sessionID, func() *SessionCacheEntry {
			return &SessionCacheEntry{SessionID: t.sessionID, TenantID: t.tenantID, MachineID: machineID, UserID: t.userID, HostOnline: true, UpdatedAt: now}
		}, func(entry *SessionCacheEntry) {
			if entry.TenantID == "" {
				entry.TenantID = t.tenantID
			}
			entry.HostOnline = false
			entry.UpdatedAt = now
			if entry.Summary.Status != "exited" {
				entry.Summary.Status = "unreachable"
			}
			entry.Summary.UpdatedAt = now.Unix()
			summaryCopy = entry.Summary
		})

		if s.sessions != nil {
			data, err := json.Marshal(summaryCopy)
			if err != nil {
				return err
			}
			if err := s.sessions.UpdateSummary(ctx, t.sessionID, string(data), summaryCopy.Status, now); err != nil {
				return err
			}
			if err := s.sessions.UpdateHostOnline(ctx, t.sessionID, false, now); err != nil {
				return err
			}
		}

		s.emit(Event{Type: "session.summary", TenantID: t.tenantID, SessionID: t.sessionID, MachineID: machineID, UserID: t.userID, Summary: &summaryCopy})
	}

	return nil
}

func (s *Service) GetSnapshot(userID, machineID, sessionID string) (*SessionCacheEntry, bool) {
	entry, ok := s.get(sessionID)
	if !ok {
		return nil, false
	}
	if entry.UserID != userID || entry.MachineID != machineID {
		return nil, false
	}
	return cloneSessionCacheEntry(entry), true
}

func (s *Service) GetSnapshotForTenant(tenantID, userID, machineID, sessionID string) (*SessionCacheEntry, bool) {
	entry, ok := s.get(sessionID)
	if !ok {
		return nil, false
	}
	if entry.UserID != userID || entry.MachineID != machineID {
		return nil, false
	}
	if store.NormalizeTenantID(entry.TenantID) != store.NormalizeTenantID(tenantID) {
		return nil, false
	}
	return cloneSessionCacheEntry(entry), true
}

func (s *Service) ListByMachine(ctx context.Context, userID, machineID string) ([]*SessionCacheEntry, error) {
	tenantID := store.TenantIDFromContext(ctx)
	out := make([]*SessionCacheEntry, 0)
	s.cache.Range(func(_ string, entry *SessionCacheEntry) bool {
		if entry.UserID == userID && entry.MachineID == machineID && store.NormalizeTenantID(entry.TenantID) == tenantID {
			if terminalStatuses[strings.ToLower(entry.Summary.Status)] {
				return true
			}
			out = append(out, cloneSessionCacheEntry(entry))
		}
		return true
	})
	return out, nil
}

func (s *Service) ListAll() []*SessionCacheEntry {
	out := make([]*SessionCacheEntry, 0)
	s.cache.Range(func(_ string, entry *SessionCacheEntry) bool {
		out = append(out, cloneSessionCacheEntry(entry))
		return true
	})
	return out
}

func (s *Service) get(sessionID string) (*SessionCacheEntry, bool) {
	return s.cache.Get(sessionID)
}

func (s *Service) set(sessionID string, entry *SessionCacheEntry) {
	s.cache.Set(sessionID, entry)
}

func (s *Service) eventTenantID(sessionID string, ctx context.Context) string {
	if entry, ok := s.get(sessionID); ok && strings.TrimSpace(entry.TenantID) != "" {
		return store.NormalizeTenantID(entry.TenantID)
	}
	return store.TenantIDFromContext(ctx)
}

func cloneSessionCacheEntry(entry *SessionCacheEntry) *SessionCacheEntry {
	if entry == nil {
		return nil
	}

	cloned := *entry
	cloned.Summary = cloneSessionSummary(entry.Summary)
	cloned.Preview = cloneSessionPreview(entry.Preview)
	if len(entry.RecentEvents) > 0 {
		cloned.RecentEvents = make([]ImportantEvent, len(entry.RecentEvents))
		copy(cloned.RecentEvents, entry.RecentEvents)
	}
	return &cloned
}

func cloneSessionSummary(summary SessionSummary) SessionSummary {
	cloned := summary
	if len(summary.ImportantFiles) > 0 {
		cloned.ImportantFiles = append([]string(nil), summary.ImportantFiles...)
	}
	if summary.TokenUsage != nil {
		usage := *summary.TokenUsage
		cloned.TokenUsage = &usage
	}
	return cloned
}

func cloneSessionPreview(preview SessionPreview) SessionPreview {
	cloned := preview
	if len(preview.PreviewLines) > 0 {
		cloned.PreviewLines = append([]string(nil), preview.PreviewLines...)
	}
	return cloned
}

func (s *Service) emit(event Event) {
	s.mu.RLock()
	listeners := make([]Listener, 0, len(s.listeners))
	for _, listener := range s.listeners {
		listeners = append(listeners, listener)
	}
	s.mu.RUnlock()

	for _, listener := range listeners {
		listener(event)
	}
}

func extractExitCode(v any) *int {
	switch val := v.(type) {
	case int:
		code := val
		return &code
	case int32:
		code := int(val)
		return &code
	case int64:
		code := int(val)
		return &code
	case float64:
		code := int(val)
		return &code
	default:
		return nil
	}
}

func extractUnixTime(v any, fallback time.Time) time.Time {
	switch val := v.(type) {
	case int64:
		return time.Unix(val, 0)
	case int:
		return time.Unix(int64(val), 0)
	case float64:
		return time.Unix(int64(val), 0)
	default:
		return fallback
	}
}

// reapLoop periodically removes terminal sessions that have been idle longer
// than staleSessionTTL from the in-memory cache.
func (s *Service) reapLoop() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.reapStaleSessions()
		case <-s.stopReap:
			return
		}
	}
}

// reapStaleSessions removes closed/exited sessions from the cache once they
// exceed the stale-session TTL.
func (s *Service) reapStaleSessions() {
	now := time.Now()
	s.cache.RangeWithDelete(func(_ string, entry *SessionCacheEntry) bool {
		return terminalStatuses[strings.ToLower(entry.Summary.Status)] && now.Sub(entry.UpdatedAt) > staleSessionTTL
	})
}

// StopReaper stops the background reaper goroutine.  Safe to call multiple
// times; only the first call has an effect.
func (s *Service) StopReaper() {
	select {
	case <-s.stopReap:
		// already closed
	default:
		close(s.stopReap)
	}
}
