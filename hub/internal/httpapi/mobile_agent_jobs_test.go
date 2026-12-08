package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

func TestMobileAgentJobsHandlerRequiresAuth(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(`{"query":"hi"}`))
	MobileAgentJobsHandler(nil, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rec.Code)
	}
}

func TestMobileAgentJobActiveCountIsTenantScoped(t *testing.T) {
	const ownerID = "mobile-agent-job-tenant-scope-owner"
	const tenantA = "tenant-a"
	const tenantB = "tenant-b"

	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs["tenant-a-active"] = mobileAgentJobRecord{
		OwnerID: ownerID, TenantID: tenantA, Status: mobileAgentJobStatusRunning,
	}
	mobileAgentJobs.jobs["tenant-b-active"] = mobileAgentJobRecord{
		OwnerID: ownerID, TenantID: tenantB, Status: mobileAgentJobStatusQueued,
	}
	mobileAgentJobs.jobs["tenant-b-ready"] = mobileAgentJobRecord{
		OwnerID: ownerID, TenantID: tenantB, Status: mobileAgentJobStatusReady,
	}
	mobileAgentJobs.Unlock()
	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		delete(mobileAgentJobs.jobs, "tenant-a-active")
		delete(mobileAgentJobs.jobs, "tenant-b-active")
		delete(mobileAgentJobs.jobs, "tenant-b-ready")
		mobileAgentJobs.Unlock()
	})

	if got := mobileAgentJobActiveCount(ownerID, tenantA); got != 1 {
		t.Fatalf("tenant A active jobs=%d want 1", got)
	}
	if got := mobileAgentJobActiveCount(ownerID, tenantB); got != 1 {
		t.Fatalf("tenant B active jobs=%d want 1", got)
	}
}

func TestMobileRunAgentJobSkipsPurgedOwnerBeforeExternalWork(t *testing.T) {
	resetMobilePurgeState(t)
	const tenantID = "tenant-agent-job-purged"
	const ownerID = "owner-agent-job-purged"
	const jobID = "agent-job-purged"
	mobileMarkOwnersPurged(tenantID, map[string]struct{}{ownerID: {}})
	t.Cleanup(mobileResetKnowledgePurgeStateForTest)

	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs[jobID] = mobileAgentJobRecord{
		JobID:    jobID,
		TenantID: tenantID,
		OwnerID:  ownerID,
		Query:    "private query",
		Status:   mobileAgentJobStatusQueued,
	}
	mobileAgentJobs.Unlock()

	previousSearch := mobileWebSearch
	mobileWebSearch = func(context.Context, string, int) ([]websearch.SearchResult, error) {
		t.Fatal("purged owner job invoked web search")
		return nil, nil
	}
	t.Cleanup(func() { mobileWebSearch = previousSearch })

	mobileRunAgentJob(jobID, nil, nil, nil)

	mobileAgentJobs.Lock()
	_, found := mobileAgentJobs.jobs[jobID]
	mobileAgentJobs.Unlock()
	if !found {
		t.Fatal("background job was unexpectedly recreated or removed")
	}
}

