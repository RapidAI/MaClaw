package guiapp

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// stickyCodingUserMu serializes read-modify-write of per-user sticky coding memory
// so parallel plan steps do not clobber each other's fields (step status, route, …).
var stickyCodingUserMu keyedMutexTable

func withStickyCodingUserLock(userID string, fn func()) {
	userID = stickyCodingMemoryKey(userID)
	if userID == "" || fn == nil {
		if fn != nil {
			fn()
		}
		return
	}
	unlock := stickyCodingUserMu.lock(userID)
	defer unlock()
	fn()
}

// stickyCodingWorkbenchMemory holds multi-turn state for pure coding
// environments (create-task local/remote). Survives each SubAgent completion
// via rearmSticky* and is also persisted under the task workspace (or
// ~/.maclaw/data/coding_workbench) so reopen after restart can continue.
type stickyCodingWorkbenchMemory struct {
	Kind           string `json:"kind"` // "local" | "remote"
	ProjectPath    string `json:"project_path,omitempty"`
	VRepoID        string `json:"vrepo_id,omitempty"`
	VRepoMappingID string `json:"vrepo_mapping_id,omitempty"`
	LastUserText   string `json:"last_user_text,omitempty"`
	LastSummary    string `json:"last_summary,omitempty"`
	// SessionPlan is the durable overall goal for multi-turn coding (usually
	// the first non-empty user request). Kept separate from LastUserText so
	// follow-ups do not overwrite the original objective.
	SessionPlan string `json:"session_plan,omitempty"`
	// ExecutionPlan is the latest auto-generated multi-step plan for a complex
	// pure-coding request (markdown T1/T2…). Used for continuity and UI context.
	ExecutionPlan string `json:"execution_plan,omitempty"`
	// RequirementRestatement is the host-owned paraphrase of the current turn.
	// Shown to the user so they can see whether the system understood the ask.
	RequirementRestatement string   `json:"requirement_restatement,omitempty"`
	FilesModified          []string `json:"files_modified,omitempty"`
	FilesCreated           []string `json:"files_created,omitempty"`
	TurnCount              int      `json:"turn_count,omitempty"`
	UpdatedAtUnix          int64    `json:"updated_at_unix,omitempty"`
	// SessionFullAccess is session-scoped path full-access for pure coding
	// workbenches (create-task). It does not write subagent_full_access to
	// config. Workspace trust and full control both skip shell/bash prompts;
	// 用户确认 still asks unless this tab already has 以后允许.
	SessionFullAccess bool `json:"session_full_access,omitempty"`
	// SessionHighRiskAccess allows high-risk bash without prompts for this
	// coding session only (separate from path trust).
	SessionHighRiskAccess bool `json:"session_high_risk_access,omitempty"`
	// SessionPermissionMode is the user's explicit choice from the input-box
	// permission menu: "request" | "workspace" | "full". Empty means legacy
	// default (workspace-style path trust for pure coding create/ensure).
	// Prevents Ensure from re-granting SessionFullAccess after the user
	// deliberately selected "请求授权".
	SessionPermissionMode string `json:"session_permission_mode,omitempty"`
	// TaskPermissionPinned marks an explicit tier pinned on one dispatched
	// task (布宝 workbench). Unlike a coding tab's own input-box choice, it is
	// honored for chat tasks too: request overrides global full, full skips
	// routine prompts without touching global full access, workspace keeps
	// working-directory trust. Never set by the ordinary input-box menu.
	TaskPermissionPinned bool `json:"task_permission_pinned,omitempty"`
	// ApprovedDirs carries allow_dir grants across multi-turn re-arms.
	ApprovedDirs []string `json:"approved_dirs,omitempty"`
	// PlanMode: "auto" | "approve" | "off" — multi-step plan policy.
	PlanMode string `json:"plan_mode,omitempty"`
	// PlanDialogue is the interactive planning conversation: the user asked to
	// plan before coding, and no file changes run until they confirm.
	PlanDialogue bool `json:"plan_dialogue,omitempty"`
	// PlanDialogueBrief is the original request being planned. Follow-up
	// messages revise the plan; they do not replace this goal.
	PlanDialogueBrief string `json:"plan_dialogue_brief,omitempty"`
	// PlanDialogueNotes are follow-ups that changed the pending plan. Direct
	// execute skips the step list, so these sentences have to travel with the
	// goal or the additions disappear.
	PlanDialogueNotes string `json:"plan_dialogue_notes,omitempty"`
	// Pending plan awaiting user approve (JSON of codingWorkbenchPendingPlan).
	PendingPlanJSON     string `json:"pending_plan_json,omitempty"`
	PendingPlanMarkdown string `json:"pending_plan_markdown,omitempty"`
	PendingPlanUserText string `json:"pending_plan_user_text,omitempty"`
	// ApprovedPlanJSON is a one-shot plan ready to execute after /plan approve.
	ApprovedPlanJSON string `json:"approved_plan_json,omitempty"`
	// ApprovedPlanValidators are the labeled validation commands frozen into
	// the execution contract at /plan approve. They outlive the first round so
	// a plan that continues across session-round re-arms is still verified by
	// the host at its terminal round, and they are dropped if the plan is
	// redirected or abandoned before then.
	ApprovedPlanValidators []string `json:"approved_plan_validators,omitempty"`
	// ApprovedPlanValidatorDir is the write scope frozen at approval. It is
	// stored with the commands because ProjectPath may be re-rooted by a later
	// turn; validators must still run in the directory the user approved.
	ApprovedPlanValidatorDir string `json:"approved_plan_validator_dir,omitempty"`
	// SkipNextPlan forces the next resolve to single-task (from /plan skip).
	SkipNextPlan bool `json:"skip_next_plan,omitempty"`
	// SkipPlanText is the one request that skip is replaying. A later, different
	// message is a new turn and may enter planning again.
	SkipPlanText string `json:"skip_plan_text,omitempty"`
	// PlanReviewSeq invalidates an in-flight background review when the user
	// cancels, confirms, or sends a newer review.
	PlanReviewSeq int64 `json:"plan_review_seq,omitempty"`
	// PlanReviewRunning is true while a background review has not published.
	PlanReviewRunning bool `json:"plan_review_running,omitempty"`
	// PlanSelfReview* is the last plan self-review outcome: verdict
	// (pass | self_check | issues | not_passed | unreviewed | skipped),
	// rounds, total issues raised, model, whether it was the same model as
	// coding, duration and timestamp. Always recorded (not only rounds>1).
	PlanSelfReviewVerdict    string `json:"plan_self_review_verdict,omitempty"`
	PlanSelfReviewRounds     int    `json:"plan_self_review_rounds,omitempty"`
	PlanSelfReviewIssues     int    `json:"plan_self_review_issues,omitempty"`
	PlanSelfReviewModel      string `json:"plan_self_review_model,omitempty"`
	PlanSelfReviewSameModel  bool   `json:"plan_self_review_same_model,omitempty"`
	PlanSelfReviewDurationMS int64  `json:"plan_self_review_duration_ms,omitempty"`
	PlanSelfReviewAtUnix     int64  `json:"plan_self_review_at_unix,omitempty"`
	// PlanSelfReviewNote is the user-facing note prepended to the plan reply.
	PlanSelfReviewNote string `json:"plan_self_review_note,omitempty"`
	// PlanCoverageUnchecked marks a plan whose requirement coverage was not
	// checked (feature gray/off or failed). Informational only.
	PlanCoverageUnchecked bool `json:"plan_coverage_unchecked,omitempty"`
	// PlanCoverageJSON is the latest requirement coverage table (JSON).
	PlanCoverageJSON string `json:"plan_coverage_json,omitempty"`
	// ReviewLedgerJSON is the per-task review ledger (JSON array).
	ReviewLedgerJSON string `json:"review_ledger_json,omitempty"`
	// ReviewPromptPending is one-shot: a review entry with unresolved issues
	// queued a bounded disposition prompt for the next parent turn (§14.6).
	ReviewPromptPending bool `json:"review_prompt_pending,omitempty"`
	// PlanPaused records that the step-level circuit breaker paused the plan
	// after repeated failures of one step (doc §14.7). PlanPausedStep names the
	// failed step; an explicit resume clears the flag but keeps Failures so a
	// resumed plan gets only its bounded extra attempt.
	PlanPaused         bool   `json:"plan_paused,omitempty"`
	PlanPausedStep     int    `json:"plan_paused_step,omitempty"`
	PlanPausedFailures int    `json:"plan_paused_failures,omitempty"`
	PlanPausedReason   string `json:"plan_paused_reason,omitempty"`
	PlanPausedAtUnix   int64  `json:"plan_paused_at_unix,omitempty"`
	// ReviewLedger entries might also be surfaced in-memory via helper.
	// StepStatuses is live Todo status for the active multi-step plan.
	StepStatuses []codingWorkbenchStepStatus `json:"step_statuses,omitempty"`
	// RuntimeTaskID is the opaque durable ledger task whose read-only children
	// the workbench subagent chip enumerates. Written only when children are
	// admitted (local and remote spawn); it never carries semantics beyond a
	// ledger reference.
	RuntimeTaskID string `json:"runtime_task_id,omitempty"`
	// DisplayedStepRound is the checklist window. Zero publishes every step
	// (the first plan, or a full replace). A resume increments it. Sticky
	// rows from earlier rounds stay for the next continue.
	DisplayedStepRound int `json:"displayed_step_round,omitempty"`
	// StepsEmitSeq orders checklist snapshots. Unix seconds collide when a
	// plan is confirmed in the same second it was stored, and a late copy of
	// that earlier snapshot would put Start / Skip / Reject back.
	StepsEmitSeq int64 `json:"steps_emit_seq,omitempty"`
	// LastOutcome is the turn's durable result as a workflow-status word
	// ("completed" | "failed" | "interrupted" | "cancelled" | "paused"), written with
	// LastOutcomeAtUnix by the same turn that produced it. The task list
	// projects it onto the task row: a pure coding workbench turn often enters
	// no runtime ledger and leaves no V2 workflow, so without this the row
	// falls through to has_output and shows a failed run as completed.
	LastOutcome       string `json:"last_outcome,omitempty"`
	LastOutcomeAtUnix int64  `json:"last_outcome_at_unix,omitempty"`
	// PlanRunStarted is set once the checklist leaves the unstarted approval.
	// Reopen puts unfinished steps back to pending for the next run. Pending
	// alone must not look like a plan that never started, or the next
	// continue deletes the checklist.
	PlanRunStarted bool `json:"plan_run_started,omitempty"`
	// ProjectInstructions is cached AGENTS.md / CLAUDE.md content.
	ProjectInstructions       string   `json:"project_instructions,omitempty"`
	ProjectInstructionSources []string `json:"project_instruction_sources,omitempty"`
	// CheckpointJSON is the last pure-coding session checkpoint.
	CheckpointJSON   string `json:"checkpoint_json,omitempty"`
	CheckpointLabel  string `json:"checkpoint_label,omitempty"`
	CheckpointAtUnix int64  `json:"checkpoint_at_unix,omitempty"`
	// CheckpointHistoryJSON is a ring of prior checkpoints (bodies stripped;
	// file content lives in sidecars when present). JSON array of codingWorkbenchCheckpoint.
	CheckpointHistoryJSON string `json:"checkpoint_history_json,omitempty"`
	// Session-level token/cost observability (sum of pure-coding turns).
	SessionInputTokens   int     `json:"session_input_tokens,omitempty"`
	SessionOutputTokens  int     `json:"session_output_tokens,omitempty"`
	SessionEstCostRMB    float64 `json:"session_est_cost_rmb,omitempty"`
	LastTurnInputTokens  int     `json:"last_turn_input_tokens,omitempty"`
	LastTurnOutputTokens int     `json:"last_turn_output_tokens,omitempty"`
	LastTurnEstCostRMB   float64 `json:"last_turn_est_cost_rmb,omitempty"`
	// Last model route (observability for pure-coding turns).
	LastRouteModel  string `json:"last_route_model,omitempty"`
	LastRouteSource string `json:"last_route_source,omitempty"`
	LastRouteTask   string `json:"last_route_task,omitempty"`
	LastRouteReason string `json:"last_route_reason,omitempty"`
	// RoutePref: auto | primary | reasoning | vision — pure-coding model preference.
	RoutePref string `json:"route_pref,omitempty"`
	// BackgroundVerifySummary is the last async /bg test (or verify) outcome.
	BackgroundVerifySummary string `json:"background_verify_summary,omitempty"`
	BackgroundVerifyAtUnix  int64  `json:"background_verify_at_unix,omitempty"`
	// WorktreeMode: auto | always | off — git worktree isolation for write steps.
	WorktreeMode string `json:"worktree_mode,omitempty"`
	// WorktreeNotes recent worktree create/merge lines for /worktree status.
	WorktreeNotes []string `json:"worktree_notes,omitempty"`
	// WorktreeConflicts kept isolation trees after failed merges (adopt/discard).
	WorktreeConflicts []codingWorkbenchConflict `json:"worktree_conflicts,omitempty"`
	// Conflict UI memory (last active conflict / multi-select / focused file).
	ConflictActiveID  string   `json:"conflict_active_id,omitempty"`
	ConflictSelected  []string `json:"conflict_selected,omitempty"`
	ConflictFocusFile string   `json:"conflict_focus_file,omitempty"`
	// ConflictLog is a short audit trail of adopt/keep/base/discard actions.
	ConflictLog []string `json:"conflict_log,omitempty"`
	// Remote SSH continuity (reopen if session still alive). Password is never stored.
	RemoteSessionID  string `json:"remote_session_id,omitempty"`
	RemoteWorkDir    string `json:"remote_work_dir,omitempty"`
	RemoteProjectDir string `json:"remote_project_dir,omitempty"`
	RemoteHost       string `json:"remote_host,omitempty"`
	RemoteUser       string `json:"remote_user,omitempty"`
	RemotePort       int    `json:"remote_port,omitempty"`
}

