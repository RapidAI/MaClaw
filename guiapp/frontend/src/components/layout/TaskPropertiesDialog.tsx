import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { GetTaskTokenUsage, OpenProjectDirectory } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import './TaskPropertiesDialog.css';

/** Same helper the task list uses, so "zh-CN"/"zh_CN"/"ZH" all resolve. */
const textForLang = localizeText;

const getPortalThemeMode = (themeMode?: string) => (
    themeMode || document.getElementById('App')?.getAttribute('data-ai-theme') || undefined
);
const getPortalDarkScheme = () => document.getElementById('App')?.getAttribute('data-ai-dark-scheme') || undefined;
const getPortalLightScheme = () => document.getElementById('App')?.getAttribute('data-ai-light-scheme') || undefined;

/** The fields the properties dialog shows, copied from the task row when the menu opened. */
export type TaskPropertiesInfo = {
    name: string;
    projectPath: string;
    workingDir?: string;
    executionDir?: string;
    /** Human-readable status from the row's status mark, e.g. 进行中. */
    statusLabel?: string;
    /** Optional semantic status kind when available from the task row. */
    statusKind?: string;
    /** RFC3339 timestamps from the task record. */
    createdAt?: string;
    lastActivity?: string;
};

export type TaskPropertiesDialogProps = {
    open: boolean;
    lang: string;
    themeMode?: string;
    task: TaskPropertiesInfo | null;
    onClose: () => void;
};

type StatusTone = 'success' | 'running' | 'warning' | 'danger' | 'neutral';

/** Resolve a visual tone from statusKind or localized statusLabel without coupling to one locale. */
export const resolveTaskStatusTone = (statusLabel?: string, statusKind?: string): StatusTone => {
    const kind = (statusKind || '').trim().toLowerCase();
    if (kind === 'completed' || kind === 'done' || kind === 'success') return 'success';
    if (kind === 'running' || kind === 'in_progress') return 'running';
    if (kind === 'pending' || kind === 'paused' || kind === 'warning') return 'warning';
    if (kind === 'failed' || kind === 'error' || kind === 'danger') return 'danger';

    const label = (statusLabel || '').trim().toLowerCase();
    if (!label || label === '—') return 'neutral';
    if (label.includes('已完成') || label.includes('completed') || label.includes('done') || label.includes('成功')) return 'success';
    if (label.includes('进行中') || label.includes('進行中') || label.includes('in progress') || label.includes('running')) return 'running';
    if (label.includes('需要处理') || label.includes('需要處理') || label.includes('needs attention') || label.includes('失败') || label.includes('失敗') || label.includes('failed') || label.includes('error')) return 'danger';
    if (label.includes('待处理') || label.includes('待處理') || label.includes('needs action') || label.includes('已暂停') || label.includes('已暫停') || label.includes('paused') || label.includes('等待')) return 'warning';
    return 'neutral';
};

/** Absolute local time for a RFC3339 stamp; "—" when missing or unparsable. */
export const formatTaskDateTime = (value?: string | null): string => {
    const trimmed = (value || '').trim();
    if (!trimmed) return '—';
    const parsed = new Date(trimmed);
    if (isNaN(parsed.getTime())) return '—';
    const pad = (n: number) => String(n).padStart(2, '0');
    return `${parsed.getFullYear()}-${pad(parsed.getMonth() + 1)}-${pad(parsed.getDate())} ${pad(parsed.getHours())}:${pad(parsed.getMinutes())}`;
};

/** Deterministic thousands grouping (no Intl, so tests and locales agree). */
export const formatTokenCount = (value: number): string => (
    String(Math.max(0, Math.floor(value))).replace(/\B(?=(\d{3})+(?!\d))/g, ',')
);

/** Clipboard copy with execCommand fallback for WebView environments where navigator.clipboard is unavailable. */
async function copyTextToClipboard(text: string, container?: HTMLElement | null): Promise<boolean> {
    if (navigator.clipboard?.writeText) {
        try {
            await navigator.clipboard.writeText(text);
            return true;
        } catch {
            // Fall through to legacy textarea copy.
        }
    }
    const host = container && container.isConnected ? container : document.body;
    const prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    try {
        const el = document.createElement('textarea');
        el.value = text;
        el.setAttribute('readonly', '');
        el.setAttribute('aria-hidden', 'true');
        el.style.position = 'fixed';
        el.style.opacity = '0';
        el.style.pointerEvents = 'none';
        host.appendChild(el);
        el.select();
        const copied = document.execCommand('copy');
        host.removeChild(el);
        if (prevActive?.isConnected) prevActive.focus({ preventScroll: true });
        return copied;
    } catch {
        return false;
    }
}

