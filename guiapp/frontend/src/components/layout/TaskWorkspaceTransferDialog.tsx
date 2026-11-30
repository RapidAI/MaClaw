import { useEffect, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { createPortal } from 'react-dom';
import { localizeText } from '../../i18n';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';

/** Same helper the task list uses, so "zh-CN"/"zh_CN"/"ZH" all resolve. */
const textForLang = localizeText;

const getPortalThemeMode = (themeMode?: string) => (
    themeMode || document.getElementById('App')?.getAttribute('data-ai-theme') || undefined
);
const getPortalDarkScheme = () => document.getElementById('App')?.getAttribute('data-ai-dark-scheme') || undefined;
const getPortalLightScheme = () => document.getElementById('App')?.getAttribute('data-ai-light-scheme') || undefined;

export type TaskTransferDirection = 'to-cloud' | 'to-local';

export type TaskTransferTarget =
    | { kind: 'cloud-agent'; keepSource: boolean }
    | { kind: 'local'; dir: string; keepSource: boolean };

export type TaskWorkspaceTransferDialogProps = {
    open: boolean;
    lang: string;
    themeMode?: string;
    direction: TaskTransferDirection;
    /** Title of the source task; also the title of the task created at the target. */
    taskName: string;
    /** Local folder chosen for a "转移到本地" transfer. */
    localDir?: string;
    /**
     * The source files are already gone, or the cloud Agent is already
     * deleted. "Keep the original" can no longer undo that.
     */
    keepLocked?: boolean;
    /** The chosen folder already received the files. A later pick must not move them. */
    dirLocked?: boolean;
    busy: boolean;
    error: string;
    onPickLocalDir?: () => void | Promise<void>;
    onConfirm: (target: TaskTransferTarget) => void | Promise<void>;
    onClose: () => void;
};

/** CJK labels wrap to one glyph when a flex row runs out of width. */
const nowrapActionStyle: CSSProperties = { flexShrink: 0, whiteSpace: 'nowrap' };

/** Chinese and English both need Enter to submit, but a live IME must not. */
const isImeComposing = (event: KeyboardEvent | ReactKeyboardEvent) =>
    ('nativeEvent' in event ? event.nativeEvent.isComposing : event.isComposing) ||
    ('keyCode' in event && event.keyCode === 229);

/**
 * Modal for converting a local task and a cloud Agent.
 *
 * "转移到云端" creates a cloud Agent. "转移到本地" needs a folder on this
 * computer. The checkbox decides whether the original task is kept: checked
 * copies the working-directory files, unchecked moves them and removes the
 * source only after that copy succeeds. The caller performs the transfer.
 */
export function TaskWorkspaceTransferDialog({
    open,
    lang,
    themeMode,
    direction,
    taskName,
    localDir = '',
    keepLocked = false,
    dirLocked = false,
    busy,
    error,
    onPickLocalDir,
    onConfirm,
    onClose,
}: TaskWorkspaceTransferDialogProps) {
    const toCloud = direction === 'to-cloud';
    const [keepSource, setKeepSource] = useState(true);
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });

    useEffect(() => {
        if (open) return;
        setKeepSource(true);
    }, [open]);

    useEffect(() => {
        if (!open) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || isImeComposing(event)) return;
            if (busy) return;
            event.preventDefault();
            event.stopImmediatePropagation();
            onClose();
        };
        window.addEventListener('keydown', onKeyDown, true);
        return () => window.removeEventListener('keydown', onKeyDown, true);
    }, [busy, onClose, open]);

    if (!open) return null;

    const keep = keepLocked ? false : keepSource;
    const title = toCloud
        ? textForLang(lang, `Move “${taskName}” to the cloud`, `转移到云端「${taskName}」`, `轉移到雲端「${taskName}」`)
        : textForLang(lang, `Move “${taskName}” to this computer`, `转移到本地「${taskName}」`, `轉移到本機「${taskName}」`);
    const hint = toCloud
        ? (keep
            ? textForLang(
                lang,
                'A cloud Agent with the same name is created, and the files in the working directory are copied into it. The original task stays.',
                '将创建同名云端 Agent，并把工作目录中的文件复制进去。原任务仍保留。',
                '將建立同名雲端 Agent，並把工作目錄中的檔案複製進去。原任務仍保留。',
            )
            : textForLang(
                lang,
                'A cloud Agent with the same name is created, and the files in the working directory are moved into it. The original task is removed from the list, and those files no longer stay on this computer.',
                '将创建同名云端 Agent，并把工作目录中的文件移动过去。原任务会从列表删除，这些文件不再留在本地。',
                '將建立同名雲端 Agent，並把工作目錄中的檔案移動過去。原任務會從清單刪除，這些檔案不再留在本機。',
            ))
        : (keep
            ? textForLang(
                lang,
                'A local task with the same name is created, and the files in the cloud working directory are copied into the chosen folder. The cloud task stays.',
                '将创建同名本地任务，并把云端工作目录中的文件复制到所选目录。云端任务仍保留。',
                '將建立同名本機任務，並把雲端工作目錄中的檔案複製到所選目錄。雲端任務仍保留。',
            )
            : textForLang(
                lang,
                'A local task with the same name is created, and the files in the cloud working directory are moved into the chosen folder. The cloud task and its files are deleted.',
                '将创建同名本地任务，并把云端工作目录中的文件移动到所选目录。云端任务及其文件会被删除。',
                '將建立同名本機任務，並把雲端工作目錄中的檔案移動到所選目錄。雲端任務及其檔案會被刪除。',
            ));
    const confirmLabel = !keep
        ? textForLang(lang, 'Move and delete the original', '移动并删除原任务', '移動並刪除原任務')
        : (toCloud
            ? textForLang(lang, 'Move to cloud', '转移到云端', '轉移到雲端')
            : textForLang(lang, 'Move to this computer', '转移到本地', '轉移到本機'));

    const confirm = () => {
        if (busy) return;
        if (toCloud) {
            void onConfirm({ kind: 'cloud-agent', keepSource: keep });
            return;
        }
        const dir = localDir.trim();
        if (!dir) return;
        void onConfirm({ kind: 'local', dir, keepSource: keep });
    };

    const confirmDisabled = busy || (!toCloud && !localDir.trim());

    return createPortal(
        <div
            className="modal-backdrop cwshare-backdrop"
            data-testid="task-transfer-dialog"
            data-direction={direction}
            data-ai-theme={getPortalThemeMode(themeMode)}
            data-ai-dark-scheme={getPortalDarkScheme()}
            data-ai-light-scheme={getPortalLightScheme()}
            {...backdropProps}
        >
            <div
                className="modal-content cwshare-dialog"
                role="dialog"
                aria-modal="true"
                aria-labelledby="task-transfer-title"
                {...dialogProps}
            >
                <div className="modal-header">
                    <h3 id="task-transfer-title" className="cwshare-title">{title}</h3>
                    <button
                        type="button"
                        className="btn-close"
                        data-testid="task-transfer-close"
                        aria-label={textForLang(lang, 'Close', '关闭', '關閉')}
                        disabled={busy}
                        onClick={onClose}
                    >X</button>
                </div>
                <div className="modal-body cwshare-body">
                    <div className="cwshare-hint" data-testid="task-transfer-hint">{hint}</div>

                    {toCloud ? null : (
                        <div>
                            <div className="cwshare-field-label">{textForLang(lang, 'Local folder', '本地目录', '本機目錄')}</div>
                            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                                <span
                                    data-testid="task-transfer-local-dir"
                                    className="cwshare-url"
                                    style={{ flex: '1 1 auto', minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                                >{localDir || textForLang(lang, 'No folder selected', '尚未选择目录', '尚未選擇目錄')}</span>
                                <button
                                    type="button"
                                    className="btn-secondary"
                                    data-testid="task-transfer-pick-dir"
                                    disabled={busy || dirLocked || !onPickLocalDir}
                                    style={nowrapActionStyle}
                                    onClick={() => {
                                        if (dirLocked) return;
                                        void onPickLocalDir?.();
                                    }}
                                >{textForLang(lang, 'Choose folder…', '选择目录…', '選擇目錄…')}</button>
                            </div>
                        </div>
                    )}

                    <label style={{ display: 'flex', alignItems: 'center', gap: '8px', marginTop: '4px' }}>
                        <input
                            type="checkbox"
                            data-testid="task-transfer-keep-source"
                            checked={keep}
                            disabled={busy || keepLocked}
                            onChange={event => {
                                if (keepLocked) return;
                                setKeepSource(event.target.checked);
                            }}
                        />
                        <span>{textForLang(lang, 'Keep the original task', '保留原任务', '保留原任務')}</span>
                    </label>

                    {error ? <div role="alert" data-testid="task-transfer-error" className="cwshare-alert cwshare-alert--error">{error}</div> : null}
                </div>
                <div className="modal-footer cwshare-footer">
                    <button type="button" className="btn-secondary" data-testid="task-transfer-cancel" disabled={busy} onClick={onClose}>
                        {textForLang(lang, 'Cancel', '取消', '取消')}
                    </button>
                    <button type="button" className="btn-primary" data-testid="task-transfer-confirm" disabled={confirmDisabled} onClick={confirm}>
                        {busy ? textForLang(lang, 'Moving…', '正在转移…', '正在轉移…') : confirmLabel}
                    </button>
                </div>
            </div>
        </div>,
        document.body,
    );
}