const stickyCodingMemoryPrevOutputsMax = 8
const stickyCodingMemoryFileName = ".coding_workbench.json"
const stickyCodingMemoryMaxAge = 30 * 24 * time.Hour

// codingPreviousTurnResultPrefix marks the previous assistant deliverable in
// prevOutputs. Callers that must show the full text look for this label.
// The label is ours; it is not a match against the user's wording.
const codingPreviousTurnResultPrefix = "Previous turn result summary:\n"

// codingActiveExecutionPlanPrefix marks a sticky multi-step recipe. Unplanned
// follow-ups drop it, and every executor step drops it too: the step context
// already carries the current step and a titles-only outline. The label is
// ours; it is not matched against user text.
const codingActiveExecutionPlanPrefix = "Active multi-step execution plan:\n"

// codingSessionPlanPrefix marks the overall goal. The bullet clip would add a
// recovery marker, so the prompt appends this text after compact. The phrase
// is ours; callers and tests match it literally.
const codingSessionPlanPrefix = "Session plan / overall goal:\n"

// codingSessionPlanMaxRunes matches the remote unplanned prompt. A recovery
// marker is not added: the next turn would treat the cut as a missing goal.
const codingSessionPlanMaxRunes = 800

// codingCurrentRequestUnderstandingPrefix marks the host restatement already
// shown to the user. The bullet renderer clips every item, so the full text
// is copied out of that list before the prompt is built.
const codingCurrentRequestUnderstandingPrefix = "Current request understanding (already shown to the user; implement this and do not restate it):\n"

// codingPreviousUserRequestPrefix marks the prior user message. It stays in
// the bullet list. There is no file behind it, so the bullet must hard-cut
// the head instead of adding a recovery marker. The full text is not appended.
const codingPreviousUserRequestPrefix = "Previous user request:\n"

func (m stickyCodingWorkbenchMemory) prevOutputs() []string {
	var out []string
	if m.TurnCount > 0 {
		out = append(out, fmt.Sprintf("Session continuity: this is turn %d in the same full coding workbench session.", m.TurnCount+1))
	}
	if s := codingPromptChannelText(codingExecutionUnderstanding(m.SessionPlan), codingSessionPlanMaxRunes); s != "" {
		out = append(out, codingSessionPlanPrefix+s)
	}
	if s := codingPromptChannelText(codingExecutionUnderstanding(m.RequirementRestatement), 400); s != "" {
		out = append(out, codingCurrentRequestUnderstandingPrefix+s)
	}
	if s := strings.TrimSpace(m.ExecutionPlan); s != "" {
		out = append(out, codingActiveExecutionPlanPrefix+truncateRunesForSubAgent(s, 1200))
	}
	// Project AGENTS.md / CLAUDE.md — high priority for agent behavior.
	if s := strings.TrimSpace(m.ProjectInstructions); s != "" {
		out = append(out, formatProjectInstructionsForContext(s, m.ProjectInstructionSources))
	}
	if s := codingPromptChannelText(m.LastUserText, 400); s != "" {
		out = append(out, codingPreviousUserRequestPrefix+s)
	}
	if s := codingPromptPreviousTurnSummary(m.LastSummary); s != "" {
		// Storage may already end with the recovery marker compactSubAgentModelSummary
		// adds. The prompt channel hard-cuts and strips that one marker. A shorter
		// cut drops tables the next turn has to transcribe.
		out = append(out, codingPreviousTurnResultPrefix+s)
	}
	if len(m.FilesModified) > 0 {
		files := uniqueSortedSubAgentStrings(m.FilesModified)
		if len(files) > 20 {
			files = files[:20]
		}
		out = append(out, "Files modified earlier in this session: "+strings.Join(files, ", "))
	}
	if len(m.FilesCreated) > 0 {
		files := uniqueSortedSubAgentStrings(m.FilesCreated)
		if len(files) > 20 {
			files = files[:20]
		}
		out = append(out, "Files created earlier in this session: "+strings.Join(files, ", "))
	}
	// Prefer instructions + plan over older file lists when over cap.
	if len(out) > stickyCodingMemoryPrevOutputsMax {
		out = out[:stickyCodingMemoryPrevOutputsMax]
	}
	return out
}

// stickyCodingMemoryKey is the cache identity of one coding workbench.
// The button stores the mode on projectSessionOwnerID. A running turn is often
// desktop-user:<path>:task:<id>, and the workbench file already drops that
// suffix. Keeping a second cache entry made 完全控制 invisible: the dialog
// kept reading the turn's old 请求授权 snapshot.
func stickyCodingMemoryKey(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ""
	}
	// An expert task id also resolves to a directory, but that directory is the
	// document, not this coding tab. Folding it onto the project owner made
	// /new on the expert wipe the coding tab's live 完全控制 record, so the
	// next shell command asked again. Spellings of one expert task still share
	// one cache: a backslash path and the canonical slash path were two
	// records, and the shell gate read the empty one.
	if id := expertIDFromUserID(userID); id != "" {
		if path := projectPathFromExpertTaskUserID(userID); path != "" {
			if canonical := expertTaskSessionUserID(id, path); canonical != "" {
				return canonical
			}
		}
		if canonical := expertSessionUserID(id); canonical != "" {
			return canonical
		}
		return userID
	}
	path := projectPathFromSessionOwnerID(userID)
	if path == "" {
		return userID
	}
	canonical := projectSessionOwnerID(path)
	if canonical == "" || canonical == desktopUserID {
		return userID
	}
	return canonical
}