func TestMobileAgentJobCancelStopsOneTask(t *testing.T) {
	resetMobilePurgeState(t)
	t.Cleanup(mobileResetKnowledgePurgeStateForTest)
	identity, _, _ := newHTTPAPITestServices(t)
	token, _ := issueViewerToken(t, identity, "mobile-agent-job-cancel@example.com")

	// One job through the handler, to learn the owner and the tenant the
	// Hub files its jobs under.
	probeReq := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(`{"query":"probe"}`))
	probeReq.Header.Set("Authorization", "Bearer "+token)
	probeRec := httptest.NewRecorder()
	MobileAgentJobsHandler(identity, nil).ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusAccepted {
		t.Fatalf("probe status=%d body=%s", probeRec.Code, probeRec.Body.String())
	}
	var probeBody map[string]any
	if err := json.Unmarshal(probeRec.Body.Bytes(), &probeBody); err != nil {
		t.Fatal(err)
	}
	probeID, _ := probeBody["job_id"].(string)
	if probeID == "" {
		t.Fatalf("missing job_id: %#v", probeBody)
	}
	mobileAgentJobs.Lock()
	probe := mobileAgentJobs.jobs[probeID]
	delete(mobileAgentJobs.jobs, probeID)
	mobileAgentJobs.Unlock()
	ownerID := probe.OwnerID
	tenantID := probe.TenantID
	if ownerID == "" {
		t.Fatal("the probe job has no owner")
	}

	// Two running tasks of the owner, one task of somebody else and one
	// task that is already finished.
	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs["cancel-me"] = mobileAgentJobRecord{
		JobID: "cancel-me", OwnerID: ownerID, TenantID: tenantID,
		Status: mobileAgentJobStatusRunning, Query: "查一下天气",
	}
	mobileAgentJobs.jobs["keep-running"] = mobileAgentJobRecord{
		JobID: "keep-running", OwnerID: ownerID, TenantID: tenantID,
		Status: mobileAgentJobStatusRunning, Query: "再查一下",
	}
	mobileAgentJobs.jobs["other-owner"] = mobileAgentJobRecord{
		JobID: "other-owner", OwnerID: "somebody-else", TenantID: tenantID,
		Status: mobileAgentJobStatusRunning,
	}
	mobileAgentJobs.jobs["already-done"] = mobileAgentJobRecord{
		JobID: "already-done", OwnerID: ownerID, TenantID: tenantID,
		Status: mobileAgentJobStatusReady, Answer: "done",
	}
	mobileAgentJobs.Unlock()
	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		for _, id := range []string{"cancel-me", "keep-running", "other-owner", "already-done", probeID} {
			delete(mobileAgentJobs.jobs, id)
		}
		mobileAgentJobs.Unlock()
	})

	cancelJob := func(jobID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/mobile/agent/jobs/"+jobID, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		// PathValue is set by ServeMux; call path-aware handler via set.
		req.SetPathValue("jobId", jobID)
		rec := httptest.NewRecorder()
		MobileAgentJobsHandler(identity, nil).ServeHTTP(rec, req)
		return rec
	}

	if rec := cancelJob("cancel-me"); rec.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", rec.Code, rec.Body.String())
	}

	mobileAgentJobs.Lock()
	cancelled := mobileAgentJobs.jobs["cancel-me"].Status
	stillRunning := mobileAgentJobs.jobs["keep-running"].Status
	mobileAgentJobs.Unlock()
	if cancelled != mobileAgentJobStatusCancelled {
		t.Fatalf("cancelled status = %q, want %q", cancelled, mobileAgentJobStatusCancelled)
	}
	// The other task of the session keeps running.
	if stillRunning != mobileAgentJobStatusRunning {
		t.Fatalf("sibling status = %q, want %q", stillRunning, mobileAgentJobStatusRunning)
	}
	if n := mobileAgentJobActiveCount(ownerID, tenantID); n != 1 {
		t.Fatalf("active jobs = %d, want 1 (the cancelled one is done)", n)
	}

	// Another owner's task is not reachable.
	if rec := cancelJob("other-owner"); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign cancel status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A finished task cannot be cancelled.
	if rec := cancelJob("already-done"); rec.Code != http.StatusConflict {
		t.Fatalf("finished cancel status=%d body=%s", rec.Code, rec.Body.String())
	}
}
func TestMobileAgentJobsCreateAndGetWithoutLLM(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	token, enroll := issueViewerToken(t, identity, "mobile-agent-job@example.com")
	ownerID := enroll.UserID
	previousSearch := mobileWebSearch
	mobileWebSearch = func(context.Context, string, int) ([]websearch.SearchResult, error) { return nil, nil }
	t.Cleanup(func() { mobileWebSearch = previousSearch })

	// Clean any leftover jobs for isolation.
	mobileAgentJobs.Lock()
	for id, j := range mobileAgentJobs.jobs {
		if j.OwnerID == ownerID {
			delete(mobileAgentJobs.jobs, id)
		}
	}
	mobileAgentJobs.Unlock()

	createReq := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(
		`{"query":"请分析本周风险","messages":[{"role":"user","content":"ctx"}]}`,
	))
	createReq.Header.Set("Authorization", "Bearer "+token)
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	// No official LLM → job should still enqueue then fail in background.
	MobileAgentJobsHandler(identity, nil).ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	jobID, _ := created["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %#v", created)
	}
	if created["status"] != mobileAgentJobStatusQueued && created["status"] != mobileAgentJobStatusRunning {
		// Accept queued (immediate response) or racing to running.
		if created["kind"] != "assistant" {
			t.Fatalf("created=%#v", created)
		}
	}

	// Wait for background runner to mark failed (no LLM).
	deadline := time.Now().Add(3 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		getReq := httptest.NewRequest(http.MethodGet, "/api/mobile/agent/jobs/"+jobID, nil)
		getReq.Header.Set("Authorization", "Bearer "+token)
		// PathValue is set by ServeMux; call path-aware handler via set.
		getReq.SetPathValue("jobId", jobID)
		getRec := httptest.NewRecorder()
		MobileAgentJobsHandler(identity, nil).ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("get status=%d body=%s", getRec.Code, getRec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(getRec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		status, _ = body["status"].(string)
		if status == mobileAgentJobStatusFailed || status == mobileAgentJobStatusReady {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status != mobileAgentJobStatusFailed {
		t.Fatalf("expected failed without LLM, status=%q", status)
	}

	// Unified jobs list includes assistant kind.
	jobsReq := httptest.NewRequest(http.MethodGet, "/api/mobile/jobs", nil)
	jobsReq.Header.Set("Authorization", "Bearer "+token)
	jobsRec := httptest.NewRecorder()
	MobileJobsHandler(identity).ServeHTTP(jobsRec, jobsReq)
	if jobsRec.Code != http.StatusOK {
		t.Fatalf("jobs status=%d body=%s", jobsRec.Code, jobsRec.Body.String())
	}
	var jobsBody map[string]any
	if err := json.Unmarshal(jobsRec.Body.Bytes(), &jobsBody); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, raw := range jobsBody["jobs"].([]any) {
		item := raw.(map[string]any)
		if item["job_id"] == jobID && item["kind"] == "assistant" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("assistant job missing from unified list: %#v", jobsBody)
	}

	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		delete(mobileAgentJobs.jobs, jobID)
		mobileAgentJobs.Unlock()
	})
}

func TestMobileAgentJobProgressStaysNumeric(t *testing.T) {
	payload := mobileAgentJobPayload(mobileAgentJobRecord{
		JobID:    "job-progress-shape",
		Status:   mobileAgentJobStatusRunning,
		Progress: []string{"调用 web_search"},
	})
	progress, ok := payload["progress"].(float64)
	if !ok || progress != 0.5 {
		t.Fatalf("progress = %#v, want numeric 0.5", payload["progress"])
	}
	thinking, ok := payload["thinking"].([]string)
	if !ok || len(thinking) != 1 || thinking[0] != "调用 web_search" {
		t.Fatalf("thinking = %#v, want the trace array", payload["thinking"])
	}

	done := mobileAgentJobPayload(mobileAgentJobRecord{
		JobID:  "job-progress-done",
		Status: mobileAgentJobStatusReady,
		Answer: "ok",
	})
	if _, isNum := done["progress"].(float64); !isNum {
		t.Fatalf("finished progress = %#v, want a number", done["progress"])
	}
	if _, exists := done["thinking"]; exists {
		t.Fatalf("finished job leaked thinking: %#v", done["thinking"])
	}
}

// The push has to carry the trace, and the status endpoint carries the
// same thing: a client that reads the trace learns about it from either
// one, so the two must agree. The phone's assistant tab reads neither —
// it shows the result only — but the wire contract stays.
func TestMobileAgentJobRealtimePayloadCarriesTheTrace(t *testing.T) {
	running := mobileAgentJobRealtimePayload(mobileAgentJobRecord{
		JobID:    "job-realtime-running",
		Status:   mobileAgentJobStatusRunning,
		Progress: []string{"调用 web_search"},
	})
	thinking, ok := running["thinking"].([]string)
	if !ok || len(thinking) != 1 || thinking[0] != "调用 web_search" {
		t.Fatalf("thinking = %#v, want the trace array", running["thinking"])
	}

	// The status endpoint keeps its own rule: no trace once the job is done.
	if _, exists := mobileAgentJobPayload(mobileAgentJobRecord{
		JobID:    "job-realtime-ready",
		Status:   mobileAgentJobStatusReady,
		Progress: []string{"调用 web_search"},
	})["thinking"]; exists {
		t.Fatalf("the status payload leaked thinking")
	}

	// The push still carries it when the job is done: the trace says how
	// the answer came about, and it reaches the client before the answer.
	done := mobileAgentJobRealtimePayload(mobileAgentJobRecord{
		JobID:    "job-realtime-ready",
		Status:   mobileAgentJobStatusReady,
		Answer:   "ok",
		Progress: []string{"调用 web_search"},
	})
	if trace, ok := done["thinking"].([]string); !ok || len(trace) != 1 {
		t.Fatalf("finished push thinking = %#v, want the trace array", done["thinking"])
	}

	// A job without a trace carries none.
	if _, exists := mobileAgentJobRealtimePayload(mobileAgentJobRecord{
		JobID:  "job-realtime-plain",
		Status: mobileAgentJobStatusRunning,
	})["thinking"]; exists {
		t.Fatalf("a job without a trace carried one")
	}
}

func TestMobileAgentJobProgressAppendWhilePurgeWriterWaits(t *testing.T) {
	resetMobilePurgeState(t)
	t.Cleanup(mobileResetKnowledgePurgeStateForTest)
	const jobID = "job-progress-purge-lock"
	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs[jobID] = mobileAgentJobRecord{
		JobID: jobID, OwnerID: "owner-progress-lock", TenantID: "tenant-progress-lock",
		Status: mobileAgentJobStatusRunning,
	}
	mobileAgentJobs.Unlock()
	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		delete(mobileAgentJobs.jobs, jobID)
		mobileAgentJobs.Unlock()
	})

	mobileKnowledgePurgeState.RLock()

	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		mobileKnowledgePurgeState.Lock()
		mobileKnowledgePurgeState.Unlock()
	}()
	// Let the writer queue. A recursive RLock would then block forever.
	time.Sleep(50 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		mobileAgentJobAppendProgressLocked(jobID, "调用 web_search")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		mobileKnowledgePurgeState.RUnlock()
		t.Fatal("progress append blocked while a purge writer was waiting")
	}
	// Release before waiting: the writer cannot finish while this read lock is held.
	mobileKnowledgePurgeState.RUnlock()
	writer.Wait()

	mobileAgentJobs.Lock()
	got := append([]string(nil), mobileAgentJobs.jobs[jobID].Progress...)
	mobileAgentJobs.Unlock()
	if len(got) != 1 || got[0] != "调用 web_search" {
		t.Fatalf("progress = %#v, want the appended line", got)
	}
}

