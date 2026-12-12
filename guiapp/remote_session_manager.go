package guiapp

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/configfile"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/security"
)

const (
	maxRecentImportantEvents = 5
)

type RemoteSessionManager struct {
	app               *App
	hubClient         *RemoteHubClient
	workspacePreparer WorkspacePreparer
	pipelineFactory   func() *OutputPipeline

	stallDetector      *StallDetector
	completionAnalyzer *CompletionAnalyzer
	progressTracker    *ProgressTracker

	// Second-layer Harness modules (lazily initialized via setters).
	contextInjector  *configfile.ContextInjector
	feedbackInjector *remote.FeedbackInjector
	failureLearner   *remote.FailureLearner
	harnessGate      *security.HarnessGate

	// Per-project FailureLearner cache (keyed by project path).
	failureLearners   map[string]*remote.FailureLearner
	failureLearnersMu sync.Mutex

	mu       sync.RWMutex
	sessions map[string]*RemoteSession
}

func NewRemoteSessionManager(app *App) *RemoteSessionManager {
	m := &RemoteSessionManager{
		app:               app,
		sessions:          map[string]*RemoteSession{},
		failureLearners:   make(map[string]*remote.FailureLearner),
		workspacePreparer: NewDefaultWorkspacePreparer(),
		pipelineFactory: func() *OutputPipeline {
			return NewOutputPipeline()
		},
	}

	m.stallDetector = NewStallDetector(StallDetectorConfig{}, app.log)
	m.completionAnalyzer = NewCompletionAnalyzer(CompletionAnalyzerConfig{})
	m.progressTracker = NewProgressTracker()

	m.stallDetector.OnStallStateChanged = func(sessionID string, state StallState, nudgeCount int) {
		s, ok := m.Get(sessionID)
		if !ok {
			return
		}
		s.mu.Lock()
		s.StallState = state
		s.LastNudgeCount = nudgeCount
		switch state {
		case StallStateSuspected:
			s.Summary.SuggestedAction = "Coding tool output paused; system is trying to recover"
		case StallStateStuck:
			s.Summary.SuggestedAction = "缂栫▼宸ュ叿鍙兘宸插崱浣忥紝寤鸿鍙戦€佸叿浣撴寚浠ゆ垨缁堟浼氳瘽"
			// Auto-degrade from busy to waiting_input so the user can send
			// new instructions or kill the session. Without this, the session
			// stays busy forever and blocks all interaction.
			if s.Status == SessionBusy {
				s.Status = SessionWaitingInput
				s.Summary.Status = SessionWaitingInput.String()
				s.Summary.WaitingForUser = true
			}
		case StallStateNormal:
			s.Summary.SuggestedAction = ""
		}
		s.Summary.UpdatedAt = time.Now().Unix()
		snap := s.Summary
		s.mu.Unlock()
		if m.hubClient != nil {
			_ = m.hubClient.SendSessionSummary(snap)
		}
		m.updateTraceFromSummary(s, snap)
		m.app.emitRemoteStateChanged()
	}

	return m
}

func (m *RemoteSessionManager) traceService() *AITraceService {
	if m == nil || m.app == nil {
		return nil
	}
	m.app.ensureAITrace()
	return m.app.aiTrace
}

func (m *RemoteSessionManager) attachTraceToSession(session *RemoteSession) {
	if session == nil || session.RunID != "" {
		return
	}
	traceSvc := m.traceService()
	if traceSvc == nil {
		return
	}
	title := session.Title
	if title == "" {
		title = remoteToolDisplayName(session.Tool)
	}
	job, run := traceSvc.StartJobRun(
		TraceJobKindRemoteSession,
		title,
		string(normalizeRemoteLaunchSource(session.LaunchSource)),
		"",
		session.ProjectPath,
	)
	session.JobID = job.JobID
	session.RunID = run.RunID
	traceSvc.SetRunSessionID(run.RunID, session.ID)
	m.updateTraceFromSummary(session, session.Summary)
	for _, evt := range session.Events {
		m.recordImportantEventTrace(session, evt)
	}
	if session.Status == SessionError {
		m.recordOutputEvidence(session, "error", session.Summary.LastResult, session.Preview.PreviewLines)
	}
}