func stickyCodingMemoryFilePath(userID string) string {
	raw := strings.TrimSpace(userID)
	if raw == "" {
		return ""
	}
	// The project file belongs to the coding tab. An expert task resolves to
	// the same directory, and sharing the file let expert /new delete the
	// tab's 完全控制. The resume file sits beside the workbench file, so this
	// has to be its own directory; a shared folder would make every expert
	// task overwrite one .coding_agent_state.json.
	if expertIDFromUserID(raw) != "" {
		sum := sha1.Sum([]byte(stickyCodingMemoryKey(raw)))
		dir := filepath.Join(corelib.MaclawBaseDir(), "data", "coding_workbench", "expert-"+hex.EncodeToString(sum[:]))
		return filepath.Join(dir, stickyCodingMemoryFileName)
	}
	userID = stickyCodingMemoryKey(raw)
	if userID == "" {
		return ""
	}
	if projectPath := projectPathFromSessionOwnerID(userID); projectPath != "" {
		return filepath.Join(projectPath, stickyCodingMemoryFileName)
	}
	sum := sha1.Sum([]byte(userID))
	return filepath.Join(corelib.MaclawBaseDir(), "data", "coding_workbench", hex.EncodeToString(sum[:])+".json")
}

// loadStickyCodingWorkbenchMemoryFromDisk reads the workbench file.
// missing is true only when there is nothing to retry: no path, the file is
// gone, or it was expired and removed. A read or parse failure is not missing,
// so the caller retries instead of caching an empty workbench over a real file.
func loadStickyCodingWorkbenchMemoryFromDisk(userID string) (mem stickyCodingWorkbenchMemory, found bool, missing bool) {
	path := stickyCodingMemoryFilePath(userID)
	if path == "" {
		return stickyCodingWorkbenchMemory{}, false, true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return stickyCodingWorkbenchMemory{}, false, os.IsNotExist(err)
	}
	if len(data) == 0 {
		return stickyCodingWorkbenchMemory{}, false, false
	}
	if err := json.Unmarshal(data, &mem); err != nil {
		log.Printf("[coding-env] load sticky memory failed path=%s err=%v", path, err)
		return stickyCodingWorkbenchMemory{}, false, false
	}
	// Snapshots written before the checklist note contract may hold a step's
	// full result report in Summary. Heal on load so a restored checklist draws
	// annotations; the next write persists the compact form.
	for i := range mem.StepStatuses {
		mem.StepStatuses[i].Summary = codingStepChecklistNote(mem.StepStatuses[i].Summary)
		// A live-looking step in a cold-loaded snapshot belongs to a dead
		// process: nothing is executing after a restart, so it must not come
		// back as 进行中 in the checklist or the task badge.
		if codingChecklistStepActive(mem.StepStatuses[i].Status) {
			mem.StepStatuses[i].Status = "interrupted"
		}
	}
	if mem.UpdatedAtUnix > 0 {
		age := time.Since(time.Unix(mem.UpdatedAtUnix, 0))
		if age > stickyCodingMemoryMaxAge && !codingWorkbenchHasUnfinishedWork(mem) {
			_ = os.Remove(path)
			return stickyCodingWorkbenchMemory{}, false, true
		}
	}
	return mem, true, false
}

func persistStickyCodingWorkbenchMemoryToDisk(userID string, mem stickyCodingWorkbenchMemory) {
	path := stickyCodingMemoryFilePath(userID)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("[coding-env] mkdir sticky memory failed path=%s err=%v", path, err)
		return
	}
	// Compact JSON: sticky is rewritten often during multi-step runs; indent was pure cost.
	data, err := json.Marshal(mem)
	if err != nil {
		return
	}
	if err := atomicWriteFile(path, data); err != nil {
		log.Printf("[coding-env] persist sticky memory failed path=%s err=%v", path, err)
	}
}

func deleteStickyCodingWorkbenchMemoryFromDisk(userID string) bool {
	path := stickyCodingMemoryFilePath(userID)
	if path == "" {
		return true
	}
	err := os.Remove(path)
	ok := err == nil || os.IsNotExist(err)
	// Expert workbench files live in a private directory. Drop it once the
	// workbench file and the resume beside it are gone.
	if ok && expertIDFromUserID(strings.TrimSpace(userID)) != "" {
		_ = os.Remove(filepath.Dir(path))
	}
	return ok
}

// stickyCodingMemoryMiss remembers that this user has no workbench file.
// Ordinary chat checks sticky on every send; repeating the stat is wasted.
// store/update replace the marker, and clear installs it after deleting the
// file so a disk read that started earlier cannot put the deleted session back.
type stickyCodingMemoryMiss struct{}

func (h *IMMessageHandler) getStickyCodingWorkbenchMemory(userID string) stickyCodingWorkbenchMemory {
	if h == nil {
		return stickyCodingWorkbenchMemory{}
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return stickyCodingWorkbenchMemory{}
	}
	raw, ok := h.stickyCodingWorkbenchMemory.Load(userID)
	if ok {
		mem, _ := raw.(stickyCodingWorkbenchMemory)
		return mem
	}
	// Cold load after restart. LoadOrStore so a bind that landed during the
	// read wins. A miss marker also wins: that read is older than a clear.
	// Only a confirmed absence is cached. A locked or corrupt file must be
	// retried, or one error would hide the workbench for the rest of the process.
	mem, found, missing := loadStickyCodingWorkbenchMemoryFromDisk(userID)
	if found {
		actual, _ := h.stickyCodingWorkbenchMemory.LoadOrStore(userID, mem)
		if got, ok := actual.(stickyCodingWorkbenchMemory); ok {
			return got
		}
		return stickyCodingWorkbenchMemory{}
	}
	if !missing {
		return stickyCodingWorkbenchMemory{}
	}
	actual, _ := h.stickyCodingWorkbenchMemory.LoadOrStore(userID, stickyCodingMemoryMiss{})
	if got, ok := actual.(stickyCodingWorkbenchMemory); ok {
		return got
	}
	return stickyCodingWorkbenchMemory{}
}

func (h *IMMessageHandler) storeStickyCodingWorkbenchMemory(userID string, mem stickyCodingWorkbenchMemory) {
	if h == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	// Immediate durable write: cancel any pending debounce so a later timer
	// cannot overwrite this snapshot with a stale one.
	withStickyCodingUserLock(userID, func() {
		mem.UpdatedAtUnix = time.Now().Unix()
		h.stickyCodingWorkbenchMemory.Store(userID, mem)
		cancelStickyCodingDebouncedPersist(userID)
		persistStickyCodingWorkbenchMemoryToDisk(userID, mem)
	})
}

// updateStickyCodingWorkbenchMemory applies fn under the per-user lock and
// persists to disk.
func (h *IMMessageHandler) updateStickyCodingWorkbenchMemory(userID string, fn func(*stickyCodingWorkbenchMemory)) {
	h.updateStickyCodingWorkbenchMemoryOpts(userID, true, fn)
}

// updateStickyCodingWorkbenchMemoryOpts is the core RMW helper.
// persist=false updates memory immediately and schedules a debounced disk flush
// (coalesced); callers that need hard durability should use persist=true
// (e.g. recordStickyLocalCodingTurn, conflicts, plan approve).
func (h *IMMessageHandler) updateStickyCodingWorkbenchMemoryOpts(userID string, persist bool, fn func(*stickyCodingWorkbenchMemory)) {
	if h == nil || fn == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	withStickyCodingUserLock(userID, func() {
		mem := h.getStickyCodingWorkbenchMemory(userID)
		fn(&mem)
		mem.UpdatedAtUnix = time.Now().Unix()
		h.stickyCodingWorkbenchMemory.Store(userID, mem)
		if persist {
			cancelStickyCodingDebouncedPersist(userID)
			persistStickyCodingWorkbenchMemoryToDisk(userID, mem)
		} else {
			scheduleStickyCodingDebouncedPersist(userID, mem)
		}
	})
}

// stickyCodingDebounce holds pending flush timers (userID → *time.Timer).
// stickyCodingPendingFlush holds the latest snapshot to write when the timer fires.
var (
	stickyCodingDebounce     sync.Map
	stickyCodingPendingFlush sync.Map
)

const stickyCodingDebounceDelay = 450 * time.Millisecond

func cancelStickyCodingDebouncedPersist(userID string) {
	if v, ok := stickyCodingDebounce.Load(userID); ok {
		if t, ok := v.(*time.Timer); ok {
			t.Stop()
		}
		stickyCodingDebounce.Delete(userID)
	}
	stickyCodingPendingFlush.Delete(userID)
}

func scheduleStickyCodingDebouncedPersist(userID string, mem stickyCodingWorkbenchMemory) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	// Always keep the newest snapshot so a delayed flush never writes stale data.
	stickyCodingPendingFlush.Store(userID, mem)
	if v, ok := stickyCodingDebounce.Load(userID); ok {
		if t, ok := v.(*time.Timer); ok {
			t.Stop()
		}
	}
	t := time.AfterFunc(stickyCodingDebounceDelay, func() {
		// Serialize with update/store/clear so we never interleave disk writes.
		withStickyCodingUserLock(userID, func() {
			stickyCodingDebounce.Delete(userID)
			raw, ok := stickyCodingPendingFlush.LoadAndDelete(userID)
			if !ok {
				return
			}
			snap, _ := raw.(stickyCodingWorkbenchMemory)
			persistStickyCodingWorkbenchMemoryToDisk(userID, snap)
		})
	})
	stickyCodingDebounce.Store(userID, t)
}

