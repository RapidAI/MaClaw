import { Fragment, useCallback, useDeferredValue, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { BrowserOpenURL, EventsOn } from '../../../wailsjs/runtime';
import { useDialog } from '../CustomDialog';
import type { CodingTaskLaunch as SharedCodingTaskLaunch } from '../ai/codingTaskLaunch';
import { GitRepoCreatePanel, type GitRepoCreated } from '../layout/GitRepoCreatePanel';
import { toolsBackHintLabel, toolsBackLabel } from '../../i18n/utilitiesLabels';
import { startVisibleInterval } from '../../utils/visibleInterval';
import './VirtualRepositoryWorkspace.css';
import { tailText } from '../../i18n/mnTail'
import { normalizeLang } from '../../i18n/langSelect'

const vrepoDateTimeFormatter = new Intl.DateTimeFormat(undefined, {
	year: 'numeric',
	month: 'numeric',
	day: 'numeric',
	hour: 'numeric',
	minute: '2-digit',
	second: '2-digit',
});

const formatVRepoDateTime = (raw: string): string => {
	const d = new Date(raw);
	return Number.isNaN(d.getTime()) ? String(d) : vrepoDateTimeFormatter.format(d);
};

type RepoKind = 'git' | 'svn' | 'local';

type Binding = {
    kind: RepoKind;
    relative_path: string;
	description?: string;
    remote_url?: string;
	ref_type?: 'branch' | 'tag';
	ref_name?: string;
    enabled: boolean;
};

type VRepoNode = {
    id: string;
    parent_id?: string;
    name: string;
    order: number;
    repository?: Binding;
};

type VRepo = {
    version: number;
    id?: string;
    name: string;
    root_path: string;
    nodes: VRepoNode[];
	updated_at?: string;
	remote?: { host: string; port?: number; user: string };
	available?: boolean;
	unbound?: boolean;
	root_repair?: boolean;
	error_code?: string;
	error?: string;
};

type RootMigrationPreview = {
    repository_id: string;
    source_root: string;
    destination_root: string;
    remote: boolean;
    source_file_count: number;
    source_size_bytes: number;
    destination_file_count: number;
    destination_size_bytes: number;
    destination_exists: boolean;
    destination_has_manifest: boolean;
    can_migrate: boolean;
    reason?: string;
};

const isRootMigrationPreview = (value: unknown): value is RootMigrationPreview => {
	if (!value || typeof value !== 'object') return false;
	const preview = value as Record<string, unknown>;
	return typeof preview.repository_id === 'string' && typeof preview.source_root === 'string' && typeof preview.destination_root === 'string'
		&& typeof preview.remote === 'boolean' && typeof preview.source_file_count === 'number' && Number.isFinite(preview.source_file_count)
		&& typeof preview.source_size_bytes === 'number' && Number.isFinite(preview.source_size_bytes)
		&& typeof preview.destination_file_count === 'number' && Number.isFinite(preview.destination_file_count)
		&& typeof preview.destination_size_bytes === 'number' && Number.isFinite(preview.destination_size_bytes)
		&& typeof preview.destination_exists === 'boolean' && typeof preview.destination_has_manifest === 'boolean'
		&& typeof preview.can_migrate === 'boolean' && (preview.reason == null || typeof preview.reason === 'string');
};

const parseRootMigrationPreview = (raw: unknown, label: string): RootMigrationPreview => {
	const preview = parseRequiredJSON<unknown>(raw, label);
	if (!isRootMigrationPreview(preview)) throw new Error(`${label} returned invalid migration details`);
	return preview;
};

type NodeStatus = {
    node_id: string;
    kind: RepoKind;
    path?: string;
    exists: boolean;
    is_repository: boolean;
    branch?: string;
    remote_url?: string;
    status?: string;
    clean: boolean;
    error_code?: string;
    error?: string;
};

type ChangeFile = {
	path: string;
	original_path?: string;
	index_status: string;
	worktree_status: string;
};

type ChangeCommit = {
	hash: string;
	short_hash: string;
	parents: string[];
	author: string;
	date: string;
	subject: string;
	decorations?: string;
};

type RepositoryChanges = {
	node_id: string;
	branch?: string;
	head?: string;
	files: ChangeFile[];
	files_truncated?: boolean;
	commits: ChangeCommit[];
	diff?: string;
};

type ClientStatus = {
    kind: string;
    available: boolean;
    executable?: string;
    version?: string;
    source?: string;
    error?: string;
};

type VCSClientAction = 'git-search' | 'git-select' | 'git-reset' | 'svn-search' | 'svn-select' | 'svn-reset' | '';
type VCSClientKind = 'git' | 'svn';

type Credential = {
    id: string;
    name: string;
    kind: 'git' | 'svn';
    username: string;
    scope?: string;
    // provider tags the credential with its git platform ("github"/"gitlab")
    // so the repo-creation flows can offer it; empty keeps the legacy
    // provider-agnostic credential. origin pins a gitlab credential to its
    // self-hosted site root.
    provider?: string;
    origin?: string;
};

type AccountCredential = {
    id: string;
    provider: string;
    login?: string;
    display_name?: string;
    origin?: string;
    host?: string;
    connected: boolean;
    usable: boolean;
    reason?: string;
};

const parseAccountCredentials = (raw: unknown): AccountCredential[] => {
    if (raw == null || (typeof raw === 'string' && !raw.trim())) return [];
    try {
        const parsed = typeof raw === 'string' ? JSON.parse(raw) : raw;
        if (!Array.isArray(parsed)) return [];
        return parsed.filter((item): item is AccountCredential => Boolean(
            item && typeof item === 'object'
            && typeof (item as Record<string, unknown>).id === 'string'
            && typeof (item as Record<string, unknown>).provider === 'string'
            && typeof (item as Record<string, unknown>).connected === 'boolean'
            && typeof (item as Record<string, unknown>).usable === 'boolean',
        ));
    } catch {
        return [];
    }
};

const isHTTPSRemoteURL = (remoteURL: string): boolean => /^https?:\/\//i.test(String(remoteURL || '').trim());

const extractHTTPSRemoteHost = (remoteURL: string): string => {
    const raw = String(remoteURL || '').trim();
    if (!isHTTPSRemoteURL(raw)) return '';
    try {
        return new URL(raw).hostname.toLowerCase();
    } catch {
        return '';
    }
};

const inferAccountCredentialForRemote = (remoteURL: string, accounts: AccountCredential[]): string => {
    const host = extractHTTPSRemoteHost(remoteURL);
    if (!host) return '';
    const matched = accounts.find((account) => account.usable && account.host && account.host.toLowerCase() === host);
    return matched ? matched.id : '';
};

type VirtualRepositoryEnvVar = {
    name: string;
    path: string;
    description?: string;
};

const ENV_VAR_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
const ENV_VAR_PRESETS = ['CMAKE_INSTALL_PREFIX', 'CMAKE_PREFIX_PATH', 'VCPKG_ROOT', 'PKG_CONFIG_PATH'] as const;
const BLOCKED_ENV_VAR_NAMES = new Set([
	'PATH', 'PATHEXT', 'HOME', 'USERPROFILE', 'HOMEDRIVE', 'HOMEPATH',
	'SYSTEMROOT', 'WINDIR', 'COMSPEC', 'TEMP', 'TMP', 'TMPDIR',
	'LD_PRELOAD', 'DYLD_INSERT_LIBRARIES', 'IFS', 'SHELL', 'SSH_AUTH_SOCK', 'GIT_SSH_COMMAND',
]);

const isVirtualRepositoryEnvVar = (value: unknown): value is VirtualRepositoryEnvVar => {
    if (!value || typeof value !== 'object') return false;
    const item = value as Record<string, unknown>;
    return typeof item.name === 'string' && typeof item.path === 'string'
        && (item.description == null || typeof item.description === 'string');
};

const isCredential = (value: unknown): value is Credential => {
	if (!value || typeof value !== 'object') return false;
	const credential = value as Record<string, unknown>;
	return typeof credential.id === 'string' && credential.id.trim().length > 0
		&& typeof credential.name === 'string' && credential.name.trim().length > 0
		&& (credential.kind === 'git' || credential.kind === 'svn')
		&& typeof credential.username === 'string' && credential.username.trim().length > 0
		&& (credential.scope == null || typeof credential.scope === 'string')
		&& (credential.provider == null || typeof credential.provider === 'string')
		&& (credential.origin == null || typeof credential.origin === 'string');
};

const parseCredentials = (raw: unknown, label: string): Credential[] => {
	const value = parseRequiredJSON<unknown>(raw, label);
	if (!Array.isArray(value) || value.some((credential) => !isCredential(credential))) {
		throw new Error(`${label} returned invalid credentials`);
	}
	const ids = new Set<string>();
	if (value.some((credential) => {
		if (ids.has(credential.id)) return true;
		ids.add(credential.id);
		return false;
	})) throw new Error(`${label} returned duplicate credential ids`);
	return value;
};

const isNodeStatus = (value: unknown): value is NodeStatus => {
	if (!value || typeof value !== 'object') return false;
	const status = value as Record<string, unknown>;
	return typeof status.node_id === 'string' && status.node_id.trim().length > 0
		&& (status.kind === 'git' || status.kind === 'svn' || status.kind === 'local')
		&& typeof status.exists === 'boolean'
		&& typeof status.is_repository === 'boolean'
		&& typeof status.clean === 'boolean'
		&& ['path', 'branch', 'remote_url', 'status', 'error_code', 'error'].every((key) => status[key] == null || typeof status[key] === 'string');
};

const parseNodeStatuses = (raw: unknown, label: string): NodeStatus[] => {
	const value = parseRequiredJSON<unknown>(raw, label);
	if (!Array.isArray(value) || value.some((status) => !isNodeStatus(status))) {
		throw new Error(`${label} returned invalid statuses`);
	}
	const nodeIDs = new Set<string>();
	if (value.some((status) => {
		if (nodeIDs.has(status.node_id)) return true;
		nodeIDs.add(status.node_id);
		return false;
	})) throw new Error(`${label} returned duplicate node statuses`);
	return value;
};

const isRepositoryChanges = (value: unknown): value is RepositoryChanges => {
	if (!value || typeof value !== 'object') return false;
	const changes = value as Record<string, unknown>;
	return typeof changes.node_id === 'string'
		&& (changes.branch == null || typeof changes.branch === 'string')
		&& (changes.head == null || typeof changes.head === 'string')
		&& (changes.files_truncated == null || typeof changes.files_truncated === 'boolean')
		&& (changes.diff == null || typeof changes.diff === 'string')
		&& Array.isArray(changes.files) && changes.files.every((file) => file && typeof file === 'object'
			&& typeof file.path === 'string' && typeof file.index_status === 'string' && typeof file.worktree_status === 'string'
			&& (file.original_path == null || typeof file.original_path === 'string'))
		&& Array.isArray(changes.commits) && changes.commits.every((commit) => commit && typeof commit === 'object'
			&& typeof commit.hash === 'string' && typeof commit.short_hash === 'string' && Array.isArray(commit.parents)
			&& commit.parents.every((parent: unknown) => typeof parent === 'string')
			&& typeof commit.author === 'string' && typeof commit.date === 'string' && typeof commit.subject === 'string'
			&& (commit.decorations == null || typeof commit.decorations === 'string'));
};

const parseRepositoryChanges = (raw: unknown, label: string): RepositoryChanges => {
	const value = parseRequiredJSON<unknown>(raw, label);
	if (!isRepositoryChanges(value)) throw new Error(`${label} returned invalid change details`);
	return value;
};

const statusNeedsAttention = (status: NodeStatus) => Boolean(status.error_code || status.error);

// One machine/root pair through which a repository is reachable. Mirrors the
// backend VirtualRepositoryMapping (local mappings are device-private; remote
// SSH mappings arrive through Hub sync).
type MachineMapping = {
    id: string;
    label: string;
    kind: 'local' | 'remote_ssh';
    root_path: string;
    host?: string;
    port?: number;
    user?: string;
    is_default?: boolean;
    last_status?: string;
    last_error?: string;
    last_checked_at?: string;
    env_vars?: VirtualRepositoryEnvVar[];
};

const isMachineMapping = (value: unknown): value is MachineMapping => {
    if (!value || typeof value !== 'object') return false;
    const mapping = value as Record<string, unknown>;
    return typeof mapping.id === 'string' && mapping.id.trim().length > 0
        && typeof mapping.label === 'string'
        && (mapping.kind === 'local' || mapping.kind === 'remote_ssh')
        && typeof mapping.root_path === 'string'
        && (mapping.host == null || typeof mapping.host === 'string')
        && (mapping.port == null || typeof mapping.port === 'number')
        && (mapping.user == null || typeof mapping.user === 'string')
        && (mapping.is_default == null || typeof mapping.is_default === 'boolean')
        && (mapping.last_status == null || typeof mapping.last_status === 'string')
        && (mapping.last_error == null || typeof mapping.last_error === 'string')
        && (mapping.last_checked_at == null || typeof mapping.last_checked_at === 'string')
        && (mapping.env_vars == null || (Array.isArray(mapping.env_vars) && mapping.env_vars.every(isVirtualRepositoryEnvVar)));
};

const parseMachineMappings = (raw: unknown, label: string): MachineMapping[] => {
    const value = parseRequiredJSON<unknown>(raw, label);
    if (!Array.isArray(value) || value.some((mapping) => !isMachineMapping(mapping))) {
        throw new Error(`${label} returned invalid machine mappings`);
    }
    const ids = new Set<string>();
    if (value.some((mapping) => {
        if (ids.has(mapping.id)) return true;
        ids.add(mapping.id);
        return false;
    })) throw new Error(`${label} returned duplicate machine mappings`);
    return value;
};

const machineMappingDisplayPath = (mapping: MachineMapping) => {
    if (mapping.kind !== 'remote_ssh') return mapping.root_path;
    const user = mapping.user || '';
    const host = mapping.host || '';
    const authority = user && host ? `${user}@${host}` : host || user;
    return authority ? `${authority}:${mapping.root_path}` : mapping.root_path;
};

const localMappingRootPath = (mapping?: MachineMapping) => mapping?.kind === 'local' ? String(mapping.root_path || '').trim() : '';
const mappingStartsRemoteCoding = (mapping?: MachineMapping) => mapping?.kind === 'remote_ssh';

const mappingKindIcon = (kind: MachineMapping['kind']) => {
    if (kind === 'remote_ssh') return <svg viewBox="0 0 16 16" aria-hidden><path d="M4 11.5a3 3 0 0 1-.4-6 4 4 0 0 1 7.7-1.2 2.8 2.8 0 0 1 .7 5.5H4z" /></svg>;
    return <svg viewBox="0 0 16 16" aria-hidden><path d="M2.5 3.5h11v7h-11zM6 12.5h4M8 10.5v2" /></svg>;
};

type CodingTaskLaunch = {
    project_path: SharedCodingTaskLaunch['projectPath'];
    task_title: SharedCodingTaskLaunch['taskTitle'];
    agent_mode: NonNullable<SharedCodingTaskLaunch['agentMode']>;
    remote_host?: SharedCodingTaskLaunch['remoteHost'];
};

// Shared context-menu model for the repository list and the virtual directory
// tree. Items are plain data so each surface can build its own entries while
// one renderer owns dismissal, focus, and keyboard navigation.
type VRepoMenuItem = {
	id: string;
	label: string;
	title: string;
	icon?: string;
	danger?: boolean;
	disabled?: boolean;
	className?: string;
	separatorBefore?: boolean;
	onSelect: () => void;
};

type VRepoMenuState = {
	key: string;
	heading: string;
	name: string;
	items: VRepoMenuItem[];
	x: number;
	y: number;
	restore?: () => void;
};

const vrepoMenuWidth = 248;
// 16x16 stroke icons keyed by name; paths stay minimal so menus read at 15px.
const vrepoMenuIconPaths: Record<string, string> = {
	trash: 'M3 4.5h10M6.25 2.5h3.5M5 4.5l.6 8h4.8l.6-8M6.75 7v3M9.25 7v3',
	'folder-plus': 'M2.5 4h4l1.2 1.5h5.8v7H2.5zM2.5 6h11M8 8v4M6 10h4',
	plus: 'M8 3.5v9M3.5 8h9',
	pencil: 'M3 13h2.6L13 5.6 10.4 3 3 10.4zM10.4 3 13 5.6',
	download: 'M8 2.5v7M5 6.5 8 9.5l3-3M3 11.5v2h10v-2',
	diff: 'M4.5 2.5v11M2.5 4.5h4M9.5 11.5h4M11.5 9.5v4',
	'folder-open': 'M4.5 6.5V4h4l1.2 1.5h5.8V8M2.5 12.5 4 6.5h9.5l-1.6 6zM4.5 6.5h10.8',
	gauge: 'M2.5 12.5a5.5 5.5 0 1 1 11 0M8 12.5 10.5 8',
	refresh: 'M13.5 8a5.5 5.5 0 1 1-1.9-4.1M13.5 3v3h-3',
	server: 'M2.5 3.5h11v4h-11zM2.5 9.5h11v3h-11zM5 5.5h.01M5 11h.01',
	variable: 'M5.5 3.5C4.2 3.5 4 4.4 4 5.8c0 1-.4 1.7-1.5 2.2 1.1.5 1.5 1.2 1.5 2.2 0 1.4.2 2.3 1.5 2.3M10.5 3.5c1.3 0 1.5.9 1.5 2.3 0 1 .4 1.7 1.5 2.2-1.1.5-1.5 1.2-1.5 2.2 0 1.4-.2 2.3-1.5 2.3',
	terminal: 'M2.5 3.5h11v9h-11zM5 6.5 7 8 5 9.5M8.5 9.5h2.5',
	move: 'M3 8h10M9.5 4.5 13 8l-3.5 3.5',
};

const vrepoMenuIcon = (name?: string) => {
	const path = name ? vrepoMenuIconPaths[name] : '';
	return path ? <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d={path} /></svg> : null;
};

const parseJSON = <T,>(raw: unknown, fallback: T): T => {
    if (typeof raw === 'string') {
        try { return JSON.parse(raw) as T; } catch { return fallback; }
    }
    return (raw as T) ?? fallback;
};

const parseRequiredJSON = <T,>(raw: unknown, label: string): T => {
	if (raw == null || (typeof raw === 'string' && !raw.trim())) throw new Error(`${label} returned an empty response`);
	try {
		return (typeof raw === 'string' ? JSON.parse(raw) : raw) as T;
	} catch {
		throw new Error(`${label} returned malformed JSON`);
	}
};

const operationStatuses = new Set(['running', 'success', 'failed', 'partial_success', 'cancelled']);
const operationItemStatuses = new Set(['success', 'failed', 'cancelled']);
const OPERATION_RESULT_PAGE_SIZE = 200;
const validateOperationItems = (items: unknown, label: string) => {
	if (!Array.isArray(items) || items.length > 10000 || items.some((item: any) =>
		!item || typeof item !== 'object'
		|| typeof item.status !== 'string' || !operationItemStatuses.has(item.status)
		|| (item.node_id != null && typeof item.node_id !== 'string')
		|| (item.name != null && typeof item.name !== 'string')
		|| (item.error != null && typeof item.error !== 'string')
		|| (item.output != null && typeof item.output !== 'string')
		|| (item.error_code != null && typeof item.error_code !== 'string')
		|| (item.duration_ms != null && (typeof item.duration_ms !== 'number' || !Number.isFinite(item.duration_ms) || item.duration_ms < 0)))) {
		throw new Error(`${label} returned invalid operation items`);
	}
};
const validOperationCount = (value: unknown) => typeof value === 'number' && Number.isSafeInteger(value) && value >= 0;
const parseOperationResult = (raw: unknown, label: string, expectedJobID?: string, requireItems = true) => {
	const result = parseRequiredJSON<any>(raw, label);
	if (!result || typeof result !== 'object' || typeof result.job_id !== 'string' || !result.job_id.trim()) {
		throw new Error(`${label} returned no job id`);
	}
	if (expectedJobID && result.job_id !== expectedJobID) {
		throw new Error(`${label} returned a different job`);
	}
	if (typeof result.status !== 'string' || !operationStatuses.has(result.status)) {
		throw new Error(`${label} returned an invalid status`);
	}
	if (requireItems || result.items !== undefined) validateOperationItems(result.items, label);
	if (Array.isArray(result.items)) {
		result.completed ??= result.items.length;
		result.target_count ??= result.completed;
	}
	if (!validOperationCount(result.completed) || !validOperationCount(result.target_count)) {
		throw new Error(`${label} returned invalid operation counts`);
	}
	return result;
};
const parseOperationItemsPage = (raw: unknown, label: string, expectedJobID: string, expectedOffset: number) => {
	const page = parseRequiredJSON<any>(raw, label);
	if (!page || typeof page !== 'object' || page.job_id !== expectedJobID) throw new Error(`${label} returned a different job`);
	validateOperationItems(page.items, label);
	if (page.offset !== expectedOffset || !validOperationCount(page.next_offset) || !validOperationCount(page.total)
		|| page.next_offset !== page.offset + page.items.length || page.total < page.next_offset) {
		throw new Error(`${label} returned invalid operation item offsets`);
	}
	return page;
};

const operationIsTerminal = (status: unknown) => typeof status === 'string' && status !== 'running' && operationStatuses.has(status);
const shouldAcceptOperationResult = (current: any, next: any) => {
	if (!current || current.job_id !== next.job_id) return true;
	if (operationIsTerminal(current.status)) return false;
	if (Array.isArray(current.items) && Array.isArray(next.items) && next.items.length < current.items.length) return false;
	if (validOperationCount(current.completed) && validOperationCount(next.completed) && next.completed < current.completed) return false;
	return true;
};

	const retryOperationForResult = (result: any) => {
	const failed = (result?.items || []).filter((item: any) => item.status === 'failed' && item.node_id);
	const action = result?.action === 'commit_push' && failed.length > 0 && failed.every((item: any) => item.error_code === 'push_failed_after_commit')
		? 'push'
		: result?.action;
	return { failed, action };
};

const app = () => (window as any)?.go?.main?.App || null;
const nodeId = () => `node_${Date.now()}_${Math.random().toString(36).slice(2, 8)}`;
const errorMessage = (error: unknown) => String((error as any)?.message || error);
type BackgroundSyncPhase = 'idle' | 'queued' | 'running' | 'retry_wait' | 'failed' | 'conflict';
const BACKGROUND_SYNC_PHASES: ReadonlySet<string> = new Set(['idle', 'queued', 'running', 'retry_wait', 'failed', 'conflict']);
// The full "connection is usable" probe result. A repair persists credentials
// only under this condition; it is also what gates saving a remote draft.
const remoteConnectionStatusVerified = (status: any) =>
	!!(status?.connected && status?.host_key_trusted && status?.root_exists && !status?.error_code);
const localizeVRepoError = (value: unknown, isZh: boolean | string) => {
	const message = errorMessage(value).trim();
	const chinese = typeof isZh === "string" ? (normalizeLang(isZh) === "zh-Hans" || normalizeLang(isZh) === "zh-Hant") : !!isZh;
	if (!chinese || !message) return message;
	const lower = message.toLowerCase();
	if (lower.includes('cloud data changed while syncing')) return '云端数据在同步过程中被其他设备更新。请稍后再点「立即同步」；若仍失败，请确认仅有一台设备在同时同步。';
	if (lower.includes('automatic virtual repository synchronization is in progress')) return '后台正在同步虚拟仓库配置，请稍后再试。';
	if (lower.includes('hub url not configured') || lower.includes('hub token not configured') || lower.includes('machine id missing')) return '同步需要先连接并注册 Hub。';
	if (lower.includes('read virtual repository') && lower.includes('for sync')) return message.replace(/^read virtual repository /i, '读取虚拟仓库 ').replace(/ for sync:/i, ' 以同步时失败：');
	if (lower.includes('open directory picker') || (lower.includes('default directory') && lower.includes('does not exist'))) return '无法打开目录选择对话框。';
	if (lower.includes('cannot copy the remote virtual repository definition')) return '无法从远程仓库复制定义到所选目录。请确认 SSH 密码已保存、主机密钥已信任，或选择空目录后重试。';
	if (lower.includes('does not contain this virtual repository') || lower.includes('must contain this virtual repository')) return '所选目录还不是此虚拟仓库。请选择空目录以生成本地清单，或选择已包含此仓库的目录。';
	if (lower.includes('contains a different virtual repository')) return '所选目录属于另一个虚拟仓库，请换一个目录。';
	if (lower.includes('root path is not a directory')) return '所选路径不是目录。';
	if (lower.includes('is not empty') && lower.includes('virtual repository')) return '所选目录不是空目录。请选择空目录，或已包含此虚拟仓库的目录。';
	if (lower.includes('bind the repository to a local root')) return '请先通过「设置本机根目录」绑定此仓库，再添加本机映射。';
	if (lower.includes('read current local definition before initializing')) return '无法读取当前本机仓库定义来初始化新根目录。请确认原根目录可用，或选择已包含此仓库的目录。';
	if (lower.includes('initialize selected root directory') || lower.includes('create selected root directory')) return '无法在所选目录生成本地虚拟仓库清单。';
	if (lower.includes('inspect selected root directory') || lower.includes('open selected root directory') || lower.includes('read selected root directory')) return '无法读取所选目录。请确认路径存在且可访问。';
	if (lower.includes('checkout target already exists and is not empty')) return '检出目录已存在且不为空。请先选择其他目录，或清理该目录后再检出。';
	if (lower.includes('repository has not been checked out')) return '仓库尚未检出，请先完成检出后再执行此操作。';
	if (lower.includes('nothing to commit')) return '没有可提交的更改。';
	if (lower.includes('non-fast-forward') || lower.includes('rejected')) return '推送被远端拒绝。请先同步更新并处理冲突后再推送。';
	if (lower.includes('authentication failed') || lower.includes('authorization failed') || lower.includes('could not authenticate') || lower.includes('access denied')) return '仓库认证失败，请检查凭据和访问权限。';
	// Match VCS working-copy conflicts only. Do not use a bare "conflict" substring:
	// Hub revision races and merge prompts also contain that word in English UI text.
	if (lower.includes('working copy has conflicts')) return '工作副本存在冲突，请处理冲突后再继续。';
	if (lower.includes('not a git working tree')) return '目录不是有效的 Git 工作副本。';
	if (lower.includes('not a working copy')) return '目录不是有效的 SVN 工作副本。';
	return message;
};
// The virtual directory tree is the source of truth for a mapping's checkout
// location. The persisted relative path is derived for backend compatibility.
const relativePathsForTree = (nodes: VRepoNode[]) => {
	const byID = new Map(nodes.map((node) => [node.id, node]));
	const paths = new Map<string, string>();
	const resolving = new Set<string>();
	const resolve = (nodeID: string): string => {
		const cached = paths.get(nodeID);
		if (cached !== undefined) return cached;
		const node = byID.get(nodeID);
		if (!node?.name?.trim() || resolving.has(nodeID)) return '';
		resolving.add(nodeID);
		const parentPath = node.parent_id ? resolve(node.parent_id) : '';
		resolving.delete(nodeID);
		const value = node.parent_id && !parentPath ? '' : parentPath ? `${parentPath}/${node.name.trim()}` : node.name.trim();
		paths.set(nodeID, value);
		return value;
	};
	for (const node of nodes) resolve(node.id);
	return paths;
};

const relativePathForTreeNode = (nodes: VRepoNode[], nodeID: string) => relativePathsForTree(nodes).get(nodeID) || '';

const withTreeDerivedMappingPaths = (repository: VRepo): VRepo => ({
	...repository,
	nodes: (() => {
		const paths = relativePathsForTree(repository.nodes);
		return repository.nodes.map((node) => node.repository ? {
			...node,
				repository: { ...node.repository, relative_path: paths.get(node.id) || '' },
		} : node);
	})(),
});

const treeNodeIcon = (kind?: RepoKind) => {
	if (kind === 'git') return <svg viewBox="0 0 16 16" aria-hidden><path d="M6 3.5 3.5 6 8 10.5l4.5-4.5-2.5-2.5M8 10.5v3M6 3.5v3M8 13.5a1 1 0 1 0 0 2 1 1 0 0 0 0-2M6 5.5a1 1 0 1 0 0 2 1 1 0 0 0 0-2" /></svg>;
	if (kind === 'svn') return <svg viewBox="0 0 16 16" aria-hidden><path d="M3 4.5h6l1.5 1.5H13v6.5H3zM3 4.5v8M5.5 8h5M5.5 10.5h3" /></svg>;
	if (kind === 'local') return <svg viewBox="0 0 16 16" aria-hidden><path d="M2.5 4h4l1.2 1.5h5.8v7H2.5zM2.5 6h11" /></svg>;
	return <svg viewBox="0 0 16 16" aria-hidden><path d="M2.5 4h4l1.2 1.5h5.8v7H2.5z" /></svg>;
};

// Return true when following a prospective parent chain would either reach the
// node itself or encounter a pre-existing cycle in a malformed manifest.
const wouldCreateTreeCycle = (nodes: VRepoNode[], nodeID: string, parentID: string) => {
	const byID = new Map(nodes.map((node) => [node.id, node]));
	const visited = new Set<string>();
	for (let currentID = parentID; currentID;) {
		if (currentID === nodeID || visited.has(currentID)) return true;
		visited.add(currentID);
		currentID = byID.get(currentID)?.parent_id || '';
	}
	return false;
};

// Shared modal shell for the workspace's editors. Renders a dimmed backdrop and
// a centered dialog with a titled header, a scrollable body, and an action
// footer. Escape and backdrop presses close the dialog unless it is busy, and
// focus returns to the control that opened it.
type VRepoDialogProps = {
    title: React.ReactNode;
    titleId: string;
    onClose: () => void;
    closeLabel: string;
    closeDisabled?: boolean;
    className?: string;
    footer?: React.ReactNode;
    children: React.ReactNode;
};

function VRepoDialog({ title, titleId, onClose, closeLabel, closeDisabled = false, className = '', footer, children }: VRepoDialogProps) {
    const dialogRef = useRef<HTMLElement | null>(null);
    const pressStartedOnBackdropRef = useRef(false);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const closeDisabledRef = useRef(closeDisabled);
    closeDisabledRef.current = closeDisabled;

    useEffect(() => {
        const previousFocus = document.activeElement as HTMLElement | null;
        const dialog = dialogRef.current;
        const focusTimer = window.setTimeout(() => {
            const target = dialog?.querySelector<HTMLElement>('.vrepo-dialog__body input:not(:disabled), .vrepo-dialog__body select:not(:disabled), .vrepo-dialog__body textarea:not(:disabled)')
                || dialog?.querySelector<HTMLElement>('.vrepo-dialog__body button:not(:disabled), .vrepo-dialog__footer button:not(:disabled)')
                || dialog?.querySelector<HTMLElement>('button:not(:disabled)');
            target?.focus();
        }, 0);
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                if (closeDisabledRef.current) return;
                // A CustomDialog confirm/prompt layers above this dialog and owns
                // Escape; do not close the editor out from under it.
                if (document.querySelector('.modal-backdrop')) return;
                event.preventDefault();
                onCloseRef.current();
                return;
            }
            if (event.key !== 'Tab' || !dialog) return;
            const focusable = Array.from(dialog.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled)'));
            if (!focusable.length) return;
            const first = focusable[0];
            const last = focusable[focusable.length - 1];
            if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
            else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
        };
        window.addEventListener('keydown', onKeyDown, true);
        return () => {
            window.clearTimeout(focusTimer);
            window.removeEventListener('keydown', onKeyDown, true);
            previousFocus?.focus();
        };
    }, []);

    return <div className="vrepo-dialog-backdrop" role="presentation" onMouseDown={(event) => { pressStartedOnBackdropRef.current = event.target === event.currentTarget; }} onClick={(event) => {
        const shouldClose = pressStartedOnBackdropRef.current && event.target === event.currentTarget;
        pressStartedOnBackdropRef.current = false;
        if (shouldClose && !closeDisabledRef.current) onCloseRef.current();
    }}>
        <section ref={dialogRef} className={`vrepo-dialog${className ? ` ${className}` : ''}`} role="dialog" aria-modal="true" aria-labelledby={titleId}>
            <header className="vrepo-dialog__header">
                <h2 id={titleId}>{title}</h2>
                <button type="button" className="vrepo-dialog__close" aria-label={closeLabel} title={closeLabel} disabled={closeDisabled} onClick={onClose}>×</button>
            </header>
            <div className="vrepo-dialog__body">{children}</div>
            {footer ? <footer className="vrepo-dialog__footer">{footer}</footer> : null}
        </section>
    </div>;
}

