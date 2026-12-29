import { useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { localizedStyleLabel, localizedStyleSummary } from '../ai/pptStyleChoice';
import { localizeText } from '../../i18n';
import './PPTStylesSettingsPanel.css';

export type PPTStyleCard = {
    id: string;
    label: string;
    summary: string;
    keywords?: string[];
    builtin: boolean;
    cover_dark?: boolean;
    preview_url?: string;
};

type PPTStyleBridge = {
    ListPPTStyles?: () => Promise<PPTStyleCard[]>;
    ListPPTStyleChoices?: () => Promise<PPTStyleCard[]>;
    PPTStylePreview?: (id: string, lang: string) => Promise<string>;
    GeneratePPTStyle: (request: string, lang: string) => Promise<PPTStyleCard>;
    RenamePPTStyle?: (id: string, label: string) => Promise<PPTStyleCard>;
    DeletePPTStyle: (id: string) => Promise<void>;
    SelectPPTStyleImportFile?: () => Promise<string>;
    ImportPPTStyle?: (path: string, lang: string) => Promise<PPTStyleCard>;
};

function pptStyleBridge(): PPTStyleBridge | null {
    const app = (window as unknown as { go?: { main?: { App?: PPTStyleBridge } } }).go?.main?.App;
    if (!app?.GeneratePPTStyle || !app.DeletePPTStyle) return null;
    if (!app.ListPPTStyleChoices && !app.ListPPTStyles) return null;
    return app;
}

export function PPTStylesSettingsPanel({ lang }: { lang: string }) {
    const t = (en: string, zhHans: string, zhHant: string) => localizeText(lang, en, zhHans, zhHant);
    const [styles, setStyles] = useState<PPTStyleCard[]>([]);
    const [request, setRequest] = useState('');
    const [loading, setLoading] = useState(true);
    const [busy, setBusy] = useState<'generate' | 'import' | 'rename' | ''>('');
    const [renamingId, setRenamingId] = useState<string | null>(null);
    const [renameDraft, setRenameDraft] = useState('');
    const [importStage, setImportStage] = useState<string>('');
    const [importElapsedSec, setImportElapsedSec] = useState<number>(0);
    const [error, setError] = useState('');
    const refreshTicket = useRef(0);
    const loadedOnce = useRef(false);
    const previewLang = useRef(lang);
    const stylesRef = useRef<PPTStyleCard[]>([]);
    const mountedRef = useRef(true);
    const importOffRef = useRef<(() => void) | null>(null);
    stylesRef.current = styles;

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            if (importOffRef.current) {
                importOffRef.current();
                importOffRef.current = null;
            }
        };
    }, []);

    useEffect(() => {
        if (busy !== 'import') {
            setImportElapsedSec(0);
            return;
        }
        const startedAt = Date.now();
        const timer = window.setInterval(() => {
            if (mountedRef.current) {
                setImportElapsedSec(Math.floor((Date.now() - startedAt) / 1000));
            }
        }, 1000);
        return () => window.clearInterval(timer);
    }, [busy]);

    const importStageText = (stage: string) => {
        const base = (() => {
            switch (stage) {
                case 'parsing':
                    return t('Parsing slides…', '正在解析 PPT 结构…', '正在解析 PPT 結構…');
                case 'analyzing':
                    return t('Analyzing layout slots…', '正在识别版式槽位…', '正在識別版式槽位…');
                case 'saving':
                    return t('Saving template…', '正在保存模板…', '正在儲存模板…');
                default:
                    return t('Importing…', '正在导入…', '正在匯入…');
            }
        })();
        return importElapsedSec >= 3 ? `${base} (${importElapsedSec}s)` : base;
    };

    const loadSinglePreview = (id: string, targetLang: string) => {
        const bridge = pptStyleBridge();
        if (!bridge?.PPTStylePreview) return;
        const ticket = refreshTicket.current;
        void bridge.PPTStylePreview(id, targetLang).then((url) => {
            if (ticket !== refreshTicket.current || !url) return;
            setStyles((prev) => prev.map((item) => item.id === id ? { ...item, preview_url: url } : item));
        }).catch(() => {
            // The card stays visible without a cover.
        });
    };

    const refresh = async () => {
        const bridge = pptStyleBridge();
        if (!bridge) {
            setError(t('Style list is unavailable in this view.', '当前界面读不到风格列表。', '目前介面讀不到風格列表。'));
            setLoading(false);
            return;
        }
        const ticket = refreshTicket.current + 1;
        refreshTicket.current = ticket;
        if (!loadedOnce.current) setLoading(true);
        setError('');
        try {
            if (bridge.ListPPTStyleChoices) {
                const list = await bridge.ListPPTStyleChoices();
                if (ticket !== refreshTicket.current) return;
                const cards = Array.isArray(list) ? list : [];
                const keepCovers = previewLang.current === lang;
                previewLang.current = lang;
                setStyles((prev) => cards.map((card) => ({
                    ...card,
                    preview_url: keepCovers ? (card.preview_url || prev.find((item) => item.id === card.id)?.preview_url) : undefined,
                })));
                loadedOnce.current = true;
                setLoading(false);
                if (bridge.PPTStylePreview) {
                    const pending = cards.filter((card) => {
                        if (card.preview_url) return false;
                        if (!keepCovers) return true;
                        return !stylesRef.current.find((item) => item.id === card.id)?.preview_url;
                    });
                    let cursor = 0;
                    const worker = async () => {
                        while (cursor < pending.length) {
                            const card = pending[cursor];
                            cursor += 1;
                            if (!card || ticket !== refreshTicket.current) return;
                            try {
                                const url = await bridge.PPTStylePreview!(card.id, lang);
                                if (ticket !== refreshTicket.current) return;
                                setStyles((prev) => prev.map((item) => item.id === card.id ? { ...item, preview_url: url } : item));
                            } catch {
                                // The card stays visible without a cover.
                            }
                        }
                    };
                    await Promise.all([worker(), worker()]);
                }
                return;
            }
            const list = await bridge.ListPPTStyles!();
            if (ticket !== refreshTicket.current) return;
            setStyles(Array.isArray(list) ? list : []);
        } catch (err) {
            if (ticket !== refreshTicket.current) return;
            setError(err instanceof Error ? err.message : String(err || ''));
        } finally {
            if (ticket === refreshTicket.current) setLoading(false);
        }
    };

    useEffect(() => {
        void refresh();
    }, [lang]);

    const generate = async () => {
        const text = request.trim();
        if (!text || busy) return;
        const bridge = pptStyleBridge();
        if (!bridge) return;
        setBusy('generate');
        setError('');
        try {
            const created = await bridge.GeneratePPTStyle(text, lang);
            setRequest('');
            setStyles((prev) => {
                const rest = prev.filter((item) => item.id !== created.id);
                return [...rest, created];
            });
            await refresh();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err || ''));
        } finally {
            setBusy('');
        }
    };

    const importDeck = async () => {
        const bridge = pptStyleBridge();
        if (!bridge?.SelectPPTStyleImportFile || !bridge.ImportPPTStyle || busy) return;
        setError('');
        let picked = '';
        try {
            picked = await bridge.SelectPPTStyleImportFile();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err || ''));
            return;
        }
        if (!picked) return;
        setBusy('import');
        setImportStage('parsing');
        let off: (() => void) | undefined;
        try {
            if (typeof EventsOn === 'function') {
                off = EventsOn('ppt-import:progress', (payload: { stage?: string } | undefined) => {
                    if (mountedRef.current && payload?.stage) setImportStage(payload.stage);
                });
                importOffRef.current = off || null;
            }
        } catch {
            // Progress events are best-effort.
        }
        try {
            const created = await bridge.ImportPPTStyle(picked, lang);
            if (!mountedRef.current) return;
            setStyles((prev) => {
                const rest = prev.filter((item) => item.id !== created.id);
                return [...rest, created];
            });
            if (!created.preview_url) {
                if (bridge.PPTStylePreview) {
                    loadSinglePreview(created.id, lang);
                } else {
                    void refresh();
                }
            }
        } catch (err) {
            if (mountedRef.current) {
                setError(err instanceof Error ? err.message : String(err || ''));
            }
        } finally {
            if (typeof off === 'function') off();
            if (importOffRef.current === off) importOffRef.current = null;
            if (mountedRef.current) {
                setImportStage('');
                setBusy('');
            }
        }
    };

    const remove = async (id: string) => {
        const bridge = pptStyleBridge();
        if (!bridge || busy) return;
        setBusy('generate');
        setError('');
        try {
            await bridge.DeletePPTStyle(id);
            setStyles((prev) => prev.filter((item) => item.id !== id));
            if (renamingId === id) {
                setRenamingId(null);
                setRenameDraft('');
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err || ''));
        } finally {
            setBusy('');
        }
    };

    const startRename = (style: PPTStyleCard) => {
        if (busy || style.builtin) return;
        setError('');
        setRenamingId(style.id);
        setRenameDraft(style.label || '');
    };

    const cancelRename = () => {
        setRenamingId(null);
        setRenameDraft('');
    };

    const commitRename = async (id: string) => {
        const bridge = pptStyleBridge();
        if (!bridge?.RenamePPTStyle || busy) return;
        const nextLabel = renameDraft.trim();
        if (!nextLabel) {
            setError(t('Please enter a template name.', '请输入模板名称。', '請輸入範本名稱。'));
            return;
        }
        const current = styles.find((item) => item.id === id);
        if (current && current.label.trim() === nextLabel) {
            cancelRename();
            return;
        }
        setBusy('rename');
        setError('');
        try {
            const updated = await bridge.RenamePPTStyle(id, nextLabel);
            if (!mountedRef.current) return;
            setStyles((prev) => prev.map((item) => item.id === id ? { ...item, label: updated.label || nextLabel } : item));
            setRenamingId(null);
            setRenameDraft('');
            if (bridge.PPTStylePreview) {
                loadSinglePreview(id, lang);
            }
        } catch (err) {
            if (mountedRef.current) {
                setError(err instanceof Error ? err.message : String(err || ''));
            }
        } finally {
            if (mountedRef.current) setBusy('');
        }
    };

    return (
        <section className="ppt-styles" data-testid="ppt-styles-panel">
            <header className="ppt-styles-head">
                <h2>{t('PPT Styles', 'PPT 风格', 'PPT 風格')}</h2>
                <p>
                    {t(
                        'These styles are available while making a deck. Name one, or let the purpose pick it. A generated style is saved here and can be cited the same way. After you import a PPT, a later deck keeps the cover and page backgrounds and the logo; the session, speaker, title and body are what change.',
                        '制作 PPT 时可以直接点名这些风格，也可以按用途自动选用。按描述生成的风格会保存在这里，之后同样可以引用。导入一份现成的 PPT 之后，以后用这个模板做新 PPT 时，封面和内页的背景图、logo 还在，换掉的是专场、讲者、题目和正文。',
                        '製作 PPT 時可以直接點名這些風格，也可以按用途自動選用。按描述生成的風格會保存在這裡，之後同樣可以引用。匯入一份現成的 PPT 之後，以後用這個模板做新 PPT 時，封面和內頁的背景圖、logo 還在，換掉的是專場、講者、題目和正文。',
                    )}
                </p>
            </header>

            {error ? <p className="ppt-styles-error" role="alert">{error}</p> : null}

            {loading && styles.length === 0 ? (
                <p className="ppt-styles-status" role="status">{t('Loading styles…', '正在加载风格…', '正在載入風格…')}</p>
            ) : (
                <ul className="ppt-styles-grid">
                    {styles.map((style) => (
                        <li key={style.id} className="ppt-style-card" data-testid="ppt-style-card">
                            {style.preview_url ? (
                                <img src={style.preview_url} alt={t(`${localizedStyleLabel(style, lang)} preview`, `${localizedStyleLabel(style, lang)} 预览`, `${localizedStyleLabel(style, lang)} 預覽`)} />
                            ) : (
                                <div className="ppt-style-missing" aria-hidden="true" />
                            )}
                            <div className="ppt-style-meta">
                                <div className="ppt-style-title-row">
                                    {!style.builtin && renamingId === style.id ? (
                                        <form
                                            className="ppt-style-rename-form"
                                            onSubmit={(event) => {
                                                event.preventDefault();
                                                void commitRename(style.id);
                                            }}
                                        >
                                            <input
                                                type="text"
                                                className="ppt-style-rename-input"
                                                data-testid={`ppt-style-rename-input-${style.id}`}
                                                aria-label={t('Template name', '模板名称', '範本名稱')}
                                                value={renameDraft}
                                                maxLength={16}
                                                autoFocus
                                                disabled={busy !== ''}
                                                onChange={(event) => setRenameDraft(event.target.value)}
                                                onKeyDown={(event) => {
                                                    if (event.nativeEvent.isComposing || event.keyCode === 229) {
                                                        if (event.key === 'Enter') event.preventDefault();
                                                        return;
                                                    }
                                                    if (event.key === 'Escape') {
                                                        event.preventDefault();
                                                        cancelRename();
                                                    }
                                                }}
                                            />
                                            <button type="submit" className="btn-primary ppt-style-rename-save" disabled={busy !== '' || renameDraft.trim() === ''}>
                                                {t('Save', '保存', '儲存')}
                                            </button>
                                            <button type="button" className="btn-secondary ppt-style-rename-cancel" disabled={busy !== ''} onClick={cancelRename}>
                                                {t('Cancel', '取消', '取消')}
                                            </button>
                                        </form>
                                    ) : (
                                        <strong>{localizedStyleLabel(style, lang)}</strong>
                                    )}
                                    <span className="ppt-style-badge">{style.builtin ? t('Built-in', '内置', '內置') : t('Custom', '自定义', '自訂')}</span>
                                </div>
                                <p>{localizedStyleSummary(style, lang)}</p>
                                <code>{style.id}</code>
                                {!style.builtin ? (
                                    <div className="ppt-style-card-actions">
                                        {pptStyleBridge()?.RenamePPTStyle && renamingId !== style.id ? (
                                            <button
                                                type="button"
                                                className="btn-secondary ppt-style-rename"
                                                data-testid={`ppt-style-rename-${style.id}`}
                                                onClick={() => startRename(style)}
                                                disabled={busy !== ''}
                                            >
                                                {t('Rename', '改名', '改名')}
                                            </button>
                                        ) : null}
                                        <button type="button" className="btn-secondary ppt-style-delete" onClick={() => { void remove(style.id); }} disabled={busy !== ''}>
                                            {t('Delete', '删除', '刪除')}
                                        </button>
                                    </div>
                                ) : null}
                            </div>
                        </li>
                    ))}
                </ul>
            )}

            <form
                className="ppt-styles-create"
                onSubmit={(event) => {
                    event.preventDefault();
                    void generate();
                }}
            >
                <label htmlFor="ppt-style-request">{t('Describe a style', '描述想要的风格', '描述想要的風格')}</label>
                <textarea
                    id="ppt-style-request"
                    value={request}
                    onChange={(event) => setRequest(event.target.value)}
                    rows={3}
                    placeholder={t(
                        'For example: a dark cyber deck with magenta neon and cool gray paper',
                        '例如：深色赛博风，洋红霓虹，内容页用冷灰',
                        '例如：深色賽博風，洋紅霓虹，內容頁用冷灰',
                    )}
                />
                <div className="ppt-styles-actions">
                    <button type="submit" className="btn-primary" disabled={busy !== '' || request.trim() === ''}>
                        {busy === 'generate' ? t('Generating…', '正在生成…', '正在生成…') : t('Generate style', '生成风格', '生成風格')}
                    </button>
                    {pptStyleBridge()?.SelectPPTStyleImportFile && pptStyleBridge()?.ImportPPTStyle ? (
                        <button type="button" className="btn-secondary" data-testid="ppt-style-import" disabled={busy !== ''} onClick={() => { void importDeck(); }}>
                            {busy === 'import' ? importStageText(importStage) : t('Import from PPT', '从 PPT 导入', '從 PPT 匯入')}
                        </button>
                    ) : null}
                </div>
            </form>
        </section>
    );
}