func TestMobileAgentJobProgressBroadcastKeepsNumericContract(t *testing.T) {
	resetMobilePurgeState(t)
	t.Cleanup(mobileResetKnowledgePurgeStateForTest)
	const (
		jobID    = "job-progress-broadcast"
		tenantID = "tenant-progress-broadcast"
		ownerID  = "owner-progress-broadcast"
	)
	mobileAgentJobs.Lock()
	mobileAgentJobs.jobs[jobID] = mobileAgentJobRecord{
		JobID: jobID, OwnerID: ownerID, TenantID: tenantID,
		Status: mobileAgentJobStatusRunning, Query: "查一下",
	}
	mobileAgentJobs.Unlock()
	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		delete(mobileAgentJobs.jobs, jobID)
		mobileAgentJobs.Unlock()
	})

	mobileRealtimeClients.Lock()
	previous := mobileRealtimeClients.clients
	mobileRealtimeClients.clients = make(map[string]map[*mobileRealtimeClient]struct{})
	mobileRealtimeClients.Unlock()
	t.Cleanup(func() {
		mobileRealtimeClients.Lock()
		mobileRealtimeClients.clients = previous
		mobileRealtimeClients.Unlock()
	})
	sink := &mobileRealtimeFakeWriter{}
	_, cleanup := mobileRealtimeRegister(tenantID, ownerID, sink)
	defer cleanup()

	mobileKnowledgePurgeState.RLock()
	mobileAgentJobAppendProgressLocked(jobID, "调用 web_search")
	mobileKnowledgePurgeState.RUnlock()

	if len(sink.messages) != 1 {
		t.Fatalf("realtime messages = %d, want the running assistant_job frame", len(sink.messages))
	}
	frame := sink.messages[0]
	if frame["type"] != "assistant_job" || frame["job_id"] != jobID || frame["status"] != mobileAgentJobStatusRunning {
		t.Fatalf("frame = %#v, want running assistant_job", frame)
	}
	task, ok := frame["task"].(map[string]any)
	if !ok {
		t.Fatalf("task = %#v, want payload map", frame["task"])
	}
	progress, ok := task["progress"].(float64)
	if !ok || progress != 0.5 {
		t.Fatalf("task.progress = %#v, want numeric 0.5", task["progress"])
	}
	thinking, ok := task["thinking"].([]string)
	if !ok || len(thinking) != 1 || thinking[0] != "调用 web_search" {
		t.Fatalf("task.thinking = %#v, want the trace array", task["thinking"])
	}
}

func TestMobileSearchAsyncEnqueuesJob(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	token, _ := issueViewerToken(t, identity, "mobile-search-async@example.com")

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"长任务请后台执行","async":true}`,
	))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["async"] != true {
		t.Fatalf("body=%#v", body)
	}
	jobID, _ := body["job_id"].(string)
	if jobID == "" {
		t.Fatalf("missing job_id: %#v", body)
	}
	t.Cleanup(func() {
		mobileAgentJobs.Lock()
		delete(mobileAgentJobs.jobs, jobID)
		mobileAgentJobs.Unlock()
	})
}