func (m *RemoteSessionManager) updateTraceFromSummary(session *RemoteSession, summary SessionSummary) {
	if session == nil || session.RunID == "" {
		return
	}
	traceSvc := m.traceService()
	if traceSvc == nil {
		return
	}
	status := traceStatusFromSessionStatus(SessionStatus(summary.Status))
	summaryText := summary.ProgressSummary
	if summaryText == "" {
		summaryText = summary.CurrentTask
	}
	errText := ""
	if strings.EqualFold(summary.Severity, "error") || SessionStatus(summary.Status) == SessionError {
		errText = summary.LastResult
	}
	traceSvc.UpdateRun(session.RunID, status, summaryText, errText)
}

func (m *RemoteSessionManager) recordImportantEventTrace(session *RemoteSession, evt ImportantEvent) {
	if session == nil || session.RunID == "" {
		return
	}
	traceSvc := m.traceService()
	if traceSvc == nil {
		return
	}
	if m.app != nil && session.ProjectPath != "" {
		m.app.ensureContextBridge()
		if m.app.contextBridge != nil {
			m.app.contextBridge.ExtractFromEvents(session.ProjectPath, []ImportantEvent{evt})
		}
	}
	traceSvc.AppendEvent(session.RunID, TraceEvent{
		Kind:        evt.Type,
		Severity:    evt.Severity,
		Title:       firstNonEmptyTraceText(evt.Title, evt.Type),
		Summary:     evt.Summary,
		RelatedFile: evt.RelatedFile,
		Command:     evt.Command,
		CreatedAt:   evt.CreatedAt,
		ProjectPath: session.ProjectPath,
	})
	traceSvc.AppendEvidence(session.RunID, EvidenceRecord{
		SourceKind:     traceSourceKindRemoteEvent.String(),
		Category:       traceCategoryForImportantEvent(evt),
		Summary:        firstNonEmptyTraceText(evt.Summary, evt.Title, evt.Type),
		ContentSnippet: evt.Summary,
		RelatedFile:    evt.RelatedFile,
		Command:        evt.Command,
		CreatedAt:      evt.CreatedAt,
		ProjectPath:    session.ProjectPath,
	})
}

func (m *RemoteSessionManager) recordOutputEvidence(session *RemoteSession, category remoteTraceCategoryKind, summary string, lines []string) {
	if session == nil || session.RunID == "" {
		return
	}
	snippet := traceSnippetFromLines(lines, 4)
	if snippet == "" {
		return
	}
	traceSvc := m.traceService()
	if traceSvc == nil {
		return
	}
	if summary == "" {
		summary = "Remote output snippet"
	}
	traceSvc.AppendEvidence(session.RunID, EvidenceRecord{
		SourceKind:     traceSourceKindRemoteOutput.String(),
		Category:       category.String(),
		Summary:        summary,
		ContentSnippet: snippet,
		CreatedAt:      traceNowMillis(),
		ProjectPath:    session.ProjectPath,
	})
}

func (m *RemoteSessionManager) syncTraceFromOutputResult(session *RemoteSession, result OutputResult) {
	if session == nil || session.RunID == "" {
		return
	}
	if result.Summary != nil {
		m.updateTraceFromSummary(session, *result.Summary)
	}
	for _, evt := range result.Events {
		m.recordImportantEventTrace(session, evt)
	}
	if result.PreviewDelta == nil {
		return
	}
	if len(result.Events) > 0 {
		m.recordOutputEvidence(session, remoteTraceCategoryEvent, firstNonEmptyTraceText(result.SummaryText(), "Remote event output"), result.PreviewDelta.AppendLines)
		return
	}
	if result.Summary != nil && strings.EqualFold(result.Summary.Severity, "error") {
		m.recordOutputEvidence(session, remoteTraceCategoryError, firstNonEmptyTraceText(result.Summary.LastResult, result.Summary.ProgressSummary, "Remote error output"), result.PreviewDelta.AppendLines)
	}
}

