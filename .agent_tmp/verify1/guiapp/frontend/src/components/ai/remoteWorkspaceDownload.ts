import { localizeText } from '../../i18n';
import { DownloadCloudAgentWorkspace } from '../../../wailsjs/go/main/App';
import type { RemoteAssistantSession } from '../layout/remoteAssistantSession';

const CLOUD_AGENT_PROJECT_PREFIX = 'cloud-agent:';
const ARCHIVE_NAME_RUNE_CAP = 80;

// One pack per instance. The file tree unmounts when a file tab is opened,
// and the task-list dialog can be up at the same time. A second click joins
// the pack already running instead of opening another save dialog.
const workspaceDownloads = new Map<string, Promise<string>>();

// Preview panes and the task list both address an instance as "cloud-agent:<id>".
export function cloudAgentInstanceIdFromProjectPath(projectPath: string | null | undefined): string {
    const raw = String(projectPath || '').trim();
    if (!raw.startsWith(CLOUD_AGENT_PROJECT_PREFIX)) return '';
    return raw.slice(CLOUD_AGENT_PROJECT_PREFIX.length).trim();
}

const ARCHIVE_SUFFIX = '.tar.gz';

// The binding appends ".tar.gz" itself. Strip that suffix before the rune cap
// so a task titled "notes.tar.gz" is saved as notes.tar.gz, and the cap counts
// the stem rather than a suffix that will be added again.
export function cloudAgentArchiveDisplayName(name: string): string {
    let trimmed = name.trim();
    while (trimmed.toLowerCase().endsWith(ARCHIVE_SUFFIX)) {
        trimmed = trimmed.slice(0, -ARCHIVE_SUFFIX.length).trim();
    }
    const runes = Array.from(trimmed);
    if (runes.length <= ARCHIVE_NAME_RUNE_CAP) return trimmed;
    return runes.slice(0, ARCHIVE_NAME_RUNE_CAP).join('').trim();
}

export function cloudAgentWorkspaceDownloadPending(projectPath: string | null | undefined): Promise<string> | null {
    const instanceId = cloudAgentInstanceIdFromProjectPath(projectPath);
    if (!instanceId) return null;
    return workspaceDownloads.get(instanceId) || null;
}

export function __resetCloudAgentWorkspaceDownloadsForTests(): void {
    workspaceDownloads.clear();
}

// Packs the instance jail (the whole cloud working directory) as one .tar.gz
// and opens the save dialog. An empty string means the user cancelled.
// A blank displayName keeps the server's "workspace" file name.
export function downloadCloudAgentProjectWorkspace(projectPath: string, displayName = ''): Promise<string> {
    const instanceId = cloudAgentInstanceIdFromProjectPath(projectPath);
    if (!instanceId) return Promise.reject(new Error('缺少云端任务'));
    const existing = workspaceDownloads.get(instanceId);
    if (existing) return existing;
    let started: Promise<unknown>;
    try {
        started = Promise.resolve(DownloadCloudAgentWorkspace(instanceId, cloudAgentArchiveDisplayName(displayName)));
    } catch (error) {
        return Promise.reject(error);
    }
    const run = started
        .then((dest) => String(dest || ''))
        .finally(() => {
            if (workspaceDownloads.get(instanceId) === run) workspaceDownloads.delete(instanceId);
        });
    workspaceDownloads.set(instanceId, run);
    return run;
}

// The card-head 导出 packs the whole cloud workspace into one .tar.gz —
// the same srv call the task list's 打包下载 context entry runs. The
// session's projectPath carries the instance id as "cloud-agent:<id>".
export async function downloadRemoteWorkspace(chat: RemoteAssistantSession | null, lang: string): Promise<string> {
    if (!chat || !chat.cloud) return '';
    const instanceId = cloudAgentInstanceIdFromProjectPath(chat.projectPath);
    if (!instanceId) throw new Error(localizeText(lang, 'Missing cloud task', '缺少云端任务'));
    return downloadCloudAgentProjectWorkspace(chat.projectPath, chat.taskName || instanceId);
}