// flushStickyCodingDebouncedPersistNow writes any pending debounced snapshot
// for userID immediately (used before clear / shutdown).
// Caller should hold the user lock when concurrent with RMW updates; public
// FlushStickyCodingWorkbenchMemory already serializes. This helper is also used
// from AfterFunc under lock.
func flushStickyCodingDebouncedPersistNow(userID string) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	// Best-effort stop timer outside lock (AfterFunc may already be running).
	if v, ok := stickyCodingDebounce.Load(userID); ok {
		if t, ok := v.(*time.Timer); ok {
			t.Stop()
		}
	}
	withStickyCodingUserLock(userID, func() {
		stickyCodingDebounce.Delete(userID)
		raw, ok := stickyCodingPendingFlush.LoadAndDelete(userID)
		if !ok {
			return
		}
		snap, _ := raw.(stickyCodingWorkbenchMemory)
		persistStickyCodingWorkbenchMemoryToDisk(userID, snap)
	})
}

// flushAllStickyCodingDebouncedPersist flushes every pending debounced sticky
// write. Call from App.shutdown so multi-step step-status updates are not lost.
func flushAllStickyCodingDebouncedPersist() {
	stickyCodingPendingFlush.Range(func(key, value interface{}) bool {
		userID, _ := key.(string)
		if userID == "" {
			return true
		}
		flushStickyCodingDebouncedPersistNow(userID)
		return true
	})
	// Also stop any orphan timers with no pending payload.
	stickyCodingDebounce.Range(func(key, value interface{}) bool {
		if t, ok := value.(*time.Timer); ok {
			t.Stop()
		}
		stickyCodingDebounce.Delete(key)
		return true
	})
}

func (h *IMMessageHandler) clearStickyCodingWorkbenchMemory(userID string) {
	if h == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	// Fast path: when we already confirmed this user has no sticky workbench
	// file on disk, skip redundant sidecar/worktree/file-delete disk I/O on
	// every ordinary task switch.
	if raw, ok := h.stickyCodingWorkbenchMemory.Load(userID); ok {
		if _, isMiss := raw.(stickyCodingMemoryMiss); isMiss {
			cancelStickyCodingDebouncedPersist(userID)
			return
		}
	}
	// Best-effort: drop kept isolation trees before wiping sticky (prevents
	// orphan worktrees under %TEMP%/maclaw-coding-worktrees after /new).
	// Must run outside the delete lock so discard helpers can update sticky.
	h.cleanupStickyCodingIsolationArtifacts(userID)
	// Drop checkpoint sidecar files for this user (no sticky left to reference them).
	if n, _ := pruneCodingCheckpointSidecars(userID, ""); n > 0 {
		log.Printf("[coding-env] cleared checkpoint sidecars user=%s removed=%d", userID, n)
	}

	withStickyCodingUserLock(userID, func() {
		// Drop pending flush so a timer cannot re-create the file after delete.
		// Keep a miss marker in the map: a cold load already in flight must not
		// LoadOrStore the snapshot it read before this delete.
		cancelStickyCodingDebouncedPersist(userID)
		deleteCodingAgentResume(userID)
		if deleteStickyCodingWorkbenchMemoryFromDisk(userID) {
			h.stickyCodingWorkbenchMemory.Store(userID, stickyCodingMemoryMiss{})
		} else {
			// The file is still there. Leave the key empty so the next read
			// retries it instead of treating a failed delete as absence.
			h.stickyCodingWorkbenchMemory.Delete(userID)
		}
	})
}

// cleanupStickyCodingIsolationArtifacts discards local worktrees / remote
// isolates recorded in WorktreeConflicts and prunes coding worktrees for the
// sticky project path. Safe if nothing is recorded.
func (h *IMMessageHandler) cleanupStickyCodingIsolationArtifacts(userID string) {
	if h == nil {
		return
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	// Copy conflict list — discard mutates sticky.
	conflicts := append([]codingWorkbenchConflict(nil), mem.WorktreeConflicts...)
	for _, c := range conflicts {
		id := strings.TrimSpace(c.ID)
		if id == "" {
			id = c.Path
		}
		if _, err := h.discardCodingWorkbenchConflict(userID, id); err != nil {
			log.Printf("[coding-env] cleanup isolation artifact user=%s id=%s: %v", userID, id, err)
		}
	}
	// Prune any leftover maclaw/coding-* worktrees under the project git root.
	if p := strings.TrimSpace(mem.ProjectPath); p != "" {
		if msg, err := pruneCodingWorkbenchWorktrees(p); err != nil {
			log.Printf("[coding-env] prune worktrees project=%s: %v", p, err)
		} else if msg != "" && !strings.Contains(msg, "No maclaw") {
			log.Printf("[coding-env] prune worktrees project=%s: %s", p, truncateRunesForSubAgent(msg, 200))
		}
	}
}

// FlushStickyCodingWorkbenchMemory persists one user's sticky state now
// (cancels debounce). Prefer live memory over the pending debounce snapshot so
// concurrent mem-only updates are not lost. Used by shutdown / tests — not by
// hot status polls (those read RAM only).
func (h *IMMessageHandler) FlushStickyCodingWorkbenchMemory(userID string) {
	if h == nil {
		return
	}
	userID = stickyCodingMemoryKey(userID)
	if userID == "" {
		return
	}
	// Stop timer first so AfterFunc does not race LoadAndDelete of pending.
	if v, ok := stickyCodingDebounce.Load(userID); ok {
		if t, ok := v.(*time.Timer); ok {
			t.Stop()
		}
	}
	withStickyCodingUserLock(userID, func() {
		stickyCodingDebounce.Delete(userID)
		stickyCodingPendingFlush.Delete(userID)
		if raw, ok := h.stickyCodingWorkbenchMemory.Load(userID); ok {
			if mem, ok := raw.(stickyCodingWorkbenchMemory); ok {
				persistStickyCodingWorkbenchMemoryToDisk(userID, mem)
			}
		}
	})
}

// FlushAllStickyCodingWorkbenchMemory persists all in-memory sticky coding
// sessions and any debounced pending writes. Wired into App.shutdown.
func (h *IMMessageHandler) FlushAllStickyCodingWorkbenchMemory() {
	if h == nil {
		// Still flush global debounce map (pending snapshots).
		flushAllStickyCodingDebouncedPersist()
		return
	}
	// First flush debounce queue (may have newer snapshots than handler map
	// if a timer already coalesced).
	flushAllStickyCodingDebouncedPersist()
	h.stickyCodingWorkbenchMemory.Range(func(key, value interface{}) bool {
		userID, _ := key.(string)
		if _, isMem := value.(stickyCodingWorkbenchMemory); userID == "" || !isMem {
			return true
		}
		withStickyCodingUserLock(userID, func() {
			// Re-load in case concurrent update advanced state. A miss marker
			// means clear won; do not write an empty workbench file.
			raw, ok := h.stickyCodingWorkbenchMemory.Load(userID)
			if !ok {
				return
			}
			m, ok := raw.(stickyCodingWorkbenchMemory)
			if !ok {
				return
			}
			persistStickyCodingWorkbenchMemoryToDisk(userID, m)
		})
		return true
	})
}

func stickyRememberSessionPlan(mem *stickyCodingWorkbenchMemory, userText string) {
	if mem == nil {
		return
	}
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return
	}
	// Keep the original overall goal; follow-up turns only refresh LastUserText.
	if strings.TrimSpace(mem.SessionPlan) == "" {
		mem.SessionPlan = truncateUserRequestForPrompt(userText, 800)
	}
}

// recordStickyLocalCodingTurn records one finished local workbench turn.
// outcome is the turn verdict derived from the plan's step results; when the
// caller has none, the executor result decides. A turn that produced neither
// records nothing, so an aborted dispatch cannot overwrite the last outcome.
func (h *IMMessageHandler) recordStickyLocalCodingTurn(userID, projectPath, userText string, result *CodingSubAgentResult, outcome string) {
	h.writeStickyLocalCodingTurn(userID, projectPath, userText, result, outcome, true)
}

// writeStickyLocalCodingTurn records the finished turn. rememberUser is false
// for a host-authored delivery in a shared task: the files and the outcome
// belong to this turn, and the user's own request stays the session goal.
// LastSummary is that request's previous deliverable. The next user turn
// treats it as this turn's input, so a host delivery must not replace it.
func (h *IMMessageHandler) writeStickyLocalCodingTurn(userID, projectPath, userText string, result *CodingSubAgentResult, outcome string, rememberUser bool) {
	if h == nil {
		return
	}
	if outcome == "" && result != nil && !codingLoopIterationExhausted(result.Error) {
		outcome = codingWorkbenchTurnOutcomeLocal(result.Status)
	}
	if result == nil && outcome == "" {
		return
	}
	// Persist: flushes mem-only step status updates from the turn.
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.Kind = "local"
		path := strings.TrimSpace(projectPath)
		if isLocalCodingIdentityOrSandbox(projectPathFromSessionOwnerID(userID), path) {
			if live := h.liveLocalCodingExecDir(userID, ""); live != "" {
				path = live
			} else {
				path = ""
			}
		}
		mem.ProjectPath = path
		if rememberUser {
			mem.LastUserText = strings.TrimSpace(userText)
			stickyRememberSessionPlan(mem, userText)
		}
		if result != nil {
			mem.TurnCount++
			if rememberUser {
				summary := stickyCodingCarrySummary(result.Summary, result.Error)
				if summary != "" {
					mem.LastSummary = compactSubAgentModelSummary(summary)
				}
			}
			mem.FilesModified = uniqueSortedSubAgentStrings(append(mem.FilesModified, result.FilesModified...))
			mem.FilesCreated = uniqueSortedSubAgentStrings(append(mem.FilesCreated, result.FilesCreated...))
			if len(mem.FilesModified) > 40 {
				mem.FilesModified = mem.FilesModified[len(mem.FilesModified)-40:]
			}
			if len(mem.FilesCreated) > 40 {
				mem.FilesCreated = mem.FilesCreated[len(mem.FilesCreated)-40:]
			}
		}
		setStickyCodingTurnOutcome(mem, outcome)
	})
}