export function VirtualRepositoryWorkspace({ isZh, onBack, onOpenCodingTask }: { isZh: boolean | string; onBack: () => void; onOpenCodingTask?: (launch: CodingTaskLaunch) => void }) {
	const { showConfirm } = useDialog();
	const lang = typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en");
	    const text = {
    title: tailText(lang, 'Virtual Repository', '虚拟仓库'),
    back: tailText(lang, toolsBackLabel('en'), toolsBackLabel('zh-Hans')),
    newRepo: tailText(lang, 'New virtual repository', '新建虚拟仓库'),
    openRepo: tailText(lang, 'Open existing root', '打开已有目录'),
    recent: tailText(lang, 'Recent', '最近使用'),
    repositoryList: tailText(lang, 'Repositories', '仓库'),
    searchRepositories: tailText(lang, 'Search repositories', '搜索仓库'),
    repositoryCount: tailText(lang, 'repositories', '个仓库'),
    noSearchResults: tailText(lang, 'No virtual repositories match your search', '没有匹配的虚拟仓库'),
    selectRepository: tailText(lang, 'Select a virtual repository', '选择一个虚拟仓库'),
    selectRepositoryHint: tailText(lang, 'Open a repository from the list to review mappings, health, and operations.', '从左侧打开仓库，查看目录映射、健康状态和操作记录。'),
    localRepository: tailText(lang, 'Local', '本机'),
    remoteRepository: tailText(lang, 'Remote SSH', '远程 SSH'),
    mappings: tailText(lang, 'mappings', '个映射'),
    health: tailText(lang, 'Health overview', '健康概览'),
    healthy: tailText(lang, 'Healthy', '正常'),
    needsAttention: tailText(lang, 'Needs attention', '需处理'),
    pendingStatus: tailText(lang, 'Not checked', '尚未检查'),
    lastOpened: tailText(lang, 'Last opened', '最近打开'),
    repositoryActions: tailText(lang, 'Repository actions', '仓库操作'),
    empty: tailText(lang, 'No virtual repositories yet', '尚未创建虚拟仓库'),
    emptyHint: tailText(lang, 'Choose a root directory; MaClaw creates .vrepo/manifest.json inside it.', '选择一个根目录，MaClaw 会在其中创建 .vrepo/manifest.json。'),
    name: tailText(lang, 'Name', '名称'),
    root: tailText(lang, 'Root directory', '根目录'),
    choose: tailText(lang, 'Choose', '选择目录'),
    save: tailText(lang, 'Save', '保存'),
    cancel: tailText(lang, 'Cancel', '取消'),
    refresh: tailText(lang, 'Refresh status', '刷新状态'),
    addGroup: tailText(lang, 'New virtual folder', '新建虚拟目录'),
    addRepo: tailText(lang, 'Add mapping', '添加映射'),
    editGroup: tailText(lang, 'Edit virtual folder', '编辑虚拟目录'),
    editMapping: tailText(lang, 'Edit mapping', '编辑映射'),
    credentials: tailText(lang, 'Repository credentials', '仓库凭据'),
    gitClient: tailText(lang, 'Git client', 'Git 工具'),
    svnClient: tailText(lang, 'SVN client', 'SVN 工具'),
    type: tailText(lang, 'Type', '类型'),
    path: tailText(lang, 'Directory location', '目录位置'),
    remote: tailText(lang, 'Repository URL', '仓库地址'),
    enabled: tailText(lang, 'Enabled', '启用'),
    parent: tailText(lang, 'Parent folder', '上级目录'),
    rootNode: tailText(lang, '(root)', '（根）'),
    refType: tailText(lang, 'Version type', '版本类型'),
    refName: tailText(lang, 'Branch/tag', '分支/标签'),
    defaultRef: tailText(lang, 'Default branch', '默认分支'),
    checkout: tailText(lang, 'Checkout repository', '检出仓库'),
    checkingOut: tailText(lang, 'Checking out…', '正在检出…'),
    checkoutAfterSave: tailText(lang, 'Checkout after saving', '保存后立即检出'),
    notCheckedOut: tailText(lang, 'Not checked out', '尚未检出'),
    checkedOut: tailText(lang, 'Checked out', '已检出'),
    checkedOutClean: tailText(lang, 'Checked out · Clean', '已检出 · 干净'),
    checkedOutChanged: tailText(lang, 'Checked out · Changed', '已检出 · 有变更'),
    branchRef: tailText(lang, 'Branch', '分支'),
    tagRef: tailText(lang, 'Tag', '标签'),
    edit: tailText(lang, 'Edit', '编辑'),
    remove: tailText(lang, 'Remove', '删除'),
    openFolder: tailText(lang, 'Open folder', '打开目录'),
    createDir: tailText(lang, 'Create directory if missing', '目录不存在时创建'),
    localDirectoryCreated: tailText(lang, 'The local mapping directory is created automatically when saved', '本地映射保存后会自动创建目录'),
    clean: tailText(lang, 'Clean', '干净'),
    changed: tailText(lang, 'Changed', '有变更'),
    local: tailText(lang, 'Local directory', '纯本地目录'),
    loading: tailText(lang, 'Loading…', '加载中…'),
    noGitClient: tailText(lang, 'Git command line client not found', '未找到 Git 命令行工具'),
    noClient: tailText(lang, 'SVN command line client not found', '未找到 SVN 命令行工具'),
    clientNotFound: tailText(lang, 'Not found', '未找到'),
    search: tailText(lang, 'Search again', '重新搜索'),
    resetClient: tailText(lang, 'Use automatic search', '恢复自动搜索'),
    specifyGit: tailText(lang, 'Choose git', '指定 git'),
    specify: tailText(lang, 'Choose svn', '指定 svn'),
    installSVN: tailText(lang, 'Installation guide', '安装说明'),
    foundClient: tailText(lang, 'Found', '已找到'),
    credentialName: tailText(lang, 'Credential name', '凭据名称'),
    username: tailText(lang, 'Username', '用户名'),
    password: tailText(lang, 'Password or token', '密码或令牌'),
    scope: tailText(lang, 'Host/realm (optional)', '主机/Realm（可选）'),
    addCredential: tailText(lang, 'Add credential', '新增凭据'),
    manageCredentials: tailText(lang, 'Credential manager', '凭据管理'),
    noCredentials: tailText(lang, 'No saved credentials', '尚无已保存凭据'),
    passwordHint: tailText(lang, 'Leave blank while editing to keep the secret', '编辑时留空表示不修改'),
    deleteIndex: tailText(lang, 'Remove from recent', '从最近使用中移除'),
    deleteRepository: tailText(lang, 'Delete virtual repository', '删除虚拟仓库'),
    deleteRepositoryConfirm: tailText(lang, 'Remove “{name}” from the MaClaw list?\n\nThis does not delete .vrepo or real files, but it removes local credential bindings and the saved SSH password.', '确认从 MaClaw 列表中移除“{name}”？\n\n这不会删除 .vrepo 目录或真实文件，但会解除本机凭据绑定和 SSH 密码保存。'),
    manifestNote: tailText(lang, 'This only removes the MaClaw index entry; .vrepo and real files remain untouched.', '删除这里只移除 MaClaw 索引，不会删除 .vrepo 或真实文件。'),
    syncNow: tailText(lang, 'Sync now', '立即同步'),
    syncing: tailText(lang, 'Syncing…', '正在同步…'),
    checkingSync: tailText(lang, 'Checking sync status…', '正在检查同步状态…'),
    backgroundSyncing: tailText(lang, 'Syncing in the background…', '后台正在同步…'),
    backgroundSyncRetry: tailText(lang, 'Automatic sync failed; will retry', '自动同步失败，将自动重试'),
    backgroundSyncFailed: tailText(lang, 'Automatic sync paused', '自动同步已暂停'),
    backgroundSyncConflict: tailText(lang, 'Automatic sync found conflicts — click Sync now to resolve', '自动同步发现冲突，请点「立即同步」处理'),
    repairRemoteConnection: tailText(lang, 'Repair remote connection', '修复远程连接'),
    syncReady: tailText(lang, 'Automatic sync is on', '自动同步已开启'),
    syncSuccess: tailText(lang, 'Synced', '已同步'),
    syncConflict: tailText(lang, 'Sync conflict', '同步冲突'),
    syncConflictMessage: tailText(lang, '“{name}” changed both here and on another device. Keep this computer’s version?', '“{name}”同时在本机和另一台设备上被修改。是否保留本机版本？'),
    syncConflictCloud: tailText(lang, 'Use the Hub version instead? Choosing “No” keeps both by saving this computer’s version as a copy.', '是否改为采用 Hub 版本？选择“否”会保留两个版本，并将本机版本另存为副本。'),
    useLocal: tailText(lang, 'Keep local', '保留本机'),
    useCloud: tailText(lang, 'Use Hub', '采用 Hub'),
    keepCopy: tailText(lang, 'Keep copy', '保留副本'),
    syncUnavailable: tailText(lang, 'Connect and register with Hub before syncing.', '同步需要先连接并注册 Hub。'),
    commit: tailText(lang, 'Commit', '提交'),
    push: tailText(lang, 'Push', '推送'),
    syncWorkingCopies: tailText(lang, 'Pull updates', '拉取更新'),
    syncWorkingCopiesTitle: tailText(lang, 'Pull updates', '拉取更新'),
    syncWorkingCopiesHint: tailText(lang, 'Git uses fast-forward-only pull and initializes/updates submodules recursively; SVN uses update. Local changes and conflicts are never merged automatically.', 'Git 将执行仅快进更新并递归初始化/更新子模块；SVN 将执行 update。存在本地改动或冲突时不会自动合并。'),
    commitPush: tailText(lang, 'Commit & push', '提交并推送'),
    revert: tailText(lang, 'Revert', '还原'),
    execute: tailText(lang, 'Execute', '执行'),
    preview: tailText(lang, 'Preview', '预览'),
    commitMessage: tailText(lang, 'Commit message', '提交说明'),
    repositories: tailText(lang, 'repositories', '个仓库'),
    localSkipped: tailText(lang, 'local directories skipped', '个本地目录已跳过'),
    revertWarning: tailText(lang, 'Uncommitted tracked changes will be discarded. Untracked files are preserved.', '未提交的已跟踪更改将被丢弃；未跟踪文件会保留。'),
    operation: tailText(lang, 'Operation', '操作'),
    close: tailText(lang, 'Close', '关闭'),
    retryFailed: tailText(lang, 'Retry failed', '重试失败项'),
    calculateSize: tailText(lang, 'Calculate size', '计算大小'),
    files: tailText(lang, 'Files', '文件数'),
    size: tailText(lang, 'Size', '大小'),
    branch: tailText(lang, 'Branch', '分支'),
    status: tailText(lang, 'Status', '状态'),
    noCredential: tailText(lang, 'No credential', '不使用凭据'),
    anyHost: tailText(lang, 'any host', '任意主机'),
    provider: tailText(lang, 'Platform (optional)', '平台（可选）'),
    providerAny: tailText(lang, 'Generic', '通用'),
    providerOrigin: tailText(lang, 'GitLab site origin', 'GitLab 站点地址'),
    providerOriginHint: tailText(lang, 'Site root only, e.g. https://gitlab.com', '仅填站点根地址，如 https://gitlab.com'),
    providerUsernameHint: tailText(lang, 'Leave blank to auto-fill from the token', '留空则自动读取令牌对应的账号'),
    createRepoOnPlatform: tailText(lang, 'Create a new repository on GitHub/GitLab…', '在 GitHub/GitLab 上新建仓库…'),
    hideCreateRepo: tailText(lang, 'Hide the create-repository panel', '收起新建仓库面板'),
    createdRepoFilled: tailText(lang, 'Created and filled in below — review and save the mapping.', '已创建并回填，请检查后保存映射。'),
    credentialImportedNote: tailText(lang, 'The connected account was saved as a repository credential for binding.', '已连接账号已保存为仓库凭据用于绑定。'),
    operationRunningHint: tailText(lang, 'The virtual tree and other operations are locked while a repository operation is running.', '仓库操作运行期间不能修改虚拟目录树或启动其他操作。'),
    location: tailText(lang, 'Location', '位置'),
    localLocation: tailText(lang, 'This computer', '本机'),
    remoteLocation: tailText(lang, 'Remote SSH', '远程 SSH'),
    editConnection: tailText(lang, 'Edit connection', '编辑连接'),
    repairConnectionHint: tailText(lang, 'Click "Test & repair" below: it verifies the SSH connection, saves a newly entered password on success, and resumes syncing automatically.', '点击下方「测试并修复」：验证 SSH 连接，成功时自动保存新填的密码并恢复同步。'),
    repairSucceeded: tailText(lang, 'Repair succeeded — syncing has resumed in the background. You can close this dialog.', '修复成功，已自动恢复同步。可以关闭此窗口。'),
    moveRoot: tailText(lang, 'Move root', '迁移根目录'),
    moveRootTitle: tailText(lang, 'Move repository root', '迁移仓库根目录'),
    moveRootHint: tailText(lang, 'Files are copied and the manifest is verified before switching to the new location. The old root is kept for review.', '复制文件、验证仓库清单后才会切换到新位置；旧根目录会保留，方便你确认后自行清理。'),
    currentRoot: tailText(lang, 'Current root', '当前根目录'),
    destinationRoot: tailText(lang, 'New root', '新根目录'),
    rootManagedByMigration: tailText(lang, 'An existing repository root is managed by the Move root action.', '已有仓库的根目录由“迁移根目录”操作管理。'),
    inspectMigration: tailText(lang, 'Check migration', '检查迁移'),
    migrationReady: tailText(lang, 'Preflight passed. This repository is ready to move.', '预检通过，可以迁移。'),
    migrationConflict: tailText(lang, 'The destination cannot contain another virtual repository or overlap the source. Existing files with the same path also block the move.', '目标目录不能包含另一个虚拟仓库，且不能与源目录重叠。已有的同名文件也会阻止迁移。'),
    sourceFiles: tailText(lang, 'Source files', '源文件'),
    destinationFiles: tailText(lang, 'Destination files', '目标文件'),
    migrateNow: tailText(lang, 'Start migration', '开始迁移'),
    migrating: tailText(lang, 'Migrating…', '正在迁移…'),
    migrationComplete: tailText(lang, 'Migration complete. The old root was kept.', '迁移完成。旧根目录仍被保留。'),
    chooseDestination: tailText(lang, 'Choose destination', '选择目标目录'),
    previewAgain: tailText(lang, 'Check again', '重新检查'),
    chooseNewRoot: tailText(lang, 'Choose a new repository root.', '请选择新的仓库根目录。'),
    locationUnavailable: tailText(lang, 'Root directory unavailable', '根目录不可用'),
    locationUnavailableHint: tailText(lang, 'This repository came from another device and has no root directory on this computer yet. Choose an empty directory, or one containing this virtual repository.', '此仓库来自其它设备，尚未在本机设置根目录。请选择一个空目录，或包含同一虚拟仓库的目录。'),
    setLocalRoot: tailText(lang, 'Set local root', '设置本机根目录'),
    bindLocalRootTitle: tailText(lang, 'Set local repository root', '设置本机仓库根目录'),
    bindLocalRootHint: tailText(lang, 'This setting is stored only on this computer and never replaces another device’s location.', '此设置仅保存在本机，不会覆盖其它设备的目录位置。'),
    bindLocalRoot: tailText(lang, 'Bind root', '绑定根目录'),
    bindingRoot: tailText(lang, 'Binding…', '正在绑定…'),
    reconnectLocalRoot: tailText(lang, 'Reconnect local root', '重新连接本机根目录'),
    reconnectRoot: tailText(lang, 'Reconnect root', '重新连接根目录'),
    reconnectRootTitle: tailText(lang, 'Reconnect local repository root', '重新连接本机根目录'),
    reconnectRootHint: tailText(lang, 'Choose a directory containing the same virtual repository manifest. No directory contents will be initialized or overwritten.', '请选择包含同一虚拟仓库清单的目录；不会初始化或覆盖目录内容。'),
    reconnectRootUnavailableHint: tailText(lang, 'The previous local root is unavailable. Reconnect only to the matching repository.', '原本机根目录不可用。只能重新连接到匹配的仓库。'),
    rootRepairListHint: tailText(lang, 'Local root unavailable — choose the matching repository to reconnect it.', '原本机根目录不可用。请选择包含同一虚拟仓库的目录以重新连接。'),
    startCodingTask: tailText(lang, 'Start coding task', '启动编程任务'),
    startingCodingTask: tailText(lang, 'Starting…', '正在启动…'),
    server: tailText(lang, 'Server', '服务器'),
    port: tailText(lang, 'Port', '端口'),
    sshUser: tailText(lang, 'SSH username', 'SSH 用户名'),
    sshPassword: tailText(lang, 'SSH password', 'SSH 密码'),
    remoteRoot: tailText(lang, 'Remote root directory', '远程根目录'),
    testConnection: tailText(lang, 'Test connection', '测试连接'),
    testAndRepair: tailText(lang, 'Test & repair', '测试并修复'),
    trustHostKey: tailText(lang, 'Trust and save host key', '首次创建时设置信任主机密钥'),
    hostKeyPrompt: tailText(lang, 'First connection: verify and trust this server fingerprint', '首次连接，请核对并信任服务器指纹'),
    hostKeyChangedPrompt: tailText(lang, 'The server host key differs from the saved fingerprint. Verify the fingerprint independently, then remove the old saved key, test again, and explicitly save the new key.', '服务器主机密钥与已保存指纹不一致。请先独立核对下方指纹；确认后移除旧记录，再重新测试并明确保存新密钥。'),
    removeSavedHostKey: tailText(lang, 'Remove saved key', '移除已保存密钥'),
    removeSavedHostKeyConfirm: tailText(lang, 'This removes the saved SSH host key for this remote repository; it does not trust the newly observed key. Verify the fingerprint independently first. You must test again and explicitly save the new key.', '这将移除该远程仓库的已保存 SSH 主机密钥，不会信任下方的新密钥。请先通过独立渠道核对指纹；移除后必须重新测试并明确保存新密钥。'),
    connected: tailText(lang, 'Connected', '连接成功'),
    rootMissingPrompt: tailText(lang, 'SSH is connected, but the remote root does not exist. Create it now?', 'SSH 已连接，但远程根目录不存在。是否创建该目录？'),
    createRemoteRoot: tailText(lang, 'Create remote root', '创建远程根目录'),
    createRemoteRootConfirm: tailText(lang, 'Create this root directory on the remote server?', '确认在远程服务器上创建此根目录？'),
    cleanStatus: tailText(lang, 'Repository is clean', '仓库干净'),
    changedStatus: tailText(lang, 'Repository has changes', '仓库有变更'),
    errorStatus: tailText(lang, 'Repository status error', '仓库状态异常'),
    changes: tailText(lang, 'Changes', '变更'),
    changesTitle: tailText(lang, 'Git changes', 'Git 变更'),
    changesHint: tailText(lang, 'Review working-tree files and recent commit relationships. This view is read-only.', '查看工作区文件变更与最近提交关系；此页面只读，不会修改仓库。'),
    refreshChanges: tailText(lang, 'Refresh changes', '刷新变更'),
    loadingChanges: tailText(lang, 'Loading changes…', '正在读取变更…'),
    noChanges: tailText(lang, 'The working tree has no uncommitted changes', '工作区没有未提交的变更'),
    changesTruncated: tailText(lang, 'Showing the first 2,000 changed files. Use a Git client for the full list.', '仅显示前 2,000 个变更文件；请使用 Git 客户端查看完整列表。'),
    changedFiles: tailText(lang, 'Changed files', '文件变更'),
    recentCommits: tailText(lang, 'Recent commits', '最近提交'),
    selectChange: tailText(lang, 'Select a file to view its diff', '选择一个文件查看差异'),
    noDiff: tailText(lang, 'This file has no text diff to display', '该文件没有可显示的文本差异'),
    conflict: tailText(lang, 'Conflict', '冲突'),
    staged: tailText(lang, 'Staged', '已暂存'),
    modified: tailText(lang, 'Modified', '已修改'),
    untracked: tailText(lang, 'Untracked', '未跟踪'),
    renamed: tailText(lang, 'Renamed', '重命名'),
    deleted: tailText(lang, 'Deleted', '已删除'),
    graph: tailText(lang, 'Commit graph', '提交图'),
    changesUnavailable: tailText(lang, 'Changes are available for checked-out Git mappings only', '仅已检出的 Git 映射可查看变更'),
    closeChanges: tailText(lang, 'Close changes', '关闭变更'),
    machineMappings: tailText(lang, 'Machine/root mappings', '机器/根映射'),
    addMachineMapping: tailText(lang, 'Add machine mapping', '添加机器映射'),
    editMachineMapping: tailText(lang, 'Edit machine mapping', '编辑映射'),
    mappingName: tailText(lang, 'Name', '名称'),
    mappingKind: tailText(lang, 'Type', '类型'),
    localMachine: tailText(lang, 'This computer', '本机'),
    remoteSSHMachine: tailText(lang, 'Remote SSH', '远程 SSH'),
    testMappingConnection: tailText(lang, 'Test connection', '测试连接'),
    verifyMappingPath: tailText(lang, 'Verify path', '验证路径'),
    setDefaultMapping: tailText(lang, 'Set as default', '设为默认'),
    defaultMappingBadge: tailText(lang, 'Default', '默认'),
    removeMapping: tailText(lang, 'Remove', '移除'),
    removeMappingConfirm: tailText(lang, 'Remove mapping “{label}”?\n\nNo real files are deleted; a remote mapping also drops its saved SSH password.', '确认移除映射“{label}”？\n\n不会删除任何真实文件；远程映射会同时解除其 SSH 密码保存。'),
    removeLastMapping: tailText(lang, 'A repository needs at least one mapping.', '仓库至少需要保留一个映射。'),
    mappingDefaultLocked: tailText(lang, 'The default mapping’s coordinates are managed by the Move root action; only its name can be edited here.', '默认映射的坐标由「迁移根目录」管理，这里只能修改名称。'),
    mappingUnverified: tailText(lang, 'Not verified yet', '尚未验证'),
    mappingHealthy: tailText(lang, 'Connection healthy', '状态正常'),
    mappingFailed: tailText(lang, 'Connection failed', '连接失败'),
    currentMapping: tailText(lang, 'Active mapping', '当前映射'),
    selectCodingTarget: tailText(lang, 'Choose target machine', '选择目标机器'),
    selectCodingTargetHint: tailText(lang, 'This repository can run locally or over SSH. A local mapping starts local coding; an SSH mapping starts remote coding.', '此仓库可在本机或远程 SSH 上开发。本机映射启动本地开发，SSH 映射启动远程编程。'),
    localCodingAgent: tailText(lang, 'Local coding', '本地开发'),
    remoteCodingAgent: tailText(lang, 'Remote coding', '远程编程'),
    startLocalCoding: tailText(lang, 'Start local coding', '启动本地开发'),
    startRemoteCoding: tailText(lang, 'Start remote coding', '启动远程编程'),
    mappingNameRequired: tailText(lang, 'A mapping name is required.', '请填写映射名称。'),
    mappingRootRequired: tailText(lang, 'Choose a local root directory.', '请选择本机根目录。'),
    mappingRemoteRequired: tailText(lang, 'Server, username and remote root are required.', '请填写服务器、用户名和远程根目录。'),
    mappingTestRequired: tailText(lang, 'Test the connection successfully before saving.', '请先测试连接，成功后再保存。'),
    mappingTesting: tailText(lang, 'Testing…', '正在测试…'),
    folderNoun: tailText(lang, 'Virtual folder', '虚拟目录'),
    mappingNoun: tailText(lang, 'Mapping', '映射'),
    addGroupShort: tailText(lang, '+ Folder', '＋ 目录'),
    addRepoShort: tailText(lang, '+ Mapping', '＋ 映射'),
    subRepoMappings: tailText(lang, 'Sub-repo mappings', '子仓库映射'),
    machineMappingMenu: tailText(lang, 'Machine mapping', '机器映射'),
    envMappingMenu: tailText(lang, 'Variable mapping', '变量映射'),
    envMappings: tailText(lang, 'Variable mappings', '变量映射'),
    addEnvMapping: tailText(lang, 'Add variable mapping', '添加变量映射'),
    editEnvMapping: tailText(lang, 'Edit variable mapping', '编辑变量映射'),
    envVarName: tailText(lang, 'Variable name', '变量名'),
    envVarMapping: tailText(lang, 'Bound machine mapping', '绑定机器映射'),
    envVarValue: tailText(lang, 'Path on target machine', '目标机器路径'),
    envVarDescription: tailText(lang, 'Description (optional)', '说明（可选）'),
    envVarPresets: tailText(lang, 'Common variables', '常用变量'),
    envVarInjectHint: tailText(lang, 'Injected into the coding agent environment when running on the bound machine (e.g. CMAKE_INSTALL_PREFIX).', '在绑定机器上启动编程任务时，自动作为环境变量注入 Agent 工具执行环境（如 CMAKE_INSTALL_PREFIX 等编译变量）。'),
    envVarEmpty: tailText(lang, 'No variable mappings configured yet. Bind build/install paths like CMAKE_INSTALL_PREFIX to a machine mapping.', '尚未配置变量映射。可将 CMAKE_INSTALL_PREFIX 等编译路径绑定到具体机器映射，开发时自动注入环境变量。'),
    envVarNameRequired: tailText(lang, 'Enter a valid variable name (letters, digits, underscore; cannot start with a digit).', '请填写合法变量名（仅支持字母、数字、下划线，且不能以数字开头）。'),
    envVarInvalidName: tailText(lang, 'Variable name may only contain letters, digits, and underscores, and cannot start with a digit.', '变量名只能包含字母、数字和下划线，且不能以数字开头。'),
    envVarValueRequired: tailText(lang, 'Enter the actual path on the target machine.', '请填写目标机器上的实际路径。'),
    envVarMappingRequired: tailText(lang, 'Select a machine mapping first.', '请先选择一个机器映射。'),
    envVarDeleteConfirm: tailText(lang, 'Remove variable mapping “{name}” from “{mapping}”?', '确认从「{mapping}」移除变量映射“{name}”？'),
    envVarAllMachines: tailText(lang, 'All machines', '全部机器'),
    envVarCopied: tailText(lang, 'Copied', '已复制'),
    loggedInAccounts: tailText(lang, 'Logged-in platform accounts (recommended)', '已登录平台账号（推荐）'),
    customCredentials: tailText(lang, 'Custom credentials', '自定义凭据'),
    accountCredentialsTitle: tailText(lang, 'Logged-in GitHub / GitLab accounts', '已登录的 GitHub / GitLab 账号'),
    accountCredentialsHint: tailText(lang, 'Git sub-repositories can directly use your logged-in GitHub or GitLab account from Settings without entering a password.', 'Git 子仓库可直接复用设置中已登录的 GitHub / GitLab 账号，无需重复填写用户名和密码。'),
    noLoggedInAccounts: tailText(lang, 'No GitHub or GitLab account is connected in Settings yet.', '尚未在设置中连接 GitHub 或 GitLab 账号。'),
    accountConnected: tailText(lang, 'Ready', '可用'),
    accountNeedsScope: tailText(lang, 'Needs repo scope', '权限不足'),
    moreActions: tailText(lang, 'More actions', '更多操作'),
    copyEnvRef: tailText(lang, 'Copy variable reference', '复制变量引用'),
};

	// Hover/title strings for toolbar and dialog actions. Kept separate from
	// button labels so short labels can still carry a fuller functional hint.
	const tips = {
    back: tailText(lang, toolsBackHintLabel('en'), toolsBackHintLabel('zh-Hans')),
    searchGit: tailText(lang, 'Search the system for the Git executable', '在系统中重新搜索 Git 可执行文件'),
    specifyGit: tailText(lang, 'Manually choose the Git executable', '手动选择 Git 可执行文件'),
    resetClient: tailText(lang, 'Clear the manual path and use automatic search', '清除手动路径并恢复自动搜索'),
    searchSvn: tailText(lang, 'Search the system for the SVN executable', '在系统中重新搜索 SVN 可执行文件'),
    specifySvn: tailText(lang, 'Manually choose the SVN executable', '手动选择 SVN 可执行文件'),
    installSvn: tailText(lang, 'Open the official SVN installation guide', '打开 SVN 官方安装说明页面'),
    syncConfig: tailText(lang, 'Sync virtual repository config with Hub', '与 Hub 同步虚拟仓库配置'),
    openRepo: tailText(lang, 'Open an existing virtual repository root', '打开本机已有虚拟仓库根目录'),
    newRepo: tailText(lang, 'Create a new virtual repository', '创建新的虚拟仓库'),
    moveRoot: tailText(lang, 'Move the repository to a new root directory', '将仓库迁移到新的根目录位置'),
    editConnection: tailText(lang, 'Edit the remote SSH connection', '编辑远程 SSH 连接信息'),
    startCoding: tailText(lang, 'Start a coding task at this repository root', '以当前仓库根目录启动编程任务'),
    refresh: tailText(lang, 'Refresh checkout and change status for all mappings', '刷新各映射的检出与变更状态'),
    syncWC: tailText(lang, 'Pull/update checked-out repositories (fast-forward only, initializes submodules)', '对已检出仓库执行 pull/update（仅快进，并初始化/更新子模块）'),
    commit: tailText(lang, 'Preview and commit local changes in checked-out repositories', '预览并提交已检出仓库的本地更改'),
    push: tailText(lang, 'Preview and push committed changes to remotes', '预览并推送已提交更改到远端'),
    commitPush: tailText(lang, 'Preview, commit local changes, then push', '预览后提交本地更改并推送到远端'),
    revert: tailText(lang, 'Preview and discard uncommitted tracked changes', '预览并丢弃未提交的已跟踪更改'),
    credentials: tailText(lang, 'Manage Git/SVN login credentials', '管理 Git/SVN 登录凭据'),
    deleteRepo: tailText(lang, 'Remove this repository from the list (files stay on disk)', '从列表移除此仓库（不删除磁盘文件）'),
    openRecent: tailText(lang, 'Open this virtual repository', '打开此虚拟仓库'),
    setLocalRoot: tailText(lang, 'Bind a local root directory for this repository', '为本机绑定仓库根目录'),
    reconnectRoot: tailText(lang, 'Reconnect the matching local root directory', '重新连接匹配的本机根目录'),
    expand: tailText(lang, 'Expand', '展开'),
    collapse: tailText(lang, 'Collapse', '折叠'),
    addGroup: tailText(lang, 'Create a virtual folder at this level', '在当前层级新建虚拟目录'),
    addRepo: tailText(lang, 'Add a Git/SVN/local directory mapping', '添加 Git/SVN/本地目录映射'),
    editNode: tailText(lang, 'Edit the selected folder or mapping', '编辑所选目录或映射'),
    removeNode: tailText(lang, 'Remove the selected folder or mapping', '删除所选目录或映射'),
    openFolder: tailText(lang, 'Open the mapped folder in the file manager', '在文件管理器中打开映射目录'),
    checkout: tailText(lang, 'Check out the remote repository into the mapped path', '将远程仓库检出到映射路径'),
    calcSize: tailText(lang, 'Count files and size for the local directory', '统计本地目录文件数与占用空间'),
    cancel: tailText(lang, 'Cancel and close', '取消并关闭'),
    save: tailText(lang, 'Save current changes', '保存当前更改'),
    chooseRoot: tailText(lang, 'Choose a local directory', '选择本机目录'),
    chooseDest: tailText(lang, 'Choose the destination directory', '选择目标目录'),
    testConn: tailText(lang, 'Test the remote SSH connection', '测试远程 SSH 连接'),
    testAndRepair: tailText(lang, 'Test the SSH connection; a newly entered password is saved on success', '测试 SSH 连接；成功时自动保存新填的密码'),
    createRemoteRoot: tailText(lang, 'Create the root directory on the remote server', '在远程服务器创建根目录'),
    inspectMigration: tailText(lang, 'Check whether the migration can proceed', '检查迁移是否可行'),
    migrateNow: tailText(lang, 'Start migration to the new root', '开始迁移到新根目录'),
    bindRoot: tailText(lang, 'Bind the chosen directory as the local root', '绑定所选目录为本机根目录'),
    previewOp: tailText(lang, 'Preview repositories that will be affected', '预览将受影响的仓库'),
    executeOp: tailText(lang, 'Confirm and run the operation', '确认并执行操作'),
    retryFailed: tailText(lang, 'Retry only the failed items', '仅重试失败项'),
    addCredential: tailText(lang, 'Add a repository credential', '新增仓库登录凭据'),
    editCredential: tailText(lang, 'Edit this credential', '编辑此凭据'),
    removeCredential: tailText(lang, 'Delete this credential', '删除此凭据'),
    addMachineMapping: tailText(lang, 'Add a machine/root mapping', '添加一个机器/根映射'),
    editMachineMapping: tailText(lang, 'Edit this mapping', '编辑此映射'),
    removeMachineMapping: tailText(lang, 'Remove this mapping (real files stay untouched)', '移除此映射（不删除真实文件）'),
    setDefaultMapping: tailText(lang, 'Make this mapping the default', '将此映射设为默认'),
    testMapping: tailText(lang, 'Test this mapping’s connection or path', '测试此映射的连接或路径'),
    codingTarget: tailText(lang, 'Choose the coding task target: local mappings start local coding, SSH mappings start remote coding', '选择编程任务的目标机器：本机映射启动本地开发，SSH 映射启动远程编程'),
    startLocalCoding: tailText(lang, 'Start a local coding agent at this computer root', '在此本机根目录启动本地编程 agent'),
    startRemoteCoding: tailText(lang, 'Start a remote coding agent at this SSH root', '在此 SSH 根目录启动远程编程 agent'),
    addGroupIn: tailText(lang, 'Create a virtual folder inside this one', '在此目录内新建虚拟目录'),
    addRepoIn: tailText(lang, 'Add a Git/SVN/local directory mapping inside this folder', '在此目录内添加 Git/SVN/本地目录映射'),
    editFolder: tailText(lang, 'Edit this virtual folder', '编辑此虚拟目录'),
    editMapping: tailText(lang, 'Edit this mapping', '编辑此映射'),
    nodeChanges: tailText(lang, 'Review working-tree changes for this mapping', '查看此映射的工作区变更'),
    rootMenu: tailText(lang, 'Virtual repository actions', '虚拟仓库操作'),
    addEnvMapping: tailText(lang, 'Bind an environment variable path to a machine mapping', '为指定机器映射绑定环境变量路径'),
    envMappingsJump: tailText(lang, 'Jump to the variable mappings section', '跳转到变量映射区域'),
    editEnvMapping: tailText(lang, 'Edit this variable mapping', '编辑此变量映射'),
    removeEnvMapping: tailText(lang, 'Remove this variable mapping', '移除此变量映射'),
};

    const [repos, setRepos] = useState<any[]>([]);
    const [repo, setRepo] = useState<VRepo | null>(null);
    const [selectedId, setSelectedId] = useState('');
	const [statuses, setStatuses] = useState<Record<string, NodeStatus>>({});
	const [changes, setChanges] = useState<RepositoryChanges | null>(null);
	const [changesNodeID, setChangesNodeID] = useState('');
	const [changesFilePath, setChangesFilePath] = useState('');
	const [changesLoading, setChangesLoading] = useState(false);
	    const [mode, setMode] = useState<'none' | 'repo' | 'group' | 'mapping' | 'credentials' | 'migration' | 'root-binding' | 'mapping-target' | 'coding-target' | 'env-mapping'>('none');
    const [draft, setDraft] = useState<any>({});
    // Create-on-provider panel inside the git mapping dialog: the panel owns
    // platform/credential/namespace/name; onCreated fills remote_url and the
    // credential so the user continues the normal mapping save.
    const [gitCreateOpen, setGitCreateOpen] = useState(false);
    const [gitCreateService, setGitCreateService] = useState('github');
    const [gitCreateNote, setGitCreateNote] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [git, setGit] = useState<ClientStatus | null>(null);
    const [svn, setSvn] = useState<ClientStatus | null>(null);
	const [vcsClientAction, setVcsClientAction] = useState<VCSClientAction>('');
	const [credentials, setCredentials] = useState<Credential[]>([]);
	const [accountCredentials, setAccountCredentials] = useState<AccountCredential[]>([]);
	const [credentialBindings, setCredentialBindings] = useState<Record<string, string>>({});
	const [envFilterMappingID, setEnvFilterMappingID] = useState<string>('all');
	const [copiedEnvKey, setCopiedEnvKey] = useState<string>('');
	const [credentialReturnToMapping, setCredentialReturnToMapping] = useState(false);
	const [mappingDraftBeforeCredentials, setMappingDraftBeforeCredentials] = useState<Record<string, unknown> | null>(null);
	const [operation, setOperation] = useState<{ action: 'sync' | 'commit' | 'push' | 'commit_push' | 'revert'; message: string; preview?: any } | null>(null);
    const [operationResult, setOperationResult] = useState<any>(null);
	const [operationResultPage, setOperationResultPage] = useState(1);
	const [operationCancelPending, setOperationCancelPending] = useState(false);
    const [retryNodeIds, setRetryNodeIds] = useState<string[]>([]);
    const [directoryStats, setDirectoryStats] = useState<any>(null);
    const [expanded, setExpanded] = useState<Record<string, boolean>>({});
	    const [remoteConnection, setRemoteConnection] = useState<any>(null);
	const remoteConnectionVerified = remoteConnectionStatusVerified(remoteConnection);
		const [migrationDestination, setMigrationDestination] = useState('');
		const [migrationPreview, setMigrationPreview] = useState<RootMigrationPreview | null>(null);
		const [migrationComplete, setMigrationComplete] = useState(false);
		const [rootBindingDestination, setRootBindingDestination] = useState('');
    const [startingRepositoryID, setStartingRepositoryID] = useState('');
	const [startingCodingMappingID, setStartingCodingMappingID] = useState('');
	const [openingRepositoryKey, setOpeningRepositoryKey] = useState('');
	const [repositoryQuery, setRepositoryQuery] = useState('');
	const deferredRepositoryQuery = useDeferredValue(repositoryQuery);
	const [removedRepositoryIDs, setRemovedRepositoryIDs] = useState<Set<string>>(() => new Set());
	const [menu, setMenu] = useState<VRepoMenuState | null>(null);
	const [menuHeight, setMenuHeight] = useState(0);
	const [syncStatus, setSyncStatus] = useState<'idle' | 'syncing' | 'success' | 'conflict' | 'error'>('idle');
	const [syncMessage, setSyncMessage] = useState('');
	const [backgroundSyncPending, setBackgroundSyncPending] = useState(false);
	const [backgroundSyncStateReady, setBackgroundSyncStateReady] = useState(false);
	const [backgroundSyncPhase, setBackgroundSyncPhase] = useState<BackgroundSyncPhase>('idle');
	const [backgroundSyncDetail, setBackgroundSyncDetail] = useState('');
	const [backgroundSyncRepairRepositoryID, setBackgroundSyncRepairRepositoryID] = useState('');
	const [backgroundSyncNextRetryAt, setBackgroundSyncNextRetryAt] = useState('');
	const [checkoutNodeID, setCheckoutNodeID] = useState('');
	const [machineMappings, setMachineMappings] = useState<MachineMapping[]>([]);
	const [machineMappingsLoaded, setMachineMappingsLoaded] = useState(false);
	const [activeMappingID, setActiveMappingID] = useState('');
	    const [selectingRoot, setSelectingRoot] = useState(false);
	const [draggedNodeID, setDraggedNodeID] = useState('');
	const [dropTargetID, setDropTargetID] = useState<string | null>(null);
	const operationResultRef = useRef<any>(null);
	const busyRef = useRef(false);
	const credentialSaveInFlightRef = useRef(false);
	const credentialDeleteInFlightRef = useRef(false);
	const credentialManagerRequestRef = useRef(0);
	const mappingCredentialRequestRef = useRef(0);
	const credentialBindingsRequestRef = useRef(0);
	const repositoryDeletionRef = useRef(false);
	const checkoutInFlightRef = useRef(false);
	const vcsClientActionRef = useRef<VCSClientAction>('');
	const vcsClientStatusRequestRef = useRef<Record<VCSClientKind, number>>({ git: 0, svn: 0 });
    const codingTaskStartingRef = useRef(false);
	const directoryPickerOpenRef = useRef(false);
	const operationPreviewRequestRef = useRef(0);
	const operationStartingRef = useRef(false);
	const operationItemsLoadingRef = useRef(false);
	const operationFullResultJobRef = useRef('');
	const operationRefreshRequestRef = useRef(0);
	const statusInspectionRequestRef = useRef(0);
	const changesRequestRef = useRef(0);
	const repositorySessionRef = useRef(0);
	const machineMappingsRequestRef = useRef(0);
	const recentRepositoriesRequestRef = useRef(0);
	const directoryStatsRequestRef = useRef(0);
	const directoryStatsTargetRef = useRef('');
		const remoteConnectionRequestRef = useRef(0);
		const menuRef = useRef<HTMLDivElement | null>(null);
		const menuFirstItemRef = useRef<HTMLButtonElement | null>(null);
	const workspaceMountedRef = useRef(false);
	const backgroundSyncRequestRef = useRef(0);
	const copyFeedbackTimerRef = useRef<number | null>(null);

	useEffect(() => {
		workspaceMountedRef.current = true;
		return () => {
			workspaceMountedRef.current = false;
			if (copyFeedbackTimerRef.current !== null) {
				window.clearTimeout(copyFeedbackTimerRef.current);
				copyFeedbackTimerRef.current = null;
			}
			// Let an already-dispatched inspection finish harmlessly without writing
			// into a workspace that has since been removed from the tree.
			operationRefreshRequestRef.current += 1;
			statusInspectionRequestRef.current += 1;
		};
	}, []);

	const applyBackgroundSyncStatus = (payload: unknown) => {
		if (!payload || typeof payload !== 'object') {
			if (typeof payload === 'boolean') {
				setBackgroundSyncPending(payload);
				setBackgroundSyncPhase(payload ? 'running' : 'idle');
				if (!payload) {
					setBackgroundSyncDetail('');
					setBackgroundSyncRepairRepositoryID('');
					setBackgroundSyncNextRetryAt('');
				}
			}
			return;
		}
		const status = payload as { pending?: unknown; phase?: unknown; message?: unknown; repair_repository_id?: unknown; next_retry_at?: unknown };
		let pending = status.pending === true;
		const phaseRaw = String(status.phase || '').trim();
		const phase: BackgroundSyncPhase = BACKGROUND_SYNC_PHASES.has(phaseRaw)
			? phaseRaw as BackgroundSyncPhase
			: (pending ? 'running' : 'idle');
		// Mirror backend snapshot coherence: UI-blocking phases always disable the
		// button; wait/fail/conflict never do — even if a transitional event races.
		if (phase === 'queued' || phase === 'running') pending = true;
		else if (phase === 'retry_wait' || phase === 'failed' || phase === 'conflict') pending = false;
		setBackgroundSyncPending(pending);
		setBackgroundSyncPhase(phase);
		setBackgroundSyncDetail(String(status.message || '').trim());
		setBackgroundSyncRepairRepositoryID(typeof status.repair_repository_id === 'string' ? status.repair_repository_id.trim() : '');
		setBackgroundSyncNextRetryAt(String(status.next_retry_at || '').trim());
	};

	const parseBackgroundSyncStatusPayload = (raw: unknown): { status: unknown; pending: boolean } => {
		if (typeof raw === 'string') {
			try {
				const status = JSON.parse(raw);
				return { status, pending: status?.pending === true };
			} catch {
				return { status: { pending: false, phase: 'idle' }, pending: false };
			}
		}
		if (raw && typeof raw === 'object') {
			return { status: raw, pending: (raw as { pending?: unknown }).pending === true };
		}
		return { status: { pending: false, phase: 'idle' }, pending: false };
	};

	useEffect(() => {
		const backend = app();
		let unsubscribe: (() => void) | undefined;
		try {
			// Subscribe before reading the initial state. Otherwise a scheduled sync
			// can begin after the read has taken its snapshot but before this page is
			// listening, which incorrectly re-enables the manual button.
			unsubscribe = EventsOn('virtual-repository:background-sync', (payload: unknown) => {
				if (!workspaceMountedRef.current || !payload || typeof payload !== 'object') return;
				// A live event is newer than the startup query. Prevent a late
				// false response from re-enabling the manual button mid-sync.
				backgroundSyncRequestRef.current += 1;
				applyBackgroundSyncStatus(payload);
				setBackgroundSyncStateReady(true);
			});
		} catch { /* The initial query below keeps the control usable if events are unavailable. */ }
		const requestID = ++backgroundSyncRequestRef.current;
		const loadStatus = async () => {
			try {
				if (typeof backend?.GetVirtualRepositoryBackgroundSyncStatus === 'function') {
					const raw = await backend.GetVirtualRepositoryBackgroundSyncStatus();
					if (!workspaceMountedRef.current || requestID !== backgroundSyncRequestRef.current) return;
					applyBackgroundSyncStatus(parseBackgroundSyncStatusPayload(raw).status);
					setBackgroundSyncStateReady(true);
					return;
				}
				const pending = await backend?.IsVirtualRepositoryBackgroundSyncPending?.();
				if (!workspaceMountedRef.current || requestID !== backgroundSyncRequestRef.current) return;
				applyBackgroundSyncStatus(pending === true);
				setBackgroundSyncStateReady(true);
			} catch {
				if (workspaceMountedRef.current && requestID === backgroundSyncRequestRef.current) setBackgroundSyncStateReady(true);
			}
		};
		void loadStatus();
		return unsubscribe;
	}, []);

	useEffect(() => {
		if (!backgroundSyncPending) return;
		const backend = app();
		const getStatus = backend?.GetVirtualRepositoryBackgroundSyncStatus;
		const getPending = backend?.IsVirtualRepositoryBackgroundSyncPending;
		if (typeof getStatus !== 'function' && typeof getPending !== 'function') return;
		let disposed = false;
		let timer: number | undefined;
		const check = async () => {
			const requestID = backgroundSyncRequestRef.current;
			try {
				if (typeof getStatus === 'function') {
					const raw = await getStatus();
					if (disposed || !workspaceMountedRef.current || requestID !== backgroundSyncRequestRef.current) return;
					const parsed = parseBackgroundSyncStatusPayload(raw);
					applyBackgroundSyncStatus(parsed.status);
					setBackgroundSyncStateReady(true);
					if (parsed.pending) timer = window.setTimeout(() => { void check(); }, 1000);
					return;
				}
				const pending = await getPending();
				// A newer event or busy response is authoritative. Do not let this
				// older poll re-enable the manual action over a newly queued sync.
				if (disposed || !workspaceMountedRef.current || requestID !== backgroundSyncRequestRef.current) return;
				applyBackgroundSyncStatus(pending === true);
				setBackgroundSyncStateReady(true);
				if (pending === true) timer = window.setTimeout(() => { void check(); }, 1000);
			} catch {
				// Events normally provide the immediate completion signal. If an event
				// was lost, keep checking rather than leaving the manual action disabled.
				if (!disposed) timer = window.setTimeout(() => { void check(); }, 2000);
			}
		};
		// Do not query in the same turn as a busy response: let the queued job
		// establish its backend-visible state first.
		timer = window.setTimeout(() => { void check(); }, 1000);
		return () => {
			disposed = true;
			if (timer !== undefined) window.clearTimeout(timer);
		};
	}, [backgroundSyncPending]);

    const operationRunning = operationResult?.status === 'running';
	const operationItems: any[] = Array.isArray(operationResult?.items) ? operationResult.items : [];
	const operationResultPageCount = Math.max(1, Math.ceil(operationItems.length / OPERATION_RESULT_PAGE_SIZE));
	const operationResultPageSafe = Math.min(operationResultPage, operationResultPageCount);
	const visibleOperationItems = operationItems.length > OPERATION_RESULT_PAGE_SIZE
		? operationItems.slice((operationResultPageSafe - 1) * OPERATION_RESULT_PAGE_SIZE, operationResultPageSafe * OPERATION_RESULT_PAGE_SIZE)
		: operationItems;
	useEffect(() => { setOperationResultPage(1); }, [operationResult?.job_id]);
	useEffect(() => {
		if (operationResultPage > operationResultPageCount) setOperationResultPage(operationResultPageCount);
	}, [operationResultPage, operationResultPageCount]);
    const mutationLocked = busy || operationRunning;
    busyRef.current = busy;

	const backgroundStatusVisible = backgroundSyncPhase === 'retry_wait' || backgroundSyncPhase === 'failed' || backgroundSyncPhase === 'conflict';
	const syncButtonLabel = syncStatus === 'syncing'
		? text.syncing
		: !backgroundSyncStateReady
			? text.checkingSync
			: backgroundSyncPending
				? text.backgroundSyncing
				: text.syncNow;
	const formatBackgroundSyncDetail = () => {
		const detail = localizeVRepoError(backgroundSyncDetail, isZh);
		const sep = (typeof isZh === 'string' ? (normalizeLang(isZh) === 'zh-Hans' || normalizeLang(isZh) === 'zh-Hant') : !!isZh) ? '：' : ': ';
		if (backgroundSyncPhase === 'retry_wait') {
			const when = backgroundSyncNextRetryAt ? (() => { try { return formatVRepoDateTime(backgroundSyncNextRetryAt); } catch { return backgroundSyncNextRetryAt; } })() : '';
			const base = detail ? `${text.backgroundSyncRetry}${sep}${detail}` : text.backgroundSyncRetry;
			return when ? `${base} · ${when}` : base;
		}
		if (backgroundSyncPhase === 'failed') {
			return detail ? `${text.backgroundSyncFailed}${sep}${detail}` : text.backgroundSyncFailed;
		}
		if (backgroundSyncPhase === 'conflict') {
			return detail ? `${text.backgroundSyncConflict}${sep}${detail}` : text.backgroundSyncConflict;
		}
		return detail;
	};
	const syncStatusBannerClass = syncStatus === 'idle'
		? (backgroundSyncPending ? 'syncing' : backgroundSyncPhase === 'retry_wait' ? 'retry' : backgroundSyncPhase === 'failed' || backgroundSyncPhase === 'conflict' ? 'error' : 'syncing')
		: syncStatus;
	const syncStatusBannerText = syncStatus === 'syncing'
		? text.syncing
		: !backgroundSyncStateReady
			? text.checkingSync
			: backgroundSyncPending
				? text.backgroundSyncing
				: backgroundStatusVisible
					? formatBackgroundSyncDetail()
					: (syncMessage || text.syncReady);
	const backgroundSyncRepairRepository = useMemo(() => {
		if (backgroundSyncPhase !== 'retry_wait' && backgroundSyncPhase !== 'failed') return null;
		if (backgroundSyncRepairRepositoryID) {
			return repos.find((item) => item?.remote && String(item?.id || '').trim() === backgroundSyncRepairRepositoryID) || null;
		}
		// Compatibility for desktop builds predating repair_repository_id. Avoid
		// guessing when duplicate display names exist; the repair action must
		// always target one known remote endpoint.
		const message = backgroundSyncDetail.trim();
		// Sync failures identify the unavailable repository as
		// `read virtual repository "name" for sync: ...`. Only offer repair for
		// a known remote entry, so a generic Hub or local-root problem never opens
		// an unrelated connection editor.
		const match = /read virtual repository\s+["“]([^"”]+)["”]\s+for sync:/i.exec(message);
		if (!match) return null;
		const name = match[1].trim();
		const matches = repos.filter((item) => item?.remote && String(item?.name || '').trim() === name);
		return matches.length === 1 ? matches[0] : null;
	}, [backgroundSyncDetail, backgroundSyncPhase, backgroundSyncRepairRepositoryID, repos]);
	const openBackgroundSyncRepair = () => {
		const target = backgroundSyncRepairRepository;
		if (!target || mutationLocked) return;
		setRemoteConnection(null);
		// The recent-repository index deliberately omits the remote manifest's
		// revision. Saving that list entry after a successful repair therefore
		// fails the backend compare-and-swap check. Connection repair only needs
		// a probe, so keep this draft separate from a saveable repository edit.
		setDraft({ ...target, location: 'remote', repair_only: true, ssh_host: target.remote?.host || '', ssh_port: target.remote?.port || 22, ssh_user: target.remote?.user || '', ssh_password: '' });
		setMode('repo');
	};
	const clearBackgroundSyncRepairForRepository = (repositoryID: unknown) => {
		if (String(repositoryID || '').trim() !== backgroundSyncRepairRepositoryID) return;
		setBackgroundSyncRepairRepositoryID('');
		setBackgroundSyncDetail('');
		setBackgroundSyncNextRetryAt('');
		setBackgroundSyncPhase('idle');
	};

	// The recent list can become large on shared workstations. Prepare its search
	// text and mapping count only when the backend data changes, then defer the
	// filtering work so an input event is never held up by a long list render.
	const repositoryRecords = useMemo(() => repos.filter((item) => !removedRepositoryIDs.has(String(item?.id || '').trim())).map((item, index) => ({
		item,
		key: String(item?.id || item?.root_path || `repository-${index}`),
		searchText: [item?.name, item?.root_path, item?.remote?.host, item?.remote?.user]
			.map((value) => String(value || '').toLocaleLowerCase())
			.join('\u0000'),
		mappingCount: Array.isArray(item?.nodes)
			? item.nodes.reduce((count: number, node: VRepoNode) => count + Number(Boolean(node.repository)), 0)
			: 0,
	})), [repos, removedRepositoryIDs]);

	const filteredRepositories = useMemo(() => {
		const query = deferredRepositoryQuery.trim().toLocaleLowerCase();
		return query ? repositoryRecords.filter((record) => record.searchText.includes(query)) : repositoryRecords;
	}, [repositoryRecords, deferredRepositoryQuery]);

	const repositoryList = repositoryRecords.length ? <aside className="vrepo-repository-list" aria-label={text.repositoryList}>
		<div className="vrepo-repository-list__head"><strong>{text.repositoryList}</strong><span aria-live="polite">{filteredRepositories.length} {text.repositoryCount}</span></div>
		<label className="vrepo-repository-list__search"><span className="sr-only">{text.searchRepositories}</span><input value={repositoryQuery} onChange={(event) => setRepositoryQuery(event.target.value)} placeholder={text.searchRepositories} /></label>
		<div className="vrepo-repository-list__items">
			{filteredRepositories.map(({ item, key: itemKey, mappingCount }) => {
				const opening = openingRepositoryKey === itemKey;
				const active = !!repo && (repo.id === item.id || (!repo.id && repo.root_path === item.root_path));
					return <div className="vrepo-repository-list__record" key={itemKey} onContextMenu={(event) => (item.unbound || item.root_repair) ? event.preventDefault() : openRepositoryContextMenu(event, item, itemKey)}>
						<button className={`vrepo-repository-list__item${active ? ' is-active' : ''}`} type="button" title={`${tips.openRecent}${item.name ? ` · ${item.name}` : ''}`} data-vrepo-repository-key={itemKey} aria-pressed={active} aria-haspopup="menu" aria-expanded={menu?.key === itemKey} disabled={!!openingRepositoryKey || selectingRoot || mutationLocked || item.unbound || item.root_repair} onClick={() => void openRecentRepository(item)} onKeyDown={(event) => {
							if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return;
							event.preventDefault();
							const bounds = event.currentTarget.getBoundingClientRect();
							if (!item.unbound && !item.root_repair) openRepositoryContextMenu(event, item, itemKey, { x: bounds.left + Math.min(bounds.width / 2, 40), y: bounds.top + Math.min(bounds.height, 36) });
						}}>
						<span className="vrepo-repository-list__item-name"><strong>{item.name}</strong><span className="vrepo-repository-list__item-label"><em>{item.remote ? text.remoteRepository : text.localRepository}</em>{item.unbound || item.root_repair ? <span className="vrepo-repository-list__unavailable" role="status">{text.locationUnavailable}</span> : null}</span></span>
						<span className="vrepo-repository-list__item-path">{opening ? text.loading : item.unbound ? text.locationUnavailableHint : item.root_repair ? text.rootRepairListHint : item.remote ? `${item.remote.user}@${item.remote.host}` : item.root_path}</span>
						<span className="vrepo-repository-list__item-meta">{mappingCount} {text.mappings}</span>
					</button>
					{!(item.unbound || item.root_repair) ? <button type="button" className="vrepo-repository-list__more" aria-label={text.moreActions} title={text.moreActions} disabled={!!openingRepositoryKey || selectingRoot || mutationLocked} onClick={(event) => { event.stopPropagation(); const bounds = event.currentTarget.getBoundingClientRect(); openRepositoryContextMenu(event, item, itemKey, { x: bounds.right - 24, y: bounds.bottom + 4 }); }}>···</button> : null}
					{item.unbound || item.root_repair ? <button type="button" className="vrepo-repository-list__task secondary" title={item.root_repair ? tips.reconnectRoot : tips.setLocalRoot} disabled={mutationLocked || selectingRoot} onClick={() => openRootBinding(item)}>{item.root_repair ? text.reconnectLocalRoot : text.setLocalRoot}</button> : null}
				</div>;
			})}
			{!filteredRepositories.length ? <p className="vrepo-repository-list__empty" role="status">{text.noSearchResults}</p> : null}
		</div>
	</aside> : null;

	const setActiveRepository = (nextRepository: VRepo, resetTreeState = false) => {
		repositorySessionRef.current += 1;
		changesRequestRef.current += 1;
		setChanges(null);
		setChangesNodeID('');
		setChangesFilePath('');
		setChangesLoading(false);
		if (resetTreeState) {
			setExpanded({});
			setDraggedNodeID('');
			setDropTargetID(null);
		}
		setRepo(nextRepository);
	};

	const repositoryIDsMatch = (left: unknown, right: unknown) => String(left || '').trim() === String(right || '').trim();

	// Clamp against the fixed menu width immediately, then correct the vertical
	// position once the real height has been measured after mount.
	const clampMenuPosition = (position: { x: number; y: number }, estimatedHeight: number) => ({
		x: Math.max(8, Math.min(position.x, window.innerWidth - vrepoMenuWidth - 8)),
		y: Math.max(8, Math.min(position.y, Math.max(8, window.innerHeight - estimatedHeight - 8))),
	});

	const estimateMenuHeight = (items: VRepoMenuItem[]) =>
		52 + items.reduce((height, item) => height + (item.separatorBefore ? 9 : 33), 0) + 8;

	const openRepositoryContextMenu = (event: { preventDefault: () => void; clientX?: number; clientY?: number }, item: any, key: string, position?: { x: number; y: number }) => {
		event.preventDefault();
		if (repositoryDeletionRef.current || mutationLocked || selectingRoot) return;
		const needsRootReady = Boolean(item?.unbound || item?.root_repair);
		const rootNotReadyTip = tailText(lang, 'Bind or repair this virtual repository root first', '请先绑定或修复此虚拟仓库根目录');
		const items: VRepoMenuItem[] = [
			{
				id: 'start-coding',
				label: text.startCodingTask,
				title: needsRootReady ? rootNotReadyTip : tips.startCoding,
				icon: 'terminal',
				disabled: !!startingRepositoryID || needsRootReady,
				onSelect: () => void startCodingTask(item),
			},
			{
				id: 'machine-mapping',
				label: text.machineMappingMenu,
				title: needsRootReady ? rootNotReadyTip : tips.addMachineMapping,
				icon: 'server',
				separatorBefore: true,
				disabled: needsRootReady,
				onSelect: () => void openRepositoryScopedDialog(item, 'mapping-target'),
			},
			{
				id: 'env-mapping',
				label: text.envMappingMenu,
				title: needsRootReady ? rootNotReadyTip : tips.addEnvMapping,
				icon: 'variable',
				disabled: needsRootReady,
				onSelect: () => void openRepositoryScopedDialog(item, 'env-mapping'),
			},
			{
				id: 'move-root',
				label: text.moveRoot,
				title: needsRootReady ? rootNotReadyTip : tips.moveRoot,
				icon: 'move',
				separatorBefore: true,
				disabled: needsRootReady,
				onSelect: () => void openRepositoryScopedDialog(item, 'migration'),
			},
			{
				id: 'delete-repository',
				label: text.deleteRepository,
				title: tips.deleteRepo,
				icon: 'trash',
				danger: true,
				separatorBefore: true,
				className: 'vrepo-repository-menu__delete',
				onSelect: () => void deleteRecentRepository(item),
			},
		];
		const anchor = position || { x: event.clientX ?? 0, y: event.clientY ?? 0 };
		setMenu({
			key,
			heading: text.repositoryList,
			name: String(item?.name || ''),
			items,
			...clampMenuPosition(anchor, estimateMenuHeight(items)),
			restore: () => {
				window.requestAnimationFrame(() => {
					Array.from(document.querySelectorAll<HTMLElement>('[data-vrepo-repository-key]'))
						.find((entry) => entry.dataset.vrepoRepositoryKey === key)
						?.focus();
				});
			},
		});
	};

	const closeMenu = (restoreFocus = false) => {
		const restore = menu?.restore;
		setMenu(null);
		if (restoreFocus && restore) restore();
	};

	const loadRecent = useCallback(async () => {
		const backend = app();
		if (!backend?.ListVirtualRepositories) return;
		const requestID = ++recentRepositoriesRequestRef.current;
		try {
			const recent = parseJSON(await backend.ListVirtualRepositories(), []);
			if (requestID === recentRepositoriesRequestRef.current) {
				setRepos(recent);
				// A deleted entry stays hidden while a lagging index read can still
				// return it. Once a read confirms it is gone, release the temporary
				// tombstone so reopening the same root can appear in the future.
				const returnedIDs = new Set(recent.map((item: any) => String(item?.id || '').trim()).filter(Boolean));
				setRemovedRepositoryIDs((current) => {
					const pending = Array.from(current).filter((id) => returnedIDs.has(id));
					return pending.length === current.size ? current : new Set(pending);
				});
			}
		} catch (e: any) {
			if (requestID === recentRepositoriesRequestRef.current) setError(String(e?.message || e));
		}
	}, []);

	const loadMachineMappings = useCallback(async (repositoryId?: string) => {
		const requestID = ++machineMappingsRequestRef.current;
		if (!repositoryId) { setMachineMappings([]); setMachineMappingsLoaded(true); return; }
		const backend = app();
		if (typeof backend?.ListVirtualRepositoryMappings !== 'function') {
			if (requestID === machineMappingsRequestRef.current) { setMachineMappings([]); setMachineMappingsLoaded(true); }
			return;
		}
		try {
			const list = parseMachineMappings(await backend.ListVirtualRepositoryMappings(repositoryId), 'List repository mappings');
			if (requestID === machineMappingsRequestRef.current) { setMachineMappings(list); setMachineMappingsLoaded(true); }
		} catch {
			if (requestID === machineMappingsRequestRef.current) { setMachineMappings([]); setMachineMappingsLoaded(true); }
		}
	}, []);

	// Reload the mapping list whenever the open repository changes; the mapping
	// switcher always starts at the repository's default mapping. Clear the list
	// first so the previous repository's mappings never render against the new one.
	useEffect(() => {
		setActiveMappingID('');
		setMachineMappings([]);
		setMachineMappingsLoaded(false);
		void loadMachineMappings(repo?.id);
	}, [repo?.id, loadMachineMappings]);

	// The active mapping drives status refresh, changes, checkout and repository
	// operations. It defaults to the repository's default mapping; a stale
	// selection (for example after a removal) falls back to it.
	const activeMapping = useMemo(() => {
		if (!machineMappings.length) return undefined;
		return machineMappings.find((mapping) => mapping.id === activeMappingID)
			|| machineMappings.find((mapping) => mapping.is_default)
			|| machineMappings[0];
	}, [machineMappings, activeMappingID]);
	const activeMappingIsRemote = activeMapping ? activeMapping.kind === 'remote_ssh' : !!repo?.remote;
	// May be a remote SSH path. Use localPickerStartPath for the native folder picker.
	const activeMappingRootPath = activeMapping?.kind === 'local' ? activeMapping.root_path : (activeMapping?.root_path || repo?.root_path || '');
	const localPickerStartPath = localMappingRootPath(activeMapping)
		|| localMappingRootPath(machineMappings.find((mapping) => localMappingRootPath(mapping)))
		|| (repo?.remote ? '' : String(repo?.root_path || '').trim());

	const runRepositorySync = async (initialResolutions: Record<string, string> = {}) => {
		if (syncStatus === 'syncing' || backgroundSyncPending || !backgroundSyncStateReady) return;
		const backend = app();
		if (!backend?.SyncVirtualRepositories) {
			setSyncStatus('error');
			setSyncMessage(text.syncUnavailable);
			return;
		}
		setSyncStatus('syncing');
		setSyncMessage('');
		try {
			let resolutions = initialResolutions;
			for (;;) {
				const result = parseRequiredJSON<any>(await backend.SyncVirtualRepositories(JSON.stringify(resolutions)), 'Virtual repository sync');
				if (result?.status === 'busy') {
					// The backend received a click in the narrow interval before its
					// background-sync event reached this page. Mirror that authoritative
					// state immediately. Invalidate any older initial/poll response that
					// may otherwise re-enable the button before the completion event.
					backgroundSyncRequestRef.current += 1;
					applyBackgroundSyncStatus({ pending: true, phase: 'running', message: result?.message || '' });
					setSyncStatus('idle');
					setSyncMessage('');
					return;
				}
				// The backend clears a failed/retry background state as soon as a
				// manual sync takes over. Mirror that acknowledgement here as well:
				// an older desktop can lose the accompanying Wails event, which used
				// to leave a stale repair button beside a successful manual sync.
				applyBackgroundSyncStatus({ pending: false, phase: 'idle' });
				if (result?.status === 'success') {
					setSyncStatus('success');
					setSyncMessage(result?.last_synced_at ? `${text.syncSuccess} · ${formatVRepoDateTime(result.last_synced_at)}` : text.syncSuccess);
					await loadRecent();
					// Remote mappings arrive through Hub sync; refresh them too.
					if (repo?.id) void loadMachineMappings(repo.id);
					return;
				}
				if (result?.status !== 'conflict') throw new Error(result?.message || 'Virtual repository sync returned an invalid status');
				const conflicts = Array.isArray(result.conflicts) ? result.conflicts : [];
				// Pure Hub revision race after the backend's bounded retries.
				// Prefer structured reason; empty conflicts remains a fallback for older backends.
				if (result?.reason === 'revision_race' || !conflicts.length) {
					setSyncStatus('error');
					setSyncMessage(localizeVRepoError(result?.message || text.syncConflict, isZh));
					return;
				}
				const next = { ...resolutions };
				for (const conflict of conflicts) {
					const name = String(conflict?.name || conflict?.id || text.syncConflict);
					const keepLocal = await showConfirm(text.syncConflictMessage.replace('{name}', name), text.syncConflict, { confirmText: text.useLocal, cancelText: text.useCloud, confirmVariant: 'danger' });
					if (keepLocal) { next[String(conflict.id)] = 'local'; continue; }
					if (String(conflict.kind) === 'repository') {
						const useCloud = await showConfirm(text.syncConflictCloud, text.syncConflict, { confirmText: text.useCloud, cancelText: text.keepCopy });
						next[String(conflict.id)] = useCloud ? 'cloud' : 'copy';
					} else {
						next[String(conflict.id)] = 'cloud';
					}
				}
				resolutions = next;
			}
		} catch (e: any) {
			setSyncStatus('error');
			setSyncMessage(localizeVRepoError(e, isZh));
		}
	};

	const deleteRecentRepository = async (item: any) => {
		if (repositoryDeletionRef.current || busyRef.current || operationResultRef.current?.status === 'running') return;
		const id = String(item?.id || '').trim();
		closeMenu();
		if (!id) {
			setError(tailText(lang, 'This virtual repository has no identifier and cannot be removed from the list.', '该虚拟仓库缺少标识，无法从列表中删除。'));
			return;
		}
		repositoryDeletionRef.current = true;
		const name = String(item?.name || id);
		const confirmed = await showConfirm(text.deleteRepositoryConfirm.replace('{name}', name), text.deleteRepository, {
			confirmText: text.remove,
			cancelText: text.cancel,
			confirmVariant: 'danger',
		});
		if (!confirmed || busyRef.current || operationResultRef.current?.status === 'running') {
			repositoryDeletionRef.current = false;
			return;
		}
		busyRef.current = true;
		setBusy(true);
		setError('');
		try {
			const backend = app();
			if (!backend?.DeleteVirtualRepository) {
				throw new Error(tailText(lang, 'Deleting virtual repositories is not supported by this version.', '当前版本不支持删除虚拟仓库。'));
			}
			await backend.DeleteVirtualRepository(id);
			setRemovedRepositoryIDs((current) => new Set(current).add(id));
			const deletingActiveRepository = repositoryIDsMatch(repo?.id, id);
			if (deletingActiveRepository) {
				repositorySessionRef.current += 1;
				setRepo(null);
				setSelectedId('');
				setStatuses({});
				setDirectoryStats(null);
				setCredentialBindings({});
			}
			setRepos((current) => current.filter((candidate) => !repositoryIDsMatch(candidate?.id, id)));
			void loadRecent();
		} catch (e: any) {
			setError(errorMessage(e));
		} finally {
			repositoryDeletionRef.current = false;
			busyRef.current = false;
			setBusy(false);
		}
	};

	useEffect(() => {
		if (!menu) { setMenuHeight(0); return; }
		const focusID = window.setTimeout(() => menuFirstItemRef.current?.focus(), 0);
		const dismiss = (event: MouseEvent) => {
			if (!menuRef.current?.contains(event.target as Node)) closeMenu();
		};
		const onKeyDown = (event: KeyboardEvent) => {
			if (event.key === 'Escape') {
				event.preventDefault();
				closeMenu(true);
				return;
			}
			if (event.key === 'Tab') { closeMenu(); return; }
			if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp' && event.key !== 'Home' && event.key !== 'End') return;
			const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)') || []);
			if (!items.length) return;
			event.preventDefault();
			const currentIndex = items.indexOf(document.activeElement as HTMLButtonElement);
			let nextIndex = currentIndex;
			if (event.key === 'Home') nextIndex = 0;
			else if (event.key === 'End') nextIndex = items.length - 1;
			else if (event.key === 'ArrowDown') nextIndex = currentIndex < 0 ? 0 : Math.min(items.length - 1, currentIndex + 1);
			else nextIndex = currentIndex < 0 ? items.length - 1 : Math.max(0, currentIndex - 1);
			items[nextIndex]?.focus();
		};
		window.addEventListener('mousedown', dismiss, true);
		window.addEventListener('keydown', onKeyDown, true);
		return () => {
			window.clearTimeout(focusID);
			window.removeEventListener('mousedown', dismiss, true);
			window.removeEventListener('keydown', onKeyDown, true);
		};
	}, [menu]);

	// Correct the provisional vertical clamp with the menu's real rendered height.
	useLayoutEffect(() => {
		if (!menu || !menuRef.current) return;
		const measured = menuRef.current.offsetHeight;
		if (measured && measured !== menuHeight) setMenuHeight(measured);
	}, [menu, menuHeight]);

    const loadSVN = useCallback(async (search = false) => {
        const backend = app();
        if (!backend) return;
		const requestID = ++vcsClientStatusRequestRef.current.svn;
        try {
            const raw = search && backend.SearchVCSClient ? await backend.SearchVCSClient('svn') : await backend.GetVCSClientStatus?.('svn');
			if (requestID === vcsClientStatusRequestRef.current.svn) setSvn(parseJSON(raw, { kind: 'svn', available: false }));
        } catch (e: any) { if (requestID === vcsClientStatusRequestRef.current.svn) { setSvn({ kind: 'svn', available: false, error: String(e?.message || e) }); setError(String(e?.message || e)); } }
    }, []);

    const loadGit = useCallback(async (search = false) => {
        const backend = app();
        if (!backend) return;
		const requestID = ++vcsClientStatusRequestRef.current.git;
        try {
            const raw = search && backend.SearchVCSClient ? await backend.SearchVCSClient('git') : await backend.GetVCSClientStatus?.('git');
			if (requestID === vcsClientStatusRequestRef.current.git) setGit(parseJSON(raw, { kind: 'git', available: false }));
        } catch (e: any) { if (requestID === vcsClientStatusRequestRef.current.git) { setGit({ kind: 'git', available: false, error: String(e?.message || e) }); setError(String(e?.message || e)); } }
    }, []);

	const loadAccountCredentials = useCallback(async () => {
		try {
			const raw = await app()?.ListVirtualRepositoryAccountCredentials?.();
			setAccountCredentials(parseAccountCredentials(raw));
		} catch {
			setAccountCredentials([]);
		}
	}, []);

    useEffect(() => { void loadRecent(); void loadGit(); void loadSVN(); void loadAccountCredentials(); }, [loadAccountCredentials, loadGit, loadRecent, loadSVN]);

	const pickLocalDirectory = async (initialPath: string) => {
		if (directoryPickerOpenRef.current) return '';
		directoryPickerOpenRef.current = true;
		setSelectingRoot(true);
		setError('');
		try {
			return (await app()?.SelectVirtualRepositoryRoot?.(String(initialPath || '').trim())) || '';
		} catch (e: any) {
			setError(errorMessage(e));
			return '';
		} finally {
			directoryPickerOpenRef.current = false;
			setSelectingRoot(false);
		}
	};

	const selectRoot = async () => {
		const path = await pickLocalDirectory(String(draft.root_path || '').trim() || localPickerStartPath);
		if (path) setDraft((current: any) => ({ ...current, root_path: path }));
	};

	const selectMigrationDestination = async () => {
		if (!repo || repo.remote) return;
		const destination = await pickLocalDirectory(migrationDestination || repo.root_path);
		if (destination) {
			setMigrationDestination(destination);
			setMigrationPreview(null);
			setMigrationComplete(false);
		}
	};

	const openRootBinding = (item: VRepo) => {
		if (!item?.id || (!item.unbound && !item.root_repair) || item.remote || mutationLocked) return;
		setRepo(item);
		setRootBindingDestination('');
		setError('');
		setMode('root-binding');
	};

	const selectRootBindingDestination = async () => {
		const destination = await pickLocalDirectory(rootBindingDestination);
		if (destination) setRootBindingDestination(destination);
	};

	const bindLocalRoot = async () => {
		if (!repo?.id || (!repo.unbound && !repo.root_repair) || !rootBindingDestination.trim() || busyRef.current) return;
		setBusy(true); setError('');
		try {
			const bound = parseRequiredJSON<VRepo>(await app()?.BindVirtualRepositoryRoot?.(JSON.stringify({ repository_id: repo.id, root_path: rootBindingDestination })), 'Local root binding');
			setActiveRepository(bound, true);
			setMode('none');
			void loadMachineMappings(bound.id);
			await loadRecent();
			void inspectRepositoryStatusesInBackground(bound, repositorySessionRef.current);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { setBusy(false); }
	};

	const openRootMigration = () => {
		if (!repo || mutationLocked) return;
		setError('');
		setMigrationDestination('');
		setMigrationPreview(null);
		setMigrationComplete(false);
		setMode('migration');
	};

	const migrationPayload = () => JSON.stringify({ repository_id: repo?.id || '', destination_root: migrationDestination });

	const previewRootMigration = async () => {
		if (!repo || busyRef.current) return;
		if (!migrationDestination.trim()) { setError(text.chooseNewRoot); return; }
		setBusy(true); setError(''); setMigrationPreview(null); setMigrationComplete(false);
		try {
			const preview = parseRootMigrationPreview(await app()?.PreviewVirtualRepositoryRootMigration?.(migrationPayload()), 'Migration preflight');
			setMigrationPreview(preview);
			if (!preview.can_migrate) setError(preview.reason || text.migrationConflict);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { setBusy(false); }
	};

	const migrateRoot = async () => {
		if (!repo || !migrationPreview?.can_migrate || busyRef.current) return;
		const confirmed = await showConfirm(
			tailText(lang, `Move “${repo.name}” to\n${migrationPreview.destination_root}\n\nFiles are copied and verified before the repository location switches. The old root is not deleted.`, `将“${repo.name}”迁移到\n${migrationPreview.destination_root}\n\n文件会先复制并校验，成功后才切换仓库位置。旧根目录不会自动删除。`),
			text.moveRoot,
			{ confirmText: text.migrateNow, cancelText: text.cancel },
		);
		if (!confirmed) return;
		setBusy(true); setError('');
		try {
			const migrated = parseRequiredJSON<VRepo>(await app()?.MigrateVirtualRepositoryRoot?.(migrationPayload()), 'Root migration');
			setActiveRepository(migrated, true);
			setMigrationComplete(true);
			setMigrationPreview(null);
			void loadMachineMappings(migrated.id);
			await loadRecent();
			void inspectRepositoryStatusesInBackground(migrated, repositorySessionRef.current);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { setBusy(false); }
	};

	const remoteConnectionPayload = (trustHostKey = !!draft.trust_host_key) => JSON.stringify({ repository_id: draft.id || '', remote: { host: draft.ssh_host || '', port: Number(draft.ssh_port || 22), user: draft.ssh_user || '' }, root_path: draft.root_path || '', password: draft.ssh_password || '', trust_host_key: trustHostKey });

	    const testRemoteConnection = async (trustHostKey = !!draft.trust_host_key) => {
		if (busyRef.current) return;
		busyRef.current = true;
		const request = ++remoteConnectionRequestRef.current;
		const payload = remoteConnectionPayload(trustHostKey);
	        setBusy(true); setError(''); setRemoteConnection(null);
		try {
			const backend = app();
			const response = draft.repair_only
				? await backend?.RepairRemoteVirtualRepositoryConnection?.(payload)
				: await backend?.TestRemoteVirtualRepositoryConnection?.(payload);
			const status = parseRequiredJSON<any>(response, 'Connection test');
			if (request !== remoteConnectionRequestRef.current) return;
	            setRemoteConnection(status);
	            if (status?.error_code && status.error_code !== 'host_key_untrusted' && status.error_code !== 'host_key_changed') setError(status.error || status.error_code);
			// A fully verified repair means credentials and host key now work:
			// resume the paused sync right away, so the failure banner turns into
			// a real result instead of waiting for the user to find Sync now.
			if (draft.repair_only && remoteConnectionStatusVerified(status)) void runRepositorySync();
	        } catch (e: any) { if (request === remoteConnectionRequestRef.current) setError(String(e?.message || e)); } finally { busyRef.current = false; setBusy(false); }
	    };

	const resetRemoteHostKey = async () => {
		if (!draft.id || busyRef.current) return;
		const confirmed = await showConfirm(text.removeSavedHostKeyConfirm, text.removeSavedHostKey, { confirmText: text.removeSavedHostKey, cancelText: text.cancel, confirmVariant: 'danger' });
		if (!confirmed) return;
		busyRef.current = true;
		setBusy(true); setError('');
		let reset = false;
		try {
			await app()?.ResetRemoteVirtualRepositoryHostKey?.(draft.id);
			setDraft((current: any) => ({ ...current, trust_host_key: false }));
			setRemoteConnection(null);
			reset = true;
		} catch (e: any) { setError(String(e?.message || e)); }
		finally { busyRef.current = false; setBusy(false); }
		if (reset) await testRemoteConnection(false);
	};

	const createRemoteRoot = async () => {
		if (draft.repair_only) return;
		if (busyRef.current) return;
		if (!await showConfirm(text.createRemoteRootConfirm, text.createRemoteRoot, { confirmText: text.createRemoteRoot, cancelText: text.cancel })) return;
		busyRef.current = true;
		const request = ++remoteConnectionRequestRef.current;
		const payload = remoteConnectionPayload();
		setBusy(true); setError('');
		try {
			await app()?.CreateRemoteVirtualRepositoryRoot?.(payload);
			const status = parseRequiredJSON<any>(await app()?.TestRemoteVirtualRepositoryConnection?.(payload), 'Connection test');
			if (request !== remoteConnectionRequestRef.current) return;
			setRemoteConnection(status);
			if (!status?.root_exists) setError(status?.error || status?.error_code || 'Remote root verification failed');
		} catch (e: any) { if (request === remoteConnectionRequestRef.current) setError(String(e?.message || e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	    const updateRemoteDraft = (changes: Record<string, unknown>) => {
		remoteConnectionRequestRef.current += 1;
	        setDraft((current: any) => ({ ...current, ...changes, trust_host_key: false }));
        setRemoteConnection(null);
    };

	const openExisting = async () => {
        if (directoryPickerOpenRef.current) return;
        const backend = app();
        directoryPickerOpenRef.current = true;
        setSelectingRoot(true);
        setError('');
		try {
			const root = await backend?.SelectVirtualRepositoryRoot?.('');
            if (!root) return;
			const opened = parseRequiredJSON<VRepo>(await backend.OpenVirtualRepository(root), 'Open virtual repository');
			setActiveRepository(opened, true); setSelectedId(''); setStatuses({}); setDirectoryStats(null);
			const repositorySession = repositorySessionRef.current;
			setError('');
			inspectRepositoryStatusesInBackground(opened, repositorySession);
			await loadRecent();
		} catch (e: any) { setError(errorMessage(e)); }
        finally { directoryPickerOpenRef.current = false; setSelectingRoot(false); }
    };

    const beginNewRepository = () => {
        setMode('repo');
        setRemoteConnection(null);
        setDraft({ name: '', root_path: '', location: 'local' });
    };

    const openRecentRepository = async (item: any): Promise<VRepo | null> => {
        const key = String(item?.id || item?.root_path || '').trim();
        const isCurrent = !!repo && (repo.id === item?.id || (!repo.id && repo.root_path === item?.root_path));
        if (isCurrent) return repo;
        if (!key || openingRepositoryKey || mutationLocked) return null;
        setOpeningRepositoryKey(key);
        setError('');
        try {
            const opened = parseRequiredJSON<VRepo>(item.remote
                ? await app()?.OpenRemoteVirtualRepository?.(item.id)
                : await app()?.OpenVirtualRepository?.(item.root_path), 'Open virtual repository');
			setActiveRepository(opened, true);
			setSelectedId('');
			setStatuses({});
			setDirectoryStats(null);
			setEnvFilterMappingID('all');
			const repositorySession = repositorySessionRef.current;
			setError('');
			inspectRepositoryStatusesInBackground(opened, repositorySession);
            return opened;
        } catch (e: any) {
            setError(String(e?.message || e));
            return null;
        } finally {
            setOpeningRepositoryKey('');
        }
    };

    const startCodingTask = async (item: any, mappingID = '') => {
        const id = String(item?.id || '').trim();
        if (!id || codingTaskStartingRef.current) return;
        codingTaskStartingRef.current = true;
        setStartingRepositoryID(id); setStartingCodingMappingID(mappingID); setError('');
        try {
            const launch = await app()?.StartVirtualRepositoryCodingTask?.(id, mappingID);
            if (!launch?.project_path) throw new Error(tailText(lang, 'Failed to create coding task', '创建编程任务失败'));
            setMode('none');
            onOpenCodingTask?.(launch);
		} catch (e: any) { setError(String(e?.message || e)); }
        finally { codingTaskStartingRef.current = false; setStartingRepositoryID(''); setStartingCodingMappingID(''); }
    };

    const beginCodingTask = () => {
        if (!repo?.id || mutationLocked || codingTaskStartingRef.current || !machineMappingsLoaded) return;
        if (machineMappings.length > 1) { setError(''); setMode('coding-target'); return; }
        void startCodingTask(repo, activeMapping?.id || '');
    };

	// After a default-mapping change the repository's location can switch kind
	// (local ↔ remote SSH). Reopen the repository through the new default so the
	// tree, status and changes views talk to the right machine.
	const reopenRepositoryAfterLocationChange = async (list: MachineMapping[]) => {
		if (!repo?.id) return;
		const nextDefault = list.find((mapping) => mapping.is_default);
		if (!nextDefault) return;
		const nextRemote = nextDefault.kind === 'remote_ssh';
		if (nextRemote === !!repo.remote && (nextRemote || nextDefault.root_path === repo.root_path)) return;
		const opened = parseRequiredJSON<VRepo>(nextRemote
			? await app()?.OpenRemoteVirtualRepository?.(repo.id)
			: await app()?.OpenVirtualRepository?.(nextDefault.root_path), 'Open virtual repository');
		setActiveRepository(opened);
		setStatuses({});
		setDirectoryStats(null);
		inspectRepositoryStatusesInBackground(opened, repositorySessionRef.current);
		await loadRecent();
	};

	const testMachineMapping = async (mapping: MachineMapping) => {
		if (!repo?.id || busyRef.current) return;
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			const status = parseRequiredJSON<any>(await app()?.TestVirtualRepositoryMappingConnection?.(JSON.stringify({
				repository_id: repo.id, mapping_id: mapping.id, mapping,
			})), 'Mapping connection test');
			if (status?.error || status?.error_code) setError(status.error || status.error_code);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { busyRef.current = false; setBusy(false); }
		await loadMachineMappings(repo.id);
	};

	const setDefaultMachineMapping = async (mapping: MachineMapping) => {
		if (!repo?.id || mapping.is_default || busyRef.current) return;
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			const list = parseMachineMappings(await app()?.SetDefaultVirtualRepositoryMapping?.(repo.id, mapping.id), 'Set default mapping');
			machineMappingsRequestRef.current += 1;
			setMachineMappings(list);
			await reopenRepositoryAfterLocationChange(list);
			await loadRecent();
			// Refresh checkout/status dots for the mapping that is active now.
			const nextActive = list.find((item) => item.id === activeMappingID) || list.find((item) => item.is_default) || list[0];
			if (nextActive) inspectRepositoryStatusesInBackground(repo, repositorySessionRef.current, nextActive);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	const removeMachineMapping = async (mapping: MachineMapping) => {
		if (!repo?.id || busyRef.current || machineMappings.length <= 1) return;
		if (!await showConfirm(text.removeMappingConfirm.replace('{label}', mapping.label || mapping.id), text.removeMapping, { confirmText: text.remove, cancelText: text.cancel, confirmVariant: 'danger' })) return;
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			await app()?.RemoveVirtualRepositoryMapping?.(repo.id, mapping.id);
			if (activeMappingID === mapping.id) setActiveMappingID('');
			const list = parseMachineMappings(await app()?.ListVirtualRepositoryMappings?.(repo.id), 'List repository mappings');
			machineMappingsRequestRef.current += 1;
			setMachineMappings(list);
			if (mapping.is_default) await reopenRepositoryAfterLocationChange(list);
			await loadRecent();
			// Refresh checkout/status dots for the mapping that is active now;
			// a removed active mapping falls back to the default.
			const nextActive = list.find((item) => item.id === activeMappingID) || list.find((item) => item.is_default) || list[0];
			if (nextActive) inspectRepositoryStatusesInBackground(repo, repositorySessionRef.current, nextActive);
		} catch (e: any) { setError(errorMessage(e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	const openAddMachineMapping = () => {
		if (!repo?.id || mutationLocked) return;
		setRemoteConnection(null);
		setDraft({ mapping_id: '', mapping_label: '', mapping_kind: 'local', root_path: '', ssh_host: '', ssh_port: 22, ssh_user: '', ssh_password: '' });
		setError('');
		setMode('mapping-target');
	};

	const openEditMachineMapping = (mapping: MachineMapping) => {
		if (!repo?.id || mutationLocked) return;
		setRemoteConnection(null);
		setDraft({
			mapping_id: mapping.id,
			mapping_label: mapping.label,
			mapping_kind: mapping.kind === 'remote_ssh' ? 'remote' : 'local',
			root_path: mapping.root_path,
			ssh_host: mapping.host || '',
			ssh_port: mapping.port || 22,
			ssh_user: mapping.user || '',
			ssh_password: '',
			coords_locked: !!mapping.is_default,
		});
		setError('');
		setMode('mapping-target');
	};

	const openAddEnvMapping = (presetMappingID?: string, mappingsOverride?: MachineMapping[]) => {
		if (!repo?.id && !mappingsOverride) return;
		if (mutationLocked) return;
		const list = mappingsOverride || machineMappings;
		const defaultID = presetMappingID || (activeMapping?.id && list.some((m) => m.id === activeMapping.id) ? activeMapping.id : list.find((m) => m.is_default)?.id || list[0]?.id || '');
		setDraft({ mapping_id: defaultID, name: '', original_name: '', path: '', description: '' });
		setError('');
		setMode('env-mapping');
	};

	const openEditEnvMapping = (mappingID: string, envVar: VirtualRepositoryEnvVar) => {
		if (!repo?.id || mutationLocked) return;
		setDraft({
			mapping_id: mappingID,
			name: envVar.name,
			original_name: envVar.name,
			path: envVar.path,
			description: envVar.description || '',
		});
		setError('');
		setMode('env-mapping');
	};

	const openRepositoryScopedDialog = async (item: any, targetMode: 'mapping-target' | 'env-mapping' | 'migration') => {
		if (mutationLocked || selectingRoot) return;
		const isCurrent = !!repo && (repo.id === item?.id || (!repo.id && repo.root_path === item?.root_path));
		let targetRepo = isCurrent ? repo : null;
		let targetMappings = machineMappings;
		if (!isCurrent) {
			targetRepo = await openRecentRepository(item);
			if (!targetRepo?.id) return;
		}
		if (!targetRepo?.id) return;
		const sessionAtCheck = repositorySessionRef.current;
		if (targetMode === 'env-mapping' && (!isCurrent || !machineMappingsLoaded || targetMappings.length === 0)) {
			try {
				targetMappings = parseMachineMappings(await app()?.ListVirtualRepositoryMappings?.(targetRepo.id), 'List repository mappings');
				if (sessionAtCheck !== repositorySessionRef.current) return;
				machineMappingsRequestRef.current += 1;
				setMachineMappings(targetMappings);
				setMachineMappingsLoaded(true);
			} catch (e: any) {
				if (sessionAtCheck === repositorySessionRef.current) setError(errorMessage(e));
				return;
			}
		}
		if (sessionAtCheck !== repositorySessionRef.current) return;
		if (targetMode === 'mapping-target') {
			setRemoteConnection(null);
			setDraft({ mapping_id: '', mapping_label: '', mapping_kind: 'local', root_path: '', ssh_host: '', ssh_port: 22, ssh_user: '', ssh_password: '' });
			setError('');
			setMode('mapping-target');
		} else if (targetMode === 'env-mapping') {
			openAddEnvMapping(undefined, targetMappings);
		} else if (targetMode === 'migration') {
			setMigrationDestination('');
			setMigrationPreview(null);
			setMigrationComplete(false);
			setError('');
			setMode('migration');
		}
	};

	const selectEnvVarLocalPath = async () => {
		const selectedMapping = machineMappings.find((m) => m.id === draft.mapping_id);
		if (!selectedMapping || selectedMapping.kind !== 'local') return;
		const picked = await pickLocalDirectory(String(draft.path || '').trim() || selectedMapping.root_path || '');
		if (picked) setDraft((current: any) => ({ ...current, path: picked }));
	};

	const validateEnvVarName = (rawName: string): string => {
		const trimmed = rawName.trim();
		if (!trimmed) return '';
		if (trimmed.length > 128) {
			return tailText(lang, 'Variable name must be 128 characters or fewer.', '变量名长度不能超过 128 个字符。');
		}
		if (!ENV_VAR_NAME_RE.test(trimmed)) {
			return text.envVarInvalidName;
		}
		if (BLOCKED_ENV_VAR_NAMES.has(trimmed.toUpperCase())) {
			return tailText(lang, `${trimmed} is a protected system variable and cannot be overridden.`, `${trimmed} 属于系统保护环境变量，禁止覆盖。`);
		}
		return '';
	};

	const saveEnvMapping = async () => {
		if (!repo?.id || busyRef.current) return;
		const mappingID = String(draft.mapping_id || '').trim();
		const name = String(draft.name || '').trim();
		const path = String(draft.path || '').trim();
		const description = String(draft.description || '').trim();
		if (!mappingID) { setError(text.envVarMappingRequired); return; }
		if (!name) { setError(text.envVarNameRequired); return; }
		const nameError = validateEnvVarName(name);
		if (nameError) { setError(nameError); return; }
		if (!path) { setError(text.envVarValueRequired); return; }
		const session = repositorySessionRef.current;
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			const payload = JSON.stringify({
				repository_id: repo.id,
				mapping_id: mappingID,
				original_name: String(draft.original_name || '').trim(),
				env_var: { name, path, description: description || undefined },
			});
			const list = parseMachineMappings(await app()?.SaveVirtualRepositoryEnvVar?.(payload), 'Save variable mapping');
			if (session !== repositorySessionRef.current) return;
			machineMappingsRequestRef.current += 1;
			setMachineMappings(list);
			setMode('none');
			setDraft({});
		} catch (e: any) {
			if (session === repositorySessionRef.current) setError(errorMessage(e));
		} finally {
			busyRef.current = false;
			setBusy(false);
		}
	};

	const deleteEnvMapping = async (mapping: MachineMapping, envVar: VirtualRepositoryEnvVar) => {
		if (!repo?.id || busyRef.current || mutationLocked) return;
		const session = repositorySessionRef.current;
		const confirmMsg = text.envVarDeleteConfirm.replace('{name}', envVar.name).replace('{mapping}', mapping.label || mapping.id);
		if (!await showConfirm(confirmMsg, text.remove, { confirmText: text.remove, cancelText: text.cancel, confirmVariant: 'danger' })) return;
		if (busyRef.current || session !== repositorySessionRef.current) return;
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			const list = parseMachineMappings(await app()?.DeleteVirtualRepositoryEnvVar?.(repo.id, mapping.id, envVar.name), 'Delete variable mapping');
			if (session !== repositorySessionRef.current) return;
			machineMappingsRequestRef.current += 1;
			setMachineMappings(list);
		} catch (e: any) {
			if (session === repositorySessionRef.current) setError(errorMessage(e));
		} finally {
			busyRef.current = false;
			setBusy(false);
		}
	};

	const copyTextWithFeedback = (key: string, value: string) => {
		try { void navigator.clipboard?.writeText?.(value); } catch { /* ignore */ }
		if (copyFeedbackTimerRef.current !== null) {
			window.clearTimeout(copyFeedbackTimerRef.current);
		}
		setCopiedEnvKey(key);
		copyFeedbackTimerRef.current = window.setTimeout(() => {
			copyFeedbackTimerRef.current = null;
			setCopiedEnvKey((cur) => cur === key ? '' : cur);
		}, 1400);
	};

	const copyEnvVarRef = (key: string, name: string, isLocal: boolean) => {
		const isWindowsHost = typeof navigator !== 'undefined' && /Win/i.test(navigator.platform || navigator.userAgent || '');
		const refText = isLocal && isWindowsHost ? `$env:${name}` : `$${name}`;
		copyTextWithFeedback(key, refText);
	};

	const mappingTargetPayload = (trustHostKey = !!draft.trust_host_key) => JSON.stringify({
		repository_id: repo?.id || '',
		mapping_id: draft.mapping_id || '',
		mapping: {
			id: draft.mapping_id || '',
			label: String(draft.mapping_label || '').trim(),
			kind: draft.mapping_kind === 'remote' ? 'remote_ssh' : 'local',
			root_path: draft.root_path || '',
			host: draft.mapping_kind === 'remote' ? draft.ssh_host || '' : '',
			port: draft.mapping_kind === 'remote' ? Number(draft.ssh_port || 22) : 0,
			user: draft.mapping_kind === 'remote' ? draft.ssh_user || '' : '',
		},
		password: draft.ssh_password || '',
		trust_host_key: trustHostKey,
	});

	const testMappingTargetConnection = async (trustHostKey = !!draft.trust_host_key) => {
		if (busyRef.current) return;
		busyRef.current = true;
		const request = ++remoteConnectionRequestRef.current;
		setBusy(true); setError(''); setRemoteConnection(null);
		try {
			const status = parseRequiredJSON<any>(await app()?.TestVirtualRepositoryMappingConnection?.(mappingTargetPayload(trustHostKey)), 'Connection test');
			if (request !== remoteConnectionRequestRef.current) return;
			setRemoteConnection(status);
			if (status?.error_code && status.error_code !== 'host_key_untrusted' && status.error_code !== 'host_key_changed') setError(status.error || status.error_code);
			else if (!status?.error_code) void loadMachineMappings(repo?.id);
		} catch (e: any) { if (request === remoteConnectionRequestRef.current) setError(String(e?.message || e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	const createMappingRemoteRoot = async () => {
		if (busyRef.current) return;
		if (!await showConfirm(text.createRemoteRootConfirm, text.createRemoteRoot, { confirmText: text.createRemoteRoot, cancelText: text.cancel })) return;
		busyRef.current = true;
		const request = ++remoteConnectionRequestRef.current;
		setBusy(true); setError('');
		try {
			await app()?.CreateRemoteVirtualRepositoryRoot?.(JSON.stringify({
				repository_id: repo?.id || '',
				remote: { host: draft.ssh_host || '', port: Number(draft.ssh_port || 22), user: draft.ssh_user || '' },
				root_path: draft.root_path || '',
				password: draft.ssh_password || '',
				trust_host_key: !!draft.trust_host_key,
			}));
			const status = parseRequiredJSON<any>(await app()?.TestVirtualRepositoryMappingConnection?.(mappingTargetPayload()), 'Connection test');
			if (request !== remoteConnectionRequestRef.current) return;
			setRemoteConnection(status);
			if (!status?.root_exists) setError(status?.error || status?.error_code || 'Remote root verification failed');
		} catch (e: any) { if (request === remoteConnectionRequestRef.current) setError(String(e?.message || e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	const resetMappingTargetHostKey = async () => {
		if (!repo?.id || busyRef.current) return;
		const confirmed = await showConfirm(text.removeSavedHostKeyConfirm, text.removeSavedHostKey, { confirmText: text.removeSavedHostKey, cancelText: text.cancel, confirmVariant: 'danger' });
		if (!confirmed) return;
		busyRef.current = true;
		setBusy(true); setError('');
		let reset = false;
		try {
			await app()?.ResetRemoteVirtualRepositoryHostKey?.(repo.id, draft.mapping_id || '');
			setDraft((current: any) => ({ ...current, trust_host_key: false }));
			setRemoteConnection(null);
			reset = true;
		} catch (e: any) { setError(String(e?.message || e)); }
		finally { busyRef.current = false; setBusy(false); }
		if (reset) await testMappingTargetConnection(false);
	};

	// Editing an existing remote mapping only needs a fresh connection test when
	// its coordinates (host/port/user/root) diverge from the saved mapping; a
	// pure rename or password update keeps the previously verified coordinates.
	const mappingDraftCoordinatesChanged = () => {
		if (!draft.mapping_id) return false;
		const original = machineMappings.find((mapping) => mapping.id === draft.mapping_id);
		if (!original) return false;
		if (original.root_path !== String(draft.root_path || '')) return true;
		if (draft.mapping_kind !== 'remote') return false;
		return (original.host || '') !== String(draft.ssh_host || '')
			|| (original.port || 22) !== Number(draft.ssh_port || 22)
			|| (original.user || '') !== String(draft.ssh_user || '');
	};
	const mappingTargetTestRequired = draft.mapping_kind === 'remote'
		&& (!draft.mapping_id || mappingDraftCoordinatesChanged())
		&& !remoteConnectionVerified;

	const saveMachineMapping = async () => {
		if (!repo?.id || busyRef.current) return;
		const isRemote = draft.mapping_kind === 'remote';
		if (!String(draft.mapping_label || '').trim()) { setError(text.mappingNameRequired); return; }
		if (!isRemote && !String(draft.root_path || '').trim()) { setError(text.mappingRootRequired); return; }
		if (isRemote && (!String(draft.ssh_host || '').trim() || !String(draft.ssh_user || '').trim() || !String(draft.root_path || '').trim())) { setError(text.mappingRemoteRequired); return; }
		if (mappingTargetTestRequired) { setError(text.mappingTestRequired); return; }
		busyRef.current = true;
		setBusy(true); setError('');
		try {
			const payload = mappingTargetPayload();
			const list = parseMachineMappings(draft.mapping_id
				? await app()?.UpdateVirtualRepositoryMapping?.(payload)
				: await app()?.AddVirtualRepositoryMapping?.(payload), 'Save machine mapping');
			machineMappingsRequestRef.current += 1;
			setMachineMappings(list);
			setMode('none');
			setDraft({});
			setRemoteConnection(null);
			await reopenRepositoryAfterLocationChange(list);
			await loadRecent();
		} catch (e: any) { setError(errorMessage(e)); }
		finally { busyRef.current = false; setBusy(false); }
	};

	const selectActiveMapping = (mappingID: string) => {
		if (!repo || mappingID === (activeMapping?.id || '')) return;
		setActiveMappingID(mappingID);
		setStatuses({});
		changesRequestRef.current += 1;
		setChanges(null);
		setChangesNodeID('');
		setChangesFilePath('');
		// Invalidate any in-flight size scan against the previous mapping's root.
		directoryStatsRequestRef.current += 1;
		setDirectoryStats(null);
		const mapping = machineMappings.find((item) => item.id === mappingID);
		inspectRepositoryStatusesInBackground(repo, repositorySessionRef.current, mapping);
	};

    const saveRepo = async (nextRepo: VRepo) => {
        const backend = app();
        setBusy(true); setError('');
        try {
			const normalizedRepo = withTreeDerivedMappingPaths(nextRepo);
			const saved = normalizedRepo.remote
				? parseRequiredJSON<VRepo>(await backend.SaveRemoteVirtualRepository(JSON.stringify({ repository: normalizedRepo, password: draft.ssh_password || '', trust_host_key: !!draft.trust_host_key })), 'Save remote virtual repository')
				: parseRequiredJSON<VRepo>(await backend.SaveVirtualRepository(JSON.stringify(normalizedRepo)), 'Save virtual repository');
			setActiveRepository(saved); clearBackgroundSyncRepairForRepository(saved.id); setMode('none'); setDraft({}); await loadRecent();
        } catch (e: any) { setError(String(e?.message || e)); } finally { setBusy(false); }
    };

	const inspectRepositoryStatuses = useCallback(async (targetRepository: VRepo, repositorySession = repositorySessionRef.current, mapping?: MachineMapping) => {
		const requestID = ++statusInspectionRequestRef.current;
		const backend = app();
		const isRemote = mapping ? mapping.kind === 'remote_ssh' : !!targetRepository.remote;
		const inspect = isRemote ? backend?.InspectRemoteVirtualRepository : backend?.InspectVirtualRepository;
		if (typeof inspect !== 'function') throw new Error(tailText(lang, 'This version does not support virtual repository status checks.', '当前版本不支持检查虚拟仓库状态。'));
		if (isRemote && !targetRepository.id) throw new Error(tailText(lang, 'Remote virtual repository id is missing.', '远程虚拟仓库 ID 缺失。'));
		const raw = isRemote
			? await backend.InspectRemoteVirtualRepository(targetRepository.id, mapping?.id || '')
			: await backend.InspectVirtualRepository(mapping?.root_path || targetRepository.root_path);
		const list = parseNodeStatuses(raw, 'Inspect virtual repository');
		const mappingKinds = new Map(targetRepository.nodes
			.filter((node) => !!node.repository)
			.map((node) => [node.id, node.repository!.kind]));
		if (list.length !== mappingKinds.size || list.some((status) => mappingKinds.get(status.node_id) !== status.kind)) {
			throw new Error('Inspect virtual repository returned a status for an unknown mapping');
		}
		const nextStatuses = Object.fromEntries(list.map((item) => [item.node_id, item]));
		if (workspaceMountedRef.current && requestID === statusInspectionRequestRef.current && repositorySession === repositorySessionRef.current) {
			setStatuses(nextStatuses);
		}
		return nextStatuses;
	}, []);

	const inspectRepositoryStatusesInBackground = useCallback((targetRepository: VRepo, repositorySession = repositorySessionRef.current, mapping?: MachineMapping) => {
		const requestID = statusInspectionRequestRef.current + 1;
		void inspectRepositoryStatuses(targetRepository, repositorySession, mapping).catch((inspectionError) => {
			if (
				workspaceMountedRef.current
				&& requestID === statusInspectionRequestRef.current
				&& repositorySession === repositorySessionRef.current
			) {
				setError(localizeVRepoError(inspectionError, isZh));
			}
		});
	}, [inspectRepositoryStatuses, isZh]);

	const refreshStatus = useCallback(async () => {
		if (!repo) return;
		const repositorySession = repositorySessionRef.current;
		setBusy(true); setError('');
		try {
			await inspectRepositoryStatuses(repo, repositorySession, activeMapping);
		} catch (e: any) {
			if (workspaceMountedRef.current && repositorySession === repositorySessionRef.current) setError(String(e?.message || e));
		} finally {
			if (workspaceMountedRef.current && repositorySession === repositorySessionRef.current) setBusy(false);
		}
	}, [repo, activeMapping, inspectRepositoryStatuses]);

	const refreshStatusAfterOperation = useCallback(async () => {
		const requestID = ++operationRefreshRequestRef.current;
		if (!repo) return;
		const repositorySession = repositorySessionRef.current;
		try {
			await inspectRepositoryStatuses(repo, repositorySession, activeMapping);
		} catch (e: any) {
			if (workspaceMountedRef.current && requestID === operationRefreshRequestRef.current && repositorySession === repositorySessionRef.current) {
				setError(String(e?.message || e));
			}
		}
	}, [repo, activeMapping, inspectRepositoryStatuses]);

	const loadChanges = useCallback(async (targetRepository: VRepo, nodeID: string, filePath = '', repositorySession = repositorySessionRef.current, mapping?: MachineMapping) => {
		const backend = app();
		if (typeof backend?.GetVirtualRepositoryChanges !== 'function') throw new Error(tailText(lang, 'This version does not support Git changes.', '当前版本不支持查看 Git 变更。'));
		const isRemote = mapping ? mapping.kind === 'remote_ssh' : !!targetRepository.remote;
		const requestID = ++changesRequestRef.current;
		setChangesLoading(true);
		try {
			const raw = await backend.GetVirtualRepositoryChanges(JSON.stringify({
				repository_id: isRemote ? targetRepository.id || '' : '',
				root_path: isRemote ? '' : mapping?.root_path || targetRepository.root_path,
				mapping_id: mapping?.id || '',
				node_id: nodeID,
				file_path: filePath,
			}));
			const next = parseRepositoryChanges(raw, 'Virtual repository changes');
			if (next.node_id !== nodeID) throw new Error('Virtual repository changes returned a different mapping');
			if (workspaceMountedRef.current && requestID === changesRequestRef.current && repositorySession === repositorySessionRef.current) {
				setChanges(next);
				setChangesNodeID(nodeID);
				setChangesFilePath(filePath);
			}
		} finally {
			if (workspaceMountedRef.current && requestID === changesRequestRef.current && repositorySession === repositorySessionRef.current) setChangesLoading(false);
		}
	}, [isZh]);

	// Accepts an explicit node id so the tree context menu can target a node the
	// user right-clicked; the detail panel calls it without one (active selection).
	const openChanges = useCallback(async (targetNodeID = '') => {
		const nodeID = targetNodeID || selectedId;
		const targetMapping = repo?.nodes.find((node) => node.id === nodeID);
		if (!repo || !targetMapping?.repository || targetMapping.repository.kind !== 'git' || !statuses[targetMapping.id]?.is_repository) {
			setError(text.changesUnavailable);
			return;
		}
		setError('');
		try {
			await loadChanges(repo, targetMapping.id, '', repositorySessionRef.current, activeMapping);
		} catch (changeError) {
			setError(localizeVRepoError(changeError, isZh));
		}
	}, [repo, selectedId, statuses, loadChanges, activeMapping, text.changesUnavailable, isZh]);

	const selectChangeFile = useCallback(async (filePath: string) => {
		if (!repo || !changesNodeID) return;
		setError('');
		try {
			await loadChanges(repo, changesNodeID, filePath, repositorySessionRef.current, activeMapping);
		} catch (changeError) {
			setError(localizeVRepoError(changeError, isZh));
		}
	}, [repo, changesNodeID, loadChanges, activeMapping, isZh]);

	const checkoutRepositoryNode = async (targetRepository: VRepo, targetNodeID: string, mapping?: MachineMapping) => {
		if (!targetRepository.id) throw new Error(tailText(lang, 'The virtual repository id is missing, so checkout cannot start.', '虚拟仓库 ID 缺失，无法检出。'));
		const isRemote = mapping ? mapping.kind === 'remote_ssh' : !!targetRepository.remote;
		const checkout = isRemote ? app()?.CheckoutRemoteVirtualRepositoryNode : app()?.CheckoutVirtualRepositoryNode;
		if (typeof checkout !== 'function') throw new Error(tailText(lang, 'This version does not support virtual repository checkout.', '当前版本不支持检出虚拟仓库。'));
		await checkout(targetRepository.id, targetNodeID, mapping?.id || '');
	};

	const checkoutSelectedRepositoryNode = async (targetRepository: VRepo, targetNodeID: string) => {
		// State updates do not take effect until the next render. Keep a synchronous
		// guard too, so a double click in the same event turn cannot start two clones.
		if (checkoutInFlightRef.current || busyRef.current || mutationLocked) return;
		const repositorySession = repositorySessionRef.current;
		checkoutInFlightRef.current = true;
		setCheckoutNodeID(targetNodeID);
		setBusy(true);
		setError('');
		try {
			await checkoutRepositoryNode(targetRepository, targetNodeID, activeMapping);
			// Refresh precisely the repository that was checked out. Calling the
			// render-bound refreshStatus here could instead inspect a repository the
			// user selected while the clone was still running.
			if (workspaceMountedRef.current && repositorySession === repositorySessionRef.current) {
				await inspectRepositoryStatuses(targetRepository, repositorySession, activeMapping);
			}
		} catch (e: any) {
			if (workspaceMountedRef.current && repositorySession === repositorySessionRef.current) setError(localizeVRepoError(e, isZh));
		} finally {
			checkoutInFlightRef.current = false;
			// A later operation may have started while the checkout was awaiting its
			// final status refresh. Do not clear that operation's busy/progress state.
			if (workspaceMountedRef.current && repositorySession === repositorySessionRef.current) {
				setCheckoutNodeID('');
				if (operationResultRef.current?.status !== 'running') setBusy(false);
			}
		}
	};

	const loadTerminalOperationResult = useCallback(async (jobID: string) => {
		if (operationFullResultJobRef.current === jobID) return;
		operationFullResultJobRef.current = jobID;
		try {
			const result = parseOperationResult(await app()?.GetVirtualRepositoryOperation?.(jobID), 'Operation result', jobID);
			if (!workspaceMountedRef.current || operationResultRef.current?.job_id !== jobID || !operationIsTerminal(result.status)) return;
			operationResultRef.current = result;
			setOperationResult(result);
		} catch (e: any) {
			if (operationFullResultJobRef.current === jobID) operationFullResultJobRef.current = '';
			if (workspaceMountedRef.current && operationResultRef.current?.job_id === jobID) setError(localizeVRepoError(e, isZh));
		}
	}, [isZh]);

	const loadNewOperationItems = useCallback(async (jobID: string) => {
		if (operationItemsLoadingRef.current) return;
		operationItemsLoadingRef.current = true;
		try {
			while (workspaceMountedRef.current && operationResultRef.current?.job_id === jobID && operationResultRef.current?.status === 'running') {
				const current = operationResultRef.current;
				const offset = Array.isArray(current.items) ? current.items.length : 0;
				if (!validOperationCount(current.completed) || current.completed <= offset) return;
				const page = parseOperationItemsPage(
					await app()?.GetVirtualRepositoryOperationItems?.(jobID, offset, 200),
					'Operation items', jobID, offset,
				);
				if (!workspaceMountedRef.current || operationResultRef.current?.job_id !== jobID || operationResultRef.current?.status !== 'running') return;
				const latest = operationResultRef.current;
				if (!Array.isArray(latest.items) || latest.items.length !== offset) continue;
				const next = { ...latest, items: latest.items.concat(page.items) };
				if (!shouldAcceptOperationResult(latest, next)) return;
				operationResultRef.current = next;
				setOperationResult(next);
			}
		} catch (e: any) {
			if (workspaceMountedRef.current && operationResultRef.current?.job_id === jobID) setError(localizeVRepoError(e, isZh));
		} finally {
			operationItemsLoadingRef.current = false;
		}
	}, [isZh]);

	const applyOperationUpdate = useCallback((result: any) => {
		const current = operationResultRef.current;
		if (!current?.job_id || current.job_id !== result.job_id) return;
		const next = Array.isArray(result.items) ? result : { ...current, ...result, items: current.items || [] };
		if (!shouldAcceptOperationResult(current, next)) return;
		operationResultRef.current = next;
		setOperationResult(next);
		if (next.status !== 'running') {
			setOperationCancelPending(false);
			setBusy(false);
			void refreshStatusAfterOperation();
			if (Array.isArray(result.items)) operationFullResultJobRef.current = next.job_id;
			else void loadTerminalOperationResult(next.job_id);
		} else if (next.completed > next.items.length) {
			void loadNewOperationItems(next.job_id);
		}
	}, [loadNewOperationItems, loadTerminalOperationResult, refreshStatusAfterOperation]);

	useEffect(() => {
		try {
			return EventsOn('virtual-repository:job-updated', (raw: unknown) => {
				if (!workspaceMountedRef.current || !operationResultRef.current?.job_id) return;
				try { applyOperationUpdate(parseOperationResult(raw, 'Operation update', operationResultRef.current.job_id, false)); } catch { return; }
			});
		} catch { return undefined; }
	}, [applyOperationUpdate]);

	const saveNode = async () => {
        if (!repo) return;
        const id = draft.id || nodeId();
        const parentID = String(draft.parent_id || '').trim();
		if (mode === 'mapping' && !String(draft.name || '').trim()) {
			setError(tailText(lang, 'A mapping directory name is required.', '映射目录名称不能为空。'));
			return;
		}
        const parent = parentID ? repo.nodes.find((item) => item.id === parentID) : undefined;
        if (parentID && (!parent || parent.repository || parentID === id)) {
            setError(tailText(lang, 'Choose a valid virtual folder as the parent.', '请选择有效的虚拟目录作为上级目录。'));
            return;
        }
        if (parentID && wouldCreateTreeCycle(repo.nodes, id, parentID)) {
            setError(tailText(lang, 'A folder cannot be placed inside itself or one of its descendants.', '不能将目录移动到自身或其子目录中。'));
            return;
        }
        const node: VRepoNode = {
            id, parent_id: parentID || undefined, name: String(draft.name || '').trim(), order: Number(draft.order || repo.nodes.length * 10 + 10),
            repository: mode === 'mapping' ? {
				kind: draft.kind || 'git', relative_path: '', description: String(draft.description || '').trim() || undefined,
                remote_url: draft.kind === 'local' ? undefined : String(draft.remote_url || '').trim(),
				ref_type: draft.kind === 'local' || !draft.ref_name ? undefined : (draft.ref_type || 'branch'),
				ref_name: draft.kind === 'local' ? undefined : String(draft.ref_name || '').trim(), enabled: draft.enabled !== false,
            } : undefined,
	        };
	        setBusy(true); setError('');
	        try {
	            const nodes = repo.nodes.some((item) => item.id === id) ? repo.nodes.map((item) => item.id === id ? node : item) : [...repo.nodes, node];
	            const savePayload = withTreeDerivedMappingPaths({ ...repo, nodes });
			const saved = repo.remote ? parseRequiredJSON<VRepo>(await app()?.SaveRemoteVirtualRepository?.(JSON.stringify({ repository: savePayload })), 'Save remote virtual repository') : parseRequiredJSON<VRepo>(await app()?.SaveVirtualRepository?.(JSON.stringify(savePayload)), 'Save virtual repository');
			let directoryCreationError: unknown;
			// Local mappings are directories rather than checkouts. Always materialize
			// them after saving so an intentionally empty local mapping is usable.
			if (mode === 'mapping' && (draft.create_directory || draft.kind === 'local')) {
				try {
					const mappedPath = saved.nodes.find((item) => item.id === id)?.repository?.relative_path || '';
					if (activeMappingIsRemote) await app()?.CreateRemoteVirtualRepositoryDirectory?.(saved.id, mappedPath, activeMapping?.id || '');
					else await app()?.CreateVirtualRepositoryDirectory?.(activeMappingRootPath || saved.root_path, mappedPath);
				} catch (creationError) {
					directoryCreationError = creationError;
				}
			}
			if (saved.id && mode === 'mapping' && draft.kind !== 'local') {
                const resolvedCredentialID = draft.credential_id !== undefined ? String(draft.credential_id) : (credentialBindings[id] || '');
                try {
                    await app()?.SetRepositoryCredentialBinding?.(saved.id, id, resolvedCredentialID);
                } catch (bindingError) {
					// The portable manifest is already persisted. Keep the UI aligned with
					// disk state and report the failed machine-local follow-up separately.
					// A manifest rollback is unsafe under concurrent edits and invalid for
					// remote repositories.
					setActiveRepository(saved); setMode('none'); setDraft({}); setSelectedId(id);
					await loadRecent();
					throw new Error(tailText(lang, `The mapping was saved, but its credential binding could not be updated: ${errorMessage(bindingError)}`, `映射已保存，但凭据绑定更新失败：${errorMessage(bindingError)}`));
                }
				await loadCredentialBindings(saved.id);
			}
			setActiveRepository(saved); setMode('none'); setDraft({}); await loadRecent();
			const savedRepositorySession = repositorySessionRef.current;
			setSelectedId(id);
			if (mode === 'mapping') {
				try {
					await inspectRepositoryStatuses(saved, savedRepositorySession, activeMapping);
				} catch (inspectError) {
					// An inspection failure is distinct from an unchecked-out repository
					// or a missing local directory. Keep that diagnostic visible so users
					// can take the appropriate next action without losing the mapping.
					if (savedRepositorySession === repositorySessionRef.current) {
						setStatuses((current) => ({ ...current, [id]: {
							node_id: id, kind: draft.kind || 'git', exists: false, is_repository: false,
							clean: true, error_code: 'inspection_failed', error: errorMessage(inspectError),
						} }));
					}
				}
				if (draft.kind !== 'local' && draft.enabled !== false && draft.checkout_after_save) {
					try {
						await checkoutRepositoryNode(saved, id, activeMapping);
					} catch (checkoutError) {
						if (savedRepositorySession === repositorySessionRef.current) {
							setError(tailText(lang, `The mapping was saved, but checkout failed: ${errorMessage(checkoutError)}`, `映射已保存，但检出失败：${errorMessage(checkoutError)}`));
						}
						return;
					}
					try {
						await inspectRepositoryStatuses(saved, savedRepositorySession, activeMapping);
					} catch (inspectError) {
						if (savedRepositorySession === repositorySessionRef.current) {
							setError(tailText(lang, `The mapping was saved and checkout completed, but the status refresh failed: ${errorMessage(inspectError)}`, `映射已保存，检出已完成，但状态刷新失败：${errorMessage(inspectError)}`));
						}
					}
				}
			}
			if (directoryCreationError) {
				throw new Error(tailText(lang, `The mapping was saved, but its directory could not be created: ${errorMessage(directoryCreationError)}`, `映射已保存，但目录创建失败：${errorMessage(directoryCreationError)}`));
			}
	        } catch (e: any) { setError(String(e?.message || e)); } finally { setBusy(false); }
    };

    const removeNode = async (id: string) => {
        if (!repo) return;
        const descendants = new Set([id]);
		const childrenByParent = new Map<string, string[]>();
		for (const node of repo.nodes) {
			if (!node.parent_id) continue;
			const children = childrenByParent.get(node.parent_id);
			if (children) children.push(node.id);
			else childrenByParent.set(node.parent_id, [node.id]);
		}
		const queue = [id];
		for (let index = 0; index < queue.length; index++) {
			for (const childID of childrenByParent.get(queue[index]) || []) {
				if (!descendants.has(childID)) {
					descendants.add(childID);
					queue.push(childID);
				}
			}
        }
        const label = repo.nodes.find((node) => node.id === id)?.name || id;
        if (!await showConfirm(tailText(lang, `Remove “${label}” and its children from the virtual tree? Real files will not be deleted.`, `确认从虚拟目录树移除“${label}”及其子项？不会删除真实文件。`), text.remove, { confirmText: text.remove, cancelText: text.cancel, confirmVariant: 'danger' })) return;
        await saveRepo({ ...repo, nodes: repo.nodes.filter((node) => !descendants.has(node.id)) });
        setSelectedId('');
    };

    const openMappedFolder = async (node?: VRepoNode) => {
        const target = node || selected;
        if (!repo || !target?.repository) return;
        const path = statuses[target.id]?.path || `${(activeMappingRootPath || repo.root_path).replace(/[\\/]$/, '')}/${target.repository.relative_path || relativePathForTreeNode(repo.nodes, target.id)}`;
        try { await app()?.OpenFileOrShowInFolder?.(path); } catch (e: any) { setError(String(e?.message || e)); }
    };

		const nodesByParent = useMemo(() => {
        const result = new Map<string, VRepoNode[]>();
        const nodes = repo?.nodes || [];
        const nodesByID = new Map(nodes.map((node) => [node.id, node]));
        for (const node of repo?.nodes || []) {
            // Old manifests can retain a missing parent or a cyclic parent chain after
            // an interrupted edit. Make those entries visible at the root instead of
            // allowing a malformed relation to hide them from the tree.
            let parentID = node.parent_id || '';
            const ancestors = new Set<string>([node.id]);
            let parentChainIsValid = true;
            while (parentID) {
                if (ancestors.has(parentID) || !nodesByID.has(parentID)) {
                    parentChainIsValid = false;
                    break;
                }
                ancestors.add(parentID);
                parentID = nodesByID.get(parentID)?.parent_id || '';
            }
            const directParent = node.parent_id ? nodesByID.get(node.parent_id) : undefined;
            parentID = parentChainIsValid && directParent && !directParent.repository ? directParent.id : '';
            const children = result.get(parentID);
            if (children) children.push(node);
            else result.set(parentID, [node]);
        }
        for (const children of result.values()) {
            children.sort((a, b) => a.order - b.order || a.name.localeCompare(b.name));
        }
        return result;
    }, [repo?.nodes]);

    const visibleNodeIDs = useMemo(() => {
        const ids: string[] = [];
        const visit = (parentID = '') => {
            for (const node of nodesByParent.get(parentID) || []) {
                ids.push(node.id);
                if (expanded[node.id] !== false) visit(node.id);
            }
        };
        visit();
        return ids;
    }, [nodesByParent, expanded]);

    const displayParentByNodeID = useMemo(() => {
        const parents = new Map<string, string>();
        for (const [parentID, children] of nodesByParent) {
            for (const child of children) parents.set(child.id, parentID);
        }
        return parents;
    }, [nodesByParent]);

    const focusTreeItem = (id: string) => {
        window.requestAnimationFrame(() => {
            const item = Array.from(document.querySelectorAll<HTMLElement>('[data-vrepo-node-id]'))
                .find((candidate) => candidate.dataset.vrepoNodeId === id);
            item?.focus();
        });
    };

    const focusTreeRoot = () => {
        window.requestAnimationFrame(() => document.querySelector<HTMLElement>('[data-vrepo-tree-root]')?.focus());
    };

    const toggleTreeNode = (nodeID: string, isExpanded: boolean) => {
        if (isExpanded) {
            const descendants = new Set<string>();
            const visit = (parentID: string) => {
                for (const child of nodesByParent.get(parentID) || []) {
                    descendants.add(child.id);
                    visit(child.id);
                }
            };
            visit(nodeID);
            if (descendants.has(selectedId)) {
                setSelectedId(nodeID);
                focusTreeItem(nodeID);
            }
        }
        setExpanded((current) => ({ ...current, [nodeID]: !isExpanded }));
    };

	const canMoveTreeNode = (nodeID: string, parentID: string) => {
		if (!repo || mutationLocked || !nodeID || nodeID === parentID) return false;
		const moving = repo.nodes.find((node) => node.id === nodeID);
		const parent = parentID ? repo.nodes.find((node) => node.id === parentID) : undefined;
		if (!moving || (parentID && (!parent || parent.repository))) return false;
		if (parentID && wouldCreateTreeCycle(repo.nodes, nodeID, parentID)) return false;
		return (moving.parent_id || '') !== parentID;
	};

	const moveTreeNode = async (nodeID: string, parentID: string) => {
		if (!repo || mutationLocked || nodeID === parentID) return;
		const moving = repo.nodes.find((node) => node.id === nodeID);
		const parent = parentID ? repo.nodes.find((node) => node.id === parentID) : undefined;
		if (!moving || (parentID && (!parent || parent.repository))) return;
		if (parentID && wouldCreateTreeCycle(repo.nodes, nodeID, parentID)) return;
		if (!canMoveTreeNode(nodeID, parentID)) return;
		const siblings = repo.nodes.filter((node) => (node.parent_id || '') === parentID && node.id !== nodeID);
		const nextOrder = siblings.reduce((maximum, node) => Math.max(maximum, node.order || 0), 0) + 10;
		const nextRepo = withTreeDerivedMappingPaths({ ...repo, nodes: repo.nodes.map((node) => node.id === nodeID ? { ...node, parent_id: parentID || undefined, order: nextOrder } : node) });
		setBusy(true); setError('');
		try {
			const saved = repo.remote
				? parseRequiredJSON<VRepo>(await app()?.SaveRemoteVirtualRepository?.(JSON.stringify({ repository: nextRepo })), 'Save remote virtual repository')
				: parseRequiredJSON<VRepo>(await app()?.SaveVirtualRepository?.(JSON.stringify(nextRepo)), 'Save virtual repository');
			setActiveRepository(saved);
			setSelectedId(nodeID);
			if (parentID) setExpanded((current) => ({ ...current, [parentID]: true }));
			await loadRecent();
		} catch (e: any) { setError(errorMessage(e)); }
		finally { setBusy(false); setDraggedNodeID(''); setDropTargetID(null); }
	};

    const renderNodes = (parentId = '', depth = 0, ancestorHasNext: boolean[] = []): React.ReactNode => (nodesByParent.get(parentId) || []).map((node, index, siblings) => {
        const status = statuses[node.id];
        const hasChildren = (nodesByParent.get(node.id)?.length || 0) > 0;
        const isExpanded = expanded[node.id] !== false;
        const isLast = index === siblings.length - 1;
		const nodeLabel = node.repository ? `${node.name} · ${node.repository.kind.toUpperCase()}` : node.name;
        return <div key={node.id} className="vrepo-tree__branch" role="none">
	            <div role="treeitem" aria-label={nodeLabel} draggable={!mutationLocked} data-vrepo-node-id={node.id} tabIndex={selectedId === node.id ? 0 : -1} aria-level={depth + 1} aria-selected={selectedId === node.id} aria-expanded={hasChildren ? isExpanded : undefined} className={`vrepo-tree__item${selectedId === node.id ? ' is-selected' : ''}${draggedNodeID === node.id ? ' is-dragging' : ''}${dropTargetID === node.id ? ' is-drop-target' : ''}`} onDragStart={(event) => { if (mutationLocked) { event.preventDefault(); return; } setDraggedNodeID(node.id); event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', node.id); }} onDragEnd={() => { setDraggedNodeID(''); setDropTargetID(null); }} onDragOver={(event) => { if (!node.repository && canMoveTreeNode(draggedNodeID, node.id)) { event.preventDefault(); event.dataTransfer.dropEffect = 'move'; setDropTargetID(node.id); } }} onDragLeave={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropTargetID((current) => current === node.id ? null : current); }} onDrop={(event) => { event.preventDefault(); const sourceID = draggedNodeID || event.dataTransfer.getData('text/plain'); void moveTreeNode(sourceID, node.id); }} onClick={(event) => { event.currentTarget.focus(); setSelectedId(node.id); }} onContextMenu={(event) => { event.currentTarget.focus(); openTreeContextMenu(event, node); }} onKeyDown={(event) => {
                if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
                    event.preventDefault();
                    openTreeContextMenu(event, node);
                    return;
                }
                const index = visibleNodeIDs.indexOf(node.id);
                if (event.key === 'ArrowDown' || event.key === 'ArrowUp' || event.key === 'Home' || event.key === 'End') {
                    event.preventDefault();
					if (event.key === 'Home' || (event.key === 'ArrowUp' && index === 0)) { setSelectedId(''); focusTreeRoot(); return; }
					const nextIndex = event.key === 'End' ? visibleNodeIDs.length - 1 : Math.max(0, Math.min(visibleNodeIDs.length - 1, index + (event.key === 'ArrowDown' ? 1 : -1)));
                    const nextID = visibleNodeIDs[nextIndex];
                    if (nextID) { setSelectedId(nextID); focusTreeItem(nextID); }
                    return;
                }
                if ((event.key === 'Enter' || event.key === ' ') && hasChildren) {
                    event.preventDefault();
                    toggleTreeNode(node.id, isExpanded);
                    return;
                }
                if (event.key === 'ArrowRight' && hasChildren) {
                    event.preventDefault();
                    if (!isExpanded) setExpanded((current) => ({ ...current, [node.id]: true }));
                    else {
                        const firstChild = nodesByParent.get(node.id)?.[0]?.id;
                        if (firstChild) { setSelectedId(firstChild); focusTreeItem(firstChild); }
                    }
                }
                if (event.key === 'ArrowLeft') {
                    if (hasChildren && isExpanded) {
                        event.preventDefault(); toggleTreeNode(node.id, isExpanded);
                    } else {
                        const displayParentID = displayParentByNodeID.get(node.id);
                        if (!displayParentID) { event.preventDefault(); setSelectedId(''); focusTreeRoot(); return; }
                        event.preventDefault(); setSelectedId(displayParentID); focusTreeItem(displayParentID);
                    }
                }
	            }}>
                    <span className="vrepo-tree__guides" aria-hidden>{ancestorHasNext.map((hasNext, guideIndex) => <span key={guideIndex} className={hasNext ? 'is-active' : ''} />)}</span>
					{depth > 1 ? <span className={`vrepo-tree__elbow${isLast ? ' is-last' : ''}`} aria-hidden /> : null}
			{hasChildren ? <button type="button" tabIndex={-1} className={`vrepo-tree__chevron${isExpanded ? '' : ' is-collapsed'}`} aria-label={`${isExpanded ? tips.collapse : tips.expand} ${node.name}`} title={`${isExpanded ? tips.collapse : tips.expand} ${node.name}`} aria-expanded={isExpanded} onClick={(event) => { event.stopPropagation(); toggleTreeNode(node.id, isExpanded); }}><svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M4 6.5 8 10.5l4-4" /></svg></button> : <span className="vrepo-tree__chevron" aria-hidden />}
                    <span className={`vrepo-tree__icon${node.repository ? ` is-${node.repository.kind}` : ''}`}>{treeNodeIcon(node.repository?.kind)}</span>
                    <span className={`vrepo-tree__label${selectedId === node.id ? ' is-selected' : ''}${draggedNodeID === node.id ? ' is-dragging' : ''}${dropTargetID === node.id ? ' is-drop-target' : ''}`} title={node.repository?.description || undefined}>{node.name}</span>
				{status ? <span className={`vrepo-tree__state ${status.error ? 'is-error' : status.clean ? 'is-clean' : 'is-dirty'}`} role="img" aria-label={status.error ? `${text.errorStatus}: ${status.error}` : status.clean ? text.cleanStatus : text.changedStatus}>{status.error ? '!' : status.clean ? '✓' : '●'}</span> : null}
	            </div>
		{isExpanded ? renderNodes(node.id, depth + 1, [...ancestorHasNext, depth > 0 && !isLast]) : null}
        </div>;
    });

    const selected = repo?.nodes.find((node) => node.id === selectedId);
    const selectedStatus = selected ? statuses[selected.id] : undefined;
	const checkingOut = Boolean(selected && checkoutNodeID === selected.id);
	const selectedIsCheckedOut = Boolean(selectedStatus?.is_repository);
	const selectedStatusLabel = selectedStatus?.error_code === 'not_checked_out'
		? text.notCheckedOut
		: selectedStatus?.error
			? localizeVRepoError(selectedStatus.error, isZh)
			: selectedIsCheckedOut
				? selectedStatus?.clean ? text.checkedOutClean : text.checkedOutChanged
				: selectedStatus ? selectedStatus.clean ? text.clean : text.changed : text.pendingStatus;
	const changesOpen = Boolean(changesNodeID && changesNodeID === selected?.id);
	const changeLabel = (file: ChangeFile) => {
		if (file.index_status === '?' && file.worktree_status === '?') return text.untracked;
		if (['DD', 'AU', 'UD', 'UA', 'DU', 'AA', 'UU'].includes(`${file.index_status}${file.worktree_status}`)) return text.conflict;
		if (file.index_status === 'R' || file.worktree_status === 'R' || file.index_status === 'C' || file.worktree_status === 'C') return text.renamed;
		if (file.index_status === 'D' || file.worktree_status === 'D') return text.deleted;
		if (file.index_status !== ' ') return text.staged;
		return text.modified;
	};

    const loadCredentialBindings = useCallback(async (repositoryId?: string) => {
        const requestID = ++credentialBindingsRequestRef.current;
        if (!repositoryId) { setCredentialBindings({}); return; }
        try {
            const nextBindings = parseJSON(await app()?.ListRepositoryCredentialBindings?.(repositoryId), {});
            if (requestID === credentialBindingsRequestRef.current) setCredentialBindings(nextBindings);
        } catch {
            if (requestID === credentialBindingsRequestRef.current) setCredentialBindings({});
        }
    }, []);

	useEffect(() => {
		// A stats request aimed at the incoming selection must survive the
		// selection-change reset; only a request for a DIFFERENT node is stale.
		if (directoryStatsTargetRef.current !== selectedId) {
			directoryStatsRequestRef.current += 1;
			setDirectoryStats(null);
		}
	}, [selectedId]);

	const loadDirectoryStats = async (node?: VRepoNode) => {
		const target = node || selected;
		if (!repo || !target?.repository || target.repository.kind !== 'local') return;
		const requestID = ++directoryStatsRequestRef.current;
		const repositorySession = repositorySessionRef.current;
		const targetNodeID = target.id;
		directoryStatsTargetRef.current = targetNodeID;
		setError('');
		try {
			const relativePath = relativePathForTreeNode(repo.nodes, target.id);
			const raw = activeMappingIsRemote
				? await app()?.GetRemoteVirtualRepositoryDirectoryStats?.(repo.id, relativePath, activeMapping?.id || '')
				: await app()?.GetVirtualRepositoryDirectoryStats?.(activeMappingRootPath || repo.root_path, relativePath);
			if (requestID === directoryStatsRequestRef.current && repositorySession === repositorySessionRef.current && targetNodeID === selectedId) {
				setDirectoryStats(parseJSON(raw, null));
			}
		} catch (e: any) {
			if (requestID === directoryStatsRequestRef.current && repositorySession === repositorySessionRef.current && targetNodeID === selectedId) {
				setError(String(e?.message || e));
			}
		}
	};

	// Right-click menu for the virtual directory tree. Entries follow the node
	// type: the repository root and folders offer creation actions, mappings
	// expose their per-node operations (checkout/changes/open/size), and both
	// tree nodes end with the destructive remove. Mutating entries stay disabled
	// while an operation or save is in flight; read-only ones remain usable.
	const openTreeContextMenu = (event: { preventDefault: () => void; currentTarget?: EventTarget | null; clientX?: number; clientY?: number }, node: VRepoNode | null, position?: { x: number; y: number }) => {
		event.preventDefault();
		if (repositoryDeletionRef.current || !repo) return;
		const nodeID = node?.id || '';
		if (nodeID !== selectedId) setSelectedId(nodeID);
		const target = event.currentTarget as HTMLElement | null;
		const bounds = target?.getBoundingClientRect?.();
		const anchor = position || {
			x: event.clientX ?? (bounds ? bounds.left + Math.min(bounds.width / 2, 40) : 0),
			y: event.clientY ?? (bounds ? bounds.top + Math.min(bounds.height, 36) : 0),
		};
		const status = node ? statuses[node.id] : undefined;
		const binding = node?.repository;
		const locked = mutationLocked;
		const checkingOutNode = Boolean(node && checkoutNodeID === node.id);
		const items: VRepoMenuItem[] = [];
		if (!binding) {
			// Repository root and virtual folders: creation actions first.
			items.push(
				{
					id: 'add-group',
					label: text.addGroup,
					title: node ? tips.addGroupIn : tips.addGroup,
					icon: 'folder-plus',
					disabled: locked,
					onSelect: () => { setMode('group'); setDraft({ parent_id: nodeID }); },
				},
				{
					id: 'add-mapping',
					label: text.addRepo,
					title: node ? tips.addRepoIn : tips.addRepo,
					icon: 'plus',
					disabled: locked,
					onSelect: () => { setMode('mapping'); setDraft({ parent_id: nodeID, kind: 'git', enabled: true }); },
				},
			);
			if (node) {
				items.push({
					id: 'edit',
					label: text.edit,
					title: tips.editFolder,
					icon: 'pencil',
					disabled: locked,
					onSelect: () => { setMode('group'); setDraft({ ...node }); },
				});
			}
		}
		if (binding && node) {
			items.push({
				id: 'edit',
				label: text.edit,
				title: tips.editMapping,
				icon: 'pencil',
				disabled: locked,
				onSelect: () => { setMode('mapping'); setDraft({ ...node, ...binding }); },
			});
			if (binding.kind !== 'local' && !status?.is_repository) {
				items.push({
					id: 'checkout',
					label: checkingOutNode ? text.checkingOut : text.checkout,
					title: tips.checkout,
					icon: 'download',
					disabled: locked || checkingOutNode || checkoutInFlightRef.current,
					onSelect: () => void checkoutSelectedRepositoryNode(repo, node.id),
				});
			}
			if (binding.kind === 'git' && status?.is_repository) {
				items.push({
					id: 'changes',
					label: text.changes,
					title: tips.nodeChanges,
					icon: 'diff',
					disabled: changesLoading,
					onSelect: () => void openChanges(node.id),
				});
			}
			if (!activeMappingIsRemote) {
				items.push({
					id: 'open-folder',
					label: text.openFolder,
					title: tips.openFolder,
					icon: 'folder-open',
					onSelect: () => void openMappedFolder(node),
				});
			}
			if (binding.kind === 'local') {
				items.push({
					id: 'stats',
					label: text.calculateSize,
					title: tips.calcSize,
					icon: 'gauge',
					disabled: locked,
					onSelect: () => void loadDirectoryStats(node),
				});
			}
		}
		if (!node) {
			items.push(
				{
					id: 'refresh',
					label: text.refresh,
					title: tips.refresh,
					icon: 'refresh',
					disabled: locked,
					onSelect: () => void refreshStatus(),
				},
				{
					id: 'machine-mapping',
					label: text.machineMappingMenu,
					title: tips.addMachineMapping,
					icon: 'server',
					separatorBefore: true,
					disabled: locked,
					onSelect: () => openAddMachineMapping(),
				},
				{
					id: 'env-mapping',
					label: text.envMappingMenu,
					title: tips.addEnvMapping,
					icon: 'variable',
					disabled: locked,
					onSelect: () => openAddEnvMapping(),
				},
			);
		}
		if (node) {
			items.push({
				id: 'remove',
				label: text.remove,
				title: tips.removeNode,
				icon: 'trash',
				danger: true,
				separatorBefore: true,
				disabled: locked,
				onSelect: () => void removeNode(node.id),
			});
		}
		setMenu({
			key: `tree:${nodeID}`,
			heading: binding ? `${binding.kind.toUpperCase()} · ${text.mappingNoun}` : node ? text.folderNoun : tips.rootMenu,
			name: node?.name || repo.name,
			items,
			...clampMenuPosition(anchor, estimateMenuHeight(items)),
			restore: node ? () => focusTreeItem(node.id) : focusTreeRoot,
		});
	};

	const startCredentialManager = async (returnToMapping = false) => {
		mappingCredentialRequestRef.current += 1;
		const requestID = ++credentialManagerRequestRef.current;
		const mappingDraft = returnToMapping ? { ...draft } : null;
		setCredentialReturnToMapping(returnToMapping);
		setMappingDraftBeforeCredentials(mappingDraft);
		setMode('credentials');
		// A failed refresh must not expose credentials from a prior manager or
		// mapping session as if they were current machine-local state.
		setCredentials([]);
		// The credential form is a separate draft. Preserve the mapping's selected
		// repository kind when it launched this flow; otherwise the select can show
		// its Git fallback while the request serializes no kind at all.
		setDraft({ kind: mappingDraft?.kind === 'svn' ? 'svn' : 'git' });
		setError('');
		void loadAccountCredentials();
		try {
			const nextCredentials = parseCredentials(await app()?.ListRepositoryCredentials?.(''), 'List repository credentials');
			if (requestID === credentialManagerRequestRef.current) setCredentials(nextCredentials);
		} catch (e: any) {
			if (requestID === credentialManagerRequestRef.current) setError(String(e?.message || e));
		}
    };

	const loadMappingCredentials = async (kind: RepoKind) => {
		if (kind === 'git') void loadAccountCredentials();
		const requestID = ++mappingCredentialRequestRef.current;
		try {
			const nextCredentials = parseCredentials(await app()?.ListRepositoryCredentials?.(kind), 'List repository credentials');
			if (requestID === mappingCredentialRequestRef.current) setCredentials(nextCredentials);
		} catch (e: any) {
			if (requestID === mappingCredentialRequestRef.current) setError(String(e?.message || e));
		}
	};

	// handleGitRepoCreated fills the mapping draft from a freshly created
	// provider repository. When the creation ran on the settings account
	// ('' credential id) the account token is snapshotted into the
	// repository-credential store first — bindings resolve secrets from that
	// store only — and the resulting credential is selected.
	const handleGitRepoCreated = async (created: GitRepoCreated) => {
		let credentialId = created.credentialId;
		let note = text.createdRepoFilled;
		if (!credentialId) {
			try {
				const saved = await app()?.ImportGitPlatformAccountCredential?.(created.service) as Credential | undefined;
				credentialId = String(saved?.id || '');
				if (credentialId) note = `${text.createdRepoFilled} ${text.credentialImportedNote}`;
			} catch (e: any) {
				setError(String(e?.message || e));
			}
		}
		setGitCreateOpen(false);
		setGitCreateNote(note);
		setDraft((prev: any) => ({
			...prev,
			// The backend always returns a clone URL; the origin-aware fallback
			// covers a self-hosted GitLab row where gitlab.com would be wrong.
			remote_url: created.cloneUrl
				|| (created.origin ? `${created.origin}/${created.fullName}.git` : `https://${created.service === 'gitlab' ? 'gitlab.com' : 'github.com'}/${created.fullName}.git`),
			credential_id: credentialId || prev.credential_id || '',
		}));
		void loadMappingCredentials('git');
	};

	const deleteCredential = async (credential: Credential) => {
		if (credentialDeleteInFlightRef.current) return;
		if (!await showConfirm(tailText(lang, `Delete credential “${credential.name}”? All repository bindings to it will be removed.`, `确认删除凭据“${credential.name}”？所有仓库绑定将同时解除。`), text.remove, { confirmText: text.remove, cancelText: text.cancel, confirmVariant: 'danger' })) return;
		if (credentialDeleteInFlightRef.current) return;
		credentialDeleteInFlightRef.current = true;
		// A list request started before this mutation may resolve afterwards with a
		// stale snapshot. Invalidate it before applying the authoritative result.
		credentialManagerRequestRef.current += 1;
		mappingCredentialRequestRef.current += 1;
		setBusy(true); setError('');
		try {
			await app()?.DeleteRepositoryCredential?.(credential.id);
			// The delete call is authoritative. Do not turn a successful deletion into
			// an apparent failure merely because the follow-up list read is unavailable.
			setCredentials((current) => current.filter((item) => item.id !== credential.id));
			if (repo?.id) await loadCredentialBindings(repo.id);
			if (draft.id === credential.id) setDraft({ kind: credential.kind });
		} catch (e: any) { setError(String(e?.message || e)); } finally { credentialDeleteInFlightRef.current = false; setBusy(false); }
	};

    useEffect(() => { void loadCredentialBindings(repo?.id); }, [repo?.id, loadCredentialBindings]);

    // A fresh dialog starts with the create-repository panel closed so a
    // saved mapping never inherits the previous draft's panel state — but
    // the credentials-manager roundtrip ('mapping' → 'credentials' →
    // 'mapping') is NOT a fresh dialog: resetting on entering OR leaving the
    // manager would close the panel the user was filling in right before
    // going off to add the very credential it needs. The panel remounts
    // fresh on return either way; only its open flag is preserved.
    const prevModeRef = useRef<typeof mode>('none');
    useEffect(() => {
        if (mode !== 'credentials' && !(mode === 'mapping' && prevModeRef.current === 'credentials')) {
            setGitCreateOpen(false);
            setGitCreateNote('');
        }
        prevModeRef.current = mode;
    }, [mode]);

	const saveCredential = async () => {
		if (credentialSaveInFlightRef.current) return;
		credentialSaveInFlightRef.current = true;
		// Preserve the metadata returned by SaveRepositoryCredential instead of
		// allowing an older ListRepositoryCredentials response to overwrite it.
		credentialManagerRequestRef.current += 1;
		mappingCredentialRequestRef.current += 1;
		setBusy(true); setError('');
		try {
			// Keep the serialized value aligned with the select's visual fallback.
			// This also protects a newly cleared credential draft from omitting kind.
			const kind = draft.kind === 'svn' ? 'svn' : 'git';
			const saved = parseRequiredJSON<unknown>(await app()?.SaveRepositoryCredential?.(JSON.stringify({ ...draft, kind })), 'Save repository credential');
			if (!isCredential(saved)) throw new Error('Save repository credential returned invalid metadata');
			// Saving returns the full metadata needed by this view, so update the local
			// list directly. A separate list read can fail or briefly return stale data.
			setCredentials((current) => [saved, ...current.filter((item) => item.id !== saved.id)]);
			if (credentialReturnToMapping) {
				setMode('mapping');
				setDraft({ ...(mappingDraftBeforeCredentials || {}), credential_id: saved.id });
				setCredentialReturnToMapping(false);
				setMappingDraftBeforeCredentials(null);
			} else setDraft({ kind });
		} catch (e: any) { setError(String(e?.message || e)); } finally { credentialSaveInFlightRef.current = false; setBusy(false); }
	};

    const specifiedClientPath = async (kind: 'git' | 'svn') => {
        const backend = app();
        try {
            return await backend?.VCSClientExecutableHint?.(kind) || '';
        } catch { return ''; }
    };

	const beginVCSClientAction = (action: Exclude<VCSClientAction, ''>) => {
		if (vcsClientActionRef.current) return false;
		vcsClientActionRef.current = action;
		setVcsClientAction(action);
		return true;
	};

	const finishVCSClientAction = (action: Exclude<VCSClientAction, ''>) => {
		if (vcsClientActionRef.current !== action) return;
		vcsClientActionRef.current = '';
		setVcsClientAction('');
	};

	const vcsClientActionInFlight = vcsClientAction !== '';

    const specifySVN = async () => {
		const action = 'svn-select' as const;
		if (mutationLocked || !beginVCSClientAction(action)) return;
        const backend = app();
		const requestID = ++vcsClientStatusRequestRef.current.svn;
		setError('');
        try {
            const path = await backend?.SelectVCSClientExecutable?.('svn', await specifiedClientPath('svn'));
            if (!path) return;
			const raw = await backend.SetVCSClientExecutable('svn', path);
			if (requestID === vcsClientStatusRequestRef.current.svn) setSvn(parseJSON(raw, { kind: 'svn', available: false }));
		} catch (e: any) { if (requestID === vcsClientStatusRequestRef.current.svn) setError(String(e?.message || e)); } finally { finishVCSClientAction(action); }
    };

    const specifyGit = async () => {
		const action = 'git-select' as const;
		if (mutationLocked || !beginVCSClientAction(action)) return;
        const backend = app();
		const requestID = ++vcsClientStatusRequestRef.current.git;
		setError('');
        try {
            const path = await backend?.SelectVCSClientExecutable?.('git', await specifiedClientPath('git'));
            if (!path) return;
			const raw = await backend.SetVCSClientExecutable('git', path);
			if (requestID === vcsClientStatusRequestRef.current.git) setGit(parseJSON(raw, { kind: 'git', available: false }));
		} catch (e: any) { if (requestID === vcsClientStatusRequestRef.current.git) setError(String(e?.message || e)); } finally { finishVCSClientAction(action); }
    };

	const searchVCSClient = async (kind: 'git' | 'svn') => {
		const action: Exclude<VCSClientAction, ''> = kind === 'git' ? 'git-search' : 'svn-search';
		if (mutationLocked || !beginVCSClientAction(action)) return;
		setError('');
		try {
			if (kind === 'git') await loadGit(true);
			else await loadSVN(true);
		} finally { finishVCSClientAction(action); }
	};

	const resetVCSClientExecutable = async (kind: 'git' | 'svn') => {
		const action: Exclude<VCSClientAction, ''> = kind === 'git' ? 'git-reset' : 'svn-reset';
		if (mutationLocked || !beginVCSClientAction(action)) return;
		const backend = app();
		const requestID = ++vcsClientStatusRequestRef.current[kind];
		setError('');
		try {
			const raw = await backend?.ResetVCSClientExecutable?.(kind);
			const fallback = { kind, available: false };
			if (requestID === vcsClientStatusRequestRef.current[kind]) {
				if (kind === 'git') setGit(parseJSON(raw, fallback));
				else setSvn(parseJSON(raw, fallback));
			}
		} catch (e: any) { if (requestID === vcsClientStatusRequestRef.current[kind]) setError(String(e?.message || e)); } finally { finishVCSClientAction(action); }
	};

	const previewOperation = async (action: 'sync' | 'commit' | 'push' | 'commit_push' | 'revert') => {
        if (!repo) return;
		const requestID = ++operationPreviewRequestRef.current;
        setRetryNodeIds([]);
        const next = { action, message: '', preview: undefined as any };
        setOperation(next); operationResultRef.current = null; operationFullResultJobRef.current = ''; setOperationResult(null); setError('');
        if (action === 'commit' || action === 'commit_push') return;
        try {
			const preview = parseRequiredJSON<any>(await app()?.PreviewVirtualRepositoryOperation?.(JSON.stringify({ root_path: activeMappingRootPath || repo.root_path, repository_id: repo.id, mapping_id: activeMapping?.id || '', node_id: selectedId, action })), 'Operation preview');
			if (operationPreviewRequestRef.current === requestID) setOperation({ ...next, preview });
		} catch (e: any) { if (operationPreviewRequestRef.current === requestID) setError(localizeVRepoError(e, isZh)); }
    };

    const loadOperationPreview = async () => {
        if (!repo || !operation) return;
		const requestID = ++operationPreviewRequestRef.current;
		setBusy(true); setError('');
        try {
			const preview = parseRequiredJSON<any>(await app()?.PreviewVirtualRepositoryOperation?.(JSON.stringify({ root_path: activeMappingRootPath || repo.root_path, repository_id: repo.id, mapping_id: activeMapping?.id || '', node_id: selectedId, node_ids: retryNodeIds, action: operation.action, message: operation.message })), 'Operation preview');
			if (operationPreviewRequestRef.current === requestID) setOperation({ ...operation, preview });
		} catch (e: any) {
			if (operationPreviewRequestRef.current === requestID) setError(localizeVRepoError(e, isZh));
		} finally {
			if (operationPreviewRequestRef.current === requestID) setBusy(false);
		}
    };

    const executeOperation = async () => {
		if (!repo || !operation || operationStartingRef.current) return;
		operationStartingRef.current = true;
        setBusy(true); setError('');
        try {
			const result = parseOperationResult(await app()?.StartVirtualRepositoryOperation?.(JSON.stringify({ root_path: activeMappingRootPath || repo.root_path, repository_id: repo.id, mapping_id: activeMapping?.id || '', node_id: selectedId, node_ids: retryNodeIds, action: operation.action, message: operation.message, expected_repository_id: operation.preview?.repository_id, expected_updated_at: operation.preview?.updated_at })), 'Start operation');
			operationFullResultJobRef.current = result.status === 'running' ? '' : result.job_id;
			operationResultRef.current = result;
			setOperationResult(result); setOperation(null); setRetryNodeIds([]);
			if (result.status !== 'running') {
				setBusy(false);
				setOperationCancelPending(false);
                void refreshStatusAfterOperation();
			}
		} catch (e: any) { setError(localizeVRepoError(e, isZh)); setBusy(false); }
		finally { operationStartingRef.current = false; }
    };

    useEffect(() => {
        if (!operationResult?.job_id || operationResult.status !== 'running') return;
        const jobID = operationResult.job_id;
		let pollInFlight = false;
		let disposed = false;
		const poll = async () => {
			if (pollInFlight || operationResultRef.current?.job_id !== jobID || operationResultRef.current?.status !== 'running') return;
			pollInFlight = true;
			try {
				const result = parseOperationResult(await app()?.GetVirtualRepositoryOperationStatus?.(jobID), 'Operation status', jobID, false);
				if (disposed || !workspaceMountedRef.current || operationResultRef.current?.job_id !== jobID) return;
				applyOperationUpdate(result);
			} catch (e: any) {
				if (!disposed && workspaceMountedRef.current && operationResultRef.current?.job_id === jobID) {
					setError(localizeVRepoError(e, isZh));
				}
			}
			finally { pollInFlight = false; }
		};
		const stopPolling = startVisibleInterval(() => { void poll(); }, 4000);
		return () => { disposed = true; stopPolling(); };
	}, [operationResult?.job_id, operationResult?.status, applyOperationUpdate, isZh]);

	const cancelOperation = async () => {
		if (!operationResult?.job_id || operationCancelPending) return;
		setOperationCancelPending(true);
		setError('');
		try {
			await app()?.CancelVirtualRepositoryOperation?.(operationResult.job_id);
		} catch (e: any) {
			setOperationCancelPending(false);
			setError(String(e?.message || e));
		}
	};

	const closeOperation = () => {
		operationPreviewRequestRef.current++;
		setOperation(null);
		setRetryNodeIds([]);
	};

	const closeCredentialManager = () => {
		credentialManagerRequestRef.current += 1;
		const mappingDraft = mappingDraftBeforeCredentials;
		setMode(credentialReturnToMapping ? 'mapping' : 'none');
		setCredentialReturnToMapping(false);
		setMappingDraftBeforeCredentials(null);
		setDraft(mappingDraft || {});
	};

	// Editors render as modal dialogs that cover the page-level error banner, so
	// the same banner is repeated inside the open dialog to keep failures visible.
	const dialogOpen = mode !== 'none' || operation !== null;

	const openSvnInstallGuide = () => {
		try { BrowserOpenURL('https://subversion.apache.org/packages.html'); }
		catch { window.open('https://subversion.apache.org/packages.html', '_blank', 'noopener'); }
	};

	const syncConfigDisabled = mutationLocked || syncStatus === 'syncing' || backgroundSyncPending || !backgroundSyncStateReady;
	const rootSelectDisabled = mutationLocked || selectingRoot;
	const vcsClientBusy = mutationLocked || vcsClientActionInFlight;

	const renderVCSClientStatus = (kind: 'git' | 'svn', compact: boolean) => {
		const client = kind === 'git' ? git : svn;
		const label = kind === 'git' ? text.gitClient : text.svnClient;
		const missingDetail = kind === 'git' ? text.noGitClient : text.noClient;
		const statusLabel = client?.available ? text.foundClient : (compact ? text.clientNotFound : missingDetail);
		const summaryTitle = `${label}: ${client?.available ? text.foundClient : missingDetail}`;
		const searchAction = kind === 'git' ? 'git-search' : 'svn-search';
		const selectAction = kind === 'git' ? 'git-select' : 'svn-select';
		const resetAction = kind === 'git' ? 'git-reset' : 'svn-reset';
		const specifyLabel = kind === 'git' ? text.specifyGit : text.specify;
		const searchTip = kind === 'git' ? tips.searchGit : tips.searchSvn;
		const specifyTip = kind === 'git' ? tips.specifyGit : tips.specifySvn;
		const className = compact
			? `vrepo-client-status vrepo-client-status--compact${kind === 'svn' ? ' vrepo-client-status--end-aligned' : ''}`
			: 'vrepo-client-status';
		return <details className={className}>
			<summary aria-label={summaryTitle} title={summaryTitle}><strong>{label}</strong><span className={client?.available ? 'is-ready' : 'is-missing'}>{statusLabel}</span></summary>
			<div className="vrepo-client-status__body">
				{client?.available ? <span>{client.version} · <code>{client.executable}</code> ({client.source})</span> : null}
				<button type="button" className="utilities-link" title={searchTip} disabled={vcsClientBusy} aria-busy={vcsClientAction === searchAction} onClick={() => void searchVCSClient(kind)}>{vcsClientAction === searchAction ? text.loading : text.search}</button>
				<button type="button" className="utilities-link" title={specifyTip} disabled={vcsClientBusy} aria-busy={vcsClientAction === selectAction} onClick={() => void (kind === 'git' ? specifyGit() : specifySVN())}>{vcsClientAction === selectAction ? text.loading : specifyLabel}</button>
				{client?.source === 'user' ? <button type="button" className="utilities-link" title={tips.resetClient} disabled={vcsClientBusy} aria-busy={vcsClientAction === resetAction} onClick={() => void resetVCSClientExecutable(kind)}>{vcsClientAction === resetAction ? text.loading : text.resetClient}</button> : null}
				{kind === 'svn' && !client?.available ? <button type="button" className="utilities-link" title={tips.installSvn} disabled={vcsClientActionInFlight} onClick={openSvnInstallGuide}>{text.installSVN}</button> : null}
			</div>
		</details>;
	};

	// Shared by the header toolbar and the empty-state panel (order differs).
	const renderSetupCoreActions = (order: 'header' | 'empty') => {
		const syncBtn = <button type="button" className="secondary" disabled={syncConfigDisabled} title={tips.syncConfig} onClick={() => void runRepositorySync()}>{syncButtonLabel}</button>;
		const openBtn = <button type="button" className="secondary" disabled={rootSelectDisabled} title={tips.openRepo} onClick={() => void openExisting()}>{selectingRoot ? text.loading : text.openRepo}</button>;
		const newBtn = <button type="button" disabled={rootSelectDisabled} title={tips.newRepo} onClick={beginNewRepository}>{text.newRepo}</button>;
		return order === 'header' ? <>{syncBtn}{openBtn}{newBtn}</> : <>{syncBtn}{newBtn}{openBtn}</>;
	};

	const errorBanner = error ? <p className="utilities-error" role="alert">{localizeVRepoError(error, isZh)}</p> : null;
	const menuFirstEnabledIndex = menu ? menu.items.findIndex((item) => !item.disabled) : -1;
	const menuPosition = menu ? clampMenuPosition({ x: menu.x, y: menu.y }, menuHeight) : null;
	const startCodingTitle = machineMappings.length > 1
		? tips.codingTarget
		: mappingStartsRemoteCoding(activeMapping)
			? tips.startRemoteCoding
			: activeMapping
				? tips.startLocalCoding
				: tips.startCoding;

    return <div className="utilities-page vrepo-page" data-testid="virtual-repository-workspace">
        <header className="vrepo-header">
            <div><button type="button" className="utilities-link" title={tips.back} onClick={onBack}>{text.back}</button><h1>{text.title}</h1>{repo?.remote ? <p className="vrepo-remote-location">{repo.remote.user}@{repo.remote.host}:{repo.remote.port || 22} · {repo.root_path}</p> : null}</div>
			{(repo || repos.length > 0) ? <div className="vrepo-actions">
				{renderVCSClientStatus('git', true)}
				{renderVCSClientStatus('svn', true)}
				<div className="vrepo-actions__setup">
					{renderSetupCoreActions('header')}
					{repo ? <button type="button" className="secondary" disabled={mutationLocked} title={tips.moveRoot} onClick={openRootMigration}>{text.moveRoot}</button> : null}
					{repo?.remote ? <button type="button" className="secondary" disabled={mutationLocked} title={tips.editConnection} onClick={() => { setMode('repo'); setRemoteConnection(null); setDraft({ ...repo, location: 'remote', ssh_host: repo.remote?.host || '', ssh_port: repo.remote?.port || 22, ssh_user: repo.remote?.user || '', ssh_password: '' }); }}>{text.editConnection}</button> : null}
				</div>
                {repo ? <div className="vrepo-actions__group vrepo-actions__operation" role="group" aria-labelledby="vrepo-repository-actions">
					<span id="vrepo-repository-actions" className="vrepo-actions__label">{text.repositoryActions}</span>
					<div className="vrepo-actions__buttons">
					<button type="button" className={`vrepo-coding-task-button${startingRepositoryID === repo.id ? ' is-loading' : ''}`} title={startCodingTitle} disabled={mutationLocked || !!startingRepositoryID || !machineMappingsLoaded} aria-busy={startingRepositoryID === repo.id} onClick={beginCodingTask}>
						<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
							<path d="m8.5 8-4 4 4 4M15.5 8l4 4-4 4M13.5 5.5l-3 13" />
						</svg>
						{startingRepositoryID === repo.id ? <span className="vrepo-button-spinner" aria-hidden="true" /> : null}
						<span>{startingRepositoryID === repo.id ? text.startingCodingTask : text.startCodingTask}</span>
					</button>
                    <button type="button" className="secondary vrepo-icon-action-button" disabled={mutationLocked} aria-label={text.refresh} title={tips.refresh} onClick={() => void refreshStatus()}>{vrepoMenuIcon('refresh')}</button>
					<button type="button" className="secondary" disabled={mutationLocked} title={tips.syncWC} onClick={() => void previewOperation('sync')}>{text.syncWorkingCopies}</button>
                    <button type="button" className="secondary" disabled={mutationLocked} title={tips.commit} onClick={() => void previewOperation('commit')}>{text.commit}</button>
                    <button type="button" className="secondary" disabled={mutationLocked} title={tips.push} onClick={() => void previewOperation('push')}>{text.push}</button>
                    <button type="button" className="secondary" disabled={mutationLocked} title={tips.commitPush} onClick={() => void previewOperation('commit_push')}>{text.commitPush}</button>
                    <button type="button" className="danger" disabled={mutationLocked} title={tips.revert} onClick={() => void previewOperation('revert')}>{text.revert}</button>
                    <button type="button" className="secondary" disabled={mutationLocked} title={tips.credentials} onClick={() => void startCredentialManager()}>{text.credentials}</button>
                </div>
				</div> : null}
            </div> : null}
		</header>
		{syncStatus !== 'idle' || backgroundSyncPending || !backgroundSyncStateReady || backgroundStatusVisible ? <div className={`vrepo-sync-status is-${syncStatusBannerClass}`} role={syncStatus === 'error' || backgroundSyncPhase === 'failed' || backgroundSyncPhase === 'conflict' ? 'alert' : 'status'}><span>{syncStatusBannerText}</span>{backgroundSyncRepairRepository ? <button type="button" className="secondary vrepo-sync-status__repair" disabled={mutationLocked} title={text.repairRemoteConnection} onClick={openBackgroundSyncRepair}>{text.repairRemoteConnection}</button> : null}</div> : null}
		{!dialogOpen && errorBanner}
		{!repo && !repos.length ? <>
			{renderVCSClientStatus('git', false)}
			{renderVCSClientStatus('svn', false)}
		</> : null}
		{menu && menuPosition ? <div ref={menuRef} className="vrepo-menu" role="menu" aria-label={menu.name || text.repositoryList} style={{ left: menuPosition.x, top: menuPosition.y }}>
			<div className="vrepo-menu__context"><span>{menu.heading}</span><strong>{menu.name}</strong></div>
			{menu.items.map((item, index) => <Fragment key={item.id}>
				{item.separatorBefore ? <div className="vrepo-menu__separator" role="separator" /> : null}
				<button ref={index === menuFirstEnabledIndex ? menuFirstItemRef : undefined} type="button" role="menuitem" className={`vrepo-menu__item${item.danger ? ' vrepo-menu__item--danger' : ''}${item.className ? ` ${item.className}` : ''}`} disabled={item.disabled} title={item.title || item.label} onClick={() => { closeMenu(); item.onSelect(); }}>
					{vrepoMenuIcon(item.icon)}
					<span>{item.label}</span>
				</button>
			</Fragment>)}
		</div> : null}

        {!repos.length && !repo ? <section className="vrepo-empty">
            <div className="vrepo-empty__intro">
                <span className="vrepo-empty__mark" aria-hidden="true">V</span>
                <div><h2>{text.empty}</h2><p>{text.emptyHint}</p></div>
            </div>
			<div className="vrepo-empty__actions">
				{renderSetupCoreActions('empty')}
            </div>
        </section> : null}

        {mode === 'repo' ? <VRepoDialog title={draft.repair_only ? text.repairRemoteConnection : draft.id ? text.editConnection : text.newRepo} titleId="vrepo-repo-dialog-title" className="vrepo-dialog--repo" closeLabel={text.close} closeDisabled={busy || selectingRoot} onClose={() => setMode('none')} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy || selectingRoot} onClick={() => setMode('none')}>{text.cancel}</button>
			{draft.repair_only ? null : <button type="button" title={tips.save} onClick={() => void saveRepo({ ...draft, version: draft.version || 1, name: draft.name || '', root_path: draft.root_path || '', remote: draft.location === 'remote' ? { host: draft.ssh_host || '', port: Number(draft.ssh_port || 22), user: draft.ssh_user || '' } : undefined, nodes: draft.nodes || [] })} disabled={busy || selectingRoot || (draft.location === 'remote' && !remoteConnectionVerified)}>{text.save}</button>}
		</>}>
			{errorBanner}
			<div className="vrepo-editor">
			{draft.repair_only ? <p className="vrepo-repair-hint" role="status">{text.repairConnectionHint}</p> : <><label>{text.name}<input value={draft.name || ''} onChange={(e) => setDraft({ ...draft, name: e.target.value })} /></label>
	            <label>{text.location}<select value={draft.location || 'local'} onChange={(e) => { remoteConnectionRequestRef.current += 1; setDraft({ ...draft, location: e.target.value }); setRemoteConnection(null); }}><option value="local">{text.localLocation}</option><option value="remote">{text.remoteLocation}</option></select></label></>}
            {draft.location === 'remote' ? <>
                <div className="vrepo-inline"><label>{text.server}<input value={draft.ssh_host || ''} readOnly={!!draft.repair_only} onChange={(e) => updateRemoteDraft({ ssh_host: e.target.value })} /></label><label>{text.port}<input type="number" min="1" max="65535" value={draft.ssh_port || 22} readOnly={!!draft.repair_only} onChange={(e) => updateRemoteDraft({ ssh_port: e.target.value })} /></label></div>
                <label>{text.sshUser}<input value={draft.ssh_user || ''} readOnly={!!draft.repair_only} onChange={(e) => updateRemoteDraft({ ssh_user: e.target.value })} /></label>
                <label>{text.sshPassword}<input type="password" autoComplete="new-password" value={draft.ssh_password || ''} placeholder={draft.id ? text.passwordHint : ''} onChange={(e) => updateRemoteDraft({ ssh_password: e.target.value })} /></label>
				<label>{text.remoteRoot}<input value={draft.root_path || ''} placeholder="/srv/workspace" readOnly={!!draft.id || !!draft.repair_only} onChange={(e) => updateRemoteDraft({ root_path: e.target.value })} />{draft.id ? <small>{text.rootManagedByMigration}</small> : null}</label>
                {remoteConnection?.error_code === 'host_key_untrusted' ? <div className="vrepo-host-key"><strong>{text.hostKeyPrompt}</strong><code>{remoteConnection.host_key_algorithm} {remoteConnection.host_key_fingerprint}</code><label className="vrepo-check"><input type="checkbox" checked={!!draft.trust_host_key} onChange={(e) => setDraft({ ...draft, trust_host_key: e.target.checked })} />{text.trustHostKey}</label></div> : null}
				{remoteConnection?.error_code === 'host_key_changed' ? <div className="vrepo-host-key" role="alert"><strong>{text.hostKeyChangedPrompt}</strong><code>{remoteConnection.host_key_algorithm} {remoteConnection.host_key_fingerprint}</code><button type="button" className="danger" disabled={busy || !draft.id} onClick={() => void resetRemoteHostKey()}>{text.removeSavedHostKey}</button></div> : null}
				{!draft.repair_only && remoteConnection?.connected && remoteConnection?.error_code === 'root_not_found' ? <div className="vrepo-root-missing" role="alert"><span>{text.rootMissingPrompt}</span><button type="button" disabled={busy} title={tips.createRemoteRoot} onClick={() => void createRemoteRoot()}>{text.createRemoteRoot}</button></div> : null}
                {remoteConnection?.connected && remoteConnection?.root_exists ? <p className="vrepo-connection-ok">{text.connected} · Git {remoteConnection.git_version || '—'} · SVN {remoteConnection.svn_version || '—'}</p> : null}
				{draft.repair_only && remoteConnectionVerified ? <p className="vrepo-repair-hint" role="status">{text.repairSucceeded}</p> : null}
                <button type="button" className="secondary" disabled={busy || (draft.repair_only && syncStatus === 'syncing')} title={draft.repair_only ? tips.testAndRepair : tips.testConn} onClick={() => void testRemoteConnection()}>{draft.repair_only ? text.testAndRepair : text.testConnection}</button>
            </> : <label>{text.root}<div className="vrepo-inline"><input value={draft.root_path || ''} readOnly /><button type="button" className="secondary" disabled={busy || selectingRoot} title={tips.chooseRoot} onClick={() => void selectRoot()}>{selectingRoot ? text.loading : text.choose}</button></div></label>}
			</div>
        </VRepoDialog> : null}

		{mode === 'migration' && repo ? <VRepoDialog title={text.moveRootTitle} titleId="vrepo-migration-dialog-title" className="vrepo-dialog--migration" closeLabel={text.close} closeDisabled={busy || selectingRoot} onClose={() => setMode('none')} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy || selectingRoot} onClick={() => setMode('none')}>{text.cancel}</button>
			{migrationComplete ? <button type="button" title={text.close} onClick={() => setMode('none')}>{text.close}</button> : <button type="button" title={tips.migrateNow} disabled={busy || !migrationPreview?.can_migrate} onClick={() => void migrateRoot()}>{busy ? text.migrating : text.migrateNow}</button>}
		</>}>
			{errorBanner}
			<div className="vrepo-migration">
				<p className="vrepo-migration__hint">{text.moveRootHint}</p>
				<label>{text.currentRoot}<code>{repo.root_path}</code></label>
				{repo.remote ? <label>{text.destinationRoot}<input value={migrationDestination} placeholder="/srv/workspace" onChange={(event) => { setMigrationDestination(event.target.value); setMigrationPreview(null); setMigrationComplete(false); }} /></label> : <label>{text.destinationRoot}<div className="vrepo-inline"><input value={migrationDestination} readOnly /><button type="button" className="secondary" disabled={busy || selectingRoot} title={tips.chooseDest} onClick={() => void selectMigrationDestination()}>{selectingRoot ? text.loading : text.chooseDestination}</button></div></label>}
				{!migrationComplete ? <button type="button" className="secondary" disabled={busy || !migrationDestination.trim()} title={tips.inspectMigration} onClick={() => void previewRootMigration()}>{busy ? text.loading : migrationPreview ? text.previewAgain : text.inspectMigration}</button> : <p className="vrepo-connection-ok" role="status">{text.migrationComplete}</p>}
				{migrationPreview ? <div className={`vrepo-migration__preview${migrationPreview.can_migrate ? ' is-ready' : ' is-blocked'}`}>
					<strong>{migrationPreview.can_migrate ? text.migrationReady : migrationPreview.reason || text.migrationConflict}</strong>
					<dl><dt>{text.sourceFiles}</dt><dd>{migrationPreview.source_file_count.toLocaleString()} · {migrationPreview.source_size_bytes.toLocaleString()} bytes</dd><dt>{text.destinationFiles}</dt><dd>{migrationPreview.destination_exists ? `${migrationPreview.destination_file_count.toLocaleString()} · ${migrationPreview.destination_size_bytes.toLocaleString()} bytes` : '—'}</dd></dl>
				</div> : null}
			</div>
		</VRepoDialog> : null}

		{mode === 'root-binding' && repo ? <VRepoDialog title={repo.root_repair ? text.reconnectRootTitle : text.bindLocalRootTitle} titleId="vrepo-root-binding-dialog-title" className="vrepo-dialog--migration" closeLabel={text.close} closeDisabled={busy || selectingRoot} onClose={() => setMode('none')} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy || selectingRoot} onClick={() => setMode('none')}>{text.cancel}</button>
			<button type="button" title={repo.root_repair ? tips.reconnectRoot : tips.bindRoot} disabled={busy || !rootBindingDestination.trim()} onClick={() => void bindLocalRoot()}>{busy ? text.bindingRoot : repo.root_repair ? text.reconnectRoot : text.bindLocalRoot}</button>
		</>}>
			{errorBanner}
			<div className="vrepo-migration">
				<p className="vrepo-migration__hint">{repo.root_repair ? text.reconnectRootHint : text.bindLocalRootHint}</p>
				<p className="vrepo-migration__hint">{repo.root_repair ? text.reconnectRootUnavailableHint : text.locationUnavailableHint}</p>
				<label>{text.destinationRoot}<div className="vrepo-inline"><input value={rootBindingDestination} readOnly /><button type="button" className="secondary" disabled={busy || selectingRoot} title={tips.chooseDest} onClick={() => void selectRootBindingDestination()}>{selectingRoot ? text.loading : text.chooseDestination}</button></div></label>
			</div>
		</VRepoDialog> : null}

		{mode === 'mapping-target' && repo ? <VRepoDialog title={draft.mapping_id ? text.editMachineMapping : text.addMachineMapping} titleId="vrepo-mapping-target-dialog-title" className="vrepo-dialog--repo" closeLabel={text.close} closeDisabled={busy || selectingRoot} onClose={() => setMode('none')} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy || selectingRoot} onClick={() => setMode('none')}>{text.cancel}</button>
			<button type="button" title={tips.save} disabled={busy || selectingRoot || mappingTargetTestRequired} onClick={() => void saveMachineMapping()}>{text.save}</button>
		</>}>
			{errorBanner}
			<div className="vrepo-editor">
				<label>{text.mappingName}<input value={draft.mapping_label || ''} onChange={(e) => setDraft({ ...draft, mapping_label: e.target.value })} /></label>
				<label>{text.mappingKind}<select value={draft.mapping_kind || 'local'} disabled={!!draft.mapping_id} onChange={(e) => { remoteConnectionRequestRef.current += 1; setDraft({ ...draft, mapping_kind: e.target.value }); setRemoteConnection(null); }}><option value="local">{text.localMachine}</option><option value="remote">{text.remoteSSHMachine}</option></select></label>
				{draft.coords_locked ? <p className="vrepo-repair-hint" role="status">{text.mappingDefaultLocked}</p> : null}
				{mappingTargetTestRequired ? <p className="vrepo-repair-hint" role="status">{text.mappingTestRequired}</p> : null}
				{draft.mapping_kind === 'remote' ? <>
					<div className="vrepo-inline"><label>{text.server}<input value={draft.ssh_host || ''} readOnly={!!draft.coords_locked} onChange={(e) => updateRemoteDraft({ ssh_host: e.target.value })} /></label><label>{text.port}<input type="number" min="1" max="65535" value={draft.ssh_port || 22} readOnly={!!draft.coords_locked} onChange={(e) => updateRemoteDraft({ ssh_port: e.target.value })} /></label></div>
					<label>{text.sshUser}<input value={draft.ssh_user || ''} readOnly={!!draft.coords_locked} onChange={(e) => updateRemoteDraft({ ssh_user: e.target.value })} /></label>
					<label>{text.sshPassword}<input type="password" autoComplete="new-password" value={draft.ssh_password || ''} placeholder={draft.mapping_id ? text.passwordHint : ''} onChange={(e) => updateRemoteDraft({ ssh_password: e.target.value })} /></label>
					<label>{text.remoteRoot}<input value={draft.root_path || ''} placeholder="/srv/workspace" readOnly={!!draft.coords_locked} onChange={(e) => updateRemoteDraft({ root_path: e.target.value })} /></label>
					{remoteConnection?.error_code === 'host_key_untrusted' ? <div className="vrepo-host-key"><strong>{text.hostKeyPrompt}</strong><code>{remoteConnection.host_key_algorithm} {remoteConnection.host_key_fingerprint}</code><label className="vrepo-check"><input type="checkbox" checked={!!draft.trust_host_key} onChange={(e) => setDraft({ ...draft, trust_host_key: e.target.checked })} />{text.trustHostKey}</label></div> : null}
					{remoteConnection?.error_code === 'host_key_changed' ? <div className="vrepo-host-key" role="alert"><strong>{text.hostKeyChangedPrompt}</strong><code>{remoteConnection.host_key_algorithm} {remoteConnection.host_key_fingerprint}</code><button type="button" className="danger" disabled={busy} onClick={() => void resetMappingTargetHostKey()}>{text.removeSavedHostKey}</button></div> : null}
					{remoteConnection?.connected && remoteConnection?.error_code === 'root_not_found' ? <div className="vrepo-root-missing" role="alert"><span>{text.rootMissingPrompt}</span><button type="button" disabled={busy} title={tips.createRemoteRoot} onClick={() => void createMappingRemoteRoot()}>{text.createRemoteRoot}</button></div> : null}
					{remoteConnection?.connected && remoteConnection?.root_exists ? <p className="vrepo-connection-ok">{text.connected} · Git {remoteConnection.git_version || '—'} · SVN {remoteConnection.svn_version || '—'}</p> : null}
					<button type="button" className="secondary" disabled={busy} title={tips.testMapping} onClick={() => void testMappingTargetConnection()}>{busy ? text.mappingTesting : text.testMappingConnection}</button>
				</> : <label>{text.root}<div className="vrepo-inline"><input value={draft.root_path || ''} readOnly /><button type="button" className="secondary" disabled={busy || selectingRoot || !!draft.coords_locked} title={tips.chooseRoot} onClick={() => void selectRoot()}>{selectingRoot ? text.loading : text.choose}</button></div>{draft.coords_locked ? <small>{text.mappingDefaultLocked}</small> : null}</label>}
			</div>
		</VRepoDialog> : null}

		{mode === 'coding-target' && repo ? <VRepoDialog title={text.selectCodingTarget} titleId="vrepo-coding-target-dialog-title" className="vrepo-dialog--node" closeLabel={text.close} closeDisabled={!!startingRepositoryID} onClose={() => setMode('none')} footer={<button type="button" className="secondary" title={tips.cancel} disabled={!!startingRepositoryID} onClick={() => setMode('none')}>{text.cancel}</button>}>
			{errorBanner}
			<p className="vrepo-migration__hint">{text.selectCodingTargetHint}</p>
			<div className="vrepo-coding-targets">{machineMappings.map((mapping) => { const statusClass = mapping.last_status === 'ok' ? 'is-ok' : mapping.last_status === 'error' ? 'is-error' : 'is-pending'; const statusLabel = mapping.last_status === 'ok' ? text.mappingHealthy : mapping.last_status === 'error' ? text.mappingFailed : text.mappingUnverified; return <button type="button" key={mapping.id} className="vrepo-coding-target" title={`${mappingStartsRemoteCoding(mapping) ? tips.startRemoteCoding : tips.startLocalCoding} · ${machineMappingDisplayPath(mapping)}`} disabled={!!startingRepositoryID} onClick={() => void startCodingTask(repo, mapping.id)}><span className={`vrepo-mapping-dot ${statusClass}`} role="img" aria-label={statusLabel} /><span className="vrepo-machine-mapping__kind">{mappingKindIcon(mapping.kind)}<em>{mappingStartsRemoteCoding(mapping) ? text.remoteSSHMachine : text.localMachine}</em></span><strong>{mapping.label}{mapping.is_default ? <span className="vrepo-machine-mapping__default">{text.defaultMappingBadge}</span> : null}<span className="vrepo-machine-mapping__agent">{mappingStartsRemoteCoding(mapping) ? text.remoteCodingAgent : text.localCodingAgent}</span></strong><span className="vrepo-coding-target__path">{machineMappingDisplayPath(mapping)}</span>{startingRepositoryID === repo.id && startingCodingMappingID === mapping.id ? <span className="vrepo-button-spinner" aria-hidden="true" /> : null}</button>; })}</div>
		</VRepoDialog> : null}

		{mode === 'env-mapping' && repo ? (() => {
			const selectedEnvMapping = machineMappings.find((m) => m.id === draft.mapping_id);
			const isLocalEnvMapping = selectedEnvMapping?.kind === 'local';
			const envNameError = validateEnvVarName(String(draft.name || ''));
			return <VRepoDialog title={draft.original_name ? text.editEnvMapping : text.addEnvMapping} titleId="vrepo-env-mapping-dialog-title" className="vrepo-dialog--node" closeLabel={text.close} closeDisabled={busy || selectingRoot} onClose={() => setMode('none')} footer={<>
				<button type="button" className="secondary" title={tips.cancel} disabled={busy || selectingRoot} onClick={() => setMode('none')}>{text.cancel}</button>
				<button type="button" title={tips.save} disabled={busy || selectingRoot || !machineMappings.length || Boolean(envNameError)} onClick={() => void saveEnvMapping()}>{text.save}</button>
			</>}>
				{errorBanner}
				<div className="vrepo-editor">
					<p className="vrepo-repair-hint">{text.envVarInjectHint}</p>
					<div className="vrepo-env-presets">
						<span>{text.envVarPresets}</span>
						<div className="vrepo-env-presets__chips">
							{ENV_VAR_PRESETS.map((preset) => <button type="button" key={preset} className={`secondary vrepo-env-preset-chip${draft.name === preset ? ' is-active' : ''}`} disabled={busy} onClick={() => setDraft((cur: any) => ({ ...cur, name: preset }))}>{preset}</button>)}
						</div>
					</div>
					<label>{text.envVarName}<input className="vrepo-mono-input" aria-invalid={Boolean(envNameError)} value={draft.name || ''} placeholder="CMAKE_INSTALL_PREFIX" onChange={(e) => setDraft({ ...draft, name: e.target.value })} />{envNameError ? <small className="vrepo-field-error" role="alert">{envNameError}</small> : null}</label>
					<label>{text.envVarMapping}<select value={draft.mapping_id || ''} disabled={!!draft.original_name || !machineMappings.length} onChange={(e) => setDraft({ ...draft, mapping_id: e.target.value })}>{machineMappings.map((m) => <option key={m.id} value={m.id}>{`${m.label} · ${m.kind === 'remote_ssh' ? text.remoteSSHMachine : text.localMachine} · ${machineMappingDisplayPath(m)}`}</option>)}</select></label>
					<label>{text.envVarValue}<div className="vrepo-inline"><input className="vrepo-mono-input" value={draft.path || ''} placeholder={isLocalEnvMapping ? 'D:\\deps\\install' : '/opt/deps/install'} onChange={(e) => setDraft({ ...draft, path: e.target.value })} />{isLocalEnvMapping ? <button type="button" className="secondary" disabled={busy || selectingRoot} title={tips.chooseRoot} onClick={() => void selectEnvVarLocalPath()}>{selectingRoot ? text.loading : text.choose}</button> : null}</div></label>
					<label>{text.envVarDescription}<input value={draft.description || ''} placeholder={tailText(lang, 'e.g. CMake install prefix for local builds', '例如：本机 CMake 安装前缀路径')} onChange={(e) => setDraft({ ...draft, description: e.target.value })} /></label>
				</div>
			</VRepoDialog>;
		})() : null}

		{(repositoryRecords.length || repo) ? <div className="vrepo-management-shell">
            {repositoryList}
            {repo ? <div className="vrepo-layout">
            <aside className="vrepo-tree" aria-label={repo.name}>
				<div className="vrepo-tree__head"><div><strong>{text.repositoryList}</strong><span>{repo.root_path}</span></div><div><button type="button" aria-label={text.addGroup} title={tips.addGroup} disabled={mutationLocked} onClick={() => { setMode('group'); setDraft({ parent_id: selected?.repository ? selected.parent_id : selectedId }); }}>{text.addGroupShort}</button><button type="button" aria-label={text.addRepo} title={tips.addRepo} disabled={mutationLocked} onClick={() => { if (selected && !selected.repository) { setMode('mapping'); setDraft({ parent_id: selected.id, kind: 'git', enabled: true }); return; } setMode('mapping'); setDraft({ parent_id: selected?.repository ? selected.parent_id : selectedId, kind: 'git', enabled: true }); }}>{text.addRepoShort}</button></div></div>
                <div role="tree" aria-label={repo.name} className={dropTargetID === '' ? 'is-root-drop-target' : ''} onDragOver={(event) => { if (event.target === event.currentTarget && canMoveTreeNode(draggedNodeID, '')) { event.preventDefault(); event.dataTransfer.dropEffect = 'move'; setDropTargetID(''); } }} onDragLeave={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropTargetID((current) => current === '' ? null : current); }} onDrop={(event) => { if (event.target !== event.currentTarget) return; event.preventDefault(); const sourceID = draggedNodeID || event.dataTransfer.getData('text/plain'); void moveTreeNode(sourceID, ''); }}>
					<div role="treeitem" aria-level={1} aria-selected={!selectedId} aria-expanded="true" data-vrepo-tree-root tabIndex={!selectedId ? 0 : -1} className={`vrepo-tree__item vrepo-tree__root-item${!selectedId ? ' is-selected' : ''}${dropTargetID === '' ? ' is-drop-target' : ''}`} onClick={(event) => { event.currentTarget.focus(); setSelectedId(''); }} onContextMenu={(event) => { event.currentTarget.focus(); openTreeContextMenu(event, null); }} onKeyDown={(event) => { if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) { event.preventDefault(); openTreeContextMenu(event, null); return; } const firstNodeID = visibleNodeIDs[0]; const lastNodeID = visibleNodeIDs[visibleNodeIDs.length - 1]; if ((event.key === 'ArrowDown' || event.key === 'ArrowRight') && firstNodeID) { event.preventDefault(); setSelectedId(firstNodeID); focusTreeItem(firstNodeID); } else if (event.key === 'End' && lastNodeID) { event.preventDefault(); setSelectedId(lastNodeID); focusTreeItem(lastNodeID); } }} onDragOver={(event) => { if (canMoveTreeNode(draggedNodeID, '')) { event.preventDefault(); event.dataTransfer.dropEffect = 'move'; setDropTargetID(''); } }} onDragLeave={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropTargetID((current) => current === '' ? null : current); }} onDrop={(event) => { event.preventDefault(); const sourceID = draggedNodeID || event.dataTransfer.getData('text/plain'); void moveTreeNode(sourceID, ''); }}>
                        <span className="vrepo-tree__chevron" aria-hidden><svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M4 6.5 8 10.5l4-4" /></svg></span><span className="vrepo-tree__icon">{treeNodeIcon()}</span><span className={`vrepo-tree__label${!selectedId ? ' is-selected' : ''}${dropTargetID === '' ? ' is-drop-target' : ''}`}>{repo.name}</span>
					</div>
					{renderNodes('', 1)}
				</div>
            </aside>
            <main className="vrepo-detail">
				{machineMappings.length > 1 ? <div className="vrepo-mapping-switch"><label>{text.currentMapping}<select aria-label={text.currentMapping} disabled={mutationLocked} value={activeMapping?.id || ''} onChange={(event) => selectActiveMapping(event.target.value)}>{machineMappings.map((mapping) => <option key={mapping.id} value={mapping.id}>{`${mapping.label} · ${machineMappingDisplayPath(mapping)}`}</option>)}</select></label>{activeMapping ? <span className={`vrepo-mapping-dot ${activeMapping.last_status === 'ok' ? 'is-ok' : activeMapping.last_status === 'error' ? 'is-error' : 'is-pending'}`} role="img" aria-label={activeMapping.last_status === 'ok' ? text.mappingHealthy : activeMapping.last_status === 'error' ? text.mappingFailed : text.mappingUnverified} title={activeMapping.last_error || undefined} /> : null}</div> : null}
                {selected ? <section>
                    <div className="vrepo-detail__title"><div><span className="vrepo-detail__kind">{selected.repository?.kind.toUpperCase() || 'DIR'}</span><h2>{selected.name}</h2></div><div><button type="button" className="secondary" title={tips.editNode} disabled={mutationLocked} onClick={() => { setMode(selected.repository ? 'mapping' : 'group'); setDraft({ ...selected, ...(selected.repository || {}) }); }}>{text.edit}</button><button type="button" className="danger" title={tips.removeNode} disabled={mutationLocked} onClick={() => void removeNode(selected.id)}>{text.remove}</button></div></div>
					{selected.repository ? <><dl className="vrepo-facts">{selected.repository.remote_url ? <><dt>{text.remote}</dt><dd>{selectedStatus?.remote_url || selected.repository.remote_url}</dd></> : null}{selected.repository.ref_name ? <><dt>{selected.repository.ref_type === 'tag' ? text.tagRef : text.branchRef}</dt><dd>{selected.repository.ref_name}</dd></> : null}{selectedStatus?.branch ? <><dt>{text.branch}</dt><dd>{selectedStatus.branch}</dd></> : null}<dt>{text.status}</dt><dd>{selectedStatusLabel}</dd>{directoryStats && selected.repository.kind === 'local' ? <><dt>{text.files}</dt><dd>{directoryStats.file_count}</dd><dt>{text.size}</dt><dd>{directoryStats.size_bytes.toLocaleString()} bytes</dd></> : null}</dl><div className="vrepo-detail__actions">{!activeMappingIsRemote ? <button type="button" className="secondary" title={tips.openFolder} onClick={() => void openMappedFolder()}>{text.openFolder}</button> : null}{selected.repository.kind !== 'local' && !selectedIsCheckedOut ? <button type="button" className={checkingOut ? 'is-loading' : undefined} disabled={mutationLocked} aria-busy={checkingOut} title={tips.checkout} onClick={() => void checkoutSelectedRepositoryNode(repo, selected.id)}>{checkingOut ? <span className="vrepo-button-spinner" aria-hidden="true" /> : null}<span>{checkingOut ? text.checkingOut : text.checkout}</span></button> : null}{selected.repository.kind === 'git' && selectedIsCheckedOut ? <button type="button" className="secondary" disabled={changesLoading} aria-busy={changesLoading} onClick={() => void openChanges()}>{changesLoading ? text.loadingChanges : text.changes}</button> : null}{selected.repository.kind === 'local' ? <button type="button" className="secondary" title={tips.calcSize} onClick={() => void loadDirectoryStats()}>{text.calculateSize}</button> : null}</div></> : null}
					{changesOpen ? <section className="vrepo-changes" aria-label={text.changesTitle}><header className="vrepo-changes__head"><div><h3>{text.changesTitle}</h3><p>{text.changesHint}</p></div><div><button type="button" className="secondary" disabled={changesLoading} onClick={() => void openChanges()}>{text.refreshChanges}</button><button type="button" className="secondary" onClick={() => { changesRequestRef.current += 1; setChanges(null); setChangesNodeID(''); setChangesFilePath(''); }}>{text.closeChanges}</button></div></header><div className="vrepo-changes__summary"><span>{changes?.branch || selectedStatus?.branch || 'HEAD'}</span><span>{changes?.head ? changes.head.slice(0, 8) : ''}</span></div><div className="vrepo-changes__grid"><section><h4>{text.changedFiles}</h4>{changes?.files_truncated ? <p className="vrepo-changes__notice" role="status">{text.changesTruncated}</p> : null}{changes?.files.length ? <div className="vrepo-change-list">{changes.files.map((file) => { const label = changeLabel(file); return <button type="button" key={`${file.path}\u0000${file.original_path || ''}`} className={changesFilePath === file.path ? 'is-selected' : ''} onClick={() => void selectChangeFile(file.path)}><span><strong>{file.path}</strong>{file.original_path ? <em>{file.original_path}</em> : null}</span><small className={label === text.conflict ? 'is-conflict' : undefined}>{label}</small></button>; })}</div> : <p className="vrepo-changes__empty">{text.noChanges}</p>}</section><section><h4>{text.recentCommits}</h4><div className="vrepo-commit-graph">{changes?.commits.map((commit) => <div key={commit.hash}><span className="vrepo-commit-graph__rail" aria-hidden>●</span><p><strong>{commit.subject}</strong><small>{commit.short_hash} · {commit.author} · {commit.date}{commit.decorations ? ` · ${commit.decorations}` : ''}</small></p></div>)}</div></section></div><section className="vrepo-diff"><h4>{changesFilePath || text.selectChange}</h4>{changesFilePath ? changes?.diff ? <pre>{changes.diff}</pre> : <p className="vrepo-changes__empty">{text.noDiff}</p> : <p className="vrepo-changes__empty">{text.selectChange}</p>}</section></section> : null}
					{selectedStatus?.status ? <pre className="vrepo-status-output">{selectedStatus.status}</pre> : null}
						</section> : (() => {
							const allEnvRows = machineMappings.flatMap((mapping) => (mapping.env_vars || []).map((envVar) => ({ mapping, envVar })));
							const effectiveFilter = envFilterMappingID !== 'all' && machineMappings.some((m) => m.id === envFilterMappingID) ? envFilterMappingID : 'all';
							const filteredEnvRows = effectiveFilter === 'all' ? allEnvRows : allEnvRows.filter((row) => row.mapping.id === effectiveFilter);
							const hasAttention = Object.values(statuses).some(statusNeedsAttention);
							const hasChecked = Object.keys(statuses).length > 0;
							const healthStateClass = hasAttention ? 'is-attention' : hasChecked ? 'is-healthy' : 'is-pending';
							return <section className="vrepo-overview">
								<div className="vrepo-overview__title">
									<div>
										<span className="vrepo-overview__badge">{repo.remote ? text.remoteRepository : text.localRepository}</span>
										<h2>{repo.name}</h2>
										<button type="button" className="vrepo-machine-mapping__path" title={`${repo.root_path} · ${tailText(lang, 'Click to copy path', '点击复制路径')}`} onClick={() => copyTextWithFeedback('repo-root', repo.root_path)}><span>{repo.root_path}</span>{copiedEnvKey === 'repo-root' ? <em>{text.envVarCopied}</em> : null}</button>
									</div>
								</div>
								<div className="vrepo-health">
									<div className={`vrepo-kpi ${healthStateClass}`}><span>{text.health}</span><strong>{hasAttention ? text.needsAttention : hasChecked ? text.healthy : text.pendingStatus}</strong></div>
									<div className="vrepo-kpi"><span>{text.subRepoMappings}</span><strong>{repo.nodes.filter((node) => node.repository).length}</strong></div>
									<div className="vrepo-kpi"><span>{text.machineMappings}</span><strong>{machineMappings.length || '—'}</strong></div>
									<div className="vrepo-kpi is-clickable" role="button" tabIndex={0} title={tips.envMappingsJump} onClick={() => document.querySelector('.vrepo-env-mappings')?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })} onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); document.querySelector('.vrepo-env-mappings')?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }); } }}><span>{text.envMappings}</span><strong>{allEnvRows.length}</strong></div>
								</div>
								<div className="vrepo-machine-mappings" role="group" aria-label={text.machineMappings}>
									<div className="vrepo-machine-mappings__head">
										<h3>{text.machineMappings}</h3>
										<button type="button" className="secondary" title={tips.addMachineMapping} disabled={mutationLocked} onClick={openAddMachineMapping}>{text.addMachineMapping}</button>
									</div>
									{machineMappings.length ? <div className="vrepo-machine-mappings__table">{machineMappings.map((mapping) => {
										const statusClass = mapping.last_status === 'ok' ? 'is-ok' : mapping.last_status === 'error' ? 'is-error' : 'is-pending';
										const statusLabel = mapping.last_status === 'ok' ? text.mappingHealthy : mapping.last_status === 'error' ? `${text.mappingFailed}${mapping.last_error ? ` · ${mapping.last_error}` : ''}` : text.mappingUnverified;
										const envCount = mapping.env_vars?.length || 0;
										return <div className="vrepo-machine-mapping" key={mapping.id} data-vrepo-mapping-id={mapping.id}>
											<div className="vrepo-machine-mapping__meta">
												<span className={`vrepo-mapping-dot ${statusClass}`} role="img" aria-label={statusLabel} title={statusLabel} />
												<span className="vrepo-machine-mapping__kind">{mappingKindIcon(mapping.kind)}<em>{mapping.kind === 'remote_ssh' ? text.remoteSSHMachine : text.localMachine}</em></span>
												<strong className="vrepo-machine-mapping__label">{mapping.label}{mapping.is_default ? <span className="vrepo-machine-mapping__default">{text.defaultMappingBadge}</span> : null}{envCount > 0 ? <button type="button" className="vrepo-machine-mapping__env-badge" onClick={() => { setEnvFilterMappingID(mapping.id); document.querySelector('.vrepo-env-mappings')?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }); }}>{`${envCount} ENV`}</button> : null}</strong>
												<button type="button" className="vrepo-machine-mapping__path" title={`${machineMappingDisplayPath(mapping)} · ${tailText(lang, 'Click to copy path', '点击复制路径')}`} onClick={() => copyTextWithFeedback(`path:${mapping.id}`, mapping.root_path || machineMappingDisplayPath(mapping))}><span>{machineMappingDisplayPath(mapping)}</span>{copiedEnvKey === `path:${mapping.id}` ? <em>{text.envVarCopied}</em> : null}</button>
											</div>
											<span className="vrepo-machine-mapping__actions">
												<button type="button" className="secondary" title={mappingStartsRemoteCoding(mapping) ? tips.startRemoteCoding : tips.startLocalCoding} disabled={mutationLocked || !!startingRepositoryID} aria-busy={startingRepositoryID === repo.id && startingCodingMappingID === mapping.id} onClick={() => void startCodingTask(repo, mapping.id)}>{startingRepositoryID === repo.id && startingCodingMappingID === mapping.id ? <span className="vrepo-button-spinner" aria-hidden="true" /> : null}{mappingStartsRemoteCoding(mapping) ? text.startRemoteCoding : text.startLocalCoding}</button>
												<button type="button" className="secondary" title={tips.testMapping} disabled={mutationLocked} onClick={() => void testMachineMapping(mapping)}>{mapping.kind === 'remote_ssh' ? text.testMappingConnection : text.verifyMappingPath}</button>
												<button type="button" className="secondary" title={tips.addEnvMapping} disabled={mutationLocked} onClick={() => openAddEnvMapping(mapping.id)}>{text.envMappingMenu}</button>
												{!mapping.is_default ? <button type="button" className="secondary" title={tips.setDefaultMapping} disabled={mutationLocked} onClick={() => void setDefaultMachineMapping(mapping)}>{text.setDefaultMapping}</button> : null}
												<button type="button" className="secondary" title={tips.editMachineMapping} disabled={mutationLocked} onClick={() => openEditMachineMapping(mapping)}>{text.edit}</button>
												<button type="button" className="danger" title={machineMappings.length <= 1 ? text.removeLastMapping : tips.removeMachineMapping} disabled={mutationLocked || machineMappings.length <= 1} onClick={() => void removeMachineMapping(mapping)}>{text.removeMapping}</button>
											</span>
										</div>;
									})}</div> : <p className="vrepo-machine-mappings__empty" role="status">{text.loading}</p>}
								</div>
								<div className="vrepo-env-mappings" role="group" aria-label={text.envMappings}>
									<div className="vrepo-machine-mappings__head">
										<div className="vrepo-env-mappings__title"><h3>{text.envMappings}</h3><span className="vrepo-env-mappings__count">{allEnvRows.length}</span></div>
										<button type="button" className="secondary" title={tips.addEnvMapping} disabled={mutationLocked || !machineMappings.length} onClick={() => openAddEnvMapping(effectiveFilter !== 'all' ? effectiveFilter : undefined)}>{text.addEnvMapping}</button>
									</div>
									{machineMappings.length > 1 && allEnvRows.length > 0 ? <div className="vrepo-env-filters">
										<button type="button" className={`vrepo-env-filter${effectiveFilter === 'all' ? ' is-active' : ''}`} onClick={() => setEnvFilterMappingID('all')}>{text.envVarAllMachines}</button>
										{machineMappings.map((m) => <button type="button" key={m.id} className={`vrepo-env-filter${effectiveFilter === m.id ? ' is-active' : ''}`} onClick={() => setEnvFilterMappingID(m.id)}>{m.label}</button>)}
									</div> : null}
									{filteredEnvRows.length ? <div className="vrepo-env-mappings__list">{filteredEnvRows.map(({ mapping, envVar }) => {
										const rowKey = `${mapping.id}:${envVar.name}`;
										return <div className="vrepo-env-row" key={rowKey} data-vrepo-env-key={rowKey}>
											<div className="vrepo-env-row__main">
												<div className="vrepo-env-row__top">
													<button type="button" className="vrepo-env-row__var" title={text.copyEnvRef} onClick={() => copyEnvVarRef(rowKey, envVar.name, mapping.kind === 'local')}><code>{envVar.name}</code>{copiedEnvKey === rowKey ? <em>{text.envVarCopied}</em> : null}</button>
													<span className="vrepo-env-row__machine">{mappingKindIcon(mapping.kind)}<span>{mapping.label}</span></span>
												</div>
												<div className="vrepo-env-row__value" title={envVar.path}><code>{envVar.path}</code></div>
												{envVar.description ? <p className="vrepo-env-row__desc">{envVar.description}</p> : null}
											</div>
											<div className="vrepo-env-row__actions">
												<button type="button" className="secondary" title={tips.editEnvMapping} disabled={mutationLocked} onClick={() => openEditEnvMapping(mapping.id, envVar)}>{text.edit}</button>
												<button type="button" className="danger" title={tips.removeEnvMapping} disabled={mutationLocked} onClick={() => void deleteEnvMapping(mapping, envVar)}>{text.removeMapping}</button>
											</div>
										</div>;
									})}</div> : <div className="vrepo-env-mappings__empty"><p>{text.envVarEmpty}</p><button type="button" className="secondary" title={tips.addEnvMapping} disabled={mutationLocked || !machineMappings.length} onClick={() => openAddEnvMapping(effectiveFilter !== 'all' ? effectiveFilter : undefined)}>{text.addEnvMapping}</button></div>}
								</div>
							</section>;
						})()}
            </main>
        </div> : <section className="vrepo-management-placeholder"><h2>{text.selectRepository}</h2><p>{text.selectRepositoryHint}</p></section>}
        </div> : null}

		{(mode === 'group' || mode === 'mapping') && repo ? <VRepoDialog title={draft.id ? (mode === 'group' ? text.editGroup : text.editMapping) : (mode === 'group' ? text.addGroup : text.addRepo)} titleId="vrepo-node-dialog-title" className="vrepo-dialog--node" closeLabel={text.close} closeDisabled={busy} onClose={() => setMode('none')} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy} onClick={() => setMode('none')}>{text.cancel}</button>
			<button type="button" title={tips.save} onClick={() => void saveNode()} disabled={busy}>{text.save}</button>
		</>}>
			{errorBanner}
			<div className="vrepo-editor">
                    <label>{text.name}<input value={draft.name || ''} onChange={(e) => setDraft({ ...draft, name: e.target.value })} /></label>
                    <label>{text.parent}<select value={draft.parent_id || ''} onChange={(e) => setDraft({ ...draft, parent_id: e.target.value })}><option value="">{text.rootNode}</option>{repo.nodes.filter((n) => !n.repository).map((n) => <option key={n.id} value={n.id}>{n.name}</option>)}</select></label>
                    {mode === 'mapping' ? <>
	                        <label>{tailText(lang, 'Repository description (optional)', '仓库说明（可选）')}<input value={draft.description || ''} onChange={(e) => setDraft({ ...draft, description: e.target.value })} /></label>
                        <label>{text.type}<select value={draft.kind || 'git'} onChange={(e) => setDraft({ ...draft, kind: e.target.value, credential_id: '', credential_auto_matched: false })}><option value="git">Git</option><option value="svn">SVN</option><option value="local">{text.local}</option></select></label>
							{draft.kind !== 'local' ? <><label>{text.remote}<input value={draft.remote_url || ''} onChange={(e) => { const nextURL = e.target.value; setDraft((prev: any) => { const hasManualCred = !prev.credential_auto_matched && Boolean(prev.credential_id || credentialBindings[prev.id]); if ((prev.kind || 'git') !== 'git' || hasManualCred) { return { ...prev, remote_url: nextURL }; } const autoCred = inferAccountCredentialForRemote(nextURL, accountCredentials); return { ...prev, remote_url: nextURL, credential_id: autoCred, credential_auto_matched: Boolean(autoCred) }; }); }} /></label><label>{text.refType}<select value={draft.ref_type || 'branch'} onChange={(e) => setDraft({ ...draft, ref_type: e.target.value })}><option value="branch">{text.branchRef}</option><option value="tag">{text.tagRef}</option></select></label><label>{text.refName}<input value={draft.ref_name || ''} placeholder={text.defaultRef} onChange={(e) => setDraft({ ...draft, ref_name: e.target.value })} /></label><label>{text.credentials}<div className="vrepo-inline"><select value={draft.credential_id ?? credentialBindings[draft.id] ?? ''} onFocus={() => { const kind = draft.kind === 'svn' ? 'svn' : 'git'; if (!credentials.some((item) => item.kind === kind)) void loadMappingCredentials(kind); }} onChange={(e) => setDraft({ ...draft, credential_id: e.target.value, credential_auto_matched: false })}><option value="">{text.noCredential}</option>{(draft.kind || 'git') === 'git' && accountCredentials.length > 0 ? <optgroup label={text.loggedInAccounts}>{accountCredentials.map((acc) => { const providerLabel = acc.provider === 'gitlab' ? 'GitLab' : 'GitHub'; const identity = acc.login ? `@${acc.login}` : acc.display_name || providerLabel; const hostSuffix = acc.provider === 'gitlab' && acc.host ? ` · ${acc.host}` : ''; const statusSuffix = acc.usable ? '' : ` (${text.accountNeedsScope})`; return <option key={acc.id} value={acc.id} disabled={!acc.usable}>{`${providerLabel} (${identity}${hostSuffix})${statusSuffix}`}</option>; })}</optgroup> : null}{(draft.kind || 'git') === 'git' && accountCredentials.length > 0 ? (credentials.some((item) => item.kind === 'git') ? <optgroup label={text.customCredentials}>{credentials.filter((item) => item.kind === 'git').map((item) => <option key={item.id} value={item.id}>{item.name} · {item.username}</option>)}</optgroup> : null) : credentials.filter((item) => item.kind === (draft.kind || 'git')).map((item) => <option key={item.id} value={item.id}>{item.name} · {item.username}</option>)}</select><button type="button" className="secondary vrepo-credential-add" title={tips.addCredential} onClick={() => void startCredentialManager(true)}>{text.addCredential}</button></div>{(draft.kind || 'git') === 'git' && String(draft.credential_id ?? credentialBindings[draft.id] ?? '').startsWith('account:') && String(draft.remote_url || '').trim() !== '' && !isHTTPSRemoteURL(draft.remote_url || '') ? <small>{tailText(lang, 'Logged-in GitHub/GitLab accounts authenticate over HTTPS. Switch the repository URL to https:// or clear the credential to use your SSH key.', '已登录 GitHub/GitLab 账号凭据仅支持 HTTPS 仓库地址；SSH 地址请改用 https:// 地址或选择「不使用凭据」以走本机 SSH 密钥。')}</small> : null}</label>{draft.kind === 'git' ? <div className="vrepo-git-create"><button type="button" className="secondary vrepo-git-create-toggle" aria-expanded={gitCreateOpen} disabled={busy} onClick={() => setGitCreateOpen((open) => !open)}>{gitCreateOpen ? text.hideCreateRepo : text.createRepoOnPlatform}</button>{gitCreateOpen ? <GitRepoCreatePanel lang={lang} service={gitCreateService} onServiceChange={(next) => setGitCreateService(next)} submitLabel={tailText(lang, 'Create repository', '创建仓库')} onCreated={(created) => void handleGitRepoCreated(created)} testIdPrefix="vrepo-git-create" /> : null}{gitCreateNote ? <p className="vrepo-git-create-note" role="status">{gitCreateNote}</p> : null}</div> : null}</> : null}
						{draft.kind !== 'local' ? <label className="vrepo-check"><input type="checkbox" disabled={draft.enabled === false} checked={!!draft.checkout_after_save} onChange={(e) => setDraft({ ...draft, checkout_after_save: e.target.checked })} />{text.checkoutAfterSave}</label> : null}
	                        {draft.kind === 'local' ? <p className="vrepo-local-directory-note">{text.localDirectoryCreated}</p> : <label className="vrepo-check"><input type="checkbox" checked={!!draft.create_directory} onChange={(e) => setDraft({ ...draft, create_directory: e.target.checked })} />{text.createDir}</label>}
                        <label className="vrepo-check"><input type="checkbox" checked={draft.enabled !== false} onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })} />{text.enabled}</label>
                    </> : null}
			</div>
		</VRepoDialog> : null}

		{mode === 'credentials' ? <VRepoDialog title={text.manageCredentials} titleId="vrepo-credentials-dialog-title" className="vrepo-dialog--credentials" closeLabel={text.close} closeDisabled={busy} onClose={closeCredentialManager} footer={<button type="button" className="secondary" title={text.close} disabled={busy} onClick={closeCredentialManager}>{text.close}</button>}>
			{errorBanner}
            <div className="vrepo-credential-layout">
                <div className="vrepo-credential-list-col">
                    <section className="vrepo-account-creds">
                        <div className="vrepo-account-creds__head"><h4>{text.accountCredentialsTitle}</h4></div>
                        <p className="vrepo-account-creds__hint">{text.accountCredentialsHint}</p>
                        {accountCredentials.length ? accountCredentials.map((acc) => {
                            const providerLabel = acc.provider === 'gitlab' ? 'GitLab' : 'GitHub';
                            return <div className="vrepo-account-cred-row" key={acc.id}>
                                <div>
                                    <strong>{providerLabel}{acc.login ? ` (@${acc.login})` : ''}</strong>
                                    <span>{acc.host || acc.origin || ''}{acc.reason ? ` · ${acc.reason}` : ''}</span>
                                </div>
                                <span className={`vrepo-account-cred-badge${acc.usable ? ' is-ready' : ' is-warn'}`}>{acc.usable ? text.accountConnected : text.accountNeedsScope}</span>
                            </div>;
                        }) : <p className="vrepo-account-creds__empty">{text.noLoggedInAccounts}</p>}
                    </section>
                    <div className="vrepo-custom-creds">
                        <h4>{text.customCredentials}</h4>
                        {credentials.length ? credentials.map((credential) => <div className="vrepo-credential-row" key={credential.id}><div><strong>{credential.name}</strong><span>{credential.provider ? `${credential.provider.toUpperCase()} · ` : ''}{credential.kind.toUpperCase()} · {credential.username} · {credential.scope || text.anyHost}</span></div><div><button type="button" className="secondary" title={tips.editCredential} disabled={mutationLocked} onClick={() => setDraft(credential)}>{text.edit}</button><button type="button" className="danger" title={tips.removeCredential} disabled={mutationLocked} onClick={() => void deleteCredential(credential)}>{text.remove}</button></div></div>) : <p>{text.noCredentials}</p>}
                    </div>
                </div>
                <div className="vrepo-editor"><h3>{draft.id ? text.edit : text.addCredential}</h3><label>{text.credentialName}<input value={draft.name || ''} onChange={(e) => setDraft({ ...draft, name: e.target.value })} /></label><label>{text.type}<select value={draft.kind || 'git'} disabled={!!draft.id} onChange={(e) => setDraft({ ...draft, kind: e.target.value, provider: '', origin: '' })}><option value="git">Git</option><option value="svn">SVN</option></select></label>{(draft.kind || 'git') === 'git' ? <label>{text.provider}<select value={draft.provider || ''} onChange={(e) => setDraft({ ...draft, provider: e.target.value, origin: e.target.value === 'gitlab' ? (draft.origin || '') : '' })}><option value="">{text.providerAny}</option><option value="github">GitHub</option><option value="gitlab">GitLab</option></select></label> : null}{(draft.provider || '') === 'gitlab' ? <label>{text.providerOrigin}<input value={draft.origin || ''} placeholder={text.providerOriginHint} onChange={(e) => setDraft({ ...draft, origin: e.target.value })} /></label> : null}<label>{text.username}<input value={draft.username || ''} placeholder={draft.provider ? text.providerUsernameHint : ''} onChange={(e) => setDraft({ ...draft, username: e.target.value })} /></label><label>{text.password}<input type="password" autoComplete="new-password" value={draft.secret || ''} placeholder={draft.id ? text.passwordHint : ''} onChange={(e) => setDraft({ ...draft, secret: e.target.value })} /></label><label>{text.scope}<input value={draft.scope || ''} onChange={(e) => setDraft({ ...draft, scope: e.target.value })} /></label><button type="button" title={tips.save} onClick={() => void saveCredential()} disabled={busy}>{text.save}</button></div>
            </div>
        </VRepoDialog> : null}
        {operation ? <VRepoDialog title={operation.action === 'sync' ? text.syncWorkingCopiesTitle : operation.action.replace('_', ' & ')} titleId="vrepo-operation-title" className="vrepo-operation" closeLabel={text.close} closeDisabled={busy} onClose={closeOperation} footer={<>
			<button type="button" className="secondary" title={tips.cancel} disabled={busy} onClick={closeOperation}>{text.cancel}</button>
			{!operation.preview ? <button type="button" title={tips.previewOp} onClick={() => void loadOperationPreview()} disabled={(operation.action === 'commit' || operation.action === 'commit_push') && !operation.message.trim()}>{text.preview}</button> : <button type="button" className={operation.action === 'revert' ? 'danger' : ''} title={tips.executeOp} disabled={operation.preview.blocked || busy} onClick={() => void executeOperation()}>{busy ? text.loading : text.execute}</button>}
		</>}>
			{errorBanner}
            {operation.action === 'sync' ? <p className="vrepo-operation__hint">{text.syncWorkingCopiesHint}</p> : null}
            {(operation.action === 'commit' || operation.action === 'commit_push') ? <label>{text.commitMessage}<textarea value={operation.message} onChange={(e) => setOperation({ ...operation, message: e.target.value, preview: undefined })} /></label> : null}
            {operation.preview ? <>
                <p>{operation.preview.targets?.length || 0} {text.repositories} · {operation.preview.skipped_local || 0} {text.localSkipped}</p>
                <div className="vrepo-operation__targets">{(operation.preview.targets || []).map((target: any) => <div key={target.node_id}><strong>{target.name}</strong><span>{target.kind.toUpperCase()} · {target.changed ? text.changed : text.clean}{target.error ? ` · ${target.error}` : ''}</span></div>)}</div>
                {operation.action === 'revert' ? <p className="vrepo-operation__danger">{text.revertWarning}</p> : null}
            </> : null}
        </VRepoDialog> : null}
		{operationResult ? <section className="vrepo-operation-result" role="region" aria-live="polite" aria-atomic="false">
			<div className="vrepo-detail__title"><div><h2>{text.operation}: {operationResult.status}</h2><p>{operationResult.completed ?? 0} / {operationResult.target_count ?? 0} {text.repositories}</p>{operationRunning ? <p>{text.operationRunningHint}</p> : null}</div><div>{operationRunning ? <button type="button" className="danger" disabled={operationCancelPending} title={tips.cancel} onClick={() => void cancelOperation()}>{operationCancelPending ? text.loading : text.cancel}</button> : <button type="button" className="secondary" title={text.close} onClick={() => { operationResultRef.current = null; operationFullResultJobRef.current = ''; setOperationResult(null); setOperationCancelPending(false); }}>{text.close}</button>}</div></div>
			{!operationRunning && operationResult.completed > operationItems.length ? <button type="button" className="secondary" onClick={() => void loadTerminalOperationResult(operationResult.job_id)}>{tailText(lang, 'Load full results', '加载完整结果')}</button> : null}
			{visibleOperationItems.map((item: any) => <div key={item.node_id || item.name} className={item.status === 'failed' ? 'is-error' : ''}><strong>{item.name || text.operation}</strong><span>{item.status}{item.error_code ? ` · ${item.error_code}` : ''}{item.error ? ` · ${localizeVRepoError(item.error, isZh)}` : ''}</span></div>)}
			{operationItems.length > OPERATION_RESULT_PAGE_SIZE ? <nav aria-label={tailText(lang, 'Operation result pages', '操作结果分页')}>
				<button type="button" className="secondary" disabled={operationResultPageSafe <= 1} onClick={() => setOperationResultPage(Math.max(1, operationResultPageSafe - 1))}>{tailText(lang, 'Previous', '上一页')}</button>
				<span>{tailText(lang, `Page ${operationResultPageSafe} of ${operationResultPageCount}`, `第 ${operationResultPageSafe} / ${operationResultPageCount} 页`)}</span>
				<button type="button" className="secondary" disabled={operationResultPageSafe >= operationResultPageCount} onClick={() => setOperationResultPage(Math.min(operationResultPageCount, operationResultPageSafe + 1))}>{tailText(lang, 'Next', '下一页')}</button>
			</nav> : null}
			{operationResult.status !== 'cancelled' && !operationRunning && operationResult.items?.some((item: any) => item.status === 'failed' && item.node_id) ? <button type="button" onClick={() => { const retry = retryOperationForResult(operationResult); setRetryNodeIds(retry.failed.map((item: any) => item.node_id)); setOperation({ action: retry.action, message: operationResult.message || '' }); operationResultRef.current = null; operationFullResultJobRef.current = ''; setOperationResult(null); setOperationCancelPending(false); }} title={tips.retryFailed}>{text.retryFailed}</button> : null}
		</section> : null}
    </div>;
}
