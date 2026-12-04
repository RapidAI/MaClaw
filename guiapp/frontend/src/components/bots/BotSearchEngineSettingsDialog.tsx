import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { BrowserOpenURL } from '../../../wailsjs/runtime';
import { useSafeBackdropDismiss } from '../../hooks/useSafeBackdropDismiss';
import { useModalFocusTrap } from '../../hooks/useModalFocusTrap';
import { localizeText } from '../../i18n';
import { GetBotSearchEngines, SetBotSearchEngines } from '../../../wailsjs/go/main/App';
import { main } from '../../../wailsjs/go/models';

type SearchEngine = {
    id: string;
    name: string;
    enabled: boolean;
    priority: number;
    transport: string;
    needs_api_key: boolean;
    has_api_key: boolean;
};

type SearchEnginesView = {
    preset: string;
    mode: string;
    engines: SearchEngine[];
    default_engine_ids: string[];
};

const YUANBAO_API_KEY_URL = 'https://console.cloud.tencent.com/wsapi/index?tab=apikey';

function words(lang: string) {
    const L = (en: string, zh: string, hant?: string) => localizeText(lang, en, zh, hant);
    return {
        title: L('Search engines', '搜索引擎', '搜尋引擎'),
        hint: L(
            'Free engines run on the bot desktop network. Paid engines need your own API key; the key is kept on the Hub and shared by every bot in this team.',
            '免费引擎走 Bot 桌面的网络；付费引擎需要你自己的 API Key，Key 保存在 Hub 上，本团队所有 Bot 共用。',
            '免費引擎走 Bot 桌面的網路；付費引擎需要你自己的 API Key，Key 儲存在 Hub 上，本團隊所有 Bot 共用。'),
        orderHint: L(
            'Engines are tried from top to bottom. A paid engine with a key comes first, then the free defaults.',
            '按从上到下的顺序尝试。填了 Key 的付费引擎排在最前，其次是默认的免费引擎。',
            '按從上到下的順序嘗試。填了 Key 的付費引擎排在最前，其次是預設的免費引擎。'),
        apiKey: L('API Key', 'API Key', 'API Key'),
        keyPlaceholder: L('Enter the API key', '填写 API Key', '填寫 API Key'),
        keySaved: L('Key saved', '已保存 Key', '已儲存 Key'),
        keyReplace: L('Saved · type a new key to replace it', '已保存 · 输入新 Key 可替换', '已儲存 · 輸入新 Key 可替換'),
        remove: L('Remove', '移除', '移除'),
        getKey: L('Get API key', '获取 API Key', '取得 API Key'),
        free: L('Free · uses the desktop network', '免费 · 走桌面网络', '免費 · 走桌面網路'),
        freeExtra: L('Free · optional', '免费 · 可选', '免費 · 選用'),
        needsKey: L('API key required', '需要 API Key', '需要 API Key'),
        skipped: L('Skipped until a key is saved', '未保存 Key 时跳过', '未儲存 Key 時跳過'),
        save: L('Save', '保存', '儲存'),
        saving: L('Saving…', '保存中…', '儲存中…'),
        saved: L('Saved', '已保存', '已儲存'),
        loading: L('Loading…', '加载中…', '載入中…'),
        close: L('Close', '关闭', '關閉'),
        keyRequired: L('{name} needs an API key before it can be enabled.', '{name} 需要填写 API Key 后才能启用。', '{name} 需要填寫 API Key 後才能啟用。'),
        loadFailed: L('Unable to load the search engines.', '无法加载搜索引擎设置。', '無法載入搜尋引擎設定。'),
        saveFailed: L('Unable to save the search engines.', '无法保存搜索引擎设置。', '無法儲存搜尋引擎設定。'),
        unavailable: L('This Hub version does not support the search engine setting.', '当前 Hub 版本不支持搜索引擎设置。', '目前 Hub 版本不支援搜尋引擎設定。'),
    };
}

type Props = {
    heading: string;
    tabs?: ReactNode;
    lang: string;
    onClose: () => void;
};

/**
 * The 搜索引擎 tab of the MBot管理 Settings dialog. The engines are
 * team-wide: one set of API keys serves every bot of the owner, and the
 * Hub keeps them so a bot that runs on the cloud and a bot that runs on
 * this computer search the same way.
 */