// recordStickyRemoteCodingTurn records one finished remote workbench turn.
// outcome is the plan-derived verdict, for the same reason as the local twin.
func (h *IMMessageHandler) recordStickyRemoteCodingTurn(userID, userText string, result *RemoteCodingSubAgentResult, outcome string) {
	h.writeStickyRemoteCodingTurn(userID, userText, result, outcome, true)
}

func (h *IMMessageHandler) writeStickyRemoteCodingTurn(userID, userText string, result *RemoteCodingSubAgentResult, outcome string, rememberUser bool) {
	if h == nil {
		return
	}
	if outcome == "" && result != nil && !codingLoopIterationExhausted(result.Error) {
		outcome = codingWorkbenchTurnOutcomeRemote(result.Status)
	}
	if result == nil && outcome == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.Kind = "remote"
		if rememberUser {
			mem.LastUserText = strings.TrimSpace(userText)
			stickyRememberSessionPlan(mem, userText)
		}
		if result != nil {
			mem.TurnCount++
			if rememberUser {
				summary := stickyCodingCarrySummary(result.Summary, result.Error)
				// A cancel or recovery interrupt delivers nothing: keep the previous
				// summary instead of storing an internal "status=... iterations=..."
				// bookkeeping line the next prompt would quote as a delivery.
				if summary == "" && remoteCodingHostSuccess(result.Status) && !codingLoopIterationExhausted(result.Error) {
					summary = fmt.Sprintf("status=%s iterations=%d", result.Status, result.Iterations)
				}
				if summary != "" {
					mem.LastSummary = compactSubAgentModelSummary(summary)
				}
			}
			if len(result.FilesModified) > 0 {
				mem.FilesModified = uniqueSortedSubAgentStrings(append(mem.FilesModified, result.FilesModified...))
			}
			if len(result.FilesCreated) > 0 {
				mem.FilesCreated = uniqueSortedSubAgentStrings(append(mem.FilesCreated, result.FilesCreated...))
			}
			if len(mem.FilesModified) > 40 {
				mem.FilesModified = mem.FilesModified[len(mem.FilesModified)-40:]
			}
			if len(mem.FilesCreated) > 40 {
				mem.FilesCreated = mem.FilesCreated[len(mem.FilesCreated)-40:]
			}
		}
		setStickyCodingTurnOutcome(mem, outcome)
	})
}

// stickyCodingCarrySummary is the sentence the next round should read.
// An iteration-cap handoff is not a failure, so its stock error summary is
// not carried forward.
func stickyCodingCarrySummary(summary, errText string) string {
	summary = strings.TrimSpace(summary)
	if summary != "" && (codingAgentSummaryIsCancelFallback(summary) || codingAgentSummaryIsRecoveryFallback(summary)) {
		// A cancel token, stock stop line, or crash-recovery note is host
		// bookkeeping, never a delivery, with or without an error token
		// beside it.
		return ""
	}
	if codingLoopCancelToken(errText) || codingAgentSummaryIsRecoveryFallback(errText) {
		// A stopped turn delivered nothing: keep the previous summary instead
		// of carrying "cancelled" or the stock stop line into the next round.
		if summary == "" || codingCarryIsStockIterationHandoff(summary) {
			return ""
		}
		return summary
	}
	if !codingLoopIterationExhausted(errText) {
		if summary == "" {
			return strings.TrimSpace(errText)
		}
		return summary
	}
	if summary == "" || summary == strings.TrimSpace(errText) || codingCarryIsStockIterationHandoff(summary) {
		return ""
	}
	return summary
}

// codingCarryIsStockIterationHandoff is the one-line cap notice. A multi-step
// delivery can quote that notice in a later step and still hold earlier
// results; dropping the whole text would make the next turn rediscover them.
func codingCarryIsStockIterationHandoff(summary string) bool {
	summary = strings.TrimSpace(summary)
	if strings.Contains(summary, "\n") {
		return false
	}
	return codingAgentSummaryIsIterationFallback(summary)
}

// setStickyCodingTurnOutcome records the finished turn's terminal result. An
// empty outcome is not a verdict (skipped, waiting on children, aborted before
// dispatch): the last recorded one stays, so a skipped tail cannot flatter a
// failed turn.
func setStickyCodingTurnOutcome(mem *stickyCodingWorkbenchMemory, outcome string) {
	if mem == nil || outcome == "" {
		return
	}
	mem.LastOutcome = outcome
	mem.LastOutcomeAtUnix = time.Now().Unix()
}

// codingWorkbenchTurnOutcomeFromPlan decides the turn verdict from the plan
// report. A failed step fails the turn even when the executor's own status
// says success or the last step to finish passed: parallel waves run several
// steps at once, and the skipped tail of a broken plan is not a pass either.
// Failure also outranks cancellation, matching the header badge order, so a
// stop after a failed step cannot make the two surfaces disagree.
func codingWorkbenchTurnOutcomeFromPlan(executorOutcome string, failedSteps int, cancelled bool) string {
	if failedSteps > 0 {
		return "failed"
	}
	if cancelled {
		return "cancelled"
	}
	return executorOutcome
}

// codingWorkbenchTurnOutcomeLocal maps a local coding turn's executor status
// to the durable workflow-status word the task list already understands.
func codingWorkbenchTurnOutcomeLocal(status TaskExecStatus) string {
	switch status {
	case TaskExecPassed:
		return "completed"
	case TaskExecFailed:
		return "failed"
	case TaskExecInterrupted:
		return "interrupted"
	case TaskExecWaitingApproval:
		// Scope approval has not started the work. The task list already
		// understands paused as a stop that approval can resume.
		return "paused"
	default:
		return ""
	}
}

// codingWorkbenchTurnOutcomeRemote is the remote turn variant.
func codingWorkbenchTurnOutcomeRemote(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success":
		return "completed"
	case "failed":
		return "failed"
	case "cancelled", "canceled":
		return "cancelled"
	case "interrupted":
		return "interrupted"
	default:
		return ""
	}
}

// markStickyCodingSessionFullAccess enables session-scoped path full-access for
// a pure coding workbench (create-task local/remote). Safe to call repeatedly.
// Does not enable high-risk bash auto-allow.
// Dialog grants escalate out of explicit "request" so multi-turn applySticky
// honors the user's allow-full choice (request menu alone is not sticky trust).
func (h *IMMessageHandler) markStickyCodingSessionFullAccess(userID, kind, projectPath string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	current := h.getStickyCodingWorkbenchMemory(userID)
	mode := strings.ToLower(strings.TrimSpace(current.SessionPermissionMode))
	modeStable := mode != "" && !stickyCodingPermissionIsRequest(mode)
	kindSame := kind == "" || current.Kind == kind
	projectSame := strings.TrimSpace(projectPath) == "" || current.ProjectPath == strings.TrimSpace(projectPath)
	if current.SessionFullAccess && modeStable && kindSame && projectSame {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		if kind != "" {
			mem.Kind = kind
		}
		if p := strings.TrimSpace(projectPath); p != "" {
			mem.ProjectPath = p
		}
		mem.SessionFullAccess = true
		// Path trust from a dialog is stronger than menu "请求授权", but it
		// stays 工作区信任. Command 以后允许 must not flip the input to 完全控制.
		mode := strings.ToLower(strings.TrimSpace(mem.SessionPermissionMode))
		if stickyCodingPermissionIsRequest(mode) || mode == "" {
			mem.SessionPermissionMode = "workspace"
		}
	})
}

// markStickyCodingSessionHighRiskAccess enables session-scoped high-risk bash
// auto-allow for the current coding task tab. It does not change the input
// permission mode: 请求授权 and 工作区信任 stay as the user left them.
func (h *IMMessageHandler) markStickyCodingSessionHighRiskAccess(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || h.getStickyCodingWorkbenchMemory(userID).SessionHighRiskAccess {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.SessionHighRiskAccess = true
	})
}

// stickyCommandGrantForMode reports whether the 以后允许 flag stays on after an
// input-box change. 完全控制 sets it. 工作区信任 keeps an existing 以后允许,
// including a repeat workspace write, but does not need the flag: the mode
// itself skips shell prompts. 请求授权 and stepping down from 完全控制 drop it.
func stickyCommandGrantForMode(mode, prevMode string, alreadyGranted bool) bool {
	if mode == "full" {
		return true
	}
	prevMode = strings.ToLower(strings.TrimSpace(prevMode))
	return mode == "workspace" && alreadyGranted && prevMode != "full"
}

// stickyCodingMemoryForPermission reads the workbench the permission button
// writes. getStickyCodingWorkbenchMemory already folds a :task: turn onto that
// same record, so a mode change is visible on the next command.
func (h *IMMessageHandler) stickyCodingMemoryForPermission(userID string) stickyCodingWorkbenchMemory {
	if h == nil {
		return stickyCodingWorkbenchMemory{}
	}
	return h.getStickyCodingWorkbenchMemory(userID)
}

