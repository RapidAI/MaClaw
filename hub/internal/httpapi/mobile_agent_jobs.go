package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// Long-running official assistant jobs (design: short→sync SSE; long→后台 job).
// Jobs appear in GET /api/mobile/jobs and have dedicated create/status endpoints.

const (
	mobileAgentJobStatusQueued  = "queued"
	mobileAgentJobStatusRunning = "running"
	mobileAgentJobStatusReady   = "ready"
	mobileAgentJobStatusFailed  = "failed"
	// Cancelled is a task the owner stopped. It is not a failure: the
	// answer nobody asked for is simply never delivered.
	mobileAgentJobStatusCancelled = "cancelled"

	mobileAgentJobMaxActivePerUser = 5
	mobileAgentJobAnswerMaxRunes   = 50000
	mobileAgentJobRunTimeout       = 6 * time.Minute
)

var mobileAgentJobs = struct {
	sync.Mutex
	jobs map[string]mobileAgentJobRecord
}{
	jobs: make(map[string]mobileAgentJobRecord),
}

// The cancel of every running job.
//
// A cancel has to reach the in-flight Hub call, otherwise the work keeps
// running and finishes into a job the owner already threw away. The map
// has its own lock: the jobs lock is taken with the purge lock held, and a
// second order here would deadlock.
var mobileAgentJobCancels = struct {
	sync.Mutex
	cancels map[string]context.CancelFunc
}{
	cancels: make(map[string]context.CancelFunc),
}

type mobileAgentJobRecord struct {
	JobID   string
	OwnerID string
	// SessionID is the assistant session this job belongs to. An empty
	// value means the main session (old clients send no session id).
	SessionID     string
	TenantID      string
	Query         string
	DocumentID    string
	DocumentTitle string
	RecordingID   string
	// BotID is the bot this job was addressed to. An empty value means
	// the job runs on the assistant's own agent.
	BotID   string
	BotName string
	// ClientMessageID is the per-turn key of the phone's turn. The bot
	// pipeline replays a run it already started under the same key, so a
	// phone that falls back from the stream route to the job route does
	// not pay for the same question twice.
	ClientMessageID string
	Status          string
	Answer          string
	Message         string
	RequestID       string
	// Progress is the live thinking trace while the job runs: one short line
	// per tool call and per reasoning fragment. It travels to the client under
	// "thinking" while the job runs. The phone's assistant tab shows the
	// result only and ignores it, but the field stays on the wire: it is the
	// contract, and a client that wants the process back must not have to
	// ask the Hub for it.
	Progress  []string
	Reasoning strings.Builder
	// Auth material to re-issue Hub LLM calls as the viewer (not returned to clients).
	AuthHeader string
	BaseScheme string
	BaseHost   string
	// Chat history for the agent loop.
	Messages  []mobileChatMessage
	Context   []string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type mobileAgentJobCreateRequest struct {
	Query string `json:"query"`
	// SessionID selects the assistant session the finished turn is stored
	// in. Empty means the main session.
	SessionID   string              `json:"session_id,omitempty"`
	Context     []string            `json:"context,omitempty"`
	Messages    []mobileChatMessage `json:"messages,omitempty"`
	DocumentID  string              `json:"document_id,omitempty"`
	RecordingID string              `json:"recording_id,omitempty"`
	// BotID sends the job to one of the person's own bots instead of to
	// the assistant.
	BotID string `json:"bot_id,omitempty"`
	// ClientMessageID is the per-turn key of the phone's turn.
	ClientMessageID string `json:"client_message_id,omitempty"`
}

// MobileAgentJobsHandler creates and lists long-running assistant jobs.
//
//	POST /api/mobile/agent/jobs  — enqueue (returns 202)
//	GET  /api/mobile/agent/jobs  — list mine
//	GET  /api/mobile/agent/jobs/{jobId} — status + answer when ready
func MobileAgentJobsHandler(identity *auth.IdentityService, runner mobileBotRunner, llmHandlers ...http.Handler) http.HandlerFunc {
	var officialLLM http.Handler
	if len(llmHandlers) > 0 {
		officialLLM = llmHandlers[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ownerID := mobilePrincipalOwnerID(principal)
		if ownerID == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer identity missing")
			return
		}

		jobID := strings.TrimSpace(r.PathValue("jobId"))
		switch {
		case r.Method == http.MethodGet && jobID != "":
			mobileAgentJobGet(w, ownerID, principal.TenantID, jobID)
		case r.Method == http.MethodGet:
			mobileAgentJobList(w, ownerID, principal.TenantID)
		case r.Method == http.MethodPost && jobID == "":
			mobileAgentJobCreate(w, r, principal, officialLLM, runner)
		case r.Method == http.MethodDelete && jobID != "":
			mobileAgentJobCancel(w, ownerID, principal.TenantID, jobID)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET, POST or DELETE /api/mobile/agent/jobs")
		}
	}
}

// mobileAgentJobCancel stops one background task of the owner.
//
// The phone cancels a single task of a session while the others keep
// running, so the cancel is scoped to the job and to its owner.
func mobileAgentJobCancel(w http.ResponseWriter, ownerID, tenantID, jobID string) {
	mobileAgentJobs.Lock()
	job, ok := mobileAgentJobs.jobs[jobID]
	mobileAgentJobs.Unlock()
	if !ok || job.OwnerID != ownerID || !mobileMeetingRecordingTenantMatches(tenantID, job.TenantID) {
		writeError(w, http.StatusNotFound, "JOB_NOT_FOUND", "assistant job not found")
		return
	}
	if !mobileJobIsActive(job.Status) {
		writeError(w, http.StatusConflict, "JOB_NOT_CANCELLABLE", "assistant job already finished")
		return
	}
	mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
		j.Status = mobileAgentJobStatusCancelled
		j.Message = "cancelled"
		j.Progress = nil
		j.Reasoning.Reset()
	})
	// Stop the work itself, not only its record.
	mobileAgentJobCancels.Lock()
	cancel, running := mobileAgentJobCancels.cancels[jobID]
	mobileAgentJobCancels.Unlock()
	if running {
		cancel()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cancelled": true,
		"job_id":    jobID,
	})
}

