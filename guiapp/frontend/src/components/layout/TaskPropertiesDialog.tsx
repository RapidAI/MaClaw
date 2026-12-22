import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { GetTaskTokenUsage } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';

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

/**
 * Centered read-only properties dialog for one task-list row ("属性" in the
 * row's menu). Everything except the token figure comes straight from the row
 * record; tokens come from the backend's persisted per-task cumulative counter
 * (falling back to a transcript estimate labeled 估算 only for legacy tasks
 * that predate per-task accounting). Shows "—" on failure rather than inventing
 * a number.
 */
export function TaskPropertiesDialog({ open, lang, themeMode, task, onClose }: TaskPropertiesDialogProps) {
    const [tokenUsage, setTokenUsage] = useState<TaskTokenUsageState | null>(null);
    const [tokenUsageFailed, setTokenUsageFailed] = useState(false);
    const tokenUsageSeqRef = useRef(0);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);

    useEffect(() => {
        // Clearing on close (not on the next open) keeps a previous task's
        // figure from flashing for one frame when the same task reopens.
        if (!open) {
            setTokenUsage(null);
            setTokenUsageFailed(false);
            return;
        }
        const path = (task?.projectPath || '').trim();
        const seq = ++tokenUsageSeqRef.current;
        setTokenUsage(null);
        setTokenUsageFailed(false);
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
    }, [open, task?.projectPath]);

    useEffect(() => {
        if (!open) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || ('isComposing' in event && event.isComposing) || event.keyCode === 229) return;
            event.preventDefault();
            event.stopImmediatePropagation();
            onClose();
        };
        window.addEventListener('keydown', onKeyDown, true);
        return () => window.removeEventListener('keydown', onKeyDown, true);
    }, [onClose, open]);

    if (!open || !task) return null;

    const title = textForLang(lang, 'Task properties', '任务属性', '任務屬性');
    const dirLabel = textForLang(lang, 'Working directory', '工作目录', '工作目錄');
    const dirValue = String(task.workingDir || task.executionDir || task.projectPath || '').trim();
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

    const rows: Array<{ key: string; label: string; value: string; title?: string }> = [
        { key: 'name', label: textForLang(lang, 'Name', '名称', '名稱'), value: task.name || '—' },
        { key: 'dir', label: dirLabel, value: dirValue || '—', title: dirValue },
        { key: 'status', label: textForLang(lang, 'Status', '状态', '狀態'), value: task.statusLabel || '—' },
        { key: 'tokens', label: textForLang(lang, 'Consumed tokens', '已消耗 Token 数', '已消耗 Token 數'), value: tokenValue, title: tokenHint },
        { key: 'created', label: textForLang(lang, 'Created', '创建时间', '建立時間'), value: formatTaskDateTime(task.createdAt) },
        { key: 'last-run', label: textForLang(lang, 'Last run', '上次运行时间', '上次執行時間'), value: formatTaskDateTime(task.lastActivity || task.createdAt) },
    ];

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
                className="modal-content cwshare-dialog"
                role="dialog"
                aria-modal="true"
                aria-labelledby="task-properties-title"
                style={{ width: 'min(520px, calc(100vw - 48px))' }}
                {...dialogProps}
            >
                <div className="modal-header">
                    <h3 id="task-properties-title" className="cwshare-title">{title}</h3>
                    <button
                        type="button"
                        className="btn-close"
                        data-testid="task-properties-close"
                        aria-label={textForLang(lang, 'Close', '关闭', '關閉')}
                        onClick={onClose}
                    >X</button>
                </div>
                <div className="modal-body cwshare-body" style={{ gap: '10px' }}>
                    {rows.map(row => (
                        <div key={row.key} data-testid={`task-properties-${row.key}`} style={{ display: 'flex', flexDirection: 'column', gap: '3px' }}>
                            <span
                                className="cwshare-field-label"
                                style={{ marginBottom: 0 }}
                                title={row.key === 'tokens' ? tokenHint : undefined}
                            >{row.label}</span>
                            <span
                                data-testid={`task-properties-value-${row.key}`}
                                title={row.title || undefined}
                                style={{
                                    fontSize: '0.78rem',
                                    lineHeight: 1.45,
                                    color: 'var(--theme-text-primary)',
                                    wordBreak: row.key === 'dir' ? 'break-all' : 'break-word',
                                    whiteSpace: 'pre-wrap',
                                }}
                            >{row.value}</span>
                        </div>
                    ))}
                </div>
                <div className="modal-footer cwshare-footer">
                    <button type="button" className="btn-secondary" data-testid="task-properties-ok" onClick={onClose}>
                        {textForLang(lang, 'Close', '关闭', '關閉')}
                    </button>
                </div>
            </div>
        </div>,
        document.body,
    );
}
