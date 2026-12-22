import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import {
    DeleteMBotKnowledgeSource,
    ImportMBotKnowledgeDirectory,
    ImportMBotKnowledgeDocuments,
    ImportMBotKnowledgeText,
    ListMBotKnowledge,
    SelectKnowledgeDirectory,
    SelectKnowledgeFiles,
    SelectMBotKnowledgeImages,
} from '../../../wailsjs/go/main/App';

type KnowledgeMode = 'directory' | 'document' | 'text';

type KnowledgeSource = {
    id: string;
    title: string;
    kind: string;
    status: string;
    updated_at: string;
};

type KnowledgeLibrary = {
    sources: KnowledgeSource[];
    truncated: boolean;
    total: number;
};

type ImportResult = {
    imported: number;
    skipped: number;
    failed: number;
    notes?: string[];
};

/** 反馈条的三态：成功绿（--ok）、校验黄（__note）、异常红（__notice 本体）。 */
type NoticeKind = '' | 'ok' | 'note' | 'error';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        hint: L(
            'One library for this account. Every MBot you own can search it.',
            '这个知识库属于当前账号，你的每个 MBot 都能检索。',
            '這個知識庫屬於目前帳號，你的每個 MBot 都能檢索。'),
        importSection: L('Import', '导入', '匯入'),
        directory: L('Folder', '整个目录', '整個目錄'),
        directoryHint: L('Documents and pictures in the folder', '文件夹里的文档和图片', '資料夾裡的文件和圖片'),
        document: L('Documents', '单个文档', '單個文件'),
        documentHint: L('One or more files', '一份或多份文件', '一份或多份文件'),
        text: L('Text', '文本', '文字'),
        textHint: L('Text, or text with pictures', '纯文本，或文本加图片', '純文字，或文字加圖片'),
        chooseFolder: L('Choose folder', '选择文件夹', '選擇資料夾'),
        chooseFiles: L('Choose documents', '选择文档', '選擇文件'),
        addImages: L('Add pictures', '添加图片', '加入圖片'),
        titlePlaceholder: L('Title (optional)', '标题（可选）', '標題（可選）'),
        textPlaceholder: L('Write the note to import', '写下要导入的文字', '寫下要匯入的文字'),
        import: L('Import', '导入', '匯入'),
        importing: L('Importing…', '导入中…', '匯入中…'),
        library: L('In the library', '库里已有', '庫裡已有'),
        refresh: L('Refresh', '刷新', '重新整理'),
        loading: L('Loading…', '加载中…', '載入中…'),
        emptyTitle: L('Library is empty', '库还是空的', '庫還是空的'),
        empty: L('Nothing here yet. Import a folder, a document, or a note.', '还没有内容。可以导入整个目录、单个文档，或一段文字。', '還沒有內容。可以匯入整個目錄、單個文件，或一段文字。'),
        truncated: L('The list is only part of the library.', '这里只列出了库里的一部分。', '這裡只列出了庫裡的一部分。'),
        remove: L('Remove', '移除', '移除'),
        confirmRemove: L('Remove', '确认移除', '確認移除'),
        cancel: L('Cancel', '取消', '取消'),
        close: L('Close', '关闭', '關閉'),
        noFolder: L('Choose a folder first.', '先选择一个文件夹。', '先選擇一個資料夾。'),
        noFiles: L('Choose a document first.', '先选择文档。', '先選擇文件。'),
        noText: L('Write some text, or add a picture.', '写一段文字，或加上图片。', '寫一段文字，或加上圖片。'),
        done: L('Imported {imported}, skipped {skipped}, failed {failed}.', '导入 {imported}，跳过 {skipped}，失败 {failed}。', '匯入 {imported}，略過 {skipped}，失敗 {failed}。'),
        loadFailed: L('Unable to load the library.', '知识库加载失败。', '知識庫載入失敗。'),
        kinds: {
            text: L('Text', '文本', '文字'),
            image: L('Picture', '图片', '圖片'),
            url: L('Link', '链接', '連結'),
            file: L('Document', '文档', '文件'),
            document: L('Document', '文档', '文件'),
        } as Record<string, string>,
        folderSkip: L(
            'Hidden files, node_modules, vendor and dist are left out. A file over 50MB is skipped.',
            '隐藏文件、node_modules、vendor、dist 不会导入。超过 50MB 的文件会跳过。',
            '隱藏檔、node_modules、vendor、dist 不會匯入。超過 50MB 的檔案會略過。'),
    };
}