// mobileAgentJobWasCancelled reports whether the owner stopped this job.
//
// A runner that was already past the point where a cancel can stop it
// must not resurrect the job as a finished answer.
func mobileAgentJobWasCancelled(jobID string) bool {
	mobileAgentJobs.Lock()
	defer mobileAgentJobs.Unlock()
	job, ok := mobileAgentJobs.jobs[jobID]
	if !ok {
		return false
	}
	return job.Status == mobileAgentJobStatusCancelled
}

func mobileAgentJobCreate(w http.ResponseWriter, r *http.Request, principal *auth.ViewerPrincipal, officialLLM http.Handler, runner mobileBotRunner) {
	var req mobileAgentJobCreateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON")
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "query is required")
		return
	}
	ownerID := mobilePrincipalOwnerID(principal)
	if !mobileOwnerWriteAllowed(principal.TenantID, ownerID) {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	if n := mobileAgentJobActiveCount(ownerID, principal.TenantID); n >= mobileAgentJobMaxActivePerUser {
		writeError(w, http.StatusTooManyRequests, "JOB_LIMIT", fmt.Sprintf("at most %d active assistant jobs", mobileAgentJobMaxActivePerUser))
		return
	}

	// A job for one of the person's own bots. The target is checked
	// against the person's own list before the job is queued: somebody
	// else's bot id must not become a queued job at all.
	//
	// The target comes before the attachments: a bot turn cannot carry
	// one, and that is true whatever the attachment turns out to be.
	docID := strings.TrimSpace(req.DocumentID)
	recID := strings.TrimSpace(req.RecordingID)
	botID := ""
	botName := ""
	if requested := strings.TrimSpace(req.BotID); requested != "" {
		bot, err := mobileBotLookup(r.Context(), runner, principal, requested)
		if err != nil {
			mobileWriteBotLookupError(w, err)
			return
		}
		if mobileBotTurnCarriesAttachment(docID, recID) {
			// The bot would read the question and never the attachment.
			// Saying so is better than answering as if it had read it.
			writeError(w, http.StatusBadRequest, "BOT_ATTACHMENT_UNSUPPORTED", "a bot turn cannot carry an attachment yet")
			return
		}
		botID = bot.ID
		botName = mobileBotName(bot)
	}
	docTitle := ""
	if docID != "" {
		draft, ok := mobileLookupOwnedDraft(principal, docID)
		if !ok {
			writeError(w, http.StatusNotFound, "DOCUMENT_NOT_FOUND", "bound document not found or not owned by viewer")
			return
		}
		docTitle = draft.Title
	}
	if recID != "" {
		if _, ok := mobileLookupOwnedRecording(principal, recID); !ok {
			writeError(w, http.StatusNotFound, "RECORDING_NOT_FOUND", "bound recording not found or not owned by viewer")
			return
		}
	}

	now := time.Now().UTC()
	job := mobileAgentJobRecord{
		JobID:           fmt.Sprintf("mobagent_%d", now.UnixNano()),
		OwnerID:         ownerID,
		SessionID:       mobileAgentSessionNormalizeID(req.SessionID),
		TenantID:        strings.TrimSpace(principal.TenantID),
		Query:           query,
		DocumentID:      docID,
		DocumentTitle:   docTitle,
		RecordingID:     recID,
		BotID:           botID,
		BotName:         botName,
		ClientMessageID: strings.TrimSpace(req.ClientMessageID),
		Status:          mobileAgentJobStatusQueued,
		Message:         "queued",
		AuthHeader:      strings.TrimSpace(r.Header.Get("Authorization")),
		BaseScheme:      r.URL.Scheme,
		BaseHost:        r.Host,
		Messages:        append([]mobileChatMessage(nil), req.Messages...),
		Context:         append([]string(nil), req.Context...),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if job.BaseScheme == "" {
		if r.TLS != nil {
			job.BaseScheme = "https"
		} else {
			job.BaseScheme = "http"
		}
	}
	if job.TenantID == "" {
		job.TenantID = "default"
	}

	mobileKnowledgePurgeState.RLock()
	if !mobileOwnerWriteAllowedLocked(job.TenantID, job.OwnerID) {
		mobileKnowledgePurgeState.RUnlock()
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return
	}
	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs[job.JobID] = job
	mobileAgentJobs.Unlock()
	mobileKnowledgePurgeState.RUnlock()

	// Detach from request context so client disconnect does not cancel work.
	go mobileRunAgentJob(job.JobID, principal, officialLLM, runner)

	writeJSON(w, http.StatusAccepted, mobileAgentJobPayload(job))
}

func mobileAgentJobGet(w http.ResponseWriter, ownerID, tenantID, jobID string) {
	mobileAgentJobs.Lock()
	job, ok := mobileAgentJobs.jobs[jobID]
	mobileAgentJobs.Unlock()
	if !ok || job.OwnerID != ownerID || !mobileMeetingRecordingTenantMatches(tenantID, job.TenantID) {
		writeError(w, http.StatusNotFound, "JOB_NOT_FOUND", "assistant job not found")
		return
	}
	writeJSON(w, http.StatusOK, mobileAgentJobPayload(job))
}

func mobileAgentJobList(w http.ResponseWriter, ownerID, tenantID string) {
	items := mobileCollectAgentJobs(ownerID, tenantID)
	out := make([]map[string]any, 0, len(items))
	for _, j := range items {
		// Re-fetch full payload for list endpoint consistency.
		mobileAgentJobs.Lock()
		rec, ok := mobileAgentJobs.jobs[j.JobID]
		mobileAgentJobs.Unlock()
		if !ok {
			continue
		}
		out = append(out, mobileAgentJobPayload(rec))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs":  out,
		"count": len(out),
	})
}