func traceCategoryForImportantEvent(evt ImportantEvent) string {
	return classifyRemoteTraceCategory(evt).String()
}

func traceSnippetFromLines(lines []string, limit int) string {
	if len(lines) == 0 {
		return ""
	}
	meaningful := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			meaningful = append(meaningful, trimmed)
		}
	}
	if len(meaningful) == 0 {
		return ""
	}
	if limit > 0 && len(meaningful) > limit {
		meaningful = meaningful[len(meaningful)-limit:]
	}
	return truncateTraceText(strings.Join(meaningful, "\n"), 600)
}

func firstNonEmptyTraceText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (m *RemoteSessionManager) SetHubClient(client *RemoteHubClient) {
	m.hubClient = client
}

// GetHubClient returns the current RemoteHubClient, if set.
func (m *RemoteSessionManager) GetHubClient() *RemoteHubClient {
	return m.hubClient
}

// SetContextInjector configures the layered context injection module.
func (m *RemoteSessionManager) SetContextInjector(ci *configfile.ContextInjector) {
	m.contextInjector = ci
}

// SetFeedbackInjector configures the feedback injection module.
func (m *RemoteSessionManager) SetFeedbackInjector(fi *remote.FeedbackInjector) {
	m.feedbackInjector = fi
}

// SetFailureLearner configures the failure learning module.
func (m *RemoteSessionManager) SetFailureLearner(fl *remote.FailureLearner) {
	m.failureLearner = fl
}

// SetHarnessGate configures the output validation gate module.
func (m *RemoteSessionManager) SetHarnessGate(hg *security.HarnessGate) { m.harnessGate = hg }

func (m *RemoteSessionManager) storeSession(session *RemoteSession) {
	m.mu.Lock()
	m.sessions[session.ID] = session
	m.mu.Unlock()

	m.app.refreshPowerOptimizationState()
	m.app.emitRemoteStateChanged()
}

// CreateUserSession no longer launches an external coding CLI.
func (m *RemoteSessionManager) CreateUserSession(_ LaunchSpec) (*RemoteSession, error) {
	return nil, errExternalProgrammingToolsDisabled()
}

func (m *RemoteSessionManager) WriteInput(sessionID, _ string) error {
	if _, ok := m.Get(sessionID); !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	return errExternalProgrammingToolsDisabled()
}

func (m *RemoteSessionManager) WriteImageInput(sessionID string, _ ImageTransferMessage) error {
	if _, ok := m.Get(sessionID); !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	return errExternalProgrammingToolsDisabled()
}

func (m *RemoteSessionManager) CreateAIBackgroundSession(title, projectPath string, loopCtx *LoopContext) *RemoteSession {
	now := time.Now()
	sessionID := fmt.Sprintf("ai_bg_%d", now.UnixNano())
	trimmedTitle := strings.TrimSpace(title)
	if trimmedTitle == "" {
		trimmedTitle = "AI background task"
	}
	trimmedProjectPath := strings.TrimSpace(projectPath)
	session := &RemoteSession{
		ID:           sessionID,
		Tool:         "ai-assistant",
		Title:        trimmedTitle,
		LaunchSource: RemoteLaunchSourceAI,
		ProjectPath:  trimmedProjectPath,
		ModelID:      "maclaw-ai-assistant",
		Status:       SessionBusy,
		CreatedAt:    now,
		UpdatedAt:    now,
		AgentLoop:    loopCtx,
		Summary: SessionSummary{
			SessionID:       sessionID,
			Tool:            "ai-assistant",
			Title:           trimmedTitle,
			Source:          string(RemoteLaunchSourceAI),
			Status:          SessionBusy.String(),
			Severity:        "info",
			CurrentTask:     trimmedTitle,
			ProgressSummary: "AI background task created",
			UpdatedAt:       now.Unix(),
		},
		Preview: SessionPreview{
			SessionID:    sessionID,
			OutputSeq:    1,
			PreviewLines: []string{"[AI background task created]", trimmedTitle},
			UpdatedAt:    now.Unix(),
		},
	}
	if loopCtx != nil {
		loopCtx.SessionID = sessionID
		if loopCtx.JobID != "" {
			session.JobID = loopCtx.JobID
		}
		if loopCtx.RunID != "" {
			session.RunID = loopCtx.RunID
		}
	}
	m.attachTraceToSession(session)
	m.storeSession(session)
	return session
}

