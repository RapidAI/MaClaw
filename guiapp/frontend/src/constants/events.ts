/**
 * Wails event name constants.
 *
 * These constants define the event names used for communication between
 * the Go backend and the TypeScript frontend via Wails EventsEmit/EventsOn.
 *
 * IMPORTANT: When adding or renaming events, update the corresponding
 * backend constants in:
 *   guiapp/events.go
 *
 * This file exists to prevent event name mismatches (the root cause of #98:
 * backend emitted "task-list-changed" but frontend listened for
 * "project-index:changed"). Using constants makes mismatches visible in
 * code review rather than silent runtime bugs.
 */

/** Emitted when ProjectIndex is updated (new project or activity change). */
export const EVENT_PROJECT_INDEX_CHANGED = "project-index:changed";

/** Backend needs a share-link password before joining a cloud workspace. Payload: {url:string}. */
export const EVENT_CLOUD_WORKSPACE_SHARE_PASSWORD = "cloud-workspace-share:password";

/** A maclaw://credit/<code> launch. Payload: {code:string}. */
export const EVENT_TOKEN_BANK_CREDIT = "token-bank-credit";

/** Backend asks the desktop UI to present a custom confirm dialog. */
export const EVENT_SHOW_CONFIRM = "show-confirm";

/** Android bot asked the desktop to scan a QR. Payload: {id, bot_id, reason, direction}. */
export const EVENT_ANDROID_QR_SCAN = "android-qr-scan";

/** Companion event emitted together with EVENT_PROJECT_INDEX_CHANGED. */
export const EVENT_TASKS_CHANGED = "tasks:changed";

/** Emitted when a task is removed/archived and matching project tabs should close. */
export const EVENT_PROJECT_TASK_CLOSED = "project-task:closed";

/**
 * Focus-only activation request for an already-open task tab.
 * Payload: { projectPath?: string; cloudWorkspaceId?: string; expertId?: string }.
 * Unlike a restore launch this never replays recovery or re-hydrates transcripts.
 */
export const EVENT_PROJECT_TASK_ACTIVATE = "project-task:activate";

/** Emitted before task-close when the task was permanently deleted. */
export const EVENT_PROJECT_TASK_DELETED = "project-task:deleted";

/**
 * Emitted when a task's durable transcript was replaced from outside its tab
 * (currently: a task moved to a cloud workspace or back to local). Payload is
 * the project path string. A blank open tab reloads the history; a tab that
 * already shows turns keeps them.
 */
export const EVENT_PROJECT_TASK_HISTORY_UPDATED = "project-task:history-updated";

/** Emitted after a task display name changes; matching open project tabs update immediately. */
export const EVENT_PROJECT_TASK_RENAMED = "project-task:renamed";

/**
 * Emitted when an AI-expert durable task is permanently deleted.
 * Payload is the expert id string. Frontend uses it to drop expert tab
 * history caches that are keyed by expert id rather than project path.
 */
export const EVENT_EXPERT_TASK_DELETED = "expert-task:deleted";

/**
 * Emitted when the task that owned the shared expert session was removed,
 * archived or hidden and the session was handed to another task of the same
 * expert. Payload is the expert id string. Unlike the deleted event, the
 * backend session file now holds the promoted conversation, so callers must
 * drop the tab and local caches without clearing that session.
 */
export const EVENT_EXPERT_TASK_RETIRED = "expert-task:retired";

/**
 * Pure signal (no payload) emitted after any expert-list mutation: local
 * expert save/delete, expert market install/uninstall, and managed industry
 * expert install. Frontend listeners re-fetch their expert lists.
 */
export const EVENT_EXPERTS_CHANGED = "experts:changed";

/**
 * Window event fired after an Expert Market install returns a local expert.
 * Detail is `{ expert }` (an ExpertDefinition). Open expert lists insert it
 * immediately; `experts:changed` remains the signal to reconcile with ListExperts.
 */
export const EVENT_EXPERT_INSTALLED = "maclaw:expert-installed";

/** Emitted when the background update checker (startup delay + periodic re-check) finds a newer application release. */
export const EVENT_APP_UPDATE_AVAILABLE = "app-update-available";

/** Emitted when a silent background download is ready for the user's install decision. */
export const EVENT_APP_UPDATE_DOWNLOADED = "app-update-downloaded";

/** Skill usage stats updated after a run. */
export const EVENT_SKILL_USAGE_UPDATED = "skill:usage_updated";

/** Skill self-repair completed (steps updated or disabled). */
export const EVENT_SKILL_REPAIRED = "skill:repaired";

/** Skill auto-disabled after repeated self-repair failures. */
export const EVENT_SKILL_REPAIR_DISABLED = "skill:repair_disabled";

/** Skill optimizer applied bounded edits. */
export const EVENT_SKILL_OPTIMIZED = "skill:optimized";

/** Nudge promoter created a new auto-discovered skill. */
export const EVENT_SKILL_AUTO_DISCOVERED = "skill:auto_discovered";