// mobileAgentJobRealtimePayload is the job payload with the live trace.
//
// The status endpoint carries the same thing while the job runs, so the
// push and the poll agree: a client that reads the trace learns about it
// from either one. The phone's assistant tab reads neither — it shows the
// result only — but the payload stays the same for every client.
func mobileAgentJobRealtimePayload(job mobileAgentJobRecord) map[string]any {
	payload := mobileAgentJobPayload(job)
	if len(job.Progress) > 0 {
		thinking := make([]string, len(job.Progress))
		copy(thinking, job.Progress)
		payload["thinking"] = thinking
	}
	return payload
}

func mobileAgentJobPayload(job mobileAgentJobRecord) map[string]any {
	m := map[string]any{
		"job_id":     job.JobID,
		"kind":       "assistant",
		"session_id": mobileAgentSessionNormalizeID(job.SessionID),
		"query":      job.Query,
		"title":      mobileAgentJobTitle(job),
		"status":     job.Status,
		"message":    job.Message,
		"progress":   mobileJobProgressFromStatus(job.Status),
		"updated_at": job.UpdatedAt.UTC().Format(time.RFC3339),
		"created_at": job.CreatedAt.UTC().Format(time.RFC3339),
		"deep_link":  "/tasks",
	}
	if job.DocumentID != "" {
		m["document_id"] = job.DocumentID
		if job.DocumentTitle != "" {
			m["document_title"] = job.DocumentTitle
		}
	}
	if job.RecordingID != "" {
		m["recording_id"] = job.RecordingID
	}
	if job.BotID != "" {
		m["bot_id"] = job.BotID
		if job.BotName != "" {
			m["bot_name"] = job.BotName
		}
	}
	if job.RequestID != "" {
		m["llm_request_id"] = job.RequestID
	}
	// progress stays the 0..1 status fraction. Older clients (and the unified
	// job list) read it as a number; replacing it with the trace array made
	// those progress bars stop. The trace rides thinking, and only while the
	// job is running.
	if frac := mobileJobProgressFromStatus(job.Status); frac >= 0 {
		m["progress"] = frac
	}
	if mobileJobIsActive(job.Status) && len(job.Progress) > 0 {
		thinking := make([]string, len(job.Progress))
		copy(thinking, job.Progress)
		m["thinking"] = thinking
	}
	if job.Status == mobileAgentJobStatusReady && job.Answer != "" {
		m["answer"] = job.Answer
	}
	if job.Status == mobileAgentJobStatusFailed && job.Message != "" {
		m["error"] = job.Message
	}
	return m
}