function baseName(path: string): string {
    const parts = path.split(/[/\\]/);
    return parts[parts.length - 1] || path;
}

const knowledgeSourceDateFormatter = new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
});

/** 行尾的更新时间：无效/空串不渲染（老库里可能有没带时间的源）。 */
function sourceTime(value: string): string {
    if (!value) return '';
    const parsed = new Date(value);
    return Number.isNaN(parsed.getTime()) ? '' : knowledgeSourceDateFormatter.format(parsed);
}

function kindLabel(lang: string, kind: string): string {
    const table = words(lang).kinds;
    return table[kind] || kind || table.document;
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
};

/** 导入模式卡的 14px 线性图标，语言对齐 bot-settings-tabs__icon（14px、
 * stroke currentColor）：颜色默认次级灰，选中卡上跟着主题色走。 */
const modeIcons: Record<KnowledgeMode, ReactNode> = {
    directory: (
        <svg className="bot-knowledge__mode-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M2 13V4.5A1.5 1.5 0 0 1 3.5 3h3.4l1.4 1.8h4.2A1.5 1.5 0 0 1 14 6.3V13z" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    ),
    document: (
        <svg className="bot-knowledge__mode-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M3.5 2.5h5.8l2.7 2.7V13a.5.5 0 0 1-.5.5H3.5a.5.5 0 0 1-.5-.5V3a.5.5 0 0 1 .5-.5Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
            <path d="M9 3v2.7h2.7" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
        </svg>
    ),
    text: (
        <svg className="bot-knowledge__mode-icon" width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M2.5 4h11M2.5 8h11M2.5 12h6.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
        </svg>
    ),
};

/**
 * Account-level knowledge for MBot. The library is the one MaClawSrv store
 * every MBot of this user already searches. A folder is read on this
 * computer and uploaded; the remote service never receives a local path.
 *
 * Layout is two columns (bot-llm-dialog--kb, 720px): the left column is the
 * import flow (mode cards → picker/form → import button → feedback), the
 * right column is the library (total count, rows with kind pill + update
 * time, two-step remove). The columns wrap back to one when the viewport
 * is narrow.
 */