/** Skill execution failed (evolution pipeline observation). */
export const EVENT_SKILL_EXECUTION_FAILED = "skill:execution_failed";

/** Skill indexes refreshed after mutation (repair/install). */
export const EVENT_SKILL_INDEX_REFRESHED = "skill:index_refreshed";

/** File-backed skill repair draft generated (or rejected) and pending human review. */
export const EVENT_SKILL_REPAIR_DRAFT_READY = "skill:repair_draft_ready";

/** Evolution pipeline queue reached capacity and dropped incoming work. */
export const EVENT_SKILL_EVOLUTION_QUEUE_FULL = "skill:evolution_queue_full";

/** Evolution worker cancelled by operator or shutdown. */
export const EVENT_SKILL_EVOLUTION_CANCELLED = "skill:evolution_cancelled";

/** Evolution worker exceeded its deadline. */
export const EVENT_SKILL_EVOLUTION_TIMED_OUT = "skill:evolution_timed_out";

/** Evolution definition/config commit rolled back or needs compensation. */
export const EVENT_SKILL_EVOLUTION_ROLLED_BACK = "skill:evolution_rolled_back";

/** Durable compensation record automatically recovered. */
export const EVENT_SKILL_COMPENSATION_RECOVERED = "skill:compensation_recovered";

/** Durable compensation record requires manual operator review. */
export const EVENT_SKILL_COMPENSATION_NEEDS_REVIEW = "skill:compensation_needs_review";

/** Explicit operator action on a durable compensation record. */
export const EVENT_SKILL_COMPENSATION_MANUAL_RETRY = "skill:compensation_manual_retry";

/** Explicit operator clear after committed cleanup verification. */
export const EVENT_SKILL_COMPENSATION_MANUAL_CLEAR = "skill:compensation_manual_clear";

/** Computer Use local observe (SoM text + element summary for operator UI). */
export const EVENT_COMPUTER_USE_OBSERVE = "computer-use:observe";

/** Computer Use action audit (click/type/key/…). */
export const EVENT_COMPUTER_USE_ACTION = "computer-use:action";

/** Computer Use operator control state (pause/resume/stop). */
export const EVENT_COMPUTER_USE_CONTROL = "computer-use:control";

/** Computer Use background warmup / self-check finished. */
export const EVENT_COMPUTER_USE_WARMUP = "computer-use:warmup";

/** Computer Use observe/pipeline error with operator guidance. */
export const EVENT_COMPUTER_USE_ERROR = "computer-use:error";
/** Log lifecycle: prune / delete / batch-delete (refresh file lists). */
export const EVENT_COMPUTER_USE_LOGS = "computer-use:logs";

/** Survey list/results should refresh after IM submit (or local mutation). Payload: { survey_id, event? }. */
export const EVENT_SURVEY_UPDATED = "survey-updated";

/** App config patched/saved (backend EventsEmit after PatchConfigFields). */
export const EVENT_CONFIG_CHANGED = "config-changed";

/** Alternate config broadcast used by some trays/legacy paths. */
export const EVENT_CONFIG_UPDATED = "config-updated";

/** Same-window optimistic config patch (CustomEvent on window). */
export const EVENT_MACLAW_CONFIG_CHANGED = "maclaw-config-changed";

/**
 * Same-window request to open/create a pure coding task
 * (local coding_dev or remote remote_coding_dev).
 * Dispatched from AI welcome cards; handled by SidebarTaskManagement.
 *
 * detail: {
 *   mode: 'coding_dev' | 'remote_coding_dev';
 *   name?: string;
 *   workingDir?: string;           // local coding workdir
 *   remote?: { host, port, user, password, workDir };
 *   remoteSafety?: 'diagnosis';   // evidence-only SSH first turn
 *   autoCreate?: boolean;          // when true + valid env, create without dialog
 * }
 */
export const EVENT_OPEN_CREATE_CODING_TASK = "ai-open-create-coding-task";

/** Payload shape for EVENT_OPEN_CREATE_CODING_TASK. */
export type OpenCreateCodingTaskDetail = {
    mode?: "coding_dev" | "remote_coding_dev";
    name?: string;
    workingDir?: string;
    remote?: {
        host: string;
        port: number;
        user: string;
        password: string;
        workDir: string;
    };
    /** Evidence-only initial SSH turn for incident diagnosis. */
    remoteSafety?: "diagnosis";
    /** When true and required env is present, create the task immediately. */
    autoCreate?: boolean;
};

/**
 * Dispatched by the task-pane "新建任务" header button. Opens the AI
 * assistant guide page (that page is the new-task surface: the task is
 * created when the user sends the first message). Startup lands on the
 * 布宝工作台 cover instead; the guide page is what shows once that cover
 * is closed.
 */
export const EVENT_OPEN_NEW_TASK_WIZARD = "maclaw:open-new-task-wizard";