func mobileAgentJobTitle(job mobileAgentJobRecord) string {
	q := strings.TrimSpace(job.Query)
	runes := []rune(q)
	if len(runes) > 40 {
		q = string(runes[:40]) + "…"
	}
	if q == "" {
		return "助手长任务"
	}
	return "助手 · " + q
}

func mobileAgentJobActiveCount(ownerID, tenantID string) int {
	mobileAgentJobs.Lock()
	defer mobileAgentJobs.Unlock()
	n := 0
	for _, j := range mobileAgentJobs.jobs {
		if j.OwnerID == ownerID &&
			mobileMeetingRecordingTenantMatches(tenantID, j.TenantID) &&
			mobileJobIsActive(j.Status) {
			n++
		}
	}
	return n
}

func mobileAgentJobUpdate(jobID string, mutate func(*mobileAgentJobRecord)) {
	mobileKnowledgePurgeState.RLock()
	defer mobileKnowledgePurgeState.RUnlock()
	mobileAgentJobs.Lock()
	job, ok := mobileAgentJobs.jobs[jobID]
	if !ok {
		mobileAgentJobs.Unlock()
		return
	}
	if !mobileOwnerWriteAllowedLocked(job.TenantID, job.OwnerID) {
		mobileAgentJobs.Unlock()
		return
	}
	mutate(&job)
	job.UpdatedAt = time.Now().UTC()
	mobileAgentJobs.jobs[jobID] = job
	mobileAgentJobs.Unlock()
	// Realtime + offline pending push for terminal assistant jobs.
	payload := mobileAgentJobRealtimePayload(job)
	mobileRealtimeBroadcast(job.TenantID, job.OwnerID, map[string]any{
		"type":    "assistant_job",
		"job_id":  job.JobID,
		"task_id": job.JobID,
		"status":  job.Status,
		"task":    payload,
	})
}