// taskCommandsAutoAllowed reports whether this task tab should run guarded
// shell commands without another prompt. 完全控制 and 工作区信任 never ask.
// 用户确认 asks, unless this tab already chose 以后允许.
func (h *IMMessageHandler) taskCommandsAutoAllowed(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	mem := h.stickyCodingMemoryForPermission(userID)
	if mem.SessionHighRiskAccess {
		return true
	}
	global := h.app != nil && h.app.isSubAgentFullAccessGranted()
	switch codingWorkbenchPermissionModeFromMemory(mem, global) {
	case "full", "workspace":
		return true
	default:
		return false
	}
}

// codingShellGrantPrompt tells the model the host will run a guarded shell
// command without a dialog. Empty when this turn still has to ask.
func codingShellGrantPrompt(handler *IMMessageHandler, owner string, highRisk, path bool) string {
	if !highRisk {
		return ""
	}
	mode := ""
	if handler != nil && strings.TrimSpace(owner) != "" {
		global := handler.app != nil && handler.app.isSubAgentFullAccessGranted()
		mode = handler.codingWorkbenchPermissionMode(owner, global)
	}
	if mode == "workspace" {
		return "\n当前权限：工作区信任。用户明确要求的项目内高危命令将由宿主自动放行，不会弹出确认；仍须调用工具发起该命令，不要只回复拒绝。\n"
	}
	if path {
		return "\n当前权限：完全控制。用户明确要求的项目内高危命令将由宿主自动放行；仍须调用工具发起该命令，不要只回复拒绝。\n"
	}
	return "\n当前任务已选择以后允许。本任务内高危命令将由宿主自动放行，不要再要求用户确认；仍须调用工具发起该命令。\n"
}

// setStickyCodingSessionPermissionMode records the user's input-box choice and
// applies sticky path/high-risk flags in one disk write.
// mode: "request" | "workspace" | "full"
func (h *IMMessageHandler) setStickyCodingSessionPermissionMode(userID, mode, kind, projectPath string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "request", "ask":
		mode = "request"
	case "workspace":
		mode = "workspace"
	case "full":
		mode = "full"
	default:
		return
	}
	wantPath := mode == "full" || mode == "workspace"
	nextProject := strings.TrimSpace(projectPath)
	current := h.getStickyCodingWorkbenchMemory(userID)
	risk := stickyCommandGrantForMode(mode, current.SessionPermissionMode, current.SessionHighRiskAccess)
	kindSame := kind == "" || current.Kind == kind
	projectSame := nextProject == "" || strings.TrimSpace(current.ProjectPath) == nextProject
	if current.SessionPermissionMode == mode &&
		current.SessionFullAccess == wantPath &&
		current.SessionHighRiskAccess == risk &&
		kindSame && projectSame {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		// Empty projectPath means "keep sticky ProjectPath" (permission UI must
		// not replace the execution workspace path with the task folder path).
		kindSame := kind == "" || mem.Kind == kind
		projectSame := nextProject == "" || strings.TrimSpace(mem.ProjectPath) == nextProject
		risk := stickyCommandGrantForMode(mode, mem.SessionPermissionMode, mem.SessionHighRiskAccess)
		if mem.SessionPermissionMode == mode &&
			mem.SessionFullAccess == wantPath &&
			mem.SessionHighRiskAccess == risk &&
			kindSame && projectSame {
			return
		}
		if kind != "" {
			mem.Kind = kind
		}
		if nextProject != "" {
			mem.ProjectPath = nextProject
		}
		mem.SessionPermissionMode = mode
		mem.SessionFullAccess = wantPath
		mem.SessionHighRiskAccess = risk
	})
}

// pinTaskPermissionMode pins an explicit permission tier on one dispatched
// task's owner without touching global config. Used when 布宝 workbench
// creates a task with an authorization choice; later workbench changes do not
// retroactively alter already-dispatched tasks.
func (h *IMMessageHandler) pinTaskPermissionMode(userID, mode string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "request", "ask":
		mode = "request"
	case "workspace":
		mode = "workspace"
	case "full":
		mode = "full"
	default:
		return
	}
	h.setStickyCodingSessionPermissionMode(userID, mode, "", "")
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.TaskPermissionPinned = true
	})
}

// clearStickyCodingSessionFullAccess drops session path full-access and
// session high-risk auto-allow (request-authorization posture).
func (h *IMMessageHandler) clearStickyCodingSessionFullAccess(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		if !mem.SessionFullAccess && !mem.SessionHighRiskAccess && mem.SessionPermissionMode == "" {
			return
		}
		mem.SessionFullAccess = false
		mem.SessionHighRiskAccess = false
		mem.SessionPermissionMode = "request"
		// Keep ApprovedDirs so explicit allow_dir grants remain.
	})
}

// setStickyCodingRequirementRestatement stores the host-owned paraphrase of
// the current user request so the GUI can show it before tools start.
func (h *IMMessageHandler) setStickyCodingRequirementRestatement(userID, restatement string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.RequirementRestatement = truncateRunesForSubAgent(strings.TrimSpace(restatement), 400)
	})
}

// noteStickyCodingRuntimeTask records the durable ledger parent whose read-only
// children the workbench subagent chip enumerates. Written at admission time
// with a debounced persist: the chip reads the in-memory map, and the sticky
// flush covers durability. The id stays an opaque ledger reference.
func (h *IMMessageHandler) noteStickyCodingRuntimeTask(userID, runtimeTaskID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	runtimeTaskID = strings.TrimSpace(runtimeTaskID)
	if userID == "" || runtimeTaskID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemoryOpts(userID, false, func(mem *stickyCodingWorkbenchMemory) {
		if mem.RuntimeTaskID == runtimeTaskID {
			return
		}
		mem.RuntimeTaskID = runtimeTaskID
	})
}

// setStickyCodingSessionPlan updates the durable multi-turn session plan/goal.
func (h *IMMessageHandler) setStickyCodingSessionPlan(userID, plan string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.SessionPlan = truncateRunesForSubAgent(strings.TrimSpace(plan), 800)
	})
}

// rememberStickyApprovedDir stores an allow_dir grant so multi-turn re-arms keep it.
func (h *IMMessageHandler) rememberStickyApprovedDir(userID, dir string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	dir = strings.TrimSpace(dir)
	if userID == "" || dir == "" {
		return
	}
	for _, existing := range h.getStickyCodingWorkbenchMemory(userID).ApprovedDirs {
		if strings.EqualFold(strings.TrimSpace(existing), dir) {
			return
		}
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.ApprovedDirs = uniqueSortedSubAgentStrings(append(mem.ApprovedDirs, dir))
		if len(mem.ApprovedDirs) > 32 {
			mem.ApprovedDirs = mem.ApprovedDirs[len(mem.ApprovedDirs)-32:]
		}
	})
}

// applyStickyCodingPermissions overlays session path trust, high-risk trust,
// and prior allow_dir grants onto a CodingSubAgent scope state.
func (h *IMMessageHandler) applyStickyCodingPermissions(userID string, sa *CodingSubAgent) {
	if h == nil || sa == nil || sa.scopeApproval == nil {
		return
	}
	mem := h.stickyCodingMemoryForPermission(userID)
	// Explicit "请求授权" ignores path-full sticky flags (menu posture).
	// High-risk dialog grants still stick so the user is not re-prompted for the
	// same class of bash after an allow-full high-risk decision.
	if stickyCodingPermissionIsRequest(mem.SessionPermissionMode) {
		for _, dir := range mem.ApprovedDirs {
			if strings.TrimSpace(dir) != "" {
				sa.scopeApproval.approveDir(dir)
			}
		}
		if mem.SessionHighRiskAccess {
			sa.scopeApproval.grantHighRiskFullAccess()
		}
		return
	}
	// Path trust and shell auto-allow. Workspace trust skips shell prompts
	// even when the 以后允许 flag is off.
	if mem.SessionFullAccess {
		sa.scopeApproval.grantFullAccess()
	}
	if mem.SessionHighRiskAccess || codingWorkbenchPermissionModeFromMemory(mem, false) == "workspace" {
		sa.scopeApproval.grantHighRiskFullAccess()
	}
	for _, dir := range mem.ApprovedDirs {
		if strings.TrimSpace(dir) != "" {
			sa.scopeApproval.approveDir(dir)
		}
	}
}

// bindStickyRemoteCodingContext stores remote SSH coordinates for reopen/re-arm.
// host/user/port are optional non-secret reconnect metadata (password never stored).
func (h *IMMessageHandler) bindStickyRemoteCodingContext(userID string, remoteCtx remoteCodingTemplateContext, host, user string, port int) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	sessionID := strings.TrimSpace(remoteCtx.SessionID)
	if userID == "" || sessionID == "" {
		return
	}
	workDir := strings.TrimSpace(remoteCtx.WorkDir)
	projectDir := strings.TrimSpace(remoteCtx.ProjectDir)
	if projectDir == "" {
		projectDir = workDir
	}
	host = strings.TrimSpace(host)
	user = strings.TrimSpace(user)
	if port <= 0 || port >= 65536 {
		port = 0
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		// Skip mutation when coordinates are already sticky (caller still writes once).
		vrepoID := strings.TrimSpace(remoteCtx.VRepoID)
		vrepoMappingID := strings.TrimSpace(remoteCtx.VRepoMappingID)
		if mem.Kind == "remote" &&
			mem.RemoteSessionID == sessionID &&
			mem.RemoteWorkDir == workDir &&
			mem.RemoteProjectDir == projectDir &&
			(host == "" || mem.RemoteHost == host) &&
			(user == "" || mem.RemoteUser == user) &&
			(port == 0 || mem.RemotePort == port) &&
			(vrepoID == "" || mem.VRepoID == vrepoID) &&
			(vrepoMappingID == "" || mem.VRepoMappingID == vrepoMappingID) {
			return
		}
		mem.Kind = "remote"
		mem.RemoteSessionID = sessionID
		mem.RemoteWorkDir = workDir
		mem.RemoteProjectDir = projectDir
		if host != "" {
			mem.RemoteHost = host
		}
		if user != "" {
			mem.RemoteUser = user
		}
		if port > 0 {
			mem.RemotePort = port
		}
		if vrepoID != "" {
			mem.VRepoID = vrepoID
		}
		if vrepoMappingID != "" {
			mem.VRepoMappingID = vrepoMappingID
		}
	})
}

