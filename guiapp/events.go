package guiapp

// Wails event name constants.
//
// These constants define the event names used for communication between
// the Go backend and the TypeScript frontend via Wails EventsEmit/EventsOn.
//
// IMPORTANT: When adding or renaming events, update the corresponding
// frontend constants in:
//   guiapp/frontend/src/constants/events.ts
//
// This file exists to prevent event name mismatches (the root cause of #98:
// backend emitted "task-list-changed" but frontend listened for
// "project-index:changed"). Using constants makes mismatches a compile-time
// error (unused constant) rather than a silent runtime bug.

const (
	// EventProjectIndexChanged is emitted when the ProjectIndex is updated.
	// Frontend listener: App.tsx useEffect -> refreshTasks().
	EventProjectIndexChanged = "project-index:changed"

	// EventCloudWorkspaceSharePassword asks the UI for a share-link password.
	// Payload: {url: string}.
	EventCloudWorkspaceSharePassword = "cloud-workspace-share:password"

	// EventTokenBankCredit opens Token Bank with a gift code to claim.
	// Payload: {code: string}.
	EventTokenBankCredit = "token-bank-credit"

	// EventShowConfirm asks the desktop UI to present a CustomDialog confirm.
	// Payload: {id, title, message, confirmText?, cancelText?, confirmVariant?}.
	// The frontend resolves it with App.ResolveFrontendConfirm.
	EventShowConfirm = "show-confirm"

	// EventTasksChanged is a companion event to EventProjectIndexChanged,
	// emitted together for backward compatibility with components that only
	// listen to one of the two.
	// Frontend listener: App.tsx useEffect -> refreshTasks().
	EventTasksChanged = "tasks:changed"

	// EventProjectTaskClosed is emitted when a task is removed or archived and
	// any matching isolated project tab should be closed.
	EventProjectTaskClosed = "project-task:closed"

	// EventProjectTaskDeleted is emitted before EventProjectTaskClosed when a
	// task is permanently removed. Consumers use it to discard local caches
	// without sending a CloseProjectTabSession write back to the backend.
	EventProjectTaskDeleted = "project-task:deleted"

	// EventProjectTaskRenamed is emitted after a task display name changes.
	// Payload contains project_path and name so open project tabs can update
	// without waiting for a full task-index reload.
	EventProjectTaskRenamed = "project-task:renamed"

	// EventProjectTaskHistoryUpdated is emitted when a task's durable
	// transcript was replaced from outside its tab (a task moved to a cloud
	// workspace or back to local). Payload is the project path. Open tabs
	// showing no history re-hydrate; a non-empty conversation is never
	// overwritten.
	EventProjectTaskHistoryUpdated = "project-task:history-updated"

	// EventExpertTaskDeleted is emitted with the expert id when a durable
	// expert task is permanently removed. Expert conversation state is keyed
	// by expert id (not the task workspace path), so the frontend needs this
	// signal to drop orphaned tab/history caches.
	EventExpertTaskDeleted = "expert-task:deleted"

	// EventExpertTaskRetired is emitted with the expert id when the task that
	// owned the shared expert session was removed, archived or hidden and the
	// session was handed to another task of the same expert. The frontend must
	// drop the open tab and its local caches, but must NOT clear the backend
	// session file or memory: the promoted conversation now lives there.
	EventExpertTaskRetired = "expert-task:retired"

	// EventExpertsChanged is a pure signal (no payload) emitted after any
	// expert-list mutation: local expert save/delete, expert market
	// install/uninstall, and managed industry expert install. Frontend
	// listeners re-fetch their expert lists instead of diffing payloads.
	// Frontend listener: AIAssistantPanel.tsx wizard-bar expert loader.
	EventExpertsChanged = "experts:changed"

	// EventAppUpdateAvailable is emitted when the background update checker
	// (startup delay + periodic re-check) finds a newer application release.
	EventAppUpdateAvailable = "app-update-available"

	// EventAppUpdateDownloaded is emitted when a silent background download is
	// ready. Installation still requires an explicit user choice.
	EventAppUpdateDownloaded = "app-update-downloaded"

	// Skill evolution / self-repair events (EvolutionPipeline + SkillRunner).
	// Values must match corelib/skill/events.go and guiapp/frontend/src/constants/events.ts.
	EventSkillUsageUpdated            = "skill:usage_updated"
	EventSkillRepaired                = "skill:repaired"
	EventSkillRepairDisabled          = "skill:repair_disabled"
	EventSkillOptimized               = "skill:optimized"
	EventSkillAutoDiscovered          = "skill:auto_discovered"
	EventSkillExecutionFailed         = "skill:execution_failed"
	EventSkillRepairDraftReady        = "skill:repair_draft_ready"
	EventSkillIndexRefreshed          = "skill:index_refreshed"
	EventSkillEvolutionQueueFull      = "skill:evolution_queue_full"
	EventSkillEvolutionCancelled      = "skill:evolution_cancelled"
	EventSkillEvolutionTimedOut       = "skill:evolution_timed_out"
	EventSkillEvolutionRolledBack     = "skill:evolution_rolled_back"
	EventSkillCompensationRecovered   = "skill:compensation_recovered"
	EventSkillCompensationNeedsReview = "skill:compensation_needs_review"
	EventSkillCompensationManualRetry = "skill:compensation_manual_retry"
	EventSkillCompensationManualClear = "skill:compensation_manual_clear"

	// Computer Use operator preview (local OmniParser loop; not multimodal screenshots).
	EventComputerUseObserve = "computer-use:observe"
	EventComputerUseAction  = "computer-use:action"
	// Operator control (pause/resume/stop/reset) status broadcast.
	EventComputerUseControl = "computer-use:control"
	// Background warmup / self-check finished.
	EventComputerUseWarmup = "computer-use:warmup"
	// Observe/action pipeline error with operator guidance (permissions, display, …).
	EventComputerUseError = "computer-use:error"
	// Log lifecycle (prune / delete / batch-delete) for settings + operator refresh.
	EventComputerUseLogs = "computer-use:logs"

	// EventSurveyUpdated is emitted after an IM survey response is submitted
	// (or other survey mutations that should refresh the Utilities results UI).
	// Payload: map with survey_id (string) and optional event (string).
	EventSurveyUpdated = "survey-updated"

	// EventDesktopStageClosed means the user closed the native desktop-stage
	// window itself. Programmatic CloseDesktopStageWindow calls do not emit it.
	EventDesktopStageClosed = "desktop-stage:closed"

	// EventAndroidQRScan asks the desktop UI to open the Android scan popup.
	// Payload: {id, bot_id, reason, direction}. direction is to_android
	// (screenshot box or this computer's camera) or to_gui (show the bot screen).
	EventAndroidQRScan = "android-qr-scan"

	// EventBubaoTaskStatus reports a task the steward is watching reaching a
	// state worth telling the user about: completed, failed, stalled,
	// waiting for a confirmation, or cancelled.
	// Payload: {project_path, name, reason, mcp_status, text, run_id, finished_at}.
	// The backend watcher emits it independently of the workbench window, so
	// a task that finishes while the workbench is closed is still reported.
	EventBubaoTaskStatus = "bubao:task-status"

	// EventBubaoQueueUpdate reports a queued task (P2-1) being promoted to a
	// real task (synthetic path -> real path) or cancelled/failed while it
	// waits. Payload: {queue_id, project_path, name, status, ...}.
	EventBubaoQueueUpdate = "bubao:queue-update"

	// EventBubaoProfileBriefing carries the card 布宝 made at startup: the
	// read of the operator's projects and the things it proposes out of it.
	// The backend posts it whether or not the workbench is open, so a card
	// that arrives while the cover is closed still waits for the operator.
	// Payload: a BubaoProfileBriefing (key, profile, greeting, suggestions).
	EventBubaoProfileBriefing = "bubao:profile-briefing"
)