// mobileAgentJobAppendProgressLocked records one thinking line.
// Caller must already hold mobileKnowledgePurgeState.RLock. The agent loop
// holds that lock for the whole run and emits progress from inside it.
// Taking the read lock again deadlocks once unbind is waiting for the write
// lock: Go's RWMutex does not allow a new reader while a writer is queued.
// Live clients still receive assistant_job while the job runs. Broadcast only
// after releasing the jobs lock. mobileRealtimeBroadcast must not take the
// purge lock again for this non-terminal frame.
func mobileAgentJobAppendProgressLocked(jobID, line string) {
	if jobID == "" || strings.TrimSpace(line) == "" {
		return
	}
	mobileAgentJobs.Lock()
	job, ok := mobileAgentJobs.jobs[jobID]
	if !ok || !mobileOwnerWriteAllowedLocked(job.TenantID, job.OwnerID) {
		mobileAgentJobs.Unlock()
		return
	}
	job.Progress = mobileAppendProgress(job.Progress, line)
	job.UpdatedAt = time.Now().UTC()
	mobileAgentJobs.jobs[jobID] = job
	payload := mobileAgentJobRealtimePayload(job)
	tenantID, ownerID := job.TenantID, job.OwnerID
	mobileAgentJobs.Unlock()
	mobileRealtimeBroadcast(tenantID, ownerID, map[string]any{
		"type":    "assistant_job",
		"job_id":  jobID,
		"task_id": jobID,
		"status":  job.Status,
		"task":    payload,
	})
}

func mobileRunAgentJob(jobID string, principal *auth.ViewerPrincipal, officialLLM http.Handler, runner mobileBotRunner) {
	mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
		j.Status = mobileAgentJobStatusRunning
		j.Message = "running"
	})

	mobileAgentJobs.Lock()
	job, ok := mobileAgentJobs.jobs[jobID]
	mobileAgentJobs.Unlock()
	if !ok {
		return
	}
	// A queued job may start after its account has been unbound.  The full
	// agent loop also holds the purge read lock before it can mutate runtime
	// state, but stop here as well so a tombstoned owner does not trigger a
	// document lookup, web search, or LLM authorization lookup unnecessarily.
	if !mobileOwnerWriteAllowed(job.TenantID, job.OwnerID) {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), mobileAgentJobRunTimeout)
	defer cancel()
	// The owner may cancel this task from the phone while it runs. The
	// cancel reaches the in-flight Hub call, so the work really ends.
	mobileAgentJobCancels.Lock()
	mobileAgentJobCancels.cancels[jobID] = cancel
	mobileAgentJobCancels.Unlock()
	defer func() {
		mobileAgentJobCancels.Lock()
		delete(mobileAgentJobCancels.cancels, jobID)
		mobileAgentJobCancels.Unlock()
	}()

	// A job for one of the person's own bots: the bot's own pipeline
	// answers it, with its own instance, tools and memory. No Hub LLM
	// backend is involved — the bot has an agent of its own.
	if job.BotID != "" {
		mobileRunAgentBotJob(ctx, jobID, principal, runner, job)
		return
	}

	// Synthetic request carries viewer auth for Hub LLM proxy RoundTripper.
	reqURL := &url.URL{Scheme: job.BaseScheme, Host: job.BaseHost, Path: "/api/mobile/agent/jobs"}
	baseReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL.String(), nil)
	if err != nil {
		mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
			j.Status = mobileAgentJobStatusFailed
			j.Message = "failed to build job request"
		})
		return
	}
	if job.AuthHeader != "" {
		baseReq.Header.Set("Authorization", job.AuthHeader)
	}
	baseReq.Host = job.BaseHost

	chatMessages := mobileMaybeInjectUserProfile(mobileBuildLLMMessages(job.Query, nil, job.Messages, job.Context), principal)
	if job.DocumentID != "" {
		if draft, ok := mobileLookupOwnedDraft(principal, job.DocumentID); ok {
			chatMessages = mobileInjectBoundDocument(chatMessages, draft)
		}
	}

	// Prefer web evidence for parity with interactive search (best-effort).
	var citations []map[string]string
	if results, err := mobileWebSearch(ctx, job.Query, 5); err == nil && len(results) > 0 {
		citations = mobileSearchCitations(results)
		chatMessages = mobileMaybeInjectUserProfile(mobileBuildLLMMessages(job.Query, citations, job.Messages, job.Context), principal)
		if job.DocumentID != "" {
			if draft, ok := mobileLookupOwnedDraft(principal, job.DocumentID); ok {
				chatMessages = mobileInjectBoundDocument(chatMessages, draft)
			}
		}
	}

	delegated, useDelegated := mobileThirdPartyLLMAuthorization(ctx, principal.TenantID, principal.UserID)
	hasLLM := useDelegated || officialLLM != nil
	if !hasLLM {
		mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
			j.Status = mobileAgentJobStatusFailed
			j.Message = "no LLM backend available for assistant job"
		})
		return
	}

	// Progress writer: the trace the client sees while the job runs. Lines
	// stay short — this is a live trace, not a log file.
	emit := func(event string, data map[string]any) {
		if jobID == "" {
			return
		}
		line := mobileAgentProgressLine(event, data)
		if line == "" {
			return
		}
		// mobileRunAgentLoop already holds the purge read lock.
		mobileAgentJobAppendProgressLocked(jobID, line)
	}
	answer, requestID, runErr := mobileRunAgentLoop(ctx, baseReq, principal, officialLLM, delegated, useDelegated, chatMessages, emit, mobileTrustedAgentAttachments(principal, job.DocumentID, job.RecordingID))
	if runErr != nil {
		// A cancelled task is not a failure: the owner stopped it on
		// purpose and the answer is never delivered.
		if ctx.Err() != nil || mobileAgentJobWasCancelled(jobID) {
			mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
				j.Status = mobileAgentJobStatusCancelled
				j.Message = "cancelled"
				j.Progress = nil
				j.Reasoning.Reset()
			})
			return
		}
		msg := strings.TrimSpace(runErr.Error())
		if msg == "" {
			msg = "assistant job failed"
		}
		// Clip error for storage.
		if runes := []rune(msg); len(runes) > 500 {
			msg = string(runes[:500]) + "…"
		}
		mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
			j.Status = mobileAgentJobStatusFailed
			j.Message = msg
			j.RequestID = requestID
			j.Progress = nil
			j.Reasoning.Reset()
		})
		return
	}

	answer = mobileClipRunes(answer, mobileAgentJobAnswerMaxRunes)
	// A task cancelled in the last moment must not come back as a
	// finished answer: the owner asked for it to stop.
	if mobileAgentJobWasCancelled(jobID) {
		return
	}
	mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
		j.Status = mobileAgentJobStatusReady
		j.Message = "ready"
		j.Answer = answer
		j.RequestID = requestID
		j.Progress = nil
		j.Reasoning.Reset()
	})
	// Store the finished turn in the assistant session (main session when the
	// client sent no session id).
	if strings.TrimSpace(answer) != "" {
		mobileRecordSessionTurn(job.TenantID, job.OwnerID, job.SessionID, job.Query, answer, citations)
	}
}

