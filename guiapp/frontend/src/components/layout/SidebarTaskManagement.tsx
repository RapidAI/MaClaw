import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type FocusEvent } from 'react';
import { Z } from "../ui/zIndex";
import { createPortal } from 'react-dom';
import { AbortCloudWorkspaceTaskProvision, ClearTransferredTaskFiles, CloudWorkspaceCacheDir, CloudWorkspaceEntitlement, CompleteCloudWorkspaceTaskProvision, CopyCloudAgentFilesToLocal, CopyTaskFilesToCloudAgent, CreateCloudAgent, CreateCloudWorkspace, DeleteCloudAgent, DeleteCloudWorkspace, DuplicateTask, ForceDeleteCloudWorkspace, GetRemoteCodingTaskMeta, ListExperts, ListManagedIndustryExperts, LoadConfig, OpenProjectDirectory, PrepareCloudWorkspace, ProvisionCloudWorkspaceTask, RenameCloudAgent, RenameCloudWorkspace, RestoreCloudWorkspace, ResumeCloudAgent, ResumeCloudWorkspaceTask, RetireTransferredLocalTask, SelectWorkingDir, ShowFileCompanion, StopCloudAgent, TestRemoteSSHConnection, UpdateRemoteCodingTaskMeta, UploadDirectoryToCloudAgent, UploadFilesToCloudAgent } from '../../../wailsjs/go/main/App';
import { EventsEmit } from '../../../wailsjs/runtime';
import { EVENT_MACLAW_CONFIG_CHANGED, EVENT_OPEN_CLOUD_DRIVE, EVENT_OPEN_CREATE_CODING_TASK, EVENT_NEW_TASK_WIZARD_BLOCKED, EVENT_OPEN_NEW_TASK_WIZARD, EVENT_PROJECT_TASK_CLOSED, type OpenCreateCodingTaskDetail } from '../../constants/events';
import { localizeText } from '../../i18n';
import { openSettingsTab } from '../../utils/settingsNavigation';
import { restoreCloudWorkspaceTasksShared, invalidateCloudWorkspaceTaskRestore } from '../../utils/cloudWorkspaceTaskRestore';
import { ProjectSearchIcon } from '../ai/ProjectSearchIcon';
import { listedTaskTitle } from '../ai/describeTaskTitle';
import { agentModeFromTaskTags, cloudSafePathLabel, cloudWorkspaceIdFromPath, isCloudWorkspacePath, cloudWorkspaceIdFromTags, cloudWorkspaceIdFromTaskFields, cloudWorkspaceSharePermissionFromTags, cloudWorkspaceSharedFromFromTags, CODING_TASK_COMMAND_MAX_LEN, isCloudWorkspaceTask, isExplicitTaskCopy, isOwnedCloudWorkspaceTask, isPureCodingTaskTags, isRemoteMaintenanceTaskTags, isTaskManagementTaskRow, lookupCloudWorkspaceDisplayName, rememberCloudWorkspaceDisplayNames, REVEAL_CLOUD_WORKSPACE_FILES_EVENT, remoteCodingMetaFromTaskTags, remoteHostFromTaskTags, remoteWorkspaceLocationLabel, scrubCloudWorkspaceError, visibleTaskRows, type PureCodingAgentMode } from '../ai/codingTaskMode';
import { adoptOpenCloudAgentSnapshot, closeCloudAssistant, cloudAgentCatalog, cloudAgentsFromList, onCloudAgentListRefresh, openCloudAgent, requestCloudAgentListRefresh, useCloudAssistantId } from './cloudAgentAssistant';
import { noteCloudAgentsEnabled, useCloudAgentsEnabled } from './cloudAgentAvailability';
import { SidebarToggleCluster, type SidebarTogglesState } from './SidebarToggleCluster';
import { CloudAgentListRow, TaskPlaceIcon, TaskRowMoreButton, TaskStatusMark, cloudAgentRecency, cloudTurnRunning, mixRecentEntries, publishCloudTaskPlace, taskListStatusLabel, type CloudAgentListItem, type TaskListStatusKind } from './taskPlace';
import { CloudAgentFilesDialog } from './CloudAgentFilesDialog';
import { downloadCloudAgentProjectWorkspace } from '../ai/remoteWorkspaceDownload';
import { workspaceErrorMessage } from '../ai/CodePreviewWorkspace';
import { CloudWorkspaceFilesDialog } from './CloudWorkspaceFilesDialog';
import { GlyphCloudDrive, GlyphClose, GlyphFolder } from './cloudDriveGlyphs';
import { CloudWorkspaceShareDialog } from './CloudWorkspaceShareDialog';
import { TaskWorkspaceTransferDialog, type TaskTransferDirection, type TaskTransferTarget } from './TaskWorkspaceTransferDialog';
import './cloudOverview.css';
import { coerceActiveAssistantTask, expertIDFromTaskTags, logAIPanelDiagnostic, normalizeProjectSessionPath, type ActiveAssistantTaskIdentity } from '../ai/aiAssistantPanelSessionUtils';

import { extractErrorMessage } from '../ai/participantAddError';

import { DEFAULT_EXPERT_ICON, parseExpertListJSON, parseInstalledManagedIndustryExpertsJSON, type ExpertDefinition } from '../ai/expertTypes';
import {
    LATEX_BLANK_TEMPLATE_ID,
    expertTaskIsLiveInMap,
    isBlankLatexTemplate,
    isLatexExpertId,
    latexBlankTemplateName,
    latexTemplateText,
    liveExpertTaskPaths,
    parseLatexTemplateLibrary,
    type LatexExpertTaskOptions,
    type LatexTemplate,
} from '../../utils/latexTemplates';
import { getWailsAppModule } from '../../utils/wailsAppModule';
import { normalizeWorkflowStatus, WorkflowStatus } from '../ai/workflowStatus';
import { useDialog } from '../CustomDialog';
import { WorkspaceTypeBadge } from '../ai/task-config/WorkspaceTypeBadge';
import { openNewTaskWizard } from '../ai/task-config/openNewTaskWizard';
import { dismissNewTaskCover } from '../ai/task-config/newTaskCoverHold';
import { TaskMachineBar } from './TaskMachineBar';
import { useTaskRemoteControl } from './useTaskRemoteControl';
import type { NewTaskWizardSeed } from '../ai/task-config/taskDraft';

export type TaskManagementItem = {
    id?: string;
    name?: string;
    project_path: string;
    workflow_type?: string;
    active_workflow?: {
        id?: string;
        type?: string;
        phase?: string;
        status?: string;
        project_path?: string;
        pending_review?: boolean;
    };
    preview?: string;
    tags?: string[];
    working_dir?: string;
    /** Actual tool execution directory for managed tasks (working_dir tag or the workspace/ sandbox). */
    execution_dir?: string;
    created_at?: string;
    last_activity?: string;
    pinned?: boolean;
    has_output?: boolean;
    /** Set on a remote machine's own task list. Local archive keys do not apply there. */
    archived?: boolean;
};

export type TaskContextMenu = {
    x: number;
    y: number;
    projectPath: string;
    name: string;
    pinned: boolean;
    /** True when this task is a remote pure-coding environment. */
    isRemoteCoding?: boolean;
    tags?: string[];
    workingDir?: string;
    /**
     * Directory the row actually executes in: the working_dir tag, or the
     * managed tasks/<slug>/workspace sandbox when the task has no tag. "新任务"
     * reuses it so a task without an explicit folder still starts in the same
     * directory instead of allocating a fresh sandbox.
     */
    executionDir?: string;
    /** Workflow template this task is running, so "新任务" can preselect it. */
    workflowTemplateId?: string;
    /** Stable list identity, so archive survives a rename of the visible title. */
    orderKey?: string;
    /** True when the row already lives in the Archive folder. */
    archived?: boolean;
    /** Visible row that opened the menu (`taskListRenameAnchor`). */
    listAnchor?: string;
    /** Stored task name. The row title can be a shortened rewrite of this. */
    storedName?: string;
} | null;

type WorkdirFolderContextMenu = {
    x: number;
    y: number;
    kind: TaskListFolderKind;
    directoryKey: string;
    /** Full directory this folder stands for. Local folders use it as the new task's working directory. */
    directoryTitle: string;
    label: string;
    pinned: boolean;
};

/** Re-export for task sidebar consumers that already import from this module. */
export { expertIDFromTaskTags };

type TaskIconKind = 'pin' | 'reference' | 'coding' | 'remote_coding' | 'cloud_workspace' | 'task';

type TaskWorkflowStatusTone = 'info' | 'warning' | 'danger' | 'success' | 'neutral';

type TaskWorkflowStatus = {
    label: string;
    detail?: string;
    tone: TaskWorkflowStatusTone;
};

const TASK_WORKFLOW_STATUS_COLORS: Record<TaskWorkflowStatusTone, { border: string; color: string; background: string }> = {
    info: { border: 'color-mix(in srgb, var(--theme-primary) 42%, transparent)', color: 'var(--theme-primary)', background: 'color-mix(in srgb, var(--theme-primary) 8%, transparent)' },
    warning: { border: 'color-mix(in srgb, var(--theme-warning, #aa5d05) 48%, transparent)', color: 'color-mix(in srgb, var(--theme-warning, #aa5d05) 82%, var(--theme-text-primary))', background: 'color-mix(in srgb, var(--theme-warning, #aa5d05) 12%, transparent)' },
    danger: { border: 'color-mix(in srgb, var(--theme-danger, #dc2626) 46%, transparent)', color: 'color-mix(in srgb, var(--theme-danger, #dc2626) 82%, var(--theme-text-primary))', background: 'color-mix(in srgb, var(--theme-danger, #dc2626) 10%, transparent)' },
    // Settled tasks use the shared neutral blue-gray (--mc-done) instead of the
    // old standalone green: it matches the shell's primary-tinted surface language.
    success: { border: 'color-mix(in srgb, var(--theme-primary) 26%, transparent)', color: 'var(--mc-done, color-mix(in srgb, var(--theme-primary) 20%, var(--theme-text-secondary)))', background: 'var(--mc-done-bg, color-mix(in srgb, var(--theme-primary) 7%, transparent))' },
    neutral: { border: 'color-mix(in srgb, var(--theme-text-muted) 42%, transparent)', color: 'var(--theme-text-muted)', background: 'color-mix(in srgb, var(--theme-text-muted) 9%, transparent)' },
};

const TASK_ICON_PROPS = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.7,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
};

const CREATE_TASK_ICON_PROPS = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.9,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
};

const TASK_HEADER_ACTION_BUTTON_STYLE: CSSProperties = {
    width: '22px',
    height: '22px',
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
    border: '1px solid color-mix(in srgb, var(--theme-primary) 44%, var(--theme-border))',
    borderRadius: '6px',
    background: 'color-mix(in srgb, var(--theme-primary) 13%, var(--theme-surface))',
    color: 'var(--theme-primary)',
    lineHeight: 1,
    padding: 0,
    boxShadow: 'inset 0 0 0 1px color-mix(in srgb, var(--theme-primary) 10%, transparent)',
};

const taskHeaderActionButtonStyle = (busy = false): CSSProperties => ({
    ...TASK_HEADER_ACTION_BUTTON_STYLE,
    cursor: busy ? 'default' : 'pointer',
    opacity: busy ? 0.55 : 1,
});

const TASK_HEADER_ICON_STYLE: CSSProperties = { display: 'block', flexShrink: 0 };

/** Primary list icon: cloud workspaces take priority so the environment stays visible. */
const taskIconKindForProject = (proj: TaskManagementItem): TaskIconKind => {
    // Cloud workspace tasks get a dedicated marker so they remain obvious in
    // the list even when they also carry coding/remote tags.
    if (isCloudWorkspaceTask(proj)) return 'cloud_workspace';
    const mode = agentModeFromTaskTags(proj.tags);
    if (mode === 'remote_coding_dev') return 'remote_coding';
    if (mode === 'coding_dev') return 'coding';
    if (proj.pinned) return 'pin';
    if (proj.tags?.includes('forked_task')) return 'reference';
    return 'task';
};

const isPureCodingTask = (proj: TaskManagementItem): boolean => isPureCodingTaskTags(proj.tags);

const isRemoteCodingTask = (proj: TaskManagementItem): boolean =>
    agentModeFromTaskTags(proj.tags) === 'remote_coding_dev';

const isRemoteMaintenanceTask = (proj: TaskManagementItem): boolean =>
    isRemoteCodingTask(proj) && isRemoteMaintenanceTaskTags(proj.tags);

/** 工作空间三种类型（设计 §5）：本地文件夹 / 云端工作区 / 远程服务器目录。 */
export type TaskWorkspaceKind = 'local' | 'cloud' | 'remote';

/** 工作空间类型推导：云端工作区 > 远程编程 > 本地。 */
const workspaceKindForTask = (proj: TaskManagementItem): TaskWorkspaceKind => {
    if (isCloudWorkspaceTask(proj)) return 'cloud';
    if (isRemoteCodingTask(proj)) return 'remote';
    return 'local';
};

const workspaceKindLabel = (kind: TaskWorkspaceKind, lang: string) =>
    kind === 'cloud'
        ? textForLang(lang, 'Cloud', '云端', '雲端')
        : kind === 'remote'
            ? textForLang(lang, 'Remote', '远程', '遠端')
            : textForLang(lang, 'Local', '本地', '本地');

const workspaceSectionLabel = (lang: string) =>
    textForLang(lang, 'Workspace', '工作空间', '工作空間');

const taskIconLabel = (kind: TaskIconKind, lang: string, maintenance = false) => {
    if (kind === 'pin') return textForLang(lang, 'Pinned task', '\u7f6e\u9876\u4efb\u52a1', '\u7f6e\u9802\u4efb\u52d9');
    if (kind === 'reference') return textForLang(lang, 'Referenced task', '\u5f15\u7528\u4efb\u52a1', '\u5f15\u7528\u4efb\u52d9');
    if (kind === 'remote_coding') return maintenance
        ? textForLang(lang, 'Remote maintenance', '\u8fdc\u7a0b\u7ef4\u62a4', '\u9060\u7aef\u7dad\u8b77')
        : textForLang(lang, 'Remote pure coding environment', '\u8fdc\u7a0b\u7eaf\u7f16\u7a0b\u73af\u5883', '\u9060\u7aef\u7d14\u7a0b\u5f0f\u74b0\u5883');
    if (kind === 'cloud_workspace') return textForLang(lang, 'Cloud workspace task', '\u4e91\u7aef\u5de5\u4f5c\u533a\u4efb\u52a1', '\u96f2\u7aef\u5de5\u4f5c\u5340\u4efb\u52d9');
    if (kind === 'coding') return textForLang(lang, 'Local pure coding environment', '\u672c\u5730\u7eaf\u7f16\u7a0b\u73af\u5883', '\u672c\u6a5f\u7d14\u7a0b\u5f0f\u74b0\u5883');
    return textForLang(lang, 'Task', '\u4efb\u52a1', '\u4efb\u52d9');
};

const pureCodingBadgeLabel = (proj: TaskManagementItem, lang: string) => {
    if (isRemoteCodingTask(proj)) {
        const host = remoteHostFromTaskTags(proj.tags);
        const base = isRemoteMaintenanceTask(proj)
            ? textForLang(lang, 'Remote maintenance', '\u8fdc\u7a0b\u7ef4\u62a4', '\u9060\u7aef\u7dad\u8b77')
            : textForLang(lang, 'Remote coding', '\u8fdc\u7a0b\u7f16\u7a0b', '\u9060\u7aef\u7a0b\u5f0f');
        return host ? `${base} · ${host}` : base;
    }
    if (agentModeFromTaskTags(proj.tags) === 'coding_dev') {
        return textForLang(lang, 'Pure coding', '\u7eaf\u7f16\u7a0b', '\u7d14\u7a0b\u5f0f');
    }
    return '';
};

/** Title fallback when a cloud row has no task name and no Hub workspace name. */
const cloudWorkspaceFallbackLabel = (lang: string) =>
    textForLang(lang, 'Cloud workspace', '\u4e91\u7aef\u5de5\u4f5c\u533a', '\u96f2\u7aef\u5de5\u4f5c\u5340');

/** Same paused signal for the filter bucket and the row glyph. */
function workflowLooksPaused(workflow: { status?: string; phase?: string } | null | undefined): boolean {
    if (!workflow) return false;
    return /(paused|pause|已暂停|暂停)/.test(`${workflow.status || ''} ${workflow.phase || ''}`.toLowerCase());
}

function readableWorkflowPhase(phase?: string): string {
    const value = (phase || '').trim();
    if (!value) return '';
    return value
        .replace(/[_-]+/g, ' ')
        .replace(/\s+/g, ' ')
        .replace(/\b\w/g, (letter) => letter.toUpperCase());
}

/** The sidebar has workflow snapshots, not live agent runtime data. */
export function workflowStatusForTask(
    workflow: TaskManagementItem['active_workflow'] | null,
    lang: string,
): TaskWorkflowStatus | null {
    if (!workflow) return null;
    const phase = readableWorkflowPhase(workflow.phase);
    const status = normalizeWorkflowStatus(workflow.status);
    const detail = phase || undefined;
    // Terminal status wins over any stale pending-review bit persisted by an
    // earlier phase update.
    if (status === WorkflowStatus.Cancelled) {
        return { label: textForLang(lang, 'Cancelled', '已取消', '已取消'), detail, tone: 'neutral' };
    }
    if (status === WorkflowStatus.Completed) {
        return { label: textForLang(lang, 'Completed', '已完成', '已完成'), detail, tone: 'success' };
    }
    // A coding-runtime gate failure is terminal. It is not a request for the
    // user to confirm or repair anything.
    if (String(workflow.status || '').trim().toLowerCase() === 'failed') {
        return { label: textForLang(lang, 'Failed', '失败', '失敗'), detail, tone: 'danger' };
    }
    if (String(workflow.status || '').trim().toLowerCase() === 'interrupted') {
        return { label: textForLang(lang, 'Interrupted', '已中断', '已中斷'), detail, tone: 'warning' };
    }
    // Paused must not fall through to "in progress" and start the spinner.
    if (workflowLooksPaused(workflow)) {
        return { label: textForLang(lang, 'Paused', '已暂停', '已暫停'), detail, tone: 'warning' };
    }
    if (workflow.pending_review) {
        return { label: textForLang(lang, 'Review needed', '待审核', '待審核'), detail, tone: 'warning' };
    }
    if (/(fail|error|blocked)/.test(String(workflow.status || '').trim().toLowerCase())) {
        return { label: textForLang(lang, 'Needs attention', '需要处理', '需要處理'), detail, tone: 'danger' };
    }
    return { label: textForLang(lang, 'In progress', '进行中', '進行中'), detail, tone: 'info' };
}

/** Row/card status with an output-based completion fallback: a finished
 * run often leaves no active workflow snapshot, so trust the same bucket
 * the status filters use instead of falling through to "in progress". */
export function workflowStatusForTaskRow(
    task: Pick<TaskManagementItem, 'active_workflow' | 'has_output'> | null | undefined,
    lang: string,
    bucket?: ReturnType<typeof taskStatusBucketFor>,
): TaskWorkflowStatus | null {
    if (!task) return null;
    const snapshot = workflowStatusForTask(task.active_workflow, lang);
    const statusBucket = bucket ?? taskStatusBucketFor(task);
    if ((!snapshot || snapshot.tone === 'info') && statusBucket === 'completed') {
        return { label: textForLang(lang, 'Completed', '已完成', '已完成'), tone: 'success' };
    }
    return snapshot;
}

/** Task-list local paths show only the last folder. The row hover still
 * carries the full path. A MaClaw task sandbox is exactly `tasks/<slug>/workspace`,
 * so that leaf is the same word on every row; show the slug. Any other folder
 * named `workspace` stays as itself. */
export function localWorkspaceFolderName(path: string): string {
    const trimmed = path.trim().replace(/[\\/]+$/, '');
    if (!trimmed) return '';
    const parts = trimmed.split(/[\\/]/).filter(part => part && part !== '.');
    let last = parts[parts.length - 1] || '';
    const taskSandbox = last.toLowerCase() === 'workspace'
        && parts.length >= 3
        && parts[parts.length - 3].toLowerCase() === 'tasks';
    if (taskSandbox) last = parts[parts.length - 2];
    if (!last || /^[A-Za-z]:$/.test(last)) return trimmed;
    return last;
}

/** Stable, explicit creation timestamp for a user-managed task. */
export function taskCreationLabel(value: string | undefined, lang: string): string {
    const timestamp = Date.parse(value || '');
    if (!Number.isFinite(timestamp)) return '';
    const date = new Date(timestamp);
    const pad = (part: number) => String(part).padStart(2, '0');
    const dateText = `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
    return textForLang(lang, `Created ${dateText}`, `创建于 ${dateText}`, `建立於 ${dateText}`);
}

/** Relative last-run time under the task name. `nowMs` is injectable for tests. */
export function taskRecentTimeLabel(value: string | undefined, lang: string, nowMs = Date.now()): string {
    const timestamp = Date.parse(value || '');
    if (!Number.isFinite(timestamp)) return '';
    const now = new Date(nowMs);
    const date = new Date(timestamp);
    const minute = 60_000;
    const hour = 60 * minute;
    const day = 24 * hour;
    const delta = Math.max(0, nowMs - timestamp);
    if (delta < minute) return textForLang(lang, 'Just now', '刚刚', '剛剛');
    if (delta < hour) {
        const n = Math.max(1, Math.floor(delta / minute));
        return n === 1
            ? textForLang(lang, '1 minute ago', '1 分钟前', '1 分鐘前')
            : textForLang(lang, `${n} minutes ago`, `${n} 分钟前`, `${n} 分鐘前`);
    }
    if (delta < day) {
        const n = Math.max(1, Math.floor(delta / hour));
        return n === 1
            ? textForLang(lang, '1 hour ago', '1 小时前', '1 小時前')
            : textForLang(lang, `${n} hours ago`, `${n} 小时前`, `${n} 小時前`);
    }
    const startOf = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    const dayDiff = Math.round((startOf(now) - startOf(date)) / day);
    if (dayDiff <= 1) return textForLang(lang, 'Yesterday', '昨天', '昨天');
    return textForLang(lang, `${dayDiff} days ago`, `${dayDiff} 天前`, `${dayDiff} 天前`);
}

const TaskFolderChevron = () => (
    <svg className="stsm-task-folder__chevron" width="12" height="12" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="m9 6 6 6-6 6" />
    </svg>
);

const TaskFolderIcon = ({ open }: { open: boolean }) => (
    <svg className="stsm-task-folder__icon" width="15" height="15" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        {open ? (
            <>
                <path {...TASK_ICON_PROPS} d="M3 8.2V6.8A1.8 1.8 0 0 1 4.8 5h3.9l1.5 1.5H19.2A1.8 1.8 0 0 1 21 8.3V9" />
                <path {...TASK_ICON_PROPS} d="M3 9.2h18l-1.55 8.15a1.8 1.8 0 0 1-1.77 1.45H6.32a1.8 1.8 0 0 1-1.77-1.45L3 9.2z" />
            </>
        ) : (
            <path {...TASK_ICON_PROPS} d="M4 7.2A1.8 1.8 0 0 1 5.8 5.4h3.7l1.5 1.6h7.2A1.8 1.8 0 0 1 20 8.8v8.4a1.8 1.8 0 0 1-1.8 1.8H5.8A1.8 1.8 0 0 1 4 17.2V7.2z" />
        )}
    </svg>
);

// Plain chat ('task') and local coding ('coding') rows draw NO trailing glyph
// (removed 2026-11-30: every ordinary row carried one, pure noise). The kinds
// stay meaningful as row data (`data-task-kind`) and the coding/remote badge
// below the title keeps marking those rows; pin/reference/remote/cloud keep
// their markers.
const TaskTypeIcon = ({ kind, lang, maintenance = false }: { kind: TaskIconKind; lang: string; maintenance?: boolean }) => {
    if (kind === 'task' || kind === 'coding') return null;
    const label = taskIconLabel(kind, lang, maintenance);
    const iconColor = kind === 'cloud_workspace'
        ? 'color-mix(in srgb, var(--theme-primary-strong) 78%, var(--theme-text-primary))'
        : 'var(--theme-text-muted)';

    return (
        <span
            // A bare <span> has no accessible name: ARIA ignores aria-label on
            // generic elements, so the task type would be invisible to a screen
            // reader now that the glyph trails the title instead of introducing
            // it. role="img" makes the label actually announced.
            role="img"
            aria-label={label}
            title={label}
            data-testid={kind === 'cloud_workspace' ? 'task-cloud-workspace-icon' : undefined}
            style={{ flexShrink: 0, width: '16px', height: '16px', display: 'inline-flex', alignItems: 'center', justifyContent: 'center', color: iconColor, opacity: 0.92, alignSelf: 'center' }}
        >
            <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden="true" focusable="false" className="stsm-svg-block">
                {kind === 'pin' && (
                    <>
                        <path {...TASK_ICON_PROPS} d="M15 4 20 9" />
                        <path {...TASK_ICON_PROPS} d="M14 10 8 16" />
                        <path {...TASK_ICON_PROPS} d="M5 19 8 16" />
                        <path {...TASK_ICON_PROPS} d="M8.5 5.5 18.5 15.5" />
                        <path {...TASK_ICON_PROPS} d="M10 4 20 14" />
                    </>
                )}
                {kind === 'reference' && (
                    <>
                        <path {...TASK_ICON_PROPS} d="M7 4h8l4 4v12H7a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z" />
                        <path {...TASK_ICON_PROPS} d="M15 4v5h5" />
                        <path {...TASK_ICON_PROPS} d="M9 13h6" />
                        <path {...TASK_ICON_PROPS} d="M9 17h4" />
                    </>
                )}
                {kind === 'remote_coding' && (
                    <>
                        <rect {...TASK_ICON_PROPS} x="3" y="5" width="18" height="12" rx="2" />
                        <path {...TASK_ICON_PROPS} d="M8 9h3M8 12h5" />
                        <path {...TASK_ICON_PROPS} d="m15 9 2 1.5L15 12" />
                    </>
                )}
                {kind === 'cloud_workspace' && (
                    <>
                        <path {...TASK_ICON_PROPS} d="M7.5 18.5h10a4 4 0 1 0-.35-7.98A6 6 0 1 0 7.5 18.5z" />
                        <path {...TASK_ICON_PROPS} d="M12 13v5" />
                        <path {...TASK_ICON_PROPS} d="m9.5 15.5 2.5 2.5 2.5-2.5" />
                    </>
                )}
            </svg>
        </span>
    );
};

/** Cloud workspace: a PC whose screen shows a cloud — a desktop that lives in the cloud. */
const CloudComputingIcon = ({ size = 18 }: { size?: number } = {}) => (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false" style={TASK_HEADER_ICON_STYLE}>
        <rect {...CREATE_TASK_ICON_PROPS} x="3" y="4" width="18" height="12" rx="1.8" />
        <path {...CREATE_TASK_ICON_PROPS} d="M9 20h6M12 16v4" />
        <g transform="translate(7.4 5.4) scale(0.38)">
            <path fill="currentColor" stroke="none" d="M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9z" />
        </g>
    </svg>
);

/** Companion: an open book with text lines — the AI reads the document with you. */
const FileCompanionIcon = ({ size = 18 }: { size?: number } = {}) => (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false" style={TASK_HEADER_ICON_STYLE}>
        <path {...CREATE_TASK_ICON_PROPS} d="M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z" />
        <path {...CREATE_TASK_ICON_PROPS} d="M12 7v14" />
        <path {...CREATE_TASK_ICON_PROPS} d="M6 8h2M6 12h2M16 8h2M16 12h2" />
    </svg>
);

/** Knowledge base: a shelf of books — a whole library, not a single document. */
const KnowledgeEntryIcon = ({ size = 18 }: { size?: number } = {}) => (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false" style={TASK_HEADER_ICON_STYLE}>
        <path {...CREATE_TASK_ICON_PROPS} d="M4 4v16M8 8v12M12 6v14" />
        <path {...CREATE_TASK_ICON_PROPS} d="m16 6 4 14" />
    </svg>
);

/** Cloud drive: a cloud sitting on a disk. The disk keeps it from reading as the workspace screen. */
const CloudDriveIcon = ({ size = 18 }: { size?: number } = {}) => (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false" style={TASK_HEADER_ICON_STYLE}>
        <path {...CREATE_TASK_ICON_PROPS} d="M7.6 11.4h8.7a2.3 2.3 0 0 0 .2-4.6 3.6 3.6 0 0 0-6.9 1.1A2.1 2.1 0 0 0 7.6 11.4z" />
        <ellipse {...CREATE_TASK_ICON_PROPS} cx="12" cy="16.4" rx="7" ry="2.5" />
        <path {...CREATE_TASK_ICON_PROPS} d="M5 16.4v3a7 2.5 0 0 0 14 0v-3" />
    </svg>
);

const SaveTaskIcon = () => (
    <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true" focusable="false" style={TASK_HEADER_ICON_STYLE}>
        <path {...CREATE_TASK_ICON_PROPS} d="M6 4h10l2 2v14H6z" />
        <path {...CREATE_TASK_ICON_PROPS} d="M9 4v6h6V4" />
        <path {...CREATE_TASK_ICON_PROPS} d="M9 16h6" />
    </svg>
);

function emitProjectTaskClosed(projectPath: string) {
    try {
        EventsEmit(EVENT_PROJECT_TASK_CLOSED, projectPath);
    } catch (error) {
        console.warn('[SidebarTaskManagement] project close event emit failed:', error);
    }
}

function requestSaveCurrentChatAsTask() {
    window.dispatchEvent(new CustomEvent('ai-save-current-chat-as-task'));
}

export type SidebarTaskManagementProps = {
    lang: string;
    themeMode?: 'light' | 'dark';
    tasks: TaskManagementItem[];
    /** True while the first ListTasks is in flight; shares the list progress bar and hides the empty state. */
    tasksLoading?: boolean;
    /** True while a cloud workspace restore is in flight; shares the list progress bar and does not hide local tasks. */
    cloudTasksLoading?: boolean;
    renamingTaskPath: string | null;
    setRenamingTaskPath: (path: string | null) => void;
    renameValue: string;
    setRenameValue: (value: string) => void;
    resumeTask: (projectPath: string, task?: TaskManagementItem) => Promise<boolean | void> | boolean | void;
    assistantReady?: boolean;
    onTaskSwitchBlocked?: () => void;
    /**
     * mode="coding_dev" | "remote_coding_dev" creates a programming task.
     * remote is required when mode is remote_coding_dev (SSH credentials).
     * Returns the created task identity when one was made, so a transfer can
     * address the new task (for example to carry its chat history onto it).
     */
    createTask: (
        name: string,
        workingDir?: string,
        mode?: 'coding_dev' | 'remote_coding_dev',
        remote?: { host: string; port: number; user: string; password: string; workDir: string; safety?: 'diagnosis' },
        workspaceId?: string,
        /** Keep the given title. A conversion carries an existing name, including a short one. */
        keepExplicitTitle?: boolean,
    ) => Promise<{ projectPath?: string } | void> | void;
    /** Expert-task creation path for the chat task type; falls back to createTask when absent. */
    onCreateExpertTask?: (expert: ExpertDefinition, options?: LatexExpertTaskOptions) => Promise<void> | void;
    refreshTasks: () => void;
    taskContextMenu: TaskContextMenu;
    setTaskContextMenu: (menu: TaskContextMenu) => void;
    renameTask: (projectPath: string, name: string) => Promise<unknown>;
    pinTask: (projectPath: string, pinned: boolean) => Promise<unknown>;
    hideTask: (projectPath: string, tags?: string[], force?: boolean) => Promise<unknown>;
    /** Focus-only activation for a task whose assistant tab is already open. */
    activateTask?: (projectPath: string, task?: TaskManagementItem) => void;
    /**
     * Project paths that currently have an open assistant tab.
     * Drives the remove-confirm dialog wording; deletion itself is allowed
     * after confirmation even while the tab is open (force).
     */
    openProjectTabPaths?: string[];
    openProjectTabIdentities?: Array<{ projectPath: string; cloudWorkspaceId?: string }>;
    /** Expert IDs currently open in the assistant; drives row highlight, activation and remove wording. */
    openExpertTabIDs?: string[];
    /** Currently visible assistant tab. Null/empty means no task-list row is selected. */
    activeAssistantTask?: ActiveAssistantTaskIdentity | null;
    /**
     * Live "executing" signal for that tab. The durable task row of a pure
     * agent loop run carries no running snapshot (has_output stays true from
     * earlier runs), so status stats merge this signal with the snapshot to
     * keep the in-progress task out of the completed bucket.
     */
    activeAssistantTaskRunning?: boolean;
    /**
     * Live busy identities across ALL assistant tabs: normalized project
     * paths plus expert IDs with an in-flight run. Concurrent runs keep
     * executing as detached rounds after the user switches away, and each
     * busy identity marks its durable row as live-running so every
     * in-progress task lands in the 进行中 bucket.
     */
    busyTaskRuns?: { projectPaths: string[]; expertIds: string[] };
    /** False while the sidebar is showing employees/history so scroll waits until the list is shown. */
    taskListVisible?: boolean;
    /** Keep cloud workspace/project controls available for external coding surfaces. */
    showCloudWorkspaceManagement?: boolean;
    /** Show the cloud workspace task type without exposing project management controls. */
    showCloudWorkspaceCreation?: boolean;
    /** Restore durable cloud task rows while keeping project controls hidden. */
    restoreCloudWorkspaceTasks?: boolean;
    /** Sidebar collapse toggles for the search-row cluster. */
    sidebarToggles?: SidebarTogglesState;
};

/** True when projectPath matches an open project tab (path-normalized). Exported for tests. */
export function isProjectTabOpen(
    projectPath: string,
    openProjectTabPaths?: Iterable<string> | null,
    cloudWorkspaceId?: string,
    openProjectTabIdentities?: Array<{ projectPath: string; cloudWorkspaceId?: string }>,
): boolean {
    const target = normalizeProjectSessionPath(projectPath);
    if (!target && !cloudWorkspaceId) return false;
    if (cloudWorkspaceId && openProjectTabIdentities?.some((item) => item.cloudWorkspaceId === cloudWorkspaceId)) return true;
    if (!target || !openProjectTabPaths) return false;
    // openProjectTabPaths is already normalized when published by AIAssistantPanel,
    // but re-normalize for callers that pass raw/mixed separators (tests, future callers).
    for (const p of openProjectTabPaths) {
        if (normalizeProjectSessionPath(p) === target) return true;
    }
    return false;
}

/** Stable ordering used by the task sidebar and its persisted-list tests:
 * newest run first. `pin: false` leaves rows in run order so a directory
 * folder can hoist its own pins afterwards. */
export function sortTaskManagementItems(items: TaskManagementItem[], options?: { pin?: boolean }): TaskManagementItem[] {
    const respectPin = options?.pin !== false;
    return [...items].sort((a, b) => {
        if (respectPin && !!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1;
        // Newest RUN first. last_activity only advances when the task really
        // works (conversation/turn/output entries are indexed); opening a task
        // writes no entry, so a click never moves the row. A task that has
        // never run keeps its creation time and sits below the run ones.
        const aTime = taskRunSortTime(a);
        const bTime = taskRunSortTime(b);
        if (Number.isFinite(aTime) && Number.isFinite(bTime) && aTime !== bTime) return bTime - aTime;
        if (Number.isFinite(aTime) !== Number.isFinite(bTime)) return Number.isFinite(aTime) ? -1 : 1;
        return String(a.id || a.project_path || a.name || '').localeCompare(String(b.id || b.project_path || b.name || ''));
    });
}

/** The row's newest run stamp: last_activity, or creation when it never ran. */
function taskRunSortTime(task: Pick<TaskManagementItem, 'last_activity' | 'created_at'>): number {
    const run = Date.parse(task.last_activity || '');
    if (Number.isFinite(run)) return run;
    return Date.parse(task.created_at || '');
}

export const TASK_LIST_ORDER_STORAGE_KEY = 'maclaw.sidebar-task-order.v1';

/** Identity that stays put when opening a task rewrites its path or activity time. */
export function taskOrderKey(task: {
    id?: string;
    name?: string;
    project_path?: string;
    tags?: string[];
    working_dir?: string;
    preview?: string;
}): string {
    // Copies share a cloud workspace or expert with the source. Keying them
    // the same way drops one row once the user has a saved list order.
    if (isExplicitTaskCopy(task.tags)) {
        const copyPath = normalizeProjectSessionPath(task.project_path || '');
        if (copyPath) return `path:${copyPath}`;
    }
    const cloud = cloudWorkspaceIdFromTaskFields(task);
    if (cloud) return `cloud:${cloud}`;
    // An expert owns several tasks now, each with its own durable path. The
    // path is the only identity that keeps their order, archive and drag
    // positions from colliding; the expert id is only a fallback for legacy
    // rows that lost their path.
    const path = normalizeProjectSessionPath(task.project_path || '');
    if (path) return `path:${path}`;
    const expert = expertIDFromTaskTags(task.tags);
    if (expert) return `expert:${expert}`;
    return `id:${task.id || task.name || ''}`;
}

/** One visible row. 最近任务 repeats a task that still lives in 会话 or 编程. */
export function taskListRenameAnchor(folderKind: string, orderKey: string): string {
    return `${folderKind}:${orderKey}`;
}

/** True while the rename field still holds focus. A click that leaves the field blurs it before the click event, while the path state is still the previous render. */
function renameFieldHasFocus(): boolean {
    const active = document.activeElement;
    return active instanceof Element && active.closest('[data-testid="task-rename-input"]') !== null;
}

export function readTaskListOrder(): string[] {
    if (typeof localStorage === 'undefined') return [];
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_LIST_ORDER_STORAGE_KEY) || '[]');
        return Array.isArray(parsed) ? parsed.filter((key): key is string => typeof key === 'string' && key.length > 0) : [];
    } catch {
        return [];
    }
}

export function writeTaskListOrder(keys: string[]) {
    try {
        localStorage.setItem(TASK_LIST_ORDER_STORAGE_KEY, JSON.stringify(keys));
    } catch {
        // Private mode or a full quota should not block the in-memory order.
    }
}

/** User drag order wins. Tasks the user has not placed yet keep the default sort.
 * The sidebar turns pin hoisting off and lifts pins after directory folders are formed. */
export function applyTaskListOrder<T extends TaskManagementItem>(
    items: T[],
    order: string[],
    options?: { hoistPinned?: boolean },
): T[] {
    if (!order.length) return items;
    const byKey = new Map<string, T>();
    for (const item of items) {
        const key = taskOrderKey(item);
        if (!byKey.has(key)) byKey.set(key, item);
    }
    const used = new Set<string>();
    const placed: T[] = [];
    for (const key of order) {
        const item = byKey.get(key);
        if (!item || used.has(key)) continue;
        used.add(key);
        placed.push(item);
    }
    // A task created after the user arranged the list has no saved slot.
    // Keep it at the top, in the default sort, instead of shoving it into
    // the middle of the arrangement.
    const fresh = items.filter(item => !used.has(taskOrderKey(item)));
    // Pin stays a "keep at top" action after the user has dragged. Relative
    // order inside each group is the saved drag order. Callers that lay pins
    // out per folder pass hoistPinned: false so a pinned row stays inside it.
    const ordered = [...fresh, ...placed];
    if (options?.hoistPinned === false) return ordered;
    const pins = ordered.filter(item => item.pinned);
    const rest = ordered.filter(item => !item.pinned);
    return [...pins, ...rest];
}

/** Move `key` to the first of `siblings`, or, when unpinning, to just after the
 * siblings that stay pinned. Keys outside the sibling set are left where they are. */
export function placeTaskOrderKeyAmong(
    order: string[],
    key: string,
    pinned: boolean,
    siblings: ReadonlySet<string>,
    pinnedSiblings: ReadonlySet<string>,
): string[] {
    if (!siblings.has(key)) return order;
    const without = order.filter(item => item !== key);
    let insertAt = without.findIndex(item => siblings.has(item));
    if (insertAt < 0) return order;
    if (!pinned) {
        let cursor = insertAt;
        while (cursor < without.length && siblings.has(without[cursor]) && pinnedSiblings.has(without[cursor])) cursor += 1;
        insertAt = cursor;
    }
    return [...without.slice(0, insertAt), key, ...without.slice(insertAt)];
}

/** Pull these keys to the front, keeping their relative order. */
export function moveTaskKeysToFront(order: string[], keys: readonly string[]): string[] {
    if (!keys.length) return order;
    const moving = new Set(keys);
    const seen = new Set<string>();
    const block: string[] = [];
    for (const key of order) {
        if (!moving.has(key) || seen.has(key)) continue;
        seen.add(key);
        block.push(key);
    }
    for (const key of keys) {
        if (seen.has(key)) continue;
        seen.add(key);
        block.push(key);
    }
    if (!block.length) return order;
    return [...block, ...order.filter(key => !moving.has(key))];
}

/** Move a pinned row to the front of a saved order, or an unpinned row to just after the pins. */
export function placeTaskOrderKey(order: string[], key: string, pinned: boolean, pinnedKeys: ReadonlySet<string>): string[] {
    const without = order.filter(item => item !== key);
    if (pinned) return [key, ...without];
    let insertAt = 0;
    while (insertAt < without.length && pinnedKeys.has(without[insertAt])) insertAt += 1;
    return [...without.slice(0, insertAt), key, ...without.slice(insertAt)];
}

/** Move fromKey to toKey inside the visible sequence, leaving hidden rows where they are.
 * Dragging downward lands after the target; dragging upward lands before it. */
export function reorderTaskList(order: string[], visibleKeys: string[], fromKey: string, toKey: string): string[] {
    const base = order.length ? [...order] : [];
    const known = new Set(base);
    for (const key of visibleKeys) {
        if (!known.has(key)) {
            known.add(key);
            base.push(key);
        }
    }
    const visibleSet = new Set(visibleKeys);
    const currentVisible = base.filter(key => visibleSet.has(key));
    const fromVis = currentVisible.indexOf(fromKey);
    const toVis = currentVisible.indexOf(toKey);
    if (fromVis < 0 || toVis < 0 || fromVis === toVis) return base;
    const nextVisible = currentVisible.slice();
    const [moved] = nextVisible.splice(fromVis, 1);
    nextVisible.splice(toVis, 0, moved);
    const queue = [...nextVisible];
    return base.map(key => (visibleSet.has(key) ? queue.shift() || key : key));
}

/** Move a whole working-directory block with the same before/after rule as one row.
 * `fromBlock` and `toBlock` are visible order keys. Hidden rows stay in place. */
export function reorderTaskBlocks(
    order: string[],
    visibleKeys: string[],
    fromBlock: readonly string[],
    toBlock: readonly string[],
): string[] {
    if (!fromBlock.length || !toBlock.length) return order.length ? [...order] : [];
    const base = order.length ? [...order] : [];
    const known = new Set(base);
    for (const key of visibleKeys) {
        if (!known.has(key)) {
            known.add(key);
            base.push(key);
        }
    }
    const visibleSet = new Set(visibleKeys);
    const currentVisible = base.filter(key => visibleSet.has(key));
    const fromIndex = currentVisible.indexOf(fromBlock[0]);
    const toIndex = currentVisible.indexOf(toBlock[0]);
    if (fromIndex < 0 || toIndex < 0 || fromIndex === toIndex) return base;
    const present = new Set(currentVisible);
    const moving = new Set(fromBlock);
    const rest = currentVisible.filter(key => !moving.has(key));
    const placeBefore = fromIndex > toIndex;
    const anchor = placeBefore ? toBlock[0] : toBlock[toBlock.length - 1];
    let index = rest.indexOf(anchor);
    if (index < 0) return base;
    if (!placeBefore) index += 1;
    const nextVisible = [
        ...rest.slice(0, index),
        ...fromBlock.filter(key => present.has(key)),
        ...rest.slice(index),
    ];
    const queue = [...nextVisible];
    return base.map(key => (visibleSet.has(key) ? queue.shift() || key : key));
}

/** Status filters offered above the task list. 'shared' is tag-driven, the
 * rest come from taskStatusBucketFor. */
export type TaskStatusFilter = 'all' | 'running' | 'pending' | 'completed' | 'paused' | 'shared';

type TaskStatusBucket = Exclude<TaskStatusFilter, 'all' | 'shared'> | 'other';

/** Bucket a durable task row into one status filter. A paused status is
 * checked before phase keywords, so a paused run never counts as in progress. */
export function taskStatusBucketFor(task: Pick<TaskManagementItem, 'active_workflow' | 'has_output'>): TaskStatusBucket {
    const raw = `${task.active_workflow?.status || ''} ${task.active_workflow?.phase || ''}`.toLowerCase();
    const status = String(task.active_workflow?.status || '').trim().toLowerCase();
    if (/^(paused|pause|已暂停|暂停)$/.test(status)) return 'paused';
    // Judge the status word before the phase text. A phase named review,
    // execute, or pause must not file a finished run as pending or in progress.
    if (/^(complete|completed|finish|finished|success|succeeded|done|passed)$/.test(status)) return 'completed';
    if (status === 'cancelled' || status === 'canceled') return 'other';
    if (status === 'interrupted') return 'pending';
    if (/(fail|error|blocked|失败|错误|阻塞)/.test(status)) return 'other';
    if (workflowLooksPaused(task.active_workflow)) return 'paused';
    // The confirm gate is the row even when the status word is still active
    // or the phase id contains "execute". Those keywords are the run, not a
    // reason to count a waiting user as in progress.
    if (task.active_workflow?.pending_review) return 'pending';
    if (/(running|execut|active|processing)/.test(raw)) return 'running';
    if (/(review|confirm|approval|pending|待)/.test(raw)) return 'pending';
    // A fatal gate or runtime failure is not a finished success, even when an
    // earlier turn already produced output.
    if (/(fail|error|blocked|失败|错误|阻塞)/.test(raw)) return 'other';
    if (/(complete|finish|success|done)/.test(raw) || task.has_output === true) return 'completed';
    return 'other';
}

/** Glyph shown beside a task-list row. Live execution wins over a stale
 * snapshot; a paused or pending bucket wins over a generic "in progress" tone.
 * TaskListStatusKind and the mark itself live in taskPlace so the cloud row
 * can reuse them. */
export type { TaskListStatusKind } from './taskPlace';

export function taskListStatusKind(input: {
    liveRunning?: boolean;
    bucket: TaskStatusBucket;
    tone?: TaskWorkflowStatusTone | null;
}): TaskListStatusKind {
    if (input.liveRunning) return 'running';
    // A finished workflow stays completed even when its phase name contains
    // "review" or "pause" and the bucket was filed from that phase.
    if (input.tone === 'success' || input.bucket === 'completed') return 'completed';
    if (input.bucket === 'paused') return 'paused';
    if (input.bucket === 'pending' || input.tone === 'warning') return 'pending';
    if (input.tone === 'danger') return 'failed';
    if (input.tone === 'neutral') return 'cancelled';
    if (input.tone === 'info' || input.bucket === 'running') return 'running';
    return 'idle';
}

/** Words that match the glyph. A paused row must not keep the generic
 * "in progress" snapshot label, and a pending bucket without a review
 * snapshot should say "needs action" rather than "in progress". */
function taskListStatusMarkLabel(
    kind: TaskListStatusKind,
    workflow: Pick<TaskWorkflowStatus, 'label' | 'tone'> | null | undefined,
    lang: string,
): string {
    if (kind === 'paused') return taskListStatusLabel('paused', lang);
    if (kind === 'pending' && workflow?.tone !== 'warning') return taskListStatusLabel('pending', lang);
    return workflow?.label || taskListStatusLabel(kind, lang);
}

/** Shared-with-me rows carry a share tag from the hub. */
export function isSharedTaskRow(task: Pick<TaskManagementItem, 'tags'>): boolean {
    return (task.tags || []).some(tag => /(shared|share|invite|共享|分享)/i.test(String(tag)));
}

/**
 * Precomputed match context for the currently visible AI assistant tab.
 * Building it once per identity change avoids re-coercing and re-deriving
 * the cloud workspace id for every task row on every classification pass.
 */
export type ActiveTaskRowMatchContext = {
    expertId: string;
    activePath: string;
    activeWorkspaceId: string;
};

function activeTaskRowMatchContext(active?: ActiveAssistantTaskIdentity | null): ActiveTaskRowMatchContext | null {
    const canonical = coerceActiveAssistantTask(active);
    if (!canonical) return null;
    const activePath = canonical.projectPath || '';
    return {
        expertId: canonical.expertId || '',
        activePath,
        activeWorkspaceId: canonical.cloudWorkspaceId || cloudWorkspaceIdFromPath(activePath),
    };
}

function matchesActiveTaskRowContext(
    proj: Pick<TaskManagementItem, 'project_path' | 'tags' | 'working_dir' | 'preview' | 'name'>,
    ctx: ActiveTaskRowMatchContext,
): boolean {
    const copied = isExplicitTaskCopy(proj.tags);
    const expertID = expertIDFromTaskTags(proj.tags);
    if (!copied && ctx.expertId) {
        if (expertID !== ctx.expertId) return false;
        // An expert tab is bound to one task. Older tasks of the same expert
        // keep their own project tabs and must not light up with it.
        if (ctx.activePath) {
            return normalizeProjectSessionPath(proj.project_path) === ctx.activePath;
        }
        return true;
    }
    // Expert rows stay bound to expert tabs even if a project tab shares a path.
    // A copy keeps the expert tag but owns an empty project chat, so it must
    // not light up with the original expert tab.
    if (!copied && expertID) return false;
    const target = normalizeProjectSessionPath(proj.project_path);
    if (target && target === ctx.activePath) return true;
    // A copy shares the source working directory. Matching that directory
    // would light up the copy while the source chat is the open tab.
    if (copied) return false;
    const workDir = normalizeProjectSessionPath(proj.working_dir);
    if (workDir && workDir === ctx.activePath) return true;
    // Resume points the tab at the cache, or at a file inside it. That path
    // is this workspace. A second task has its own directory, so the shared
    // cache must not select this row.
    const rowWorkspaceId = cloudWorkspaceIdFromTaskFields(proj);
    const activeCacheId = cloudWorkspaceIdFromPath(ctx.activePath);
    return !!rowWorkspaceId && !!activeCacheId && rowWorkspaceId === activeCacheId;
}

/** True when this durable task row is the currently visible AI assistant tab. */
export function isActiveTaskRow(
    proj: Pick<TaskManagementItem, 'project_path' | 'tags' | 'working_dir' | 'preview' | 'name'>,
    active?: ActiveAssistantTaskIdentity | null,
): boolean {
    const ctx = activeTaskRowMatchContext(active);
    if (!ctx) return false;
    return matchesActiveTaskRowContext(proj, ctx);
}

/** Signals the live-running matcher needs, in the shape App already holds.
 * Shared between the sidebar classification pass and countRunningTaskRows so
 * both count exactly the same rows as in progress. */
export type LiveRunningRowSignals = {
    busyTaskRuns?: { projectPaths: string[]; expertIds: string[] } | null;
    activeAssistantTaskRunning?: boolean;
    activeAssistantTask?: ActiveAssistantTaskIdentity | null;
};

export type LiveRunningRowContext = {
    busyPathSet: Set<string>;
    busyExpertSet: Set<string>;
    busyWorkspaceIdSet: Set<string>;
    activeRowContext: ActiveTaskRowMatchContext | null;
    activeAssistantTaskRunning: boolean;
    /**
     * Several rows can carry the same expert id. Only the newest one owns the
     * live expert session, so it is the row a busy expert id refers to.
     */
    isLiveExpertTask?: (task: TaskManagementItem) => boolean;
};

export function liveRunningRowContext(signals?: LiveRunningRowSignals | null): LiveRunningRowContext {
    const busyTaskRuns = signals?.busyTaskRuns;
    const busyWorkspaceIdSet = new Set<string>();
    for (const path of busyTaskRuns?.projectPaths || []) {
        const id = cloudWorkspaceIdFromPath(path);
        if (id) busyWorkspaceIdSet.add(id);
    }
    return {
        busyPathSet: new Set(busyTaskRuns?.projectPaths || []),
        busyExpertSet: new Set(busyTaskRuns?.expertIds || []),
        busyWorkspaceIdSet,
        activeRowContext: activeTaskRowMatchContext(signals?.activeAssistantTask),
        activeAssistantTaskRunning: signals?.activeAssistantTaskRunning === true,
    };
}

/** Live execution match for one durable row: the visible assistant tab's run
 * plus every detached busy run, matched by expert id, project/working path,
 * or cloud workspace id (mirrors isActiveTaskRow's binding rules). */
export function isLiveRunningTaskRow(task: TaskManagementItem, ctx: LiveRunningRowContext): boolean {
    if (ctx.activeAssistantTaskRunning && ctx.activeRowContext && matchesActiveTaskRowContext(task, ctx.activeRowContext)) return true;
    const copied = isExplicitTaskCopy(task.tags);
    if (!copied && ctx.busyExpertSet.size > 0) {
        const expertID = expertIDFromTaskTags(task.tags);
        if (expertID && ctx.busyExpertSet.has(expertID) && (ctx.isLiveExpertTask?.(task) ?? true)) return true;
    }
    if (ctx.busyPathSet.size > 0) {
        const target = normalizeProjectSessionPath(task.project_path);
        if (target && ctx.busyPathSet.has(target)) return true;
        if (!copied) {
            const workDir = normalizeProjectSessionPath(task.working_dir);
            if (workDir && ctx.busyPathSet.has(workDir)) return true;
        }
    }
    if (!copied && ctx.busyWorkspaceIdSet.size > 0) {
        const rowWorkspaceId = cloudWorkspaceIdFromTaskFields(task);
        if (rowWorkspaceId && ctx.busyWorkspaceIdSet.has(rowWorkspaceId)) return true;
    }
    return false;
}

/** Number of task rows that count as in progress: live-running rows plus
 * rows whose durable workflow snapshot still buckets as running. Counted
 * over the same visible rows the task list renders. The Windows taskbar
 * overlay includes this count. */
export function countRunningTaskRows(tasks: TaskManagementItem[], signals?: LiveRunningRowSignals | null): number {
    const livePaths = liveExpertTaskPaths(tasks);
    const ctx: LiveRunningRowContext = {
        ...liveRunningRowContext(signals),
        isLiveExpertTask: (task) => expertTaskIsLiveInMap(task, livePaths),
    };
    return visibleTaskRows(tasks).filter(task => isLiveRunningTaskRow(task, ctx) || taskStatusBucketFor(task) === 'running').length;
}

const textForLang = localizeText;

/** Task-list folders: chats stay in 会话, pure-coding environments in 编程.
 * Archive is a view over those tasks and is always rendered after them. */
export type TaskListFolderKind = 'session' | 'coding' | 'archive';
type MovableTaskListFolderKind = Exclude<TaskListFolderKind, 'archive'>;

export const TASK_FOLDER_COLLAPSE_STORAGE_KEY = 'maclaw.sidebar-task-folders.v1';
export const TASK_FOLDER_ORDER_STORAGE_KEY = 'maclaw.sidebar-task-folder-order.v1';
/** Task order keys the user moved into the Archive folder. */
export const TASK_ARCHIVE_STORAGE_KEY = 'maclaw.sidebar-task-archive.v1';
/** '1' once the user has expanded Archive. Absent means it stays collapsed. */
export const TASK_ARCHIVE_EXPANDED_STORAGE_KEY = 'maclaw.sidebar-task-archive-expanded.v1';

const TASK_LIST_FOLDER_KINDS: readonly MovableTaskListFolderKind[] = ['session', 'coding'];

const isMovableTaskFolderKind = (kind: unknown): kind is MovableTaskListFolderKind =>
    kind === 'session' || kind === 'coding';

/** Saved order of 会话 and 编程. Archive is never part of this order. */
export function normalizeTaskFolderOrder(order: readonly unknown[]): MovableTaskListFolderKind[] {
    const next: MovableTaskListFolderKind[] = [];
    const seen = new Set<MovableTaskListFolderKind>();
    for (const kind of order) {
        if (!isMovableTaskFolderKind(kind) || seen.has(kind)) continue;
        seen.add(kind);
        next.push(kind);
    }
    for (const kind of TASK_LIST_FOLDER_KINDS) {
        if (!seen.has(kind)) next.push(kind);
    }
    return next;
}

/** Move one folder onto another. Archive stays last and cannot be reordered. */
export function reorderTaskListFolders(
    order: readonly TaskListFolderKind[],
    from: TaskListFolderKind,
    to: TaskListFolderKind,
): MovableTaskListFolderKind[] {
    const base = normalizeTaskFolderOrder(order);
    if (from === 'archive' || to === 'archive') return base;
    const fromIndex = base.indexOf(from);
    const toIndex = base.indexOf(to);
    if (fromIndex < 0 || toIndex < 0 || fromIndex === toIndex) return base;
    const next = base.slice();
    next.splice(fromIndex, 1);
    next.splice(toIndex, 0, from);
    return next;
}

export function readTaskFolderOrder(): MovableTaskListFolderKind[] {
    if (typeof localStorage === 'undefined') return [...TASK_LIST_FOLDER_KINDS];
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_FOLDER_ORDER_STORAGE_KEY) || '[]');
        return normalizeTaskFolderOrder(Array.isArray(parsed) ? parsed : []);
    } catch {
        return [...TASK_LIST_FOLDER_KINDS];
    }
}

export function writeTaskFolderOrder(order: readonly TaskListFolderKind[]) {
    try {
        localStorage.setItem(TASK_FOLDER_ORDER_STORAGE_KEY, JSON.stringify(normalizeTaskFolderOrder(order)));
    } catch {
        // Private mode or a full quota should not block the in-memory order.
    }
}

type TaskFolderSource = {
    id?: string;
    name?: string;
    project_path?: string;
    tags?: string[];
    working_dir?: string;
    preview?: string;
};

/** Folder a task returns to when it leaves Archive. Tags decide; archive does not. */
export function taskHomeFolderKind(task: Pick<TaskManagementItem, 'tags'>): MovableTaskListFolderKind {
    return isPureCodingTaskTags(task.tags) ? 'coding' : 'session';
}

type WorkdirFolderTask = Pick<TaskManagementItem, 'tags' | 'working_dir' | 'execution_dir'>;

/** Session type for a new task opened from a directory folder.
 * 会话 and 编程 are already one type. Archive follows the tasks inside it;
 * a tie follows the first task. */
export function workdirFolderTaskType(kind: TaskListFolderKind, tasks: readonly WorkdirFolderTask[]): 'chat' | 'coding' {
    if (kind === 'coding') return 'coding';
    if (kind === 'session') return 'chat';
    let coding = 0;
    let session = 0;
    for (const task of tasks) {
        if (taskHomeFolderKind(task) === 'coding') coding += 1;
        else session += 1;
    }
    if (coding > session) return 'coding';
    if (session > coding) return 'chat';
    const first = tasks[0];
    return first && taskHomeFolderKind(first) === 'coding' ? 'coding' : 'chat';
}

/**
 * Seed for "新建任务" on a directory folder. The directory key decides the
 * workspace, not whichever row happens to sort first.
 * A cloud workspace cannot stay selected once the type is 编程 (the new-task
 * page drops it), so a cloud folder opens as a session on that workspace.
 * A remote folder is a coding task on that SSH directory.
 */
export function newTaskSeedForWorkdirFolder(input: {
    kind: TaskListFolderKind;
    directoryKey: string;
    directoryTitle?: string;
    tasks: readonly WorkdirFolderTask[];
    cloudName?: string;
}): NewTaskWizardSeed {
    const key = input.directoryKey;
    // Cloud and remote each have one creatable type. Counting tags there cannot change it.
    const taskType = key.startsWith('cloud:')
        ? 'chat'
        : key.startsWith('remote:')
            ? 'coding'
            : workdirFolderTaskType(input.kind, input.tasks);
    const seed: NewTaskWizardSeed = { taskType };
    if (key.startsWith('remote:')) {
        let partial: { host: string; port: number; user: string; workDir: string } | null = null;
        for (const task of input.tasks) {
            if (agentModeFromTaskTags(task.tags) !== 'remote_coding_dev') continue;
            const meta = remoteCodingMetaFromTaskTags(task.tags);
            if (!meta.host) continue;
            const candidate = { host: meta.host, port: meta.port, user: meta.user, workDir: meta.workDir };
            // Host, user, and directory are what creation requires. A row that
            // only has a host must not hide a later row that can actually connect.
            if (meta.user && meta.workDir) {
                seed.workspace = { kind: 'remote', remote: { ...candidate, password: '' } };
                return seed;
            }
            if (!partial) partial = candidate;
        }
        if (partial) seed.workspace = { kind: 'remote', remote: { ...partial, password: '' } };
        return seed;
    }
    if (key.startsWith('cloud:')) {
        const id = key.slice('cloud:'.length).trim();
        if (!id) return seed;
        const cloudName = String(input.cloudName || '').trim();
        seed.workspace = {
            kind: 'cloud',
            cloudWorkspaceId: id,
            ...(cloudName ? { cloudName } : {}),
        };
        return seed;
    }
    const titled = String(input.directoryTitle || '').trim();
    const fromTask = input.tasks
        .map(task => String(task.working_dir || task.execution_dir || '').trim())
        .find(path => path.length > 0) || '';
    const localPath = titled || fromTask;
    if (localPath && !isCloudWorkspacePath(localPath)) {
        seed.workspace = { kind: 'local', localPath };
    }
    return seed;
}

export function taskListFolderKind(task: TaskFolderSource, archivedKeys?: ReadonlySet<string>): TaskListFolderKind {
    // The usual list has nothing archived, so skip the key build on that path.
    if (archivedKeys && archivedKeys.size > 0 && archivedKeys.has(taskOrderKey(task))) return 'archive';
    return taskHomeFolderKind(task);
}

export function readArchivedTaskKeys(): Set<string> {
    if (typeof localStorage === 'undefined') return new Set();
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_ARCHIVE_STORAGE_KEY) || '[]');
        if (!Array.isArray(parsed)) return new Set();
        return new Set(parsed.filter((key): key is string => typeof key === 'string' && key.length > 0));
    } catch {
        return new Set();
    }
}

export function writeArchivedTaskKeys(keys: ReadonlySet<string>) {
    try {
        localStorage.setItem(TASK_ARCHIVE_STORAGE_KEY, JSON.stringify([...keys]));
    } catch {
        // Private mode or a full quota should not block the in-memory archive.
    }
}

export type TaskListFolderGroup<T> = { kind: TaskListFolderKind; tasks: T[] };

/** Preserve task order inside each folder. Empty folders are omitted.
 * Archive, when present, is always the last folder. */
export function groupTasksIntoFolders<T extends TaskFolderSource>(
    tasks: T[],
    order: readonly TaskListFolderKind[] = TASK_LIST_FOLDER_KINDS,
    archivedKeys?: ReadonlySet<string>,
): TaskListFolderGroup<T>[] {
    const buckets: Record<TaskListFolderKind, T[]> = { session: [], coding: [], archive: [] };
    for (const task of tasks) buckets[taskListFolderKind(task, archivedKeys)].push(task);
    const kinds: TaskListFolderKind[] = [...normalizeTaskFolderOrder(order), 'archive'];
    return kinds
        .filter(kind => buckets[kind].length > 0)
        .map(kind => ({ kind, tasks: buckets[kind] }));
}

/** Sidebar folder names stay on one line. A parent/name label keeps the directory itself. */
export const TASK_WORKDIR_FOLDER_LABEL_MAX = 18;

export function abbreviateTaskFolderLabel(name: string, max = TASK_WORKDIR_FOLDER_LABEL_MAX): string {
    const text = String(name || '').trim();
    const chars = Array.from(text);
    if (chars.length <= max) return text;
    if (max <= 1) return '…';
    const slash = text.lastIndexOf('/');
    if (slash > 0) {
        const leaf = Array.from(text.slice(slash));
        const headRoom = max - leaf.length - 1;
        if (headRoom > 0) return `${chars.slice(0, headRoom).join('')}…${leaf.join('')}`;
    }
    return `${chars.slice(0, max - 1).join('')}…`;
}

type TaskDirectorySource = Pick<TaskManagementItem, 'tags' | 'working_dir' | 'execution_dir' | 'project_path'>;

export type TaskWorkingDirectoryIdentity = {
    key: string;
    label: string;
    title: string;
};

const foldDirectoryKey = (path: string): string => normalizeProjectSessionPath(path).toLowerCase();

/** Shared working directory. The task record path is unique per row, so it
 * must not join copies that only share a project folder. */
function taskDirectoryPath(task: TaskDirectorySource): string {
    return String(task.working_dir || task.execution_dir || '').trim();
}

/** Ancestors plus the visible leaf. A `tasks/<slug>/workspace` row shows the slug,
 * so the chain must not treat `workspace` as that name. */
function directoryNameChain(path: string, leaf: string): string[] {
    const parts = path.trim().replace(/[\\/]+$/, '').split(/[\\/]/).filter(part => part && part !== '.');
    let ancestors = parts.slice(0, -1);
    if (parts.length >= 2 && parts[parts.length - 1].toLowerCase() !== leaf.toLowerCase()
        && parts[parts.length - 2].toLowerCase() === leaf.toLowerCase()) {
        ancestors = parts.slice(0, -2);
    }
    const body = ancestors.filter(part => part.toLowerCase() !== leaf.toLowerCase());
    return [...body, leaf];
}

/** Keep prepending path segments until folder names in this band are distinct. */
function disambiguateFolderLabels<T>(entries: TaskWorkdirEntry<T>[]): void {
    const folders: Array<{ folder: TaskWorkdirFolder<T>; chain: string[] }> = [];
    for (const entry of entries) {
        if (entry.kind !== 'folder') continue;
        folders.push({ folder: entry.folder, chain: directoryNameChain(entry.folder.title, entry.folder.label) });
    }
    if (folders.length < 2) return;
    const labels = folders.map(item => item.chain[item.chain.length - 1] || item.folder.label);
    const maxDepth = folders.reduce((depth, item) => Math.max(depth, item.chain.length), 1);
    for (let depth = 2; depth <= maxDepth; depth += 1) {
        const counts = new Map<string, number>();
        for (const label of labels) counts.set(label.toLowerCase(), (counts.get(label.toLowerCase()) || 0) + 1);
        let changed = false;
        folders.forEach((item, index) => {
            if ((counts.get(labels[index].toLowerCase()) || 0) < 2) return;
            if (item.chain.length < depth) return;
            const next = item.chain.slice(item.chain.length - depth).join('/');
            if (next === labels[index]) return;
            labels[index] = next;
            changed = true;
        });
        if (!changed) break;
    }
    folders.forEach((item, index) => {
        item.folder.label = labels[index];
    });
}

/** Identity of the working directory used to nest rows inside a type folder.
 * Session and coding stay apart because grouping runs on one type at a time.
 * Returns null when there is no directory to share. */
export function taskWorkingDirectoryIdentity(task: TaskDirectorySource): TaskWorkingDirectoryIdentity | null {
    if (isCloudWorkspaceTask(task)) {
        const id = cloudWorkspaceIdFromTaskFields(task);
        if (!id) return null;
        const path = String(task.working_dir || task.execution_dir || '').trim();
        const leaf = localWorkspaceFolderName(path) || id;
        return { key: `cloud:${id}`, label: leaf, title: path || id };
    }
    if (agentModeFromTaskTags(task.tags) === 'remote_coding_dev') {
        const meta = remoteCodingMetaFromTaskTags(task.tags);
        const dir = String(meta.workDir || '').trim();
        const host = String(meta.host || '').trim();
        if (!dir || !host) return null;
        const leaf = localWorkspaceFolderName(dir);
        if (!leaf) return null;
        return {
            key: `remote:${host.toLowerCase()}:${meta.port}:${foldDirectoryKey(dir)}`,
            label: leaf,
            title: remoteWorkspaceLocationLabel(host, dir, meta.port) || dir,
        };
    }
    const path = taskDirectoryPath(task);
    if (!path) return null;
    const folded = foldDirectoryKey(path);
    if (!folded) return null;
    const leaf = localWorkspaceFolderName(path);
    if (!leaf) return null;
    return { key: `local:${folded}`, label: leaf, title: path };
}

export type TaskWorkdirFolder<T> = {
    key: string;
    label: string;
    title: string;
    tasks: T[];
};

export type TaskWorkdirEntry<T> =
    | { kind: 'task'; task: T }
    | { kind: 'folder'; folder: TaskWorkdirFolder<T> };

function groupDirectoryBand<T extends TaskDirectorySource>(tasks: T[]): TaskWorkdirEntry<T>[] {
    const identities = tasks.map(task => taskWorkingDirectoryIdentity(task));
    const counts = new Map<string, number>();
    for (const identity of identities) {
        if (!identity) continue;
        counts.set(identity.key, (counts.get(identity.key) || 0) + 1);
    }
    const grouped = new Map<string, T[]>();
    const entries: TaskWorkdirEntry<T>[] = [];
    tasks.forEach((task, index) => {
        const identity = identities[index];
        if (!identity || (counts.get(identity.key) || 0) < 2) {
            entries.push({ kind: 'task', task });
            return;
        }
        let bucket = grouped.get(identity.key);
        if (!bucket) {
            bucket = [];
            grouped.set(identity.key, bucket);
            entries.push({
                kind: 'folder',
                folder: { key: identity.key, label: identity.label, title: identity.title, tasks: bucket },
            });
        }
        bucket.push(task);
    });
    disambiguateFolderLabels(entries);
    return entries;
}

/** Pull tasks that share a working directory into one folder, placed where
 * the first of them already sits. A directory with a single task stays a row.
 * Pin does not split the folder; layoutWorkdirEntries orders pins inside it. */
export function groupTasksByWorkingDirectory<T extends TaskDirectorySource>(tasks: T[]): TaskWorkdirEntry<T>[] {
    return groupDirectoryBand(tasks);
}

type WorkdirLayoutTask = TaskDirectorySource & {
    pinned?: boolean;
    id?: string;
    name?: string;
    preview?: string;
};

/** Older collapse entries split one directory into a pinned band and an unpinned band. */
const LEGACY_WORKDIR_SCOPE = /^(session|coding|archive):[01]:([\s\S]+)$/;

export function normalizeWorkdirScopeKey(key: string): string {
    const legacy = LEGACY_WORKDIR_SCOPE.exec(key);
    return legacy ? `${legacy[1]}:${legacy[2]}` : key;
}

/** Identifies one directory folder inside 会话, 编程, or 归档. Pin uses the same key.
 * Display-only kinds (the 最近任务 band) share the same namespace so their
 * expand state stays independent from the real folder's. */
export function taskWorkdirCollapseKey(kind: TaskListFolderKind | 'recent', directoryKey: string): string {
    return `${kind}:${directoryKey}`;
}

export const SIDEBAR_RECENT_TASK_COUNT_DEFAULT = 5;
export const SIDEBAR_RECENT_TASK_COUNT_MAX = 50;

/** recent_task_count config: unset/invalid means the default, 0 hides the band. */
export function normalizeRecentTaskCount(value: unknown): number {
    if (typeof value !== 'number' || !Number.isFinite(value)) return SIDEBAR_RECENT_TASK_COUNT_DEFAULT;
    return Math.max(0, Math.min(SIDEBAR_RECENT_TASK_COUNT_MAX, Math.floor(value)));
}

/** One row of the recency band: a task or a whole directory folder, tagged
 * with the real folder kind it came from so context-menu actions (new task,
 * pin) still address the group under 会话/编程. */
export type SidebarRecentEntry<T> = TaskWorkdirEntry<T> & { sourceKind?: TaskListFolderKind };

/** Folder shape the list actually renders: the real kind folders plus the
 * display-only 最近任务 band prepended on top. */
export type SidebarTaskFolderView<T> = {
    kind: TaskListFolderKind | 'recent';
    tasks: T[];
    entries: SidebarRecentEntry<T>[];
    /** Head count override; the recency band shows entry count, not member count. */
    count?: number;
};

const RECENT_TASK_FOLDER_COLLAPSED_KEY = 'maclaw.sidebar-recent-folder-collapsed.v1';

const readRecentTaskFolderCollapsed = (): boolean => {
    if (typeof localStorage === 'undefined') return false;
    try {
        return localStorage.getItem(RECENT_TASK_FOLDER_COLLAPSED_KEY) === '1';
    } catch {
        return false;
    }
};

const writeRecentTaskFolderCollapsed = (collapsed: boolean) => {
    try {
        localStorage.setItem(RECENT_TASK_FOLDER_COLLAPSED_KEY, collapsed ? '1' : '0');
    } catch {
        // Private mode or a full quota should not block the toggle.
    }
};

function orderTasksInsideWorkdir<T extends WorkdirLayoutTask>(tasks: T[], saved: ReadonlySet<string> | null): T[] {
    const fresh = (task: T) => !!saved && saved.size > 0 && !saved.has(taskOrderKey(task));
    // Pinned rows lead. A task created after the saved order leads its own band.
    const rank = (task: T) => (task.pinned ? 0 : 2) + (fresh(task) ? 0 : 1);
    return tasks
        .map((task, index) => ({ task, index, rank: rank(task) }))
        .sort((a, b) => a.rank - b.rank || a.index - b.index)
        .map(item => item.task);
}

/** Put each directory's tasks back into one block at the member that decides
 * the folder's place. A pinned member, or a task created after the saved
 * order, does not drag the folder up. */
function coalesceWorkdirTasks<T extends WorkdirLayoutTask>(tasks: T[], saved: ReadonlySet<string>): T[] {
    const identities = tasks.map(task => taskWorkingDirectoryIdentity(task));
    const counts = new Map<string, number>();
    for (const identity of identities) {
        if (identity) counts.set(identity.key, (counts.get(identity.key) || 0) + 1);
    }
    const members = new Map<string, T[]>();
    tasks.forEach((task, index) => {
        const identity = identities[index];
        if (!identity || (counts.get(identity.key) || 0) < 2) return;
        const list = members.get(identity.key);
        if (list) list.push(task);
        else members.set(identity.key, [task]);
    });
    const anchorKey = new Map<string, string>();
    for (const [dir, list] of members) {
        const known = list.filter(task => saved.has(taskOrderKey(task)));
        const pool = known.length ? known : list;
        const anchor = pool.find(task => !task.pinned) || pool[0];
        anchorKey.set(dir, taskOrderKey(anchor));
    }
    const emitted = new Set<string>();
    const coalesced: T[] = [];
    tasks.forEach((task, index) => {
        const identity = identities[index];
        if (!identity || (counts.get(identity.key) || 0) < 2) {
            coalesced.push(task);
            return;
        }
        if (emitted.has(identity.key)) return;
        if (taskOrderKey(task) !== anchorKey.get(identity.key)) return;
        emitted.add(identity.key);
        coalesced.push(...(members.get(identity.key) || []));
    });
    for (const [dir, list] of members) {
        if (!emitted.has(dir)) coalesced.push(...list);
    }
    return coalesced;
}

/** Group a category, then lift pins. A pinned task inside a directory folder
 * stays there. A pinned folder shares the top band with pinned tasks that are
 * not in a folder. When `savedOrder` is set, a new task does not drag its folder
 * up with it; the folder stays on the member the user already placed. */
export function layoutWorkdirEntries<T extends WorkdirLayoutTask>(
    tasks: T[],
    kind: TaskListFolderKind,
    pinnedFolderKeys: ReadonlySet<string>,
    savedOrder?: readonly string[],
): TaskWorkdirEntry<T>[] {
    const saved = savedOrder && savedOrder.length ? new Set(savedOrder) : null;
    const grouped = groupTasksByWorkingDirectory(saved ? coalesceWorkdirTasks(tasks, saved) : tasks);
    const ordered = grouped.map(entry => {
        if (entry.kind !== 'folder') return entry;
        return {
            ...entry,
            folder: { ...entry.folder, tasks: orderTasksInsideWorkdir(entry.folder.tasks, saved) },
        };
    });
    const topPinned = (entry: TaskWorkdirEntry<T>) => entry.kind === 'folder'
        ? pinnedFolderKeys.has(taskWorkdirCollapseKey(kind, entry.folder.key))
        : !!entry.task.pinned;
    const pins = ordered.filter(topPinned);
    if (!pins.length) return ordered;
    return [...pins, ...ordered.filter(entry => !topPinned(entry))];
}

/** Flat task keys in the order the sidebar actually shows. */
export function flattenLayoutTaskKeys<T extends WorkdirLayoutTask>(
    tasks: T[],
    folderOrder: readonly TaskListFolderKind[],
    archivedKeys: ReadonlySet<string> | undefined,
    pinnedFolderKeys: ReadonlySet<string>,
    savedOrder?: readonly string[],
): string[] {
    return groupTasksIntoFolders(tasks, folderOrder, archivedKeys).flatMap(folder => (
        layoutWorkdirEntries(folder.tasks, folder.kind, pinnedFolderKeys, savedOrder).flatMap(entry => (
            entry.kind === 'folder' ? entry.folder.tasks.map(task => taskOrderKey(task)) : [taskOrderKey(entry.task)]
        ))
    ));
}

export function taskWorkdirFolderLabel(
    folder: Pick<TaskWorkdirFolder<unknown>, 'key' | 'label'>,
    workspaceNameById?: Map<string, string>,
): string {
    let name = folder.label;
    if (folder.key.startsWith('cloud:')) {
        const id = folder.key.slice('cloud:'.length);
        const named = (workspaceNameById?.get(id) || lookupCloudWorkspaceDisplayName(id) || '').trim();
        if (named) name = named;
    }
    return abbreviateTaskFolderLabel(name);
}

export const TASK_WORKDIR_COLLAPSE_STORAGE_KEY = 'maclaw.sidebar-task-workdir-folders.v1';

export function readCollapsedWorkdirFolders(): Set<string> {
    if (typeof localStorage === 'undefined') return new Set();
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY) || '[]');
        if (!Array.isArray(parsed)) return new Set();
        return new Set(parsed.filter((item): item is string => typeof item === 'string' && item.length > 0).map(normalizeWorkdirScopeKey));
    } catch {
        return new Set();
    }
}

export function writeCollapsedWorkdirFolders(keys: ReadonlySet<string>) {
    try {
        localStorage.setItem(TASK_WORKDIR_COLLAPSE_STORAGE_KEY, JSON.stringify([...keys]));
    } catch {
        // Private mode or a full quota should not block the in-memory collapse.
    }
}

export const TASK_WORKDIR_PIN_STORAGE_KEY = 'maclaw.sidebar-task-workdir-pins.v1';
export const TASK_WORKDIR_PIN_RESTORE_STORAGE_KEY = 'maclaw.sidebar-task-workdir-pin-restore.v1';

type WorkdirPinRestore = { before: string[]; after: string[] };

function taskOrderKeysFrom(value: unknown): string[] | null {
    if (!Array.isArray(value)) return null;
    return value.filter((key): key is string => typeof key === 'string');
}

function sameTaskOrder(left: readonly string[], right: readonly string[]): boolean {
    if (left.length !== right.length) return false;
    for (let i = 0; i < left.length; i += 1) {
        if (left[i] !== right[i]) return false;
    }
    return true;
}

function readWorkdirPinRestore(): Record<string, WorkdirPinRestore> {
    if (typeof localStorage === 'undefined') return {};
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_WORKDIR_PIN_RESTORE_STORAGE_KEY) || '{}');
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
        const restore: Record<string, WorkdirPinRestore> = {};
        for (const [scope, entry] of Object.entries(parsed as Record<string, unknown>)) {
            if (!entry || typeof entry !== 'object' || Array.isArray(entry)) continue;
            const record = entry as { before?: unknown; after?: unknown };
            const before = taskOrderKeysFrom(record.before);
            const after = taskOrderKeysFrom(record.after);
            if (!before || !after) continue;
            restore[scope] = { before, after };
        }
        return restore;
    } catch {
        return {};
    }
}

function writeWorkdirPinRestore(value: Record<string, WorkdirPinRestore>) {
    try {
        if (!Object.keys(value).length) localStorage.removeItem(TASK_WORKDIR_PIN_RESTORE_STORAGE_KEY);
        else localStorage.setItem(TASK_WORKDIR_PIN_RESTORE_STORAGE_KEY, JSON.stringify(value));
    } catch {
        // Private mode or a full quota should not block unpin.
    }
}

export function readPinnedWorkdirFolders(): Set<string> {
    if (typeof localStorage === 'undefined') return new Set();
    try {
        const parsed = JSON.parse(localStorage.getItem(TASK_WORKDIR_PIN_STORAGE_KEY) || '[]');
        if (!Array.isArray(parsed)) return new Set();
        return new Set(parsed.filter((item): item is string => typeof item === 'string' && item.length > 0).map(normalizeWorkdirScopeKey));
    } catch {
        return new Set();
    }
}

export function writePinnedWorkdirFolders(keys: ReadonlySet<string>) {
    try {
        localStorage.setItem(TASK_WORKDIR_PIN_STORAGE_KEY, JSON.stringify([...keys]));
    } catch {
        // Private mode or a full quota should not block the in-memory pin.
    }
}

export function taskListFolderLabel(kind: TaskListFolderKind, lang: string): string {
    if (kind === 'archive') return textForLang(lang, 'Archive', '归档', '歸檔');
    if (kind === 'coding') return textForLang(lang, 'Coding', '编程', '程式');
    return textForLang(lang, 'Sessions', '会话', '工作階段');
}

const isArchiveFolderExpanded = (): boolean => {
    if (typeof localStorage === 'undefined') return false;
    try {
        return localStorage.getItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY) === '1';
    } catch {
        return false;
    }
};

export function readCollapsedTaskFolders(): Set<TaskListFolderKind> {
    const collapsed = new Set<TaskListFolderKind>();
    if (typeof localStorage !== 'undefined') {
        try {
            const parsed = JSON.parse(localStorage.getItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY) || '[]');
            if (Array.isArray(parsed)) {
                for (const kind of parsed) {
                    if (isMovableTaskFolderKind(kind)) collapsed.add(kind);
                }
            }
        } catch {
            // Ignore a broken value and keep 会话 and 编程 open.
        }
    }
    // Archive stays collapsed until the user expands it. The older collapse
    // list never recorded that choice, so a missing flag means collapsed.
    if (!isArchiveFolderExpanded()) collapsed.add('archive');
    return collapsed;
}

export function writeCollapsedTaskFolders(kinds: ReadonlySet<TaskListFolderKind>) {
    try {
        const movable = [...kinds].filter(isMovableTaskFolderKind);
        localStorage.setItem(TASK_FOLDER_COLLAPSE_STORAGE_KEY, JSON.stringify(movable));
        localStorage.setItem(TASK_ARCHIVE_EXPANDED_STORAGE_KEY, kinds.has('archive') ? '0' : '1');
    } catch {
        // Private mode or a full quota should not block the in-memory collapse.
    }
}

const newCloudWorkspaceActionLabel = (lang: string, creating: boolean) => (
    creating
        ? textForLang(lang, 'Creating…', '正在创建…', '正在建立…')
        : textForLang(lang, 'New cloud workspace', '新建云端工作区', '新建雲端工作區')
);

type TaskContextMenuIconName = 'rename' | 'new' | 'copy' | 'browse' | 'share' | 'ssh' | 'cloud' | 'local' | 'pin' | 'archive' | 'restore' | 'remove' | 'stop' | 'download' | 'upload';

type TaskContextMenuItem = {
    label: string;
    icon: TaskContextMenuIconName;
    action: () => void | Promise<void>;
    disabled?: boolean;
    title?: string;
    testId?: string;
    danger?: boolean;
};

const TaskContextMenuIcon = ({ name }: { name: TaskContextMenuIconName }) => (
    <svg width="15" height="15" viewBox="0 0 24 24" aria-hidden="true" focusable="false" className="stsm-svg-block">
        {name === 'rename' && (
            <>
                <path {...TASK_ICON_PROPS} d="M4 20h4L19.5 8.5 15.5 4.5 4 16v4z" />
                <path {...TASK_ICON_PROPS} d="m13.2 6.8 4 4" />
            </>
        )}
        {name === 'copy' && (
            <>
                <rect {...TASK_ICON_PROPS} x="8" y="8" width="11" height="12" rx="1.6" />
                <path {...TASK_ICON_PROPS} d="M6 15.5V5.6A1.6 1.6 0 0 1 7.6 4H16" />
            </>
        )}
        {name === 'new' && (
            <>
                <path {...TASK_ICON_PROPS} d="M12 5v14" />
                <path {...TASK_ICON_PROPS} d="M5 12h14" />
            </>
        )}
        {name === 'browse' && (
            <>
                <path {...TASK_ICON_PROPS} d="M3.5 8.2V18a1.6 1.6 0 0 0 1.6 1.6h13.8a1.6 1.6 0 0 0 1.6-1.6V9.4a1.6 1.6 0 0 0-1.6-1.6h-6.8L10.2 5.6H5.1a1.6 1.6 0 0 0-1.6 1.6z" />
                <path {...TASK_ICON_PROPS} d="M5.6 10.6h12.8" />
            </>
        )}
        {name === 'share' && (
            <>
                <circle {...TASK_ICON_PROPS} cx="18" cy="5.5" r="2.15" />
                <circle {...TASK_ICON_PROPS} cx="6" cy="12" r="2.15" />
                <circle {...TASK_ICON_PROPS} cx="18" cy="18.5" r="2.15" />
                <path {...TASK_ICON_PROPS} d="M8.05 10.95 15.9 6.7" />
                <path {...TASK_ICON_PROPS} d="M8.05 13.05 15.9 17.3" />
            </>
        )}
        {name === 'ssh' && (
            <>
                <rect {...TASK_ICON_PROPS} x="3" y="4.5" width="18" height="15" rx="2" />
                <path {...TASK_ICON_PROPS} d="m7.5 9.5 3 2.5-3 2.5" />
                <path {...TASK_ICON_PROPS} d="M13 14.5h4" />
            </>
        )}
        {name === 'cloud' && (
            <>
                <path {...TASK_ICON_PROPS} d="M8 13.6h8.4a2.9 2.9 0 0 0 .25-5.8 4.4 4.4 0 0 0-8.4 1.3 2.6 2.6 0 0 0-.25 4.5z" />
                <path {...TASK_ICON_PROPS} d="M12 16.2v5" />
                <path {...TASK_ICON_PROPS} d="m9.2 18.6 2.8-2.8 2.8 2.8" />
            </>
        )}
        {name === 'local' && (
            <>
                <rect {...TASK_ICON_PROPS} x="3" y="4" width="18" height="12" rx="2" />
                <path {...TASK_ICON_PROPS} d="M8 20h8" />
                <path {...TASK_ICON_PROPS} d="M12 16v4" />
            </>
        )}
        {name === 'pin' && (
            <>
                <path {...TASK_ICON_PROPS} d="M15 4 20 9" />
                <path {...TASK_ICON_PROPS} d="M14 10 8 16" />
                <path {...TASK_ICON_PROPS} d="M5 19 8 16" />
                <path {...TASK_ICON_PROPS} d="M8.5 5.5 18.5 15.5" />
                <path {...TASK_ICON_PROPS} d="M10 4 20 14" />
            </>
        )}
        {name === 'archive' && (
            <>
                <path {...TASK_ICON_PROPS} d="M4 7.5h16" />
                <path {...TASK_ICON_PROPS} d="M6 7.5V18a1.5 1.5 0 0 0 1.5 1.5h9A1.5 1.5 0 0 0 18 18V7.5" />
                <path {...TASK_ICON_PROPS} d="M9.5 11.5h5" />
                <path {...TASK_ICON_PROPS} d="M4.5 4.5h15v3h-15z" />
            </>
        )}
        {name === 'restore' && (
            <>
                <path {...TASK_ICON_PROPS} d="M4 14.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19v-4.5" />
                <path {...TASK_ICON_PROPS} d="M12 15.5V4.5" />
                <path {...TASK_ICON_PROPS} d="m8 8.2 4-3.7 4 3.7" />
            </>
        )}
        {name === 'remove' && (
            <>
                <path {...TASK_ICON_PROPS} d="M4.5 7h15" />
                <path {...TASK_ICON_PROPS} d="M9.2 7V4.8h5.6V7" />
                <path {...TASK_ICON_PROPS} d="M7.4 7.2 8.4 19.2h7.2l1-12" />
                <path {...TASK_ICON_PROPS} d="M10.2 10.6v5.2" />
                <path {...TASK_ICON_PROPS} d="M13.8 10.6v5.2" />
            </>
        )}
        {name === 'stop' && (
            <rect {...TASK_ICON_PROPS} x="6" y="6" width="12" height="12" rx="2" />
        )}
        {name === 'download' && (
            <>
                <path {...TASK_ICON_PROPS} d="M12 4v10" />
                <path {...TASK_ICON_PROPS} d="m8.2 10.8 3.8 3.8 3.8-3.8" />
                <path {...TASK_ICON_PROPS} d="M4.5 15.5v3.2a1.6 1.6 0 0 0 1.6 1.6h11.8a1.6 1.6 0 0 0 1.6-1.6v-3.2" />
            </>
        )}
        {name === 'upload' && (
            <>
                <path {...TASK_ICON_PROPS} d="M12 14V4.6" />
                <path {...TASK_ICON_PROPS} d="m8.2 8.4 3.8-3.8 3.8 3.8" />
                <path {...TASK_ICON_PROPS} d="M4.5 15.5v3.2a1.6 1.6 0 0 0 1.6 1.6h11.8a1.6 1.6 0 0 0 1.6-1.6v-3.2" />
            </>
        )}
    </svg>
);

const contextMenuPosition = (x: number, y: number, itemCount: number): { left: number; top: number } => {
    const viewportWidth = typeof window === 'undefined' ? 1280 : Math.max(0, window.innerWidth || 1280);
    const viewportHeight = typeof window === 'undefined' ? 720 : Math.max(0, window.innerHeight || 720);
    // Size the reserve from the items actually shown. Archive's short menu
    // would otherwise be pushed a full menu-height above the pointer.
    const menuHeight = Math.min(viewportHeight - 16, 8 + Math.max(1, itemCount) * 32);
    return {
        left: Math.max(8, Math.min(Number(x) || 8, Math.max(8, viewportWidth - 184))),
        top: Math.max(8, Math.min(Number(y) || 8, Math.max(8, viewportHeight - menuHeight))),
    };
};

function buildTaskContextMenuItems(opts: {
    lang: string;
    menu: NonNullable<TaskContextMenu>;
    setRenamingTaskPath: (path: string | null) => void;
    setRenameValue: (value: string) => void;
    setTaskContextMenu: (menu: TaskContextMenu) => void;
    pinTask: (projectPath: string, pinned: boolean) => Promise<unknown>;
    onNewTaskFromTask?: (menu: NonNullable<TaskContextMenu>) => void | Promise<void>;
    onDuplicateTask?: (menu: NonNullable<TaskContextMenu>) => void | Promise<void>;
    confirmRemoveTask: (menu: NonNullable<TaskContextMenu>) => void | Promise<void>;
    refreshTasks: () => void;
    openEditRemoteDialog: (projectPath: string, name: string, tags?: string[]) => void | Promise<void>;
    browseCloudWorkspace?: (workspaceId: string, projectPath?: string, tags?: string[], workingDir?: string) => void | Promise<void>;
    allowCloudWorkspaceBrowse?: boolean;
    onShareCloudWorkspace?: (workspaceId: string, name: string) => void;
    /**
     * Starts "转移到云端" for an ordinary local task. Cloud workspace rows and
     * remote-coding rows are not convertible: their files are not on this computer.
     */
    onTransferTask?: (menu: NonNullable<TaskContextMenu>, direction: TaskTransferDirection) => void;
    /** Tenant switch for cloud Agents. The move item stays hidden until this is known. */
    allowCloudAgentTransfer?: boolean;
    /** Moves the task into or out of the Archive folder. */
    onArchiveTask?: (menu: NonNullable<TaskContextMenu>, archived: boolean) => void;
    /** Set while a remote machine tab is selected. View hides mutations. Operate keeps rename and pin. */
    remotePermission?: 'view' | 'operate';
    /** True when this rename must stay on the remote machine even if the tab changes before blur. */
    markRenameScope?: (remote: boolean) => void;
    /** Remembers which visible row was clicked before both copies mount a field. */
    prepareRename?: (menu: NonNullable<TaskContextMenu>) => void;
}): TaskContextMenuItem[] {
    const {
        lang, menu, setRenamingTaskPath, setRenameValue,
        setTaskContextMenu, pinTask, onNewTaskFromTask, onDuplicateTask, confirmRemoveTask, refreshTasks, openEditRemoteDialog, browseCloudWorkspace, allowCloudWorkspaceBrowse, onShareCloudWorkspace, onTransferTask, allowCloudAgentTransfer, onArchiveTask,
    } = opts;
    // Delete matches the other rows: confirm, then hide the task and drop its
    // archive key. The menu close lives in confirmRemoveTask.
    const removeItem: TaskContextMenuItem = {
        label: textForLang(lang, 'Remove', '删除', '刪除'),
        icon: 'remove',
        danger: true,
        testId: 'task-context-remove',
        action: () => {
            void confirmRemoveTask(menu);
        },
    };
    // An archived row can go back or be deleted. Its home folder is still the
    // one its tags decide (会话 or 编程).
    if (opts.remotePermission === 'view') return [];
    if (menu.archived) {
        if (opts.remotePermission) return [];
        return [{
            label: textForLang(lang, 'Restore', '恢复', '恢復'),
            icon: 'restore',
            testId: 'task-context-restore',
            title: textForLang(lang, 'Move this task back to its original folder', '把该任务恢复到原来的文件夹', '把該任務恢復到原來的資料夾'),
            action: () => {
                setTaskContextMenu(null);
                onArchiveTask?.(menu, false);
            },
        }, removeItem];
    }
    const receivedReadShare = cloudWorkspaceSharePermissionFromTags(menu.tags) === 'read';
    const items: TaskContextMenuItem[] = [
        {
            label: textForLang(lang, 'Rename', '重命名', '重命名'),
            icon: 'rename',
            testId: 'task-context-rename',
            action: () => {
                // Remember where the rename started. Blur can run after the
                // machine tab has already changed, and that must not rename a
                // local task that happens to use the same path.
                opts.markRenameScope?.(opts.remotePermission === 'operate');
                // 最近任务 lists the same project path again. Two autoFocused
                // fields fight, and the one that loses focus cancels the rename
                // before the title ever looks editable.
                opts.prepareRename?.(menu);
                setRenamingTaskPath(menu.projectPath);
                setRenameValue((menu.storedName || menu.name).trim());
                setTaskContextMenu(null);
            },
        },
        {
            label: textForLang(lang, 'New task', '新任务', '新任務'),
            icon: 'new',
            testId: 'task-context-new-task',
            title: textForLang(lang, 'Create a new task with this task type, folder, and expert', '用该任务的任务类型、工作目录和专家新建任务', '用該任務的任務類型、工作目錄和專家新建任務'),
            action: () => {
                setTaskContextMenu(null);
                void onNewTaskFromTask?.(menu);
            },
        },
        {
            label: receivedReadShare
                ? textForLang(lang, 'Copy as local task', '复制为本地任务', '複製為本機任務')
                : textForLang(lang, 'Copy', '复制', '複製'),
            icon: 'copy',
            testId: 'task-context-copy',
            title: receivedReadShare
                ? textForLang(lang, 'Copy the conversation and files into a local task you can continue. The shared task stays read-only.', '复制会话与产物为本机任务，可在副本上继续。共享任务仍只读。', '複製會話與產物為本機任務，可在副本上繼續。共享任務仍唯讀。')
                : textForLang(lang, 'Fork this task: same settings and the full chat history', '复制并分叉该任务：配置与会话历史一并复制', '複製並分叉該任務：設定與會話歷史一併複製'),
            action: () => {
                setTaskContextMenu(null);
                void onDuplicateTask?.(menu);
            },
        },
    ];
    // A persisted cloud tag is the durable identity.  Prefer it over a stale
    // working-dir suffix so Browse can resolve the current cache when a task
    // was restored from an old local mount.
    const cloudWorkspaceId = cloudWorkspaceIdFromTags(menu.tags)
        || cloudWorkspaceIdFromTaskFields({
        tags: menu.tags,
        project_path: menu.projectPath,
        working_dir: menu.workingDir,
    });
    if (cloudWorkspaceId && allowCloudWorkspaceBrowse !== false) {
        items.push({
            label: textForLang(lang, 'Browse', '浏览', '瀏覽'),
            icon: 'browse',
            testId: 'task-context-browse-cloud',
            title: textForLang(lang, 'Pull remote files and open the in-app cloud file browser', '拉取远程文件并在右侧浏览区打开', '拉取遠端檔案並在右側瀏覽區開啟'),
            action: () => {
                setTaskContextMenu(null);
                void browseCloudWorkspace?.(cloudWorkspaceId, menu.projectPath, menu.tags, menu.workingDir);
            },
        });
        if (onShareCloudWorkspace && !cloudWorkspaceSharePermissionFromTags(menu.tags)) {
            items.push({
                label: textForLang(lang, 'Share…', '分享…', '分享…'),
                icon: 'share',
                testId: 'task-context-share-cloud',
                title: textForLang(lang, 'Create a share link for this cloud workspace', '为该云端工作区生成分享链接', '為該雲端工作區產生分享連結'),
                action: () => {
                    setTaskContextMenu(null);
                    onShareCloudWorkspace(cloudWorkspaceId, menu.name);
                },
            });
        }
    }
    if (menu.isRemoteCoding) {
        items.push({
            label: textForLang(lang, 'Edit remote SSH…', '编辑远程 SSH…', '編輯遠端 SSH…'),
            icon: 'ssh',
            testId: 'task-context-edit-remote-ssh',
            action: () => { setTaskContextMenu(null); void openEditRemoteDialog(menu.projectPath, menu.name, menu.tags); },
        });
    }
    // Ordinary local tasks convert into a cloud Agent. A cloud workspace row
    // keeps its own files on the Hub workspace, and a remote-coding row's files
    // are on the SSH host, so neither can be uploaded from this computer.
    if (onTransferTask && allowCloudAgentTransfer && !cloudWorkspaceId && !menu.isRemoteCoding) {
        items.push({
            label: textForLang(lang, 'Move to cloud…', '转移到云端…', '轉移到雲端…'),
            icon: 'cloud',
            testId: 'task-context-move-to-cloud',
            title: textForLang(
                lang,
                'Copy this task and its working-directory files into a cloud Agent. You can keep the original task, or move the files and remove it.',
                '把该任务及其工作目录中的文件复制到一个云端 Agent。可保留原任务，或移动文件并删除原任务。',
                '把該任務及其工作目錄中的檔案複製到一個雲端 Agent。可保留原任務，或移動檔案並刪除原任務。',
            ),
            action: () => onTransferTask(menu, 'to-cloud'),
        });
    }
    items.push({
        label: menu.pinned
            ? textForLang(lang, 'Unpin', '取消置顶', '取消置頂')
            : textForLang(lang, 'Pin', '置顶', '置頂'),
        icon: 'pin',
        action: async () => {
            await pinTask(menu.projectPath, !menu.pinned);
            if (!opts.remotePermission) refreshTasks();
            setTaskContextMenu(null);
        },
    });
    items.push({
        label: textForLang(lang, 'Archive', '归档', '歸檔'),
        icon: 'archive',
        testId: 'task-context-archive',
        title: textForLang(lang, 'Move this task into the Archive folder', '把该任务移到归档文件夹', '把該任務移到歸檔資料夾'),
        action: () => {
            setTaskContextMenu(null);
            onArchiveTask?.(menu, true);
        },
    });
    items.push(removeItem);
    if (opts.remotePermission === 'operate') {
        return items.filter(item => item.icon === 'rename' || item.icon === 'pin');
    }
    return items;
}
// Must sit above existing fixed dropdowns/overlays that use z-index 99999.
const TASK_CREATE_DIALOG_Z_INDEX = 100000;

const getPortalThemeMode = (themeMode?: 'light' | 'dark') => (
    themeMode || document.getElementById('App')?.getAttribute('data-ai-theme') || undefined
);

const getPortalDarkScheme = () => (
    document.getElementById('App')?.getAttribute('data-ai-dark-scheme') || undefined
);

const getPortalLightScheme = () => (
    document.getElementById('App')?.getAttribute('data-ai-light-scheme') || undefined
);

const normalizeTaskCommandInput = (value?: string | null) => {
    // Preserve newlines (multi-line task commands), only collapse horizontal whitespace per line
    const lines = (value || '').split('\n').map(line => line.trim().replace(/[ \t]+/g, ' '));
    // Remove leading/trailing empty lines, collapse 3+ consecutive empty lines to 2
    const trimmed = lines.join('\n').trim().replace(/\n{3,}/g, '\n\n');
    // Limit characters (UTF-16 code units, consistent with HTML maxLength)
    return trimmed.slice(0, CODING_TASK_COMMAND_MAX_LEN);
};

/** An empty port means the conventional SSH port; malformed input must not silently become 22. */
const parseRemotePort = (value: string): number | null => {
    const trimmed = value.trim();
    if (!trimmed) return 22;
    if (!/^\d+$/.test(trimmed)) return null;
    const port = Number(trimmed);
    return Number.isInteger(port) && port > 0 && port < 65536 ? port : null;
};

const generatedTaskTitle = (lang: string, mode: '' | 'coding_dev' | 'remote_coding_dev', cloud = false) => {
    if (cloud) return textForLang(lang, 'New cloud workspace task', '新建云端工作区任务', '新建雲端工作區任務');
    if (mode === 'coding_dev') return textForLang(lang, 'New local coding task', '新建本地编程任务', '新建本機程式任務');
    if (mode === 'remote_coding_dev') return textForLang(lang, 'New remote coding task', '新建远程编程任务', '新建遠端程式任務');
    return textForLang(lang, 'New task', '新建任务', '新建任務');
};

type CloudWorkspaceLease = {
    held?: boolean;
    machine_id?: string;
    machine_name?: string;
    is_self?: boolean;
    expires_at?: string;
};

type CloudWorkspaceRow = {
    id?: string;
    name?: string;
    used_bytes?: number;
    logical_bytes?: number;
    retained_bytes?: number;
    snapshot_retained_bytes?: number;
    updated_at?: string;
    lease_in_use?: boolean;
    lease_holder?: string;
    reconcile_required?: boolean;
    reconcile_reason?: string;
    lease?: CloudWorkspaceLease;
};

type CloudWorkspaceDeletedRow = {
    id?: string;
    name?: string;
    used_bytes?: number;
    updated_at?: string;
    deleted_at?: string;
    purge_after?: string;
};

type CloudEntitlementState = {
    enabled?: boolean;
    hub_unavailable?: boolean;
    banner?: string;
    reason?: string;
    quota?: number;
    used?: number;
    workspaces?: CloudWorkspaceRow[];
    deleted?: CloudWorkspaceDeletedRow[];
};

const cloudWorkspaceText = (value: unknown, ...keys: string[]): string => {
    if (!value || typeof value !== 'object') return '';
    const row = value as Record<string, unknown>;
    for (const key of keys) {
        const item = row[key];
        if (typeof item === 'string' && item.trim()) return item;
    }
    return '';
};

const cloudWorkspaceNumber = (value: unknown, ...keys: string[]): number => {
    if (!value || typeof value !== 'object') return 0;
    const row = value as Record<string, unknown>;
    for (const key of keys) {
        const item = row[key];
        if (typeof item === 'number' && Number.isFinite(item)) return item;
        if (typeof item === 'string' && item.trim()) {
            const parsed = Number(item);
            if (Number.isFinite(parsed)) return parsed;
        }
    }
    return 0;
};

const cloudWorkspaceFlag = (value: unknown, ...keys: string[]): boolean => {
    if (!value || typeof value !== 'object') return false;
    const row = value as Record<string, unknown>;
    return keys.some(key => row[key] === true);
};

const cloudWorkspaceList = (value: unknown, ...keys: string[]): unknown[] => {
    if (!value || typeof value !== 'object') return [];
    const row = value as Record<string, unknown>;
    for (const key of keys) {
        const item = row[key];
        if (Array.isArray(item)) return item;
    }
    return [];
};

const asCloudWorkspaceRow = (value: unknown): CloudWorkspaceRow | null => {
    if (!value || typeof value !== 'object') return null;
    const row = value as CloudWorkspaceRow;
    const id = cloudWorkspaceText(row, 'id', 'ID').trim();
    if (!id) return null;
    let leaseInUse = cloudWorkspaceFlag(row, 'lease_in_use', 'LeaseInUse');
    let leaseHolder = cloudWorkspaceText(row, 'lease_holder', 'LeaseHolder');
    const nested = (row.lease && typeof row.lease === 'object' ? row.lease : undefined)
        || ((value as { Lease?: CloudWorkspaceRow['lease'] }).Lease && typeof (value as { Lease?: CloudWorkspaceRow['lease'] }).Lease === 'object'
            ? (value as { Lease?: CloudWorkspaceRow['lease'] }).Lease
            : undefined);
    if (!leaseInUse && !leaseHolder && cloudWorkspaceFlag(nested, 'held', 'Held') && !cloudWorkspaceFlag(nested, 'is_self', 'IsSelf')) {
        leaseInUse = true;
        leaseHolder = cloudWorkspaceText(nested, 'machine_name', 'MachineName', 'machine_id', 'MachineID');
    }
    return {
        id,
        name: cloudWorkspaceText(row, 'name', 'Name'),
        used_bytes: cloudWorkspaceNumber(row, 'used_bytes', 'UsedBytes'),
        logical_bytes: cloudWorkspaceNumber(row, 'logical_bytes', 'LogicalBytes'),
        retained_bytes: cloudWorkspaceNumber(row, 'retained_bytes', 'RetainedBytes'),
        snapshot_retained_bytes: cloudWorkspaceNumber(row, 'snapshot_retained_bytes', 'SnapshotBytes', 'SnapshotRetainedBytes'),
        updated_at: cloudWorkspaceText(row, 'updated_at', 'UpdatedAt'),
        lease_in_use: leaseInUse,
        lease_holder: leaseHolder,
        reconcile_required: cloudWorkspaceFlag(row, 'reconcile_required', 'ReconcileRequired'),
        reconcile_reason: cloudWorkspaceText(row, 'reconcile_reason', 'ReconcileReason'),
    };
};

const deletedWorkspaceId = (row: { id?: string } | null | undefined): string => (row?.id || '').trim();

function SidebarTaskStatusBanner({ testId, label }: { testId: string; label: string }) {
    return (
        <div role="status" data-testid={testId} className="sidebar-task-status-banner">
            <span>{label}</span>
            <span className="sidebar-task-progress__track">
                <span className="sidebar-task-progress__bar" />
            </span>
        </div>
    );
}

type TaskFilterChip<K extends string> = { key: K; label: string; count: number };

function TaskFilterBtn({
    testId,
    selected,
    count,
    label,
    onClick,
    title,
}: {
    testId: string;
    selected: boolean;
    count: number;
    label: string;
    onClick: () => void;
    title?: string;
}) {
    return (
        <button
            type="button"
            className="mc-task-filter-btn"
            data-testid={testId}
            aria-pressed={selected}
            aria-label={`${label} ${count}`}
            data-count={count}
            title={title}
            onClick={onClick}
        >
            <span className="mc-task-filter-btn__label">{label}</span><b>{count}</b>
        </button>
    );
}

function TaskFilterRow<K extends string>({
    ariaLabel,
    chips,
    value,
    onChange,
    testIdPrefix,
    titleFor,
    layout = 'flow',
}: {
    ariaLabel: string;
    chips: readonly TaskFilterChip<K>[];
    value: K;
    onChange: (key: K) => void;
    testIdPrefix: string;
    titleFor?: (chip: TaskFilterChip<K>) => string | undefined;
    /** `line` keeps chips on one compact single-line row; `grid` stacks them in two equal columns. */
    layout?: 'flow' | 'grid' | 'line';
}) {
    const layoutClass = layout === 'grid' ? ' mc-task-filter-row--grid' : layout === 'line' ? ' mc-task-filter-row--line' : '';
    return (
        <div className={`mc-task-filter-row${layoutClass}`} role="group" aria-label={ariaLabel}>
            {chips.map(chip => (
                <TaskFilterBtn
                    key={chip.key}
                    testId={`${testIdPrefix}${chip.key}`}
                    selected={value === chip.key}
                    count={chip.count}
                    label={chip.label}
                    title={titleFor?.(chip)}
                    onClick={() => onChange(chip.key)}
                />
            ))}
        </div>
    );
}

const CloudDeletedWorkspaceRow = ({
    row,
    lang,
    testIdPrefix,
    busy,
    quotaReached,
    forceDeleting,
    onRestore,
    onForceDelete,
}: {
    row: CloudWorkspaceDeletedRow;
    lang: string;
    testIdPrefix: 'task-cloud-overview';
    busy: boolean;
    quotaReached: boolean;
    forceDeleting: boolean;
    onRestore: (id: string) => void;
    onForceDelete: (id: string) => void;
}) => {
    const id = deletedWorkspaceId(row);
    const name = (row.name || '').trim();
    const restoreDisabled = !id || busy || quotaReached;
    const forceDeleteDisabled = !id || busy;
    return (
        <div data-workspace-id={id || undefined} className="mc-cloud-overview__deleted-row">
            <span className="mc-cloud-overview__deleted-copy">
                <span className="mc-cloud-overview__deleted-name">{row.name || row.id}</span>
                <span className="mc-cloud-overview__deleted-hint">
                    {textForLang(lang, 'Restorable for 7 days', '7 天内可恢复', '7 天內可恢復')}
                </span>
                {forceDeleting && (
                    <span
                        data-testid={`${testIdPrefix}-force-delete-progress`}
                        role="status"
                        aria-label={textForLang(lang, 'Permanently deleting workspace and remote files', '正在永久删除工作区及远程文件', '正在永久刪除工作區及遠端檔案')}
                        className="mc-cloud-overview__deleted-progress"
                    >
                        <span />
                    </span>
                )}
            </span>
            <span className="mc-cloud-overview__deleted-actions">
                <button
                    type="button"
                    data-testid={`${testIdPrefix}-restore`}
                    disabled={restoreDisabled}
                    title={quotaReached
                        ? textForLang(lang, 'Cloud workspace quota reached', '已达云端工作区配额', '已達雲端工作區配額')
                        : textForLang(lang, 'Restore', '恢复', '恢復')}
                    onClick={() => { if (id) onRestore(id); }}
                    className="mc-cloud-overview__action mc-cloud-overview__action--accent"
                >
                    {textForLang(lang, 'Restore', '恢复', '恢復')}
                </button>
                <button
                    type="button"
                    data-testid={`${testIdPrefix}-force-delete`}
                    aria-label={name
                        ? textForLang(lang, `Delete “${name}” permanently`, `强制删除「${name}」`, `強制刪除「${name}」`)
                        : textForLang(lang, 'Delete permanently', '强制删除', '強制刪除')}
                    disabled={forceDeleteDisabled}
                    onClick={() => { if (id) onForceDelete(id); }}
                    className="mc-cloud-overview__action mc-cloud-overview__action--danger"
                >
                    {textForLang(lang, 'Delete permanently', '强制删除', '強制刪除')}
                </button>
            </span>
        </div>
    );
};

const CloudWorkspaceLeaseNote = ({ row, lang }: { row: CloudWorkspaceRow; lang: string }) => {
    if (!row.lease_in_use && !row.reconcile_required) return null;
    return (
        <>
            {row.lease_in_use && (
                <span data-testid="task-cloud-workspace-lease" className="stsm-lease-note">
                    {row.lease_holder
                        ? textForLang(lang, `In use on another device (${row.lease_holder})`, `占用中（其他设备：${row.lease_holder}）`, `佔用中（其他裝置：${row.lease_holder}）`)
                        : textForLang(lang, 'In use on another device', '占用中（其他设备）', '佔用中（其他裝置）')}
                </span>
            )}
            {row.reconcile_required && (
                <span data-testid="task-cloud-workspace-reconcile" role="status" className="stsm-lease-note" title={row.reconcile_reason || undefined}>
                    {textForLang(lang, 'Full scan required', '需要完整扫描', '需要完整掃描')}
                    {row.reconcile_reason ? ` · ${row.reconcile_reason}` : ''}
                </span>
            )}
        </>
    );
};

const asCloudWorkspaceDeletedRow = (value: unknown): CloudWorkspaceDeletedRow | null => {
    if (!value || typeof value !== 'object') return null;
    const id = cloudWorkspaceText(value, 'id', 'ID').trim();
    if (!id) return null;
    return {
        id,
        name: cloudWorkspaceText(value, 'name', 'Name'),
        used_bytes: cloudWorkspaceNumber(value, 'used_bytes', 'UsedBytes'),
        updated_at: cloudWorkspaceText(value, 'updated_at', 'UpdatedAt'),
        deleted_at: cloudWorkspaceText(value, 'deleted_at', 'DeletedAt'),
        purge_after: cloudWorkspaceText(value, 'purge_after', 'PurgeAfter'),
    };
};

const dropCloudWorkspaceFromEntitlement = (
    prev: CloudEntitlementState | null | undefined,
    workspaceId: string,
    deleted?: CloudWorkspaceDeletedRow | null,
): CloudEntitlementState | null => {
    if (!prev) return prev ?? null;
    const id = workspaceId.trim();
    if (!id) return prev;
    const current = (prev.workspaces || []).find(row => deletedWorkspaceId(row) === id);
    const workspaces = (prev.workspaces || []).filter(row => deletedWorkspaceId(row) !== id);
    const rest = (prev.deleted || []).filter(row => deletedWorkspaceId(row) !== id);
    const nextDeleted = deleted || (current
        ? { id, name: current.name, used_bytes: current.used_bytes, deleted_at: new Date().toISOString() }
        : null);
    return {
        ...prev,
        used: workspaces.length,
        workspaces,
        deleted: nextDeleted ? [nextDeleted, ...rest] : rest,
    };
};

const forceDeleteCloudWorkspaceMessage = (lang: string, name: string, taskNames: string[] = []): string => {
    const trimmed = name.trim();
    const base = trimmed
        ? textForLang(
            lang,
            `Permanently delete “${trimmed}” and all remote files? This cannot be undone.`,
            `永久删除「${trimmed}」及全部远程文件？此操作不可撤销。`,
            `永久刪除「${trimmed}」及全部遠端檔案？此操作不可復原。`,
        )
        : textForLang(
            lang,
            'Permanently delete this workspace and all remote files? This cannot be undone.',
            '永久删除此工作区及全部远程文件？此操作不可撤销。',
            '永久刪除此工作區及全部遠端檔案？此操作不可復原。',
        );
    const names = taskNames.map(item => item.trim()).filter(Boolean);
    if (names.length === 0) return base;
    const list = names.map(item => `· ${item}`).join('\n');
    return textForLang(
        lang,
        `${base}\nThe following linked tasks will also be deleted:\n${list}`,
        `${base}\n同时将删除以下关联任务：\n${list}`,
        `${base}\n同時將刪除以下關聯任務：\n${list}`,
    );
};

const cloudOverviewSummary = (lang: string, current: number, quota: number, bound: number, blank: number): { text: string; hint: string } => {
    const quotaLimit = Number(quota) || 0;
    if (quotaLimit > 0) {
        return {
            text: textForLang(
                lang,
                `${current} of ${quotaLimit} workspaces · ${bound} linked to a task · ${blank} unlinked`,
                `现有 ${current} 个工作区 / 最多 ${quotaLimit} 个 · ${bound} 个已关联任务 · ${blank} 个未关联`,
                `現有 ${current} 個工作區 / 最多 ${quotaLimit} 個 · ${bound} 個已關聯任務 · ${blank} 個未關聯`,
            ),
            hint: textForLang(
                lang,
                `Hub allows up to ${quotaLimit} cloud workspaces`,
                `Hub 管理员最多允许 ${quotaLimit} 个云端工作区`,
                `Hub 管理員最多允許 ${quotaLimit} 個雲端工作區`,
            ),
        };
    }
    return {
        text: textForLang(
            lang,
            `${current} workspaces · ${bound} linked to a task · ${blank} unlinked`,
            `共 ${current} 个工作区 · ${bound} 个已关联任务 · ${blank} 个未关联`,
            `共 ${current} 個工作區 · ${bound} 個已關聯任務 · ${blank} 個未關聯`,
        ),
        hint: '',
    };
};

const normalizeCloudEntitlement = (ent: CloudEntitlementState | null | undefined): CloudEntitlementState => ({
    enabled: cloudWorkspaceFlag(ent, 'enabled', 'Enabled'),
    hub_unavailable: cloudWorkspaceFlag(ent, 'hub_unavailable', 'HubUnavailable'),
    banner: cloudWorkspaceText(ent, 'banner', 'Banner'),
    reason: cloudWorkspaceText(ent, 'reason', 'Reason'),
    quota: cloudWorkspaceNumber(ent, 'quota', 'Quota'),
    used: cloudWorkspaceNumber(ent, 'used', 'Used'),
    workspaces: cloudWorkspaceList(ent, 'workspaces', 'Workspaces')
        .map(asCloudWorkspaceRow)
        .filter((row): row is CloudWorkspaceRow => !!row),
    deleted: cloudWorkspaceList(ent, 'deleted', 'Deleted')
        .map(asCloudWorkspaceDeletedRow)
        .filter((row): row is CloudWorkspaceDeletedRow => !!row),
});

const CLOUD_RESTORE_LIST_WAIT_MS = 8000;

const cloudWorkspaceIdFromTask = (task: unknown): string => {
    if (!task || typeof task !== 'object') return '';
    const rec = task as Record<string, unknown>;
    const tagsRaw = rec.tags ?? rec.Tags;
    const tags = Array.isArray(tagsRaw) ? tagsRaw.map(item => String(item)) : undefined;
    const projectPath = String(rec.project_path ?? rec.ProjectPath ?? rec.projectPath ?? '');
    const workingDir = String(rec.working_dir ?? rec.WorkingDir ?? rec.workingDir ?? '');
    return cloudWorkspaceIdFromTaskFields({
        tags,
        project_path: projectPath,
        working_dir: workingDir,
    });
};

/** Hub workspace names keyed by id. Live rows overwrite recently deleted aliases. */
export function cloudWorkspaceNameMapFromEntitlement(
    ent: Pick<CloudEntitlementState, 'workspaces' | 'deleted'> | null | undefined,
): Map<string, string> {
    const names = new Map<string, string>();
    if (!ent) return names;
    for (const list of [ent.deleted, ent.workspaces]) {
        if (!Array.isArray(list)) continue;
        for (const row of list) {
            const id = String(row?.id || '').trim();
            const name = String(row?.name || '').trim();
            if (id && name) names.set(id, name);
        }
    }
    return names;
}

/** Secondary line under the task title. Cloud rows show the Hub workspace name only. */
export function taskSecondaryLabelFor(
    proj: Pick<TaskManagementItem, 'preview' | 'project_path' | 'tags' | 'working_dir' | 'name'>,
    workspaceNameById?: Map<string, string>,
): string {
    const workspaceId = cloudWorkspaceIdFromTask(proj);
    if (workspaceId) {
        return (
            workspaceNameById?.get(workspaceId)
            || lookupCloudWorkspaceDisplayName(workspaceId)
            || ''
        ).trim();
    }
    if (isCloudWorkspaceTask(proj)) return '';
    return String(proj.preview || '').trim() || String(proj.project_path || '');
}

/** Compact secondary copy used by the reference task rows. Keep it separate
 * from the hover title so the row can show context without exposing a path. */
export function taskSidebarSummaryFor(
    proj: Pick<TaskManagementItem, 'preview' | 'project_path' | 'tags' | 'working_dir' | 'name'>,
    workspaceNameById?: Map<string, string>,
): string {
    const secondary = taskSecondaryLabelFor(proj, workspaceNameById);
    if (secondary && secondary !== String(proj.name || '').trim()) return secondary;
    const preview = String(proj.preview || '').trim();
    return preview && preview !== String(proj.name || '').trim() ? preview : '';
}

const joinHoverLines = (...lines: Array<string | false | null | undefined>): string => {
    const seen = new Set<string>();
    const parts: string[] = [];
    for (const line of lines) {
        const text = String(line || '').trim();
        if (!text || seen.has(text)) continue;
        seen.add(text);
        parts.push(text);
    }
    return parts.join('\n');
};

const taskForCloudWorkspace = (taskList: TaskManagementItem[], workspaceId: string): TaskManagementItem | undefined => {
    const id = workspaceId.trim();
    if (!id) return undefined;
    return taskList.find(task => cloudWorkspaceIdFromTask(task) === id);
};

const tasksForCloudWorkspace = (taskList: TaskManagementItem[], workspaceId: string): TaskManagementItem[] => {
    const id = workspaceId.trim();
    if (!id) return [];
    return taskList.filter(task => cloudWorkspaceIdFromTask(task) === id);
};

const CloudShareIcon = () => (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <circle cx="18" cy="5" r="3" />
        <circle cx="6" cy="12" r="3" />
        <circle cx="18" cy="19" r="3" />
        <path d="M8.6 13.5 15.4 17.5M15.4 6.5 8.6 10.5" />
    </svg>
);

const cloudWorkspaceIdsFromTaskRows = (rows: unknown): Set<string> => {
    const ids = new Set<string>();
    if (!Array.isArray(rows)) return ids;
    for (const row of rows) {
        const id = cloudWorkspaceIdFromTask(row);
        if (id) ids.add(id);
    }
    return ids;
};

const pickDefaultCloudWorkspaceId = (rows: CloudWorkspaceRow[] | undefined, skipIds?: Set<string>): string => {
    const list = rows || [];
    const unusedFree = list.find(row => {
        const id = (row.id || '').trim();
        return id && !row.lease_in_use && !skipIds?.has(id);
    });
    const unusedAny = list.find(row => {
        const id = (row.id || '').trim();
        return id && !skipIds?.has(id);
    });
    const free = list.find(row => !!(row.id || '').trim() && !row.lease_in_use);
    const any = list.find(row => !!(row.id || '').trim());
    return ((unusedFree || unusedAny || free || any)?.id || '').trim();
};

const disabledCloudEntitlement = (): CloudEntitlementState => ({
    enabled: false,
    hub_unavailable: false,
    banner: '',
    reason: '',
    workspaces: [],
    deleted: [],
});

const formatCloudWorkspaceBytes = (bytes: number, _lang: string): string => {
    const value = Number.isFinite(bytes) ? Math.max(0, bytes) : 0;
    if (value < 1024) return `${value} B`;
    if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
    if (value < 1024 * 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB`;
    return `${(value / (1024 * 1024 * 1024)).toFixed(1)} GB`;
};

const formatCloudWorkspaceLastUsed = (value: string | undefined, lang: string): string => {
    const timestamp = Date.parse(value || '');
    if (!Number.isFinite(timestamp)) return '';
    const date = new Date(timestamp);
    const pad = (part: number) => String(part).padStart(2, '0');
    const dateText = `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
    return textForLang(lang, `Last used ${dateText}`, `上次使用 ${dateText}`, `上次使用 ${dateText}`);
};

const cloudWorkspaceDeniedReason = (lang: string, ent: CloudEntitlementState | null): string => {
    if (ent?.enabled === true) return '';
    if (ent?.hub_unavailable) {
        return ent.banner?.trim()
            || textForLang(lang, 'Hub is unavailable; cloud workspaces are temporarily unavailable.', 'Hub 不可用，云端工作区暂不可用', 'Hub 不可用，雲端工作區暫不可用');
    }
    if (ent == null) {
        return textForLang(lang, 'Checking cloud workspace access…', '正在检查云端工作区权限…', '正在檢查雲端工作區權限…');
    }
    if (ent.reason === 'machine_unbound') {
        return textForLang(lang, 'This PC is not bound to a Hub user. Bind it, then create a cloud workspace task.', '本机尚未绑定 Hub 用户。请先绑定后再创建云端任务。', '本機尚未綁定 Hub 使用者。請先綁定後再建立雲端任務。');
    }
    if (ent.reason === 'not_granted') {
        return textForLang(lang, 'An admin has not enabled cloud workspaces for you.', '管理员尚未向你开放云端工作区。', '管理員尚未向你開放雲端工作區。');
    }
    return textForLang(
        lang,
        'Cloud workspace is not enabled for this device. Bind this PC to a Hub user, and ask an admin to turn it on.',
        '当前设备未开放云端工作区。请确认本机已绑定 Hub 用户，且管理员已全员或按部门开通。',
        '目前裝置未開放雲端工作區。請確認本機已綁定 Hub 使用者，且管理員已全員或按部門開通。',
    );
};

type CreateTaskTypeId = 'chat' | 'coding_dev' | 'remote_coding_dev' | 'cloud';

type CloudWorkspaceProvisionResult = {
    operation_id?: string;
    operationId?: string;
    OperationID?: string;
    workspace_id?: string;
    workspaceId?: string;
    WorkspaceID?: string;
};

const cloudProvisionText = (value: unknown, ...keys: string[]): string => {
    if (!value || typeof value !== 'object') return '';
    const row = value as Record<string, unknown>;
    for (const key of keys) {
        const item = row[key];
        if (typeof item === 'string' && item.trim()) return item.trim();
    }
    return '';
};

export const SidebarTaskManagement = ({
    lang,
    themeMode,
    tasks,
    tasksLoading = false,
    cloudTasksLoading = false,
    renamingTaskPath,
    setRenamingTaskPath,
    renameValue,
    setRenameValue,
    resumeTask,
    assistantReady = true,
    onTaskSwitchBlocked,
    createTask,
    onCreateExpertTask,
    refreshTasks,
    taskContextMenu,
    setTaskContextMenu,
    renameTask,
    pinTask,
    hideTask,
    activateTask,
    openProjectTabPaths,
    openProjectTabIdentities,
    openExpertTabIDs,
    activeAssistantTask,
    activeAssistantTaskRunning = false,
    busyTaskRuns,
    taskListVisible = true,
    showCloudWorkspaceManagement = true,
    showCloudWorkspaceCreation = showCloudWorkspaceManagement,
    restoreCloudWorkspaceTasks = false,
    sidebarToggles,
}: SidebarTaskManagementProps) => {
    const { showConfirm } = useDialog();
    const remote = useTaskRemoteControl();
    const remoteRef = useRef(remote);
    remoteRef.current = remote;
    const renameCancelRef = useRef(false);
    const renameRemoteRef = useRef(false);
    // Which visible row is being renamed. A task under 最近任务 and again in
    // its home folder shares one project path, so the path alone matches both.
    const [renameAnchor, setRenameAnchor] = useState<string | null>(null);
    // Identifies the rename that opened the field now on screen. A blur from
    // the field being replaced still runs after the next rename has stored
    // its path, and must not save or close that newer field.
    const renameSessionRef = useRef(0);
    useEffect(() => {
        if (!renamingTaskPath) setRenameAnchor(null);
    }, [renamingTaskPath]);
    const commitTaskRenameBlur = async (
        event: FocusEvent<HTMLInputElement>,
        session: number,
        projectPath: string,
        originalName: string,
    ) => {
        if (renameSessionRef.current !== session) return;
        const next = event.relatedTarget;
        if (next instanceof Element && next.closest('[data-testid="task-rename-input"]')) return;
        if (renameSessionRef.current !== session) return;
        if (renameCancelRef.current) {
            renameCancelRef.current = false;
            renameRemoteRef.current = false;
            setRenamingTaskPath(null);
            return;
        }
        // The field text wins over rename state. An IME commits into the DOM
        // in the same turn as blur, before that state renders.
        const typed = typeof event.currentTarget?.value === 'string' ? event.currentTarget.value : renameValue;
        const trimmed = typed.trim();
        const remoteRename = renameRemoteRef.current;
        renameRemoteRef.current = false;
        // The editor is seeded with the stored name. A shortened row title is
        // a display rewrite, so typing that title back is a real rename.
        const changed = trimmed !== '' && trimmed !== originalName;
        if (remoteRename) {
            const gate = remoteRef.current;
            if (gate.selected && gate.operate && changed) {
                await gate.renameTask(projectPath, trimmed);
            }
            if (renameSessionRef.current !== session) return;
            setRenamingTaskPath(null);
            return;
        }
        if (changed) {
            await renameTask(projectPath, trimmed);
            refreshTasks();
        }
        if (renameSessionRef.current !== session) return;
        setRenamingTaskPath(null);
    };
    const [creatingTask, setCreatingTask] = useState(false);
    const [cloudPlaceSelected, setCloudPlaceSelected] = useState(false);
    const cloudAgentsEnabled = useCloudAgentsEnabled();
    const [cloudAgents, setCloudAgents] = useState<CloudAgentListItem[]>([]);
    const [cloudListEpoch, setCloudListEpoch] = useState(0);
    const openCloudId = useCloudAssistantId();
    /** 云端页签选中：点了云端页签，或主面板正看着一个云端任务（行点击会像点页签一样高亮云端）。 */
    const cloudTabSelected = !remote.selected && (cloudPlaceSelected || !!openCloudId);
    useEffect(() => {
        let cancelled = false;
        // Overlapping polls share this effect. Only the newest answer may
        // write: adopt copies that snapshot into the open panel, so a slow
        // older list would put a settled turn back to 进行中.
        let generation = 0;
        const list = (window as unknown as { go?: { main?: { App?: { ListCloudAgents?: () => Promise<unknown> } } } }).go?.main?.App?.ListCloudAgents;
        if (typeof list !== 'function') return;
        const load = () => {
            const gen = ++generation;
            void list().then((rows) => {
                if (cancelled || gen !== generation) return;
                const catalog = cloudAgentCatalog(rows);
                const items = cloudAgentsFromList(catalog.instances);
                setCloudAgents(items);
                adoptOpenCloudAgentSnapshot(items);
                noteCloudAgentsEnabled(catalog.enabled);
                if (!catalog.enabled) setCloudPlaceSelected(false);
            }).catch(() => {
                // Hub answers with enabled. A rejected call is not that answer,
                // so the last catalog stays until a list actually returns.
            });
        };
        load();
        // The first fetch can race Hub login or hit a restart; one rejection
        // used to hide the 云端 place for the whole session. Poll like the
        // remote-control bar so a transient miss self-heals.
        const timer = window.setInterval(() => {
            if (!document.hidden) load();
        }, 30000);
        const onVisible = () => { if (!document.hidden) load(); };
        document.addEventListener('visibilitychange', onVisible);
        return () => {
            cancelled = true;
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
        };
    }, [cloudListEpoch]);
    useEffect(() => onCloudAgentListRefresh(() => {
        setCloudListEpoch(epoch => epoch + 1);
    }), []);
    useEffect(() => {
        // The highlighted machine tab is the place the next new task uses.
        // Opening a cloud row highlights 云端 the same way clicking the tab does.
        publishCloudTaskPlace({
            enabled: cloudAgentsEnabled,
            selected: cloudTabSelected,
        });
    }, [cloudAgentsEnabled, cloudTabSelected]);
    const [creatingTaskMode, setCreatingTaskMode] = useState<'' | PureCodingAgentMode>('');
    const [createDialogOpen, setCreateDialogOpen] = useState(false);
    const [newTaskName, setNewTaskName] = useState('');
    const [newTaskWorkingDir, setNewTaskWorkingDir] = useState('');
    /** '' | coding_dev | remote_coding_dev */
    const [newTaskMode, setNewTaskMode] = useState<'' | 'coding_dev' | 'remote_coding_dev'>('');
    /** AI experts offered by the chat task type; '' keeps the general assistant path. */
    const [createExperts, setCreateExperts] = useState<ExpertDefinition[]>([]);
    const [createExpertId, setCreateExpertId] = useState('');
    const [expertPickerOpen, setExpertPickerOpen] = useState(false);
    const [expertFilter, setExpertFilter] = useState('');
    /** LaTeX paper templates offered when the LaTeX expert is selected. The
     * default is the blank option: a template is an explicit choice. */
    const [createLatexTemplates, setCreateLatexTemplates] = useState<LatexTemplate[]>([]);
    const [createLatexTemplateId, setCreateLatexTemplateId] = useState('');
    const [latexTemplatePickerOpen, setLatexTemplatePickerOpen] = useState(false);
    const [remoteHost, setRemoteHost] = useState('');
    const [remotePort, setRemotePort] = useState('22');
    const [remoteUser, setRemoteUser] = useState('');
    const [remotePassword, setRemotePassword] = useState('');
    const [remoteWorkDir, setRemoteWorkDir] = useState('');
    /** Preserve the welcome incident posture if SSH setup needs a manual retry. */
    const [remoteSafety, setRemoteSafety] = useState<OpenCreateCodingTaskDetail['remoteSafety']>();
    const [createError, setCreateError] = useState('');
    const [taskListNotice, setTaskListNotice] = useState('');
    const duplicatingTaskRef = useRef(false);
    const duplicateTaskRef = useRef<(menu: NonNullable<TaskContextMenu>) => Promise<void>>(async () => {});
    /** Last Hub entitlement for this process session. Null means still loading. */
    const [cloudEntitlement, setCloudEntitlement] = useState<CloudEntitlementState | null>(null);
    const [workspaceKind, setWorkspaceKind] = useState<'local' | 'cloud'>('local');
    const [selectedCloudWorkspaceId, setSelectedCloudWorkspaceId] = useState('');
    const [renamingCloudWorkspaceId, setRenamingCloudWorkspaceId] = useState('');
    const [renameCloudWorkspaceValue, setRenameCloudWorkspaceValue] = useState('');
    const [deleteConfirmCloudWorkspaceId, setDeleteConfirmCloudWorkspaceId] = useState('');
    const [cloudWorkspaceBusy, setCloudWorkspaceBusy] = useState(false);
    const [cloudOverviewOpen, setCloudOverviewOpen] = useState(false);
    const [cloudFilesWorkspace, setCloudFilesWorkspace] = useState<{ id: string; name: string } | null>(null);
    const [manageWorkspaceId, setManageWorkspaceId] = useState('');
    const [shareTask, setShareTask] = useState<{ name: string; workspaceId: string } | null>(null);
    const [cloudRestorePending, setCloudRestorePending] = useState(false);
    const [forceDeletingCloudWorkspaceId, setForceDeletingCloudWorkspaceId] = useState('');
    const pendingRestoreWorkspaceIdsRef = useRef<Set<string> | null>(null);
    const releasedCloudWorkspaceIdsRef = useRef<Set<string>>(new Set());
    const restoreWaitTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const tasksRef = useRef(tasks);
    tasksRef.current = tasks;
    const cloudOverviewBackdropMouseDownRef = useRef(false);
    const overviewFetchGenRef = useRef(0);
    const cloudOverviewDialogRef = useRef<HTMLDivElement | null>(null);
    const cloudOverviewEditorRef = useRef({ renaming: '', confirming: '' });
    cloudOverviewEditorRef.current.renaming = renamingCloudWorkspaceId;
    cloudOverviewEditorRef.current.confirming = deleteConfirmCloudWorkspaceId;
    const forceDeleteConfirmOpenRef = useRef(false);
    const cloudFilesWorkspaceRef = useRef(cloudFilesWorkspace);
    cloudFilesWorkspaceRef.current = cloudFilesWorkspace;
    const cloudWorkspaceBusyRef = useRef(false);
    const cloudEntitlementRef = useRef(cloudEntitlement);
    cloudEntitlementRef.current = cloudEntitlement;
    const closeCloudOverview = () => {
        overviewFetchGenRef.current += 1;
        setRenamingCloudWorkspaceId('');
        setRenameCloudWorkspaceValue('');
        setDeleteConfirmCloudWorkspaceId('');
        setCreateError('');
        setCloudFilesWorkspace(null);
        setCloudOverviewOpen(false);
    };
    const [selectingWorkingDir, setSelectingWorkingDir] = useState(false);
    /** In-flight local ↔ cloud Agent conversion; non-null while its dialog is open. */
    const [transferRequest, setTransferRequest] = useState<{
        direction: TaskTransferDirection;
        projectPath: string;
        /** Set when the source is a cloud Agent. */
        cloudAgentId?: string;
        name: string;
        tags?: string[];
        /** Execution mode carried over to the task created at the target. */
        mode?: 'coding_dev';
    } | null>(null);
    // A failed step must not create a second destination when the user retries.
    const transferProgressRef = useRef<{
        cloudId?: string;
        cloudName?: string;
        cloudKind?: string;
        cloudStatus?: string;
        filesCopied?: boolean;
        fileCount?: number;
        /**
         * Visible cloud entries the copy could not store. A move must not
         * delete the Agent while this is set: that delete removes them too.
         */
        skipped?: number;
        /** Folder that already received the cloud files. A retry must not switch it. */
        localDir?: string;
        localCreated?: boolean;
        /** Local files are already gone, so the original row still has to leave the list. */
        sourceCleared?: boolean;
        /** The cloud Agent delete already returned, so a later "keep" cannot restore it. */
        cloudDeleted?: boolean;
    }>({});
    const [transferBusy, setTransferBusy] = useState(false);
    const [transferError, setTransferError] = useState('');
    const [transferLocalDir, setTransferLocalDir] = useState('');
    const [openingTaskPath, setOpeningTaskPath] = useState<string | null>(null);
    // State updates too late to collapse the click+click+dblclick of one gesture.
    // The timestamp also covers a resume that finishes before the second click.
    const openingTaskPathRef = useRef<string | null>(null);
    const recentTaskOpenRef = useRef<{ path: string; at: number } | null>(null);
    /** Cloud Browse may need to hydrate a missing local cache before opening it. */
    const [cloudBrowseProgress, setCloudBrowseProgress] = useState<string | null>(null);
    const cloudBrowseGenerationRef = useRef(0);
    const cloudBrowseTaskPathRef = useRef<string | null>(null);
    /** Task rows currently being removed from the durable task list. */
    const [removingTaskPaths, setRemovingTaskPaths] = useState<Set<string>>(() => new Set());
    /** Keep errors per task so concurrent removal failures remain actionable. */
    const [removeErrors, setRemoveErrors] = useState<Map<string, string>>(() => new Map());
    // State updates are asynchronous; keep the authoritative in-flight set in
    // a ref so a rapid second click cannot start a duplicate backend deletion.
    const removingTaskPathsRef = useRef<Set<string>>(new Set());
    /** Guards against stacking a second remove-confirm dialog on a rapid re-click. */
    const removeTaskConfirmOpenRef = useRef(false);
    const creatingTaskRef = useRef(false);
    /** Invalidates completion UI from a create whose form was superseded by a newer request. */
    const createTaskGenRef = useRef(0);
    const createBackdropMouseDownRef = useRef(false);
    /** Cancels stale placeholder-selection timers when dialog re-opens or unmounts. */
    const selectPlaceholderTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const selectPlaceholderGenRef = useRef(0);
    /** Edit remote SSH settings dialog (from task list context menu). */
    const [editRemoteOpen, setEditRemoteOpen] = useState(false);
    const [editRemotePath, setEditRemotePath] = useState('');
    const [editRemoteName, setEditRemoteName] = useState('');
    const [editHost, setEditHost] = useState('');
    const [editPort, setEditPort] = useState('22');
    const [editUser, setEditUser] = useState('');
    const [editPassword, setEditPassword] = useState('');
    const [editWorkDir, setEditWorkDir] = useState('');
    const [editError, setEditError] = useState('');
    const [editInfo, setEditInfo] = useState('');
    const [editSaving, setEditSaving] = useState(false);
    const [editTesting, setEditTesting] = useState(false);
    const editBackdropMouseDownRef = useRef(false);
    /** Bumps on each open so a stale GetRemoteCodingTaskMeta cannot overwrite a newer dialog. */
    const editRemoteFetchGenRef = useRef(0);
    /** Drops stale CloudWorkspaceEntitlement results when the dialog is reopened. */
    const entitlementFetchGenRef = useRef(0);
    const mountedRef = useRef(true);
    const beginCloudWorkspaceBusy = () => {
        if (cloudWorkspaceBusyRef.current || creatingTaskRef.current) return false;
        cloudWorkspaceBusyRef.current = true;
        setCloudWorkspaceBusy(true);
        return true;
    };
    const endCloudWorkspaceBusy = () => {
        cloudWorkspaceBusyRef.current = false;
        if (mountedRef.current) setCloudWorkspaceBusy(false);
    };
    const createSelectedExpert = createExperts.find(e => e.id === createExpertId) || null;
    const expertFilterQuery = expertFilter.trim().toLowerCase();
    const filteredCreateExperts = createExperts.filter(e =>
        !expertFilterQuery
        || e.name.toLowerCase().includes(expertFilterQuery)
        || e.description.toLowerCase().includes(expertFilterQuery));
    // Refresh the expert catalog whenever the create dialog opens so the picker
    // never shows a stale list after experts were added or edited elsewhere.
    useEffect(() => {
        if (!createDialogOpen) return;
        let cancelled = false;
        void (async () => {
            try {
                const raw = typeof ListExperts === 'function' ? await ListExperts() : '';
                // Installed managed-industry experts are excluded from ListExperts
                // (the backend keeps them off the ordinary LWW surface); merge
                // them in so the picker matches the AI-experts page catalog.
                let managedRaw = '';
                try {
                    managedRaw = typeof ListManagedIndustryExperts === 'function' ? await ListManagedIndustryExperts() : '';
                } catch {
                    managedRaw = '';
                }
                if (cancelled || !mountedRef.current) return;
                const personal = parseExpertListJSON(raw);
                const seen = new Set(personal.map(e => e.id));
                const managed = parseInstalledManagedIndustryExpertsJSON(managedRaw).filter(e => !seen.has(e.id));
                setCreateExperts([...personal, ...managed]);
            } catch {
                if (cancelled || !mountedRef.current) return;
                setCreateExperts([]);
            }
        })();
        return () => { cancelled = true; };
    }, [createDialogOpen]);
    const createSelectedExpertIsLatex = isLatexExpertId(createExpertId);
    // Blank is not a catalogue row. Keep it first so a picked pack can be undone.
    const latexTemplateChoices = useMemo(() => {
        const blankFromList = createLatexTemplates.find(template => isBlankLatexTemplate(template));
        const blank: LatexTemplate = blankFromList || {
            id: LATEX_BLANK_TEMPLATE_ID,
            name: latexBlankTemplateName(lang),
            description: latexTemplateText(lang, 'Minimal article skeleton', '从最小骨架开始', '從最小骨架開始'),
        };
        return [blank, ...createLatexTemplates.filter(template => !isBlankLatexTemplate(template))];
    }, [createLatexTemplates, lang]);
    const selectedLatexTemplateId = createLatexTemplateId || LATEX_BLANK_TEMPLATE_ID;
    const selectedLatexTemplate = latexTemplateChoices.find(template => template.id === selectedLatexTemplateId) || latexTemplateChoices[0];
    // Load the template library only when it is actually needed: the dialog opens
    // for every task type, and reading the index for a non-LaTeX expert is waste.
    useEffect(() => {
        if (!createDialogOpen || !createSelectedExpertIsLatex) return;
        let cancelled = false;
        void (async () => {
            try {
                const app = await getWailsAppModule();
                if (typeof app.ListLatexTemplates !== 'function') return;
                const library = parseLatexTemplateLibrary(await app.ListLatexTemplates());
                if (cancelled || !mountedRef.current) return;
                setCreateLatexTemplates(library.templates);
            } catch {
                // A missing catalogue only costs the template chooser; the LaTeX
                // expert still starts from the blank document.
                if (cancelled || !mountedRef.current) return;
                setCreateLatexTemplates([]);
            }
        })();
        return () => { cancelled = true; };
    }, [createDialogOpen, createSelectedExpertIsLatex]);
    const finishCloudRestoreWait = () => {
        pendingRestoreWorkspaceIdsRef.current = null;
        if (restoreWaitTimerRef.current != null) {
            clearTimeout(restoreWaitTimerRef.current);
            restoreWaitTimerRef.current = null;
        }
        if (mountedRef.current) setCloudRestorePending(false);
    };
    useEffect(() => {
        if (cloudEntitlement) rememberCloudWorkspaceDisplayNames(cloudEntitlement);
    }, [cloudEntitlement]);
    useEffect(() => {
        if (!taskListNotice) return;
        const timer = window.setTimeout(() => setTaskListNotice(''), 8000);
        return () => window.clearTimeout(timer);
    }, [taskListNotice]);
    // A running turn no longer blocks "新建任务" (the welcome page covers it).
    // This notice is only for an explicit hard block from the wizard wiring.
    useEffect(() => {
        const handler = () => setTaskListNotice(textForLang(
            lang,
            'The current task is still running. Stop it or wait for it to finish, then create a new task.',
            '当前任务正在执行中，请停止当前任务或等待其完成后再新建任务。',
            '目前任務正在執行中，請停止目前任務或等待其完成後再新建任務。',
        ));
        window.addEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, handler);
        return () => window.removeEventListener(EVENT_NEW_TASK_WIZARD_BLOCKED, handler);
    }, [lang]);
    useEffect(() => {
        mountedRef.current = true;
        const entitlementGen = ++entitlementFetchGenRef.current;
        // The assistant workbench hides project/cloud workspace management, but
        // durable cloud task rows still need to be restored into the shared
        // task list. Keep the data restore decision separate from the controls.
        const shouldSyncCloudTasks = showCloudWorkspaceManagement || showCloudWorkspaceCreation || restoreCloudWorkspaceTasks;
        if (shouldSyncCloudTasks && typeof CloudWorkspaceEntitlement === 'function') {
            void (async () => {
                try {
                    const ent = await CloudWorkspaceEntitlement() as CloudEntitlementState | null;
                    if (!mountedRef.current) return;
                    const next = normalizeCloudEntitlement(ent);
                    // Opening the create dialog or overview must not cancel Hub →
                    // sidebar restore: those paths bump their own fetch gens.
                    if (entitlementFetchGenRef.current === entitlementGen) {
                        setCloudEntitlement(next);
                    }
                    if (next.enabled && !next.hub_unavailable) {
                        setCloudRestorePending(true);
                        let restored: unknown = [];
                        try {
                            restored = await restoreCloudWorkspaceTasksShared();
                        } catch {
                            // Keep the local task list if Hub restore fails.
                        }
                        if (!mountedRef.current) return;
                        refreshTasks();
                        const ids = cloudWorkspaceIdsFromTaskRows(restored);
                        for (const id of releasedCloudWorkspaceIdsRef.current) ids.delete(id);
                        if (ids.size === 0) {
                            finishCloudRestoreWait();
                            return;
                        }
                        const alreadyVisible = visibleTaskRows(tasksRef.current);
                        let missing = false;
                        for (const id of ids) {
                            if (!taskForCloudWorkspace(alreadyVisible, id)) {
                                missing = true;
                                break;
                            }
                        }
                        if (!missing) {
                            finishCloudRestoreWait();
                            return;
                        }
                        pendingRestoreWorkspaceIdsRef.current = ids;
                        if (restoreWaitTimerRef.current != null) clearTimeout(restoreWaitTimerRef.current);
                        restoreWaitTimerRef.current = setTimeout(() => {
                            finishCloudRestoreWait();
                        }, CLOUD_RESTORE_LIST_WAIT_MS);
                    }
                } catch {
                    if (!mountedRef.current || entitlementFetchGenRef.current !== entitlementGen) return;
                    setCloudEntitlement(prev => {
                        if (prev == null) {
                            return { enabled: false, hub_unavailable: true, banner: '', workspaces: [], deleted: [] };
                        }
                        if (prev.hub_unavailable) return prev;
                        return { ...prev, hub_unavailable: true };
                    });
                }
            })();
        } else {
            setCloudEntitlement(disabledCloudEntitlement());
        }
        return () => {
            mountedRef.current = false;
            cloudBrowseGenerationRef.current += 1;
            cloudBrowseTaskPathRef.current = null;
            removingTaskPathsRef.current.clear();
            pendingRestoreWorkspaceIdsRef.current = null;
            if (restoreWaitTimerRef.current != null) {
                clearTimeout(restoreWaitTimerRef.current);
                restoreWaitTimerRef.current = null;
            }
            if (selectPlaceholderTimerRef.current != null) {
                clearTimeout(selectPlaceholderTimerRef.current);
                selectPlaceholderTimerRef.current = null;
            }
            selectPlaceholderGenRef.current += 1;
        };
    }, [restoreCloudWorkspaceTasks, showCloudWorkspaceCreation, showCloudWorkspaceManagement]);
    // Management controls stay hidden on the assistant workbench, but durable
    // cloud-workspace task rows remain part of the shared task list. The cloud
    // marker and task identity must stay visible even when project-management
    // actions are disabled for this surface.
    const [taskListOrder, setTaskListOrder] = useState<string[]>(readTaskListOrder);
    const [collapsedTaskFolders, setCollapsedTaskFolders] = useState<ReadonlySet<TaskListFolderKind>>(readCollapsedTaskFolders);
    const [collapsedWorkdirFolders, setCollapsedWorkdirFolders] = useState<ReadonlySet<string>>(readCollapsedWorkdirFolders);
    // A remote machine must not inherit folders this computer has collapsed.
    // The same directory key exists on both, and that would hide the other list.
    const [remoteCollapsedTaskFolders, setRemoteCollapsedTaskFolders] = useState<ReadonlySet<TaskListFolderKind>>(() => new Set());
    const [remoteCollapsedWorkdirs, setRemoteCollapsedWorkdirs] = useState<ReadonlySet<string>>(() => new Set());
    const [pinnedWorkdirFolders, setPinnedWorkdirFolders] = useState<ReadonlySet<string>>(readPinnedWorkdirFolders);
    const [workdirContextMenu, setWorkdirContextMenu] = useState<WorkdirFolderContextMenu | null>(null);
    const [taskFolderOrder, setTaskFolderOrder] = useState<MovableTaskListFolderKind[]>(readTaskFolderOrder);
    const [archivedTaskKeys, setArchivedTaskKeys] = useState<ReadonlySet<string>>(readArchivedTaskKeys);
    const archivedTaskKeysRef = useRef(archivedTaskKeys);
    archivedTaskKeysRef.current = archivedTaskKeys;
    // hideTask finishes before ListTasks drops the row. Hide that identity
    // until then, and keep the archive key so a restart in the gap does not
    // put the row back into 会话 or 编程.
    const [suppressedTaskKeys, setSuppressedTaskKeys] = useState<ReadonlySet<string>>(() => new Set());
    // Scroll the restored row, or the Archive header, after that membership commits.
    const pendingListScrollRef = useRef<{ kind: 'task' | 'folder'; key: string } | null>(null);
    const toggleWorkdirFolder = (key: string) => {
        if (!key) return;
        if (remoteRef.current.selected) {
            setRemoteCollapsedWorkdirs(prev => {
                const next = new Set(prev);
                if (next.has(key)) next.delete(key);
                else next.add(key);
                return next;
            });
            return;
        }
        setCollapsedWorkdirFolders(prev => {
            const next = new Set(prev);
            if (next.has(key)) next.delete(key);
            else next.add(key);
            writeCollapsedWorkdirFolders(next);
            return next;
        });
    };
    const toggleTaskFolder = (kind: TaskListFolderKind) => {
        if (remoteRef.current.selected) {
            setRemoteCollapsedTaskFolders(prev => {
                const next = new Set(prev);
                if (next.has(kind)) next.delete(kind);
                else next.add(kind);
                return next;
            });
            return;
        }
        setCollapsedTaskFolders(prev => {
            const next = new Set(prev);
            if (next.has(kind)) next.delete(kind);
            else next.add(kind);
            writeCollapsedTaskFolders(next);
            return next;
        });
    };
    const revealTaskFolder = (kind: MovableTaskListFolderKind) => {
        setCollapsedTaskFolders(prev => {
            if (!prev.has(kind)) return prev;
            const next = new Set(prev);
            next.delete(kind);
            writeCollapsedTaskFolders(next);
            return next;
        });
    };
    // A restored task that shares a directory with a home-folder row lands
    // inside that directory folder. Open it when the user had closed it.
    const revealTaskWorkdir = (kind: MovableTaskListFolderKind, task: TaskDirectorySource & { pinned?: boolean }) => {
        const identity = taskWorkingDirectoryIdentity(task);
        if (!identity) return;
        const sharesDirectory = tasks.some(item => item !== task
            && taskListFolderKind(item, archivedTaskKeys) === kind
            && taskWorkingDirectoryIdentity(item)?.key === identity.key);
        if (!sharesDirectory) return;
        const collapseKey = taskWorkdirCollapseKey(kind, identity.key);
        setCollapsedWorkdirFolders(prev => {
            if (!prev.has(collapseKey)) return prev;
            const next = new Set(prev);
            next.delete(collapseKey);
            writeCollapsedWorkdirFolders(next);
            return next;
        });
    };
    const setTaskArchived = (menu: NonNullable<TaskContextMenu>, archived: boolean) => {
        // Prefer the key captured when the menu opened. Otherwise use the live
        // row, so a cloud or expert task is not stored under a path-only key.
        const listed = tasks.find(task => menu.orderKey
            ? taskOrderKey(task) === menu.orderKey
            : task.project_path === menu.projectPath);
        const key = menu.orderKey || (listed ? taskOrderKey(listed) : '');
        if (!key) return;
        setArchivedTaskKeys(prev => {
            if (prev.has(key) === archived) return prev;
            const next = new Set(prev);
            if (archived) next.add(key);
            else next.delete(key);
            writeArchivedTaskKeys(next);
            // Archive leaves the row inside a collapsed folder at the bottom.
            // Restore puts it back up the list. Scroll once that render commits.
            pendingListScrollRef.current = { kind: archived ? 'folder' : 'task', key };
            return next;
        });
        // Archive stays collapsed. Restore opens the home folder and, when
        // the task joins a closed directory, that directory too.
        if (!archived) {
            const homeTask = listed || {
                tags: menu.tags,
                working_dir: menu.workingDir,
                project_path: menu.projectPath,
                pinned: menu.pinned,
            };
            const homeKind = taskHomeFolderKind(homeTask);
            revealTaskFolder(homeKind);
            revealTaskWorkdir(homeKind, homeTask);
        }
    };
    useEffect(() => {
        if (suppressedTaskKeys.size === 0) return;
        const live = new Set(tasks.map(task => taskOrderKey(task)));
        const gone: string[] = [];
        for (const key of suppressedTaskKeys) {
            if (!live.has(key)) gone.push(key);
        }
        if (gone.length === 0) return;
        // The refreshed list has dropped the deleted row. Archive membership
        // can go with it; a loading list must not clear keys that are still shown.
        setSuppressedTaskKeys(prev => {
            let changed = false;
            const next = new Set(prev);
            for (const key of gone) {
                if (!next.delete(key)) continue;
                changed = true;
            }
            return changed ? next : prev;
        });
        setArchivedTaskKeys(prev => {
            let changed = false;
            const next = new Set(prev);
            for (const key of gone) {
                if (!next.delete(key)) continue;
                changed = true;
            }
            if (!changed) return prev;
            writeArchivedTaskKeys(next);
            return next;
        });
    }, [tasks, suppressedTaskKeys]);
    const visibleTasks = useMemo(
        // The default sort is newest run first; the backend's recency order is
        // not used. Opening a task writes no memory entry, so a click does not
        // move the row — only a real run's writes do. Pin is applied after
        // directory folders are formed, so a pinned task inside a folder does
        // not pull that folder to the top.
        () => applyTaskListOrder(
            sortTaskManagementItems(
                (remote.selected
                    ? remote.tasks
                    : visibleTaskRows(tasks).filter(task => !suppressedTaskKeys.has(taskOrderKey(task)))),
                { pin: false },
            ),
            remote.selected ? [] : taskListOrder,
            { hoistPinned: false },
        ),
        [tasks, taskListOrder, suppressedTaskKeys, remote.selected, remote.tasks],
    );
    // A pure agent loop run leaves no running snapshot on the durable row
    // (has_output stays true from earlier runs), so while the assistant panel
    // reports the matching task as actively executing, the live signal wins
    // over the stale snapshot in the status stats below. Concurrent runs keep
    // executing after the user switches away (detached rounds), so the busy
    // identity set — not just the visible tab's boolean — marks every live
    // row. Cloud resume can rebind a tab onto a cache path that differs from
    // the durable row, so busy paths also match by cloud workspace id, and
    // expert rows match by expert id (mirrors isActiveTaskRow).
    const busyPathSet = useMemo(() => new Set(busyTaskRuns?.projectPaths || []), [busyTaskRuns]);
    const busyExpertSet = useMemo(() => new Set(busyTaskRuns?.expertIds || []), [busyTaskRuns]);
    const busyWorkspaceIdSet = useMemo(() => {
        const ids = new Set<string>();
        for (const path of busyTaskRuns?.projectPaths || []) {
            const id = cloudWorkspaceIdFromPath(path);
            if (id) ids.add(id);
        }
        return ids;
    }, [busyTaskRuns]);
    // Built once per identity change; the hot loops below match rows against
    // this context instead of re-coercing the identity per row per pass.
    const activeRowContext = useMemo(() => activeTaskRowMatchContext(activeAssistantTask), [activeAssistantTask]);
    // The live task of each expert, precomputed once per task-list change.
    // Row predicates must not rescan the list per row.
    const liveExpertPaths = useMemo(() => liveExpertTaskPaths(tasks), [tasks]);
    const isLiveExpertRow = useCallback(
        (task: Pick<TaskManagementItem, 'project_path' | 'tags'>) => expertTaskIsLiveInMap(task, liveExpertPaths),
        [liveExpertPaths],
    );
    const matchesLiveRunningRow = useCallback((task: TaskManagementItem): boolean => isLiveRunningTaskRow(task, {
        busyPathSet,
        busyExpertSet,
        busyWorkspaceIdSet,
        activeRowContext,
        activeAssistantTaskRunning,
        // A busy expert id belongs to the newest task of that expert only.
        isLiveExpertTask: (row) => isLiveExpertRow(row),
    }), [activeAssistantTaskRunning, activeRowContext, busyPathSet, busyExpertSet, busyWorkspaceIdSet, isLiveExpertRow]);
    // One classification pass over the visible rows: chip counts, filters,
    // the row pill and the current-task card all consult this key set
    // instead of re-running the matcher for every row on each render.
    const liveRunningRowKeys = useMemo(() => {
        const keys = new Set<string>();
        // Remote rows carry the other computer's own status. The local
        // assistant's busy set must not mark them in progress.
        if (remote.selected) return keys;
        for (const task of visibleTasks) {
            const key = String(task.id || task.project_path || task.working_dir || '');
            if (key && matchesLiveRunningRow(task)) keys.add(key);
        }
        return keys;
    }, [matchesLiveRunningRow, remote.selected, visibleTasks]);
    const isLiveRunningRow = useCallback((task: TaskManagementItem): boolean => {
        if (remote.selected) return false;
        const key = String(task.id || task.project_path || task.working_dir || '');
        if (!key) return matchesLiveRunningRow(task);
        return liveRunningRowKeys.has(key);
    }, [liveRunningRowKeys, matchesLiveRunningRow, remote.selected]);
    // Two restore trigger paths feed this hint: the mount effect above sets
    // cloudRestorePending, App's assistant-ready path passes cloudTasksLoading.
    // Both go through restoreCloudWorkspaceTasksShared, so a single Hub restore
    // backs the two triggers. OR-ing the states means neither path can clear
    // the other's in-flight state.
    const cloudSyncInProgress = cloudRestorePending || cloudTasksLoading;
    const [taskSearchQuery, setTaskSearchQuery] = useState('');
    const [taskSearchOpen, setTaskSearchOpen] = useState(false);
    const taskSearchComposingRef = useRef(false);
    const taskSearchInputRef = useRef<HTMLInputElement>(null);
    const taskSearchEpochRef = useRef(0);
    const lastPublishedQueryRef = useRef<string | null>(null);
    const publishTaskSearch = useCallback((value: string) => {
        if (typeof window === 'undefined') return;
        if (remoteRef.current.selected) {
            setTaskSearchOpen(false);
            window.dispatchEvent(new CustomEvent('maclaw:close-task-search'));
            return;
        }
        const query = value.trim();
        if (query === lastPublishedQueryRef.current) return;
        lastPublishedQueryRef.current = query;
        if (!query) {
            setTaskSearchOpen(false);
            window.dispatchEvent(new CustomEvent('maclaw:close-task-search'));
            return;
        }
        setTaskSearchOpen(true);
        taskSearchEpochRef.current += 1;
        window.dispatchEvent(new CustomEvent('maclaw:open-task-search', { detail: { query, epoch: taskSearchEpochRef.current } }));
    }, []);
    const remoteMachineKey = remote.selected?.id || '';
    const remoteMachineKeyRef = useRef<string | null>(null);
    useEffect(() => {
        if (remoteMachineKeyRef.current === null) {
            remoteMachineKeyRef.current = remoteMachineKey;
            return;
        }
        if (remoteMachineKeyRef.current === remoteMachineKey) return;
        remoteMachineKeyRef.current = remoteMachineKey;
        setRemoteCollapsedTaskFolders(new Set());
        setRemoteCollapsedWorkdirs(new Set());
        setTaskSearchQuery('');
        setTaskSearchOpen(false);
        lastPublishedQueryRef.current = '';
        window.dispatchEvent(new CustomEvent('maclaw:close-task-search'));
    }, [remoteMachineKey]);
    useEffect(() => {
        const onClosed = (event: Event) => {
            const epoch = (event as CustomEvent<{ epoch?: number }>).detail?.epoch;
            if (typeof epoch === 'number' && epoch !== taskSearchEpochRef.current) return;
            lastPublishedQueryRef.current = '';
            setTaskSearchOpen(false);
            setTaskSearchQuery('');
        };
        window.addEventListener('maclaw:task-search-closed', onClosed);
        return () => window.removeEventListener('maclaw:task-search-closed', onClosed);
    }, []);
    const [taskFilter, setTaskFilter] = useState<TaskStatusFilter>('all');
    const [workspaceFilter, setWorkspaceFilter] = useState<'all' | TaskWorkspaceKind>('all');
    // 任务统计区两态（data-stats-mode）：整块要么 display:none，要么 absolute
    // 浮在机器页签行上方——永远不进文档流，出现/消失都不移动下方任何一行，
    // 面板零闪动。悬停或键盘聚焦机器页签时浮出（锚在页签行上方，不盖住页签
    // 本身，页签点击切换不受影响）；有非默认筛选生效时浮窗钉住常显，筛选状态
    // 保持可见、可一键清除（点「全部」后随浮窗一起消失，同样不动布局）。浮窗
    // 进出带意图延迟：hover-intent 140ms 避免鼠标路过页签时闪现，离开宽限
    // 200ms 让指针从页签跨缝隙进入浮窗而不断开。
    const [localStatsOpen, setLocalStatsOpen] = useState(false);
    const localStatsOpenRef = useRef(false);
    const statsOpenTimerRef = useRef<number | null>(null);
    const statsCloseTimerRef = useRef<number | null>(null);
    const clearLocalStatsTimers = useCallback(() => {
        if (statsOpenTimerRef.current !== null) { window.clearTimeout(statsOpenTimerRef.current); statsOpenTimerRef.current = null; }
        if (statsCloseTimerRef.current !== null) { window.clearTimeout(statsCloseTimerRef.current); statsCloseTimerRef.current = null; }
    }, []);
    const openLocalStatsSoon = useCallback(() => {
        if (statsCloseTimerRef.current !== null) { window.clearTimeout(statsCloseTimerRef.current); statsCloseTimerRef.current = null; }
        if (statsOpenTimerRef.current !== null || localStatsOpenRef.current) return;
        statsOpenTimerRef.current = window.setTimeout(() => {
            statsOpenTimerRef.current = null;
            localStatsOpenRef.current = true;
            setLocalStatsOpen(true);
        }, 140);
    }, []);
    const closeLocalStatsSoon = useCallback(() => {
        if (statsOpenTimerRef.current !== null) { window.clearTimeout(statsOpenTimerRef.current); statsOpenTimerRef.current = null; }
        if (statsCloseTimerRef.current !== null || !localStatsOpenRef.current) return;
        statsCloseTimerRef.current = window.setTimeout(() => {
            statsCloseTimerRef.current = null;
            localStatsOpenRef.current = false;
            setLocalStatsOpen(false);
        }, 200);
    }, []);
    const cancelLocalStatsClose = useCallback(() => {
        if (statsCloseTimerRef.current !== null) { window.clearTimeout(statsCloseTimerRef.current); statsCloseTimerRef.current = null; }
    }, []);
    useEffect(() => clearLocalStatsTimers, [clearLocalStatsTimers]);
    const localStatsFiltersActive = taskFilter !== 'all' || workspaceFilter !== 'all';
    // 云端页签一律无浮窗：chips 只属于机器列表（云端页签下 visibleTasks 仍是
    // 本机任务，计数对不上，标题也只会是「云端任务」）。门控放在 mode 本身而
    // 不是只在 hover 入口——悬停本机后 140ms 内点走云端，已布防的开启计时器
    // 仍会触发，mode 门控保证这种泄漏也不会在云端页签弹出卡片。远程机器页签
    // 照常显示——chips 对远程列表同样生效，隐藏默认行后这是它的唯一入口。
    const statsAreaMode: 'hidden' | 'float' = !cloudTabSelected && (localStatsOpen || localStatsFiltersActive)
        ? 'float'
        : 'hidden';
    // A filter that leaves only a still-collapsed Archive shows those rows
    // without saving the folder as expanded. Dismiss and reopen stay on this
    // view. The snapshot is whether Archive was collapsed when the filter
    // changed, so a folder the user had already opened still toggles for real.
    const [archiveFilterDismissed, setArchiveFilterDismissed] = useState(false);
    const [archiveFilterStartedCollapsed, setArchiveFilterStartedCollapsed] = useState(
        () => collapsedTaskFolders.has('archive'),
    );
    const workspaceFilterCounts = useMemo(() => {
        const counts: Record<TaskWorkspaceKind, number> = { local: 0, cloud: 0, remote: 0 };
        for (const task of visibleTasks) counts[workspaceKindForTask(task)] += 1;
        return counts;
    }, [visibleTasks]);
    const taskFilterCounts = useMemo(() => {
        const counts: Record<Exclude<TaskStatusFilter, 'all'>, number> = { running: 0, pending: 0, completed: 0, paused: 0, shared: 0 };
        for (const task of visibleTasks) {
            const bucket = isLiveRunningRow(task) ? 'running' : taskStatusBucketFor(task);
            if (bucket !== 'other') counts[bucket] += 1;
            if (isSharedTaskRow(task)) counts.shared += 1;
        }
        return counts;
    }, [visibleTasks, isLiveRunningRow]);
    const filteredTasks = useMemo(() => {
        const base = workspaceFilter === 'all'
            ? visibleTasks
            : visibleTasks.filter(task => workspaceKindForTask(task) === workspaceFilter);
        const byStatus = taskFilter === 'all'
            ? base
            : taskFilter === 'shared'
                ? base.filter(isSharedTaskRow)
                : taskFilter === 'running'
                    ? base.filter(task => isLiveRunningRow(task) || taskStatusBucketFor(task) === 'running')
                    : base.filter(task => !isLiveRunningRow(task) && taskStatusBucketFor(task) === taskFilter);
        if (!remote.selected) return byStatus;
        const query = taskSearchQuery.trim().toLowerCase();
        if (!query) return byStatus;
        return byStatus.filter(task => `${task.name || ''} ${task.preview || ''} ${task.working_dir || ''}`.toLowerCase().includes(query));
    }, [visibleTasks, taskFilter, workspaceFilter, isLiveRunningRow, remote.selected, taskSearchQuery]);
    const listArchiveKeys = useMemo(() => {
        if (!remote.selected) return archivedTaskKeys;
        const keys = new Set<string>();
        for (const task of remote.tasks) {
            if (task.archived) keys.add(taskOrderKey(task));
        }
        return keys;
    }, [archivedTaskKeys, remote.selected, remote.tasks]);
    const taskFolders = useMemo(
        () => groupTasksIntoFolders(filteredTasks, taskFolderOrder, listArchiveKeys).map(folder => ({
            ...folder,
            entries: layoutWorkdirEntries(folder.tasks, folder.kind, remote.selected ? new Set<string>() : pinnedWorkdirFolders, remote.selected ? [] : taskListOrder),
        })),
        [filteredTasks, listArchiveKeys, pinnedWorkdirFolders, remote.selected, taskFolderOrder, taskListOrder],
    );
    const workdirGroupIdByTaskKey = useMemo(() => {
        const map = new Map<string, string>();
        for (const folder of taskFolders) {
            for (const entry of folder.entries) {
                const groupedTasks = entry.kind === 'folder' ? entry.folder.tasks : [entry.task];
                const groupId = entry.kind === 'folder'
                    ? taskWorkdirCollapseKey(folder.kind, entry.folder.key)
                    : '';
                for (const task of groupedTasks) map.set(taskOrderKey(task), groupId);
            }
        }
        return map;
    }, [taskFolders]);
    // 最近任务 band size comes from 设置 → 通用 (recent_task_count). Unset
    // config shows the default; an explicit 0 hides the band entirely.
    const [recentTaskCount, setRecentTaskCount] = useState(SIDEBAR_RECENT_TASK_COUNT_DEFAULT);
    useEffect(() => {
        const syncFromConfig = (cfg: unknown) => {
            setRecentTaskCount(normalizeRecentTaskCount((cfg as { recent_task_count?: unknown } | null)?.recent_task_count));
        };
        // Partial wails mocks in tests may omit LoadConfig.
        const loadRecentTaskCount = () => {
            if (typeof LoadConfig !== 'function') return;
            LoadConfig().then(syncFromConfig).catch(() => { /* keep the last value */ });
        };
        loadRecentTaskCount();
        const onConfigChanged = (event: Event) => {
            const detail = (event as CustomEvent).detail;
            if (detail && typeof detail === 'object') {
                syncFromConfig(detail);
            } else {
                loadRecentTaskCount();
            }
        };
        window.addEventListener(EVENT_MACLAW_CONFIG_CHANGED, onConfigChanged);
        return () => window.removeEventListener(EVENT_MACLAW_CONFIG_CHANGED, onConfigChanged);
    }, []);
    // The band is a second listing of the rows below, so it shares the real
    // folders' grouping: a recent task inside a same-directory group brings
    // the whole group, and its position is the newest member's last_activity.
    // Cloud instances share that band. The cap counts both, newest first.
    const recentView = useMemo(() => {
        const empty = {
            entries: [] as SidebarRecentEntry<TaskManagementItem>[],
            cloud: [] as CloudAgentListItem[],
            order: {} as Record<string, number>,
        };
        if (remote.selected || recentTaskCount <= 0) return empty;
        const scored: Array<{ key: string; entry: TaskWorkdirEntry<TaskManagementItem>; kind: TaskListFolderKind; recency: number }> = [];
        for (const folder of taskFolders) {
            if (folder.kind === 'archive') continue;
            for (const entry of folder.entries) {
                const members = entry.kind === 'folder' ? entry.folder.tasks : [entry.task];
                // Only a real last_activity qualifies a row for the band: a
                // task that was never opened (missing or zero stamp) is not a
                // "recent" task no matter how new its creation time is.
                const recency = members.reduce((latest, task) => {
                    const stamp = Date.parse(task.last_activity || '');
                    return Number.isFinite(stamp) && stamp > latest ? stamp : latest;
                }, 0);
                if (recency > 0) {
                    const key = entry.kind === 'folder' ? `dir:${entry.folder.key}` : taskOrderKey(entry.task);
                    scored.push({ key, entry, kind: folder.kind, recency });
                }
            }
        }
        const cloudScored = cloudAgents.map(item => ({ id: item.id, at: cloudAgentRecency(item) }));
        const mixed = mixRecentEntries(
            scored.map(item => ({ key: item.key, at: item.recency })),
            cloudScored,
            recentTaskCount,
        );
        const entries = scored
            .filter(item => mixed.order[item.key] != null)
            .sort((a, b) => (mixed.order[a.key] ?? 0) - (mixed.order[b.key] ?? 0))
            .map(({ entry, kind }) => ({ ...entry, sourceKind: kind }));
        const cloud = cloudAgents
            .filter(item => mixed.order[`cloud:${item.id}`] != null)
            .sort((a, b) => (mixed.order[`cloud:${a.id}`] ?? 0) - (mixed.order[`cloud:${b.id}`] ?? 0));
        return { entries, cloud, order: mixed.order };
    }, [cloudAgents, recentTaskCount, remote.selected, taskFolders]);
    const recentTaskEntries = recentView.entries;
    const [recentFolderCollapsed, setRecentFolderCollapsed] = useState<boolean>(readRecentTaskFolderCollapsed);
    const toggleRecentFolder = useCallback(() => {
        setRecentFolderCollapsed(prev => {
            const next = !prev;
            writeRecentTaskFolderCollapsed(next);
            return next;
        });
    }, []);
    const displayTaskFolders = useMemo((): SidebarTaskFolderView<TaskManagementItem>[] => {
        if (remote.selected || taskSearchQuery.trim() || (!recentView.entries.length && !recentView.cloud.length)) return taskFolders;
        const recentFolder: SidebarTaskFolderView<TaskManagementItem> = {
            kind: 'recent',
            tasks: recentView.entries.flatMap(entry => (entry.kind === 'folder' ? entry.folder.tasks : [entry.task])),
            entries: recentView.entries,
            count: recentView.entries.length + recentView.cloud.length,
        };
        return [recentFolder, ...taskFolders];
    }, [recentView, remote.selected, taskFolders, taskSearchQuery]);
    const visibleCloudAgents = useMemo(() => {
        if (remote.selected) return [] as CloudAgentListItem[];
        const query = taskSearchQuery.trim().toLowerCase();
        if (!query) return cloudAgents;
        return cloudAgents.filter(item => (item.name || item.id).toLowerCase().includes(query));
    }, [cloudAgents, remote.selected, taskSearchQuery]);
    // 云端页签下的列表只放云端任务，按 会话/编程 分文件夹，与本机的分组一致；
    // 文件夹之间的顺序跟随本机保存的顺序。云端实例没有工作目录，目录分组不
    // 适用；组内按最后运行时间降序（Hub 的 updated_at 只在真实轮次开始/结束
    // 时前进，打开不写它），id 决胜保持稳定。
    const cloudFolderGroups = useMemo(() => {
        const buckets: Record<MovableTaskListFolderKind, CloudAgentListItem[]> = { session: [], coding: [] };
        for (const item of visibleCloudAgents) {
            buckets[item.kind === 'coding' ? 'coding' : 'session'].push(item);
        }
        for (const kind of Object.keys(buckets) as MovableTaskListFolderKind[]) {
            buckets[kind].sort((a, b) => cloudAgentRecency(b) - cloudAgentRecency(a) || a.id.localeCompare(b.id));
        }
        return normalizeTaskFolderOrder(taskFolderOrder)
            .map(kind => ({ kind, items: buckets[kind] }))
            .filter(group => group.items.length > 0);
    }, [taskFolderOrder, visibleCloudAgents]);
    // 云端页签的最近任务 band 只数云端实例，cap 与本机相同；搜索时和本机一样收起 band。
    const recentCloudItems = useMemo(() => {
        if (recentTaskCount <= 0 || taskSearchQuery.trim()) return [] as CloudAgentListItem[];
        return cloudAgents
            .map(item => ({ item, at: cloudAgentRecency(item) }))
            .filter(entry => entry.at > 0)
            .sort((a, b) => b.at - a.at)
            .slice(0, recentTaskCount)
            .map(entry => entry.item);
    }, [cloudAgents, recentTaskCount, taskSearchQuery]);
    // The band earns its place only as a subset: when every cloud task is
    // already recent it would repeat the whole list below, so the kind
    // folders stand alone.
    const showRecentCloudBand = recentCloudItems.length > 0 && recentCloudItems.length < visibleCloudAgents.length;
    // Opening a cloud row reveals its folder the way a local active task does —
    // one reveal per open, so collapsing it afterwards stays collapsed.
    const openCloudFolderKind: MovableTaskListFolderKind = openCloudId
        ? (cloudAgents.find(item => item.id === openCloudId)?.kind === 'coding' ? 'coding' : 'session')
        : 'session';
    useEffect(() => {
        if (!openCloudId) return;
        revealTaskFolder(openCloudFolderKind);
    }, [openCloudId, openCloudFolderKind]);
    const openCloudRow = (item: CloudAgentListItem) => {
        remote.closeDetail();
        // Cloud chats open on the shared remote surface, not an assistant
        // tab — retire the new-task cover like a task-tab switch. Kept at the
        // row gesture: startCloudAgentFromNewTask also opens an instance, and
        // a scheduled launch must not drop the wizard the user is filling in.
        dismissNewTaskCover();
        void openCloudAgent(item, lang);
    };
    const [cloudContextMenu, setCloudContextMenu] = useState<{ x: number; y: number; item: CloudAgentListItem } | null>(null);
    const [cloudFilesItem, setCloudFilesItem] = useState<CloudAgentListItem | null>(null);
    const [cloudRenameId, setCloudRenameId] = useState('');
    const [cloudRenameValue, setCloudRenameValue] = useState('');
    const cloudRenameSessionRef = useRef(0);
    const cloudRenameCancelRef = useRef(false);
    const runCloudAgentBinding = async (fn: (...args: string[]) => Promise<unknown>, ...args: string[]) => {
        try {
            await fn(...args);
            return true;
        } catch (error) {
            setTaskListNotice(extractErrorMessage(error) || textForLang(lang, 'Cloud operation failed', '云端操作失败', '雲端操作失敗'));
            return false;
        }
    };
    const stopOrResumeCloudAgent = async (item: CloudAgentListItem) => {
        const op = item.status === 'stopped' ? ResumeCloudAgent : StopCloudAgent;
        if (await runCloudAgentBinding(op, item.id)) requestCloudAgentListRefresh();
    };
    const downloadCloudAgentWorkspace = async (item: CloudAgentListItem) => {
        try {
            // Same pack as the file-tree Download. A second click joins the
            // pack already running instead of opening another save dialog.
            const dest = await downloadCloudAgentProjectWorkspace(
                `cloud-agent:${item.id}`,
                (item.name || item.id || '').trim(),
            );
            if (dest) setTaskListNotice(textForLang(lang, `Saved to ${dest}`, `已保存到 ${dest}`, `已儲存到 ${dest}`));
        } catch (error) {
            const raw = extractErrorMessage(error);
            setTaskListNotice(raw
                ? workspaceErrorMessage(error, true, lang)
                : textForLang(lang, 'Cloud operation failed', '云端操作失败', '雲端操作失敗'));
        }
    };
    const uploadToCloudAgent = async (item: CloudAgentListItem, directory: boolean) => {
        try {
            const fn = directory ? UploadDirectoryToCloudAgent : UploadFilesToCloudAgent;
            setTaskListNotice(textForLang(lang, 'Picking and uploading…', '正在选择并上传…', '正在選擇並上傳…'));
            const result = await fn(item.id);
            const files = Number(result?.files || 0);
            const dirs = Number(result?.dirs || 0);
            if (files + dirs === 0) {
                setTaskListNotice(''); // picker cancelled — drop the in-flight notice
                return;
            }
            setTaskListNotice(textForLang(
                lang,
                `Uploaded ${files} file(s)${dirs ? ` and ${dirs} folder(s)` : ''}`,
                `已上传 ${files} 个文件${dirs ? `、${dirs} 个目录` : ''}`,
                `已上傳 ${files} 個檔案${dirs ? `、${dirs} 個目錄` : ''}`,
            ));
        } catch (error) {
            setTaskListNotice(extractErrorMessage(error) || textForLang(lang, 'Cloud operation failed', '云端操作失败', '雲端操作失敗'));
        }
    };
    const confirmDeleteCloudAgent = async (item: CloudAgentListItem) => {
        setCloudContextMenu(null);
        const name = (item.name || item.id).trim();
        const confirmed = await showConfirm(
            textForLang(
                lang,
                `Delete cloud task "${name}"? Its workspace files are removed too. This cannot be undone.`,
                `确定删除云端任务「${name}」？其中的文件也会一并删除，此操作不可撤销。`,
                `確定刪除雲端任務「${name}」？其中的檔案也會一併刪除，此操作不可撤銷。`,
            ),
            textForLang(lang, 'Delete cloud task', '删除云端任务', '刪除雲端任務'),
            {
                confirmText: textForLang(lang, 'Delete', '删除', '刪除'),
                cancelText: textForLang(lang, 'Cancel', '取消', '取消'),
                confirmVariant: 'danger',
            },
        );
        if (!confirmed || !mountedRef.current) return;
        if (await runCloudAgentBinding(DeleteCloudAgent, item.id)) {
            if (openCloudId === item.id) closeCloudAssistant();
            if (cloudFilesItem?.id === item.id) setCloudFilesItem(null);
            requestCloudAgentListRefresh();
        }
    };
    const commitCloudRenameBlur = async (
        event: FocusEvent<HTMLInputElement>,
        session: number,
        item: CloudAgentListItem,
    ) => {
        if (cloudRenameSessionRef.current !== session) return;
        if (cloudRenameCancelRef.current) {
            cloudRenameCancelRef.current = false;
            setCloudRenameId('');
            return;
        }
        const typed = typeof event.currentTarget?.value === 'string' ? event.currentTarget.value : cloudRenameValue;
        const trimmed = typed.trim();
        if (trimmed && trimmed !== (item.name || '').trim()) {
            if (await runCloudAgentBinding(RenameCloudAgent, item.id, trimmed)) {
                requestCloudAgentListRefresh();
            }
        }
        if (cloudRenameSessionRef.current !== session) return;
        setCloudRenameId('');
    };
    const buildCloudContextMenuItems = (item: CloudAgentListItem): TaskContextMenuItem[] => {
        const stopped = item.status === 'stopped';
        // Only a running turn can be stopped; idle and failed instances have
        // nothing to interrupt, so the menu omits the item entirely.
        const running = cloudTurnRunning(item.id, item.status, item.lastTurnStatus || '', item.lastTurnRequestId || '');
        const stopOrResumeItem: TaskContextMenuItem | null = stopped
            ? {
                label: textForLang(lang, 'Resume', '恢复', '恢復'),
                icon: 'restore',
                testId: 'cloud-agent-context-resume',
                title: textForLang(lang, 'Resume this stopped instance', '恢复已停止的实例', '恢復已停止的實例'),
                action: () => { setCloudContextMenu(null); void stopOrResumeCloudAgent(item); },
            }
            : running
                ? {
                    label: textForLang(lang, 'Stop', '停止', '停止'),
                    icon: 'stop',
                    testId: 'cloud-agent-context-stop',
                    title: textForLang(lang, 'Stop the instance. Its files stay browsable.', '停止实例；文件仍可浏览。', '停止實例；檔案仍可瀏覽。'),
                    action: () => { setCloudContextMenu(null); void stopOrResumeCloudAgent(item); },
                }
                : null;
        const items: TaskContextMenuItem[] = [
            {
                label: textForLang(lang, 'Open', '打开', '打開'),
                icon: 'browse',
                testId: 'cloud-agent-context-open',
                action: () => { setCloudContextMenu(null); openCloudRow(item); },
            },
            {
                label: textForLang(lang, 'Rename', '重命名', '重新命名'),
                icon: 'rename',
                testId: 'cloud-agent-context-rename',
                action: () => {
                    setCloudContextMenu(null);
                    cloudRenameCancelRef.current = false;
                    cloudRenameSessionRef.current += 1;
                    setCloudRenameValue(item.name || '');
                    setCloudRenameId(item.id);
                },
            },
            {
                label: textForLang(lang, 'Browse files', '浏览文件', '瀏覽檔案'),
                icon: 'cloud',
                testId: 'cloud-agent-context-files',
                title: textForLang(lang, 'View the files inside this cloud task', '查看这个云端任务里的文件', '查看這個雲端任務裡的檔案'),
                action: () => { setCloudContextMenu(null); setCloudFilesItem(item); },
            },
            {
                label: textForLang(lang, 'Download all (.tar.gz)', '打包下载', '打包下載'),
                icon: 'download',
                testId: 'cloud-agent-context-download',
                title: textForLang(lang, 'Pack the whole workspace as .tar.gz and download it', '将整个工作目录打包为 .tar.gz 下载', '將整個工作目錄打包為 .tar.gz 下載'),
                action: () => { setCloudContextMenu(null); void downloadCloudAgentWorkspace(item); },
            },
            {
                label: textForLang(lang, 'Upload files', '上传文件', '上傳檔案'),
                icon: 'upload',
                testId: 'cloud-agent-context-upload-files',
                title: textForLang(lang, 'Upload local files into the workspace', '选择本地文件上传到云端任务的工作目录', '選擇本機檔案上傳到雲端任務的工作目錄'),
                action: () => { setCloudContextMenu(null); void uploadToCloudAgent(item, false); },
            },
            {
                label: textForLang(lang, 'Upload folder', '上传文件夹', '上傳資料夾'),
                icon: 'upload',
                testId: 'cloud-agent-context-upload-dir',
                title: textForLang(lang, 'Upload a local folder into the workspace', '选择本地文件夹上传到云端任务的工作目录', '選擇本機資料夾上傳到雲端任務的工作目錄'),
                action: () => { setCloudContextMenu(null); void uploadToCloudAgent(item, true); },
            },
            {
                label: textForLang(lang, 'Move to this computer…', '转移到本地…', '轉移到本機…'),
                icon: 'local',
                testId: 'cloud-agent-context-move-to-local',
                title: textForLang(
                    lang,
                    'Copy this cloud Agent and its working-directory files into a local task. You can keep the cloud task, or move the files and delete it.',
                    '把该云端 Agent 及其工作目录中的文件复制为本地任务。可保留云端任务，或移动文件并删除它。',
                    '把該雲端 Agent 及其工作目錄中的檔案複製為本機任務。可保留雲端任務，或移動檔案並刪除它。',
                ),
                action: () => {
                    setCloudContextMenu(null);
                    setTransferError('');
                    setTransferLocalDir('');
                    transferProgressRef.current = {};
                    setTransferRequest({
                        direction: 'to-local',
                        projectPath: '',
                        cloudAgentId: item.id,
                        name: (item.name || item.id || '').trim(),
                        mode: item.kind === 'coding' ? 'coding_dev' : undefined,
                    });
                },
            },
            ...(stopOrResumeItem ? [stopOrResumeItem] : []),
            {
                label: textForLang(lang, 'Delete', '删除', '刪除'),
                icon: 'remove',
                testId: 'cloud-agent-context-delete',
                danger: true,
                action: () => { void confirmDeleteCloudAgent(item); },
            },
        ];
        return items;
    };
    const renderCloudRow = (item: CloudAgentListItem, opts?: { order?: number; showPlace?: boolean }) => (
        <CloudAgentListRow
            key={item.id}
            item={item}
            lang={lang}
            active={openCloudId === item.id}
            order={opts?.order}
            showPlace={opts?.showPlace ?? false}
            timeLabel={taskRecentTimeLabel(item.updatedAt, lang)}
            onOpen={() => openCloudRow(item)}
            onOpenMenu={point => {
                setTaskContextMenu(null);
                setWorkdirContextMenu(null);
                setCloudContextMenu({ x: point.x, y: point.y, item });
            }}
            onContextMenu={event => {
                event.preventDefault();
                event.stopPropagation();
                setTaskContextMenu(null);
                setWorkdirContextMenu(null);
                // A keyboard-triggered contextmenu reports clientX/Y as 0:
                // anchor the menu at the row instead of the viewport corner.
                const rect = event.clientX === 0 && event.clientY === 0
                    ? event.currentTarget.getBoundingClientRect()
                    : null;
                setCloudContextMenu({ x: rect ? rect.left : event.clientX, y: rect ? rect.bottom : event.clientY, item });
            }}
            renaming={cloudRenameId === item.id}
            renameValue={cloudRenameValue}
            onRenameChange={setCloudRenameValue}
            onRenameBlur={event => { void commitCloudRenameBlur(event, cloudRenameSessionRef.current, item); }}
            onRenameKeyDown={event => {
                event.stopPropagation();
                if (event.key === 'Enter') {
                    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
                    event.currentTarget.blur();
                }
                if (event.key === 'Escape') {
                    event.preventDefault();
                    cloudRenameCancelRef.current = true;
                    cloudRenameSessionRef.current += 1;
                    setCloudRenameId('');
                }
            }}
        />
    );
    const taskDragKeyRef = useRef<string | null>(null);
    const taskDragFolderRef = useRef<TaskListFolderKind | null>(null);
    const taskDragPinnedRef = useRef<boolean | null>(null);
    const taskDragEntryPinnedRef = useRef<boolean | null>(null);
    const workdirContextClickRef = useRef(false);
    const taskDropTargetRef = useRef<HTMLElement | null>(null);
    const folderDragKindRef = useRef<TaskListFolderKind | null>(null);
    const folderDidDragRef = useRef(false);
    // Set once a row drag starts, so the click that follows a drop does not open a task.
    const taskRowDidDragRef = useRef(false);
    const taskDragFromControlRef = useRef(false);
    const clearTaskDropMarks = () => {
        taskDropTargetRef.current?.removeAttribute('data-task-drop-target');
        taskDropTargetRef.current = null;
    };
    const markTaskDropTarget = (row: HTMLElement) => {
        if (taskDropTargetRef.current === row && row.hasAttribute('data-task-drop-target')) return;
        taskDropTargetRef.current?.removeAttribute('data-task-drop-target');
        row.setAttribute('data-task-drop-target', 'true');
        taskDropTargetRef.current = row;
    };
    const entryPinned = (proj: TaskManagementItem) => {
        const group = workdirGroupIdByTaskKey.get(taskOrderKey(proj)) || '';
        if (group) return pinnedWorkdirFolders.has(group);
        return !!proj.pinned;
    };
    const rememberTaskDrag = (proj: TaskManagementItem) => {
        taskDragKeyRef.current = taskOrderKey(proj);
        taskDragFolderRef.current = taskListFolderKind(proj, archivedTaskKeys);
        taskDragPinnedRef.current = !!proj.pinned;
        taskDragEntryPinnedRef.current = entryPinned(proj);
    };
    const forgetTaskDrag = () => {
        taskDragKeyRef.current = null;
        taskDragFolderRef.current = null;
        taskDragPinnedRef.current = null;
        taskDragEntryPinnedRef.current = null;
    };
    // A highlighted row must be a drop that commitTaskDrag will keep.
    // Cross-folder and pin-boundary drops are rejected there, so they must
    // not advertise a target while the pointer is still moving.
    const canDropTaskOn = (target: TaskManagementItem) => {
        if (!taskDragKeyRef.current || taskDragKeyRef.current === taskOrderKey(target)) return false;
        if (taskDragFolderRef.current !== taskListFolderKind(target, archivedTaskKeys)) return false;
        const fromGroup = workdirGroupIdByTaskKey.get(taskDragKeyRef.current) || '';
        const toGroup = workdirGroupIdByTaskKey.get(taskOrderKey(target)) || '';
        // Inside one directory folder the task's own pin is the boundary.
        // Outside it, the folder pin and a standalone task pin share one boundary.
        if (fromGroup && fromGroup === toGroup) return taskDragPinnedRef.current === !!target.pinned;
        return taskDragEntryPinnedRef.current === entryPinned(target);
    };
    const folderDropTargetRef = useRef<HTMLElement | null>(null);
    const clearFolderDropMarks = () => {
        folderDropTargetRef.current?.removeAttribute('data-folder-drop-target');
        folderDropTargetRef.current = null;
    };
    const markFolderDropTarget = (section: HTMLElement, edge: 'before' | 'after') => {
        if (folderDropTargetRef.current === section && section.getAttribute('data-folder-drop-target') === edge) return;
        folderDropTargetRef.current?.removeAttribute('data-folder-drop-target');
        section.setAttribute('data-folder-drop-target', edge);
        folderDropTargetRef.current = section;
    };
    const commitFolderDrag = (from: TaskListFolderKind, to: TaskListFolderKind) => {
        if (remoteRef.current.selected) return;
        if (from === to || from === 'archive' || to === 'archive') return;
        setTaskFolderOrder(prev => {
            const next = reorderTaskListFolders(prev, from, to);
            writeTaskFolderOrder(next);
            return next;
        });
    };
    const commitTaskDrag = (fromKey: string, toKey: string) => {
        if (remoteRef.current.selected) return;
        if (!fromKey || fromKey === toKey) return;
        const fromTask = filteredTasks.find(task => taskOrderKey(task) === fromKey);
        const toTask = filteredTasks.find(task => taskOrderKey(task) === toKey);
        // Pinned rows stay above the rest, so a drop across that boundary
        // would snap back. Ignore it instead of saving an order that cannot stick.
        if (!fromTask || !toTask) return;
        const fromGroup = workdirGroupIdByTaskKey.get(fromKey) || '';
        const toGroup = workdirGroupIdByTaskKey.get(toKey) || '';
        const sameDirectory = !!fromGroup && fromGroup === toGroup;
        if (sameDirectory) {
            if (!!fromTask.pinned !== !!toTask.pinned) return;
        } else if (entryPinned(fromTask) !== entryPinned(toTask)) return;
        // A drop cannot change a task's folder. Session and coding rows stay
        // in the folder their tags decide, so a cross-folder drop is ignored.
        if (taskListFolderKind(fromTask, archivedTaskKeys) !== taskListFolderKind(toTask, archivedTaskKeys)) return;
        const visibleKeys = filteredTasks.map(taskOrderKey);
        // Seed from the order on screen, including pins inside a directory folder.
        // A fresh task then stays in that folder instead of becoming its anchor.
        const visualKeys = flattenLayoutTaskKeys(visibleTasks, taskFolderOrder, archivedTaskKeys, pinnedWorkdirFolders, taskListOrder);
        const visibleKeySet = new Set(visibleKeys);
        const blockFor = (key: string) => {
            const groupId = workdirGroupIdByTaskKey.get(key) || '';
            if (!groupId) return [key];
            // Screen order, so the block starts on the row the user is dragging.
            const block = visualKeys.filter(item => visibleKeySet.has(item) && (workdirGroupIdByTaskKey.get(item) || '') === groupId);
            return block.length ? block : [key];
        };
        setTaskListOrder(prev => {
            const seen = new Set(visualKeys);
            const seeded = [...visualKeys, ...prev.filter(key => !seen.has(key))];
            // A directory folder is one block. Moving any of its rows past
            // another row moves the whole folder, so the drop does not snap back.
            const next = fromGroup && fromGroup === toGroup
                ? reorderTaskList(seeded, visibleKeys, fromKey, toKey)
                : reorderTaskBlocks(seeded, visibleKeys, blockFor(fromKey), blockFor(toKey));
            writeTaskListOrder(next);
            return next;
        });
    };
    const topLevelPinnedKeys = (except: string) => {
        const counts = new Map<string, number>();
        const metas = visibleTasks.map(task => {
            const folderKind = taskListFolderKind(task, archivedTaskKeys);
            const directoryKey = taskWorkingDirectoryIdentity(task)?.key || '';
            const scope = directoryKey ? taskWorkdirCollapseKey(folderKind, directoryKey) : '';
            return { task, scope };
        });
        for (const meta of metas) {
            if (meta.scope) counts.set(meta.scope, (counts.get(meta.scope) || 0) + 1);
        }
        const keys = new Set<string>();
        for (const meta of metas) {
            const itemKey = taskOrderKey(meta.task);
            if (itemKey === except) continue;
            const inFolder = !!meta.scope && (counts.get(meta.scope) || 0) >= 2;
            // A pin inside a folder is not a top-level pin. A pinned folder is.
            if (inFolder) {
                if (pinnedWorkdirFolders.has(meta.scope)) keys.add(itemKey);
            } else if (meta.task.pinned) keys.add(itemKey);
        }
        return keys;
    };
    const placePinnedTaskOrder = (key: string, pinned: boolean) => {
        if (!key) return;
        setTaskListOrder(prev => {
            if (!prev.length) return prev;
            const next = placeTaskOrderKey(prev, key, pinned, topLevelPinnedKeys(key));
            writeTaskListOrder(next);
            return next;
        });
    };
    const directoryTaskKeys = (kind: TaskListFolderKind, directoryKey: string) => visibleTasks
        .filter(task => taskListFolderKind(task, archivedTaskKeys) === kind && taskWorkingDirectoryIdentity(task)?.key === directoryKey)
        .map(taskOrderKey);
    const placePinnedTaskInsideFolder = (key: string, pinned: boolean, siblingKeys: string[]) => {
        if (!key) return;
        setTaskListOrder(prev => {
            if (!prev.length) return prev;
            const siblings = new Set(siblingKeys);
            const pinnedSiblings = new Set<string>();
            for (const sibling of siblingKeys) {
                if (sibling === key) continue;
                const task = tasks.find(item => taskOrderKey(item) === sibling);
                if (task?.pinned) pinnedSiblings.add(sibling);
            }
            const next = placeTaskOrderKeyAmong(prev, key, pinned, siblings, pinnedSiblings);
            if (next === prev) return prev;
            writeTaskListOrder(next);
            return next;
        });
    };
    const pinWorkdirFolder = (kind: TaskListFolderKind, directoryKey: string) => {
        if (remoteRef.current.selected) {
            setWorkdirContextMenu(null);
            return;
        }
        const scope = taskWorkdirCollapseKey(kind, directoryKey);
        const willPin = !pinnedWorkdirFolders.has(scope);
        setPinnedWorkdirFolders(prev => {
            const next = new Set(prev);
            if (willPin) next.add(scope);
            else next.delete(scope);
            writePinnedWorkdirFolders(next);
            return next;
        });
        setWorkdirContextMenu(null);
        const block = directoryTaskKeys(kind, directoryKey);
        if (!willPin) {
            const restores = readWorkdirPinRestore();
            const snapshot = restores[scope];
            delete restores[scope];
            writeWorkdirPinRestore(restores);
            // Pin moved this block to the front. Put that order back only when
            // nothing has been dragged since, so a later drag is kept.
            if (!snapshot || !sameTaskOrder(taskListOrder, snapshot.after)) return;
            setTaskListOrder(snapshot.before);
            writeTaskListOrder(snapshot.before);
            return;
        }
        if (!block.length) return;
        setTaskListOrder(prev => {
            // Start from the list on screen. Appending tasks that are not in
            // the saved order would drop a newly created row to the bottom.
            const screen = flattenLayoutTaskKeys(visibleTasks, taskFolderOrder, archivedTaskKeys, pinnedWorkdirFolders, prev);
            const known = new Set(screen);
            const seeded = [...screen, ...prev.filter(key => !known.has(key))];
            const next = moveTaskKeysToFront(seeded, block);
            const restores = readWorkdirPinRestore();
            restores[scope] = { before: prev, after: next };
            writeWorkdirPinRestore(restores);
            writeTaskListOrder(next);
            return next;
        });
    };
    // One bar for first ListTasks and Hub restore. Unfiltered emptiness so an
    // empty status chip is not a full-list load, and "No tasks" cannot flash
    // while cloud restore can still add rows.
    const localTasksLoading = !remote.selected && tasksLoading && visibleTasks.length === 0;
    const showTaskListProgress = remote.selected
        ? remote.loading && remote.tasks.length === 0
        : (cloudSyncInProgress || localTasksLoading);
    const suppressEmptyState = visibleTasks.length === 0 && showTaskListProgress;
    const taskListProgressLabel = remote.selected
        ? textForLang(lang, 'Loading tasks from that computer…', '正在读取对方的任务…', '正在讀取對方的任務…')
        : localTasksLoading
            ? textForLang(lang, 'Loading tasks…', '任务加载中…', '任務載入中…')
            : textForLang(lang, 'Syncing cloud tasks…', '正在同步云端任务…', '正在同步雲端任務…');
    // Conditional chips (paused/shared) disappear when their count reaches
    // zero; fall back to the full list instead of trapping the user on an
    // empty view whose chip is no longer rendered.
    useEffect(() => {
        if (taskFilter === 'paused' && taskFilterCounts.paused === 0) setTaskFilter('all');
        if (taskFilter === 'shared' && taskFilterCounts.shared === 0) setTaskFilter('all');
    }, [taskFilter, taskFilterCounts]);
    useEffect(() => {
        setArchiveFilterDismissed(false);
        // Read the collapse set of the list on screen at the filter change
        // only. A remote tab must not inherit this computer's archive flag,
        // and toggling 会话 or 编程 later must not recapture it.
        const collapsed = remote.selected ? remoteCollapsedTaskFolders : collapsedTaskFolders;
        setArchiveFilterStartedCollapsed(collapsed.has('archive'));
    }, [taskFilter, workspaceFilter]);
    // Dock theme toggle mirrors the quick-settings theme chip; fall back to the
    // App root attribute when the caller does not pass themeMode explicitly.
    const headerThemeMode: 'light' | 'dark' = getPortalThemeMode(themeMode) === 'dark' ? 'dark' : 'light';
    const themeToggleLabel = headerThemeMode === 'dark'
        ? textForLang(lang, 'Switch to light mode', '切换到浅色模式', '切換到淺色模式')
        : textForLang(lang, 'Switch to dark mode', '切换到深色模式', '切換到深色模式');
    // Zero-count chips stay off the line (same conditional-chip rule the
    // paused/shared chips already followed): with the title sharing the row,
    // “进行中 0” style rows are noise — a chip returns the moment it has
    // tasks, or stays while it is the active filter so a selection can never
    // vanish under the cursor.
    const taskFilterChips = useMemo(() => {
        const chips: { key: TaskStatusFilter; label: string; count: number }[] = [
            { key: 'all', label: textForLang(lang, 'All', '全部', '全部'), count: visibleTasks.length },
        ];
        const statusChips: { key: Exclude<TaskStatusFilter, 'all'>; label: string; count: number }[] = [
            { key: 'running', label: textForLang(lang, 'In progress', '进行中', '進行中'), count: taskFilterCounts.running },
            { key: 'pending', label: textForLang(lang, 'Pending', '待处理', '待處理'), count: taskFilterCounts.pending },
            { key: 'completed', label: textForLang(lang, 'Completed', '已完成', '已完成'), count: taskFilterCounts.completed },
            // 'created by me' is dropped because it always equals 'all' here.
            { key: 'paused', label: textForLang(lang, 'Paused', '已暂停', '已暫停'), count: taskFilterCounts.paused },
            { key: 'shared', label: textForLang(lang, 'Shared with me', '分享给我的', '分享給我的'), count: taskFilterCounts.shared },
        ];
        for (const chip of statusChips) {
            if (chip.count > 0 || taskFilter === chip.key) chips.push(chip);
        }
        return chips;
    }, [lang, taskFilter, visibleTasks.length, taskFilterCounts]);
    const workspaceFilterChips = useMemo(() => {
        // No "all" chip here: the status row's 全部 already shows the total, and
        // a selected workspace chip toggles back off to "all" on a second click.
        const chips: { key: 'all' | TaskWorkspaceKind; label: string; count: number }[] = [];
        const kinds: { key: TaskWorkspaceKind; count: number }[] = [
            { key: 'local', count: workspaceFilterCounts.local },
            { key: 'cloud', count: workspaceFilterCounts.cloud },
            { key: 'remote', count: workspaceFilterCounts.remote },
        ];
        for (const kind of kinds) {
            if (kind.count > 0 || workspaceFilter === kind.key) {
                chips.push({ key: kind.key, label: workspaceKindLabel(kind.key, lang), count: kind.count });
            }
        }
        return chips;
    }, [lang, workspaceFilter, workspaceFilterCounts]);
    // All-local list on the default filter: the lone 本地 chip is redundant
    // with 全部, so the whole line stays hidden until cloud/remote tasks (or
    // an active workspace filter) give it something to say.
    const showWorkspaceFilterRow = workspaceFilter !== 'all'
        || workspaceFilterCounts.cloud > 0
        || workspaceFilterCounts.remote > 0;
    const taskListRef = useRef<HTMLDivElement | null>(null);
    const activeListedTask = useMemo(() => {
        if (!activeRowContext) return null;
        return visibleTasks.find(proj => matchesActiveTaskRowContext(proj, activeRowContext)) ?? null;
    }, [visibleTasks, activeRowContext]);
    const activeFolderKind = activeListedTask ? taskListFolderKind(activeListedTask, archivedTaskKeys) : null;
    const activeRowPresent = activeListedTask != null;
    // Identity of the task whose folder we already revealed. A fresh object for
    // the same task must not pop a folder the user just collapsed back open.
    const activeFolderExpandKey = activeFolderKind && activeRowContext
        ? `${activeFolderKind}\0${activeRowContext.expertId}\0${activeRowContext.activePath}\0${activeRowContext.activeWorkspaceId}`
        : '';
    const revealedFolderTaskKeyRef = useRef('');
    useEffect(() => {
        if (remote.selected) return;
        if (!activeFolderExpandKey || !activeFolderKind) return;
        // Archive stays collapsed until the user opens it, including when the
        // task they just archived is the one on screen.
        if (activeFolderKind === 'archive') return;
        if (revealedFolderTaskKeyRef.current === activeFolderExpandKey) return;
        revealedFolderTaskKeyRef.current = activeFolderExpandKey;
        setCollapsedTaskFolders(prev => {
            if (!prev.has(activeFolderKind)) return prev;
            const next = new Set(prev);
            next.delete(activeFolderKind);
            writeCollapsedTaskFolders(next);
            return next;
        });
    }, [activeFolderExpandKey, activeFolderKind, remote.selected]);
    // Only a row that is actually inside a directory folder. A lone task, or a
    // partner hidden by the current filter, must not clear that folder's collapse.
    const activeWorkdirKey = activeListedTask
        ? (workdirGroupIdByTaskKey.get(taskOrderKey(activeListedTask)) || '')
        : '';
    const activeWorkdirExpandKey = activeWorkdirKey && activeRowContext
        ? `${activeWorkdirKey}\0${activeRowContext.expertId}\0${activeRowContext.activePath}\0${activeRowContext.activeWorkspaceId}`
        : '';
    const revealedWorkdirTaskKeyRef = useRef('');
    useEffect(() => {
        if (remote.selected) return;
        if (!activeWorkdirExpandKey || !activeWorkdirKey) return;
        if (revealedWorkdirTaskKeyRef.current === activeWorkdirExpandKey) return;
        revealedWorkdirTaskKeyRef.current = activeWorkdirExpandKey;
        setCollapsedWorkdirFolders(prev => {
            if (!prev.has(activeWorkdirKey)) return prev;
            const next = new Set(prev);
            next.delete(activeWorkdirKey);
            writeCollapsedWorkdirFolders(next);
            return next;
        });
    }, [activeWorkdirExpandKey, activeWorkdirKey, remote.selected]);
    // Only the active folder's own expand state. Collapsing the other folder
    // must not scroll the list back to the current task.
    const activeFolderExpanded = !activeFolderKind || !collapsedTaskFolders.has(activeFolderKind);
    const activeWorkdirExpanded = !activeWorkdirKey || !collapsedWorkdirFolders.has(activeWorkdirKey);
    useEffect(() => {
        if (!taskListVisible || !activeRowPresent || !activeFolderExpanded || !activeWorkdirExpanded) return;
        const el = taskListRef.current?.querySelector('[data-active="true"]') as HTMLElement | null;
        if (!el || typeof el.scrollIntoView !== 'function') return;
        el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }, [taskListVisible, activeRowPresent, activeAssistantTask, activeFolderExpanded, activeWorkdirExpanded]);
    // Archive scrolls the collapsed 归档 header into view. Restore scrolls the
    // row once it is mounted back in 会话 or 编程.
    useEffect(() => {
        const pending = pendingListScrollRef.current;
        if (!pending) return;
        pendingListScrollRef.current = null;
        const root = taskListRef.current;
        if (!root) return;
        const scroll = (el: HTMLElement | null) => {
            if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
        };
        const rows = root.querySelectorAll<HTMLElement>('[data-task-order-key]');
        for (const row of rows) {
            if (row.getAttribute('data-task-order-key') !== pending.key) continue;
            scroll(row);
            return;
        }
        // A collapsed Archive does not mount the row. Show its header.
        if (pending.kind === 'folder') {
            scroll(root.querySelector<HTMLElement>('[data-testid="task-folder-toggle-archive"]'));
        }
    }, [archivedTaskKeys, collapsedTaskFolders, collapsedWorkdirFolders]);
    useEffect(() => {
        const ids = pendingRestoreWorkspaceIdsRef.current;
        if (!ids || ids.size === 0) return;
        const released = releasedCloudWorkspaceIdsRef.current;
        for (const id of ids) {
            if (released.has(id)) continue;
            if (!taskForCloudWorkspace(visibleTasks, id)) return;
        }
        finishCloudRestoreWait();
    }, [tasks]);

    const resetEditRemoteFields = () => {
        setEditRemotePath('');
        setEditRemoteName('');
        setEditHost('');
        setEditPort('22');
        setEditUser('');
        setEditPassword('');
        setEditWorkDir('');
        setEditError('');
        setEditInfo('');
    };

    const lastLocalCodingWorkDir = () => (
        tasks.find(t => agentModeFromTaskTags(t.tags) === 'coding_dev' && t.working_dir && !isCloudWorkspaceTask(t))?.working_dir
        || tasks.find(t => t.working_dir && !isCloudWorkspaceTask(t))?.working_dir
        || ''
    );

    const lastRemoteCodingMeta = () => {
        const lastRemote = tasks.find(t => agentModeFromTaskTags(t.tags) === 'remote_coding_dev');
        return remoteCodingMetaFromTaskTags(lastRemote?.tags);
    };

    /** Apply env defaults for a task mode. force=true overwrites (dialog open); false only fills blanks (mode toggle). */
    const applyEnvDefaultsForMode = (mode: '' | PureCodingAgentMode, force: boolean) => {
        if (mode === 'remote_coding_dev') {
            if (force) setNewTaskWorkingDir('');
            const meta = lastRemoteCodingMeta();
            if (force) {
                setRemoteHost(meta.host || '');
                setRemotePort(String(meta.port || 22));
                setRemoteUser(meta.user || '');
                setRemotePassword('');
                setRemoteWorkDir(meta.workDir || '');
            } else {
                // Keep any values the user already typed; never auto-fill password.
                setRemoteHost(prev => prev.trim() || meta.host || '');
                setRemoteUser(prev => prev.trim() || meta.user || '');
                setRemoteWorkDir(prev => prev.trim() || meta.workDir || '');
                setRemotePort(prev => {
                    const cur = prev.trim();
                    if (cur && cur !== '22') return prev;
                    return String(meta.port || 22);
                });
            }
            return;
        }
        // Local coding / ordinary chat: workdir defaults.
        if (force) {
            setNewTaskWorkingDir(lastLocalCodingWorkDir());
            setRemoteHost('');
            setRemotePort('22');
            setRemoteUser('');
            setRemotePassword('');
            setRemoteWorkDir('');
        } else {
            setNewTaskWorkingDir(prev => prev.trim() || lastLocalCodingWorkDir());
            // Drop password when leaving remote mode so it does not linger in form state.
            setRemotePassword('');
        }
    };

    const cancelSelectPlaceholderTimer = () => {
        if (selectPlaceholderTimerRef.current != null) {
            clearTimeout(selectPlaceholderTimerRef.current);
            selectPlaceholderTimerRef.current = null;
        }
        selectPlaceholderGenRef.current += 1;
    };

    const schedulePostOpenFocus = (mode: '' | PureCodingAgentMode, preferredFieldId?: string) => {
        cancelSelectPlaceholderTimer();
        const gen = selectPlaceholderGenRef.current;
        // After portaled dialog commits (setTimeout > rAF under React 18 batching).
        selectPlaceholderTimerRef.current = setTimeout(() => {
            selectPlaceholderTimerRef.current = null;
            if (!mountedRef.current || selectPlaceholderGenRef.current !== gen) return;
            if (preferredFieldId) {
                const preferred = document.getElementById(preferredFieldId) as HTMLInputElement | HTMLTextAreaElement | null;
                if (preferred && !preferred.disabled) {
                    preferred.focus();
                    if ('select' in preferred) preferred.select();
                    return;
                }
            }
            // Welcome param dialog fills the command before open; jump to empty env fields.
            if (mode === 'remote_coding_dev') {
                const ids = ['task-remote-host', 'task-remote-user', 'task-remote-password', 'task-remote-workdir'] as const;
                for (const id of ids) {
                    const el = document.getElementById(id) as HTMLInputElement | null;
                    if (el && !el.value.trim()) {
                        el.focus();
                        return;
                    }
                }
                (document.getElementById('task-remote-host') as HTMLInputElement | null)?.focus();
                return;
            }
            (document.getElementById('task-working-directory') as HTMLButtonElement | null)?.focus();
        }, 0);
    };

    const openCreateDialog = (prefill?: {
        mode?: '' | PureCodingAgentMode;
        name?: string;
        workingDir?: string;
        remote?: OpenCreateCodingTaskDetail['remote'];
        remoteSafety?: OpenCreateCodingTaskDetail['remoteSafety'];
        cloud?: boolean;
        cloudWorkspaceId?: string;
    }, opts?: { force?: boolean }) => {
        // The in-flight create guard applies to the manual "+" path. Event-driven
        // fallbacks pass force so a request is never dropped silently; dialog
        // controls stay disabled by `creatingTask` until the in-flight create settles.
        if (editSaving || editTesting) return;
        if (!opts?.force && creatingTaskRef.current) return;
        if ((prefill?.cloud || prefill?.cloudWorkspaceId) && !showCloudWorkspaceCreation) return;
        if (taskContextMenu) setTaskContextMenu(null);
        setWorkdirContextMenu(null);
        closeCloudOverview();
        // Avoid stacking create + edit modals.
        if (editRemoteOpen) {
            editRemoteFetchGenRef.current += 1;
            setEditRemoteOpen(false);
            resetEditRemoteFields();
        }
        const openAsCloud = !!(prefill?.cloud || prefill?.cloudWorkspaceId);
        const mode = openAsCloud ? '' : (prefill?.mode ?? '');
        // Welcome templates: normalize whitespace + clamp to textarea maxLength.
        const name = typeof prefill?.name === 'string'
            ? normalizeTaskCommandInput(prefill.name)
            : '';
        setNewTaskName(name);
        setNewTaskMode(mode);
        setRemoteSafety(mode === 'remote_coding_dev' ? prefill?.remoteSafety : undefined);
        applyEnvDefaultsForMode(mode, true);
        // Welcome param dialog may already collect env — prefer those over defaults.
        if (mode === 'coding_dev' && typeof prefill?.workingDir === 'string' && prefill.workingDir.trim()) {
            setNewTaskWorkingDir(prefill.workingDir.trim());
        }
        if (mode === 'remote_coding_dev' && prefill?.remote) {
            const r = prefill.remote;
            if (r.host?.trim()) setRemoteHost(r.host.trim());
            if (r.user?.trim()) setRemoteUser(r.user.trim());
            if (r.workDir?.trim()) setRemoteWorkDir(r.workDir.trim());
            if (r.port > 0) setRemotePort(String(r.port));
            if (r.password) setRemotePassword(r.password);
        }
        setCreateError('');
        setTaskListNotice('');
        setWorkspaceKind(openAsCloud ? 'cloud' : 'local');
        setSelectedCloudWorkspaceId((prefill?.cloudWorkspaceId || '').trim());
        setRenamingCloudWorkspaceId('');
        setRenameCloudWorkspaceValue('');
        setDeleteConfirmCloudWorkspaceId('');
        setCreateDialogOpen(true);
        // A forced welcome event may replace the form while another create is
        // still in flight. Its eventual completion must not close or overwrite
        // this newer dialog.
        createTaskGenRef.current += 1;
        schedulePostOpenFocus(mode, openAsCloud ? 'task-management-cloud-workspace-mode' : undefined);
        const entitlementGen = ++entitlementFetchGenRef.current;
        void (async () => {
            const applyEntitlement = (next: CloudEntitlementState) => {
                if (!mountedRef.current || entitlementFetchGenRef.current !== entitlementGen) return;
                setCloudEntitlement(next);
            };
            if (typeof CloudWorkspaceEntitlement !== 'function') {
                applyEntitlement(disabledCloudEntitlement());
                return;
            }
            try {
                const ent = await CloudWorkspaceEntitlement() as CloudEntitlementState | null;
                applyEntitlement(normalizeCloudEntitlement(ent));
            } catch {
                // Binding throw: keep last successful enabled; never fake a grant revocation.
                if (!mountedRef.current || entitlementFetchGenRef.current !== entitlementGen) return;
                setCloudEntitlement(prev => {
                    if (prev == null) {
                        return { enabled: false, hub_unavailable: true, banner: '', workspaces: [], deleted: [] };
                    }
                    if (prev.hub_unavailable) return prev;
                    return { ...prev, hub_unavailable: true };
                });
            }
        })();
    };
    const openCreateDialogRef = useRef(openCreateDialog);
    openCreateDialogRef.current = openCreateDialog;

    // Welcome software-dev cards: open create-task or auto-create when env is complete.
    useEffect(() => {
        const handler = (event: Event) => {
            const detail = (event as CustomEvent<OpenCreateCodingTaskDetail>).detail || {};
            const mode = detail.mode === 'remote_coding_dev' || detail.mode === 'coding_dev'
                ? detail.mode
                : undefined;
            if (!mode) return;
            const name = typeof detail.name === 'string' ? detail.name : '';
            const workingDir = typeof detail.workingDir === 'string' ? detail.workingDir : undefined;
            const remote = detail.remote;
            const remoteSafety = detail.remoteSafety;

            if (detail.autoCreate) {
                const taskName = normalizeTaskCommandInput(name);
                // Another create in flight: fall back to prefilled dialog instead of dropping the request.
                if (taskName && !creatingTaskRef.current) {
                    void (async () => {
                        const createGen = ++createTaskGenRef.current;
                        creatingTaskRef.current = true;
                        setCreatingTask(true);
                        setCreatingTaskMode(mode);
                        setCreateError('');
                        try {
                            if (mode === 'remote_coding_dev') {
                                if (!remote?.host?.trim() || !remote?.user?.trim() || !remote?.password || !remote?.workDir?.trim()) {
                                    throw new Error('remote env incomplete');
                                }
                                const portNum = remote.port == null
                                    ? 22
                                    : Number.isInteger(remote.port) && remote.port > 0 && remote.port < 65536
                                        ? remote.port
                                        : null;
                                if (portNum == null) {
                                    throw new Error(textForLang(lang, 'Port must be a whole number from 1 to 65535.', '端口必须是 1 到 65535 之间的整数。', '連接埠必須是 1 到 65535 之間的整數。'));
                                }
                                await createTask(taskName, undefined, 'remote_coding_dev', {
                                    host: remote.host.trim(),
                                    port: portNum,
                                    user: remote.user.trim(),
                                    password: remote.password,
                                    workDir: remote.workDir.trim(),
                                    safety: remoteSafety,
                                });
                            } else {
                                const dir = (workingDir || '').trim();
                                if (dir) await createTask(taskName, dir, 'coding_dev');
                                else await createTask(taskName, undefined, 'coding_dev');
                            }
                        } catch (err) {
                            console.error('[SidebarTaskManagement] autoCreate coding task failed:', err);
                            // Release the in-flight flag first: openCreateDialog refuses to
                            // open while creatingTaskRef is set, which would silently swallow
                            // the failure (the welcome param dialog is already closed).
                            creatingTaskRef.current = false;
                            if (mountedRef.current) {
                                setCreatingTask(false);
                                setCreatingTaskMode('');
                            }
                            // Fall back to dialog with prefilled fields so user can fix and retry.
                            if (mountedRef.current && createTaskGenRef.current === createGen) {
                                openCreateDialogRef.current({
                                    mode,
                                    name: taskName,
                                    workingDir,
                                    remote,
                                    remoteSafety,
                                });
                                const msg = extractErrorMessage(err);
                                if (msg) setCreateError(msg);
                                if (mode === 'remote_coding_dev') {
                                    schedulePostOpenFocus(mode, 'task-remote-password');
                                }
                            }
                        } finally {
                            creatingTaskRef.current = false;
                            if (mountedRef.current) {
                                setCreatingTask(false);
                                setCreatingTaskMode('');
                            }
                        }
                    })();
                    return;
                }
            }

            // Fall back to the prefilled dialog (force: a create may still be in
            // flight — the dialog shows it as busy instead of dropping the request).
            openCreateDialogRef.current(
                {
                    mode,
                    name,
                    workingDir,
                    remote,
                    remoteSafety,
                },
                { force: true },
            );
        };
        window.addEventListener(EVENT_OPEN_CREATE_CODING_TASK, handler);
        return () => window.removeEventListener(EVENT_OPEN_CREATE_CODING_TASK, handler);
    }, [createTask]);

    const closeCreateDialog = () => {
        if (creatingTaskRef.current) return;
        cancelSelectPlaceholderTimer();
        setCreateDialogOpen(false);
        setNewTaskName('');
        setNewTaskWorkingDir('');
        setNewTaskMode('');
        setCreateExpertId('');
        setExpertPickerOpen(false);
        setExpertFilter('');
        setCreateLatexTemplateId('');
        setLatexTemplatePickerOpen(false);
        setRemoteHost('');
        setRemotePort('22');
        setRemoteUser('');
        setRemotePassword('');
        setRemoteWorkDir('');
        setRemoteSafety(undefined);
        setCreateError('');
        setWorkspaceKind('local');
        setSelectedCloudWorkspaceId('');
        setRenamingCloudWorkspaceId('');
        setRenameCloudWorkspaceValue('');
        setDeleteConfirmCloudWorkspaceId('');
        setCloudWorkspaceBusy(false);
    };

    const closeEditRemoteDialog = () => {
        if (editSaving || editTesting) return;
        editRemoteFetchGenRef.current += 1; // invalidate in-flight meta fetch
        setEditRemoteOpen(false);
        resetEditRemoteFields();
    };

    const openEditRemoteDialog = async (projectPath: string, name: string, tags?: string[]) => {
        if (editSaving || editTesting) return;
        setTaskContextMenu(null);
        // Avoid stacking create + edit modals.
        setCreateDialogOpen(false);
        setEditError('');
        setEditInfo('');
        setEditPassword('');
        setEditRemotePath(projectPath);
        setEditRemoteName(name);
        // Prefill from tags immediately, then refresh from backend.
        const fromTags = remoteCodingMetaFromTaskTags(tags);
        setEditHost(fromTags.host);
        setEditUser(fromTags.user);
        setEditPort(String(fromTags.port || 22));
        setEditWorkDir(fromTags.workDir);
        setEditRemoteOpen(true);
        const fetchGen = ++editRemoteFetchGenRef.current;
        try {
            const meta = await GetRemoteCodingTaskMeta(projectPath);
            if (!mountedRef.current || fetchGen !== editRemoteFetchGenRef.current) return;
            // Prefer backend meta when present; keep tag prefill when fields are empty.
            if (meta?.host != null && String(meta.host).trim()) setEditHost(String(meta.host).trim());
            if (meta?.user != null && String(meta.user).trim()) setEditUser(String(meta.user).trim());
            if (meta?.port != null && Number(meta.port) > 0) setEditPort(String(meta.port));
            if (meta?.work_dir != null && String(meta.work_dir).trim()) setEditWorkDir(String(meta.work_dir).trim());
        } catch {
            /* tags prefill is enough */
        }
    };

    const parseEditPort = () => {
        const portNum = Number.parseInt(editPort.trim() || '22', 10);
        return Number.isFinite(portNum) && portNum > 0 && portNum < 65536 ? portNum : 22;
    };

    const submitEditRemote = async () => {
        if (editSaving || editTesting || !editRemotePath) return;
        const pathAtSave = editRemotePath;
        const host = editHost.trim();
        const user = editUser.trim();
        const workDir = editWorkDir.trim();
        const port = parseEditPort();
        if (!host || !user || !workDir) {
            setEditError(textForLang(lang, 'Please fill host, username, and remote work directory.', '请填写主机、用户名和远程工作目录。', '請填寫主機、使用者名稱和遠端工作目錄。'));
            return;
        }
        const genAtSave = editRemoteFetchGenRef.current;
        setEditSaving(true);
        setEditError('');
        setEditInfo('');
        try {
            await UpdateRemoteCodingTaskMeta(pathAtSave, host, user, workDir, port);
            if (!mountedRef.current) return;
            refreshTasks();
            // Dialog stays open for optional Test SSH; only show status if still on this task.
            if (editRemotePath === pathAtSave && editRemoteFetchGenRef.current === genAtSave) {
                setEditInfo(textForLang(lang, 'Remote settings saved. Password is not stored — reconnect with the password when needed.', '远程设置已保存。密码不会落盘，下次连接时请重新输入。', '遠端設定已儲存。密碼不會落盤，下次連線時請重新輸入。'));
            }
        } catch (error) {
            if (mountedRef.current && editRemotePath === pathAtSave && editRemoteFetchGenRef.current === genAtSave) {
                setEditError(extractErrorMessage(error) || textForLang(lang, 'Failed to save remote settings', '保存远程设置失败', '儲存遠端設定失敗'));
            }
        } finally {
            if (mountedRef.current) setEditSaving(false);
        }
    };

    const testEditRemoteSSH = async () => {
        if (editSaving || editTesting) return;
        const pathAtTest = editRemotePath;
        const genAtTest = editRemoteFetchGenRef.current;
        const host = editHost.trim();
        const user = editUser.trim();
        const password = editPassword;
        const workDir = editWorkDir.trim();
        const port = parseEditPort();
        if (!host || !user || !password || !workDir) {
            setEditError(textForLang(lang, 'Please fill host, username, password, and remote work directory to test.', '测试连接需填写主机、用户名、密码和远程工作目录。', '測試連線需填寫主機、使用者名稱、密碼和遠端工作目錄。'));
            return;
        }
        setEditTesting(true);
        setEditError('');
        setEditInfo('');
        try {
            const msg = await TestRemoteSSHConnection(host, user, password, workDir, port);
            // In-dialog status only — avoid a second modal on top of the edit dialog.
            if (mountedRef.current && editRemotePath === pathAtTest && editRemoteFetchGenRef.current === genAtTest) {
                setEditInfo(msg || textForLang(lang, 'SSH connection OK', 'SSH 连接成功', 'SSH 連線成功'));
            }
        } catch (error) {
            if (mountedRef.current && editRemotePath === pathAtTest && editRemoteFetchGenRef.current === genAtTest) {
                setEditError(extractErrorMessage(error) || textForLang(lang, 'SSH connection failed', 'SSH 连接失败', 'SSH 連線失敗'));
            }
        } finally {
            if (mountedRef.current) setEditTesting(false);
        }
    };

    const selectWorkingDir = async () => {
        if (creatingTaskRef.current || selectingWorkingDir) return;
        setSelectingWorkingDir(true);
        try {
            const dir = await SelectWorkingDir();
            if (!dir) return;
            if (isCloudWorkspacePath(dir)) {
                setCreateError(textForLang(lang, 'That folder is a cloud workspace cache. Pick another folder, or use a Cloud workspace task instead.', '\u8be5\u76ee\u5f55\u662f\u4e91\u7aef\u5de5\u4f5c\u533a\u7f13\u5b58\u76ee\u5f55\uff0c\u8bf7\u9009\u62e9\u5176\u4ed6\u76ee\u5f55\uff0c\u6216\u6539\u7528\u4e91\u7aef\u5de5\u4f5c\u533a\u4efb\u52a1\u3002', '\u8a72\u76ee\u9304\u662f\u96f2\u7aef\u5de5\u4f5c\u5340\u5feb\u53d6\u76ee\u9304\uff0c\u8acb\u9078\u64c7\u5176\u4ed6\u76ee\u9304\uff0c\u6216\u6539\u7528\u96f2\u7aef\u5de5\u4f5c\u5340\u4efb\u52d9\u3002'));
                return;
            }
            setCreateError('');
            setNewTaskWorkingDir(dir);
        } catch (error) {
            console.error('[SidebarTaskManagement] SelectWorkingDir failed:', error);
        } finally {
            setSelectingWorkingDir(false);
        }
    };

    const browseCloudWorkspace = async (workspaceId: string, projectPath?: string, tags?: string[], workingDir?: string) => {
        const id = workspaceId.trim();
        const path = (projectPath || '').trim();
        if (!id || !path) return;
        const generation = ++cloudBrowseGenerationRef.current;
        cloudBrowseTaskPathRef.current = path;
        const knownWorkingDir = (workingDir || '').trim();
        let cacheDirFn: typeof CloudWorkspaceCacheDir | null = null;
        let prepareCloudFn: typeof PrepareCloudWorkspace | null = null;
        try { cacheDirFn = typeof CloudWorkspaceCacheDir === 'function' ? CloudWorkspaceCacheDir : null; } catch { cacheDirFn = null; }
        try { prepareCloudFn = typeof PrepareCloudWorkspace === 'function' ? PrepareCloudWorkspace : null; } catch { prepareCloudFn = null; }
        const browseTask = (resolvedWorkingDir: string): TaskManagementItem => ({
            project_path: path,
            working_dir: resolvedWorkingDir || undefined,
            tags,
        });
        const isCurrent = () => mountedRef.current
            && cloudBrowseGenerationRef.current === generation
            && cloudBrowseTaskPathRef.current === path;
        const clearProgress = () => {
            if (cloudBrowseTaskPathRef.current === path) {
                cloudBrowseTaskPathRef.current = null;
                if (mountedRef.current) setCloudBrowseProgress(null);
            }
        };
        const openNative = async (resolvedWorkingDir: string): Promise<boolean | null> => {
            const resolved = resolvedWorkingDir.trim();
            if (!resolved) return false;
            let openProjectDirectory: typeof OpenProjectDirectory | null = null;
            try { openProjectDirectory = typeof OpenProjectDirectory === 'function' ? OpenProjectDirectory : null; } catch { openProjectDirectory = null; }
            if (!openProjectDirectory) return null;
            // Wails normally resolves immediately, but a native shell can
            // leave the Promise pending. Continue in-app after a short bound;
            // explicit rejection remains a hard failure for cache fallback.
            return await new Promise<boolean | null>((resolve) => {
                let settled = false;
                let timeoutId: number | undefined;
                const finish = (result: boolean | null) => {
                    if (settled) return;
                    settled = true;
                    if (timeoutId !== undefined) window.clearTimeout(timeoutId);
                    resolve(result);
                };
                timeoutId = window.setTimeout(() => finish(null), 500);
                try {
                    Promise.resolve(openProjectDirectory!(resolved)).then(
                        () => finish(true),
                        () => finish(false),
                    );
                } catch {
                    finish(false);
                }
            });
        };
        const reveal = async (resolvedWorkingDir: string) => {
            const resolved = resolvedWorkingDir.trim();
            if (!resolved) return false;
            // A pending or rejected native opener must not block the in-app
            // reveal. The task rebind and event below are the reliable
            // cross-platform path.
            await openNative(resolved);
            if (!isCurrent()) return true;
            try {
                const resumed = resumeTask(path, browseTask(resolved));
                if (resumed && typeof (resumed as Promise<unknown>).then === 'function') await resumed;
            } catch {
                return false;
            }
            if (!isCurrent()) return true;
            window.dispatchEvent(new CustomEvent(REVEAL_CLOUD_WORKSPACE_FILES_EVENT, {
                detail: { projectPath: path, workingDir: resolved },
            }));
            return true;
        };
        const showBrowseError = (error: unknown, fallback = textForLang(lang, 'Unable to open the local cache folder.', '无法打开本地缓存文件夹', '無法開啟本機快取資料夾')) => {
            if (!isCurrent()) return;
            const raw = extractErrorMessage(error);
            const scrubbed = scrubCloudWorkspaceError(raw, fallback);
            const genericNativeFailure = /^(not a directory|the system cannot find the path specified|path not found)$/i.test(raw.trim());
            setTaskListNotice(genericNativeFailure ? fallback : (scrubbed || fallback));
        };
        setTaskListNotice('');
        setCloudBrowseProgress(textForLang(lang, 'Opening cloud workspace…', '正在打开云端工作区…', '正在開啟雲端工作區…'));
        try {
            // A known cache path is local and should be opened immediately. If it
            // fails, keep the task resumable but do not trigger a Hub round-trip.
            const knownWorkspaceId = cloudWorkspaceIdFromPath(knownWorkingDir);
            let knownCacheAttempted = false;
            const canResolveCloudCache = !!cacheDirFn;
            // A path with a different workspace suffix is stale, but probe its
            // native opener first for compatibility with older hosts. Never
            // reveal that stale path in-app; resolve the durable workspace id
            // to a current cache before committing the tab.
            if (knownWorkingDir && knownWorkspaceId && knownWorkspaceId !== id && cacheDirFn) {
                knownCacheAttempted = true;
                await openNative(knownWorkingDir);
                try {
                    const cached = await cacheDirFn(id) as { local_path?: string; LocalPath?: string };
                    const cachedPath = cloudProvisionText(cached, 'local_path', 'LocalPath');
                    if (cachedPath && cachedPath !== knownWorkingDir) {
                        const recovered = await reveal(cachedPath);
                        if (recovered || !isCurrent()) return;
                    }
                } catch { /* continue with preparation */ }
            } else if (knownWorkingDir && (knownWorkspaceId === id || !canResolveCloudCache)) {
                const opened = await reveal(knownWorkingDir);
                if (!opened && isCurrent()) {
                    try { await resumeTask(path, browseTask(knownWorkingDir)); } catch { /* keep the local error visible */ }
                    showBrowseError(new Error('not a directory'));
                    return;
                }
                if (opened || !isCurrent()) return;
            }

            // Resolve an existing on-disk cache before acquiring a lease. This
            // keeps Browse fast and offline when a prior session already exists.
            let cachedPath = '';
            if (!knownCacheAttempted && cacheDirFn) {
                try {
                    const cached = await cacheDirFn(id) as { local_path?: string; LocalPath?: string };
                    cachedPath = cloudProvisionText(cached, 'local_path', 'LocalPath');
                } catch {
                    cachedPath = '';
                }
            }
            if (cachedPath) {
                const opened = await reveal(cachedPath);
                if (opened || !isCurrent()) return;
                // A stale cache path is not a reason to contact Hub if it was
                // explicitly returned as the local cache; surface the error and
                // keep the durable task row available for retry.
                try { await resumeTask(path, browseTask(cachedPath)); } catch { /* keep the local error visible */ }
                showBrowseError(new Error('not a directory'));
                return;
            }

            if (!prepareCloudFn && !isExplicitTaskCopy(tags) && cloudWorkspaceSharePermissionFromTags(tags) !== 'read') {
                throw new Error(textForLang(lang, 'Cloud workspace preparation is unavailable.', '云端工作区准备功能不可用', '雲端工作區準備功能不可用'));
            }
            // A copy or a read-only share must not take a writer lease. Prepare
            // also replaces the pending transcript bundle; Resume keeps that
            // bundle for the canonical task.
            let preparedPath = '';
            if (isExplicitTaskCopy(tags) || cloudWorkspaceSharePermissionFromTags(tags) === 'read') {
                const bound = await ResumeCloudWorkspaceTask(id, path);
                preparedPath = cloudProvisionText(bound, 'working_dir', 'WorkingDir');
            } else {
                const prepared = await prepareCloudFn!(id) as { local_path?: string; LocalPath?: string };
                preparedPath = cloudProvisionText(prepared, 'local_path', 'LocalPath');
            }
            if (!preparedPath) throw new Error(textForLang(lang, 'Cloud workspace folder is not available.', '云端工作区目录不可用', '雲端工作區目錄不可用'));
            const opened = await reveal(preparedPath);
            if (!opened && isCurrent()) {
                try { await resumeTask(path, browseTask(preparedPath)); } catch { /* keep the local error visible */ }
                showBrowseError(new Error('not a directory'));
            }
        } catch (error) {
            try { if (isCurrent()) await resumeTask(path, browseTask(knownWorkingDir)); } catch { /* keep the preparation error visible */ }
            showBrowseError(error);
        } finally {
            clearProgress();
        }
    };

    const cloudGranted = showCloudWorkspaceCreation && cloudEntitlement?.enabled === true;
    const cloudQuota = Number(cloudEntitlement?.quota) || 0;
    const cloudCreateSelected = cloudGranted && workspaceKind === 'cloud' && newTaskMode !== 'remote_coding_dev';
    const cloudWorkspaces = cloudEntitlement?.workspaces || [];
    // Task rows can share the same workspace; build the lookup once per
    // entitlement update instead of scanning the Hub list for every row.
    const cloudWorkspaceNames = useMemo(
        () => cloudWorkspaceNameMapFromEntitlement(cloudEntitlement),
        [cloudEntitlement],
    );
    const cloudUsed = Math.max(Number(cloudEntitlement?.used) || 0, cloudWorkspaces.length);
    const cloudQuotaReached = cloudGranted && cloudQuota > 0 && cloudUsed >= cloudQuota;
    const cloudDeletedRowBusy = creatingTask || cloudWorkspaceBusy || cloudRestorePending;
    const cloudDeleted = cloudEntitlement?.deleted || [];
    const cloudDeniedReason = cloudWorkspaceDeniedReason(lang, cloudEntitlement);
    const boundCloudWorkspaceIds = useMemo(() => {
        const ids = new Set<string>();
        for (const task of tasks) {
            const id = cloudWorkspaceIdFromTask(task);
            if (id) ids.add(id);
        }
        return ids;
    }, [tasks]);
    const boundCloudWorkspaces = useMemo(
        () => cloudWorkspaces.filter(row => !!taskForCloudWorkspace(visibleTasks, row.id || '')),
        [cloudWorkspaces, visibleTasks],
    );
    const blankCloudWorkspaces = useMemo(
        () => cloudWorkspaces.filter(row => !taskForCloudWorkspace(visibleTasks, row.id || '')),
        [cloudWorkspaces, visibleTasks],
    );
    const overviewSummary = cloudOverviewSummary(
        lang,
        cloudWorkspaces.length,
        cloudQuota,
        boundCloudWorkspaces.length,
        blankCloudWorkspaces.length,
    );
    // A deleted or refreshed workspace must not leave the detail pane blank
    // while other workspaces are still listed.
    const overviewSelectionId = cloudWorkspaces.some(row => (row.id || '').trim() === manageWorkspaceId.trim())
        ? manageWorkspaceId.trim()
        : (cloudWorkspaces[0]?.id || '').trim();

    const reloadCloudEntitlement = async () => {
        if (typeof CloudWorkspaceEntitlement !== 'function') return;
        const overviewGen = ++overviewFetchGenRef.current;
        try {
            const ent = await CloudWorkspaceEntitlement() as CloudEntitlementState | null;
            if (!mountedRef.current || overviewFetchGenRef.current !== overviewGen) return;
            setCloudEntitlement(normalizeCloudEntitlement(ent));
        } catch {
            if (!mountedRef.current || overviewFetchGenRef.current !== overviewGen) return;
            setCloudEntitlement(prev => {
                if (prev == null) {
                    return { enabled: false, hub_unavailable: true, banner: '', workspaces: [], deleted: [] };
                }
                if (prev.hub_unavailable) return prev;
                return { ...prev, hub_unavailable: true };
            });
        }
    };

    const openCloudOverview = () => {
        if (creatingTaskRef.current) return;
        if (taskContextMenu) setTaskContextMenu(null);
        setWorkdirContextMenu(null);
        if (createDialogOpen) closeCreateDialog();
        if (editRemoteOpen) closeEditRemoteDialog();
        setCreateError('');
        setManageWorkspaceId('');
        setCloudOverviewOpen(true);
        // Invalidate an in-flight create-dialog entitlement apply without
        // cancelling Hub → sidebar restore (restore no longer keys off this gen).
        entitlementFetchGenRef.current += 1;
        void reloadCloudEntitlement();
    };

    const openBoundCloudWorkspace = (workspaceId: string) => {
        const task = taskForCloudWorkspace(visibleTasks, workspaceId);
        if (!task) {
            if (cloudRestorePending) return;
            openCreateDialog({ cloud: true, cloudWorkspaceId: workspaceId });
            return;
        }
        if (!assistantReady) {
            onTaskSwitchBlocked?.();
            return;
        }
        closeCloudOverview();
        void handleTaskDoubleClick(task);
    };

    const openBlankCloudWorkspace = (workspaceId?: string) => {
        if (cloudRestorePending) return;
        openCreateDialog({ cloud: true, cloudWorkspaceId: workspaceId });
    };

    useEffect(() => {
        if (!cloudOverviewOpen) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape') return;
            // Escape while an IME candidate list is open belongs to the input method.
            if (event.isComposing || event.keyCode === 229) return;
            // This capture listener is registered before CustomDialog's, so skip while a confirm owns Escape.
            if (forceDeleteConfirmOpenRef.current || document.querySelector('.custom-dialog')) return;
            // The file tree's own menu listener closes the context menu. Leave both dialogs up.
            if (document.querySelector('[data-testid="code-preview-workspace-context-menu"]')) return;
            // Properties sit inside the file dialog. Its listener closes that panel first.
            if (cloudFilesWorkspaceRef.current && document.querySelector('[data-testid="task-cloud-overview-files-dialog"] [data-testid="code-preview-workspace-properties"]')) return;
            if (cloudFilesWorkspaceRef.current) {
                event.preventDefault();
                event.stopPropagation();
                setCloudFilesWorkspace(null);
                return;
            }
            event.preventDefault();
            // Leave the dialog up while a rename or delete prompt is open; the next Escape closes it.
            if (cloudOverviewEditorRef.current.renaming || cloudOverviewEditorRef.current.confirming) {
                event.stopPropagation();
                setRenamingCloudWorkspaceId('');
                setRenameCloudWorkspaceValue('');
                setDeleteConfirmCloudWorkspaceId('');
                return;
            }
            closeCloudOverview();
        };
        window.addEventListener('keydown', onKeyDown, true);
        const focusTimer = window.setTimeout(() => {
            cloudOverviewDialogRef.current?.focus();
        }, 0);
        return () => {
            window.removeEventListener('keydown', onKeyDown, true);
            window.clearTimeout(focusTimer);
        };
    }, [cloudOverviewOpen]);

    useEffect(() => {
        if (!taskContextMenu) return;
        const close = () => setTaskContextMenu(null);
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
            event.preventDefault();
            event.stopPropagation();
            close();
        };
        window.addEventListener('keydown', onKeyDown, true);
        // The menu is position:fixed to the click point. Scrolling the task
        // list or resizing the window would leave it floating off the row.
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            window.removeEventListener('keydown', onKeyDown, true);
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [setTaskContextMenu, taskContextMenu]);

    useEffect(() => {
        if (!cloudContextMenu) return;
        const close = () => setCloudContextMenu(null);
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
            event.preventDefault();
            event.stopPropagation();
            close();
        };
        window.addEventListener('keydown', onKeyDown, true);
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            window.removeEventListener('keydown', onKeyDown, true);
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [cloudContextMenu]);

    useEffect(() => {
        if (!workdirContextMenu) return;
        const close = () => setWorkdirContextMenu(null);
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
            event.preventDefault();
            event.stopPropagation();
            close();
        };
        window.addEventListener('keydown', onKeyDown, true);
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            window.removeEventListener('keydown', onKeyDown, true);
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [workdirContextMenu]);

    useEffect(() => {
        if (!cloudCreateSelected) return;
        const rows = cloudEntitlement?.workspaces || [];
        if (selectedCloudWorkspaceId && rows.some(row => row.id === selectedCloudWorkspaceId)) return;
        const firstId = pickDefaultCloudWorkspaceId(rows, boundCloudWorkspaceIds);
        if (firstId) setSelectedCloudWorkspaceId(firstId);
    }, [boundCloudWorkspaceIds, cloudCreateSelected, cloudEntitlement, selectedCloudWorkspaceId]);

    const resetCloudWorkspaceEditors = () => {
        setRenamingCloudWorkspaceId('');
        setRenameCloudWorkspaceValue('');
        setDeleteConfirmCloudWorkspaceId('');
    };

    const selectCreateTaskType = (id: CreateTaskTypeId) => {
        if (creatingTask || cloudWorkspaceBusy) return;
        if (id === 'cloud') {
            if (!cloudGranted) return;
            if (workspaceKind === 'cloud') return;
            setWorkspaceKind('cloud');
            if (newTaskMode !== '') {
                setNewTaskMode('');
                setRemoteSafety(undefined);
                applyEnvDefaultsForMode('', false);
            }
            setCreateError('');
            resetCloudWorkspaceEditors();
            if (!selectedCloudWorkspaceId) {
                const firstId = pickDefaultCloudWorkspaceId(cloudWorkspaces, boundCloudWorkspaceIds);
                if (firstId) setSelectedCloudWorkspaceId(firstId);
            }
            return;
        }
        const nextMode: '' | 'coding_dev' | 'remote_coding_dev' = id === 'coding_dev'
            ? 'coding_dev'
            : id === 'remote_coding_dev'
                ? 'remote_coding_dev'
                : '';
        if (newTaskMode === nextMode && workspaceKind !== 'cloud') return;
        setNewTaskMode(nextMode);
        if (nextMode !== '') {
            // Expert selection only applies to the chat task type.
            setCreateExpertId('');
            setExpertPickerOpen(false);
            setExpertFilter('');
            setCreateLatexTemplateId('');
            setLatexTemplatePickerOpen(false);
        }
        setWorkspaceKind('local');
        if (nextMode === 'remote_coding_dev') {
            setSelectedCloudWorkspaceId('');
            resetCloudWorkspaceEditors();
        } else {
            setRemoteSafety(undefined);
        }
        setCreateError('');
        applyEnvDefaultsForMode(nextMode, false);
    };

    const provisionNewCloudWorkspace = async (name = ''): Promise<string> => {
        if (typeof CreateCloudWorkspace !== 'function') {
            throw new Error(textForLang(lang, 'Failed to create cloud workspace', '新建云端工作区失败', '新建雲端工作區失敗'));
        }
        const created = asCloudWorkspaceRow(await CreateCloudWorkspace(name));
        const id = (created?.id || '').trim();
        if (!id) throw new Error(textForLang(lang, 'Failed to create cloud workspace', '新建云端工作区失败', '新建雲端工作區失敗'));
        entitlementFetchGenRef.current += 1;
        overviewFetchGenRef.current += 1;
        invalidateCloudWorkspaceTaskRestore();
        setCloudEntitlement(prev => {
            const workspaces = [...(prev?.workspaces || []).filter(row => row.id !== id), created!];
            const deleted = (prev?.deleted || []).filter(row => row.id !== id);
            return {
                ...(prev || {}),
                enabled: true,
                used: workspaces.length,
                workspaces,
                deleted,
            };
        });
        setSelectedCloudWorkspaceId(id);
        setManageWorkspaceId(id);
        resetCloudWorkspaceEditors();
        return id;
    };

    const createNewCloudWorkspace = async () => {
        if (!cloudGranted || cloudQuotaReached || !beginCloudWorkspaceBusy()) return;
        setCreateError('');
        try {
            await provisionNewCloudWorkspace();
        } catch (error) {
            setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to create cloud workspace', '新建云端工作区失败', '新建雲端工作區失敗'));
        } finally {
            endCloudWorkspaceBusy();
        }
    };

    const renameSelectedCloudWorkspace = async (id: string) => {
        const workspaceId = id.trim();
        const name = renameCloudWorkspaceValue.trim();
        if (!workspaceId || !name || typeof RenameCloudWorkspace !== 'function') {
            resetCloudWorkspaceEditors();
            return;
        }
        if (!beginCloudWorkspaceBusy()) return;
        setCreateError('');
        try {
            const renamed = asCloudWorkspaceRow(await RenameCloudWorkspace(workspaceId, name)) || { id: workspaceId, name };
            entitlementFetchGenRef.current += 1;
            setCloudEntitlement(prev => ({
                ...(prev || {}),
                workspaces: (prev?.workspaces || []).map(row => row.id === workspaceId ? { ...row, ...renamed, id: workspaceId } : row),
            }));
            resetCloudWorkspaceEditors();
        } catch (error) {
            setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to rename cloud workspace', '重命名云端工作区失败', '重命名雲端工作區失敗'));
        } finally {
            endCloudWorkspaceBusy();
        }
    };

    const deleteSelectedCloudWorkspace = async (id: string) => {
        const workspaceId = id.trim();
        if (!workspaceId || typeof DeleteCloudWorkspace !== 'function') return;
        if (!beginCloudWorkspaceBusy()) return;
        setCreateError('');
        try {
            const deletedRaw = await DeleteCloudWorkspace(workspaceId);
            entitlementFetchGenRef.current += 1;
            overviewFetchGenRef.current += 1;
            invalidateCloudWorkspaceTaskRestore();
            const current = cloudWorkspaces.find(row => row.id === workspaceId);
            const deleted = asCloudWorkspaceDeletedRow(deletedRaw) || {
                id: workspaceId,
                name: current?.name || '',
                used_bytes: current?.used_bytes || 0,
                deleted_at: new Date().toISOString(),
            };
            setCloudEntitlement(prev => dropCloudWorkspaceFromEntitlement(prev, workspaceId, deleted));
            if (selectedCloudWorkspaceId === workspaceId) setSelectedCloudWorkspaceId('');
            resetCloudWorkspaceEditors();
            refreshTasks();
        } catch (error) {
            setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to delete cloud workspace', '删除云端工作区失败', '刪除雲端工作區失敗'));
        } finally {
            endCloudWorkspaceBusy();
        }
    };

    const forceDeleteCloudWorkspace = async (id: string) => {
        const workspaceId = id.trim();
        if (!workspaceId || typeof ForceDeleteCloudWorkspace !== 'function') return;
        if (!beginCloudWorkspaceBusy()) return;
        setForceDeletingCloudWorkspaceId(workspaceId);
        setCreateError('');
        entitlementFetchGenRef.current += 1;
        overviewFetchGenRef.current += 1;
        try {
            await ForceDeleteCloudWorkspace(workspaceId);
            invalidateCloudWorkspaceTaskRestore();
            setCloudEntitlement(prev => {
                if (!prev) return prev;
                const workspaces = (prev.workspaces || []).filter(row => deletedWorkspaceId(row) !== workspaceId);
                const deleted = (prev.deleted || []).filter(row => deletedWorkspaceId(row) !== workspaceId);
                return { ...prev, workspaces, deleted, used: workspaces.length };
            });
            refreshTasks();
        } catch (error) {
            if (mountedRef.current) {
                setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to permanently delete cloud workspace', '强制删除云端工作区失败', '強制刪除雲端工作區失敗'));
            }
        } finally {
            endCloudWorkspaceBusy();
            if (mountedRef.current) setForceDeletingCloudWorkspaceId('');
        }
    };

    const confirmForceDeleteCloudWorkspace = async (id: string) => {
        const workspaceId = id.trim();
        if (!workspaceId || cloudWorkspaceBusyRef.current || creatingTaskRef.current || cloudRestorePending) return;
        if (typeof ForceDeleteCloudWorkspace !== 'function') return;
        if (forceDeleteConfirmOpenRef.current) return;
        const name = (cloudDeleted.find(row => deletedWorkspaceId(row) === workspaceId)?.name || '').trim();
        forceDeleteConfirmOpenRef.current = true;
        let confirmed = false;
        try {
            confirmed = await showConfirm(
                forceDeleteCloudWorkspaceMessage(lang, name, tasksForCloudWorkspace(tasks, workspaceId).map(item => String(item.name || '').trim()).filter(Boolean)),
                textForLang(lang, 'Delete permanently', '强制删除', '強制刪除'),
                {
                    confirmText: textForLang(lang, 'OK', '确定', '確定'),
                    cancelText: textForLang(lang, 'Cancel', '取消', '取消'),
                    confirmVariant: 'danger',
                },
            );
        } finally {
            forceDeleteConfirmOpenRef.current = false;
        }
        if (!confirmed || !mountedRef.current || creatingTaskRef.current || cloudWorkspaceBusyRef.current) return;
        const stillDeleted = (cloudEntitlementRef.current?.deleted || []).some(row => deletedWorkspaceId(row) === workspaceId);
        if (!stillDeleted) {
            setCreateError(textForLang(lang, 'This workspace is no longer in Recently deleted.', '该工作区已不在「最近删除」中。', '該工作區已不在「最近刪除」中。'));
            return;
        }
        await forceDeleteCloudWorkspace(workspaceId);
    };

    const restoreDeletedCloudWorkspace = async (id: string) => {
        const workspaceId = id.trim();
        if (!workspaceId || typeof RestoreCloudWorkspace !== 'function') return;
        if (cloudQuotaReached || !beginCloudWorkspaceBusy()) return;
        setCreateError('');
        try {
            const restored = asCloudWorkspaceRow(await RestoreCloudWorkspace(workspaceId));
            entitlementFetchGenRef.current += 1;
            overviewFetchGenRef.current += 1;
            const fallback = cloudDeleted.find(row => row.id === workspaceId);
            const next = restored || {
                id: workspaceId,
                name: fallback?.name || '',
                used_bytes: fallback?.used_bytes || 0,
            };
            setCloudEntitlement(prev => {
                const workspaces = [...(prev?.workspaces || []).filter(row => row.id !== workspaceId), next];
                const deleted = (prev?.deleted || []).filter(row => row.id !== workspaceId);
                return {
                    ...(prev || {}),
                    used: workspaces.length,
                    workspaces,
                    deleted,
                };
            });
            setSelectedCloudWorkspaceId(workspaceId);
            releasedCloudWorkspaceIdsRef.current.delete(workspaceId);
            resetCloudWorkspaceEditors();
            // The restore mutates the workspace set: drop any settled shared
            // restore result, then go through the shared restore so a mount
            // effect racing this path shares one Hub call.
            invalidateCloudWorkspaceTaskRestore();
            try {
                await restoreCloudWorkspaceTasksShared();
            } catch {
                // Workspace is restored; the task list can catch up on the next refresh.
            }
            refreshTasks();
        } catch (error) {
            setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to restore cloud workspace', '恢复云端工作区失败', '恢復雲端工作區失敗'));
        } finally {
            endCloudWorkspaceBusy();
        }
    };

    const submitCreateTask = async (opts?: { resumeExisting?: boolean }) => {
        if (creatingTaskRef.current) return;
        // Older Wails hosts (and older test harnesses) may not expose the
        // transactional provisioning binding yet. Read optional bindings
        // through a guarded accessor so a missing generated export falls back
        // to the legacy create endpoint instead of aborting the task flow.
        let provisionCloudTaskFn: typeof ProvisionCloudWorkspaceTask | null = null;
        try { provisionCloudTaskFn = typeof ProvisionCloudWorkspaceTask === 'function' ? ProvisionCloudWorkspaceTask : null; } catch { provisionCloudTaskFn = null; }
        // A task-management creation establishes an environment, not an agent
        // instruction. Welcome flows may still supply a title, otherwise use a
        // localized generated title for the durable task record.
        const taskName = normalizeTaskCommandInput(newTaskName) || generatedTaskTitle(lang, newTaskMode, cloudCreateSelected);
        const isRemoteCreate = newTaskMode === 'remote_coding_dev';
        const resumeExisting = opts?.resumeExisting === true;
        if (isRemoteCreate) {
            if (!remoteHost.trim() || !remoteUser.trim() || !remotePassword || !remoteWorkDir.trim()) {
                setCreateError(textForLang(lang, 'Please fill host, username, password, and remote work directory.', '请填写主机、用户名、密码和远程工作目录。', '請填寫主機、使用者名稱、密碼和遠端工作目錄。'));
                return;
            }
            if (parseRemotePort(remotePort) == null) {
                setCreateError(textForLang(lang, 'Port must be a whole number from 1 to 65535.', '端口必须是 1 到 65535 之间的整数。', '連接埠必須是 1 到 65535 之間的整數。'));
                return;
            }
        }
        const selectedCloudId = selectedCloudWorkspaceId.trim();
        if (!isRemoteCreate && cloudCreateSelected) {
            if (!selectedCloudId) {
                setCreateError(textForLang(lang, 'Select a cloud workspace first.', '请先选择一个云端工作区。', '請先選擇一個雲端工作區。'));
                return;
            }
            if (!resumeExisting && boundCloudWorkspaceIds.has(selectedCloudId) && cloudQuotaReached) {
                setCreateError(textForLang(lang, 'Cloud workspace quota reached. Open the existing task, or delete a workspace first.', '已达云端工作区配额。可打开现有任务，或先删除一个工作区。', '已達雲端工作區配額。可打開現有任務，或先刪除一個工作區。'));
                return;
            }
        }
        creatingTaskRef.current = true;
        const createGen = createTaskGenRef.current;
        setCreatingTask(true);
        setCreatingTaskMode(newTaskMode);
        setCreateError('');
        let provisionedCloudId = '';
        let provisionedCloudOperationId = '';
        // SSH / cloud-workspace prepare can take several seconds. Leave the
        // modal immediately so the task-list progress stays visible. Keep form
        // state until success so a failed attempt can reopen with fields intact.
        if (isRemoteCreate || cloudCreateSelected) {
            cancelSelectPlaceholderTimer();
            setCreateDialogOpen(false);
        }
        try {
            const workingDir = newTaskWorkingDir.trim();
            const selectedExpert = (!isRemoteCreate && !cloudCreateSelected && newTaskMode === '') ? createSelectedExpert : null;
            // The expert path ignores the working directory entirely, so a
            // stale picked folder must not trip the cloud-cache guard below.
            if (!selectedExpert && !isRemoteCreate && !cloudCreateSelected && isCloudWorkspacePath(workingDir)) {
                setCreateError(textForLang(lang, 'That folder is a cloud workspace cache. Pick another folder, or use a Cloud workspace task instead.', '\u8be5\u76ee\u5f55\u662f\u4e91\u7aef\u5de5\u4f5c\u533a\u7f13\u5b58\u76ee\u5f55\uff0c\u8bf7\u9009\u62e9\u5176\u4ed6\u76ee\u5f55\uff0c\u6216\u6539\u7528\u4e91\u7aef\u5de5\u4f5c\u533a\u4efb\u52a1\u3002', '\u8a72\u76ee\u9304\u662f\u96f2\u7aef\u5de5\u4f5c\u5340\u5feb\u53d6\u76ee\u9304\uff0c\u8acb\u9078\u64c7\u5176\u4ed6\u76ee\u9304\uff0c\u6216\u6539\u7528\u96f2\u7aef\u5de5\u4f5c\u5340\u4efb\u52d9\u3002'));
                return;
            }
            if (selectedExpert && onCreateExpertTask) {
                // Expert path: the caller opens the new-task page. The dialog name
                // and folder are not the task yet; the page collects the folder
                // and the first message. LaTeX keeps the template the user picked.
                if (isLatexExpertId(selectedExpert.id)) {
                    // An empty id is the documented default and means "no
                    // template": the document starts as a blank skeleton.
                    await onCreateExpertTask(selectedExpert, {
                        latexTemplateId: isBlankLatexTemplate(selectedLatexTemplate) ? LATEX_BLANK_TEMPLATE_ID : selectedLatexTemplate.id,
                        ...(isBlankLatexTemplate(selectedLatexTemplate) || !selectedLatexTemplate.name
                            ? {}
                            : { latexTemplateName: selectedLatexTemplate.name }),
                    });
                } else {
                    await onCreateExpertTask(selectedExpert);
                }
            } else if (isRemoteCreate) {
                const portNum = parseRemotePort(remotePort);
                if (portNum == null) return;
                await createTask(taskName, undefined, 'remote_coding_dev', {
                    host: remoteHost.trim(),
                    port: portNum,
                    user: remoteUser.trim(),
                    password: remotePassword,
                    workDir: remoteWorkDir.trim(),
                    safety: remoteSafety,
                });
            } else if (cloudCreateSelected) {
                let cloudId = selectedCloudId;
                if (!resumeExisting && boundCloudWorkspaceIds.has(selectedCloudId)) {
                    if (provisionCloudTaskFn) {
                        const provisioned = await provisionCloudTaskFn(taskName, '', '', '') as CloudWorkspaceProvisionResult;
                        cloudId = cloudProvisionText(provisioned, 'workspace_id', 'workspaceId', 'WorkspaceID');
                        provisionedCloudOperationId = cloudProvisionText(provisioned, 'operation_id', 'operationId', 'OperationID');
                        if (!cloudId || !provisionedCloudOperationId) {
                            throw new Error(textForLang(lang, 'Failed to prepare cloud workspace', '准备云端工作区失败', '準備雲端工作區失敗'));
                        }
                        provisionedCloudId = cloudId;
                    } else if (typeof CreateCloudWorkspace === 'function') {
                        // Keep the task flow usable with an older Wails host
                        // whose generated bindings predate transactional
                        // provisioning.  The legacy endpoint creates the new
                        // workspace directly; compensation below still removes
                        // it if opening the task fails.
                        const created = await CreateCloudWorkspace('') as CloudWorkspaceProvisionResult;
                        cloudId = cloudProvisionText(created, 'workspace_id', 'workspaceId', 'WorkspaceID', 'id', 'ID');
                        if (!cloudId) {
                            throw new Error(textForLang(lang, 'Failed to prepare cloud workspace', '准备云端工作区失败', '準備雲端工作區失敗'));
                        }
                        provisionedCloudId = cloudId;
                    } else {
                        throw new Error(textForLang(lang, 'Failed to prepare cloud workspace', '准备云端工作区失败', '準備雲端工作區失敗'));
                    }
                }
                if (newTaskMode === 'coding_dev') {
                    await createTask(taskName, undefined, 'coding_dev', undefined, cloudId);
                } else {
                await createTask(taskName, undefined, undefined, undefined, cloudId);
            }
            if (provisionedCloudOperationId && typeof CompleteCloudWorkspaceTaskProvision === 'function') {
                await CompleteCloudWorkspaceTaskProvision(provisionedCloudOperationId);
            }
            } else if (newTaskMode === 'coding_dev') {
                if (workingDir) await createTask(taskName, workingDir, 'coding_dev');
                else await createTask(taskName, undefined, 'coding_dev');
            } else if (workingDir) {
                await createTask(taskName, workingDir);
            } else {
                await createTask(taskName);
            }
            if (mountedRef.current && createTaskGenRef.current === createGen) {
                setCreateDialogOpen(false);
                setNewTaskName('');
                setNewTaskWorkingDir('');
                setNewTaskMode('');
                setCreateExpertId('');
                setExpertPickerOpen(false);
                setExpertFilter('');
                setCreateLatexTemplateId('');
                setLatexTemplatePickerOpen(false);
                setRemoteHost('');
                setRemotePort('22');
                setRemoteUser('');
                setRemotePassword('');
                setRemoteWorkDir('');
                setRemoteSafety(undefined);
                setCreateError('');
                setWorkspaceKind('local');
                setSelectedCloudWorkspaceId('');
                resetCloudWorkspaceEditors();
                if (resumeExisting) {
                    setTaskListNotice(textForLang(
                        lang,
                        'Opened the existing cloud-workspace task.',
                        '已打开该云端工作区的现有任务。',
                        '已打開該雲端工作區的現有任務。',
                    ));
                }
            }
        } catch (error) {
            if (provisionedCloudOperationId && typeof AbortCloudWorkspaceTaskProvision === 'function') {
                try {
                    await AbortCloudWorkspaceTaskProvision(provisionedCloudOperationId, extractErrorMessage(error) || 'create task failed');
                } catch {
                    // Keep the original create error visible if compensation fails.
                }
            } else if (provisionedCloudId && typeof DeleteCloudWorkspace === 'function') {
                try {
                    await DeleteCloudWorkspace(provisionedCloudId);
                    if (mountedRef.current) {
                        setCloudEntitlement(prev => dropCloudWorkspaceFromEntitlement(prev, provisionedCloudId));
                        if (selectedCloudWorkspaceId === provisionedCloudId) setSelectedCloudWorkspaceId('');
                    }
                } catch {
                    // Keep the original create error; the leftover slot can be deleted from the overview.
                }
            }
            if (mountedRef.current && createTaskGenRef.current === createGen) {
                setCreateError(extractErrorMessage(error) || textForLang(lang, 'Failed to create task', '创建任务失败', '建立任務失敗'));
                if (isRemoteCreate) {
                    setCreateDialogOpen(true);
                    schedulePostOpenFocus('remote_coding_dev', 'task-remote-password');
                } else if (cloudCreateSelected) {
                    setCreateDialogOpen(true);
                }
            }
        } finally {
            creatingTaskRef.current = false;
            if (mountedRef.current) {
                setCreatingTask(false);
                setCreatingTaskMode('');
            }
        }
    };

    /** True when this row's assistant tab is currently open (running instance). */
    const isTaskInstanceOpen = (task: TaskManagementItem): boolean => {
        const expertID = expertIDFromTaskTags(task.tags);
        // A copy has its own project tab. The source expert or cloud tab must
        // not count as this row already being open.
        if (isExplicitTaskCopy(task.tags)) {
            return isProjectTabOpen(task.project_path, openProjectTabPaths);
        }
        // Only the newest task of an expert owns the expert tab; older tasks
        // open as their own project tabs.
        if (expertID && !isLiveExpertRow(task)) {
            return isProjectTabOpen(
                task.project_path,
                openProjectTabPaths,
                cloudWorkspaceIdFromTaskFields({ tags: task.tags, project_path: task.project_path, working_dir: task.working_dir }),
                openProjectTabIdentities,
            );
        }
        if (expertID) {
            const activePath = activeAssistantTask?.expertId === expertID
                ? normalizeProjectSessionPath(activeAssistantTask.projectPath)
                : "";
            if (activePath) return activePath === normalizeProjectSessionPath(task.project_path);
            return (openExpertTabIDs || []).includes(expertID);
        }
        return isProjectTabOpen(
            task.project_path,
            openProjectTabPaths,
            cloudWorkspaceIdFromTaskFields({ tags: task.tags, project_path: task.project_path, working_dir: task.working_dir }),
            openProjectTabIdentities,
        );
    };

    /**
     * A closed row opens on a single click. At startup no assistant tab exists,
     * so returning early here left the first click (and a double-click whose
     * first press was swallowed) doing nothing. An already-open instance only
     * focuses; double-click still re-restores it.
     */
    const handleTaskRowClick = (task: TaskManagementItem) => {
        if (remoteRef.current.selected) {
            if (remoteRef.current.selected.online !== false) {
                // Remote tasks open on the shared remote surface, not an
                // assistant tab — retire the new-task cover like a tab switch.
                dismissNewTaskCover();
                remoteRef.current.openTask(task.project_path);
            }
            return;
        }
        // A cloud task occupies the same panel. Opening a local task leaves it.
        closeCloudAssistant();
        // The click that leaves the field is the same gesture. The path state
        // is still set until the blur's render, so focus decides, not that state.
        if (renameFieldHasFocus() || removingTaskPaths.has(task.project_path)) return;
        const open = isTaskInstanceOpen(task);
        const bucket = taskStatusBucketFor(task);
        const liveRunning = isLiveRunningRow(task);
        // One line per click: the row the user acted on, the status it showed,
        // and whether the click only focused an already-open instance. A row
        // that opens a different task than its label needs this trail.
        logAIPanelDiagnostic({
            tag: 'task-row',
            event: 'click',
            taskId: String(task.id || ''),
            name: String(task.name || ''),
            projectPath: String(task.project_path || ''),
            workingDir: String(task.working_dir || ''),
            tags: task.tags || [],
            activeWorkflow: task.active_workflow?.status || '',
            pendingReview: !!task.active_workflow?.pending_review,
            hasOutput: task.has_output === true,
            bucket,
            liveRunning,
            open,
            activePath: activeAssistantTask?.projectPath || '',
            activeExpertId: activeAssistantTask?.expertId || '',
            activeRunning: activeAssistantTaskRunning === true,
            // Bounded: a long open-tab list must not turn one click into a
            // multi-kilobyte diagnostics line.
            busyPaths: (busyTaskRuns?.projectPaths || []).slice(0, 20),
        });
        if (open) {
            activateTask?.(task.project_path, task);
            return;
        }
        void handleTaskDoubleClick(task);
    };

    const handleTaskDoubleClick = async (task: TaskManagementItem) => {
        if (remoteRef.current.selected) {
            if (remoteRef.current.selected.online !== false) {
                dismissNewTaskCover();
                remoteRef.current.openTask(task.project_path);
            }
            return;
        }
        closeCloudAssistant();
        const projectPath = task.project_path;
        if (renameFieldHasFocus() || removingTaskPaths.has(projectPath)) return;
        if (openingTaskPathRef.current === projectPath) return;
        const recentOpen = recentTaskOpenRef.current;
        if (recentOpen?.path === projectPath && Date.now() - recentOpen.at < 500) return;
        // A deliberate double-click supersedes an in-flight Browse hydration;
        // the row open should be the single resume operation.
        if (cloudBrowseTaskPathRef.current === projectPath) {
            cloudBrowseGenerationRef.current += 1;
            cloudBrowseTaskPathRef.current = null;
            setCloudBrowseProgress(null);
        }
        if (!assistantReady) {
            onTaskSwitchBlocked?.();
            return;
        }
        openingTaskPathRef.current = projectPath;
        recentTaskOpenRef.current = { path: projectPath, at: Date.now() };
        setOpeningTaskPath(projectPath);
        let opened: boolean | void = false;
        try {
            // Pass the rendered row too. It is the authoritative identity at the
            // moment of interaction, avoiding a stale parent list cache from
            // misrouting an expert row as a generic project task.
            opened = await resumeTask(projectPath, task);
            logAIPanelDiagnostic({
                tag: 'task-row',
                event: 'open',
                name: String(task.name || ''),
                projectPath: String(projectPath || ''),
                opened: opened !== false,
            });
            if (opened !== false && isCloudWorkspaceTask(task)) {
                window.dispatchEvent(new CustomEvent(REVEAL_CLOUD_WORKSPACE_FILES_EVENT, {
                    detail: { projectPath, workingDir: task.working_dir || '' },
                }));
            }
        } finally {
            // A failed open must accept another click immediately. A successful
            // one keeps the short stamp so the rest of a double-click does not
            // resume again.
            if (opened === false && recentTaskOpenRef.current?.path === projectPath) {
                recentTaskOpenRef.current = null;
            }
            if (openingTaskPathRef.current === projectPath) openingTaskPathRef.current = null;
            setOpeningTaskPath(current => current === projectPath ? null : current);
        }
    };

    const noteLocalTaskRemoved = (projectPath: string, tags?: string[], orderKey?: string) => {
        emitProjectTaskClosed(projectPath);
        refreshTasks();
        const targetPath = normalizeProjectSessionPath(projectPath);
        const listed = tasks.find(item => normalizeProjectSessionPath(item.project_path) === targetPath);
        // Keep the archive key until the refreshed list drops this identity.
        // Clearing it now would put the still-listed row back into 会话 or
        // 编程 if the process restarts before ListTasks returns.
        const archiveKey = orderKey || (listed ? taskOrderKey(listed) : '');
        if (archiveKey && archivedTaskKeysRef.current.has(archiveKey)) {
            setSuppressedTaskKeys(prev => {
                if (prev.has(archiveKey)) return prev;
                const next = new Set(prev);
                next.add(archiveKey);
                return next;
            });
        }
        const workspaceId = cloudWorkspaceIdFromTaskFields({
            tags,
            project_path: projectPath,
            working_dir: listed?.working_dir,
        }) || cloudWorkspaceIdFromTask(listed);
        if (workspaceId) {
            entitlementFetchGenRef.current += 1;
            void reloadCloudEntitlement();
            const pending = pendingRestoreWorkspaceIdsRef.current;
            if (pending?.has(workspaceId)) {
                pending.delete(workspaceId);
                if (pending.size === 0) finishCloudRestoreWait();
            }
        }
    };

    const handleRemoveTask = async (projectPath: string, tags?: string[], orderKey?: string): Promise<boolean> => {
        if (remoteRef.current.selected) {
            setTaskListNotice(textForLang(lang, 'Remote tasks stay on the other computer.', '远端任务留在对方电脑上。', '遠端任務留在對方電腦上。'));
            return false;
        }
        if (removingTaskPathsRef.current.has(projectPath)) return false;
        removingTaskPathsRef.current.add(projectPath);
        setRemovingTaskPaths(new Set(removingTaskPathsRef.current));
        setRemoveErrors(current => {
            if (!current.has(projectPath)) return current;
            const next = new Map(current);
            next.delete(projectPath);
            return next;
        });
        try {
            // The user already confirmed in the context-menu dialog, so force
            // the deletion even while the task's tab is open. Expert rows pass
            // their tags so the backend can drop the expert tab caches too.
            const removed = await hideTask(projectPath, tags, true);
            if (removed === false) {
                return false;
            }
            noteLocalTaskRemoved(projectPath, tags, orderKey);
            return true;
        } catch (error) {
            console.error('[SidebarTaskManagement] Remove task failed:', error);
            if (mountedRef.current) {
                setRemoveErrors(current => {
                    const next = new Map(current);
                    next.set(projectPath, extractErrorMessage(error) || textForLang(lang, 'Failed to remove task', '删除任务失败', '刪除任務失敗'));
                    return next;
                });
            }
            return false;
        } finally {
            removingTaskPathsRef.current.delete(projectPath);
            if (mountedRef.current) setRemovingTaskPaths(new Set(removingTaskPathsRef.current));
        }
    };

    const confirmRemoveTask = async (menu: NonNullable<TaskContextMenu>) => {
        if (removeTaskConfirmOpenRef.current) return;
        const projectPath = menu.projectPath;
        if (!projectPath) return;
        const copied = isExplicitTaskCopy(menu.tags);
        const expertID = copied ? '' : expertIDFromTaskTags(menu.tags);
        // A copy's open tab is its own project path. The source expert or cloud
        // tab must not make the delete dialog say this copy is in use.
        const cloudWorkspaceId = copied ? '' : cloudWorkspaceIdFromTaskFields({ tags: menu.tags, project_path: projectPath, working_dir: menu.workingDir });
        const liveExpertTask = !!expertID && isLiveExpertRow({ project_path: projectPath, tags: menu.tags });
        const tabOpen = isProjectTabOpen(projectPath, openProjectTabPaths, cloudWorkspaceId, openProjectTabIdentities)
            || (liveExpertTask && (openExpertTabIDs || []).includes(expertID));
        const name = String(menu.name || '').trim();
        // Close the menu first so the confirm dialog owns the overlay layer.
        setTaskContextMenu(null);
        removeTaskConfirmOpenRef.current = true;
        let confirmed = false;
        try {
            confirmed = await showConfirm(
                tabOpen
                    ? textForLang(
                        lang,
                        `Task "${name}" is currently open. Removing it closes its tab and removes it from the list. This cannot be undone.`,
                        `任务「${name}」正在使用中。删除将关闭其标签页并从列表移除，此操作不可撤销。`,
                        `任務「${name}」正在使用中。刪除將關閉其標籤頁並從列表移除，此操作不可撤銷。`,
                    )
                    : textForLang(
                        lang,
                        `Remove task "${name}" from the list? This cannot be undone.`,
                        `确定从列表删除任务「${name}」？此操作不可撤销。`,
                        `確定從列表刪除任務「${name}」？此操作不可撤銷。`,
                    ),
                textForLang(lang, 'Remove task', '删除任务', '刪除任務'),
                {
                    confirmText: textForLang(lang, 'Remove', '删除', '刪除'),
                    cancelText: textForLang(lang, 'Cancel', '取消', '取消'),
                    confirmVariant: 'danger',
                },
            );
        } finally {
            removeTaskConfirmOpenRef.current = false;
        }
        if (!confirmed || !mountedRef.current) return;
        await handleRemoveTask(projectPath, expertID ? menu.tags : undefined, menu.orderKey);
    };

    /**
     * Right-click "新任务": opens the new-task page with this row's task type,
     * working directory/workspace, and AI expert. No chat history follows.
     * A task with no explicit working_dir carries its managed execution
     * sandbox, so the new task runs in that same directory.
     */
    const newTaskFromTask = (menu: NonNullable<TaskContextMenu>) => {
        if (remoteRef.current.selected) return;
        const tags = menu.tags || [];
        const expertId = expertIDFromTaskTags(tags).trim();
        const mode = agentModeFromTaskTags(tags);
        const seed: NewTaskWizardSeed = {};
        if (expertId) {
            // Expert tasks carry no workspace choice; the expert path decides.
            seed.expertId = expertId;
            seed.expertName = createExperts.find(expert => expert.id === expertId)?.name || expertId;
        } else {
            const workflowTemplateId = String(menu.workflowTemplateId || '').trim();
            if (workflowTemplateId && workflowTemplateId !== 'agent_recovery') {
                seed.workflowTemplateId = workflowTemplateId;
            }
            const cloudWorkspaceId = cloudWorkspaceIdFromTaskFields({
                tags,
                project_path: menu.projectPath,
                working_dir: menu.workingDir,
            });
            const localPath = String(menu.workingDir || menu.executionDir || '').trim();
            // A cloud workspace cache path is not a folder the new task can run
            // in; carry the workspace identity instead.
            if (mode === 'remote_coding_dev') {
                const meta = remoteCodingMetaFromTaskTags(tags);
                seed.taskType = 'coding';
                if (meta.host) {
                    seed.workspace = {
                        kind: 'remote',
                        remote: {
                            host: meta.host,
                            port: meta.port,
                            user: meta.user,
                            password: '',
                            workDir: meta.workDir,
                        },
                    };
                }
            } else if (cloudWorkspaceId) {
                seed.taskType = mode ? 'coding' : 'chat';
                seed.workspace = {
                    kind: 'cloud',
                    cloudWorkspaceId,
                    cloudName: cloudWorkspaces.find(row => row.id === cloudWorkspaceId)?.name
                        || lookupCloudWorkspaceDisplayName(cloudWorkspaceId),
                };
            } else if (localPath && !isCloudWorkspacePath(localPath)) {
                seed.taskType = mode === 'coding_dev' ? 'coding' : 'chat';
                seed.workspace = { kind: 'local', localPath };
            } else {
                seed.taskType = mode === 'coding_dev' ? 'coding' : 'chat';
            }
        }
        setTaskListNotice('');
        openNewTaskWizard(seed);
    };

    /** Right-click "新建任务" on a directory folder. */
    const newTaskFromWorkdirFolder = (menu: WorkdirFolderContextMenu) => {
        if (remoteRef.current.selected) {
            setWorkdirContextMenu(null);
            if (remoteRef.current.operate) window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
            return;
        }
        // Rows in the order the folder shows them, so an archive tie follows the top row.
        const placed = taskFolders.find(folder => folder.kind === menu.kind);
        const members = placed?.entries.find(entry => entry.kind === 'folder' && entry.folder.key === menu.directoryKey);
        const tasks = members && members.kind === 'folder' ? members.folder.tasks : [];
        const cloudId = menu.directoryKey.startsWith('cloud:') ? menu.directoryKey.slice('cloud:'.length).trim() : '';
        const seed = newTaskSeedForWorkdirFolder({
            kind: menu.kind,
            directoryKey: menu.directoryKey,
            directoryTitle: menu.directoryTitle,
            tasks,
            cloudName: cloudId
                ? (cloudWorkspaces.find(row => row.id === cloudId)?.name || lookupCloudWorkspaceDisplayName(cloudId))
                : '',
        });
        setWorkdirContextMenu(null);
        setTaskListNotice('');
        openNewTaskWizard(seed);
    };

    /** Forks a task: same settings plus its full conversation, then opens the copy. */
    const duplicateTask = async (menu: NonNullable<TaskContextMenu>) => {
        if (duplicatingTaskRef.current) return;
        duplicatingTaskRef.current = true;
        setTaskListNotice(textForLang(lang, 'Copying…', '正在复制…', '正在複製…'));
        try {
            const created = await DuplicateTask(menu.projectPath);
            refreshTasks();
            const projectPath = String(created?.project_path || '').trim();
            if (!projectPath) {
                setTaskListNotice(textForLang(lang, 'Could not copy the task', '复制任务失败', '複製任務失敗'));
                return;
            }
            if (created?.copy_notice === 'files_unavailable') {
                setTaskListNotice(textForLang(lang, 'The conversation was copied, but the files could not be copied', '会话已复制，文件未能复制', '會話已複製，檔案未能複製'));
            } else {
                setTaskListNotice('');
            }
            if (!assistantReady) {
                onTaskSwitchBlocked?.();
                return;
            }
            await resumeTask(projectPath, {
                project_path: projectPath,
                name: created?.name,
                tags: created?.tags,
                working_dir: created?.working_dir,
            });
        } catch (error) {
            setTaskListNotice(extractErrorMessage(error) || textForLang(lang, 'Could not copy the task', '复制任务失败', '複製任務失敗'));
        } finally {
            duplicatingTaskRef.current = false;
        }
    };

    duplicateTaskRef.current = duplicateTask;
    useEffect(() => {
        const handler = (event: Event) => {
            const projectPath = String((event as CustomEvent<{ projectPath?: string }>).detail?.projectPath || '').trim();
            if (!projectPath) return;
            void duplicateTaskRef.current({ x: 0, y: 0, projectPath, name: '', pinned: false });
        };
        window.addEventListener('maclaw:copy-read-share-as-local', handler);
        return () => window.removeEventListener('maclaw:copy-read-share-as-local', handler);
    }, []);

    /** Opens the move dialog for a task row. */
    const openTaskTransfer = (menu: NonNullable<TaskContextMenu>, direction: TaskTransferDirection) => {
        // The dialog owns the overlay layer, so the menu goes first.
        setTaskContextMenu(null);
        setTransferError('');
        setTransferLocalDir('');
        transferProgressRef.current = {};
        const mode = agentModeFromTaskTags(menu.tags);
        setTransferRequest({
            direction,
            projectPath: menu.projectPath,
            name: String(menu.name || '').trim(),
            tags: menu.tags,
            mode: mode === 'coding_dev' ? 'coding_dev' : undefined,
        });
    };

    /**
     * Abandons a "move to this computer" that has no destination folder.
     * Dismissing the folder picker means there is nowhere to copy into, so the
     * dialog closes and the user is told the move did not happen rather than
     * being left in front of a dialog that cannot be completed.
     */
    const cancelTransferWithoutLocalDir = () => {
        setTransferRequest(null);
        setTransferError('');
        setTransferLocalDir('');
        setTaskListNotice(textForLang(
            lang,
            'No target folder was chosen, so the move to this computer was cancelled.',
            '未选择目标目录，已取消转移到本地。',
            '未選擇目標目錄，已取消轉移到本機。',
        ));
    };

    const pickTransferLocalDir = async () => {
        if (transferProgressRef.current.localDir) return;
        if (typeof SelectWorkingDir !== 'function') return;
        let picked = '';
        try {
            picked = String((await SelectWorkingDir()) || '').trim();
        } catch (error) {
            setTransferError(extractErrorMessage(error) || textForLang(lang, 'Failed to open the folder picker', '打开目录选择失败', '開啟目錄選擇失敗'));
            return;
        }
        if (!mountedRef.current) return;
        // An empty result is the picker being dismissed. Without a destination
        // there is nothing to copy into, so abort instead of silently waiting.
        if (!picked) {
            if (!transferLocalDir) cancelTransferWithoutLocalDir();
            return;
        }
        if (isCloudWorkspacePath(picked)) {
            setTransferError(textForLang(
                lang,
                'That folder is a cloud workspace cache. Pick another folder.',
                '该目录是云端工作区缓存目录，请选择其他目录。',
                '該目錄是雲端工作區快取目錄，請選擇其他目錄。',
            ));
            return;
        }
        setTransferError('');
        setTransferLocalDir(picked);
    };

    const confirmTaskTransfer = async (target: TaskTransferTarget) => {
        const request = transferRequest;
        if (!request || transferBusy || !mountedRef.current) return;
        const taskName = String(request.name || '').trim();
        // The target task is created with the source title, so an unnamed
        // source cannot be moved without inventing a name.
        if (!taskName) {
            setTransferError(textForLang(lang, 'This task has no title to carry over.', '该任务没有可用标题，无法转移。', '該任務沒有可用標題，無法轉移。'));
            return;
        }
        setTransferBusy(true);
        setTransferError('');
        const progress = transferProgressRef.current;
        try {
            if (target.kind === 'cloud-agent') {
                const kind = request.mode === 'coding_dev' ? 'coding' : 'session';
                if (!progress.cloudId) {
                    const created = await CreateCloudAgent(taskName, kind);
                    const id = String(created?.id || '').trim();
                    if (!id) {
                        throw new Error(textForLang(lang, 'The cloud task was created, but it has no id.', '云端任务已创建，但没有返回编号。', '雲端任務已建立，但沒有傳回編號。'));
                    }
                    progress.cloudId = id;
                    progress.cloudName = String(created?.name || '').trim() || taskName;
                    progress.cloudKind = String(created?.kind || '').trim() || kind;
                    progress.cloudStatus = String(created?.status || '').trim();
                }
                if (!progress.filesCopied) {
                    try {
                        const moved = await CopyTaskFilesToCloudAgent(request.projectPath, progress.cloudId);
                        progress.filesCopied = true;
                        progress.fileCount = Number(moved?.files) || 0;
                    } catch (copyError) {
                        requestCloudAgentListRefresh();
                        throw new Error(textForLang(
                            lang,
                            `The cloud task was created, but its files were not copied: ${extractErrorMessage(copyError) || 'copy failed'}`,
                            `云端任务已创建，但文件未复制成功：${extractErrorMessage(copyError) || '复制失败'}`,
                            `雲端任務已建立，但檔案未複製成功：${extractErrorMessage(copyError) || '複製失敗'}`,
                        ));
                    }
                }
                // Once the working directory is cleared, a later "keep" cannot
                // put those files back. The retry still removes the empty row.
                if (!target.keepSource || progress.sourceCleared) {
                    if (!progress.sourceCleared) {
                        try {
                            await ClearTransferredTaskFiles(request.projectPath);
                            progress.sourceCleared = true;
                        } catch (clearError) {
                            requestCloudAgentListRefresh();
                            throw new Error(textForLang(
                                lang,
                                `The files were copied to the cloud, but the local files could not be removed. The original task stays: ${extractErrorMessage(clearError) || 'delete failed'}`,
                                `文件已复制到云端，但本地文件未能删除，原任务仍保留：${extractErrorMessage(clearError) || '删除失败'}`,
                                `檔案已複製到雲端，但本機檔案未能刪除，原任務仍保留：${extractErrorMessage(clearError) || '刪除失敗'}`,
                            ));
                        }
                    }
                    // Hide the row. The sidebar's remove action deletes a managed
                    // task directory, which is also the working directory when
                    // the task has no separate folder, and that would remove the
                    // .git and other files the clear just kept.
                    if (remoteRef.current.selected) {
                        setTaskListNotice(textForLang(lang, 'Remote tasks stay on the other computer.', '远端任务留在对方电脑上。', '遠端任務留在對方電腦上。'));
                        throw new Error(textForLang(
                            lang,
                            'The local files were removed, but the original task could not be removed from the list.',
                            '本地文件已删除，但原任务未能从列表移除。',
                            '本機檔案已刪除，但原任務未能從清單移除。',
                        ));
                    }
                    try {
                        await RetireTransferredLocalTask(request.projectPath);
                    } catch {
                        throw new Error(textForLang(
                            lang,
                            'The local files were removed, but the original task could not be removed from the list.',
                            '本地文件已删除，但原任务未能从列表移除。',
                            '本機檔案已刪除，但原任務未能從清單移除。',
                        ));
                    }
                    noteLocalTaskRemoved(request.projectPath, expertIDFromTaskTags(request.tags) ? request.tags : undefined);
                }
                if (!mountedRef.current) return;
                const fileCount = progress.fileCount || 0;
                const opened = {
                    id: progress.cloudId,
                    name: progress.cloudName || taskName,
                    kind: progress.cloudKind || kind,
                    status: progress.cloudStatus || '',
                    updatedAt: '',
                };
                setTransferRequest(null);
                transferProgressRef.current = {};
                refreshTasks();
                requestCloudAgentListRefresh();
                setTaskListNotice(textForLang(
                    lang,
                    `Moved "${taskName}" to a cloud Agent (${fileCount} files).`,
                    `已将「${taskName}」转移到云端 Agent（${fileCount} 个文件）。`,
                    `已將「${taskName}」轉移到雲端 Agent（${fileCount} 個檔案）。`,
                ));
                try {
                    await openCloudAgent(opened, lang);
                } catch (openError) {
                    console.warn('[SidebarTaskManagement] Open transferred cloud Agent failed:', openError);
                }
                return;
            }

            const cloudAgentId = String(request.cloudAgentId || '').trim();
            if (!cloudAgentId) {
                throw new Error(textForLang(lang, 'This cloud task cannot be moved.', '该云端任务无法转移。', '該雲端任務無法轉移。'));
            }
            // Copy the cloud files first so a failed copy cannot leave an empty local task.
            if (!progress.filesCopied) {
                const moved = await CopyCloudAgentFilesToLocal(cloudAgentId, target.dir);
                progress.filesCopied = true;
                progress.fileCount = Number(moved?.files) || 0;
                progress.skipped = Number(moved?.skipped) || 0;
                progress.localDir = target.dir;
            }
            // The copy left those entries on the Agent. Deleting the Agent
            // would remove them, so a move stops here. Keeping the Agent
            // still creates the local task from the files that did copy.
            if ((progress.skipped || 0) > 0 && !target.keepSource) {
                throw new Error(textForLang(
                    lang,
                    'Some cloud files could not be copied, so the cloud task was kept.',
                    '有部分云端文件无法复制到本地，云端任务仍保留。',
                    '有部分雲端檔案無法複製到本機，雲端任務仍保留。',
                ));
            }
            // The files are already in the first folder. A later picker change
            // must not create the task somewhere else.
            const localDir = progress.localDir || target.dir;
            if (!progress.localCreated) {
                // An empty identity is not a created task. CreateTask drops
                // short titles and returns no error, and a move must not
                // delete the cloud Agent in that case.
                let created: { projectPath?: string } | void;
                try {
                    created = await createTask(taskName, localDir, request.mode, undefined, undefined, true);
                } catch (createError) {
                    throw new Error(textForLang(
                        lang,
                        `The files were copied into the chosen folder, but the local task was not created: ${extractErrorMessage(createError) || 'create failed'}`,
                        `文件已复制到所选目录，但本地任务未能创建：${extractErrorMessage(createError) || '创建失败'}`,
                        `檔案已複製到所選目錄，但本機任務未能建立：${extractErrorMessage(createError) || '建立失敗'}`,
                    ));
                }
                const projectPath = String(created?.projectPath || '').trim();
                if (!projectPath) {
                    throw new Error(textForLang(
                        lang,
                        'The files were copied into the chosen folder, but the local task was not created.',
                        '文件已复制到所选目录，但本地任务未能创建。',
                        '檔案已複製到所選目錄，但本機任務未能建立。',
                    ));
                }
                progress.localCreated = true;
            }
            // A failed delete leaves the Agent in place, so checking "keep"
            // on the retry is still a real choice. A delete that already
            // returned is sealed: that Agent is gone.
            if (!target.keepSource || progress.cloudDeleted) {
                if (!progress.cloudDeleted) {
                    try {
                        await DeleteCloudAgent(cloudAgentId);
                        progress.cloudDeleted = true;
                    } catch (deleteError) {
                        throw new Error(textForLang(
                            lang,
                            `The local task is ready, but the cloud task could not be deleted: ${extractErrorMessage(deleteError) || 'delete failed'}`,
                            `本地任务已就绪，但云端任务未能删除：${extractErrorMessage(deleteError) || '删除失败'}`,
                            `本機任務已就緒，但雲端任務未能刪除：${extractErrorMessage(deleteError) || '刪除失敗'}`,
                        ));
                    }
                }
                if (openCloudId === cloudAgentId) closeCloudAssistant();
                requestCloudAgentListRefresh();
            }
            if (!mountedRef.current) return;
            const fileCount = progress.fileCount || 0;
            setTransferRequest(null);
            transferProgressRef.current = {};
            refreshTasks();
            setTaskListNotice(textForLang(
                lang,
                `Moved "${taskName}" to ${localDir} (${fileCount} files).`,
                `已将「${taskName}」转移到 ${localDir}（${fileCount} 个文件）。`,
                `已將「${taskName}」轉移到 ${localDir}（${fileCount} 個檔案）。`,
            ));
        } catch (error) {
            if (mountedRef.current) {
                setTransferError(extractErrorMessage(error) || textForLang(lang, 'Failed to move the task', '转移任务失败', '轉移任務失敗'));
            }
        } finally {
            if (mountedRef.current) setTransferBusy(false);
        }
    };

    const remoteTaskQuery = !!remote.selected && taskSearchQuery.trim() !== '';
    const taskSearchFieldLabel = remote.selected
        ? textForLang(lang, 'Search tasks on that computer', '搜索这台电脑上的任务', '搜尋這台電腦上的任務')
        : textForLang(lang, 'Search tasks, cloud, knowledge…', '搜索任务、云盘、知识库等', '搜尋任務、雲端硬碟、知識庫等');
    // A narrowed filter whose only hits sit in a collapsed Archive would
    // otherwise show a header and no rows. Open it for this view. Collapse
    // and expand then stay on the view: the saved flag is unchanged.
    const archiveOnlyFilter = (taskFilter !== 'all' || workspaceFilter !== 'all')
        && taskFolders.length === 1
        && taskFolders[0]?.kind === 'archive';
    const temporaryArchive = archiveOnlyFilter && archiveFilterStartedCollapsed;
    const showArchivedMatches = temporaryArchive && !archiveFilterDismissed;
    const toggleVisibleTaskFolder = (kind: TaskListFolderKind) => {
        if (folderDidDragRef.current) return;
        if (kind === 'archive' && temporaryArchive) {
            setArchiveFilterDismissed(prev => !prev);
            return;
        }
        toggleTaskFolder(kind);
    };

    return (
    <div className="mc-task-pane stsm-pane" data-execution-sidebar={activeAssistantTask ? 'true' : 'false'} data-sidebar-mode={activeAssistantTask ? 'execution' : 'home'}>
        {!activeAssistantTask && (
            <div className="mc-task-pane__title" data-testid="task-pane-title" role="heading" aria-level={2}>
                {textForLang(lang, 'My tasks', '我的任务', '我的任務')}
            </div>
        )}
        <div className="mc-task-pane__header stsm-pane-header">
            <div className="mc-task-pane__search-row" data-testid="task-pane-search-row">
            <label className="mc-task-pane__search">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true" focusable="false"><circle cx="11" cy="11" r="7" /><path d="M20 20l-3.2-3.2" /></svg>
                <input
                    ref={taskSearchInputRef}
                    data-testid="task-pane-search"
                    type="text"
                    autoComplete="off"
                    spellCheck={false}
                    value={taskSearchQuery}
                    placeholder={taskSearchFieldLabel}
                    role="combobox"
                    aria-autocomplete="list"
                    aria-label={taskSearchFieldLabel}
                    aria-controls="project-search-panel"
                    aria-expanded={taskSearchOpen}
                    onChange={(event) => {
                        const value = event.target.value;
                        setTaskSearchQuery(value);
                        if (!taskSearchComposingRef.current) publishTaskSearch(value);
                    }}
                    onCompositionStart={() => { taskSearchComposingRef.current = true; }}
                    onCompositionEnd={(event) => {
                        taskSearchComposingRef.current = false;
                        const value = event.currentTarget.value;
                        setTaskSearchQuery(value);
                        publishTaskSearch(value);
                    }}
                    onKeyDown={(event) => {
                        if (event.nativeEvent.isComposing || taskSearchComposingRef.current) return;
                        if (event.key === 'ArrowDown') {
                            const first = document.querySelector<HTMLElement>("#project-search-panel .psp-row, #project-search-panel .pslr-row");
                            if (!first) return;
                            event.preventDefault();
                            first.focus();
                            first.scrollIntoView?.({ block: "nearest" });
                            return;
                        }
                        if (event.key !== 'Escape') return;
                        event.preventDefault();
                        event.stopPropagation();
                        setTaskSearchQuery('');
                        publishTaskSearch('');
                    }}
                />
                {taskSearchQuery ? (
                    <button
                        type="button"
                        className="mc-task-pane__search-clear"
                        aria-label={textForLang(lang, 'Clear search', '清除搜索', '清除搜尋')}
                        onMouseDown={(event) => event.preventDefault()}
                        onClick={() => {
                            setTaskSearchQuery('');
                            publishTaskSearch('');
                            taskSearchInputRef.current?.focus();
                        }}
                    >
                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M6 6l12 12M18 6L6 18" /></svg>
                    </button>
                ) : null}
            </label>
            {/* Collapse pair lives here while the pane is mounted; a collapsed
                pane gets the restore cluster back in the window headers. */}
            {sidebarToggles && <SidebarToggleCluster {...sidebarToggles} lang={lang} />}
            </div>
            <div className="mc-task-pane__toolbar">
            <button
                type="button"
                className="mc-task-pane__create-group"
                data-testid="task-pane-new-task-wizard"
                onClick={() => {
                    const gate = remoteRef.current;
                    // 仍走标准新建任务向导。位置 chip 跟随当前机器页签：
                    // 本机、云端（开通且停在云端页签）、或远程·机器名。
                    if (gate.selected && !gate.operate) return;
                    window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
                }}
                disabled={creatingTask || (!!remote.selected && !remote.operate)}
                title={remote.selected
                    ? (remote.operate
                        ? textForLang(lang, 'New task on that computer', '在对方电脑上新建任务', '在對方電腦上新建任務')
                        : textForLang(lang, 'View only', '仅查看', '僅查看'))
                    : textForLang(lang, 'New task (configure on the welcome page)', '新建任务（在引导页配置后发送创建）', '新建任務（在引導頁配置後傳送建立）')}
            >
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M12 5v14M5 12h14" /></svg>
                <span>{textForLang(lang, 'New task', '新建任务', '新建任務')}</span>
            </button>
            <span className="mc-task-pane__toolbar-end">
                <span className="mc-task-pane__tool-group">
                    <button
                        type="button"
                        data-testid="task-pane-file-companion"
                        onClick={() => { void ShowFileCompanion(); }}
                        aria-label={textForLang(lang, 'Companion', '伴读', '伴讀')}
                        title={textForLang(lang, 'Open the companion', '打开伴读', '開啟伴讀')}
                    >
                        <FileCompanionIcon />
                    </button>
                    <button
                        type="button"
                        className="mc-task-pane__knowledge"
                        data-testid="task-knowledge"
                        onClick={() => openSettingsTab('knowledge', { hideSettingsNav: true })}
                        aria-label={textForLang(lang, 'Knowledge base', '知识库', '知識庫')}
                        title={textForLang(lang, 'Open knowledge base', '打开知识库', '開啟知識庫')}
                    >
                        <KnowledgeEntryIcon />
                    </button>
                </span>
                <span className="mc-task-pane__toolbar-divider" aria-hidden="true" />
            <span className="mc-task-pane__tool-group">
                <button
                    type="button"
                    data-testid="task-cloud-drive"
                    onClick={() => window.dispatchEvent(new CustomEvent(EVENT_OPEN_CLOUD_DRIVE))}
                    aria-label={textForLang(lang, 'Cloud drive', '云盘', '雲端硬碟')}
                    title={textForLang(lang, 'Cloud drive, shared with the phone', '云盘，与手机端共享', '雲端硬碟，與手機端共享')}
                >
                    <CloudDriveIcon />
                </button>
                {(showCloudWorkspaceManagement || showCloudWorkspaceCreation) && (
                    <button
                        type="button"
                        data-testid={showCloudWorkspaceManagement ? 'task-cloud-overview' : 'task-cloud-create'}
                        onClick={showCloudWorkspaceManagement ? openCloudOverview : () => openCreateDialog({ cloud: true })}
                        disabled={creatingTask}
                        {...(showCloudWorkspaceManagement ? {
                            'aria-expanded': cloudOverviewOpen,
                            'aria-haspopup': 'dialog' as const,
                            'aria-controls': 'task-cloud-overview-panel',
                        } : {})}
                        aria-label={showCloudWorkspaceManagement
                            ? textForLang(lang, 'Cloud workspaces', '云端工作区', '雲端工作區')
                            : textForLang(lang, 'Create cloud workspace task', '创建云端工作区任务', '建立雲端工作區任務')}
                        title={showCloudWorkspaceManagement
                            ? textForLang(lang, 'Cloud workspaces — continue on another PC', '云端工作区，换电脑也能继续', '雲端工作區，換電腦繼續')
                            : textForLang(lang, 'Create cloud workspace task', '创建云端工作区任务', '建立雲端工作區任務')}
                    >
                        <CloudComputingIcon />
                    </button>
                )}
                <button
                    type="button"
                    data-testid="sidebar-theme-toggle"
                    onClick={() => window.dispatchEvent(new CustomEvent('maclaw:toggle-ai-theme'))}
                    aria-label={themeToggleLabel}
                    title={themeToggleLabel}
                >
                    {headerThemeMode === 'dark' ? (
                        <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></svg>
                    ) : (
                        <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" /></svg>
                    )}
                </button>
            </span>
            </span>
            </div>
            <span className="mc-task-pane__save-group stsm-header-group stsm-header-group--save">
                <span>{textForLang(lang, 'Save as Task', '保存为任务', '保存為任務')}</span>
                <button
                    type="button"
                    onClick={requestSaveCurrentChatAsTask}
                    aria-label={textForLang(lang, 'Save current chat as task', '保存当前对话为任务', '保存目前對話為任務')}
                    title={textForLang(lang, 'Save current chat as task', '保存当前对话为任务', '保存目前對話為任務')}
                    style={taskHeaderActionButtonStyle()}
                >
                    <SaveTaskIcon />
                </button>
            </span>
        </div>

        {creatingTask && !createDialogOpen && (
            <SidebarTaskStatusBanner
                testId="task-autocreate-progress"
                label={creatingTaskMode === 'remote_coding_dev'
                    ? textForLang(lang, 'Connecting SSH and creating the remote task…', '正在连接 SSH 并创建远程任务…', '正在連線 SSH 並建立遠端任務…')
                    : workspaceKind === 'cloud'
                        ? textForLang(lang, 'Opening cloud workspace…', '正在打开云端工作区…', '正在打開雲端工作區…')
                        : textForLang(lang, 'Creating task…', '正在创建任务…', '正在建立任務…')}
            />
        )}
        {/* The zone is the positioning context that lets the stats panel cost
            zero fixed space: floating (data-stats-mode='float') the panel drops
            out of flow, the zone collapses to the tab row's height, and the
            card's bottom: calc(100% + 4px) hovers it just above the tabs' top
            edge — over the freed space, never covering the tabs themselves. */}
        <div className="mc-task-machine-zone">
        <div
            id="task-filter-stack-panel"
            className="mc-task-filter-stack"
            data-stats-mode={statsAreaMode}
            onMouseEnter={cancelLocalStatsClose}
            onMouseLeave={closeLocalStatsSoon}
        >
            {/* One-line head: the panel title shares the row with the status
                chips, and zero-count chips stay off it — the whole block reads
                as one compact line (我的任务列表 · 全部 29 · 待处理 1 …). */}
            <div className="mc-task-filter-head">
                <div className="mc-task-filter-panel__title">{cloudTabSelected
                    ? textForLang(lang, 'Cloud tasks', '云端任务', '雲端任務')
                    : textForLang(lang, activeAssistantTask ? 'My task list' : 'Recent tasks', activeAssistantTask ? '我的任务列表' : '最近任务', activeAssistantTask ? '我的任務列表' : '最近任務')}</div>
                {/* Filter rows are noise while the list is empty on the default
                    filters — same conditional-chip rule as zero-count chips
                    above; they return with the first task. */}
                {!cloudTabSelected && (visibleTasks.length > 0 || taskFilter !== 'all' || workspaceFilter !== 'all') && (
                    <TaskFilterRow
                        ariaLabel={textForLang(lang, 'Filter tasks by status', '按状态筛选任务', '按狀態篩選任務')}
                        chips={taskFilterChips}
                        value={taskFilter}
                        onChange={setTaskFilter}
                        testIdPrefix="task-filter-"
                        layout="line"
                    />
                )}
            </div>
            {!cloudTabSelected && showWorkspaceFilterRow && (
                <TaskFilterRow
                    ariaLabel={textForLang(lang, 'Filter tasks by workspace', '按工作空间筛选任务', '按工作空間篩選任務')}
                    chips={workspaceFilterChips}
                    value={workspaceFilter}
                    onChange={key => setWorkspaceFilter(key === workspaceFilter ? 'all' : key)}
                    testIdPrefix="task-workspace-filter-"
                    titleFor={chip => `${workspaceSectionLabel(lang)} · ${chip.label}`}
                    layout="line"
                />
            )}
        </div>
        <TaskMachineBar
            lang={lang}
            remote={remote}
            cloudAvailable={cloudAgentsEnabled}
            cloudSelected={cloudTabSelected}
            onSelectCloud={() => {
                if (remote.selected) remote.selectLocal();
                setCloudPlaceSelected(true);
            }}
            onLeaveCloud={() => {
                setCloudPlaceSelected(false);
                closeCloudAssistant();
            }}
            onCloseGrant={(grantId, name) => {
                void showConfirm(
                    textForLang(lang, `End remote control of ${name}?`, `结束对${name}的远控？`, `結束對${name}的遠控？`),
                    textForLang(lang, 'Remote control', '远控', '遠控'),
                ).then(ok => { if (ok) void remote.revoke(grantId); });
            }}
            onMachineTabHover={hovering => {
                // 浮窗内容跟随当前列表（visibleTasks 跟随选中页签），所以哪个
                // 机器页签被选中，悬停它就显示谁的统计；云端页签一律不开。
                if (hovering && !cloudTabSelected) openLocalStatsSoon();
                else closeLocalStatsSoon();
            }}
            onMachineTabFocusVisibleChange={active => {
                if (active && !cloudTabSelected) openLocalStatsSoon();
                else closeLocalStatsSoon();
            }}
            machineTabStatsPanelId="task-filter-stack-panel"
        />
        </div>
        <div ref={taskListRef} className="mc-task-list stsm-task-list" data-testid="sidebar-task-list">
        {showTaskListProgress ? (
            <SidebarTaskStatusBanner
                testId={localTasksLoading ? 'task-list-loading' : 'task-cloud-sync-progress'}
                label={taskListProgressLabel}
            />
        ) : null}
        {taskListNotice ? (
            <div role="status" data-testid="task-list-notice" className="stsm-list-notice">
                {taskListNotice}
            </div>
        ) : null}
        {cloudBrowseProgress ? (
            <SidebarTaskStatusBanner
                testId="task-browse-cloud-progress"
                label={textForLang(lang, 'Opening local cache folder…', '正在打开本地缓存文件夹…', '正在開啟本機快取資料夾…')}
            />
        ) : null}
            {cloudTabSelected ? (
                visibleCloudAgents.length === 0 && !suppressEmptyState ? (
                    <div className="stsm-empty">
                        {taskSearchQuery.trim()
                            ? textForLang(lang, 'No matching tasks', '没有匹配的任务', '沒有匹配的任務')
                            : textForLang(lang, 'No cloud tasks', '暂无云端任务', '暫無雲端任務')}
                    </div>
                ) : (
                <>
                    {showRecentCloudBand ? (
                        <section
                            className="stsm-task-folder"
                            data-testid="task-folder-recent"
                            data-expanded={recentFolderCollapsed ? 'false' : 'true'}
                            aria-label={textForLang(lang, 'Recent tasks', '最近任务', '最近任務')}
                        >
                            <div
                                role="button"
                                tabIndex={0}
                                className="stsm-task-folder__head stsm-task-folder__toggle"
                                data-testid="task-folder-toggle-recent"
                                aria-expanded={!recentFolderCollapsed}
                                aria-controls="task-folder-items-recent"
                                title={recentFolderCollapsed
                                    ? textForLang(lang, 'Expand Recent tasks', '展开最近任务', '展開最近任務')
                                    : textForLang(lang, 'Collapse Recent tasks', '折叠最近任务', '摺疊最近任務')}
                                onClick={toggleRecentFolder}
                                onKeyDown={e => {
                                    if (e.key !== 'Enter' && e.key !== ' ') return;
                                    e.preventDefault();
                                    toggleRecentFolder();
                                }}
                            >
                                <TaskFolderChevron />
                                <TaskFolderIcon open={!recentFolderCollapsed} />
                                <span className="stsm-task-folder__label">{textForLang(lang, 'Recent tasks', '最近任务', '最近任務')}</span>
                                <span className="stsm-task-folder__count">{recentCloudItems.length}</span>
                            </div>
                            {!recentFolderCollapsed ? (
                                <div id="task-folder-items-recent" className="stsm-task-folder__items">
                                    {recentCloudItems.map(item => renderCloudRow(item))}
                                </div>
                            ) : null}
                        </section>
                    ) : null}
                {/* No 云端 place header here — the selected tab already names
                    the place; the group wrapper only scopes the testid. */}
                <div data-testid="task-folder-cloud" className="stsm-task-cloud-group">
                    {cloudFolderGroups.map(group => {
                        const groupExpanded = !!taskSearchQuery.trim() || !collapsedTaskFolders.has(group.kind);
                        const groupLabel = taskListFolderLabel(group.kind, lang);
                        const groupToggleLabel = groupExpanded
                            ? textForLang(lang, `Collapse ${groupLabel}`, `折叠${groupLabel}`, `摺疊${groupLabel}`)
                            : textForLang(lang, `Expand ${groupLabel}`, `展开${groupLabel}`, `展開${groupLabel}`);
                        return (
                        <section
                            key={group.kind}
                            className="stsm-task-folder"
                            data-testid={`task-folder-cloud-${group.kind}`}
                            data-expanded={groupExpanded ? 'true' : 'false'}
                            aria-label={groupLabel}
                        >
                            <div
                                role="button"
                                tabIndex={0}
                                className="stsm-task-folder__head stsm-task-folder__toggle"
                                data-testid={`task-folder-toggle-cloud-${group.kind}`}
                                aria-expanded={groupExpanded}
                                aria-controls={`task-folder-items-cloud-${group.kind}`}
                                title={groupToggleLabel}
                                onClick={() => toggleTaskFolder(group.kind)}
                                onKeyDown={e => {
                                    if (e.key !== 'Enter' && e.key !== ' ') return;
                                    e.preventDefault();
                                    toggleTaskFolder(group.kind);
                                }}
                            >
                                <TaskFolderChevron />
                                <TaskFolderIcon open={groupExpanded} />
                                <span className="stsm-task-folder__label">{groupLabel}</span>
                                <span className="stsm-task-folder__count">{group.items.length}</span>
                            </div>
                            {groupExpanded ? (
                                <div id={`task-folder-items-cloud-${group.kind}`} className="stsm-task-folder__items">
                                    {group.items.map(item => renderCloudRow(item))}
                                </div>
                            ) : null}
                        </section>
                        );
                    })}
                </div>
                </>
                )
            ) : filteredTasks.length === 0 && !suppressEmptyState
                // 本机树不再渲染云端分组；最近任务 band 在本机页签下仍可能替
                // 本地任务占住列表（仅当无搜索词且有近期云端行时渲染），只有
                // 连 band 也没有时才轮到空状态。
                && (taskSearchQuery.trim() !== '' || recentView.cloud.length === 0) ? (
            <div className="stsm-empty">
                {remote.selected
                    ? (remote.selected.online === false
                        ? textForLang(lang, 'That computer is offline', '对方离线', '對方離線')
                        : taskSearchQuery.trim()
                            ? textForLang(lang, 'No matching tasks', '没有匹配的任务', '沒有匹配的任務')
                            : remote.tasks.length > 0
                                ? textForLang(lang, 'No tasks in this group', '该分组暂无任务', '該分組暫無任務')
                                : textForLang(lang, 'No tasks on that computer', '这台机器上暂无任务', '這台機器上暫無任務'))
                    : taskSearchQuery.trim()
                    ? textForLang(lang, 'No matching tasks', '没有匹配的任务', '沒有匹配的任務')
                    : taskFilter === 'all' && workspaceFilter === 'all'
                    ? textForLang(lang, 'No tasks', '\u6682\u65e0\u4efb\u52a1', '\u66ab\u7121\u4efb\u52d9')
                    : textForLang(lang, 'No tasks in this group', '\u8be5\u5206\u7ec4\u6682\u65e0\u4efb\u52a1', '\u8a72\u5206\u7d44\u66ab\u7121\u4efb\u52d9')}
            </div>
        ) : <>{displayTaskFolders.map((folder, folderIndex) => {
            const folderCollapsed = remote.selected ? remoteCollapsedTaskFolders : collapsedTaskFolders;
            const folderExpanded = remoteTaskQuery || (folder.kind === 'archive' && showArchivedMatches)
                ? true
                : folder.kind === 'recent'
                    ? !recentFolderCollapsed
                    : !folderCollapsed.has(folder.kind);
            const folderLabel = folder.kind === 'recent'
                ? textForLang(lang, 'Recent tasks', '最近任务', '最近任務')
                : taskListFolderLabel(folder.kind, lang);
            const folderToggleLabel = folderExpanded
                ? textForLang(lang, `Collapse ${folderLabel}`, `折叠${folderLabel}`, `摺疊${folderLabel}`)
                : textForLang(lang, `Expand ${folderLabel}`, `展开${folderLabel}`, `展開${folderLabel}`);
            // Archive is pinned under 会话 and 编程. It is not a drag source,
            // and a drop onto it must not pull another folder beneath it.
            const movableFolderCount = taskFolders.filter(item => item.kind !== 'archive').length;
            const folderCanDrag = !remote.selected && folder.kind !== 'archive' && folder.kind !== 'recent' && movableFolderCount > 1;
            const folderDragLabel = textForLang(lang, 'Drag to reorder folders', '拖动调整文件夹顺序', '拖動調整資料夾順序');
            const folderTitle = folderCanDrag ? `${folderDragLabel} · ${folderToggleLabel}` : folderToggleLabel;
            const localPlace = !remote.selected && folder.kind !== 'recent' && (folderIndex === 0 || displayTaskFolders[folderIndex - 1]?.kind === 'recent')
                ? (
                    <div key="task-place-local" className="stsm-task-place" data-testid="task-place-local">
                        <div className="stsm-task-folder__head" style={{ padding: '5px 8px', gap: 6 }}>
                            <TaskPlaceIcon place="local" lang={lang} />
                            <span className="stsm-task-folder__label">{textForLang(lang, 'Local', '本地', '本地')}</span>
                        </div>
                    </div>
                )
                : null;
            return [
            localPlace,
            (
            <section
                key={folder.kind}
                className="stsm-task-folder"
                data-testid={`task-folder-${folder.kind}`}
                data-expanded={folderExpanded ? 'true' : 'false'}
                aria-label={folderLabel}
                onDragOver={e => {
                    const from = folderDragKindRef.current;
                    if (!from || from === 'archive' || folder.kind === 'archive' || folder.kind === 'recent' || from === folder.kind) return;
                    e.preventDefault();
                    e.stopPropagation();
                    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
                    const edge = taskFolderOrder.indexOf(from) < taskFolderOrder.indexOf(folder.kind) ? 'after' : 'before';
                    markFolderDropTarget(e.currentTarget, edge);
                }}
                onDragLeave={e => {
                    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
                    if (folderDropTargetRef.current === e.currentTarget) clearFolderDropMarks();
                }}
                onDrop={e => {
                    const from = folderDragKindRef.current;
                    if (!from || from === 'archive' || folder.kind === 'archive' || folder.kind === 'recent') return;
                    e.preventDefault();
                    e.stopPropagation();
                    folderDragKindRef.current = null;
                    clearFolderDropMarks();
                    commitFolderDrag(from, folder.kind);
                }}
            >
            <div
                role="button"
                tabIndex={0}
                className={`stsm-task-folder__head stsm-task-folder__toggle${folderCanDrag ? ' is-draggable' : ''}`}
                data-testid={`task-folder-toggle-${folder.kind}`}
                draggable={folderCanDrag}
                aria-expanded={folderExpanded}
                aria-controls={`task-folder-items-${folder.kind}`}
                title={folderTitle}
                onDragStart={e => {
                    if (!folderCanDrag || taskDragKeyRef.current || folder.kind === 'recent') { e.preventDefault(); return; }
                    e.stopPropagation();
                    folderDidDragRef.current = true;
                    folderDragKindRef.current = folder.kind;
                    if (e.dataTransfer) {
                        e.dataTransfer.effectAllowed = 'move';
                        try { e.dataTransfer.setData('text/plain', `folder:${folder.kind}`); } catch { /* Some hosts reject custom payloads. */ }
                    }
                }}
                onDragEnd={() => {
                    folderDragKindRef.current = null;
                    clearFolderDropMarks();
                    window.setTimeout(() => { folderDidDragRef.current = false; }, 0);
                }}
                onClick={() => { if (folder.kind === 'recent') toggleRecentFolder(); else toggleVisibleTaskFolder(folder.kind); }}
                onKeyDown={e => {
                    if (e.key !== 'Enter' && e.key !== ' ') return;
                    e.preventDefault();
                    if (folder.kind === 'recent') toggleRecentFolder(); else toggleVisibleTaskFolder(folder.kind);
                }}
            >
                <TaskFolderChevron />
                <TaskFolderIcon open={folderExpanded} />
                <span className="stsm-task-folder__label">{folderLabel}</span>
                <span className="stsm-task-folder__count">{folder.count ?? folder.tasks.length}</span>
            </div>
            {folderExpanded ? (
            <div id={`task-folder-items-${folder.kind}`} className="stsm-task-folder__items">
            {folder.entries.map(entry => {
            const workdirCollapseKey = entry.kind === 'folder'
                ? taskWorkdirCollapseKey(folder.kind, entry.folder.key)
                : '';
            const workdirCollapsed = remote.selected ? remoteCollapsedWorkdirs : collapsedWorkdirFolders;
            const workdirExpanded = remoteTaskQuery || entry.kind !== 'folder' || !workdirCollapsed.has(workdirCollapseKey);
            const rowTasks = entry.kind === 'folder'
                ? (workdirExpanded ? entry.folder.tasks : [])
                : [entry.task];
            const rows = rowTasks.map(proj => {
            const taskIconKind = taskIconKindForProject(proj);
            const remoteMaintenance = isRemoteMaintenanceTask(proj);
            const cloudWorkspace = isCloudWorkspaceTask(proj);
            // Cloud identity lives on the workspace line ("云端"/"Cloud") and
            // the row icon. Do not restack a type chip or a coding/remote badge.
            const codingBadge = cloudWorkspace ? '' : pureCodingBadgeLabel(proj, lang);
            const shareFrom = cloudWorkspaceSharedFromFromTags(proj.tags);
            const sharePermission = cloudWorkspaceSharePermissionFromTags(proj.tags);
            const shareFromLabel = shareFrom
                ? (sharePermission === 'write'
                    ? textForLang(lang, `From ${shareFrom} · editable`, `来自 ${shareFrom} · 可读写`, `來自 ${shareFrom} · 可讀寫`)
                    : textForLang(lang, `From ${shareFrom}`, `来自 ${shareFrom}`, `來自 ${shareFrom}`))
                : '';
            const shareReadOnlyLabel = sharePermission === 'read'
                ? textForLang(lang, 'Read-only', '只读', '唯讀')
                : '';
            const cloudFallback = cloudWorkspace ? cloudWorkspaceFallbackLabel(lang) : '';
            const taskSecondaryLabel = taskSecondaryLabelFor(proj, cloudWorkspaceNames);
            const taskSidebarSummary = taskSidebarSummaryFor(proj, cloudWorkspaceNames);
            // Cloud workspace tasks may carry legacy coding tags from the
            // server, but they are not pure-coding tasks in this sidebar.
            // Keep the row metadata aligned with the visible task type.
            const pureCoding = !cloudWorkspace && isPureCodingTask(proj);
            const isRemoving = !remote.selected && removingTaskPaths.has(proj.project_path);
            const removalError = remote.selected ? '' : (removeErrors.get(proj.project_path) || '');
            const isActive = remote.selected
                ? remote.detailPath === proj.project_path
                : openCloudId
                    ? false
                    : (activeRowContext ? matchesActiveTaskRowContext(proj, activeRowContext) : false);
            const isOpen = !remote.selected && isTaskInstanceOpen(proj);
            const remoteOpening = !!remote.selected && remote.detailLoading && remote.detailPath === proj.project_path;
            const isBusy = (!remote.selected && (openingTaskPath === proj.project_path || isRemoving)) || remoteOpening;
            const liveRunning = isLiveRunningRow(proj);
            const statusBucket = taskStatusBucketFor(proj);
            const workflowStatus = liveRunning
                ? { label: textForLang(lang, 'In progress', '进行中', '進行中'), tone: 'info' as const }
                : workflowStatusForTaskRow(proj, lang, statusBucket);
            const durableKind = taskListStatusKind({
                liveRunning,
                bucket: statusBucket,
                tone: workflowStatus?.tone,
            });
            // Opening or removing is its own in-progress moment. The row's
            // durable status stays put so the list color does not flicker.
            const statusKind: TaskListStatusKind = isBusy ? 'running' : durableKind;
            const createdAtLabel = taskCreationLabel(proj.created_at, lang);
            const recentTimeLabel = taskRecentTimeLabel(proj.last_activity || proj.created_at, lang);
            const secondaryStatusLabel = isRemoving
                ? textForLang(lang, 'Removing task...', '正在删除任务...', '正在刪除任務...')
                    : remoteOpening
                    ? textForLang(lang, 'Opening task…', '正在打开任务…', '正在開啟任務…')
                    : !remote.selected && openingTaskPath === proj.project_path
                    ? textForLang(lang, pureCoding ? 'Restoring pure coding environment...' : 'Restoring...', pureCoding ? '正在恢复纯编程环境...' : '恢复中...', pureCoding ? '正在恢復純程式環境...' : '恢復中...')
                    : '';
            const statusMarkLabel = secondaryStatusLabel || taskListStatusMarkLabel(durableKind, workflowStatus, lang);
            const statusHover = secondaryStatusLabel
                ? secondaryStatusLabel
                : [statusMarkLabel, workflowStatus?.detail].filter(Boolean).join(' · ');
            // Workspace row line (设计 §5): badge (📁 local / ☁ cloud / 🖧 remote).
            // Cloud/remote rows add the matching value — cloud workspace name, or
            // remote host[:port]/dir (host/port/workDir come from the durable task
            // tags; without a host the row falls back to a generic label). Local
            // rows carry ONLY the badge: the list already groups them under
            // directory folders, and the full path stays on the row tooltip.
            const workspaceKind = workspaceKindForTask(proj);
            const remoteMeta = workspaceKind === 'remote' ? remoteCodingMetaFromTaskTags(proj.tags) : null;
            const remoteLocation = remoteMeta?.host
                ? remoteWorkspaceLocationLabel(remoteMeta.host, remoteMeta.workDir, remoteMeta.port)
                : '';
            const rowPathHint = cloudWorkspace
                ? cloudSafePathLabel(proj.working_dir || proj.project_path, taskSecondaryLabel || 'cloud')
                : (remoteLocation || proj.working_dir || proj.execution_dir || proj.project_path);
            const taskTitleText = listedTaskTitle(proj)
                || (cloudWorkspace ? (taskSecondaryLabel || cloudFallback || rowPathHint) : proj.project_path);
            const storedTaskName = String(proj.name || '').trim();
            const renameSession = renameSessionRef.current;
            const identitySubtitle = taskSecondaryLabel && taskSecondaryLabel !== taskTitleText && taskSecondaryLabel !== storedTaskName ? taskSecondaryLabel : '';
            const workspaceValueText = workspaceKind === 'cloud'
                ? taskSecondaryLabel
                : workspaceKind === 'remote'
                    ? (remoteLocation || textForLang(lang, 'Remote server', '远程服务器', '遠端伺服器'))
                    : '';
            // Local rows are the title plus the last-run time. The folder +「本地」
            // chip repeated the place header. Cloud and remote rows still name
            // the workspace; a cloud workspace with a last-run time merges the
            //「☁ 云端」mark into that time line (cloudMergesTimeLine below),
            // while remote rows keep it stacked. Status copy stays on the mark
            // and the row tooltip.
            const showWorkspaceLine = workspaceKind !== 'local';
            const rowStyle: CSSProperties = {
                display: 'flex',
                flexDirection: 'row',
                alignItems: 'flex-start',
                gap: '6px',
                padding: '2px 8px',
                borderRadius: '8px',
                cursor: isBusy ? 'progress' : (remote.selected || folder.kind === 'recent') ? 'pointer' : 'grab',
                // Only the active row keeps a selection highlight; open-but-inactive
                // and plain rows stay transparent (hover comes from CSS).
                // The card frame is the CSS border. This shadow is only the
                // left bar — a full inset ring stacks a second frame on it.
                ...(isActive ? {
                    background: 'var(--theme-surface)',
                    boxShadow: 'inset 3px 0 0 var(--theme-primary)',
                } : {}),
            };
            const orderKey = taskOrderKey(proj);
            // Opening and removal paint their progress on the workspace line
            // (the directory row under the title). A separate track under that
            // line grew the card, then collapsed when the work finished.
            const rowProgressLabel = isRemoving
                ? textForLang(lang, 'Removing task', '正在删除任务', '正在刪除任務')
                : textForLang(lang, pureCoding ? 'Restoring pure coding environment' : 'Restoring task', pureCoding ? '正在恢复纯编程环境' : '正在恢复任务', pureCoding ? '正在恢復純程式環境' : '正在恢復任務');
            const progressOnWorkspaceLine = isBusy && showWorkspaceLine;
            const rowProgress = isBusy ? (
                <span data-testid={isRemoving ? 'task-remove-progress' : undefined} role={isRemoving ? 'status' : 'progressbar'} aria-label={rowProgressLabel} className={`sidebar-task-progress__track${progressOnWorkspaceLine ? '' : ' stsm-row-progress'}`}><span className="sidebar-task-progress__bar" /></span>
            ) : null;
            // 云端工作区行：「☁ 云端」标志并入上次运行时间行（「刚刚 · ☁ 云端 [名]」），
            // 不再单独占一行；本地/远程行保持时间行在上、（远程）工作空间行在下的堆叠。
            const cloudMergesTimeLine = workspaceKind === 'cloud' && recentTimeLabel !== '';
            const workspaceLineNode = showWorkspaceLine ? (
                <span
                    data-testid="task-working-dir"
                    className={`mc-task-working-dir${progressOnWorkspaceLine ? ' mc-task-working-dir--progress' : ''}`}
                    style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: '6px',
                        ...(cloudMergesTimeLine
                            ? { minWidth: 0, flex: '1 1 auto' }
                            : { marginTop: '1px' }),
                        color: 'var(--theme-text-secondary)',
                        fontSize: cloudMergesTimeLine ? '10px' : '12px',
                        lineHeight: 1.35,
                        whiteSpace: 'nowrap',
                        overflow: 'hidden',
                        textAlign: 'left',
                        cursor: 'inherit',
                    }}
                >
                    <span className="mc-task-working-dir__place" aria-hidden={progressOnWorkspaceLine ? true : undefined} style={{ display: 'flex', alignItems: 'center', gap: '6px', minWidth: 0, flex: '1 1 auto', overflow: 'hidden' }}>
                        <WorkspaceTypeBadge kind={workspaceKind} label={workspaceKindLabel(workspaceKind, lang)} iconSize={cloudMergesTimeLine ? 10 : 11} style={{ flexShrink: 0 }} />
                        {workspaceValueText ? (
                            <span className="stsm-workspace-value" title={workspaceKind === 'remote' ? workspaceValueText : undefined}>{workspaceValueText}</span>
                        ) : null}
                    </span>
                    {progressOnWorkspaceLine ? rowProgress : null}
                </span>
            ) : null;
            const recentOrder = folder.kind === 'recent' && entry.kind !== 'folder' ? recentView.order[orderKey] : undefined;
            const openTaskMenuAt = (x: number, y: number) => {
                if (isRemoving) return;
                setWorkdirContextMenu(null);
                setCloudContextMenu(null);
                setTaskContextMenu({
                    x,
                    y,
                    projectPath: proj.project_path,
                    name: taskTitleText,
                    pinned: !!proj.pinned,
                    isRemoteCoding: isRemoteCodingTask(proj),
                    tags: proj.tags,
                    workingDir: proj.working_dir,
                    executionDir: proj.execution_dir,
                    workflowTemplateId: String(proj.active_workflow?.type || '').trim(),
                    orderKey,
                    storedName: String(proj.name || '').trim(),
                    listAnchor: taskListRenameAnchor(folder.kind, orderKey),
                    archived: remote.selected ? !!proj.archived : archivedTaskKeys.has(orderKey),
                });
            };
            const taskActionsLabel = textForLang(lang, 'Task actions', '任务操作', '任務操作');
            return <div key={proj.id || proj.project_path} data-task-kind={taskIconKind} data-pure-coding={pureCoding ? 'true' : 'false'} data-status={durableKind === 'idle' ? undefined : durableKind} data-testid="sidebar-task-row" data-active={isActive ? 'true' : 'false'} data-open={isOpen ? 'true' : 'false'} data-task-path={proj.project_path} data-task-order-key={orderKey} style={recentOrder == null ? undefined : { order: recentOrder }}>
                <div className={`sidebar-task-row${isActive ? ' is-active' : ''}${isOpen ? ' is-open' : ''}${isBusy ? ' is-busy' : ''}`} role="button" tabIndex={isBusy ? -1 : 0} draggable={!isBusy && !remote.selected && folder.kind !== 'recent'} onMouseDown={e => { taskDragFromControlRef.current = !!(e.target as HTMLElement | null)?.closest('button, a, input, textarea'); }} onDragStart={e => { if (isBusy || taskDragFromControlRef.current || folder.kind === 'recent') { e.preventDefault(); return; } taskRowDidDragRef.current = true; rememberTaskDrag(proj); const key = taskDragKeyRef.current || ''; if (e.dataTransfer) { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', key); } }} onDragEnd={() => { forgetTaskDrag(); taskDragFromControlRef.current = false; clearTaskDropMarks(); window.setTimeout(() => { taskRowDidDragRef.current = false; }, 0); }} onDragOver={e => { if (folder.kind === 'recent' || !canDropTaskOn(proj)) return; e.preventDefault(); if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'; markTaskDropTarget(e.currentTarget); }} onDrop={e => { if (folder.kind === 'recent' || !canDropTaskOn(proj)) return; e.preventDefault(); const fromKey = taskDragKeyRef.current; forgetTaskDrag(); clearTaskDropMarks(); if (fromKey) commitTaskDrag(fromKey, taskOrderKey(proj)); }} onDragLeave={e => { if (e.currentTarget.contains(e.relatedTarget as Node | null)) return; if (taskDropTargetRef.current === e.currentTarget) taskDropTargetRef.current = null; e.currentTarget.removeAttribute('data-task-drop-target'); }} onClick={(e) => { if (e.detail > 1 || taskRowDidDragRef.current) return; handleTaskRowClick(proj); }} onDoubleClick={() => { void handleTaskDoubleClick(proj); }} onKeyDown={e => { if (isBusy || (e.key !== 'Enter' && e.key !== ' ')) return; if ((e.target as HTMLElement | null)?.closest('input, textarea, select, button')) return; e.preventDefault(); if (remote.selected) { void handleTaskDoubleClick(proj); return; } if (isTaskInstanceOpen(proj)) { activateTask?.(proj.project_path, proj); return; } void handleTaskDoubleClick(proj); }} onContextMenu={e => { e.preventDefault(); e.stopPropagation(); const rect = e.clientX === 0 && e.clientY === 0 ? e.currentTarget.getBoundingClientRect() : null; openTaskMenuAt(rect ? rect.left : e.clientX, rect ? rect.bottom : e.clientY); }} style={rowStyle} title={joinHoverLines(taskTitleText, rowPathHint, statusHover, codingBadge, createdAtLabel, identitySubtitle, remote.selected ? textForLang(lang, 'Click to open.', '单击打开', '單擊開啟') : textForLang(lang, 'Click to open. Drag to reorder.', '单击打开，拖动排序', '單擊開啟，拖動排序'))} aria-current={isActive ? 'true' : undefined}>
                    <TaskStatusMark kind={statusKind} label={statusMarkLabel} />
                    {folder.kind === 'recent' ? <TaskPlaceIcon place={workspaceKind === 'cloud' ? 'cloud' : 'local'} lang={lang} /> : null}
                    {remote.selected || folder.kind === 'recent' ? null : <span className="stsm-drag-handle-wrap"><span role="button" className="stsm-drag-handle" data-testid="task-drag-handle" aria-label={textForLang(lang, 'Drag to reorder', '拖动调整顺序', '拖動調整順序')} title={textForLang(lang, 'Drag to reorder', '拖动调整顺序', '拖動調整順序')} onClick={e => e.stopPropagation()} onDoubleClick={e => e.stopPropagation()} onMouseDown={e => { taskDragFromControlRef.current = false; e.stopPropagation(); }} onDragStart={e => { e.stopPropagation(); taskRowDidDragRef.current = true; rememberTaskDrag(proj); const key = taskDragKeyRef.current || ''; if (e.dataTransfer) { e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', key); } }} onDragEnd={() => { forgetTaskDrag(); clearTaskDropMarks(); window.setTimeout(() => { taskRowDidDragRef.current = false; }, 0); }}>⋮⋮</span></span>}
                    <span className="stsm-row-body">
                        {(workflowStatus || codingBadge || proj.pinned || shareFromLabel || shareReadOnlyLabel) && (
                            <span className="stsm-badge-row">
                                {shareReadOnlyLabel ? (
                                    <span
                                        data-testid="task-cloud-share-readonly"
                                        style={{
                                            display: 'inline-flex',
                                            flex: '0 0 auto',
                                            padding: '1px 5px',
                                            borderRadius: '999px',
                                            border: '1px solid color-mix(in srgb, var(--theme-text-muted) 45%, transparent)',
                                            color: 'var(--theme-text-secondary)',
                                            background: 'color-mix(in srgb, var(--theme-text-muted) 12%, transparent)',
                                            fontSize: '0.58rem',
                                            fontWeight: 700,
                                            lineHeight: 1.35,
                                        }}
                                    >{shareReadOnlyLabel}</span>
                                ) : null}
                                {shareFromLabel ? (
                                    <span
                                        data-testid="task-cloud-shared-from"
                                        title={shareFromLabel}
                                        className="stsm-badge-share"
                                    >{shareFromLabel}</span>
                                ) : null}

                                {codingBadge && (
                                    <span
                                        data-testid={isRemoteCodingTask(proj) ? 'task-remote-coding-badge' : 'task-coding-badge'}
                                        title={taskIconLabel(taskIconKind, lang, remoteMaintenance)}
                                        style={{
                                            display: 'inline-flex',
                                            maxWidth: '100%',
                                            padding: '1px 5px',
                                            borderRadius: '999px',
                                            border: isRemoteCodingTask(proj)
                                                ? '1px solid color-mix(in srgb, var(--theme-primary) 48%, transparent)'
                                                : '1px solid color-mix(in srgb, var(--theme-primary) 26%, transparent)',
                                            color: isRemoteCodingTask(proj) ? 'var(--theme-primary-strong)' : 'var(--mc-done, color-mix(in srgb, var(--theme-primary) 20%, var(--theme-text-secondary)))',
                                            background: isRemoteCodingTask(proj)
                                                ? 'color-mix(in srgb, var(--theme-primary) 12%, transparent)'
                                                : 'color-mix(in srgb, var(--theme-primary) 7%, transparent)',
                                            fontSize: '0.58rem',
                                            fontWeight: 700,
                                            lineHeight: 1.35,
                                            whiteSpace: 'nowrap',
                                            overflow: 'hidden',
                                            textOverflow: 'ellipsis',
                                        }}
                                    >{codingBadge}</span>
                                )}
                                {workflowStatus && <span data-testid="task-workflow-status" aria-label={`${textForLang(lang, 'Task status', '任务状态', '任務狀態')}: ${workflowStatus.label}${workflowStatus.detail ? ` · ${workflowStatus.detail}` : ''}`} title={`${proj.active_workflow?.type || 'workflow'}${workflowStatus.detail ? ` · ${workflowStatus.detail}` : ''}`} style={{ display: 'inline-flex', maxWidth: '100%', padding: '1px 5px', borderRadius: '999px', border: `1px solid ${TASK_WORKFLOW_STATUS_COLORS[workflowStatus.tone].border}`, color: TASK_WORKFLOW_STATUS_COLORS[workflowStatus.tone].color, background: TASK_WORKFLOW_STATUS_COLORS[workflowStatus.tone].background, fontSize: '0.58rem', fontWeight: 700, lineHeight: 1.35, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>{workflowStatus.label}{workflowStatus.detail ? ` · ${workflowStatus.detail}` : ''}</span>}
                            </span>
                        )}
                        {renamingTaskPath === proj.project_path && renameAnchor === taskListRenameAnchor(folder.kind, orderKey) ? <input data-testid="task-rename-input" autoFocus value={renameValue} onChange={e => setRenameValue(e.target.value)} onBlur={e => { void commitTaskRenameBlur(e, renameSession, proj.project_path, storedTaskName || taskTitleText); }} onKeyDown={e => { e.stopPropagation(); if (e.key === 'Enter') { if (e.nativeEvent.isComposing || e.keyCode === 229) return; (e.target as HTMLInputElement).blur(); } if (e.key === 'Escape') { e.preventDefault(); renameCancelRef.current = true; setRenamingTaskPath(null); } }} onClick={e => e.stopPropagation()} style={{ width: '100%', fontSize: '0.74rem', fontWeight: 700, color: 'var(--theme-text-primary)', background: 'var(--theme-surface)', border: '1px solid var(--theme-primary)', borderRadius: '4px', padding: '2px 4px', outline: 'none' }} /> : <span className="mc-sidebar-task-title-row"><span className="stsm-row-title">{taskTitleText}</span><TaskTypeIcon kind={taskIconKind} lang={lang} maintenance={remoteMaintenance} />{proj.pinned && !pureCoding && <span data-testid="task-pinned-badge" className="stsm-badge-pinned" title={textForLang(lang, 'Pinned', '置顶', '置頂')}>{textForLang(lang, 'Pinned', '置顶', '置頂')}</span>}<TaskRowMoreButton label={taskActionsLabel} onOpen={point => openTaskMenuAt(point.x, point.y)} /></span>}{cloudMergesTimeLine ? (
                                    <span className="stsm-time-line" style={{ display: 'flex', alignItems: 'center', gap: '6px', marginTop: '1px', minWidth: 0 }}>
                                        <time className="mc-sidebar-task-time" style={{ margin: 0, flexShrink: 0 }} dateTime={proj.last_activity || proj.created_at}>{recentTimeLabel}</time>
                                        {workspaceLineNode}
                                    </span>
                                ) : (
                                    recentTimeLabel ? <time className="mc-sidebar-task-time" dateTime={proj.last_activity || proj.created_at}>{recentTimeLabel}</time> : null
                                )}
                        
                        {cloudMergesTimeLine ? null : workspaceLineNode}
                        {!isBusy && createdAtLabel && <span data-testid="task-created-at" className="stsm-row-created">{createdAtLabel}</span>}
                        {isBusy && !showWorkspaceLine ? rowProgress : null}
                        {removalError && <span data-testid="task-remove-error" role="alert" className="stsm-row-error">{removalError}</span>}
                    </span>
                    {isOwnedCloudWorkspaceTask(proj) && !remote.selected && (
                        <span className="stsm-row-actions">
                            <button
                                type="button"
                                data-testid="task-cloud-share"
                                aria-label={textForLang(lang, 'Share cloud task', '分享', '分享')}
                                title={textForLang(lang, 'Share cloud workspace', '分享云端工作区', '分享雲端工作區')}
                                onClick={e => {
                                    e.stopPropagation();
                                    if (isRemoving) return;
                                    const workspaceId = cloudWorkspaceIdFromTask(proj);
                                    if (!workspaceId) return;
                                    setShareTask({ name: taskTitleText, workspaceId });
                                }}
                                disabled={isBusy}
                                style={{ border: 'none', background: 'color-mix(in srgb, var(--theme-primary) 12%, transparent)', color: 'var(--theme-primary)', opacity: isBusy ? 0.4 : 1, cursor: isBusy ? 'progress' : 'pointer', width: '22px', height: '22px', padding: 0, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', flexShrink: 0, borderRadius: '6px' }}
                            >
                                <CloudShareIcon />
                            </button>
                        </span>
                    )}
                </div>
            </div>
            });
            if (entry.kind !== 'folder') return rows;
            const workdirLabel = taskWorkdirFolderLabel(entry.folder, cloudWorkspaceNames);
            const workdirTitle = entry.folder.title || workdirLabel;
            const workdirToggleLabel = workdirExpanded
                ? textForLang(lang, `Collapse ${entry.folder.label}`, `折叠${entry.folder.label}`, `摺疊${entry.folder.label}`)
                : textForLang(lang, `Expand ${entry.folder.label}`, `展开${entry.folder.label}`, `展開${entry.folder.label}`);
            // Inside the recency band the pin badge and pin action must address
            // the real folder's scope — a `recent:` key would pin nothing the
            // list below reads.
            const folderPinScope = folder.kind === 'recent'
                ? taskWorkdirCollapseKey(entry.sourceKind || 'session', entry.folder.key)
                : workdirCollapseKey;
            const folderPinned = !remote.selected && pinnedWorkdirFolders.has(folderPinScope);
            const workdirPinLabel = folderPinned
                ? textForLang(lang, 'Unpin', '取消置顶', '取消置頂')
                : textForLang(lang, 'Pin', '置顶', '置頂');
            return (
            <section
                key={workdirCollapseKey}
                className="stsm-task-workdir"
                data-testid="task-workdir-folder"
                data-workdir-key={entry.folder.key}
                data-expanded={workdirExpanded ? 'true' : 'false'}
                data-pinned={folderPinned ? 'true' : 'false'}
                aria-label={workdirTitle}
                style={folder.kind === 'recent' ? { order: recentView.order[`dir:${entry.folder.key}`] ?? 0 } : undefined}
            >
            <div
                className="stsm-task-workdir__head"
                onMouseDown={event => {
                    // Right-click and ctrl+click open the menu. A primary click
                    // that follows that gesture must not also collapse the folder.
                    workdirContextClickRef.current = event.button !== 0 || event.ctrlKey;
                }}
                onClick={() => {
                    if (workdirContextClickRef.current) {
                        workdirContextClickRef.current = false;
                        return;
                    }
                    toggleWorkdirFolder(workdirCollapseKey);
                }}
                onContextMenu={event => {
                    event.preventDefault();
                    event.stopPropagation();
                    if (remoteRef.current.selected && !remoteRef.current.operate) return;
                    workdirContextClickRef.current = true;
                    setTaskContextMenu(null);
                    setCloudContextMenu(null);
                    setWorkdirContextMenu({
                        x: event.clientX,
                        y: event.clientY,
                        kind: folder.kind === 'recent' ? (entry.sourceKind || 'session') : folder.kind,
                        directoryKey: entry.folder.key,
                        directoryTitle: entry.folder.title,
                        label: workdirLabel,
                        pinned: folderPinned,
                    });
                }}
            >
            <div
                role="button"
                tabIndex={0}
                className="stsm-task-folder__toggle"
                data-testid="task-workdir-toggle"
                aria-expanded={workdirExpanded}
                title={remote.selected
                    ? (remote.operate
                        ? joinHoverLines(workdirTitle, workdirToggleLabel, textForLang(lang, 'Right-click to create a task on that computer', '右键在对方电脑上新建任务', '右鍵在對方電腦上新建任務'))
                        : joinHoverLines(workdirTitle, workdirToggleLabel))
                    : joinHoverLines(workdirTitle, workdirToggleLabel, textForLang(lang, 'Right-click to create a task', '右键新建任务', '右鍵新建任務'), folderPinned
                        ? textForLang(lang, 'Right-click to unpin', '右键取消置顶', '右鍵取消置頂')
                        : textForLang(lang, 'Right-click to pin', '右键置顶', '右鍵置頂'))}
                onKeyDown={e => {
                    if (e.key !== 'Enter' && e.key !== ' ') return;
                    e.preventDefault();
                    toggleWorkdirFolder(workdirCollapseKey);
                }}
            >
                <TaskFolderChevron />
                <TaskFolderIcon open={workdirExpanded} />
                <span className="stsm-task-folder__label">{workdirLabel}</span>
                {folderPinned ? <span data-testid="task-workdir-pinned" className="stsm-badge-pinned" title={workdirPinLabel}>{textForLang(lang, 'Pinned', '置顶', '置頂')}</span> : null}
                <span className="stsm-task-folder__count">{entry.folder.tasks.length}</span>
            </div>
            </div>
            {workdirExpanded ? <div className="stsm-task-workdir__items">{rows}</div> : null}
            </section>
            );
            })}
            {folder.kind === 'recent' ? recentView.cloud.map(item => renderCloudRow(item, { order: recentView.order[`cloud:${item.id}`], showPlace: true })) : null}
            </div>
            ) : null}
            </section>
            )];
        })}
        {/* 云端任务只住在机器栏的云端页签（task-machine-tab-cloud）里；本机树下
            不再重复一份云端分组，避免同一份列表出现两个入口。 */}
        </>}
        </div>

        <CloudWorkspaceShareDialog
            open={!!shareTask}
            lang={lang}
            themeMode={themeMode}
            task={shareTask}
            onClose={() => setShareTask(null)}
        />

        <TaskWorkspaceTransferDialog
            open={!!transferRequest}
            lang={lang}
            themeMode={themeMode}
            direction={transferRequest?.direction || 'to-cloud'}
            taskName={transferRequest?.name || ''}
            localDir={transferProgressRef.current.localDir || transferLocalDir}
            keepLocked={!!transferProgressRef.current.sourceCleared || !!transferProgressRef.current.cloudDeleted}
            dirLocked={!!transferProgressRef.current.localDir}
            busy={transferBusy}
            error={transferError}
            onPickLocalDir={transferRequest?.direction === 'to-local' ? pickTransferLocalDir : undefined}
            onConfirm={confirmTaskTransfer}
            onClose={() => {
                if (transferBusy) return;
                setTransferRequest(null);
                transferProgressRef.current = {};
                setTransferError('');
                setTransferLocalDir('');
            }}
        />

        {showCloudWorkspaceManagement && cloudOverviewOpen && createPortal(
            <div
                className="modal-backdrop"
                data-testid="task-cloud-overview-dialog"
                data-ai-theme={getPortalThemeMode(themeMode)}
                data-ai-dark-scheme={getPortalDarkScheme()}
                data-ai-light-scheme={getPortalLightScheme()}
                style={{ zIndex: TASK_CREATE_DIALOG_Z_INDEX }}
                onMouseDown={e => { cloudOverviewBackdropMouseDownRef.current = e.target === e.currentTarget; }}
                onClick={e => {
                    if (e.target === e.currentTarget && cloudOverviewBackdropMouseDownRef.current) closeCloudOverview();
                    cloudOverviewBackdropMouseDownRef.current = false;
                }}
            >
                <div
                    ref={cloudOverviewDialogRef}
                    id="task-cloud-overview-panel"
                    className="modal-content mc-cloud-overview stsm-cloud-overview-dialog"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="task-cloud-overview-title"
                    aria-busy={cloudRestorePending || undefined}
                    tabIndex={-1}
                    onMouseDown={e => e.stopPropagation()}
                    onClick={e => e.stopPropagation()}
                >
                    <div className="mc-cloud-overview__head">
                        <span className="mc-cloud-overview__head-icon" aria-hidden="true">
                            <CloudComputingIcon size={20} />
                        </span>
                        <div className="mc-cloud-overview__head-copy">
                            <h3 id="task-cloud-overview-title">
                                {textForLang(lang, 'Cloud workspaces', '云端工作区', '雲端工作區')}
                            </h3>
                            <p className="mc-cloud-overview__head-sub">
                                {textForLang(lang, 'Continue on another PC — files sync automatically', '换台电脑也能继续，文件自动同步', '換台電腦也能繼續，檔案自動同步')}
                            </p>
                        </div>
                        <button
                            type="button"
                            className="mc-cloud-overview__close"
                            data-testid="task-cloud-overview-close"
                            aria-label={textForLang(lang, 'Close', '关闭', '關閉')}
                            title={textForLang(lang, 'Close', '关闭', '關閉')}
                            onClick={closeCloudOverview}
                        >
                            <GlyphClose size={16} />
                        </button>
                    </div>
                    <div className="mc-cloud-overview__body">
                        {cloudEntitlement?.hub_unavailable ? (
                            <div
                                role="status"
                                data-testid="task-cloud-overview-hub-banner"
                                className="mc-cloud-overview__banner"
                            >
                                {cloudEntitlement.banner?.trim()
                                    || textForLang(lang, 'Hub is unavailable; showing the last known workspaces.', 'Hub 不可用，正在显示上次已知的工作区。', 'Hub 不可用，正在顯示上次已知的工作區。')}
                            </div>
                        ) : !cloudGranted && cloudEntitlement ? (
                            <div
                                role="status"
                                data-testid="task-cloud-overview-denied"
                                className="mc-cloud-overview__banner"
                            >
                                {cloudDeniedReason}
                            </div>
                        ) : null}
                        {cloudRestorePending ? (
                            <div role="status" data-testid="task-cloud-overview-syncing" className="mc-cloud-overview__status">
                                {textForLang(lang, 'Syncing cloud tasks…', '正在同步云端任务…', '正在同步雲端任務…')}
                            </div>
                        ) : null}
                        {createError ? (
                            <div role="alert" data-testid="task-cloud-overview-error" className="mc-cloud-overview__error">
                                {createError}
                            </div>
                        ) : null}
                        {cloudEntitlement == null ? null : <div
                            data-testid="task-cloud-overview-summary"
                            title={overviewSummary.hint || undefined}
                            className="mc-cloud-overview__summary"
                        >
                            {overviewSummary.text.split(' · ').map((part, index) => (
                                <span key={`cloud-overview-stat-${index}`} className="mc-cloud-overview__stat">
                                    {index > 0 ? <span className="mc-cloud-overview__stat-sep" aria-hidden="true"> · </span> : null}
                                    {part}
                                </span>
                            ))}
                            {cloudQuota > 0 ? (
                                <span className="mc-cloud-overview__quota" aria-hidden="true">
                                    <span style={{ width: `${cloudUsed > 0 ? Math.max(8, Math.min(100, Math.round((cloudUsed / cloudQuota) * 100))) : 0}%` }} />
                                </span>
                            ) : null}
                        </div>}
                        <div className="mc-cloud-overview__split">
                            <div className="mc-cloud-overview__list">
                                <button
                                    type="button"
                                    data-testid="task-cloud-overview-new"
                                    disabled={creatingTask || cloudWorkspaceBusy || cloudRestorePending || cloudQuotaReached || !cloudGranted}
                                    title={!cloudGranted
                                        ? cloudDeniedReason
                                        : cloudQuotaReached
                                            ? textForLang(lang, 'Cloud workspace quota reached', '已达云端工作区配额', '已達雲端工作區配額')
                                            : undefined}
                                    onClick={() => { void createNewCloudWorkspace(); }}
                                    className="mc-cloud-overview__new"
                                >
                                    {cloudWorkspaceBusy ? null : <span className="mc-cloud-overview__new-mark" aria-hidden="true">+</span>}
                                    {newCloudWorkspaceActionLabel(lang, cloudWorkspaceBusy)}
                                </button>
                                <div className="mc-cloud-overview__list-scroll">
                                {cloudWorkspaces.length === 0 ? (
                                    <div className="mc-cloud-overview__empty-list" data-testid={cloudEntitlement == null ? 'task-cloud-overview-checking' : undefined}>
                                        <GlyphCloudDrive size={26} />
                                        {cloudEntitlement == null
                                            ? cloudDeniedReason
                                            : textForLang(lang, 'No cloud workspace yet.', '暂无云端工作区。', '暫無雲端工作區。')}
                                    </div>
                                ) : (
                                    <div className="mc-cloud-overview__rows">
                                        {cloudWorkspaces.map(row => {
                                            const id = (row.id || '').trim();
                                            const linked = tasksForCloudWorkspace(visibleTasks, id);
                                            const selected = id === overviewSelectionId;
                                            const bound = linked.length > 0;
                                            return (
                                                <button
                                                    key={`manage-${id}`}
                                                    type="button"
                                                    data-testid={bound ? 'task-cloud-overview-bound' : 'task-cloud-overview-blank'}
                                                    data-workspace-id={id}
                                                    aria-pressed={selected}
                                                    title={row.name || id}
                                                    disabled={creatingTask || cloudWorkspaceBusy}
                                                    onClick={() => { setManageWorkspaceId(id); resetCloudWorkspaceEditors(); }}
                                                    className="mc-cloud-overview__row"
                                                >
                                                    <span className="mc-cloud-overview__row-icon" aria-hidden="true">
                                                        <GlyphCloudDrive size={17} />
                                                    </span>
                                                    <span className="mc-cloud-overview__row-main">
                                                        <span className="mc-cloud-overview__row-name">{row.name || id}</span>
                                                        <span className="mc-cloud-overview__row-meta">
                                                            {bound
                                                                ? textForLang(lang, `${linked.length} linked task${linked.length === 1 ? '' : 's'}`, `${linked.length} 个关联任务`, `${linked.length} 個關聯任務`)
                                                                : textForLang(lang, 'No linked tasks', '无关联任务', '無關聯任務')}
                                                        </span>
                                                        <CloudWorkspaceLeaseNote row={row} lang={lang} />
                                                    </span>
                                                    <span className="mc-cloud-overview__row-chevron" aria-hidden="true" />
                                                </button>
                                            );
                                        })}
                                    </div>
                                )}
                                {cloudDeleted.length > 0 && (
                                    <div data-testid="task-cloud-overview-deleted" className="mc-cloud-overview__deleted">
                                        <div className="mc-cloud-overview__section-label">
                                            {textForLang(lang, 'Recently deleted', '最近删除', '最近刪除')}
                                        </div>
                                        {cloudDeleted.map(row => (
                                            <CloudDeletedWorkspaceRow
                                                key={`overview-deleted-${row.id}`}
                                                row={row}
                                                lang={lang}
                                                testIdPrefix="task-cloud-overview"
                                                busy={cloudDeletedRowBusy}
                                                quotaReached={cloudQuotaReached}
                                                forceDeleting={forceDeletingCloudWorkspaceId === row.id}
                                                onRestore={restoreDeletedCloudWorkspace}
                                                onForceDelete={confirmForceDeleteCloudWorkspace}
                                            />
                                        ))}
                                    </div>
                                )}
                                </div>
                            </div>
                            <div data-testid="task-cloud-overview-selected" className="mc-cloud-overview__detail">
                                {(() => {
                                    const selected = cloudWorkspaces.find(row => (row.id || '').trim() === overviewSelectionId);
                                    if (!selected) {
                                        return <div className="mc-cloud-overview__placeholder">
                                            <GlyphCloudDrive size={30} />
                                            <span>{cloudEntitlement == null
                                                ? cloudDeniedReason
                                                : textForLang(lang, 'Select a workspace to manage it.', '选择一个工作区进行管理。', '選擇一個工作區進行管理。')}</span>
                                        </div>;
                                    }
                                    const id = (selected.id || '').trim();
                                    const linked = tasksForCloudWorkspace(visibleTasks, id);
                                    const renaming = renamingCloudWorkspaceId === id;
                                    const confirmingDelete = deleteConfirmCloudWorkspaceId === id;
                                    const busy = creatingTask || cloudWorkspaceBusy || cloudRestorePending;
                                    const lastUsed = formatCloudWorkspaceLastUsed(selected.updated_at, lang);
                                    const sizeText = formatCloudWorkspaceBytes(Number(selected.retained_bytes) || Number(selected.used_bytes) || 0, lang);
                                    return (
                                        <>
                                            <div className="mc-cloud-overview__detail-head">
                                                <div className="mc-cloud-overview__detail-hero">
                                                    <span className="mc-cloud-overview__detail-icon" aria-hidden="true">
                                                        <GlyphCloudDrive size={22} />
                                                    </span>
                                                    <div className="mc-cloud-overview__detail-copy">
                                                        <div className="mc-cloud-overview__detail-title">{selected.name || id}</div>
                                                        <div className="mc-cloud-overview__detail-meta">{[lastUsed, sizeText].filter(Boolean).join(' · ')}</div>
                                                        <CloudWorkspaceLeaseNote row={selected} lang={lang} />
                                                    </div>
                                                </div>
                                                {renaming ? (
                                                    <div className="mc-cloud-overview__rename">
                                                        <input autoFocus className="mc-cloud-overview__rename-input" value={renameCloudWorkspaceValue} onChange={e => setRenameCloudWorkspaceValue(e.target.value)} disabled={cloudWorkspaceBusy} aria-label={textForLang(lang, 'Workspace name', '工作区名称', '工作區名稱')} onKeyDown={e => { if (e.key !== 'Enter' || e.nativeEvent.isComposing || e.keyCode === 229) return; e.preventDefault(); if (!cloudWorkspaceBusy && renameCloudWorkspaceValue.trim()) void renameSelectedCloudWorkspace(id); }} />
                                                        <button type="button" className="mc-cloud-overview__action mc-cloud-overview__action--accent" disabled={cloudWorkspaceBusy || !renameCloudWorkspaceValue.trim()} onClick={() => { void renameSelectedCloudWorkspace(id); }}>{textForLang(lang, 'Save', '保存', '儲存')}</button>
                                                        <button type="button" className="mc-cloud-overview__action" disabled={cloudWorkspaceBusy} onClick={resetCloudWorkspaceEditors}>{textForLang(lang, 'Cancel', '取消', '取消')}</button>
                                                    </div>
                                                ) : (
                                                    <div className="mc-cloud-overview__actions">
                                                        <button type="button" className="mc-cloud-overview__action mc-cloud-overview__action--accent" data-testid="task-cloud-overview-files" disabled={busy} onClick={() => { resetCloudWorkspaceEditors(); setCloudFilesWorkspace({ id, name: selected.name || id }); }}>
                                                            <GlyphFolder size={14} />
                                                            {textForLang(lang, 'View files', '查看文件', '檢視檔案')}
                                                        </button>
                                                        <button type="button" className="mc-cloud-overview__action" data-testid="task-cloud-overview-rename" disabled={busy} onClick={() => { setRenamingCloudWorkspaceId(id); setRenameCloudWorkspaceValue(selected.name || ''); setDeleteConfirmCloudWorkspaceId(''); }}>{textForLang(lang, 'Rename', '重命名', '重命名')}</button>
                                                        <button type="button" className="mc-cloud-overview__action mc-cloud-overview__action--danger" data-testid={linked.length ? 'task-cloud-overview-delete-blocked' : 'task-cloud-overview-blank-delete'} disabled={busy} onClick={() => { setRenamingCloudWorkspaceId(''); setDeleteConfirmCloudWorkspaceId(prev => prev === id ? '' : id); }}>{textForLang(lang, 'Delete', '删除', '刪除')}</button>
                                                    </div>
                                                )}
                                                {confirmingDelete ? (
                                                    <div data-testid="task-cloud-overview-blank-delete-confirm" className={linked.length > 0 ? 'mc-cloud-overview__confirm mc-cloud-overview__confirm--note' : 'mc-cloud-overview__confirm'}>
                                                        {linked.length > 0 ? (
                                                            <span>
                                                                {textForLang(lang, `This workspace still has ${linked.length} linked task(s). Delete those tasks first.`, `该工作区仍关联 ${linked.length} 个任务，请先删除这些任务后再删除工作区。`, `該工作區仍關聯 ${linked.length} 個任務，請先刪除這些任務後再刪除工作區。`)}
                                                            </span>
                                                        ) : (
                                                            <>
                                                                <span>
                                                                    {textForLang(lang, 'Deleted workspaces can be restored from Recently deleted within 7 days.', '删除后 7 天内可从「最近删除」恢复。', '刪除後 7 天內可從「最近刪除」恢復。')}
                                                                </span>
                                                                <div className="mc-cloud-overview__confirm-actions">
                                                                    <button type="button" className="mc-cloud-overview__action mc-cloud-overview__action--confirm-danger" disabled={busy} onClick={() => { void deleteSelectedCloudWorkspace(id); }}>{textForLang(lang, 'Delete', '确认删除', '確認刪除')}</button>
                                                                    <button type="button" className="mc-cloud-overview__action" disabled={busy} onClick={resetCloudWorkspaceEditors}>{textForLang(lang, 'Cancel', '取消', '取消')}</button>
                                                                </div>
                                                            </>
                                                        )}
                                                    </div>
                                                ) : null}
                                            </div>
                                            <div className="mc-cloud-overview__tasks">
                                                <div className="mc-cloud-overview__section-label">
                                                    {textForLang(lang, `Linked tasks (${linked.length})`, `关联任务 (${linked.length})`, `關聯任務 (${linked.length})`)}
                                                </div>
                                                {linked.length === 0 ? (
                                                    <div className="mc-cloud-overview__tasks-empty">
                                                        {textForLang(lang, 'No linked tasks. Use New Task and choose this workspace.', '暂无关联任务。可用「新建任务」选择此工作区。', '暫無關聯任務。可用「新建任務」選擇此工作區。')}
                                                    </div>
                                                ) : linked.map(task => {
                                                    const linkedTitle = listedTaskTitle(task) || task.name || task.project_path;
                                                    return (
                                                    <div key={task.project_path} data-testid="task-cloud-overview-task" className="mc-cloud-overview__task">
                                                        <span className="mc-cloud-overview__task-icon" aria-hidden="true">
                                                            <GlyphFolder size={15} />
                                                        </span>
                                                        <span className="mc-cloud-overview__task-name" title={linkedTitle}>{linkedTitle}</span>
                                                        <button
                                                            type="button"
                                                            className="mc-cloud-overview__task-delete"
                                                            data-testid="task-cloud-overview-task-delete"
                                                            disabled={busy}
                                                            onClick={() => {
                                                                void confirmRemoveTask({
                                                                    x: 0,
                                                                    y: 0,
                                                                    projectPath: task.project_path,
                                                                    name: linkedTitle,
                                                                    pinned: !!task.pinned,
                                                                    tags: task.tags,
                                                                    workingDir: task.working_dir,
                                                                    orderKey: taskOrderKey(task),
                                                                });
                                                            }}
                                                        >{textForLang(lang, 'Delete', '删除', '刪除')}</button>
                                                    </div>
                                                    );
                                                })}
                                            </div>
                                        </>
                                    );
                                })()}
                            </div>
                        </div>
                    </div>
                </div>
            </div>,
            document.body,
        )}

        {showCloudWorkspaceManagement && cloudOverviewOpen && cloudFilesWorkspace && (
            <CloudWorkspaceFilesDialog
                lang={lang}
                themeMode={themeMode}
                workspaceId={cloudFilesWorkspace.id}
                workspaceName={cloudFilesWorkspace.name}
                onClose={() => setCloudFilesWorkspace(null)}
            />
        )}

        {cloudFilesItem && (
            <CloudAgentFilesDialog
                lang={lang}
                themeMode={themeMode}
                item={cloudFilesItem}
                onClose={() => setCloudFilesItem(null)}
            />
        )}

        {createDialogOpen && createPortal(
            <div
                className="modal-backdrop"
                data-ai-theme={getPortalThemeMode(themeMode)}
                data-ai-dark-scheme={getPortalDarkScheme()}
                data-ai-light-scheme={getPortalLightScheme()}
                style={{ zIndex: TASK_CREATE_DIALOG_Z_INDEX }}
                onMouseDown={e => { createBackdropMouseDownRef.current = e.target === e.currentTarget; }}
                onClick={e => { if (e.target === e.currentTarget && createBackdropMouseDownRef.current) closeCreateDialog(); createBackdropMouseDownRef.current = false; }}
            >
                <form
                    className="modal-content stsm-dialog stsm-dialog--create"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="task-management-dialog-title"
                    onMouseDown={e => e.stopPropagation()}
                    onClick={e => e.stopPropagation()}
                    onKeyDown={e => { if (e.key === 'Escape') closeCreateDialog(); }}
                    onSubmit={e => { e.preventDefault(); void submitCreateTask(); }}
                >
                    <div className="modal-header">
                        <h3 id="task-management-dialog-title" className="stsm-dialog-title">
                            {cloudCreateSelected
                                ? textForLang(lang, 'Create cloud workspace task', '创建云端工作区任务', '建立雲端工作區任務')
                                : newTaskMode === 'coding_dev'
                                    ? textForLang(lang, 'Create local coding task', '创建本地编程任务', '建立本機程式任務')
                                    : newTaskMode === 'remote_coding_dev'
                                        ? textForLang(lang, 'Create remote coding task', '创建远程编程任务', '建立遠端程式任務')
                                        : textForLang(lang, 'Create task', '创建任务', '建立任務')}
                        </h3>
                        <button type="button" className="btn-close" onClick={closeCreateDialog} disabled={creatingTask}>X</button>
                    </div>
                    <div className="modal-body stsm-form-body">
                        <div data-testid="task-create-guidance" className="stsm-guidance">
                            {showCloudWorkspaceCreation
                                ? textForLang(lang, 'Choose a task type, including Cloud workspace. After it opens, enter your request in the AI assistant.', '先选择任务类型（含云端工作区）；创建后请直接在 AI 助手中输入任务命令。', '先選擇任務類型（含雲端工作區）；建立後請直接在 AI 助手中輸入任務命令。')
                                : textForLang(lang, 'Choose a task type, then enter your request in the AI assistant.', '选择任务类型后，直接在 AI 助手中输入任务命令。', '選擇任務類型後，直接在 AI 助手中輸入任務命令。')}
                        </div>
                        {showCloudWorkspaceCreation && cloudEntitlement?.hub_unavailable && (
                            <div
                                role="status"
                                data-testid="task-cloud-workspace-hub-banner"
                                className="stsm-hub-banner"
                            >
                                {cloudEntitlement.banner?.trim()
                                    || textForLang(lang, 'Hub is unavailable; cloud workspaces are temporarily unavailable.', 'Hub 不可用，云端工作区暂不可用', 'Hub 不可用，雲端工作區暫不可用')}
                            </div>
                        )}
                        <div>
                            <div className="stsm-field-label">{textForLang(lang, 'Task type', '任务类型', '任務類型')}</div>
                            <div role="group" data-testid="task-workspace-kind" aria-label={textForLang(lang, 'Task type', '任务类型', '任務類型')} className="stsm-kind-grid">
                                {([
                                    { id: 'chat' as const, testId: 'task-workspace-kind-local', label: textForLang(lang, 'Chat', '对话', '對話'), detail: textForLang(lang, 'General assistant', '通用助手', '通用助手') },
                                    { id: 'coding_dev' as const, label: textForLang(lang, 'Coding', '本地编程', '本機程式'), detail: textForLang(lang, 'Local workspace', '本地工作目录', '本機工作目錄') },
                                    { id: 'remote_coding_dev' as const, label: textForLang(lang, 'Remote', '远程编程', '遠端程式'), detail: textForLang(lang, 'SSH workspace', 'SSH 工作目录', 'SSH 工作目錄') },
                                    ...(showCloudWorkspaceCreation ? [{ id: 'cloud' as const, testId: 'task-workspace-kind-cloud', label: textForLang(lang, 'Cloud workspace', '云端工作区', '雲端工作區'), detail: textForLang(lang, 'Hub sync, continue on another PC', 'Hub 同步，换电脑继续', 'Hub 同步，換電腦繼續') }] : []),
                                ] satisfies Array<{ id: CreateTaskTypeId; testId?: string; label: string; detail: string }>).map(opt => {
                                    const isCloud = opt.id === 'cloud';
                                    const nextMode: '' | 'coding_dev' | 'remote_coding_dev' = opt.id === 'coding_dev'
                                        ? 'coding_dev'
                                        : opt.id === 'remote_coding_dev'
                                            ? 'remote_coding_dev'
                                            : '';
                                    const active = isCloud
                                        ? workspaceKind === 'cloud'
                                        : workspaceKind !== 'cloud' && newTaskMode === nextMode;
                                    const cloudLocked = isCloud && !cloudGranted;
                                    const disabled = creatingTask || cloudWorkspaceBusy || cloudLocked;
                                    const buttonId = opt.id === 'coding_dev'
                                        ? 'task-management-coding-mode'
                                        : opt.id === 'remote_coding_dev'
                                            ? 'task-management-remote-coding-mode'
                                            : isCloud
                                                ? 'task-management-cloud-workspace-mode'
                                                : 'task-management-chat-mode';
                                    return (
                                        <button
                                            key={`create-type-${opt.id}`}
                                            type="button"
                                            id={buttonId}
                                            data-testid={opt.testId}
                                            aria-pressed={active}
                                            aria-label={opt.label}
                                            title={cloudLocked ? cloudDeniedReason : opt.detail}
                                            disabled={disabled}
                                            onClick={() => selectCreateTaskType(opt.id)}
                                            style={{ minWidth: 0, minHeight: '58px', border: active ? '1px solid var(--theme-primary)' : '1px solid var(--theme-border)', boxShadow: active ? '0 0 0 1px var(--theme-primary)' : 'none', borderRadius: '8px', padding: '7px 8px', textAlign: 'left', cursor: disabled ? 'default' : 'pointer', color: active ? 'var(--theme-primary)' : 'var(--theme-text-primary)', background: active ? 'color-mix(in srgb, var(--theme-primary) 16%, var(--theme-surface))' : 'var(--theme-surface-muted)', opacity: disabled ? 0.55 : 1 }}
                                        >
                                            <span className="stsm-kind-label-row">
                                                <span className="stsm-ellipsis">{opt.label}</span>
                                                {active && (
                                                    <span aria-hidden="true" className="stsm-kind-check">✓</span>
                                                )}
                                            </span>
                                            <span style={{ display: 'block', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', marginTop: '3px', color: active ? 'var(--theme-primary)' : 'var(--theme-text-muted)', fontSize: '0.64rem', opacity: active ? 0.88 : 1 }}>{opt.detail}</span>
                                        </button>
                                    );
                                })}
                            </div>
                            {showCloudWorkspaceCreation && !cloudGranted && !cloudEntitlement?.hub_unavailable && (
                                <div data-testid="task-cloud-workspace-denied" className="stsm-denied">
                                    {cloudDeniedReason}
                                </div>
                            )}
                        </div>
                        {newTaskMode === '' && !cloudCreateSelected && (
                            <div data-testid="task-expert-type" className="stsm-field-box">
                                <div className="stsm-field-row">
                                    <span className="stsm-field-caption">
                                        <ProjectSearchIcon name="book" size={14} />
                                        {textForLang(lang, 'Expert type', '专家类型', '專家類型')}
                                    </span>
                                    <button
                                        type="button"
                                        data-testid="task-expert-picker-toggle"
                                        onClick={() => { setExpertPickerOpen(prev => !prev); setExpertFilter(''); }}
                                        disabled={creatingTask}
                                        aria-label={textForLang(lang, 'Choose expert type', '选择专家类型', '選擇專家類型')}
                                        aria-expanded={expertPickerOpen}
                                        title={createSelectedExpert ? createSelectedExpert.name : textForLang(lang, 'General expert', '通用专家', '通用專家')}
                                        style={{ maxWidth: '250px', minWidth: 0, display: 'inline-flex', alignItems: 'center', gap: '5px', border: '1px solid color-mix(in srgb, var(--theme-primary) 22%, transparent)', borderRadius: '6px', background: 'color-mix(in srgb, var(--theme-primary) 9%, transparent)', color: 'var(--theme-primary)', cursor: creatingTask ? 'default' : 'pointer', padding: '5px 8px', fontSize: '0.72rem', lineHeight: 1.2, opacity: creatingTask ? 0.58 : 1 }}
                                    >
                                        <span aria-hidden="true">{createSelectedExpert ? (createSelectedExpert.icon || DEFAULT_EXPERT_ICON) : DEFAULT_EXPERT_ICON}</span>
                                        <span className="stsm-ellipsis">
                                            {createSelectedExpert ? createSelectedExpert.name : textForLang(lang, 'General expert', '通用专家', '通用專家')}
                                        </span>
                                        <span aria-hidden="true" className="stsm-no-shrink">▾</span>
                                    </button>
                                </div>
                                {expertPickerOpen && (
                                    <div
                                        data-testid="task-expert-picker"
                                        className="stsm-picker"
                                        onKeyDown={e => {
                                            // Collapse the picker first; the form-level Escape
                                            // handler would otherwise close the whole dialog.
                                            if (e.key === 'Escape') {
                                                e.stopPropagation();
                                                setExpertPickerOpen(false);
                                            }
                                        }}
                                    >
                                        <input
                                            data-testid="task-expert-filter"
                                            value={expertFilter}
                                            onChange={e => setExpertFilter(e.target.value)}
                                            disabled={creatingTask}
                                            placeholder={textForLang(lang, 'Search experts', '搜索专家', '搜尋專家')}
                                            autoComplete="off"
                                            // Focus moves straight into filtering when the picker opens.
                                            autoFocus
                                            className="stsm-input"
                                        />
                                        <div className="stsm-picker-list">
                                            <button
                                                type="button"
                                                data-testid="task-expert-option"
                                                data-expert-id=""
                                                onClick={() => { setCreateExpertId(''); setExpertPickerOpen(false); }}
                                                style={{ textAlign: 'left', border: createExpertId ? '1px solid var(--theme-border)' : '1px solid color-mix(in srgb, var(--theme-primary) 45%, var(--theme-border))', borderRadius: '7px', background: createExpertId ? 'var(--theme-surface)' : 'color-mix(in srgb, var(--theme-primary) 7%, var(--theme-surface))', color: 'var(--theme-text-primary)', cursor: 'pointer', padding: '6px 8px' }}
                                            >
                                                <span aria-hidden="true" className="stsm-option-icon">{DEFAULT_EXPERT_ICON}</span>
                                                <span className="stsm-option-name">{textForLang(lang, 'General expert', '通用专家', '通用專家')}</span>
                                                <span className="stsm-option-desc">
                                                    {textForLang(lang, 'No expert; use the general assistant', '不指定专家，使用通用助手', '不指定專家，使用通用助手')}
                                                </span>
                                            </button>
                                            {filteredCreateExperts.map(expert => {
                                                const selected = createExpertId === expert.id;
                                                return (
                                                    <button
                                                        key={`create-expert-${expert.id}`}
                                                        type="button"
                                                        data-testid="task-expert-option"
                                                        data-expert-id={expert.id}
                                                        onClick={() => { setCreateExpertId(expert.id); setNewTaskWorkingDir(''); setExpertPickerOpen(false); }}
                                                        style={{ textAlign: 'left', border: selected ? '1px solid color-mix(in srgb, var(--theme-primary) 45%, var(--theme-border))' : '1px solid var(--theme-border)', borderRadius: '7px', background: selected ? 'color-mix(in srgb, var(--theme-primary) 7%, var(--theme-surface))' : 'var(--theme-surface)', color: 'var(--theme-text-primary)', cursor: 'pointer', padding: '6px 8px' }}
                                                    >
                                                        <span aria-hidden="true" className="stsm-option-icon">{expert.icon || DEFAULT_EXPERT_ICON}</span>
                                                        <span className="stsm-option-name">{expert.name}</span>
                                                        <span className="stsm-option-desc">
                                                            {expert.description}
                                                        </span>
                                                    </button>
                                                );
                                            })}
                                        </div>
                                    </div>
                                )}
                            </div>
                        )}
                        {createSelectedExpertIsLatex && (
                            <div data-testid="task-latex-template-type" className="stsm-field-box">
                                <div className="stsm-field-row">
                                    <span className="stsm-field-caption">
                                        <ProjectSearchIcon name="book" size={14} />
                                        {latexTemplateText(lang, 'LaTeX template', 'Latex模板', 'Latex 模板')}
                                    </span>
                                    <button
                                        type="button"
                                        data-testid="task-latex-template-picker-toggle"
                                        onClick={() => setLatexTemplatePickerOpen(prev => !prev)}
                                        disabled={creatingTask}
                                        aria-expanded={latexTemplatePickerOpen}
                                        title={selectedLatexTemplate.name}
                                        style={{ maxWidth: '250px', minWidth: 0, display: 'inline-flex', alignItems: 'center', gap: '5px', border: '1px solid color-mix(in srgb, var(--theme-primary) 22%, transparent)', borderRadius: '6px', background: 'color-mix(in srgb, var(--theme-primary) 9%, transparent)', color: 'var(--theme-primary)', cursor: creatingTask ? 'default' : 'pointer', padding: '5px 8px', fontSize: '0.72rem', lineHeight: 1.2, opacity: creatingTask ? 0.58 : 1 }}
                                    >
                                        <span className="stsm-ellipsis">
                                            {selectedLatexTemplate.name}
                                        </span>
                                        <span aria-hidden="true" className="stsm-no-shrink">▾</span>
                                    </button>
                                </div>
                                <div className="stsm-field-hint">
                                    {latexTemplateText(lang, 'Defaults to a blank LaTeX document. Pick a template to keep its preamble.', '默认使用空白 LaTeX 文档；选择模板后会保留模板原有的导言区设置。', '預設使用空白 LaTeX 文件；選擇模板後會保留模板原有的前言區設定。')}
                                </div>
                                {latexTemplatePickerOpen && (
                                    <div
                                        data-testid="task-latex-template-picker"
                                        className="stsm-picker"
                                        onKeyDown={e => {
                                            // Collapse the picker first; the form-level Escape
                                            // handler would otherwise close the whole dialog.
                                            if (e.key === 'Escape') {
                                                e.stopPropagation();
                                                setLatexTemplatePickerOpen(false);
                                            }
                                        }}
                                    >
                                        <div className="stsm-picker-list">
                                            {latexTemplateChoices.map(template => {
                                                const templateSelected = template.id === selectedLatexTemplateId;
                                                return (
                                                    <button
                                                        key={`create-latex-template-${template.id}`}
                                                        type="button"
                                                        data-testid="task-latex-template-option"
                                                        data-template-id={template.id}
                                                        onClick={() => { setCreateLatexTemplateId(template.id); setLatexTemplatePickerOpen(false); }}
                                                        style={{ textAlign: 'left', border: templateSelected ? '1px solid color-mix(in srgb, var(--theme-primary) 45%, var(--theme-border))' : '1px solid var(--theme-border)', borderRadius: '7px', background: templateSelected ? 'color-mix(in srgb, var(--theme-primary) 7%, var(--theme-surface))' : 'var(--theme-surface)', color: 'var(--theme-text-primary)', cursor: 'pointer', padding: '6px 8px' }}
                                                    >
                                                        <span className="stsm-option-name">{template.name}</span>
                                                        {template.description ? <span className="stsm-option-desc">{template.description}</span> : null}
                                                    </button>
                                                );
                                            })}
                                            {latexTemplateChoices.length === 1 && (
                                                <div className="stsm-option-desc">
                                                    {latexTemplateText(lang, 'No template available yet. Import one from Library > LaTeX templates.', '还没有可用模板。可在「资料库 > Latex模板」中导入。', '尚無可用模板。可在「資料庫 > Latex 模板」中匯入。')}
                                                </div>
                                            )}
                                        </div>
                                    </div>
                                )}
                            </div>
                        )}
                        {newTaskMode !== 'remote_coding_dev' && !cloudCreateSelected && !(newTaskMode === '' && !!createSelectedExpert) && (
                        <div className="stsm-field-box">
                            <div className="stsm-field-row">
                                <span className="stsm-field-caption">
                                    <ProjectSearchIcon name="desktop" size={14} />
                                    {textForLang(lang, 'Working directory', '\u5de5\u4f5c\u76ee\u5f55', '\u5de5\u4f5c\u76ee\u9304')}
                                </span>
                                <button
                                    type="button"
                                    id="task-working-directory"
                                    onClick={() => { void selectWorkingDir(); }}
                                    disabled={creatingTask || selectingWorkingDir}
                                    aria-label={textForLang(lang, 'Choose working folder', '\u9009\u62e9\u5de5\u4f5c\u6587\u4ef6\u5939', '\u9078\u64c7\u5de5\u4f5c\u8cc7\u6599\u593e')}
                                    title={newTaskWorkingDir || textForLang(lang, 'Choose working folder', '\u9009\u62e9\u5de5\u4f5c\u6587\u4ef6\u5939', '\u9078\u64c7\u5de5\u4f5c\u8cc7\u6599\u593e')}
                                    style={{ maxWidth: '250px', minWidth: 0, display: 'inline-flex', alignItems: 'center', gap: '5px', border: '1px solid color-mix(in srgb, var(--theme-primary) 22%, transparent)', borderRadius: '6px', background: 'color-mix(in srgb, var(--theme-primary) 9%, transparent)', color: 'var(--theme-primary)', cursor: creatingTask || selectingWorkingDir ? 'default' : 'pointer', padding: '5px 8px', fontSize: '0.72rem', lineHeight: 1.2, opacity: creatingTask || selectingWorkingDir ? 0.58 : 1 }}
                                >
                                    <ProjectSearchIcon name="folder" size={14} />
                                    <span className="stsm-ellipsis">
                                        {newTaskWorkingDir || (selectingWorkingDir ? textForLang(lang, 'Choosing...', '\u9009\u62e9\u4e2d...', '\u9078\u64c7\u4e2d...') : textForLang(lang, 'Choose folder', '\u9009\u62e9\u6587\u4ef6\u5939', '\u9078\u64c7\u8cc7\u6599\u593e'))}
                                    </span>
                                </button>
                                {newTaskWorkingDir && !creatingTask && (
                                    <button
                                        type="button"
                                        onClick={() => setNewTaskWorkingDir('')}
                                        aria-label={textForLang(lang, 'Clear directory', '\u6e05\u9664\u76ee\u5f55', '\u6e05\u9664\u76ee\u9304')}
                                        title={textForLang(lang, 'Clear directory', '\u6e05\u9664\u76ee\u5f55', '\u6e05\u9664\u76ee\u9304')}
                                        className="stsm-clear-dir-btn"
                                    >×</button>
                                )}
                            </div>
                        </div>
                        )}
                        {cloudCreateSelected && (
                            <div data-testid="task-cloud-workspace-list" className="stsm-field-box stsm-field-box--gap8">
                                <div className="stsm-cloud-box-head">
                                    <span className="stsm-cloud-box-label">
                                        {textForLang(lang, 'Cloud workspaces', '云端工作区', '雲端工作區')}
                                        {cloudQuota > 0 ? ` (${cloudWorkspaces.length}/${cloudQuota})` : ''}
                                    </span>
                                    <button
                                        type="button"
                                        data-testid="task-cloud-workspace-create"
                                        disabled={creatingTask || cloudWorkspaceBusy || cloudQuotaReached}
                                        title={cloudQuotaReached
                                            ? textForLang(lang, 'Cloud workspace quota reached', '已达云端工作区配额', '已達雲端工作區配額')
                                            : textForLang(lang, 'New cloud workspace', '新建云端工作区', '新建雲端工作區')}
                                        onClick={() => { void createNewCloudWorkspace(); }}
                                        style={{ border: '1px solid color-mix(in srgb, var(--theme-primary) 28%, var(--theme-border))', borderRadius: '6px', background: 'color-mix(in srgb, var(--theme-primary) 9%, transparent)', color: 'var(--theme-primary)', cursor: creatingTask || cloudWorkspaceBusy || cloudQuotaReached ? 'default' : 'pointer', padding: '4px 8px', fontSize: '0.68rem', fontWeight: 700, opacity: creatingTask || cloudWorkspaceBusy || cloudQuotaReached ? 0.5 : 1 }}
                                    >
                                        {newCloudWorkspaceActionLabel(lang, cloudWorkspaceBusy)}
                                    </button>
                                </div>
                                {cloudWorkspaces.length === 0 && (
                                    <div className="stsm-cloud-empty">
                                        {textForLang(lang, 'No cloud workspace yet. Create one to continue.', '暂无云端工作区，请先新建。', '暫無雲端工作區，請先新建。')}
                                    </div>
                                )}
                                {cloudWorkspaces.map(row => {
                                    const selected = selectedCloudWorkspaceId === row.id;
                                    const lastUsed = formatCloudWorkspaceLastUsed(row.updated_at, lang);
                                    const sizeText = formatCloudWorkspaceBytes(Number(row.retained_bytes) || Number(row.used_bytes) || 0, lang);
                                    return (
                                        <button
                                            key={row.id}
                                            type="button"
                                            data-testid="task-cloud-workspace-row"
                                            data-workspace-id={row.id}
                                            disabled={creatingTask || cloudWorkspaceBusy}
                                            onClick={() => { setSelectedCloudWorkspaceId(row.id || ''); setCreateError(''); }}
                                            style={{ display: 'flex', flexDirection: 'column', gap: '4px', padding: '7px 8px', borderRadius: '7px', border: selected ? '1px solid color-mix(in srgb, var(--theme-primary) 58%, var(--theme-border))' : '1px solid var(--theme-border)', background: selected ? 'color-mix(in srgb, var(--theme-primary) 8%, var(--theme-surface))' : 'var(--theme-surface)', textAlign: 'left', cursor: creatingTask || cloudWorkspaceBusy ? 'default' : 'pointer', color: 'inherit' }}
                                        >
                                            <span className="stsm-cloud-row-name">{row.name || row.id}</span>
                                            <span className="stsm-cloud-row-meta">
                                                {[lastUsed, sizeText].filter(Boolean).join(' · ')}
                                            </span>
                                            {boundCloudWorkspaceIds.has(row.id || '') && (
                                                <span data-testid="task-cloud-workspace-bound" className="stsm-cloud-row-bound">
                                                    {textForLang(lang, 'Already has a task. Create & open makes a new workspace and a new panel.', '已有任务。「创建并打开」会再建一个工作区并打开新面板。', '已有任務。「建立並開啟」會再建一個工作區並開啟新面板。')}
                                                </span>
                                            )}
                                            <CloudWorkspaceLeaseNote row={row} lang={lang} />
                                        </button>
                                    );
                                })}
                            </div>
                        )}
                        {newTaskMode === 'remote_coding_dev' && (
                            <div data-testid="remote-coding-fields" className="stsm-field-box stsm-field-box--remote">
                                <div className="stsm-remote-title">
                                    {textForLang(lang, 'Remote SSH connection', '远程 SSH 连接', '遠端 SSH 連線')}
                                </div>
                                <div className="stsm-grid-host">
                                    <div>
                                        <label htmlFor="task-remote-host" className="stsm-label">{textForLang(lang, 'Host / domain', '主机 IP / 域名', '主機 IP / 網域')}</label>
                                        <input id="task-remote-host" value={remoteHost} onChange={e => setRemoteHost(e.target.value)} disabled={creatingTask} placeholder="192.168.1.10" autoComplete="off" className="stsm-remote-input" />
                                    </div>
                                    <div>
                                        <label htmlFor="task-remote-port" className="stsm-label">{textForLang(lang, 'Port', '端口', '連接埠')}</label>
                                        <input id="task-remote-port" value={remotePort} onChange={e => setRemotePort(e.target.value)} disabled={creatingTask} inputMode="numeric" placeholder="22" className="stsm-remote-input" />
                                    </div>
                                </div>
                                <div className="stsm-grid-2">
                                    <div>
                                        <label htmlFor="task-remote-user" className="stsm-label">{textForLang(lang, 'Username', '用户名', '使用者名稱')}</label>
                                        <input id="task-remote-user" value={remoteUser} onChange={e => setRemoteUser(e.target.value)} disabled={creatingTask} placeholder="root" autoComplete="username" className="stsm-remote-input" />
                                    </div>
                                    <div>
                                        <label htmlFor="task-remote-password" className="stsm-label">{textForLang(lang, 'Password', '密码', '密碼')}</label>
                                        <input id="task-remote-password" type="password" value={remotePassword} onChange={e => setRemotePassword(e.target.value)} disabled={creatingTask} autoComplete="current-password" className="stsm-remote-input" />
                                    </div>
                                </div>
                                <div>
                                    <label htmlFor="task-remote-workdir" className="stsm-label">{textForLang(lang, 'Remote work directory', '远程工作目录', '遠端工作目錄')}</label>
                                    <input id="task-remote-workdir" value={remoteWorkDir} onChange={e => setRemoteWorkDir(e.target.value)} disabled={creatingTask} placeholder="/home/user/project" className="stsm-remote-input" />
                                </div>
                                <div className="stsm-hint">
                                    {textForLang(lang, 'Password is remembered only on this device for reconnect; it is never saved to the task or uploaded. Source preview opens on the right like local coding.', '密码仅保存在本机用于断线重连，不会写入任务或上传。执行时右侧会像本地编程一样显示源码预览。', '密碼僅儲存在本機用於斷線重連，不會寫入任務或上傳。執行時右側會像本機程式開發一樣顯示原始碼預覽。')}
                                </div>
                            </div>
                        )}
                    </div>
                    {createError && (
                        <div role="alert" data-testid="create-task-error" className="stsm-alert stsm-alert--error stsm-alert--spaced">
                            {createError}
                        </div>
                    )}
                    <div className="modal-footer stsm-footer">
                        <div className="stsm-footer-actions">
                            <button type="button" className="btn-secondary stsm-footer-btn" onClick={closeCreateDialog} disabled={creatingTask}>
                                {textForLang(lang, 'Cancel', '取消', '取消')}
                            </button>
                            {cloudCreateSelected && boundCloudWorkspaceIds.has(selectedCloudWorkspaceId.trim()) ? (
                                <button
                                    type="button"
                                    className="btn-secondary stsm-footer-btn"
                                    data-testid="task-cloud-open-existing"
                                    disabled={creatingTask || cloudWorkspaceBusy}
                                    onClick={() => { void submitCreateTask({ resumeExisting: true }); }}
                                >
                                    {textForLang(lang, 'Open existing', '打开现有任务', '打開現有任務')}
                                </button>
                            ) : null}
                            <button
                                type="submit"
                                className="btn-primary stsm-footer-btn"
                                disabled={
                                    creatingTask
                                    || cloudWorkspaceBusy
                                    || (newTaskMode === 'remote_coding_dev' && (!remoteHost.trim() || !remoteUser.trim() || !remotePassword || !remoteWorkDir.trim()))
                                    || (cloudCreateSelected && !selectedCloudWorkspaceId.trim())
                                    || (cloudCreateSelected && boundCloudWorkspaceIds.has(selectedCloudWorkspaceId.trim()) && cloudQuotaReached)
                                }
                            >
                                {newTaskMode === '' && !cloudCreateSelected && createSelectedExpert
                                    ? textForLang(lang, 'Continue', '继续', '繼續')
                                    : textForLang(lang, 'Create & open', '创建并打开', '建立並開啟')}
                            </button>
                        </div>
                    </div>
                </form>
            </div>,
            document.body,
        )}

        {taskContextMenu && (() => {
            const menu = taskContextMenu;
            if (!menu) return null;
            const items = buildTaskContextMenuItems({
                lang,
                menu,
                setRenamingTaskPath,
                setRenameValue,
                setTaskContextMenu,
                onNewTaskFromTask: newTaskFromTask,
                onDuplicateTask: duplicateTask,
                remotePermission: remote.selected ? (remote.selected.permission === 'operate' ? 'operate' : 'view') : undefined,
                markRenameScope: (remote) => { renameRemoteRef.current = remote; },
                prepareRename: (menu) => {
                    renameSessionRef.current += 1;
                    setRenameAnchor(menu.listAnchor || null);
                },
                pinTask: async (projectPath, pinned) => {
                    const gate = remoteRef.current;
                    if (gate.selected) {
                        if (gate.operate) await gate.pinTask(projectPath, pinned);
                        return;
                    }
                    await pinTask(projectPath, pinned);
                    const key = menu.orderKey || taskOrderKey({
                        project_path: menu.projectPath,
                        name: menu.name,
                        tags: menu.tags,
                        working_dir: menu.workingDir,
                    });
                    const scope = workdirGroupIdByTaskKey.get(key) || '';
                    const parsed = /^(session|coding|archive):(.*)$/.exec(scope);
                    if (parsed) {
                        placePinnedTaskInsideFolder(key, pinned, directoryTaskKeys(parsed[1] as TaskListFolderKind, parsed[2]));
                        return;
                    }
                    placePinnedTaskOrder(key, pinned);
                },
                confirmRemoveTask,
                refreshTasks,
                openEditRemoteDialog,
                browseCloudWorkspace,
                allowCloudWorkspaceBrowse: showCloudWorkspaceManagement || showCloudWorkspaceCreation,
                onShareCloudWorkspace: (workspaceId, name) => {
                    setShareTask({ name, workspaceId });
                },
                onTransferTask: openTaskTransfer,
                allowCloudAgentTransfer: cloudAgentsEnabled,
                onArchiveTask: setTaskArchived,
            });
            if (items.length === 0) return null;
            return <>
            <div
                className="stsm-menu-scrim"
                onClick={() => setTaskContextMenu(null)}
                onContextMenu={event => { event.preventDefault(); setTaskContextMenu(null); }}
            />
            <div
                data-testid="task-context-menu"
                role="menu"
                onContextMenu={event => event.preventDefault()}
                style={{ position: 'fixed', ...contextMenuPosition(menu.x, menu.y, items.length), zIndex: Z.overlay, background: 'var(--theme-page-bg)', border: '1px solid var(--theme-border)', borderRadius: '6px', boxShadow: '0 4px 12px rgba(0,0,0,0.18)', padding: '4px 0', minWidth: '168px', userSelect: 'none' }}
            >
                {items.map(item => (
                    <div
                        key={item.label}
                        data-testid={item.testId}
                        data-disabled={item.disabled ? 'true' : undefined}
                        role="menuitem"
                        aria-disabled={item.disabled || undefined}
                        title={item.title}
                        onMouseDown={event => {
                            // Rename mounts an inline field after this menu unmounts.
                            // A focus move on mousedown blurs that field in the same
                            // turn, and an unchanged name looks like a dead click.
                            event.preventDefault();
                        }}
                        onClick={() => {
                            if (item.disabled) return;
                            void item.action();
                        }}
                        style={{
                            display: 'flex',
                            alignItems: 'center',
                            gap: '8px',
                            padding: '7px 12px',
                            cursor: item.disabled ? 'not-allowed' : 'pointer',
                            fontSize: '0.78rem',
                            color: item.disabled
                                ? 'var(--theme-text-muted)'
                                : item.danger
                                    ? 'var(--theme-danger, #dc1f25)'
                                    : 'var(--theme-text-primary)',
                            opacity: item.disabled ? 0.55 : 1,
                        }}
                        onMouseEnter={e => {
                            if (item.disabled) return;
                            e.currentTarget.style.background = item.danger
                                ? 'color-mix(in srgb, var(--theme-danger, #dc1f25) 10%, transparent)'
                                : 'color-mix(in srgb, var(--theme-text-primary) 8%, transparent)';
                        }}
                        onMouseLeave={e => { e.currentTarget.style.background = 'transparent'; }}
                    >
                        <span className="stsm-menu-icon" data-danger={item.danger ? 'true' : undefined} aria-hidden="true"><TaskContextMenuIcon name={item.icon} /></span>
                        <span>{item.label}</span>
                    </div>
                ))}
            </div>
            </>;
        })()}

        {cloudContextMenu && (() => {
            const menu = cloudContextMenu;
            const items = buildCloudContextMenuItems(menu.item);
            if (items.length === 0) return null;
            return <>
            <div
                className="stsm-menu-scrim"
                onClick={() => setCloudContextMenu(null)}
                onContextMenu={event => { event.preventDefault(); setCloudContextMenu(null); }}
            />
            <div
                data-testid="cloud-agent-context-menu"
                role="menu"
                onContextMenu={event => event.preventDefault()}
                style={{ position: 'fixed', ...contextMenuPosition(menu.x, menu.y, items.length), zIndex: Z.overlay, background: 'var(--theme-page-bg)', border: '1px solid var(--theme-border)', borderRadius: '6px', boxShadow: '0 4px 12px rgba(0,0,0,0.18)', padding: '4px 0', minWidth: '168px', userSelect: 'none' }}
            >
                {items.map(item => (
                    <div
                        key={item.testId || item.label}
                        data-testid={item.testId}
                        data-disabled={item.disabled ? 'true' : undefined}
                        role="menuitem"
                        aria-disabled={item.disabled || undefined}
                        title={item.title}
                        onMouseDown={event => event.preventDefault()}
                        onClick={() => {
                            if (item.disabled) return;
                            void item.action();
                        }}
                        style={{
                            display: 'flex',
                            alignItems: 'center',
                            gap: '8px',
                            padding: '7px 12px',
                            cursor: item.disabled ? 'not-allowed' : 'pointer',
                            fontSize: '0.78rem',
                            color: item.disabled
                                ? 'var(--theme-text-muted)'
                                : item.danger
                                    ? 'var(--theme-danger, #dc1f25)'
                                    : 'var(--theme-text-primary)',
                            opacity: item.disabled ? 0.55 : 1,
                        }}
                        onMouseEnter={e => {
                            if (item.disabled) return;
                            e.currentTarget.style.background = item.danger
                                ? 'color-mix(in srgb, var(--theme-danger, #dc1f25) 10%, transparent)'
                                : 'color-mix(in srgb, var(--theme-text-primary) 8%, transparent)';
                        }}
                        onMouseLeave={e => { e.currentTarget.style.background = 'transparent'; }}
                    >
                        <span className="stsm-menu-icon" data-danger={item.danger ? 'true' : undefined} aria-hidden="true"><TaskContextMenuIcon name={item.icon} /></span>
                        <span>{item.label}</span>
                    </div>
                ))}
            </div>
            </>;
        })()}

        {workdirContextMenu && (() => {
            const menu = workdirContextMenu;
            const items: TaskContextMenuItem[] = remote.selected
                ? (remote.operate ? [{
                    label: textForLang(lang, 'New task', '新建任务', '新建任務'),
                    icon: 'new',
                    testId: 'task-workdir-context-new-task',
                    title: textForLang(lang, 'Create a task on that computer', '在对方电脑上新建任务', '在對方電腦上新建任務'),
                    action: () => newTaskFromWorkdirFolder(menu),
                }] : [])
                : [
                {
                    label: textForLang(lang, 'New task', '新建任务', '新建任務'),
                    icon: 'new',
                    testId: 'task-workdir-context-new-task',
                    title: textForLang(lang, 'Create a task in this folder with the same session type', '用该文件夹的目录，按其中任务的会话类型新建任务', '用該資料夾的目錄，按其中任務的會話類型新建任務'),
                    action: () => newTaskFromWorkdirFolder(menu),
                },
                {
                    label: menu.pinned
                        ? textForLang(lang, 'Unpin', '取消置顶', '取消置頂')
                        : textForLang(lang, 'Pin', '置顶', '置頂'),
                    icon: 'pin',
                    testId: 'task-workdir-context-pin',
                    title: menu.label,
                    action: () => pinWorkdirFolder(menu.kind, menu.directoryKey),
                },
            ];
            if (items.length === 0) return null;
            return <>
            <div
                className="stsm-menu-scrim"
                onClick={() => setWorkdirContextMenu(null)}
                onContextMenu={event => { event.preventDefault(); setWorkdirContextMenu(null); }}
            />
            <div
                data-testid="task-workdir-context-menu"
                role="menu"
                onContextMenu={event => event.preventDefault()}
                style={{ position: 'fixed', ...contextMenuPosition(menu.x, menu.y, items.length), zIndex: Z.overlay, background: 'var(--theme-page-bg)', border: '1px solid var(--theme-border)', borderRadius: '6px', boxShadow: '0 4px 12px rgba(0,0,0,0.18)', padding: '4px 0', minWidth: '168px', userSelect: 'none' }}
            >
                {items.map(item => (
                    <div
                        key={item.testId || item.label}
                        data-testid={item.testId}
                        role="menuitem"
                        title={item.title}
                        onClick={() => { void item.action(); }}
                        style={{ display: 'flex', alignItems: 'center', gap: '8px', padding: '7px 12px', cursor: 'pointer', fontSize: '0.78rem', color: 'var(--theme-text-primary)' }}
                        onMouseEnter={e => { e.currentTarget.style.background = 'color-mix(in srgb, var(--theme-text-primary) 8%, transparent)'; }}
                        onMouseLeave={e => { e.currentTarget.style.background = 'transparent'; }}
                    >
                        <span className="stsm-menu-icon" aria-hidden="true"><TaskContextMenuIcon name={item.icon} /></span>
                        <span>{item.label}</span>
                    </div>
                ))}
            </div>
            </>;
        })()}

        {editRemoteOpen && createPortal(
            <div
                className="modal-backdrop"
                data-testid="edit-remote-ssh-dialog"
                data-ai-theme={getPortalThemeMode(themeMode)}
                data-ai-dark-scheme={getPortalDarkScheme()}
                data-ai-light-scheme={getPortalLightScheme()}
                style={{ zIndex: TASK_CREATE_DIALOG_Z_INDEX }}
                onMouseDown={e => { editBackdropMouseDownRef.current = e.target === e.currentTarget; }}
                onClick={e => { if (e.target === e.currentTarget && editBackdropMouseDownRef.current) closeEditRemoteDialog(); editBackdropMouseDownRef.current = false; }}
            >
                <form
                    className="modal-content stsm-dialog stsm-dialog--edit"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="edit-remote-ssh-title"
                    onClick={e => e.stopPropagation()}
                    onKeyDown={e => { if (e.key === 'Escape') closeEditRemoteDialog(); }}
                    onSubmit={e => { e.preventDefault(); void submitEditRemote(); }}
                >
                    <div className="modal-header">
                        <h3 id="edit-remote-ssh-title" className="stsm-dialog-title">
                            {textForLang(lang, 'Edit remote SSH', '编辑远程 SSH', '編輯遠端 SSH')}
                        </h3>
                        <button type="button" className="btn-close" onClick={closeEditRemoteDialog} disabled={editSaving || editTesting}>×</button>
                    </div>
                    <div className="modal-body stsm-form-body stsm-form-body--edit">
                        <div className="stsm-dialog-subtext">
                            {editRemoteName || editRemotePath}
                        </div>
                        <div data-testid="edit-remote-coding-fields" className="stsm-field-box stsm-field-box--remote">
                            <div className="stsm-grid-host">
                                <div>
                                    <label htmlFor="edit-remote-host" className="stsm-label">{textForLang(lang, 'Host / domain', '主机 IP / 域名', '主機 IP / 網域')}</label>
                                    <input id="edit-remote-host" data-testid="edit-remote-host" value={editHost} onChange={e => setEditHost(e.target.value)} disabled={editSaving || editTesting} placeholder="192.168.1.10" autoComplete="off" autoFocus className="stsm-remote-input" />
                                </div>
                                <div>
                                    <label htmlFor="edit-remote-port" className="stsm-label">{textForLang(lang, 'Port', '端口', '連接埠')}</label>
                                    <input id="edit-remote-port" data-testid="edit-remote-port" value={editPort} onChange={e => setEditPort(e.target.value)} disabled={editSaving || editTesting} inputMode="numeric" placeholder="22" className="stsm-remote-input" />
                                </div>
                            </div>
                            <div className="stsm-grid-2">
                                <div>
                                    <label htmlFor="edit-remote-user" className="stsm-label">{textForLang(lang, 'Username', '用户名', '使用者名稱')}</label>
                                    <input id="edit-remote-user" data-testid="edit-remote-user" value={editUser} onChange={e => setEditUser(e.target.value)} disabled={editSaving || editTesting} placeholder="root" autoComplete="username" className="stsm-remote-input" />
                                </div>
                                <div>
                                    <label htmlFor="edit-remote-password" className="stsm-label">{textForLang(lang, 'Password', '密码', '密碼')}</label>
                                    <input id="edit-remote-password" data-testid="edit-remote-password" type="password" value={editPassword} onChange={e => setEditPassword(e.target.value)} disabled={editSaving || editTesting} autoComplete="off" placeholder={textForLang(lang, 'Not saved', '不落盘', '不落盤')} className="stsm-remote-input" />
                                </div>
                            </div>
                            <div>
                                <label htmlFor="edit-remote-workdir" className="stsm-label">{textForLang(lang, 'Remote work directory', '远程工作目录', '遠端工作目錄')}</label>
                                <input id="edit-remote-workdir" data-testid="edit-remote-workdir" value={editWorkDir} onChange={e => setEditWorkDir(e.target.value)} disabled={editSaving || editTesting} placeholder="/home/user/project" className="stsm-remote-input" />
                            </div>
                            <div className="stsm-hint">
                                {textForLang(lang, 'Host / user / port / workdir are saved on the task. Password is only used for Test / reconnect and is never stored.', '主机、用户、端口、工作目录会保存到任务；密码仅用于测试/重连，永不落盘。', '主機、使用者、連接埠、工作目錄會儲存到任務；密碼僅用於測試/重連，永不落盤。')}
                            </div>
                        </div>
                        {editError && (
                            <div role="alert" data-testid="edit-remote-error" className="stsm-alert stsm-alert--error">
                                {editError}
                            </div>
                        )}
                        {editInfo && !editError && (
                            <div role="status" data-testid="edit-remote-info" className="stsm-alert stsm-alert--success">
                                {editInfo}
                            </div>
                        )}
                    </div>
                    <div className="modal-footer stsm-footer">
                        <button
                            type="button"
                            data-testid="edit-remote-test-ssh"
                            className="btn-secondary stsm-footer-btn"
                            disabled={editSaving || editTesting || !editHost.trim() || !editUser.trim() || !editPassword || !editWorkDir.trim()}
                            onClick={() => { void testEditRemoteSSH(); }}
                        >
                            {editTesting
                                ? textForLang(lang, 'Testing…', '测试中…', '測試中…')
                                : textForLang(lang, 'Test SSH', '测试连接', '測試連線')}
                        </button>
                        <div className="stsm-footer-actions">
                            <button type="button" className="btn-secondary stsm-footer-btn" onClick={closeEditRemoteDialog} disabled={editSaving || editTesting}>
                                {textForLang(lang, 'Close', '关闭', '關閉')}
                            </button>
                            <button
                                type="submit"
                                data-testid="edit-remote-save"
                                className="btn-primary stsm-footer-btn"
                                disabled={editSaving || editTesting || !editHost.trim() || !editUser.trim() || !editWorkDir.trim()}
                            >
                                {editSaving
                                    ? textForLang(lang, 'Saving…', '保存中…', '儲存中…')
                                    : textForLang(lang, 'Save', '保存', '儲存')}
                            </button>
                        </div>
                    </div>
                </form>
            </div>,
            document.body,
        )}
    </div>
    );
};