func (m *RemoteSessionManager) AppendBackgroundAIOutput(sessionID string, lines ...string) {
	s, ok := m.Get(sessionID)
	if !ok || len(lines) == 0 {
		return
	}
	appendLines := make([]string, 0, len(lines))
	now := time.Now()
	var outputSeq int64
	var updatedAt int64
	var snap *SessionSummary
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			continue
		}
		appendLines = append(appendLines, trimmed)
	}
	if len(appendLines) == 0 {
		return
	}
	s.mu.Lock()
	s.RawOutputLines = append(s.RawOutputLines, appendLines...)
	if len(s.RawOutputLines) > 2000 {
		s.RawOutputLines = s.RawOutputLines[len(s.RawOutputLines)-2000:]
	}
	s.Preview.PreviewLines = append(s.Preview.PreviewLines, appendLines...)
	if len(s.Preview.PreviewLines) > 500 {
		s.Preview.PreviewLines = s.Preview.PreviewLines[len(s.Preview.PreviewLines)-500:]
	}
	s.Preview.OutputSeq++
	s.Preview.UpdatedAt = now.Unix()
	s.UpdatedAt = now
	s.Summary.UpdatedAt = now.Unix()
	outputSeq = s.Preview.OutputSeq
	updatedAt = s.Preview.UpdatedAt
	snapVal := s.Summary
	snap = &snapVal
	s.mu.Unlock()
	if m.hubClient != nil {
		_ = m.hubClient.SendPreviewDelta(SessionPreviewDelta{
			SessionID:   sessionID,
			OutputSeq:   outputSeq,
			AppendLines: append([]string(nil), appendLines...),
			UpdatedAt:   updatedAt,
		})
		if snap != nil {
			_ = m.hubClient.SendSessionSummary(*snap)
		}
	}
	m.recordOutputEvidence(s, "progress", firstNonEmptyTraceText(appendLines[len(appendLines)-1], s.Title), appendLines)
	m.app.emitRemoteStateChanged()
}

func (m *RemoteSessionManager) UpdateBackgroundAISummary(sessionID string, mutate func(*RemoteSession)) {
	s, ok := m.Get(sessionID)
	if !ok || mutate == nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	mutate(s)
	s.UpdatedAt = now
	s.Summary.UpdatedAt = now.Unix()
	snap := s.Summary
	s.mu.Unlock()
	if m.hubClient != nil {
		_ = m.hubClient.SendSessionSummary(snap)
	}
	m.updateTraceFromSummary(s, snap)
	m.app.refreshPowerOptimizationState()
	m.app.emitRemoteStateChanged()
}