// bindStickyVirtualRepositoryMapping records which virtual repository and
// machine mapping launched this coding session so variable mappings are
// dynamically resolved across turns and restarts.
func (h *IMMessageHandler) bindStickyVirtualRepositoryMapping(userID, vrepoID, mappingID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	vrepoID = strings.TrimSpace(vrepoID)
	mappingID = strings.TrimSpace(mappingID)
	if userID == "" || vrepoID == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.VRepoID = vrepoID
		mem.VRepoMappingID = mappingID
	})
}

func (h *IMMessageHandler) resolveStickyVirtualRepositoryEnvVars(userID, vrepoID, mappingID string) []VirtualRepositoryEnvVar {
	if h == nil || h.app == nil {
		return nil
	}
	vrepoID = strings.TrimSpace(vrepoID)
	mappingID = strings.TrimSpace(mappingID)
	if vrepoID == "" && strings.TrimSpace(userID) != "" {
		mem := h.getStickyCodingWorkbenchMemory(userID)
		vrepoID = strings.TrimSpace(mem.VRepoID)
		if mappingID == "" {
			mappingID = strings.TrimSpace(mem.VRepoMappingID)
		}
	}
	// Fallback to the durable task record tags when sticky memory was cleared
	// or a task was reopened directly from the task list after restart.
	if vrepoID == "" && strings.TrimSpace(userID) != "" && h.app.memoryStore != nil {
		if projectPath := normalizeProjectSessionPath(projectPathFromSessionOwnerID(userID)); projectPath != "" {
			if pi := h.app.memoryStore.ProjectIndex(); pi != nil {
				if rec := pi.Get(projectPath); rec != nil {
					tagRepoID, tagMappingID := parseVirtualRepositoryTaskMetaTags(rec.Tags)
					if tagRepoID != "" {
						vrepoID = tagRepoID
						if mappingID == "" {
							mappingID = tagMappingID
						}
					}
				}
			}
		}
	}
	if vrepoID == "" {
		return nil
	}
	return h.app.resolveVirtualRepositoryTaskEnvVars(vrepoID, mappingID)
}

// resolveRemoteSessionVirtualRepositoryEnvVars looks up the virtual repository
// variable mappings bound to an active remote SSH session so standalone remote
// verification gates (such as step verify and /bg verify) inherit the same env.
func (h *IMMessageHandler) resolveRemoteSessionVirtualRepositoryEnvVars(sessionID string) map[string]string {
	if h == nil || h.app == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	var resolved []VirtualRepositoryEnvVar
	h.stickyCodingWorkbenchMemory.Range(func(key, value any) bool {
		mem, ok := value.(stickyCodingWorkbenchMemory)
		if !ok || !strings.EqualFold(mem.Kind, "remote") || strings.TrimSpace(mem.RemoteSessionID) != sessionID {
			return true
		}
		userID, _ := key.(string)
		resolved = h.resolveStickyVirtualRepositoryEnvVars(userID, mem.VRepoID, mem.VRepoMappingID)
		return false
	})
	if len(resolved) == 0 {
		h.pendingTemplateRemoteCoding.Range(func(key, value any) bool {
			rc, ok := value.(remoteCodingTemplateContext)
			if !ok || strings.TrimSpace(rc.SessionID) != sessionID {
				return true
			}
			userID, _ := key.(string)
			resolved = h.resolveStickyVirtualRepositoryEnvVars(userID, rc.VRepoID, rc.VRepoMappingID)
			return false
		})
	}
	return virtualRepositoryEnvVarsToMap(resolved)
}

// codingWorkbenchPermissionMode returns the effective pure-coding permission tier.
// "full" is only the input-box 完全控制 choice or the global switch.
// Path trust stays "workspace". Command 以后允许 does not change this tier.
// "request" keeps prompts until the user allows a command for this task.
func (h *IMMessageHandler) codingWorkbenchPermissionMode(userID string, globalFullAccess bool) string {
	return codingWorkbenchPermissionModeFromMemory(h.stickyCodingMemoryForPermission(userID), globalFullAccess)
}

func codingWorkbenchPermissionModeFromMemory(mem stickyCodingWorkbenchMemory, globalFullAccess bool) string {
	// Explicit "request" wins over global so the user can force prompts on a pure
	// coding tab even when global full-access is enabled elsewhere.
	mode := strings.ToLower(strings.TrimSpace(mem.SessionPermissionMode))
	if mode == "request" || mode == "ask" {
		return "request"
	}
	if globalFullAccess || mode == "full" {
		return "full"
	}
	if mode == "workspace" || mem.SessionFullAccess {
		return "workspace"
	}
	return "request"
}

// stickyCodingEffectiveFullAccess is true when pure-coding should skip
// interactive confirmation (input-box "完全控制" / full mode): path scope,
// high-risk commands, and human-call shapes.
func (h *IMMessageHandler) stickyCodingEffectiveFullAccess(userID string, globalFullAccess bool) bool {
	return h.codingWorkbenchPermissionMode(userID, globalFullAccess) == "full"
}

// pinnedTaskFullAccess resolves the tier 布宝 workbench pinned on one task at
// dispatch. Unlike a pure-coding tab, an explicit workspace/request pin narrows
// the global full-access switch instead of being overridden by it; only a
// missing pin falls back to the global setting.
func (h *IMMessageHandler) pinnedTaskFullAccess(userID string, globalFullAccess bool) bool {
	switch strings.ToLower(strings.TrimSpace(h.stickyCodingMemoryForPermission(userID).SessionPermissionMode)) {
	case "full":
		return true
	case "request", "ask", "workspace":
		return false
	default:
		return globalFullAccess
	}
}

// codingTaskFullControlGranted reports whether this task tab is in 完全控制
// (input-box choice or the global switch). An empty owner has no tab to read,
// so callers keep today's prompts. The commit gate still honors a stored deny.
func codingTaskFullControlGranted(handler *IMMessageHandler, ownerID string) bool {
	if handler == nil {
		return false
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return false
	}
	global := handler.app != nil && handler.app.isSubAgentFullAccessGranted()
	return handler.stickyCodingEffectiveFullAccess(ownerID, global)
}

func stickyCodingPermissionIsRequest(mode string) bool {
	mode = strings.ToLower(strings.TrimSpace(mode))
	return mode == "request" || mode == "ask"
}

// applyStickyRemoteCodingPermissions overlays sticky path trust, high-risk
// trust, and allow_dir grants onto a remote approval state.
func (h *IMMessageHandler) applyStickyRemoteCodingPermissions(userID string, state *remoteHighRiskApprovalState) {
	if h == nil || state == nil {
		return
	}
	mem := h.stickyCodingMemoryForPermission(userID)
	if stickyCodingPermissionIsRequest(mem.SessionPermissionMode) {
		for _, dir := range mem.ApprovedDirs {
			if strings.TrimSpace(dir) != "" {
				state.approveDir(dir)
			}
		}
		if mem.SessionHighRiskAccess {
			state.grantHighRiskFullAccess()
		}
		return
	}
	if mem.SessionFullAccess {
		state.grantPathFullAccess()
	}
	if mem.SessionHighRiskAccess || codingWorkbenchPermissionModeFromMemory(mem, false) == "workspace" {
		state.grantHighRiskFullAccess()
	}
	for _, dir := range mem.ApprovedDirs {
		if strings.TrimSpace(dir) != "" {
			state.approveDir(dir)
		}
	}
}