// mobileRunAgentBotJob runs a job that was addressed to one of the
// person's own bots.
//
// The bot answers in one piece when the run ends: the bot's pipeline has no
// token stream to hand out. The job carries the bot's name, so the phone
// can say who is working while the run lasts.
func mobileRunAgentBotJob(ctx context.Context, jobID string, principal *auth.ViewerPrincipal, runner mobileBotRunner, job mobileAgentJobRecord) {
	bot, err := mobileBotLookup(ctx, runner, principal, job.BotID)
	if err != nil {
		mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
			j.Status = mobileAgentJobStatusFailed
			j.Message = mobileBotErrorMessage(err)
			j.Progress = nil
			j.Reasoning.Reset()
		})
		return
	}
	name := mobileBotName(bot)
	// The client sees this line while the bot works. It says who is
	// working, which is the only thing the person can wait for.
	mobileAgentJobAppendProgress(jobID, "→ "+name)
	answer, runErr := mobileBotRun(ctx, runner, principal, bot.ID, job.Query, job.ClientMessageID)
	if runErr != nil {
		// A cancelled task is not a failure: the owner stopped it on
		// purpose and the answer is never delivered.
		if ctx.Err() != nil || mobileAgentJobWasCancelled(jobID) {
			mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
				j.Status = mobileAgentJobStatusCancelled
				j.Message = "cancelled"
				j.Progress = nil
				j.Reasoning.Reset()
			})
			return
		}
		msg := strings.TrimSpace(runErr.Error())
		if msg == "" {
			msg = "the bot could not answer"
		}
		if runes := []rune(msg); len(runes) > 500 {
			msg = string(runes[:500]) + "…"
		}
		mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
			j.Status = mobileAgentJobStatusFailed
			j.Message = msg
			j.Progress = nil
			j.Reasoning.Reset()
		})
		return
	}
	answer = mobileClipRunes(answer, mobileAgentJobAnswerMaxRunes)
	// A task cancelled in the last moment must not come back as a
	// finished answer: the owner asked for it to stop.
	if mobileAgentJobWasCancelled(jobID) {
		return
	}
	// The turn belongs to the assistant session like any other turn: the
	// phone reads the transcript back from there. The turn is stored before
	// the job says it is ready — a phone that sees "ready" must find the
	// answer in the transcript too.
	if strings.TrimSpace(answer) != "" {
		mobileRecordSessionTurnForBot(job.TenantID, job.OwnerID, job.SessionID, job.Query, answer, nil, bot.ID, name)
	}
	mobileAgentJobUpdate(jobID, func(j *mobileAgentJobRecord) {
		j.Status = mobileAgentJobStatusReady
		j.Message = "ready"
		j.Answer = answer
		j.Progress = nil
		j.Reasoning.Reset()
	})
}

