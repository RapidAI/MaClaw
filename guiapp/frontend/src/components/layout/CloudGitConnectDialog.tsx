import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { localizeText } from '../../i18n';
import { BrowserOpenURL } from '../../../wailsjs/runtime';
import { noteCloudGitConnected, refreshCloudGit } from './cloudAgentAssistant';
import { GitRepoCreatePanel, GitPlatformCredentialView, GitRepoCreated } from './GitRepoCreatePanel';
import { noRepoScopeNote } from '../../utils/githubScopes';
import { openSettingsTab } from '../../utils/settingsNavigation';
import './CloudGitConnectDialog.css';

type Binding = (...args: unknown[]) => Promise<unknown>;

function appBinding(name: string): Binding | null {
    const bindings = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const fn = bindings?.[name];
    return typeof fn === 'function' ? fn as Binding : null;
}

type AccountView = {
    connected?: boolean;
    login?: string;
    name?: string;
    email?: string;
    origin?: string;
    repo_scope?: boolean;
    github_app_token?: boolean;
};

type RepoView = {
    name: string;
    description?: string;
    web_url?: string;
    default_branch?: string;
    updated_at?: string;
    private?: boolean;
};

type AccountState = 'loading' | 'ready' | 'missing' | 'error';

export type GitCommitPolicy = 'manual' | 'auto_draft_pr' | 'auto_pr';

export type GitConnectView = {
    connected?: boolean;
    service?: string;
    origin?: string;
    repo?: string;
    ref?: string;
    dir?: string;
    commit_policy?: GitCommitPolicy;
    token?: string;
};

export type GitWorkspaceSelection = {
    service: 'github' | 'gitlab';
    origin: string;
    repo: string;
    ref?: string;
    dir?: string;
    commitPolicy?: GitCommitPolicy;
    destDir?: string;
    authorName?: string;
    authorEmail?: string;
    source?: 'account' | 'credential';
    credentialId?: string;
};

type GitHubDeviceCode = {
    user_code?: string;
    verification_uri?: string;
    verification_uri_complete?: string;
};

const defaultOrigin = (service: string) => service === 'gitlab' ? 'https://gitlab.com' : 'https://github.com';

function IconGitHub() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" fill="currentColor" aria-hidden="true">
            <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
        </svg>
    );
}

function IconGitLab() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" fill="currentColor" aria-hidden="true">
            <path d="M15.65 9.21l-.88-2.71-1.75-5.38a.44.44 0 00-.84 0L10.43 6.5H5.57L3.82 1.12a.44.44 0 00-.84 0L1.23 6.5.35 9.21a.88.88 0 00.32.98L8 15.5l7.33-5.31a.88.88 0 00.32-.98z" />
        </svg>
    );
}

function IconSearch() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="M10.5 10.5L14 14" />
        </svg>
    );
}

function IconBranch() {
    return (
        <svg viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="4.5" cy="3.5" r="1.5" />
            <circle cx="11.5" cy="5.5" r="1.5" />
            <circle cx="4.5" cy="12.5" r="1.5" />
            <path d="M4.5 5v6M11.5 7c0 2.5-7 1.5-7 4" />
        </svg>
    );
}

function IconLock() {
    return (
        <svg viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <rect x="3.2" y="7" width="9.6" height="6.8" rx="1.5" />
            <path d="M5.4 7V5a2.6 2.6 0 015.2 0v2" />
        </svg>
    );
}

function IconGlobe() {
    return (
        <svg viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="8" cy="8" r="5.5" />
            <path d="M2.5 8h11M8 2.5c1.8 1.6 2.5 3.5 2.5 5.5S9.8 11.9 8 13.5M8 2.5C6.2 4.1 5.5 6 5.5 8S6.2 11.9 8 13.5" />
        </svg>
    );
}

function IconCheck() {
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M3.2 8.4l3 3 6.6-6.8" />
        </svg>
    );
}

function IconLink() {
    return (
        <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M6.8 9.2a3 3 0 004.24 0l2.12-2.12a3 3 0 00-4.24-4.24L7.8 3.96" />
            <path d="M9.2 6.8a3 3 0 00-4.24 0L2.84 8.92a3 3 0 004.24 4.24L8.2 12.04" />
        </svg>
    );
}

function IconClose() {
    return (
        <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" aria-hidden="true">
            <path d="M4 4l8 8M12 4l-8 8" />
        </svg>
    );
}

function IconChevron({ open }: { open: boolean }) {
    return (
        <svg
            viewBox="0 0 16 16"
            width="13"
            height="13"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            className={`cgc-chevron${open ? ' is-open' : ''}`}
        >
            <path d="M6 4l4 4-4 4" />
        </svg>
    );
}

function IconClear() {
    return (
        <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
            <path d="M4.5 4.5l7 7M11.5 4.5l-7 7" />
        </svg>
    );
}

function gitHubSite(origin: string): boolean {
    try {
        const host = new URL(origin).hostname.toLowerCase();
        return host === 'github.com' || host === 'www.github.com';
    } catch {
        return false;
    }
}

/** GitHub is always github.com. A GitLab origin on github.com is not usable. */
function originFor(service: string, origin: string): string {
    if (service !== 'gitlab') return 'https://github.com';
    const value = origin.trim().replace(/\/+$/, '');
    if (!value || gitHubSite(value)) return 'https://gitlab.com';
    return value;
}

function normalizeCommitPolicy(raw: unknown): GitCommitPolicy {
    const val = String(raw || '').trim().toLowerCase();
    if (val === 'manual' || val === 'auto_pr' || val === 'auto_draft_pr') return val;
    return 'auto_draft_pr';
}

function gitStateFromView(view?: GitConnectView) {
    const service = view?.connected && view.service === 'gitlab' ? 'gitlab' : 'github';
    const connected = !!view?.connected;
    return {
        service,
        origin: connected ? originFor(service, String(view?.origin || '')) : defaultOrigin(service),
        repo: connected ? String(view?.repo || '').trim() : '',
        ref: connected ? String(view?.ref || '').trim() : '',
        dir: connected ? String(view?.dir || '').trim() : '',
        commitPolicy: normalizeCommitPolicy(view?.commit_policy),
        authorName: '',
        authorEmail: '',
        token: '',
        source: 'account',
    };
}

function repoViews(raw: unknown): RepoView[] {
    if (!Array.isArray(raw)) return [];
    const out: RepoView[] = [];
    for (const item of raw) {
        if (!item || typeof item !== 'object') continue;
        const row = item as Record<string, unknown>;
        const name = typeof row.name === 'string' ? row.name.trim() : '';
        if (!name) continue;
        out.push({
            name,
            description: typeof row.description === 'string' ? row.description : '',
            web_url: typeof row.web_url === 'string' ? row.web_url : '',
            default_branch: typeof row.default_branch === 'string' ? row.default_branch : '',
            updated_at: typeof row.updated_at === 'string' ? row.updated_at : '',
            private: row.private === true,
        });
    }
    return out;
}

/**
 * Account-first cloud repository connect. The webview chooses only the
 * repository; the backend injects the settings-account token when it forwards
 * source="account" to maclawsrv. Manual token/origin remains available as the
 * escape hatch, but it is no longer the primary interface.
 */