// syncStickyCodingFullAccessFromGlobal copies global full-access into sticky
// path+high-risk flags so pure coding runtimes and UI stay aligned.
// Does not override an explicit session "request" choice.
func (h *IMMessageHandler) syncStickyCodingFullAccessFromGlobal(userID, kind, projectPath string, globalFullAccess bool) {
	if h == nil || !globalFullAccess {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	mode := strings.ToLower(strings.TrimSpace(mem.SessionPermissionMode))
	if mode == "request" || mode == "ask" {
		return
	}
	// Skip disk write when sticky already reflects full control.
	needPath := !mem.SessionFullAccess
	needRisk := !mem.SessionHighRiskAccess
	needMode := mode != "full"
	needKind := kind != "" && mem.Kind != kind
	needProject := projectPath != "" && strings.TrimSpace(mem.ProjectPath) == ""
	if !needPath && !needRisk && !needMode && !needKind && !needProject {
		return
	}
	h.setStickyCodingSessionPermissionMode(userID, "full", kind, projectPath)
}

// ensureLoopCtxUserID binds the pure-coding session owner onto loopCtx so
// sticky permission lookups (full/workspace/request) resolve correctly.
func ensureLoopCtxUserID(loopCtx *LoopContext, userID string) {
	if loopCtx == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	cur := strings.TrimSpace(loopCtx.UserID)
	if cur == "" {
		loopCtx.UserID = userID
		return
	}
	// Upgrade bare desktop-user → desktop-user:<taskPath> so code-preview
	// routing (projectPathFromSessionOwnerID) can resolve the managed tab path.
	// Never downgrade or overwrite a different project owner.
	if cur == desktopUserID && userID != desktopUserID && strings.HasPrefix(userID, desktopUserID+":") {
		loopCtx.UserID = userID
	}
}

type openCodingRow int

const (
	openCodingRowUnseen openCodingRow = iota
	openCodingRowOrdinary
	openCodingRowWorkbench
)

// classifyOpenCodingRow reads the already-open project index. Unseen means
// there is no project path, the store is not open, or the row has not
// flushed. That is not an ordinary chat row.
func (h *IMMessageHandler) classifyOpenCodingRow(userID string) openCodingRow {
	if h == nil || h.app == nil {
		return openCodingRowUnseen
	}
	projectPath := projectPathFromSessionOwnerID(userID)
	if projectPath == "" {
		return openCodingRowUnseen
	}
	mode, found := h.app.lookupProjectCodingMode(projectPath)
	if !found {
		return openCodingRowUnseen
	}
	if mode == taskCodingDevTag || mode == taskRemoteCodingDevTag {
		return openCodingRowWorkbench
	}
	return openCodingRowOrdinary
}

// clearOrdinaryCodingResidue drops a coding template or sticky binding on a
// row already classified as ordinary. A blank sticky record is left untouched
// so a chat message does not stat and delete a missing workbench file.
// It reports whether an arm was dropped.
func (h *IMMessageHandler) clearOrdinaryCodingResidue(userID string) bool {
	if h == nil {
		return false
	}
	if !h.hasPendingTemplateSubAgentExecution(userID) && !codingStickyHasResidue(h.getStickyCodingWorkbenchMemory(userID)) {
		return false
	}
	h.clearStickyCodingEnvironment(userID)
	return true
}

// codingStickyHasResidue is true when sticky memory still carries a coding
// binding. An ordinary row must not keep that file; a blank record does not
// need a disk delete.
func codingStickyHasResidue(mem stickyCodingWorkbenchMemory) bool {
	if strings.TrimSpace(mem.Kind) != "" || strings.TrimSpace(mem.ProjectPath) != "" {
		return true
	}
	if strings.TrimSpace(mem.RemoteSessionID) != "" || strings.TrimSpace(mem.RemoteHost) != "" || strings.TrimSpace(mem.RemoteUser) != "" {
		return true
	}
	if strings.TrimSpace(mem.RemoteWorkDir) != "" || strings.TrimSpace(mem.RemoteProjectDir) != "" || mem.RemotePort > 0 {
		return true
	}
	return len(mem.WorktreeConflicts) > 0 || mem.UpdatedAtUnix != 0
}

// codingWorkbenchSurvivesConversationBoundary reports whether the project
// execution environment outlives a chat boundary. The project row is
// authoritative when it is already visible. Before that flush, an armed
// template (or sticky kind) on the project owner is the workbench Prepare
// just created. A non-project chat, and an ordinary row with a leftover
// coding arm, do not survive.
func (h *IMMessageHandler) codingWorkbenchSurvivesConversationBoundary(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	// The document row is the programming tab's. An expert /new follows only
	// an arm stored on the expert session, so a shared folder cannot keep or
	// drop the coding tab's 完全控制.
	if expertIDFromUserID(userID) != "" {
		if h.hasPendingTemplateSubAgentExecution(userID) {
			return true
		}
		kind := strings.TrimSpace(h.getStickyCodingWorkbenchMemory(userID).Kind)
		return kind == "local" || kind == "remote"
	}
	projectPath := projectPathFromSessionOwnerID(userID)
	if projectPath == "" {
		return false
	}
	switch h.classifyOpenCodingRow(userID) {
	case openCodingRowOrdinary:
		return false
	case openCodingRowWorkbench:
		return true
	}
	if h.hasPendingTemplateSubAgentExecution(userID) {
		return true
	}
	kind := strings.TrimSpace(h.getStickyCodingWorkbenchMemory(userID).Kind)
	return kind == "local" || kind == "remote"
}

// isPureCodingWorkbenchSession reports whether this owner has an armed or
// sticky pure coding (local/remote) workbench session.
func (h *IMMessageHandler) isPureCodingWorkbenchSession(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	if h.hasPendingTemplateSubAgentExecution(userID) {
		return true
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	kind := strings.TrimSpace(mem.Kind)
	if kind == "local" || kind == "remote" {
		return true
	}
	// The document directory's coding_dev tag belongs to the programming
	// tab. An expert chat with no arm of its own is not that tab, and its
	// shell gate must not read an empty 请求授权 record in its place.
	if expertIDFromUserID(userID) != "" {
		return false
	}
	// coding_dev / remote_coding_dev tabs must stay on the workbench even
	// when pending and sticky Kind were both dropped (restart, race).
	// Otherwise handleIMMessage emits chat [Status] before re-arm.
	if h.app != nil {
		if projectPath := projectPathFromSessionOwnerID(userID); projectPath != "" && h.app.projectPathIsCodingWorkbench(projectPath) {
			return true
		}
	}
	return false
}

// syncCodingWorkbenchSessionPlanFromGoal mirrors a /goal objective into the
// pure-coding SessionPlan so the multi-turn banner stays aligned.
func (h *IMMessageHandler) syncCodingWorkbenchSessionPlanFromGoal(userID, objective string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	objective = strings.TrimSpace(objective)
	if userID == "" || objective == "" {
		return
	}
	if !h.isPureCodingWorkbenchSession(userID) {
		return
	}
	plan := objective
	if g := h.getGoalStore().Get(userID); g != nil {
		if formatted := formatGoalSessionPlan(g); formatted != "" {
			plan = formatted
		}
	}
	h.setStickyCodingSessionPlan(userID, plan)
}

func formatGoalSessionPlan(g *goal.Goal) string {
	if g == nil {
		return ""
	}
	var b strings.Builder
	if understanding := strings.TrimSpace(g.Understanding); understanding != "" {
		b.WriteString(understanding)
		b.WriteString("\n")
	}
	for _, step := range g.Steps {
		title := strings.TrimSpace(step.Title)
		if title == "" {
			continue
		}
		index := step.Index
		if index <= 0 {
			index = 1
		}
		fmt.Fprintf(&b, "%d. %s\n", index, title)
	}
	return strings.TrimSpace(b.String())
}

// ensurePureCodingArmedForIncomingMessage re-arms CodingSubAgent routing before
// an ordinary message is classified. Sticky Kind covers restart/race; the
// project coding_dev tag covers tabs that never wrote sticky memory. Without
// this, a 编程 workbench follow-up falls into the shared chat loop and can
// HostReject as "capability catalog uncovered".
func (h *IMMessageHandler) ensurePureCodingArmedForIncomingMessage(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	// An expert message names a document, not the coding tab. An ordinary
	// document row used to clear that expert's 完全控制 before the next
	// shell command. A coding_dev row rewrote the programming agent's
	// workbench through the same directory.
	if expertID := expertIDFromUserID(userID); expertID != "" {
		// The plugin-author expert codes in its own session. A non-empty work
		// root outside the task sandbox arms that user id. Other experts stay
		// chat and do not inherit the directory's coding tag.
		if expertID == builtinPluginAuthorExpertID {
			if dir := strings.TrimSpace(h.liveLocalCodingExecDir(userID, "")); dir != "" {
				h.rearmStickyLocalCodingEnvironment(userID, dir)
			}
		}
		if !h.hasPendingTemplateSubAgentExecution(userID) {
			h.ensurePureCodingArmedForGoalContinuation(userID)
		}
		return
	}
	// A visible ordinary row is not a coding workbench. Drop a leftover arm
	// and return. EnsureCodingWorkbenchArmed would only clear that same arm,
	// after opening the hub client and rewriting sticky memory.
	if h.classifyOpenCodingRow(userID) == openCodingRowOrdinary {
		h.clearOrdinaryCodingResidue(userID)
		return
	}
	// Arm from the project index before the sticky shortcut. The shortcut
	// treats an unbound working directory as the desktop default and then
	// sets pending, so the index arm never ran. A restarted goal turn is
	// one of these cold messages: the open-task call has not armed it yet.
	if !h.hasPendingTemplateSubAgentExecution(userID) && h.app != nil {
		if projectPath := projectPathFromSessionOwnerID(userID); projectPath != "" {
			st, err := h.app.EnsureCodingWorkbenchArmed(projectPath)
			if err != nil {
				log.Printf("[coding-env] incoming re-arm failed user=%s project=%s err=%v", userID, projectPath, err)
			} else if st.Armed || h.hasPendingTemplateSubAgentExecution(userID) {
				log.Printf("[coding-env] incoming re-arm user=%s project=%s armed=%v kind=%s", userID, projectPath, st.Armed, st.Kind)
				return
			}
		}
	}
	if h.hasPendingTemplateSubAgentExecution(userID) {
		return
	}
	h.ensurePureCodingArmedForGoalContinuation(userID)
}

// ensurePureCodingArmedForGoalContinuation re-arms sticky local/remote pending
// routing when sticky memory still classifies the session as pure coding but
// in-memory pending flags were dropped (restart, cold path, race). Remote with
// a dead SSH session is left unarmed (NeedsReconnect path still applies).
func (h *IMMessageHandler) ensurePureCodingArmedForGoalContinuation(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || h.hasPendingTemplateSubAgentExecution(userID) {
		return
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	switch strings.TrimSpace(mem.Kind) {
	case "local":
		execDir := h.liveLocalCodingExecDir(userID, mem.ProjectPath)
		if execDir != "" {
			h.rearmStickyLocalCodingEnvironment(userID, execDir)
		}
	case "remote":
		// Only re-arm when the SSH session is still alive. rearmRemoteCodingEngine
		// reads the same sticky coordinates and refuses a dead session, so a
		// dropped engine comes back without asking the user to reconnect.
		h.rearmRemoteCodingEngine(userID)
	}
}