// mobileAgentJobAppendProgress records one thinking line of a job.
//
// The locked variant expects the lifecycle read lock; this one takes it, so
// a caller that does not hold it (the bot path) cannot deadlock against an
// unbind that waits for the write lock.
func mobileAgentJobAppendProgress(jobID, line string) {
	mobileKnowledgePurgeState.RLock()
	defer mobileKnowledgePurgeState.RUnlock()
	mobileAgentJobAppendProgressLocked(jobID, line)
}

// mobileAgentJobAcceptedPayload is the 202 answer of a queued assistant job.
func mobileAgentJobAcceptedPayload(job mobileAgentJobRecord, principal *auth.ViewerPrincipal, query string) map[string]any {
	return map[string]any{
		"status":    "accepted",
		"async":     true,
		"job_id":    job.JobID,
		"job":       mobileAgentJobPayload(job),
		"query":     query,
		"message":   "assistant job queued; track via GET /api/mobile/agent/jobs/{job_id} or /api/mobile/jobs",
		"deep_link": "/tasks",
		"tenant_id": principal.TenantID,
		"user_id":   principal.UserID,
	}
}

// mobileWriteAgentJobEnqueueError answers a job that could not be queued.
//
// The reasons are told apart, because they need different answers: a
// missing attachment is the caller's mistake (404), too many jobs is a
// limit the person can see (429), anything else is a bad request.
func mobileWriteAgentJobEnqueueError(w http.ResponseWriter, err error) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "document"):
		writeError(w, http.StatusNotFound, "DOCUMENT_NOT_FOUND", "bound document not found or not owned by viewer")
	case strings.Contains(msg, "recording"):
		writeError(w, http.StatusNotFound, "RECORDING_NOT_FOUND", "bound recording not found or not owned by viewer")
	case strings.Contains(msg, "limit"):
		writeError(w, http.StatusTooManyRequests, "JOB_LIMIT", "too many active assistant jobs")
	default:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg)
	}
}

func mobileCollectAgentJobs(ownerID, tenantID string) []mobileJobItem {
	mobileAgentJobs.Lock()
	defer mobileAgentJobs.Unlock()
	out := make([]mobileJobItem, 0)
	for _, rec := range mobileAgentJobs.jobs {
		if rec.OwnerID != ownerID || !mobileMeetingRecordingTenantMatches(tenantID, rec.TenantID) {
			continue
		}
		out = append(out, mobileJobItem{
			JobID:     rec.JobID,
			Kind:      "assistant",
			Title:     mobileAgentJobTitle(rec),
			Status:    rec.Status,
			Progress:  mobileJobProgressFromStatus(rec.Status),
			Message:   rec.Message,
			DeepLink:  "/assistant",
			UpdatedAt: nonZeroTime(rec.UpdatedAt, rec.CreatedAt),
			DraftID:   rec.DocumentID,
		})
	}
	return out
}