export function BotKnowledgeSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [mode, setMode] = useState<KnowledgeMode>('directory');
    const [folder, setFolder] = useState('');
    const [files, setFiles] = useState<string[]>([]);
    const [title, setTitle] = useState('');
    const [text, setText] = useState('');
    const [images, setImages] = useState<string[]>([]);
    const [library, setLibrary] = useState<KnowledgeLibrary | null>(null);
    const [loading, setLoading] = useState(true);
    const [busy, setBusy] = useState(false);
    const [notice, setNotice] = useState('');
    const [noticeKind, setNoticeKind] = useState<NoticeKind>('');
    const [pendingDelete, setPendingDelete] = useState('');
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !busy });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!busy) onClose(); } });

    const say = (message: string, kind: NoticeKind) => {
        setNotice(message);
        setNoticeKind(kind);
    };

    const load = () => {
        setLoading(true);
        ListMBotKnowledge()
            .then(next => {
                const view = next as KnowledgeLibrary | null;
                setLibrary(view && Array.isArray(view.sources) ? view : { sources: [], truncated: false, total: 0 });
            })
            .catch((error: unknown) => {
                say(error instanceof Error && error.message ? error.message : w.loadFailed, 'error');
            })
            .finally(() => setLoading(false));
    };

    useEffect(() => {
        load();
        // The library is read once when the tab opens.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    const report = (result: ImportResult) => {
        const line = w.done
            .replaceAll('{imported}', String(result.imported || 0))
            .replaceAll('{skipped}', String(result.skipped || 0))
            .replaceAll('{failed}', String(result.failed || 0));
        const extra = (result.notes || []).filter(Boolean).slice(0, 4);
        say(extra.length ? `${line} ${extra.join(' ')}` : line, (result.failed || 0) === 0 ? 'ok' : 'error');
        if ((result.failed || 0) === 0) {
            if (mode === 'text') {
                setText('');
                setTitle('');
                setImages([]);
            }
        }
        load();
    };

    const run = async (work: () => Promise<ImportResult>) => {
        if (busy) return;
        setBusy(true);
        setNotice('');
        setNoticeKind('');
        try {
            report(await work());
        } catch (error) {
            say(error instanceof Error && error.message ? error.message : w.loadFailed, 'error');
        } finally {
            setBusy(false);
        }
    };

    const importNow = () => {
        if (mode === 'directory') {
            if (!folder) {
                say(w.noFolder, 'note');
                return;
            }
            void run(() => ImportMBotKnowledgeDirectory(folder) as Promise<ImportResult>);
            return;
        }
        if (mode === 'document') {
            if (files.length === 0) {
                say(w.noFiles, 'note');
                return;
            }
            void run(() => ImportMBotKnowledgeDocuments(files) as Promise<ImportResult>);
            return;
        }
        if (!text.trim() && images.length === 0) {
            say(w.noText, 'note');
            return;
        }
        void run(() => ImportMBotKnowledgeText(title, text, images) as Promise<ImportResult>);
    };

    const remove = async (id: string) => {
        if (pendingDelete !== id) {
            setPendingDelete(id);
            return;
        }
        setPendingDelete('');
        setBusy(true);
        setNotice('');
        setNoticeKind('');
        try {
            await DeleteMBotKnowledgeSource(id);
            load();
        } catch (error) {
            say(error instanceof Error && error.message ? error.message : w.loadFailed, 'error');
        } finally {
            setBusy(false);
        }
    };

    const sources = library?.sources ?? [];
    const total = library?.total ?? 0;
    const noticeClass = noticeKind === 'ok'
        ? 'bot-llm-dialog__notice--ok'
        : noticeKind === 'note'
            ? 'bot-llm-dialog__note'
            : 'bot-llm-dialog__notice';

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog bot-llm-dialog--kb" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-knowledge-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={busy} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    <div className="bot-kb__layout">
                        <section className="bot-kb__import">
                            <h4 className="bot-llm-dialog__section">{w.importSection}</h4>
                            <p className="bot-llm-dialog__hint">{w.hint}</p>
                            <div className="bot-knowledge__modes" role="radiogroup" aria-label={w.importSection}>
                                {([
                                    ['directory', w.directory, w.directoryHint],
                                    ['document', w.document, w.documentHint],
                                    ['text', w.text, w.textHint],
                                ] as const).map(([id, name, hint]) => (
                                    <label key={id} className={`bot-llm-dialog__option${mode === id ? ' is-selected' : ''}`}>
                                        <span className="bot-llm-dialog__radio">
                                            {modeIcons[id]}
                                            <input
                                                type="radio"
                                                name="mbot-knowledge-mode"
                                                checked={mode === id}
                                                disabled={busy}
                                                data-testid={`bot-knowledge-mode-${id}`}
                                                onChange={() => { setMode(id); setNotice(''); setNoticeKind(''); }}
                                            />
                                            {name}
                                        </span>
                                        <p className="bot-llm-dialog__hint">{hint}</p>
                                    </label>
                                ))}
                            </div>

                            {mode === 'directory' ? (
                                <div className="bot-knowledge__pick bot-kb__zone">
                                    <button type="button" className="btn-secondary" disabled={busy} data-testid="bot-knowledge-pick-folder" onClick={() => {
                                        void Promise.resolve(SelectKnowledgeDirectory()).then(path => { if (path) setFolder(path); });
                                    }}>{w.chooseFolder}</button>
                                    <span className="bot-knowledge__pick-name" title={folder}>{folder || w.folderSkip}</span>
                                </div>
                            ) : null}

                            {mode === 'document' ? (
                                <div className="bot-knowledge__pick bot-kb__zone">
                                    <button type="button" className="btn-secondary" disabled={busy} data-testid="bot-knowledge-pick-files" onClick={() => {
                                        void Promise.resolve(SelectKnowledgeFiles()).then(picked => {
                                            if (picked && picked.length) setFiles([...new Set(picked)]);
                                        });
                                    }}>{w.chooseFiles}</button>
                                    {files.length ? (
                                        <span className="bot-knowledge__chips bot-kb__zone-files">
                                            {files.map((path, index) => (
                                                <span className="bot-knowledge__chip" key={path}>
                                                    {baseName(path)}
                                                    <button type="button" className="bot-knowledge__chip-x" aria-label={w.remove} data-testid={`bot-knowledge-chip-x-${index}`} onClick={() => setFiles(files.filter(p => p !== path))}>
                                                        <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 2l6 6M8 2l-6 6" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                                                    </button>
                                                </span>
                                            ))}
                                        </span>
                                    ) : null}
                                </div>
                            ) : null}

                            {mode === 'text' ? (
                                <>
                                    <input
                                        className="form-input"
                                        value={title}
                                        disabled={busy}
                                        placeholder={w.titlePlaceholder}
                                        aria-label={w.titlePlaceholder}
                                        data-testid="bot-knowledge-title"
                                        onChange={event => setTitle(event.target.value)}
                                    />
                                    <textarea
                                        className="form-input bot-knowledge__text"
                                        value={text}
                                        disabled={busy}
                                        placeholder={w.textPlaceholder}
                                        aria-label={w.textPlaceholder}
                                        data-testid="bot-knowledge-text"
                                        onChange={event => setText(event.target.value)}
                                    />
                                    <div className="bot-knowledge__pick bot-kb__zone">
                                        <button type="button" className="btn-secondary" disabled={busy} data-testid="bot-knowledge-pick-images" onClick={() => {
                                            void Promise.resolve(SelectMBotKnowledgeImages()).then(picked => {
                                                if (picked && picked.length) setImages([...new Set(picked)]);
                                            });
                                        }}>{w.addImages}</button>
                                        {images.length ? (
                                            <span className="bot-knowledge__chips">
                                                {images.map(path => (
                                                    <span className="bot-knowledge__chip" key={path}>
                                                        {baseName(path)}
                                                        <button type="button" className="bot-knowledge__chip-x" aria-label={w.remove} onClick={() => setImages(images.filter(p => p !== path))}>
                                                            <svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 2l6 6M8 2l-6 6" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                                                        </button>
                                                    </span>
                                                ))}
                                            </span>
                                        ) : null}
                                    </div>
                                </>
                            ) : null}

                            <div className="bot-knowledge__actions">
                                <button type="button" className="btn-primary" disabled={busy} data-testid="bot-knowledge-import" onClick={importNow}>
                                    {busy ? w.importing : w.import}
                                </button>
                            </div>
                            {notice ? <p className={noticeClass} data-testid="bot-knowledge-notice" role="status">{notice}</p> : null}
                        </section>

                        <section className="bot-kb__library">
                            <h4 className="bot-llm-dialog__section">
                                <span>
                                    {w.library}
                                    {total > 0 ? <span className="bot-kb__count" data-testid="bot-kb-count">{total}</span> : null}
                                </span>
                                <button type="button" className="btn-secondary" disabled={busy || loading} onClick={load}>{w.refresh}</button>
                            </h4>
                            {loading && !library ? <p className="bot-llm-dialog__hint">{w.loading}</p> : null}
                            {library?.truncated ? <p className="bot-llm-dialog__hint">{w.truncated}</p> : null}
                            {library && sources.length === 0 && !loading ? (
                                <div className="bot-kb__empty" data-testid="bot-knowledge-empty">
                                    <svg width="26" height="26" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                                        <path d="M2 13V4.5A1.5 1.5 0 0 1 3.5 3h3.4l1.4 1.8h4.2A1.5 1.5 0 0 1 14 6.3V13z" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
                                    </svg>
                                    <strong>{w.emptyTitle}</strong>
                                    <p>{w.empty}</p>
                                </div>
                            ) : null}
                            {sources.length ? (
                                <ul className="bot-knowledge__list" data-testid="bot-knowledge-list">
                                    {sources.map(source => {
                                        const time = sourceTime(source.updated_at);
                                        return (
                                            <li className="bot-knowledge__row" key={source.id}>
                                                <span className="bot-knowledge__name" title={source.title || source.id}>{source.title || source.id}</span>
                                                <span className="bot-knowledge__kind">{kindLabel(lang, source.kind)}</span>
                                                {time ? <span className="bot-knowledge__time" data-testid={`bot-knowledge-time-${source.id}`}>{time}</span> : null}
                                                {pendingDelete === source.id ? (
                                                    <>
                                                        <button type="button" className="bot-knowledge__row-btn" disabled={busy} onClick={() => setPendingDelete('')}>{w.cancel}</button>
                                                        <button type="button" className="bot-knowledge__row-btn bot-knowledge__row-btn--danger" disabled={busy} data-testid={`bot-knowledge-confirm-${source.id}`} onClick={() => void remove(source.id)}>{w.confirmRemove}</button>
                                                    </>
                                                ) : (
                                                    <button type="button" className="bot-knowledge__row-btn" disabled={busy} data-testid={`bot-knowledge-delete-${source.id}`} onClick={() => void remove(source.id)}>{w.remove}</button>
                                                )}
                                            </li>
                                        );
                                    })}
                                </ul>
                            ) : null}
                        </section>
                    </div>
                </div>
            </div>
        </div>
    );
}