export function BotSearchEngineSettingsDialog({ heading, tabs, lang, onClose }: Props) {
    const w = words(lang);
    const titleId = useId();
    const dialogRef = useRef<HTMLDivElement | null>(null);
    const [view, setView] = useState<SearchEnginesView | null>(null);
    const [enabled, setEnabled] = useState<Record<string, boolean>>({});
    const [drafts, setDrafts] = useState<Record<string, string>>({});
    const [cleared, setCleared] = useState<Set<string>>(() => new Set());
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [saved, setSaved] = useState(false);
    const [notice, setNotice] = useState('');
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose, { enabled: !saving });
    const { onKeyDown } = useModalFocusTrap(dialogRef, { onEscape: () => { if (!saving) onClose(); } });

    useEffect(() => {
        let live = true;
        GetBotSearchEngines()
            .then(saved => {
                if (!live) return;
                const next = saved as SearchEnginesView | null;
                if (!next || !Array.isArray(next.engines) || next.engines.length === 0) {
                    setNotice(w.unavailable);
                    return;
                }
                setView(next);
                const toggles: Record<string, boolean> = {};
                for (const engine of next.engines) toggles[engine.id] = !!engine.enabled;
                setEnabled(toggles);
            })
            .catch((error: unknown) => {
                if (!live) return;
                setNotice(error instanceof Error && error.message ? error.message : w.loadFailed);
            })
            .finally(() => { if (live) setLoading(false); });
        return () => { live = false; };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    // The list is the try order: a paid engine with a key first, then the
    // free defaults, then the remaining free engines, then the paid engines
    // that have no key yet.
    const order = useMemo(() => {
        const list = view?.engines ?? [];
        const defaults = new Set(view?.default_engine_ids ?? []);
        const rank = (engine: SearchEngine) => {
            const hasKey = engine.has_api_key || Boolean((drafts[engine.id] ?? '').trim());
            if (engine.needs_api_key) return hasKey ? 0 : 3;
            return defaults.has(engine.id) ? 1 : 2;
        };
        return [...list].sort((a, b) => rank(a) - rank(b) || a.priority - b.priority);
    }, [view, drafts]);

    const clearKey = (id: string) => {
        setDrafts(current => { const next = { ...current }; delete next[id]; return next; });
        setCleared(current => { const next = new Set(current); next.add(id); return next; });
        setEnabled(current => ({ ...current, [id]: false }));
        setSaved(false);
        setNotice('');
    };

    const typeKey = (id: string, value: string) => {
        setDrafts(current => ({ ...current, [id]: value }));
        if (value.trim()) {
            setCleared(current => { const next = new Set(current); next.delete(id); return next; });
            // A key that was just entered belongs in the try order, so the
            // engine turns on with it.
            setEnabled(current => ({ ...current, [id]: true }));
        }
        setSaved(false);
        setNotice('');
    };

    const toggle = (id: string, on: boolean) => {
        setEnabled(current => ({ ...current, [id]: on }));
        setSaved(false);
        setNotice('');
    };

    const save = async () => {
        if (!view || saving) return;
        const invalid = order.find(engine => engine.needs_api_key && enabled[engine.id]
            && !engine.has_api_key && !(drafts[engine.id] ?? '').trim());
        if (invalid) {
            setNotice(w.keyRequired.replaceAll('{name}', invalid.name));
            return;
        }
        setSaving(true);
        setSaved(false);
        setNotice('');
        try {
            const payload = {
                engines: order.map((engine, index) => ({
                    id: engine.id,
                    enabled: !!enabled[engine.id],
                    priority: index + 1,
                    api_key: (drafts[engine.id] ?? '').trim(),
                })),
                clear_api_key_engine_ids: Array.from(cleared),
            };
            const result = await SetBotSearchEngines(payload as main.SaveBotSearchEnginesRequest);
            const next = (result as SearchEnginesView | null) ?? null;
            if (next && Array.isArray(next.engines) && next.engines.length > 0) {
                setView(next);
                const toggles: Record<string, boolean> = {};
                for (const engine of next.engines) toggles[engine.id] = !!engine.enabled;
                setEnabled(toggles);
            }
            setDrafts({});
            setCleared(new Set());
            setSaved(true);
        } catch (error) {
            setNotice(error instanceof Error && error.message ? error.message : w.saveFailed);
        } finally {
            setSaving(false);
        }
    };

    return (
        <div className="modal-backdrop custom-dialog-backdrop bot-llm-dialog-backdrop" {...backdropProps} onKeyDown={onKeyDown}>
            <div className="modal-content custom-dialog bot-llm-dialog" ref={dialogRef} role="dialog" aria-modal="true" aria-labelledby={titleId} data-testid="bot-search-engine-dialog" tabIndex={-1} {...dialogProps}>
                <div className="bot-llm-dialog__head">
                    <div className="modal-header custom-dialog__header">
                        <div className="custom-dialog__heading">
                            <h3 id={titleId} className="custom-dialog__title">{heading}</h3>
                        </div>
                        <button type="button" className="btn-close custom-dialog__close" aria-label={w.close} disabled={saving} onClick={onClose}>
                            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M3.2 3.2 10.8 10.8M10.8 3.2 3.2 10.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" /></svg>
                        </button>
                    </div>
                    {tabs}
                </div>
                <div className="modal-body custom-dialog__body">
                    <h4 className="bot-llm-dialog__section">{w.title}</h4>
                    <p className="bot-llm-dialog__hint">{w.hint}</p>
                    {loading ? <p className="bot-llm-dialog__subhint" data-testid="bot-search-engine-loading">{w.loading}</p> : (
                        <>
                            <p className="bot-llm-dialog__subhint">{w.orderHint}</p>
                            <ul className="bot-search-engine__list">
                                {order.map((engine, index) => {
                                    const keySaved = engine.has_api_key && !cleared.has(engine.id);
                                    const typedKey = (drafts[engine.id] ?? '').trim();
                                    const on = !!enabled[engine.id];
                                                    return (
                                                        <li className="bot-search-engine__row" key={engine.id} data-enabled={on ? 'true' : 'false'}>
                                                            <span className="bot-search-engine__rank" aria-hidden="true">{index + 1}</span>
                                                            <label className="bot-switch">
                                                                <input
                                                                    type="checkbox"
                                                                    checked={on}
                                                                    disabled={saving}
                                                                    data-testid={`bot-search-engine-toggle-${engine.id}`}
                                                                    onChange={e => toggle(engine.id, e.target.checked)}
                                                                />
                                                                <span className="bot-switch__track" aria-hidden="true" />
                                                            </label>
                                                            <div className="bot-search-engine__text">
                                                                <span className="bot-setting-row__title">{engine.name}</span>
                                                                <p className="bot-setting-row__hint">
                                                                    {engine.needs_api_key
                                                                        ? keySaved ? w.keySaved : w.needsKey
                                                                        : (view?.default_engine_ids ?? []).includes(engine.id) ? w.free : w.freeExtra}
                                                                </p>
                                                                {engine.id === 'yuanbao' ? (
                                                                    <a
                                                                        className="bot-search-engine__link"
                                                                        href={YUANBAO_API_KEY_URL}
                                                                        onClick={event => {
                                                                            event.preventDefault();
                                                                            try {
                                                                                BrowserOpenURL(YUANBAO_API_KEY_URL);
                                                                            } catch {
                                                                                window.open(YUANBAO_API_KEY_URL, '_blank', 'noopener,noreferrer');
                                                                            }
                                                                        }}
                                                                    >
                                                                        {w.getKey}
                                                                    </a>
                                                                ) : null}
                                                            </div>
                                                            {engine.needs_api_key ? (
                                                                <div className="bot-search-engine__key">
                                                                    <input
                                                                        className="form-input"
                                                                        type="password"
                                                                        value={drafts[engine.id] ?? ''}
                                                                        disabled={saving}
                                                                        autoComplete="new-password"
                                                                        placeholder={keySaved ? w.keyReplace : w.keyPlaceholder}
                                                                        aria-label={`${engine.name} ${w.apiKey}`}
                                                                        data-testid={`bot-search-engine-key-${engine.id}`}
                                                                        onChange={e => typeKey(engine.id, e.target.value)}
                                                                    />
                                                                    {keySaved ? (
                                                                        <button
                                                                            type="button"
                                                                            className="btn-secondary"
                                                                            disabled={saving}
                                                                            data-testid={`bot-search-engine-remove-${engine.id}`}
                                                                            onClick={() => clearKey(engine.id)}
                                                                        >
                                                                            {w.remove}
                                                                        </button>
                                                                    ) : null}
                                                                </div>
                                                            ) : null}
                                                        </li>
                                                    );
                                                })}
                            </ul>
                        </>
                    )}
                    {notice ? <p className="bot-llm-dialog__notice" role="status" data-testid="bot-search-engine-notice">{notice}</p> : null}
                </div>
                <div className="modal-footer custom-dialog__footer">
                    <span className="bot-search-engine__footer-status" aria-live="polite">{saved ? w.saved : ''}</span>
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={saving}>{w.close}</button>
                    <button type="button" className="btn-primary" disabled={saving || loading} data-testid="bot-search-engine-save" onClick={() => { void save(); }}>
                        {saving ? w.saving : w.save}
                    </button>
                </div>
            </div>
        </div>
    );
}