export function CloudGitConnectDialog({
    lang,
    instanceId = '',
    projectPath = '',
    initialView,
    mode = 'bind',
    selectPlace = 'local',
    initialDestDir = '',
    onBrowseDestDir,
    onSelect,
    onClose,
    onConnected,
}: {
    lang: string;
    instanceId?: string;
    projectPath?: string;
    initialView?: GitConnectView;
    mode?: 'bind' | 'select';
    selectPlace?: 'local' | 'cloud';
    initialDestDir?: string;
    onBrowseDestDir?: () => void | Promise<string | null | undefined>;
    onSelect?: (selection: GitWorkspaceSelection) => void;
    onClose: () => void;
    onConnected?: (repo: string, view?: GitConnectView) => void;
}) {
    const seeded = gitStateFromView(initialView);
    const [git, setGit] = useState(seeded);
    const isSelect = mode === 'select';
    const isSelectLocal = isSelect && selectPlace === 'local';
    const [destDir, setDestDir] = useState(initialDestDir);
    const [loginOpen, setLoginOpen] = useState(false);
    const [ghDevice, setGhDevice] = useState<GitHubDeviceCode | null>(null);
    const [ghLoginBusy, setGhLoginBusy] = useState(false);
    const [ghCodeCopied, setGhCodeCopied] = useState(false);
    const [glSelfHosted, setGlSelfHosted] = useState(false);
    const [glOrigin, setGlOrigin] = useState('https://gitlab.com');
    const [glToken, setGlToken] = useState('');
    const [glLoginBusy, setGlLoginBusy] = useState(false);
    const [loginError, setLoginError] = useState('');
    const ghPendingRef = useRef(false);
    useEffect(() => {
        ghPendingRef.current = ghDevice != null;
    }, [ghDevice]);
    useEffect(() => () => {
        if (ghPendingRef.current) {
            const cancel = appBinding('CancelGitHubOAuth');
            if (cancel) void cancel();
        }
    }, []);
    // A saved task origin must survive the settings-account load, which would
    // otherwise replace a self-hosted GitLab root with github.com or gitlab.com.
    const pinnedOrigin = useRef(initialView?.connected ? seeded.origin : '');
    const [account, setAccount] = useState<AccountView | null>(null);
    const [accountState, setAccountState] = useState<AccountState>('loading');
    const [accountMessage, setAccountMessage] = useState('');
    const [repos, setRepos] = useState<RepoView[]>([]);
    const [repoQuery, setRepoQuery] = useState(seeded.repo);
    const [repoListOpen, setRepoListOpen] = useState(true);
    const [repoSelectionLocked, setRepoSelectionLocked] = useState(!!seeded.repo);
    const [activeRepoIndex, setActiveRepoIndex] = useState(-1);
    const repoListboxId = useId();
    const repoListRef = useRef<HTMLDivElement | null>(null);
    const [reposBusy, setReposBusy] = useState(false);
    const [repoReloadNonce, setRepoReloadNonce] = useState(0);
    const [repoLoadError, setRepoLoadError] = useState('');
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const [creating, setCreating] = useState(false);
    const busyRef = useRef(false);
    const creatingRef = useRef(false);
    const operationBusy = busy || creating;
    const [advancedOpen, setAdvancedOpen] = useState(false);
    const [bound, setBound] = useState<{ service: string; repo: string; dir: string } | null>(null);
    // Create-new mode: the repository is created on the provider with a
    // picked credential and then bound through the normal connect path.
    // createCreds is the permission probe — creation is offered only when at
    // least one usable credential exists (account with repo scope, or a
    // provider-tagged virtual-repository credential).
    const [repoMode, setRepoMode] = useState<'pick' | 'create'>('pick');
    const [createCreds, setCreateCreds] = useState<GitPlatformCredentialView[]>([]);
    const [createCredsBusy, setCreateCredsBusy] = useState(true);
    const [createCredsError, setCreateCredsError] = useState('');
    // Create+bind failure memory: the repository exists on the provider but
    // the bind failed, so the pick list prefills it and the connect keeps
    // the credential reference (source=credential) it was created with.
    // Cleared when that filled path is replaced, or when the user switches
    // service or edits the token or server. Choosing the same row again is
    // not a new repository.
    const [retryCredential, setRetryCredential] = useState<{ service: string; repo: string; credentialId: string; origin: string } | null>(null);
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const loadGeneration = useRef(0);
    const operationGeneration = useRef(0);
    const gitEditGeneration = useRef(0);
    // A subdirectory is not a different repository. Typing it must not cancel
    // the GitLab account probe or the in-flight binding read. dirTouched only
    // keeps that typed value when the read arrives later.
    const dirTouched = useRef(false);
    const repoCache = useRef<Partial<Record<string, RepoView[]>>>({});
    const autoAuthor = useRef({ name: '', email: '' });

    const text = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    const isGitLab = git.service === 'gitlab';
    const provider = isGitLab ? 'GitLab' : 'GitHub';
    const isTask = !isSelect && !!projectPath.trim();
    const showDirField = isTask || isSelectLocal;
    const targetID = isSelect ? '' : (isTask ? projectPath.trim() : instanceId.trim());
    const targetIDRef = useRef(targetID);
    targetIDRef.current = targetID;

    // Esc closes like the other panel dialogs; opening focuses the repository
    // field. onClose is an inline lambda, so it goes through a ref and the
    // effect runs once — otherwise every parent re-render would steal focus.
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const dismissDialog = () => {
        operationGeneration.current += 1;
        onCloseRef.current();
    };
    const closeDialog = () => {
        if (busyRef.current || creatingRef.current) return;
        dismissDialog();
    };
    const handleCreatingChange = useCallback((value: boolean) => {
        creatingRef.current = value;
        setCreating(value);
    }, []);
    const previousRepoMode = useRef(repoMode);
    const restoreRepoFocus = useRef(false);
    useEffect(() => {
        if (previousRepoMode.current === 'create' && repoMode === 'pick') {
            restoreRepoFocus.current = true;
        }
        previousRepoMode.current = repoMode;
        if (restoreRepoFocus.current && !operationBusy) {
            dialogRef.current?.querySelector<HTMLInputElement>('.cgc-repo-input')?.focus();
            restoreRepoFocus.current = false;
        }
    }, [repoMode, operationBusy]);
    // Live service mirror for one-shot async paths (the mount probe) whose
    // first-render closure would otherwise see a stale git.service.
    const serviceRef = useRef(git.service);
    serviceRef.current = git.service;
    const repoRef = useRef(git.repo);
    repoRef.current = git.repo;
    // The binding read's closure captures the mode from the render that
    // started it. Create vs pick can change while that read is in flight.
    const repoModeRef = useRef(repoMode);
    repoModeRef.current = repoMode;
    // A binding read that arrives while the create form is open must not
    // retarget that form. It is applied once the user comes back to picking
    // a repository, unless they edited the connection in the meantime.
    const deferredBinding = useRef<{
        service: string;
        origin: string;
        repo: string;
        ref: string;
        dir: string;
        edits: number;
    } | null>(null);
    useEffect(() => {
        const invoker = document.activeElement as HTMLElement | null;
        const onKey = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                event.preventDefault();
                closeDialog();
                return;
            }
            if (event.key !== 'Tab') return;
            const focusable = Array.from(dialogRef.current?.querySelectorAll<HTMLElement>(
                'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
            ) || []).filter((element) => element.getClientRects().length > 0);
            if (focusable.length === 0) return;
            const first = focusable[0];
            const last = focusable[focusable.length - 1];
            if (event.shiftKey && document.activeElement === first) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
                event.preventDefault();
                first.focus();
            }
        };
        const onPointerDown = (event: MouseEvent) => {
            if (!(event.target as HTMLElement | null)?.closest('.cgc-repo-section')) setRepoListOpen(false);
        };
        window.addEventListener('keydown', onKey);
        document.addEventListener('mousedown', onPointerDown);
        dialogRef.current?.querySelector<HTMLInputElement>('.cgc-repo-input')?.focus();
        return () => {
            window.removeEventListener('keydown', onKey);
            document.removeEventListener('mousedown', onPointerDown);
            invoker?.focus?.();
        };
    }, []);
    const resetTarget = useRef('');
    useEffect(() => {
        operationGeneration.current += 1;
        // The first target keeps a prefilled binding. A later target change
        // drops the previous repository, branch, and subdirectory.
        if (resetTarget.current === '' || resetTarget.current === targetID) {
            resetTarget.current = targetID;
            return () => { operationGeneration.current += 1; };
        }
        resetTarget.current = targetID;
        dirTouched.current = false;
        deferredBinding.current = null;
        setBound(null);
        busyRef.current = false;
        creatingRef.current = false;
        setBusy(false);
        setCreating(false);
        setError('');
        setRepoMode('pick');
        setRepoQuery('');
        setRepoListOpen(true);
        setRepoSelectionLocked(false);
        setRetryCredential(null);
        pinnedOrigin.current = '';
        setGit((prev) => ({ ...prev, repo: '', ref: '', dir: '', token: '' }));
        return () => { operationGeneration.current += 1; };
    }, [targetID]);

    // Load the already-connected settings account and its repositories. The
    // local account read never blocks the dialog; only repository discovery is
    // a network operation. A service switch cancels the previous generation.
    useEffect(() => {
        const service = git.service;
        const gitlab = service === 'gitlab';
        const generation = ++loadGeneration.current;
        const operation = operationGeneration.current;
        let cancelled = false;
        const current = () => !cancelled && generation === loadGeneration.current && operation === operationGeneration.current;
        const accountBinding = appBinding(gitlab ? 'CloudAgentGitLabAccount' : 'CloudAgentGitHubAccount');
        const reposBinding = appBinding('CloudAgentGitRepositories');

        setAccount(null);
        setAccountState('loading');
        setAccountMessage('');
        setRepoLoadError('');
        // Reloading an account is not a new connection choice. Forcing pick
        // mode here closes a create form when the GitLab probe (or a failed
        // create) changes service. Clearing the retry credential here drops
        // the reference submitCreate just stored for that same service change,
        // and a repository-list reload would drop it too. switchService,
        // editing the path, and editing the token or server already clear it.
        const cachedRepos = repoCache.current[service];
        setRepos(cachedRepos || []);
        setReposBusy(false);
        setCreateCredsError('');
        setCreateCredsBusy(true);

        // The create-repo permission probe runs regardless of the settings
        // account's state: provider-tagged virtual-repository credentials
        // keep creation available even when the account itself cannot list
        // repositories.
        void (async () => {
            const credsBinding = appBinding('GitPlatformCreateCredentials');
            if (!credsBinding) {
                if (current()) setCreateCredsBusy(false);
                return;
            }
            try {
                const rows = await credsBinding(service) as GitPlatformCredentialView[];
                if (current()) setCreateCreds(Array.isArray(rows) ? rows.filter((row) => row && typeof row.kind === 'string') : []);
            } catch (err) {
                // A failed permission probe must not silently swallow the
                // create affordance: the toggle disappears either way, but
                // the user deserves to know it was a local read failure, not
                // "you have no credentials".
                if (current()) {
                    setCreateCreds([]);
                    setCreateCredsError(err instanceof Error ? err.message : String(err));
                }
            } finally {
                if (current()) setCreateCredsBusy(false);
            }
        })();

        void (async () => {
            let view: AccountView | null = null;
            let accountError = '';
            if (accountBinding) {
                try {
                    view = await accountBinding() as AccountView;
                } catch (err) {
                    accountError = err instanceof Error ? err.message : String(err);
                }
            }
            if (!current()) return;

            if (!view?.connected) {
                setAccountState('missing');
                setAccountMessage(accountError || (gitlab
                    ? text('Connect GitLab in Settings → GitHub & GitLab first, or use advanced manual connection.', '请先在 设置 → GitHub & GitLab 中连接 GitLab；也可以展开高级选项手动连接。', '請先在 設定 → GitHub & GitLab 中連接 GitLab；也可以展開進階選項手動連接。')
                    : text('Connect GitHub in Settings → GitHub & GitLab first, or use advanced manual connection.', '请先在 设置 → GitHub & GitLab 中登录 GitHub；也可以展开高级选项手动连接。', '請先在 設定 → GitHub & GitLab 中登入 GitHub；也可以展開進階選項手動連接。')));
                setGit((prev) => prev.service === service && prev.source === 'account' ? { ...prev, source: '' } : prev);
                return;
            }

            setAccount(view);
            if (!view.repo_scope) {
                setAccountState('error');
                setAccountMessage(noRepoScopeNote(lang, gitlab, view.github_app_token));
                setGit((prev) => prev.service === service && prev.source === 'account' ? { ...prev, source: '' } : prev);
                return;
            }

            setAccountState('ready');
            const accountAuthorName = String(view.name || view.login || '');
            const accountAuthorEmail = String(view.email || '');
            if (!accountAuthorName || !accountAuthorEmail) setAdvancedOpen(true);
            setGit((prev) => {
                if (prev.service !== service) return prev;
                const useAccount = prev.source === 'account';
                return {
                    ...prev,
                    origin: useAccount && !pinnedOrigin.current
                        ? (gitlab ? originFor('gitlab', String(view?.origin || '')) : 'https://github.com')
                        : prev.origin,
                    authorName: !prev.authorName || prev.authorName === autoAuthor.current.name ? accountAuthorName : prev.authorName,
                    authorEmail: !prev.authorEmail || prev.authorEmail === autoAuthor.current.email ? accountAuthorEmail : prev.authorEmail,
                    token: useAccount ? '' : prev.token,
                    source: useAccount ? 'account' : '',
                };
            });
            autoAuthor.current = { name: accountAuthorName, email: accountAuthorEmail };

            if (!reposBinding || cachedRepos) return;
            setReposBusy(true);
            try {
                const rows = repoViews(await reposBinding(service));
                if (!current()) return;
                repoCache.current[service] = rows;
                setRepos(rows);
            } catch (err) {
                if (!current()) return;
                setRepoLoadError(err instanceof Error ? err.message : String(err));
            } finally {
                if (current()) setReposBusy(false);
            }
        })();

        return () => {
            cancelled = true;
        };
    }, [git.service, repoReloadNonce]);

    const filteredRepos = useMemo(() => {
        if (repoSelectionLocked) return repos;
        const query = repoQuery.trim().toLowerCase();
        if (!query) return repos;
        return repos.filter((repo) => (
            repo.name.toLowerCase().includes(query)
            || (repo.description || '').toLowerCase().includes(query)
        ));
    }, [repos, repoQuery, repoSelectionLocked]);

    useEffect(() => {
        setActiveRepoIndex(-1);
    }, [repoQuery, git.service, repoSelectionLocked]);

    useEffect(() => {
        if (activeRepoIndex < 0 || !repoListOpen) return;
        const el = repoListRef.current?.querySelector<HTMLElement>(`[data-repo-index="${activeRepoIndex}"]`);
        el?.scrollIntoView?.({ block: 'nearest' });
    }, [activeRepoIndex, repoListOpen]);

    const fail = (err: unknown) => {
        setError(err instanceof Error ? err.message : String(err));
    };

    const switchService = (service: string) => {
        if (service === git.service) return;
        if (ghPendingRef.current) {
            const cancel = appBinding('CancelGitHubOAuth');
            if (cancel) void cancel();
            ghPendingRef.current = false;
            setGhDevice(null);
            setGhLoginBusy(false);
        }
        setLoginError('');
        setLoginOpen(false);
        gitEditGeneration.current += 1;
        deferredBinding.current = null;
        setError('');
        setRetryCredential(null);
        setRepoQuery('');
        setRepoListOpen(true);
        setRepoSelectionLocked(false);
        pinnedOrigin.current = '';
        setGit((prev) => ({
            ...prev,
            service,
            origin: defaultOrigin(service),
            repo: '',
            ref: '',
            token: '',
            source: 'account',
        }));
    };

    // Deep-link into Settings → GitHub & GitLab and let the user sign in
    // there; the dialog closes so reopening starts a fresh account read.
    // Inline sign-in keeps the user inside the dialog so opening Settings
    // never abandons an in-progress new-task draft.
    const startInlineGitHubLogin = () => {
        const start = appBinding('StartGitHubOAuth');
        const wait = appBinding('WaitGitHubOAuth');
        if (!start || !wait) {
            goToSettings();
            return;
        }
        setGhLoginBusy(true);
        setLoginError('');
        setGhCodeCopied(false);
        void (async () => {
            try {
                const info = await start() as GitHubDeviceCode;
                setGhDevice(info || {});
                await wait();
                setGhDevice(null);
                setLoginOpen(false);
                delete repoCache.current.github;
                setRepoReloadNonce((n) => n + 1);
            } catch (err) {
                const message = err instanceof Error ? err.message : String(err || '');
                if (!/取消|cancel/i.test(message)) {
                    setLoginError(message || text('GitHub login failed', 'GitHub 登录失败', 'GitHub 登入失敗'));
                }
                setGhDevice(null);
            } finally {
                setGhLoginBusy(false);
            }
        })();
    };

    const cancelInlineGitHubLogin = () => {
        const cancel = appBinding('CancelGitHubOAuth');
        if (cancel) void cancel();
        setGhDevice(null);
        setGhLoginBusy(false);
    };

    const copyInlineDeviceCode = async () => {
        if (!ghDevice?.user_code) return;
        try {
            await navigator.clipboard.writeText(ghDevice.user_code);
            setGhCodeCopied(true);
        } catch {
            // Clipboard may be blocked; code stays visible for manual copy.
        }
    };

    const openInlineGitLabTokenPage = () => {
        const openPage = appBinding('OpenGitLabTokenPage');
        if (!openPage) {
            goToSettings();
            return;
        }
        setLoginError('');
        void openPage(glOrigin).catch((err) => {
            setLoginError(err instanceof Error ? err.message : String(err || text('Could not open the token page', '无法打开令牌页面', '無法開啟權杖頁面')));
        });
    };

    const connectInlineGitLab = async () => {
        const connect = appBinding('ConnectGitLab');
        if (!connect) {
            goToSettings();
            return;
        }
        setGlLoginBusy(true);
        setLoginError('');
        try {
            const status = await connect(glOrigin, glToken) as AccountView;
            setGlToken('');
            setLoginOpen(false);
            const resolvedOrigin = originFor('gitlab', String(status?.origin || glOrigin));
            setGit((prev) => prev.service === 'gitlab' ? { ...prev, origin: resolvedOrigin, source: 'account' } : prev);
            delete repoCache.current.gitlab;
            setRepoReloadNonce((n) => n + 1);
        } catch (err) {
            setLoginError(err instanceof Error ? err.message : String(err || text('GitLab connect failed', 'GitLab 连接失败', 'GitLab 連接失敗')));
        } finally {
            setGlLoginBusy(false);
        }
    };

    const goToSettings = () => {
        openSettingsTab('github');
        closeDialog();
    };

    const updatedLabel = (at: string): string => {
        const time = Date.parse(at);
        if (!Number.isFinite(time)) return '';
        const seconds = Math.max(0, Math.round((Date.now() - time) / 1000));
        if (seconds < 60) return text('Updated just now', '刚刚更新', '剛剛更新');
        const minutes = Math.round(seconds / 60);
        if (minutes < 60) return text(`Updated ${minutes} minutes ago`, `${minutes} 分钟前更新`, `${minutes} 分鐘前更新`);
        const hours = Math.round(minutes / 60);
        if (hours < 24) return text(`Updated ${hours} hours ago`, `${hours} 小时前更新`, `${hours} 小時前更新`);
        const days = Math.round(hours / 24);
        if (days < 30) return text(`Updated ${days} days ago`, `${days} 天前更新`, `${days} 天前更新`);
        const months = Math.round(days / 30);
        if (months < 12) return text(`Updated ${months} months ago`, `${months} 个月前更新`, `${months} 個月前更新`);
        const years = Math.round(months / 12);
        return text(`Updated ${years} years ago`, `${years} 年前更新`, `${years} 年前更新`);
    };

    // One-time probe: the dialog defaults to GitHub, but when only GitLab is
    // signed in, opening on GitHub would first show "no connected account".
    // Switch to the usable service before the user reads anything; both reads
    // are local credential-store lookups, and the service effect's generation
    // guard cancels the superseded GitHub load. The probe waits for the
    // binding read. switchService counts as an edit, so running it first would
    // drop a saved GitLab repository that the read is about to place.
    const initialServiceProbed = useRef(false);
    const [bindingReadyFor, setBindingReadyFor] = useState('');
    useEffect(() => {
        if (initialServiceProbed.current || bindingReadyFor !== targetID) return;
        initialServiceProbed.current = true;
        const operation = operationGeneration.current;
        const edits = gitEditGeneration.current;
        const usable = (view: AccountView | null) => !!view?.connected && view.repo_scope !== false;
        void (async () => {
            const readAccount = async (gitlab: boolean): Promise<AccountView | null> => {
                const binding = appBinding(gitlab ? 'CloudAgentGitLabAccount' : 'CloudAgentGitHubAccount');
                if (!binding) return null;
                try {
                    return await binding() as AccountView;
                } catch {
                    return null;
                }
            };
            const [github, gitlab] = await Promise.all([readAccount(false), readAccount(true)]);
            // Only switch while the user is still on the untouched default —
            // a manual service switch wins, and so does any typed repository
            // path: switching would wipe their input along with the service.
            if (operation !== operationGeneration.current || edits !== gitEditGeneration.current) return;
            // A saved repository waiting out the create form is not an empty
            // choice. Switching here would count as an edit and drop it.
            if (serviceRef.current === 'github' && !repoRef.current.trim() && !deferredBinding.current && usable(gitlab) && !usable(github)) switchService('gitlab');
        })();
    }, [targetID, bindingReadyFor]);

    // Place a saved repository onto the pick form. A GitLab binding switches
    // the toggle and fills that path; the path is never left on the GitHub field.
    const placeSavedBinding = (saved: { service: string; origin: string; repo: string; ref: string; dir: string }) => {
        if (saved.service !== 'github' && saved.service !== 'gitlab') return;
        const origin = originFor(saved.service, saved.origin);
        pinnedOrigin.current = origin;
        setGit((prev) => ({
            ...prev,
            service: saved.service,
            origin,
            repo: saved.repo,
            ref: saved.ref,
            // Keep a subdirectory the user already typed, including a
            // deliberate clear. Cloud connects ignore the directory.
            dir: isTask ? (dirTouched.current ? prev.dir : saved.dir) : prev.dir,
            // The other platform's missing account clears source. This
            // binding's platform has its own account. A manual token already
            // typed stays the identity instead.
            source: prev.token.trim() ? prev.source : 'account',
        }));
        setRepoQuery(saved.repo);
        setRepoSelectionLocked(true);
    };

    // Surface the saved repository instead of letting a second connect die on
    // "already has a repository". Reconnecting that same repository refreshes
    // its authorization.
    useEffect(() => {
        if (!targetID) return;
        let cancelled = false;
        const operation = operationGeneration.current;
        const edits = gitEditGeneration.current;
        void (async () => {
            const get = appBinding(isTask ? 'GetTaskGit' : 'GetCloudAgentGit');
            if (!get) {
                if (!cancelled) setBindingReadyFor(targetID);
                return;
            }
            try {
                const view = await get(targetID) as GitConnectView;
                if (cancelled || operation !== operationGeneration.current || targetIDRef.current !== targetID || edits !== gitEditGeneration.current || !view?.connected) return;
                const repo = String(view.repo || '').trim();
                const service = String(view.service || '').trim().toLowerCase();
                if (!repo) return;
                const dir = String(view.dir || '').trim();
                setBound({ service, repo, dir });
                // An open create form already chose a platform and a name.
                // Applying this read would retarget that form (and, through
                // the service change, reload its credentials). The note above
                // still records the saved binding.
                const saved = {
                    service,
                    origin: String(view.origin || ''),
                    repo,
                    ref: String(view.ref || '').trim(),
                    dir,
                    edits,
                };
                if (repoModeRef.current === 'create') {
                    deferredBinding.current = saved;
                    return;
                }
                deferredBinding.current = null;
                placeSavedBinding(saved);
            } catch {
                // A failed prefill keeps the plain connect flow unchanged.
            } finally {
                if (!cancelled) setBindingReadyFor(targetID);
            }
        })();
        return () => {
            cancelled = true;
        };
    }, [isTask, targetID]);

    // The create form stays on the platform the user is typing for. Coming
    // back to the repository list is what shows the saved binding.
    useEffect(() => {
        if (repoMode !== 'pick') return;
        const saved = deferredBinding.current;
        if (!saved) return;
        deferredBinding.current = null;
        if (saved.edits !== gitEditGeneration.current) return;
        placeSavedBinding(saved);
    }, [repoMode]);

    // A folder typed before any repository is chosen belongs to the repository
    // that arrives next (including the GitLab account the probe switches to).
    // Only replacing one filled path with another drops that folder and branch.
    const repositoryReplaced = (previous: string, next: string) => {
        const from = previous.trim();
        return from !== '' && from !== next.trim();
    };

    const updateRepo = (value: string) => {
        // A connect failure refers to the previous input; editing starts fresh.
        const previous = repoRef.current;
        const changed = previous !== value;
        const replaced = repositoryReplaced(previous, value);
        if (changed) gitEditGeneration.current += 1;
        if (replaced) dirTouched.current = true;
        setError('');
        // The retry credential belongs to the repository that was just
        // created. Replacing that path drops it; a no-op edit must not.
        if (replaced) setRetryCredential(null);
        setRepoQuery(value);
        setRepoListOpen(true);
        setRepoSelectionLocked(false);
        setGit((prev) => (changed ? {
            ...prev,
            repo: value,
            ref: replaced ? '' : prev.ref,
            dir: replaced ? '' : prev.dir,
        } : prev));
    };

    const selectRepo = (repo: RepoView) => {
        const previous = repoRef.current;
        const changed = previous !== repo.name;
        const replaced = repositoryReplaced(previous, repo.name);
        if (changed) gitEditGeneration.current += 1;
        if (replaced) dirTouched.current = true;
        setError('');
        if (replaced) setRetryCredential(null);
        setRepoQuery(repo.name);
        setRepoListOpen(false);
        setRepoSelectionLocked(true);
        setActiveRepoIndex(-1);
        setGit((prev) => (changed ? {
            ...prev,
            repo: repo.name,
            ref: replaced ? '' : prev.ref,
            dir: replaced ? '' : prev.dir,
        } : prev));
    };

    const accountReady = git.source === 'account' && accountState === 'ready';
    const authorReady = !!git.authorName.trim() && !!git.authorEmail.trim();
    const manualReady = !!git.token.trim() && authorReady;
    const retryReady = !!retryCredential && retryCredential.service === git.service && retryCredential.repo === git.repo.trim() && retryCredential.credentialId !== '';
    // The target id gates here (not inside submit) so a missing task/instance
    // disables the button instead of clicking through to a silent no-op.
    const canSubmit = isSelect
        ? (repoMode === 'pick' && !operationBusy && !!git.repo.trim())
        : (repoMode === 'pick' && !operationBusy && !!targetID && !!git.repo.trim() && (isTask
            ? (accountReady || !git.source || manualReady || retryReady)
            : ((accountReady && authorReady) || manualReady || retryReady)));
    const selectedRepo = repos.find((repo) => repo.name === git.repo.trim());

    const submit = async () => {
        if (isSelect) {
            if (!canSubmit) return;
            const service = git.service === 'gitlab' ? 'gitlab' : 'github';
            onSelect?.({
                service,
                origin: originFor(service, git.origin),
                repo: git.repo.trim(),
                ...(git.ref.trim() ? { ref: git.ref.trim() } : {}),
                ...(isSelectLocal && git.dir.trim() ? { dir: git.dir.trim() } : {}),
                ...(isSelectLocal ? { commitPolicy: git.commitPolicy } : {}),
                ...(isSelectLocal && destDir.trim() ? { destDir: destDir.trim() } : {}),
                ...(git.authorName.trim() ? { authorName: git.authorName.trim() } : {}),
                ...(git.authorEmail.trim() ? { authorEmail: git.authorEmail.trim() } : {}),
            });
            dismissDialog();
            return;
        }
        const connect = appBinding(isTask ? 'ConnectTaskGit' : 'ConnectCloudAgentGit');
        if (!connect || !targetID || !canSubmit) return;
        // canSubmit is pick-mode-only, so a form submit while the create panel
        // is up — e.g. Enter with the panel's name not yet ready — can never
        // connect the repo prefilled by an earlier failed create.
        // A prefilled repository created moments ago reconnects with the
        // credential reference it was created with — the settings account
        // may not have access (or may not be connected at all). A retry on
        // the settings-account path (empty credential id) falls through to
        // the normal account connect.
        const retry = retryCredential && retryCredential.service === git.service && retryCredential.repo === git.repo.trim() && retryCredential.credentialId !== '' ? retryCredential : null;
        const operation = operationGeneration.current;
        const requestTargetID = targetID;
        busyRef.current = true;
        setBusy(true);
        setError('');
        try {
            const view = await connect(requestTargetID, {
                service: git.service,
                origin: originFor(git.service, (retry?.origin || git.origin).trim()),
                repo: git.repo.trim(),
                ref: git.ref.trim() || undefined,
                ...(isTask ? { dir: git.dir.trim() || undefined, commit_policy: git.commitPolicy } : {}),
                author_name: git.authorName.trim(),
                author_email: git.authorEmail.trim(),
                // A credential retry is the identity that created the
                // repository. A manual token typed earlier is a different
                // credential; sending both is rejected.
                token: retry ? '' : git.token,
                source: retry ? 'credential' : (git.source || undefined),
                credential_id: retry?.credentialId || undefined,
            }) as GitConnectView;
            if (operation !== operationGeneration.current || targetIDRef.current !== requestTargetID) return;
            if (view && view.token) {
                setError(text('The token came back', '令牌被返回了', '權杖被返回了'));
                return;
            }
            onConnected?.(String(view?.repo || git.repo.trim()).trim(), view);
            if (!isTask) {
                // Flip the open cloud task's header repo chip immediately, then
                // let the re-read reconcile service/origin and reload the history.
                noteCloudGitConnected(instanceId, {
                    repo: String(view?.repo || git.repo.trim()).trim(),
                    service: String(view?.service || git.service || '').trim(),
                    origin: String(view?.origin || (retry?.origin || git.origin) || '').trim(),
                });
                void refreshCloudGit(instanceId);
            }
            busyRef.current = false;
            dismissDialog();
        } catch (err) {
            if (operation !== operationGeneration.current || targetIDRef.current !== requestTargetID) return;
            fail(err);
        } finally {
            busyRef.current = false;
            if (operation === operationGeneration.current && targetIDRef.current === requestTargetID) setBusy(false);
        }
    };

    // submitCreate binds a freshly created repository. The create step already
    // ran in the panel (it owns credential/namespace/name); the backend
    // injects the picked credential's token (source="credential") or the
    // settings account's (source="account"). A bind failure leaves the
    // repository created on the provider: the dialog switches to the pick
    // list with the repository prefilled and the credential reference kept
    // (retryCredential) so 连接 retries the bind without recreating anything.
    const submitCreate = async (created: GitRepoCreated) => {
        const createdService = created.service === 'gitlab' ? 'gitlab' : (created.service === 'github' ? 'github' : '');
        if (!createdService) return;
        const origin = createdService === 'gitlab'
            ? originFor('gitlab', created.origin || git.origin)
            : 'https://github.com';
        if (isSelect) {
            const credentialBind = !!created.credentialId;
            onSelect?.({
                service: createdService,
                origin,
                repo: created.fullName,
                ...(isSelectLocal && git.dir.trim() ? { dir: git.dir.trim() } : {}),
                ...(isSelectLocal ? { commitPolicy: git.commitPolicy } : {}),
                ...(isSelectLocal && destDir.trim() ? { destDir: destDir.trim() } : {}),
                ...(git.authorName.trim() ? { authorName: git.authorName.trim() } : {}),
                ...(git.authorEmail.trim() ? { authorEmail: git.authorEmail.trim() } : {}),
                source: credentialBind ? 'credential' : 'account',
                ...(credentialBind ? { credentialId: created.credentialId } : {}),
            });
            dismissDialog();
            return;
        }
        const connect = appBinding(isTask ? 'ConnectTaskGit' : 'ConnectCloudAgentGit');
        // Bind the platform that actually created the repository. A drifted
        // dialog toggle must not drop the bind or record it as the other one.
        if (!connect || !targetID) return;
        // The repository now exists. A binding read that started before this
        // create still believes the form is untouched and would put the
        // previously saved repository back over the one just created.
        gitEditGeneration.current += 1;
        // The create panel already picked the identity: a stored credential,
        // or the settings account when that id is empty. The manual token
        // field is hidden in this mode, so a token typed beforehand must not
        // ride along — the backend rejects a credential and a token together.
        const credentialBind = !!created.credentialId;
        const operation = operationGeneration.current;
        const requestTargetID = targetID;
        busyRef.current = true;
        setBusy(true);
        setError('');
        try {
            const view = await connect(requestTargetID, {
                service: createdService,
                origin,
                repo: created.fullName,
                ...(isTask ? { dir: git.dir.trim() || undefined, commit_policy: git.commitPolicy } : {}),
                author_name: git.authorName.trim(),
                author_email: git.authorEmail.trim(),
                token: '',
                source: credentialBind ? 'credential' : 'account',
                credential_id: credentialBind ? created.credentialId : undefined,
            }) as GitConnectView;
            if (operation !== operationGeneration.current || targetIDRef.current !== requestTargetID) return;
            if (view && view.token) {
                setError(text('The token came back', '令牌被返回了', '權杖被返回了'));
                return;
            }
            onConnected?.(String(view?.repo || created.fullName).trim(), view);
            if (!isTask) {
                noteCloudGitConnected(instanceId, {
                    repo: String(view?.repo || created.fullName).trim(),
                    service: String(view?.service || created.service || '').trim(),
                    origin: String(view?.origin || created.origin || '').trim(),
                });
                void refreshCloudGit(instanceId);
            }
            busyRef.current = false;
            dismissDialog();
        } catch (err) {
            if (operation !== operationGeneration.current || targetIDRef.current !== requestTargetID) return;
            fail(err);
            setRepoMode('pick');
            setRetryCredential({ service: createdService, repo: created.fullName, credentialId: created.credentialId, origin });
            pinnedOrigin.current = origin;
            setGit((prev) => ({
                ...prev,
                service: createdService,
                origin,
                repo: created.fullName,
                ref: '',
                token: '',
                // The repository was created by the settings account. The
                // next connect has to use that account, not the hidden token.
                source: credentialBind ? prev.source : 'account',
            }));
            setRepoQuery(created.fullName);
            setRepoSelectionLocked(true);
        } finally {
            busyRef.current = false;
            if (operation === operationGeneration.current && targetIDRef.current === requestTargetID) setBusy(false);
        }
    };

    const manualField = (label: string, key: 'origin' | 'authorName' | 'authorEmail' | 'token', type = 'text', placeholder = '') => (
        <label className="cgc-manual-field">
            <span>{label}</span>
            <input
                aria-label={label}
                type={type}
                value={git[key]}
                placeholder={placeholder}
                disabled={operationBusy}
                onChange={(event) => {
                    if (key === 'origin' || key === 'token') {
                        gitEditGeneration.current += 1;
                        setRetryCredential(null);
                    }
                    if (key === 'origin') pinnedOrigin.current = event.target.value.trim();
                    setGit((prev) => ({
                        ...prev,
                        [key]: event.target.value,
                        ...(key === 'origin' ? { source: '' } : {}),
                        ...(key === 'token' ? { source: event.target.value ? '' : (accountState === 'ready' ? 'account' : '') } : {}),
                    }));
                }}
            />
        </label>
    );

    return (
        <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="cloud-git-connect-title"
            data-testid="cloud-git-connect"
            className="cgc-overlay"
            onMouseDown={(event) => { if (event.target === event.currentTarget) closeDialog(); }}
        >
            <div ref={dialogRef} className="cgc-dialog">
                <header className="cgc-header">
                    <div className="cgc-title-block">
                        <h2 id="cloud-git-connect-title">{isSelect
                            ? text('Import from GitHub / GitLab', '从 GitHub / GitLab 导入', '從 GitHub / GitLab 匯入')
                            : text('Connect repository', '连接代码库', '連接代碼庫')}</h2>
                        <p>{isSelect
                            ? (isSelectLocal
                                ? text('Pick a repository. It will be checked out locally when you create the task.', '选择仓库后，创建任务时会自动拉取到本地独立工作区。', '選擇倉庫後，建立任務時會自動拉取到本機獨立工作區。')
                                : text('Pick a repository. It will be checked out into the cloud task workspace.', '选择仓库后，创建云端任务时会自动拉取到任务工作区。', '選擇倉庫後，建立雲端任務時會自動拉取到任務工作區。'))
                            : isTask
                                ? text('Choose a GitHub/GitLab repository to show in this task header.', '选择 GitHub/GitLab 仓库，绑定后会显示在任务顶部。', '選擇 GitHub/GitLab 倉庫，綁定後會顯示在任務頂部。')
                                : text('Choose a repository. The connected account is used automatically.', '选择仓库即可连接，系统将自动使用已登录账号。', '選擇倉庫即可連接，系統將自動使用已登入帳號。')}</p>
                    </div>
                    <button type="button" className="cgc-close" aria-label={text('Close', '关闭', '關閉')} disabled={operationBusy} onClick={closeDialog}><IconClose /></button>
                </header>

                <form
                    className="cgc-form"
                    onSubmit={(event) => {
                        event.preventDefault();
                        void submit();
                    }}
                >
                    <div className="cgc-body">
                        <div className="cgc-toolbar">
                            <section className="cgc-provider-section" aria-label={text('Git service', '代码平台', '程式碼平台')}>
                                <div className="cgc-segmented cgc-segmented--provider" role="group" aria-label={text('Git service', '代码平台', '程式碼平台')}>
                                    <button type="button" aria-pressed={!isGitLab} disabled={operationBusy} onClick={() => switchService('github')}>
                                        <IconGitHub />
                                        <span>GitHub</span>
                                    </button>
                                    <button type="button" aria-pressed={isGitLab} disabled={operationBusy} onClick={() => switchService('gitlab')}>
                                        <IconGitLab />
                                        <span>GitLab</span>
                                    </button>
                                </div>
                            </section>

                            <section className={`cgc-account cgc-account--${accountState}`} data-testid="cloud-git-account-state">
                                {accountState === 'loading' ? (
                                    <>
                                        <span className="cgc-account-avatar cgc-account-avatar--loading" aria-hidden="true" />
                                        <span className="cgc-account-copy">
                                            <strong>{text('Checking account…', '正在读取账号…', '正在讀取帳號…')}</strong>
                                            <span>{isTask
                                                ? text('Used to load repositories', '用于读取仓库列表', '用於讀取倉庫列表')
                                                : text('Using Settings connection', '正在使用设置中的连接', '正在使用設定中的連接')}</span>
                                        </span>
                                    </>
                                ) : accountState === 'ready' ? (
                                    <>
                                        <span className="cgc-account-avatar" aria-hidden="true">{(account?.login || provider).slice(0, 1).toUpperCase()}</span>
                                        <span className="cgc-account-copy">
                                            <strong title={account?.login ? `@${account.login}` : provider}>{account?.login ? `@${account.login}` : provider}</strong>
                                            <span title={isTask
                                                ? text('Connected · used to load repositories', '已连接 · 用于读取仓库列表', '已連接 · 用於讀取倉庫列表')
                                                : text('Connected · authorization will be reused', '已连接 · 将复用该账号授权', '已連接 · 將復用該帳號授權')}>{isTask
                                                ? text('Connected · used to load repositories', '已连接 · 用于读取仓库列表', '已連接 · 用於讀取倉庫列表')
                                                : text('Connected · authorization will be reused', '已连接 · 将复用该账号授权', '已連接 · 將復用該帳號授權')}</span>
                                        </span>
                                        <span className="cgc-account-dot" aria-hidden="true" />
                                    </>
                                ) : (
                                    <>
                                        <span className="cgc-account-avatar cgc-account-avatar--empty" aria-hidden="true">!</span>
                                        <span className="cgc-account-copy">
                                            <strong>{accountState === 'error' ? text('Account permission incomplete', '账号权限不完整', '帳號權限不完整') : text('No connected account', '未连接账号', '未連接帳號')}</strong>
                                            <span title={accountMessage}>{accountMessage}</span>
                                        </span>
                                        <button
                                            type="button"
                                            className="cgc-account-action"
                                            data-testid="cloud-git-inline-login-toggle"
                                            onClick={() => {
                                                if (isSelect) {
                                                    setLoginOpen((open) => !open);
                                                    setLoginError('');
                                                } else {
                                                    goToSettings();
                                                }
                                            }}
                                        >
                                            {isSelect
                                                ? (loginOpen
                                                    ? text('Hide sign-in', '收起登录', '收起登入')
                                                    : accountState === 'error'
                                                        ? text('Reconnect', '重新登录', '重新登入')
                                                        : text(`Connect ${provider}`, `连接 ${provider}`, `連接 ${provider}`))
                                                : accountState === 'error'
                                                    ? text('Reconnect at Settings', '去设置重新登录', '去設定重新登入')
                                                    : text('Sign in at Settings', '去设置登录', '去設定登入')}
                                        </button>
                                    </>
                                )}
                            </section>
                        </div>

                    {isSelect && loginOpen && accountState !== 'ready' ? (
                        <section className="cgc-section cgc-inline-login" data-testid="cloud-git-inline-login-panel">
                            {loginError ? <p role="alert" className="cgc-alert cgc-alert--error">{loginError}</p> : null}
                            {!isGitLab ? (
                                ghDevice ? (
                                    <div className="cgc-inline-login-stack">
                                        <span className="cgc-inline-login-copy">{text('Enter this code on GitHub to finish signing in:', '在打开的 GitHub 页面输入以下设备码完成登录：', '在開啟的 GitHub 頁面輸入以下裝置碼完成登入：')}</span>
                                        <div className="cgc-inline-login-actions">
                                            <strong className="cgc-device-code" data-testid="cloud-git-device-code">{ghDevice.user_code}</strong>
                                            <button type="button" className="cgc-secondary" onClick={() => void copyInlineDeviceCode()}>
                                                {ghCodeCopied ? text('Copied', '已复制', '已複製') : text('Copy code', '复制验证码', '複製驗證碼')}
                                            </button>
                                            {(ghDevice.verification_uri_complete || ghDevice.verification_uri) ? (
                                                <button
                                                    type="button"
                                                    className="cgc-secondary"
                                                    onClick={() => BrowserOpenURL(String(ghDevice.verification_uri_complete || ghDevice.verification_uri))}
                                                >
                                                    {text('Open GitHub', '打开授权页', '開啟授權頁')}
                                                </button>
                                            ) : null}
                                            <button type="button" className="cgc-secondary" onClick={cancelInlineGitHubLogin}>
                                                {text('Cancel', '取消', '取消')}
                                            </button>
                                        </div>
                                    </div>
                                ) : (
                                    <div className="cgc-inline-login-row">
                                        <span className="cgc-inline-login-copy">{text('Sign in with GitHub device flow without leaving this task.', '直接在此完成 GitHub 设备码登录，不会丢失当前任务草稿。', '直接在此完成 GitHub 裝置碼登入，不會遺失目前任務草稿。')}</span>
                                        <button type="button" className="cgc-primary" disabled={ghLoginBusy} onClick={startInlineGitHubLogin} data-testid="cloud-git-inline-github-start">
                                            {ghLoginBusy ? text('Starting…', '启动中…', '啟動中…') : text('Sign in with GitHub', '登录 GitHub', '登入 GitHub')}
                                        </button>
                                    </div>
                                )
                            ) : (
                                <div className="cgc-inline-login-stack">
                                    <div className="cgc-segmented" role="group" aria-label={text('GitLab instance', 'GitLab 实例', 'GitLab 實例')}>
                                        <button type="button" aria-pressed={!glSelfHosted} disabled={glLoginBusy} onClick={() => { setGlSelfHosted(false); setGlOrigin('https://gitlab.com'); }}>gitlab.com</button>
                                        <button type="button" aria-pressed={glSelfHosted} disabled={glLoginBusy} onClick={() => { setGlSelfHosted(true); setGlOrigin(''); }}>{text('Self-hosted', '自建实例', '自建實例')}</button>
                                    </div>
                                    {glSelfHosted ? (
                                        <label className="cgc-manual-field">
                                            <span>{text('GitLab URL', 'GitLab 地址', 'GitLab 位址')}</span>
                                            <input
                                                type="text"
                                                value={glOrigin}
                                                disabled={glLoginBusy}
                                                placeholder="https://gitlab.company.com"
                                                onChange={(event) => setGlOrigin(event.target.value)}
                                            />
                                        </label>
                                    ) : null}
                                    <label className="cgc-manual-field">
                                        <span>{text('Personal access token', '访问令牌 (PAT)', '存取權杖 (PAT)')}</span>
                                        <input
                                            type="password"
                                            value={glToken}
                                            disabled={glLoginBusy}
                                            placeholder="glpat-..."
                                            onChange={(event) => setGlToken(event.target.value)}
                                            data-testid="cloud-git-inline-gitlab-token"
                                        />
                                    </label>
                                    <div className="cgc-inline-login-actions">
                                        <button type="button" className="cgc-secondary" disabled={glLoginBusy} onClick={openInlineGitLabTokenPage}>
                                            {text('Open token page', '打开令牌页', '開啟權杖頁')}
                                        </button>
                                        <button type="button" className="cgc-primary" disabled={glLoginBusy || !glToken.trim() || !glOrigin.trim()} onClick={() => void connectInlineGitLab()} data-testid="cloud-git-inline-gitlab-connect">
                                            {glLoginBusy ? text('Connecting…', '连接中…', '連接中…') : text('Connect GitLab', '连接 GitLab', '連接 GitLab')}
                                        </button>
                                    </div>
                                </div>
                            )}
                        </section>
                    ) : null}

                    {error ? <p role="alert" className="cgc-alert cgc-alert--error">{error}</p> : null}

                    <section className="cgc-section cgc-repo-section">
                        <div className="cgc-repo-heading">
                            <label className="cgc-label" htmlFor="cloud-git-repo-input">{repoMode === 'create' ? text('New repository', '新建仓库', '新建倉庫') : text('Repository', '选择仓库', '選擇倉庫')}</label>
                            {reposBusy && repoMode === 'pick' ? <span className="cgc-inline-status">{text('Loading repositories…', '正在加载仓库…', '正在載入倉庫…')}</span> : null}
                            {!createCredsBusy && createCreds.length > 0 ? (
                                <div className="cgc-segmented cgc-segmented--sm cgc-mode-toggle" role="group" aria-label={text('Pick or create', '选择或新建', '選擇或新建')}>
                                    <button type="button" aria-pressed={repoMode === 'pick'} disabled={operationBusy} onClick={() => setRepoMode('pick')}>
                                        {text('Pick existing', '选择仓库', '選擇倉庫')}
                                    </button>
                                    <button type="button" aria-pressed={repoMode === 'create'} disabled={operationBusy} onClick={() => setRepoMode('create')} data-testid="cloud-git-create-toggle">
                                        {text('Create new', '新建仓库', '新建倉庫')}
                                    </button>
                                </div>
                            ) : null}
                        </div>
                        {createCredsError ? (
                            <p className="cgc-empty-note" data-testid="cloud-git-create-error" role="status">
                                {text('Repository creation is unavailable: reading the stored credentials failed.', '新建仓库暂不可用：读取已存凭据失败。', '新建倉庫暫不可用：讀取已存憑據失敗。')}
                                <small>{createCredsError}</small>
                            </p>
                        ) : null}
                        {repoMode === 'create' ? (
                            <GitRepoCreatePanel
                                lang={lang}
                                service={git.service}
                                submitLabel={text('Create and connect', '创建并连接', '建立並連接')}
                                busy={operationBusy}
                                onCreatingChange={handleCreatingChange}
                                onCreated={(created) => void submitCreate(created)}
                                testIdPrefix="cloud-git-create"
                            />
                        ) : (
                            <>
                                <div className="cgc-repo-input-wrap">
                                    <span className="cgc-repo-input-icon" aria-hidden="true"><IconSearch /></span>
                                    <input
                                        id="cloud-git-repo-input"
                                        className="cgc-repo-input"
                                        role="combobox"
                                        aria-label={text('Repository', '仓库', '倉庫')}
                                        aria-expanded={repoListOpen && accountState === 'ready' && filteredRepos.length > 0}
                                        aria-autocomplete="list"
                                        aria-controls={repoListOpen && accountState === 'ready' && filteredRepos.length > 0 ? repoListboxId : undefined}
                                        aria-activedescendant={repoListOpen && activeRepoIndex >= 0 && activeRepoIndex < filteredRepos.length ? `${repoListboxId}-opt-${activeRepoIndex}` : undefined}
                                        value={repoQuery}
                                        disabled={operationBusy}
                                        placeholder={isGitLab ? 'group/project' : 'owner/repo'}
                                        autoComplete="off"
                                        spellCheck={false}
                                        onFocus={() => setRepoListOpen(true)}
                                        onClick={() => setRepoListOpen(true)}
                                        onChange={(event) => updateRepo(event.target.value)}
                                        onKeyDown={(event) => {
                                            if (filteredRepos.length === 0) return;
                                            if (event.key === 'ArrowDown') {
                                                event.preventDefault();
                                                if (!repoListOpen) {
                                                    setRepoListOpen(true);
                                                    setActiveRepoIndex(0);
                                                    return;
                                                }
                                                setActiveRepoIndex((idx) => (idx + 1) % filteredRepos.length);
                                            } else if (event.key === 'ArrowUp') {
                                                event.preventDefault();
                                                if (!repoListOpen) {
                                                    setRepoListOpen(true);
                                                    setActiveRepoIndex(filteredRepos.length - 1);
                                                    return;
                                                }
                                                setActiveRepoIndex((idx) => (idx <= 0 ? filteredRepos.length - 1 : idx - 1));
                                            } else if (event.key === 'Enter' && repoListOpen && activeRepoIndex >= 0 && activeRepoIndex < filteredRepos.length) {
                                                event.preventDefault();
                                                selectRepo(filteredRepos[activeRepoIndex]);
                                            }
                                        }}
                                    />
                                    {repoQuery && !operationBusy ? (
                                        <button
                                            type="button"
                                            className="cgc-repo-clear"
                                            aria-label={text('Clear repository', '清空仓库', '清空倉庫')}
                                            onMouseDown={(event) => event.preventDefault()}
                                            onClick={() => {
                                                updateRepo('');
                                                dialogRef.current?.querySelector<HTMLInputElement>('.cgc-repo-input')?.focus();
                                            }}
                                        >
                                            <IconClear />
                                        </button>
                                    ) : null}
                                </div>
                                {selectedRepo ? (
                                    <div className="cgc-selected-meta">
                                        <span className="cgc-chip">
                                            {selectedRepo.private ? <IconLock /> : <IconGlobe />}
                                            {selectedRepo.private ? text('Private', '私有', '私有') : text('Public', '公开', '公開')}
                                        </span>
                                        {selectedRepo.default_branch ? (
                                            <span className="cgc-chip">
                                                <IconBranch />
                                                {selectedRepo.default_branch}
                                            </span>
                                        ) : null}
                                    </div>
                                ) : null}
                                {repoLoadError ? (
                                    <div className="cgc-alert cgc-alert--warning">
                                        <strong>{text('Repository list unavailable', '无法自动读取仓库列表', '無法自動讀取倉庫列表')}</strong>
                                        <span>{text('You can still type the repository path and connect.', '仍然可以手动输入仓库路径后连接。', '仍然可以手動輸入倉庫路徑後連接。')}</span>
                                        <small>{repoLoadError}</small>
                                        <button
                                            type="button"
                                            className="cgc-retry"
                                            onClick={() => {
                                                delete repoCache.current[git.service];
                                                setRepoReloadNonce((nonce) => nonce + 1);
                                            }}
                                        >
                                            {text('Retry', '重试', '重試')}
                                        </button>
                                    </div>
                                ) : null}
                                {repoListOpen && accountState === 'ready' && repos.length > 0 ? (
                                    filteredRepos.length > 0 ? (
                                        <div
                                            ref={repoListRef}
                                            id={repoListboxId}
                                            className="cgc-repo-list"
                                            role="listbox"
                                            aria-label={text('Available repositories', '可用仓库', '可用倉庫')}
                                        >
                                            {filteredRepos.map((repo, index) => {
                                                const updated = updatedLabel(repo.updated_at || '');
                                                const isSelected = repo.name === git.repo.trim();
                                                const isActive = index === activeRepoIndex;
                                                return (
                                                    <button
                                                        type="button"
                                                        id={`${repoListboxId}-opt-${index}`}
                                                        data-repo-index={index}
                                                        role="option"
                                                        aria-selected={isSelected}
                                                        key={repo.name}
                                                        className={`cgc-repo-option${isActive ? ' is-highlighted' : ''}`}
                                                        onMouseDown={(event) => event.preventDefault()}
                                                        onClick={() => selectRepo(repo)}
                                                    >
                                                        <span className="cgc-repo-option-main">
                                                            <span className="cgc-repo-name-group">
                                                                <strong>{repo.name}</strong>
                                                                {isSelected ? <span className="cgc-repo-check" aria-hidden="true"><IconCheck /></span> : null}
                                                            </span>
                                                            <em className={repo.private ? 'is-private' : undefined}>
                                                                {repo.private ? <IconLock /> : <IconGlobe />}
                                                                <span>{repo.private ? text('Private', '私有', '私有') : text('Public', '公开', '公開')}</span>
                                                            </em>
                                                        </span>
                                                        {repo.description ? <span className="cgc-repo-description">{repo.description}</span> : null}
                                                        {(repo.default_branch || updated) ? (
                                                            <span className="cgc-repo-meta">
                                                                {repo.default_branch ? (
                                                                    <span className="cgc-repo-meta-item">
                                                                        <IconBranch />
                                                                        {repo.default_branch}
                                                                    </span>
                                                                ) : null}
                                                                {updated ? <span>{updated}</span> : null}
                                                            </span>
                                                        ) : null}
                                                    </button>
                                                );
                                            })}
                                        </div>
                                    ) : (
                                        <p className="cgc-empty-note cgc-empty-note--boxed">
                                            {text(
                                                `No match in loaded repositories. Press Connect to use "${repoQuery.trim()}".`,
                                                `已加载列表中没有匹配项，可直接点击连接使用「${repoQuery.trim()}」。`,
                                                `已載入列表中沒有匹配項，可直接點擊連接使用「${repoQuery.trim()}」。`,
                                            )}
                                        </p>
                                    )
                                ) : null}
                                {repos.length >= 100 ? (
                                    <p className="cgc-empty-note">{text('Only the 100 most recently updated repositories are listed; type the full path if yours is not shown.', '列表最多读取最近更新的 100 个仓库；未显示时可直接输入完整路径。', '列表最多讀取最近更新的 100 個倉庫；未顯示時可直接輸入完整路徑。')}</p>
                                ) : null}
                                {!reposBusy && !repoLoadError && accountState === 'ready' && repos.length === 0 ? (
                                    <p className="cgc-empty-note">{text('No repositories were returned. You can type the path manually.', '没有读取到仓库，可以手动输入路径。', '沒有讀取到倉庫，可以手動輸入路徑。')}</p>
                                ) : null}
                            </>
                        )}
                        {bound ? (
                            <p className="cgc-bound-note" data-testid="cloud-git-bound-note">
                                <span className="cgc-bound-icon" aria-hidden="true"><IconLink /></span>
                                <span>{isTask
                                    ? text(
                                        `This task is linked to ${bound.dir ? `${bound.repo}/${bound.dir}` : bound.repo}. You can replace it with another repository.`,
                                        `该任务已关联 ${bound.dir ? `${bound.repo}/${bound.dir}` : bound.repo}；可以更改为其他仓库。`,
                                        `該任務已關聯 ${bound.dir ? `${bound.repo}/${bound.dir}` : bound.repo}；可以更改為其他倉庫。`)
                                    : text(
                                        `This instance is already bound to ${bound.repo}. Reconnecting the same repository refreshes its authorization.`,
                                        `该实例已绑定 ${bound.repo}；重新连接同一仓库将刷新授权。`,
                                        `該實例已綁定 ${bound.repo}；重新連接同一倉庫將刷新授權。`)}</span>
                            </p>
                        ) : null}
                    </section>

                    {isSelect && repoMode === 'pick' ? (
                        <section className="cgc-section" data-testid="cloud-git-ref-section">
                            <label className="cgc-label" htmlFor="cloud-git-ref-input">{text('Branch / tag (optional)', '分支 / 标签（可选）', '分支 / 標籤（可選）')}</label>
                            <input
                                id="cloud-git-ref-input"
                                className="cgc-dir-input"
                                aria-label={text('Branch / tag', '分支 / 标签', '分支 / 標籤')}
                                data-testid="cloud-git-ref"
                                value={git.ref}
                                disabled={operationBusy}
                                placeholder={selectedRepo?.default_branch || 'main'}
                                autoComplete="off"
                                spellCheck={false}
                                onChange={(event) => setGit((prev) => ({ ...prev, ref: event.target.value }))}
                            />
                        </section>
                    ) : null}

                    {isSelectLocal && repoMode === 'pick' ? (
                        <section className="cgc-section" data-testid="cloud-git-dest-section">
                            <label className="cgc-label" htmlFor="cloud-git-dest-input">{text('Local checkout directory (optional)', '本地检出目录（可选）', '本機檢出目錄（可選）')}</label>
                            <div className="cgc-dir-row">
                                <input
                                    id="cloud-git-dest-input"
                                    className="cgc-dir-input"
                                    aria-label={text('Local checkout directory', '本地检出目录', '本機檢出目錄')}
                                    data-testid="cloud-git-dest"
                                    value={destDir}
                                    disabled={operationBusy}
                                    placeholder={text('Leave empty to use shared cache + isolated worktree', '留空自动使用主仓库缓存 + 独立 worktree', '留空自動使用主倉庫快取 + 獨立 worktree')}
                                    autoComplete="off"
                                    spellCheck={false}
                                    onChange={(event) => setDestDir(event.target.value)}
                                />
                                {onBrowseDestDir ? (
                                    <button
                                        type="button"
                                        className="cgc-secondary"
                                        disabled={operationBusy}
                                        onClick={() => {
                                            void Promise.resolve(onBrowseDestDir()).then((picked) => {
                                                if (picked) setDestDir(String(picked).trim());
                                            });
                                        }}
                                    >
                                        {text('Browse…', '浏览…', '瀏覽…')}
                                    </button>
                                ) : null}
                            </div>
                        </section>
                    ) : null}

                    {showDirField ? (
                        <section className="cgc-section" data-testid="cloud-git-dir-section">
                            <label className="cgc-label" htmlFor="cloud-git-dir-input">{text('Subdirectory', '子目录', '子目錄')}</label>
                            <input
                                id="cloud-git-dir-input"
                                className="cgc-dir-input"
                                aria-label={text('Subdirectory', '子目录', '子目錄')}
                                data-testid="cloud-git-dir"
                                value={git.dir}
                                disabled={operationBusy}
                                placeholder="modules/foo"
                                autoComplete="off"
                                spellCheck={false}
                                onChange={(event) => {
                                    dirTouched.current = true;
                                    setGit((prev) => ({ ...prev, dir: event.target.value }));
                                }}
                            />
                            <p className="cgc-empty-note">{text(
                                'Optional. Use this when the task is a submodule or a folder inside the repository. Leave it empty for the repository root.',
                                '可选。任务只做仓库里的子模块或子目录时填写，例如 modules/foo。留空表示仓库根目录。',
                                '可選。任務只做倉庫裡的子模組或子目錄時填寫，例如 modules/foo。留空表示倉庫根目錄。',
                            )}</p>
                        </section>
                    ) : null}

                    {(isTask || isSelectLocal) && repoMode === 'pick' ? (
                        <section className="cgc-section" data-testid="cloud-git-policy-section">
                            <span className="cgc-label">{text('Commit & PR policy', '提交策略', '提交策略')}</span>
                            <div className="cgc-segmented" role="radiogroup" aria-label={text('Commit & PR policy', '提交策略', '提交策略')}>
                                {([
                                    {
                                        value: 'manual' as GitCommitPolicy,
                                        label: text('Manual', '仅手动', '僅手動'),
                                    },
                                    {
                                        value: 'auto_draft_pr' as GitCommitPolicy,
                                        label: text('Auto Draft PR', '自动 · Draft PR', '自動 · Draft PR'),
                                    },
                                    {
                                        value: 'auto_pr' as GitCommitPolicy,
                                        label: text('Auto PR', '自动 · 正式 PR', '自動 · 正式 PR'),
                                    },
                                ]).map((opt) => (
                                    <button
                                        key={opt.value}
                                        type="button"
                                        role="radio"
                                        aria-checked={git.commitPolicy === opt.value}
                                        data-testid={`cloud-git-policy-${opt.value}`}
                                        className={git.commitPolicy === opt.value ? 'is-active' : undefined}
                                        disabled={operationBusy}
                                        onClick={() => setGit((prev) => ({ ...prev, commitPolicy: opt.value }))}
                                    >
                                        {opt.label}
                                    </button>
                                ))}
                            </div>
                            <p className="cgc-empty-note">{
                                git.commitPolicy === 'manual'
                                    ? text('Keep edits local; click the header status pill to commit, push, or open a PR.', '改动保留在本地，通过任务顶部状态胶囊手动提交、推送或建 PR。', '改動保留在本地，透過任務頂部狀態膠囊手動提交、推送或建 PR。')
                                    : git.commitPolicy === 'auto_pr'
                                        ? text('Automatically commit, push, and open a ready-for-review PR for solo repos or fast pipelines.', '任务完成后自动提交、推送并创建正式 PR，适合个人仓库。', '任務完成後自動提交、推送並建立正式 PR，適合個人倉庫。')
                                        : text('Automatically commit and push the task branch and open/update a Draft PR when a task completes (recommended).', '任务完成后自动提交并推送任务分支，首次创建 Draft PR（推荐默认）。', '任務完成後自動提交並推送任務分支，首次建立 Draft PR（推薦預設）。')
                            }</p>
                        </section>
                    ) : null}

                    {repoMode === 'pick' ? (
                        <section className="cgc-advanced">
                            <button type="button" className="cgc-advanced-toggle" aria-expanded={advancedOpen} onClick={() => setAdvancedOpen((open) => !open)}>
                                <IconChevron open={advancedOpen} />
                                <span>{advancedOpen
                                    ? text('Hide manual connection options', '收起手动连接选项', '收起手動連接選項')
                                    : isTask
                                        ? text('Server settings', '服务器设置', '伺服器設定')
                                        : text('Manual token or server settings', '手动令牌或服务器设置', '手動權杖或伺服器設定')}</span>
                            </button>
                            {advancedOpen ? (
                                <div className="cgc-advanced-panel">
                                    {!isTask ? manualField(text('Author name', '提交作者', '提交作者'), 'authorName') : null}
                                    {!isTask ? manualField(text('Author email', '提交邮箱', '提交郵箱'), 'authorEmail') : null}
                                    {manualField(text('Origin', '服务地址', '服務位址'), 'origin', 'text', defaultOrigin(git.service))}
                                    {!isTask ? manualField(text('Token', '访问令牌', '存取權杖'), 'token', 'password', accountReady ? text('Leave empty to use the connected account', '留空则使用已连接账号', '留空則使用已連接帳號') : '') : null}
                                    <p>{isTask
                                        ? text('Only the repository address is saved. This does not configure Git credentials in the working directory.', '这里只保存仓库地址，不会为工作目录配置 Git 凭据。', '這裡只儲存倉庫位址，不會為工作目錄設定 Git 憑證。')
                                        : text('Manual tokens are used only for this connection and are not shown again.', '手动令牌仅用于本次连接，不会再次显示。', '手動權杖僅用於本次連接，不會再次顯示。')}</p>
                                </div>
                            ) : null}
                        </section>
                    ) : null}

                    </div>

                    <footer className="cgc-footer">
                        <span>{isSelect
                            ? (isSelectLocal
                                ? text('Default checkout isolates each task with git worktree to prevent conflicts.', '默认采用主仓库缓存 + git worktree 隔离，不同任务并发互不冲突。', '預設採用主倉庫快取 + git worktree 隔離，不同任務並發互不衝突。')
                                : text('The repository will be cloned into the cloud task workspace after creation.', '创建云端任务后，代码将拉取到云端服务器任务工作区。', '建立雲端任務後，程式碼將拉取到雲端伺服器任務工作區。'))
                            : isTask
                                ? text('The repository link appears in the task header. Credentials are not stored in task metadata.', '仓库链接会显示在任务顶部；凭据不会保存到任务元数据中。', '倉庫連結會顯示在任務頂部；憑據不會保存到任務中繼資料中。')
                                : text('After connecting, the agent can commit and push with git_commit / git_push.', '连接后，agent 可使用 git_commit / git_push 提交和推送。', '連接後，agent 可使用 git_commit / git_push 提交和推送。')}</span>
                        <div className="cgc-actions">
                            <button type="button" className="cgc-secondary" disabled={operationBusy} onClick={closeDialog}>{text('Cancel', '取消', '取消')}</button>
                            {repoMode === 'pick' ? (
                                <button type="submit" className="cgc-primary" disabled={!canSubmit}>
                                    {isSelect
                                        ? text('Use repository', '使用此仓库', '使用此倉庫')
                                        : busy ? text('Connecting…', '连接中…', '連接中…') : text('Connect', '连接', '連接')}
                                </button>
                            ) : null}
                        </div>
                    </footer>
                </form>
            </div>
        </div>
    );
}