type TaskTokenUsageState = {
    inputTokens: number;
    outputTokens: number;
    totalTokens: number;
    cachedInputTokens: number;
    cacheWriteTokens: number;
    requests: number;
    exact: boolean;
    estimatedTokens: number;
};

type TaskPropertiesDialogContentProps = {
    lang: string;
    themeMode?: string;
    task: TaskPropertiesInfo;
    onClose: () => void;
};

function TaskPropertiesDialogContent({ lang, themeMode, task, onClose }: TaskPropertiesDialogContentProps) {
    const [tokenUsage, setTokenUsage] = useState<TaskTokenUsageState | null>(null);
    const [tokenUsageFailed, setTokenUsageFailed] = useState(false);
    const [dirCopied, setDirCopied] = useState(false);
    const tokenUsageSeqRef = useRef(0);
    const copyResetTimerRef = useRef<number | null>(null);
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);
    const { onKeyDown: handleTrapKeyDown } = useModalFocusTrap(dialogRef, { onEscape: onClose });

    useEffect(() => {
        const path = (task.projectPath || '').trim();
        const seq = ++tokenUsageSeqRef.current;
        setTokenUsage(null);
        setTokenUsageFailed(false);
        setDirCopied(false);
        if (copyResetTimerRef.current !== null) {
            window.clearTimeout(copyResetTimerRef.current);
            copyResetTimerRef.current = null;
        }
        if (!path) return;
        GetTaskTokenUsage(path).then(res => {
            if (seq !== tokenUsageSeqRef.current) return;
            const inputTokens = Math.max(0, Number(res?.input_tokens) || 0);
            const outputTokens = Math.max(0, Number(res?.output_tokens) || 0);
            const totalTokens = Math.max(0, Number(res?.total_tokens) || inputTokens + outputTokens);
            setTokenUsage({
                inputTokens,
                outputTokens,
                totalTokens,
                cachedInputTokens: Math.max(0, Number(res?.cached_input_tokens) || 0),
                cacheWriteTokens: Math.max(0, Number(res?.cache_write_tokens) || 0),
                requests: Math.max(0, Number(res?.requests) || 0),
                exact: Boolean(res?.exact),
                estimatedTokens: Math.max(0, Number(res?.estimated_tokens) || 0),
            });
        }).catch(error => {
            console.warn('[TaskPropertiesDialog] GetTaskTokenUsage failed:', path, error);
            if (seq !== tokenUsageSeqRef.current) return;
            setTokenUsageFailed(true);
        });
        return () => { tokenUsageSeqRef.current += 1; };
    }, [task.projectPath]);

    useEffect(() => () => {
        if (copyResetTimerRef.current !== null) {
            window.clearTimeout(copyResetTimerRef.current);
        }
    }, []);

    const title = textForLang(lang, 'Task properties', '任务属性', '任務屬性');
    const nameLabel = textForLang(lang, 'Name', '名称', '名稱');
    const dirLabel = textForLang(lang, 'Working directory', '工作目录', '工作目錄');
    const statusHeading = textForLang(lang, 'Status', '状态', '狀態');
    const tokensLabel = textForLang(lang, 'Consumed tokens', '已消耗 Token 数', '已消耗 Token 數');
    const createdLabel = textForLang(lang, 'Created', '创建时间', '建立時間');
    const lastRunLabel = textForLang(lang, 'Last run', '上次运行时间', '上次執行時間');
    const closeLabel = textForLang(lang, 'Close', '关闭', '關閉');

    const nameValue = task.name || '—';
    const dirValue = String(task.workingDir || task.executionDir || task.projectPath || '').trim();
    const statusValue = task.statusLabel || '—';
    const statusTone = resolveTaskStatusTone(task.statusLabel, task.statusKind);
    const createdValue = formatTaskDateTime(task.createdAt);
    const lastRunValue = formatTaskDateTime(task.lastActivity || task.createdAt);
    const isCountingTokens = tokenUsage == null && !tokenUsageFailed;

    const estimateHint = textForLang(
        lang,
        'No cumulative token record yet; estimated from this task’s conversation transcript (excludes input context and tool output).',
        '该任务暂无累计 Token 记录，当前为根据会话记录估算的值（不含输入上下文与工具输出）。',
        '該任務暫無累計 Token 記錄，目前為根據會話記錄估算的值（不含輸入上下文與工具輸出）。',
    );
    const tokenHint = tokenUsage?.exact
        ? [
            textForLang(lang, `Actual total: Input ${formatTokenCount(tokenUsage.inputTokens)}`, `累计实际消耗：输入 ${formatTokenCount(tokenUsage.inputTokens)}`, `累計實際消耗：輸入 ${formatTokenCount(tokenUsage.inputTokens)}`),
            textForLang(lang, `Output ${formatTokenCount(tokenUsage.outputTokens)}`, `输出 ${formatTokenCount(tokenUsage.outputTokens)}`, `輸出 ${formatTokenCount(tokenUsage.outputTokens)}`),
            ...(tokenUsage.cachedInputTokens > 0
                ? [textForLang(lang, `Cache read ${formatTokenCount(tokenUsage.cachedInputTokens)}`, `缓存读取 ${formatTokenCount(tokenUsage.cachedInputTokens)}`, `快取讀取 ${formatTokenCount(tokenUsage.cachedInputTokens)}`)]
                : []),
            ...(tokenUsage.cacheWriteTokens > 0
                ? [textForLang(lang, `Cache write ${formatTokenCount(tokenUsage.cacheWriteTokens)}`, `缓存写入 ${formatTokenCount(tokenUsage.cacheWriteTokens)}`, `快取寫入 ${formatTokenCount(tokenUsage.cacheWriteTokens)}`)]
                : []),
            ...(tokenUsage.requests > 0
                ? [textForLang(lang, `${formatTokenCount(tokenUsage.requests)} requests`, `请求 ${formatTokenCount(tokenUsage.requests)} 次`, `請求 ${formatTokenCount(tokenUsage.requests)} 次`)]
                : []),
        ].join(' · ')
        : estimateHint;
    const tokenValue = tokenUsage == null
        ? (tokenUsageFailed ? '—' : textForLang(lang, 'Counting…', '统计中…', '統計中…'))
        : tokenUsage.exact
            ? formatTokenCount(tokenUsage.totalTokens)
            : `${formatTokenCount(tokenUsage.estimatedTokens)}${textForLang(lang, ' (est.)', '（估算）', '（估算）')}`;

    const tokenModeBadge = tokenUsage == null
        ? null
        : tokenUsage.exact
            ? textForLang(lang, 'Actual', '精确统计', '精確統計')
            : textForLang(lang, 'Estimated', '会话估算', '會話估算');

    const tokenBreakdownItems = tokenUsage?.exact
        ? [
            { key: 'input', label: textForLang(lang, 'Input', '输入', '輸入'), value: formatTokenCount(tokenUsage.inputTokens) },
            { key: 'output', label: textForLang(lang, 'Output', '输出', '輸出'), value: formatTokenCount(tokenUsage.outputTokens) },
            ...(tokenUsage.cachedInputTokens > 0
                ? [{ key: 'cache-read', label: textForLang(lang, 'Cache read', '缓存读取', '快取讀取'), value: formatTokenCount(tokenUsage.cachedInputTokens) }]
                : []),
            ...(tokenUsage.cacheWriteTokens > 0
                ? [{ key: 'cache-write', label: textForLang(lang, 'Cache write', '缓存写入', '快取寫入'), value: formatTokenCount(tokenUsage.cacheWriteTokens) }]
                : []),
            ...(tokenUsage.requests > 0
                ? [{ key: 'requests', label: textForLang(lang, 'Requests', '请求', '請求'), value: formatTokenCount(tokenUsage.requests) }]
                : []),
        ]
        : [];

    const handleCopyDir = () => {
        if (!dirValue) return;
        void copyTextToClipboard(dirValue, dialogRef.current).then(ok => {
            if (!ok) return;
            setDirCopied(true);
            if (copyResetTimerRef.current !== null) {
                window.clearTimeout(copyResetTimerRef.current);
            }
            copyResetTimerRef.current = window.setTimeout(() => {
                setDirCopied(false);
                copyResetTimerRef.current = null;
            }, 1600);
        });
    };

    const handleOpenDir = () => {
        if (!dirValue || typeof OpenProjectDirectory !== 'function') return;
        Promise.resolve(OpenProjectDirectory(dirValue)).catch(error => {
            console.warn('[TaskPropertiesDialog] OpenProjectDirectory failed:', dirValue, error);
        });
    };

    return createPortal(
        <div
            className="modal-backdrop cwshare-backdrop"
            data-testid="task-properties-dialog"
            data-ai-theme={getPortalThemeMode(themeMode)}
            data-ai-dark-scheme={getPortalDarkScheme()}
            data-ai-light-scheme={getPortalLightScheme()}
            {...backdropProps}
        >
            <div
                ref={dialogRef}
                tabIndex={-1}
                className="modal-content tpd-dialog"
                role="dialog"
                aria-modal="true"
                aria-labelledby="task-properties-title"
                onKeyDown={handleTrapKeyDown}
                {...dialogProps}
            >
                <div className="tpd-header">
                    <div className="tpd-header-left">
                        <span className="tpd-header-icon" aria-hidden="true">
                            <svg width="16" height="16" viewBox="0 0 16 16" fill="none">
                                <rect x="2.25" y="2.25" width="11.5" height="11.5" rx="2.5" stroke="currentColor" strokeWidth="1.4" />
                                <path d="M5.25 6h5.5M5.25 8.5h5.5M5.25 11h3.25" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                            </svg>
                        </span>
                        <h3 id="task-properties-title" className="tpd-title">{title}</h3>
                    </div>
                    <button
                        type="button"
                        className="tpd-close-icon"
                        data-testid="task-properties-close"
                        aria-label={closeLabel}
                        onClick={onClose}
                    >
                        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                            <path d="M4.25 4.25 11.75 11.75M11.75 4.25 4.25 11.75" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
                        </svg>
                    </button>
                </div>

                <div className="tpd-body">
                    {/* Hero summary: task name + semantic status pill */}
                    <section className="tpd-hero" data-testid="task-properties-name">
                        <div className="tpd-hero-top">
                            <span className="tpd-kicker">{nameLabel}</span>
                            <div
                                className="tpd-status-pill"
                                data-testid="task-properties-status"
                                data-tone={statusTone}
                                title={`${statusHeading}: ${statusValue}`}
                            >
                                <span className="tpd-status-dot" aria-hidden="true" />
                                <span data-testid="task-properties-value-status">{statusValue}</span>
                            </div>
                        </div>
                        <div
                            className="tpd-task-name"
                            data-testid="task-properties-value-name"
                            title={nameValue}
                        >
                            {nameValue}
                        </div>
                    </section>

                    {/* Working directory with one-click copy & open */}
                    <section className="tpd-card" data-testid="task-properties-dir">
                        <div className="tpd-card-head">
                            <span className="tpd-kicker">
                                <svg className="tpd-kicker-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                    <path d="M2.25 4.25A1.5 1.5 0 0 1 3.75 2.75h2.7l1.35 1.5h4.45a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-8.5a1.5 1.5 0 0 1-1.5-1.5v-7.5Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
                                </svg>
                                {dirLabel}
                            </span>
                            {dirValue && (
                                <div className="tpd-dir-actions">
                                    <button
                                        type="button"
                                        className={`tpd-action-btn${dirCopied ? ' tpd-action-btn--copied' : ''}`}
                                        data-testid="task-properties-copy-dir"
                                        onClick={handleCopyDir}
                                        title={textForLang(lang, 'Copy path', '复制路径', '複製路徑')}
                                    >
                                        {dirCopied ? (
                                            <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                                <path d="M3.5 8.5 6.5 11.5 12.5 5" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
                                            </svg>
                                        ) : (
                                            <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                                <rect x="5.5" y="5.5" width="7.5" height="7.5" rx="1.5" stroke="currentColor" strokeWidth="1.35" />
                                                <path d="M10.5 5.5V4a1.5 1.5 0 0 0-1.5-1.5H4A1.5 1.5 0 0 0 2.5 4v5A1.5 1.5 0 0 0 4 10.5h1.5" stroke="currentColor" strokeWidth="1.35" />
                                            </svg>
                                        )}
                                        <span>{dirCopied ? textForLang(lang, 'Copied', '已复制', '已複製') : textForLang(lang, 'Copy', '复制', '複製')}</span>
                                    </button>
                                    <button
                                        type="button"
                                        className="tpd-action-btn"
                                        data-testid="task-properties-open-dir"
                                        onClick={handleOpenDir}
                                        title={textForLang(lang, 'Open folder', '打开目录', '開啟目錄')}
                                    >
                                        <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                            <path d="M6.5 3.5H4A1.5 1.5 0 0 0 2.5 5v7A1.5 1.5 0 0 0 4 13.5h7a1.5 1.5 0 0 0 1.5-1.5V9.5M9.5 2.5h4v4M13.5 2.5 7.5 8.5" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
                                        </svg>
                                        <span>{textForLang(lang, 'Open', '打开', '開啟')}</span>
                                    </button>
                                </div>
                            )}
                        </div>
                        <div
                            className={`tpd-path-well${dirValue ? '' : ' tpd-path-well--empty'}`}
                            data-testid="task-properties-value-dir"
                            title={dirValue || undefined}
                        >
                            {dirValue || '—'}
                        </div>
                    </section>

                    {/* Token consumption card with inline breakdown */}
                    <section className="tpd-card" data-testid="task-properties-tokens">
                        <div className="tpd-card-head">
                            <span className="tpd-kicker" title={tokenHint}>
                                <svg className="tpd-kicker-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                    <path d="M8 2.25 9.65 6.1 13.75 7.75 9.65 9.4 8 13.25 6.35 9.4 2.25 7.75 6.35 6.1 8 2.25Z" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
                                </svg>
                                {tokensLabel}
                            </span>
                            {tokenModeBadge && <span className="tpd-token-badge">{tokenModeBadge}</span>}
                        </div>
                        <div
                            className={`tpd-token-value${isCountingTokens ? ' tpd-token-value--muted' : ''}`}
                            data-testid="task-properties-value-tokens"
                            title={tokenHint}
                        >
                            {tokenValue}
                        </div>
                        {tokenBreakdownItems.length > 0 && (
                            <div className="tpd-token-breakdown" data-testid="task-properties-token-breakdown">
                                {tokenBreakdownItems.map(item => (
                                    <span key={item.key} className="tpd-token-chip">
                                        <span className="tpd-token-chip-label">{item.label}</span>
                                        <span className="tpd-token-chip-value">{item.value}</span>
                                    </span>
                                ))}
                            </div>
                        )}
                        {tokenUsage && !tokenUsage.exact && (
                            <p className="tpd-token-note">
                                {textForLang(
                                    lang,
                                    'Estimated from conversation transcript (excludes input context & tool output).',
                                    '按会话记录估算，不含输入上下文与工具输出。',
                                    '按會話記錄估算，不含輸入上下文與工具輸出。',
                                )}
                            </p>
                        )}
                    </section>

                    {/* Timestamps side-by-side */}
                    <div className="tpd-time-grid">
                        <section className="tpd-card tpd-time-card" data-testid="task-properties-created">
                            <span className="tpd-kicker">
                                <svg className="tpd-kicker-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                    <rect x="2.25" y="3.25" width="11.5" height="10.5" rx="2" stroke="currentColor" strokeWidth="1.35" />
                                    <path d="M5.25 2v2.25M10.75 2v2.25M2.5 6.75h11" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
                                </svg>
                                {createdLabel}
                            </span>
                            <span className="tpd-time-value" data-testid="task-properties-value-created">
                                {createdValue}
                            </span>
                        </section>

                        <section className="tpd-card tpd-time-card" data-testid="task-properties-last-run">
                            <span className="tpd-kicker">
                                <svg className="tpd-kicker-icon" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                    <circle cx="8" cy="8" r="5.75" stroke="currentColor" strokeWidth="1.35" />
                                    <path d="M8 4.75V8.2l2.35 1.4" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
                                </svg>
                                {lastRunLabel}
                            </span>
                            <span className="tpd-time-value" data-testid="task-properties-value-last-run">
                                {lastRunValue}
                            </span>
                        </section>
                    </div>
                </div>

                <div className="tpd-footer">
                    <span className="tpd-shortcut-hint">
                        <kbd className="tpd-kbd">Esc</kbd>
                        <span>{closeLabel}</span>
                    </span>
                    <button
                        type="button"
                        className="btn-secondary tpd-footer-btn"
                        data-testid="task-properties-ok"
                        onClick={onClose}
                    >
                        {closeLabel}
                    </button>
                </div>
            </div>
        </div>,
        document.body,
    );
}

/**
 * Centered read-only properties dialog for one task-list row ("属性" in the
 * row's menu). Everything except the token figure comes straight from the row
 * record; tokens come from the backend's persisted per-task cumulative counter
 * (falling back to a transcript estimate labeled 估算 only for legacy tasks
 * that predate per-task accounting). Shows "—" on failure rather than inventing
 * a number.
 */
export function TaskPropertiesDialog({ open, lang, themeMode, task, onClose }: TaskPropertiesDialogProps) {
    if (!open || !task) return null;
    return (
        <TaskPropertiesDialogContent
            lang={lang}
            themeMode={themeMode}
            task={task}
            onClose={onClose}
        />
    );
}