// mobileEnqueueAgentJobFromSearch is used when Mobile search is called with async=true.
func mobileEnqueueAgentJobFromSearch(
	r *http.Request,
	principal *auth.ViewerPrincipal,
	officialLLM http.Handler,
	runner mobileBotRunner,
	req mobileSearchRequest,
	bot *botmgmt.Bot,
) (mobileAgentJobRecord, error) {
	ownerID := mobilePrincipalOwnerID(principal)
	if ownerID == "" {
		return mobileAgentJobRecord{}, fmt.Errorf("owner required")
	}
	if n := mobileAgentJobActiveCount(ownerID, principal.TenantID); n >= mobileAgentJobMaxActivePerUser {
		return mobileAgentJobRecord{}, fmt.Errorf("job limit")
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return mobileAgentJobRecord{}, fmt.Errorf("query required")
	}
	docID := strings.TrimSpace(req.DocumentID)
	docTitle := ""
	if docID != "" {
		draft, ok := mobileLookupOwnedDraft(principal, docID)
		if !ok {
			return mobileAgentJobRecord{}, fmt.Errorf("document not found")
		}
		docTitle = draft.Title
	}
	recID := strings.TrimSpace(req.RecordingID)
	if recID != "" {
		if _, ok := mobileLookupOwnedRecording(principal, recID); !ok {
			return mobileAgentJobRecord{}, fmt.Errorf("recording not found")
		}
	}
	botID := ""
	botName := ""
	if bot != nil {
		botID = strings.TrimSpace(bot.ID)
		botName = mobileBotName(*bot)
	}
	now := time.Now().UTC()
	job := mobileAgentJobRecord{
		JobID:           fmt.Sprintf("mobagent_%d", now.UnixNano()),
		OwnerID:         ownerID,
		SessionID:       mobileAgentSessionNormalizeID(req.SessionID),
		TenantID:        strings.TrimSpace(principal.TenantID),
		Query:           query,
		DocumentID:      docID,
		DocumentTitle:   docTitle,
		RecordingID:     recID,
		BotID:           botID,
		BotName:         botName,
		ClientMessageID: strings.TrimSpace(req.ClientMessageID),
		Status:          mobileAgentJobStatusQueued,
		Message:         "queued",
		AuthHeader:      strings.TrimSpace(r.Header.Get("Authorization")),
		BaseScheme:      r.URL.Scheme,
		BaseHost:        r.Host,
		Messages:        append([]mobileChatMessage(nil), req.Messages...),
		Context:         append([]string(nil), req.Context...),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if job.BaseScheme == "" {
		if r.TLS != nil {
			job.BaseScheme = "https"
		} else {
			job.BaseScheme = "http"
		}
	}
	if job.TenantID == "" {
		job.TenantID = "default"
	}
	mobileKnowledgePurgeState.RLock()
	if !mobileOwnerWriteAllowedLocked(job.TenantID, job.OwnerID) {
		mobileKnowledgePurgeState.RUnlock()
		return mobileAgentJobRecord{}, fmt.Errorf("account is no longer available")
	}
	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs[job.JobID] = job
	mobileAgentJobs.Unlock()
	mobileKnowledgePurgeState.RUnlock()
	go mobileRunAgentJob(job.JobID, principal, officialLLM, runner)
	return job, nil
}

// mobileAgentProgressLine turns one agent event into a short trace line.
// Delta events are reasoning carried on the same channel as visible text; a
// partial line is buffered by the caller (mobileAppendProgress), so only
// complete tool steps become new lines here.
func mobileAgentProgressLine(event string, data map[string]any) string {
	switch event {
	case "tool_call":
		name := strings.TrimSpace(fmt.Sprintf("%v", data["name"]))
		if name == "" {
			return ""
		}
		return "调用 " + name
	case "tool_result":
		name := strings.TrimSpace(fmt.Sprintf("%v", data["name"]))
		result := mobileClipRunes(strings.TrimSpace(fmt.Sprintf("%v", data["result"])), 120)
		if name == "" {
			return ""
		}
		if result == "" {
			return name + " 完成"
		}
		return name + " 完成：" + result
	}
	return ""
}

// mobileAgentProgressLimit caps the trace a job keeps. A client sees the
// tail; the point is what the agent is doing now, not a transcript.
const mobileAgentProgressLimit = 40

func mobileAppendProgress(lines []string, line string) []string {
	if strings.TrimSpace(line) == "" {
		return lines
	}
	lines = append(lines, line)
	if len(lines) > mobileAgentProgressLimit {
		lines = lines[len(lines)-mobileAgentProgressLimit:]
	}
	return lines
}