/** Task-pane ragdoll control. Opens the 布宝工作台 cover over the assistant. */
export const EVENT_OPEN_BUBAO_WORKBENCH = "maclaw:open-bubao-workbench";

/**
 * A task the steward is watching reached a state worth reporting: completed,
 * failed, stalled, waiting for a confirmation, or cancelled.
 * Payload: {project_path, name, reason, mcp_status, text, run_id, finished_at}.
 * The backend emits it whether or not the workbench is open, so a task that
 * finishes while the cover is closed is still reported when it comes back.
 */
export const EVENT_BUBAO_TASK_STATUS = "bubao:task-status";

/**
 * 布宝排队中的任务（P2-1）轮到执行或取消/失败时推来的更新。
 * Payload: {queue_id, project_path, name, status, failed?, error?, ...}.
 * The row moves from the synthetic queue path to the real task path.
 */
export const EVENT_BUBAO_QUEUE_UPDATE = "bubao:queue-update";

/**
 * 布宝开机时给的那张卡：用户画像 + 从画像里挑出来的几件可做的事。
 * Payload: a BubaoProfileBriefing (key, profile, greeting, suggestions).
 * The backend posts it whether or not the workbench is open, so a card that
 * arrives while the cover is closed still waits for the operator (the
 * sidebar 布宝 button shows an unread badge for it).
 */
export const EVENT_BUBAO_PROFILE_BRIEFING = "bubao:profile-briefing";

/**
 * Pinned banner create-task link. The detail is a CreateTaskLink from
 * utils/createTaskLink.ts. The new-task wiring starts the task.
 */
export const EVENT_OPEN_CREATE_TASK_LINK = "maclaw:open-create-task-link";

/**
 * New-task title bar. Opens the About problem-report dialog, which also
 * accepts a feature request. The dialog lives in App, so the title bar
 * does not take a callback through the assistant panel.
 */
export const EVENT_OPEN_PROBLEM_REPORT = "maclaw:open-problem-report";

/**
 * Task-pane toolbar entry for the phone-shared cloud drive. App switches to
 * the files page. This is not the assistant overlay (maclaw:open-files with
 * an empty detail) and not the cloud-workspace manager.
 */
export const EVENT_OPEN_CLOUD_DRIVE = "maclaw:open-cloud-drive";

/**
 * Dispatched when the new-task wizard cannot open at all. A running turn does
 * not emit this: the welcome page covers that conversation and the turn keeps
 * running. Sidebar surfaces listen so a hard block still explains itself.
 */
export const EVENT_NEW_TASK_WIZARD_BLOCKED = "maclaw:new-task-wizard-blocked";

/**
 * Dispatched after the welcome-page TaskConfigBar wizard already created a
 * task via CreateTaskUnified; handled by App to open the new task's assistant
 * tab and auto-send the first message (design §6.4).
 *
 * detail: {
 *   projectPath: string;            // CreateTaskUnified 返回值
 *   taskTitle?: string;
 *   initialMessage?: string;        // 输入框原文，作为首条消息发送
 *   agentMode?: 'coding_dev' | 'remote_coding_dev';
 *   cloudWorkspaceId?: string;
 *   fileWorkspaceId?: string;      // 同一工作区的额外会话：只标文件，不并入已有页签
 *   remoteHost?: string;
 *   remoteSafety?: 'diagnosis';
 *   remoteNeedsReconnect?: boolean; // 远程武装失败：首条消息延迟到 SSH 重连后
 *   warning?: string;               // 次级步骤失败的降级说明，展示在新页签内
 *   noWorkflowInterception?: boolean; // 工作流=无：首条消息跳过工作流语义拦截
 * }
 */
export const EVENT_OPEN_TASK_LAUNCH = "maclaw:open-task-launch";

/** Payload shape for EVENT_OPEN_TASK_LAUNCH. */
export type OpenTaskLaunchDetail = {
    projectPath: string;
    taskTitle?: string;
    initialMessage?: string;
    agentMode?: "coding_dev" | "remote_coding_dev";
    cloudWorkspaceId?: string;
    /** Extra chat on a workspace. Names the files without joining the existing tab. */
    fileWorkspaceId?: string;
    remoteHost?: string;
    remoteSafety?: "diagnosis";
    remoteNeedsReconnect?: boolean;
    warning?: string;
    noWorkflowInterception?: boolean;
    /** Send initialMessage even if this task's tab is already open. */
    deliverInitialMessage?: boolean;
    /** Scheduled run: do not take the assistant while the new-task cover is up. */
    backgroundLaunch?: boolean;
    /** Expert persona. The task tab stays a normal task. */
    expertId?: string;
    /** Persona label for the composer. The task title stays the instruction. */
    expertName?: string;
    expertIcon?: string;
    latexRelativePath?: string;
};

/** The user closed the native desktop-stage window itself (not a programmatic panel close). */
export const EVENT_DESKTOP_STAGE_CLOSED = "desktop-stage:closed";