func (m *RemoteSessionManager) AddBackgroundAIEvent(sessionID string, evt ImportantEvent) {
	s, ok := m.Get(sessionID)
	if !ok {
		return
	}
	if evt.EventID == "" {
		evt.EventID = fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	evt.SessionID = sessionID
	if evt.CreatedAt == 0 {
		evt.CreatedAt = time.Now().UnixMilli()
	}
	s.mu.Lock()
	s.Events = append([]ImportantEvent{evt}, s.Events...)
	if len(s.Events) > maxRecentImportantEvents {
		s.Events = s.Events[:maxRecentImportantEvents]
	}
	s.UpdatedAt = time.Now()
	s.Summary.UpdatedAt = s.UpdatedAt.Unix()
	s.mu.Unlock()
	if m.hubClient != nil {
		_ = m.hubClient.SendImportantEvent(evt)
	}
	m.recordImportantEventTrace(s, evt)
	m.app.emitRemoteStateChanged()
}

func (m *RemoteSessionManager) cancelAgentLoopSession(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	s.mu.RLock()
	loopCtx := s.AgentLoop
	s.mu.RUnlock()
	if loopCtx == nil {
		return fmt.Errorf("session execution not available: %s", sessionID)
	}
	loopCtx.Cancel()
	return nil
}

func (m *RemoteSessionManager) syncFailedSession(session *RemoteSession) {
	if m.hubClient == nil {
		return
	}
	_ = m.hubClient.SendSessionCreated(session)
	for _, event := range session.Events {
		_ = m.hubClient.SendImportantEvent(event)
	}
	_ = m.hubClient.SendSessionSummary(session.Summary)
	_ = m.hubClient.SendPreviewDelta(SessionPreviewDelta{
		SessionID:   session.ID,
		OutputSeq:   session.Preview.OutputSeq,
		AppendLines: append([]string{}, session.Preview.PreviewLines...),
		UpdatedAt:   session.Preview.UpdatedAt,
	})
}

func (m *RemoteSessionManager) Get(sessionID string) (*RemoteSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[sessionID]
	return s, ok
}

func (m *RemoteSessionManager) List() []*RemoteSession {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*RemoteSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

func (m *RemoteSessionManager) SaveActiveCheckpointsForShutdown() {
	if m == nil || m.app == nil {
		return
	}
	m.app.ensureSessionCheckpointer()
	if m.app.sessionCheckpointer == nil {
		return
	}
	for _, s := range m.List() {
		if s == nil {
			continue
		}
		s.mu.RLock()
		active := isActiveRemoteSessionStatus(s.Status)
		s.mu.RUnlock()
		if active {
			if err := m.app.sessionCheckpointer.SaveCheckpoint(s); err != nil {
				log.Printf("[session-lifecycle] shutdown checkpoint failed session=%s err=%v", s.ID, err)
			}
		}
	}
}

func (m *RemoteSessionManager) HasActiveSessions() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, s := range m.sessions {
		if s == nil {
			continue
		}
		s.mu.RLock()
		active := isActiveRemoteSessionStatus(s.Status)
		s.mu.RUnlock()
		if active {
			return true
		}
	}
	return false
}

func (m *RemoteSessionManager) HasActiveSessionsForProject(projectPath string) bool {
	if m == nil {
		return false
	}
	wantProject := strings.TrimSpace(projectPath)
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, s := range m.sessions {
		if s == nil {
			continue
		}
		s.mu.RLock()
		active := isActiveRemoteSessionStatus(s.Status)
		sessionProject := strings.TrimSpace(s.ProjectPath)
		s.mu.RUnlock()
		if active && sessionProject == wantProject {
			return true
		}
	}
	return false
}

// writeSDKInput writes text to an SDK-mode session (Claude or Codex) and
// echoes the user input into the raw output and preview for display.
// echoUserInput appends user input to raw output and preview for display.
// WriteImageInput constructs a multi-part SDKUserInput containing an image
// content block and writes it to the SDK session's stdin. Only SDK-mode
// sessions support image input; PTY sessions return an error.
func (m *RemoteSessionManager) Interrupt(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	if s.Exec == nil {
		return m.cancelAgentLoopSession(sessionID)
	}
	return s.Exec.Interrupt()
}

func (m *RemoteSessionManager) Kill(sessionID string) error {
	s, ok := m.Get(sessionID)
	if !ok {
		return fmt.Errorf("session not found: %s", sessionID)
	}
	if s.Exec == nil {
		return m.cancelAgentLoopSession(sessionID)
	}
	return s.Exec.Kill()
}

// RemoveTerminated removes a session from the manager only if it is in a
// terminal (non-active) state. Returns true if the session was removed.
func (m *RemoteSessionManager) RemoveTerminated(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok {
		return false
	}
	s.mu.RLock()
	active := isActiveRemoteSessionStatus(s.Status)
	s.mu.RUnlock()
	if active {
		return false // refuse to remove a live session
	}
	delete(m.sessions, sessionID)
	return true
}

// KillAllActive kills all sessions that are currently in an active state.
// Returns the list of session IDs that were killed.
func (m *RemoteSessionManager) KillAllActive() []string {
	m.mu.RLock()
	var targets []*RemoteSession
	for _, s := range m.sessions {
		if s == nil {
			continue
		}
		s.mu.RLock()
		active := isActiveRemoteSessionStatus(s.Status)
		s.mu.RUnlock()
		if active {
			targets = append(targets, s)
		}
	}
	m.mu.RUnlock()

	var killed []string
	for _, s := range targets {
		if s.Exec != nil {
			_ = s.Exec.Kill()
		} else {
			_ = m.cancelAgentLoopSession(s.ID)
		}
		killed = append(killed, s.ID)
	}
	return killed
}

func appendRecentEvents(events []ImportantEvent, event ImportantEvent, limit int) []ImportantEvent {
	if event.EventID == "" && event.Type == "" && event.Summary == "" && event.Title == "" {
		return events
	}

	// Use explicit copy to avoid slice aliasing when trimming
	out := make([]ImportantEvent, len(events), len(events)+1)
	copy(out, events)
	out = append(out, event)
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// buildResumeContext creates a SessionResumeContext from the current session
// state. Must be called with s.mu held. The reason parameter is typically
// "token_limit" or "api_error".
func buildResumeContext(s *RemoteSession, reason string) *SessionResumeContext {
	rc := &SessionResumeContext{
		ProjectPath:  s.ProjectPath,
		Tool:         s.Tool,
		LastProgress: s.Summary.ProgressSummary,
		ExitReason:   reason,
	}
	// Carry forward resume count and original task from previous session.
	if s.ResumeContext != nil {
		rc.ResumeCount = s.ResumeContext.ResumeCount + 1
		rc.OriginalTask = s.ResumeContext.OriginalTask
	}
	// Capture important files from summary.
	if len(s.Summary.ImportantFiles) > 0 {
		rc.CompletedFiles = make([]string, len(s.Summary.ImportantFiles))
		copy(rc.CompletedFiles, s.Summary.ImportantFiles)
	}
	// Capture tail of output for context.
	if tail := s.RawOutputLines; len(tail) > 0 {
		if len(tail) > 20 {
			tail = tail[len(tail)-20:]
		}
		rc.LastOutput = strings.Join(tail, "\n")
		if len(rc.LastOutput) > 500 {
			rc.LastOutput = rc.LastOutput[len(rc.LastOutput)-500:]
		}
	}
	return rc
}

// sessionOutputDrainTimeout bounds the wait for a tail that is still in the
// reader after the process has exited. A stuck read must not hold the close
// forever.
var sessionOutputDrainTimeout = 5 * time.Second

func shouldCreatePendingResumeSlot(s *RemoteSession) bool {
	if s == nil || s.ResumeContext == nil {
		return false
	}
	return s.CompletionLevel == CompletionIncomplete
}

func (m *RemoteSessionManager) SuppressResumeForSession(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s, ok := m.Get(sessionID)
	if !ok || s == nil {
		return
	}
	s.mu.Lock()
	s.ResumeContext = nil
	s.mu.Unlock()
}

func isActiveRemoteSessionStatus(status SessionStatus) bool {
	switch status {
	case SessionStarting, SessionRunning, SessionBusy, SessionWaitingInput:
		return true
	default:
		return false
	}
}
