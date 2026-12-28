import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { GetMaclawLLMProviders } from '../../../wailsjs/go/main/App';
import { EventsOff, EventsOn } from '../../../wailsjs/runtime';
import { localizeText } from '../../i18n';
import { useDialog } from '../CustomDialog';
import {
    deleteAgentShareGrant,
    listAgentShareProviderItems,
    pauseAgentShareGrant,
    respondAgentShareRequest,
    resumeAgentShareGrant,
    saveAgentShareGrantModels,
    type AgentShareModelRule,
    type AgentShareProviderItem,
    type AgentShareUsageSnapshot,
} from '../../utils/agentShareApi';

interface LocalProviderOption {
    id: string;
    name: string;
    model: string;
    models: string[];
}

interface Props {
    lang: string;
    showToastMessage?: (message: string, duration?: number) => void;
}

type StatusFilter = 'all' | 'pending' | 'accepted' | 'rejected' | 'ignored';

function formatTokens(n: number): string {
    if (!n || n <= 0) return '0';
    if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
    if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
    return String(n);
}

function formatPeerLabel(name?: string, contact?: string): string {
    const n = (name || '').trim();
    const c = (contact || '').trim();
    if (n && c && n.toLowerCase() !== c.toLowerCase()) return `${n} (${c})`;
    return n || c || '-';
}

export function AgentShareSettingsPanel({ lang, showToastMessage }: Props) {
    const { showConfirm } = useDialog();
    const t = useCallback((en: string, zhHans: string, zhHant: string) => localizeText(lang, en, zhHans, zhHant), [lang]);

    const [filter, setFilter] = useState<StatusFilter>('all');
    const [items, setItems] = useState<AgentShareProviderItem[]>([]);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [busyId, setBusyId] = useState<string | null>(null);
    const [localProviders, setLocalProviders] = useState<LocalProviderOption[]>([]);
    const [draftRulesByShare, setDraftRulesByShare] = useState<Record<string, AgentShareModelRule[]>>({});
    const dirtyByShareRef = useRef<Record<string, boolean>>({});
    const [dragOver, setDragOver] = useState<{ shareId: string; index: number } | null>(null);
    const dragRef = useRef<{ shareId: string; fromIndex: number; startY: number; active: boolean } | null>(null);

    const loadAll = useCallback(async () => {
        setLoading(true);
        setError('');
        try {
            const [shareItems, llmData] = await Promise.all([
                listAgentShareProviderItems('all'),
                GetMaclawLLMProviders(),
            ]);
            const provList: LocalProviderOption[] = ((llmData?.providers || []) as any[])
                .filter((p) => !p?.is_agent_share && (p?.url || p?.is_hub_service))
                .map((p) => {
                    const models = Array.from(
                        new Set(
                            [String(p.model || '').trim(), ...((p.models || []) as string[]).map((m) => String(m || '').trim())]
                                .filter(Boolean),
                        ),
                    );
                    return {
                        id: String(p.id || p.name || ''),
                        name: String(p.name || p.id || ''),
                        model: String(p.model || models[0] || ''),
                        models,
                    };
                })
                .filter((p) => p.id !== '');
            setLocalProviders(provList);

            const normalized = Array.isArray(shareItems) ? shareItems : [];
            setItems(normalized);
            setDraftRulesByShare((prev) => {
                const next: Record<string, AgentShareModelRule[]> = {};
                for (const item of normalized) {
                    const sid = item.relation.id;
                    next[sid] = dirtyByShareRef.current[sid] && prev[sid] ? prev[sid] : (item.rules || []);
                }
                return next;
            });
        } catch (err: any) {
            setError(err?.message || String(err));
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        void loadAll();
    }, [loadAll]);

    useEffect(() => {
        const handler = () => { void loadAll(); };
        const cleanup = EventsOn('agentshare:updated', handler);
        return () => {
            if (typeof cleanup === 'function') cleanup();
            else EventsOff('agentshare:updated');
        };
    }, [loadAll]);

    const pendingCount = useMemo(
        () => items.filter((i) => i.relation.status === 'pending').length,
        [items],
    );

    const filteredItems = useMemo(() => {
        return items.filter((item) => {
            const st = item.relation.status;
            if (filter === 'all') return st !== 'revoked';
            if (filter === 'accepted') return st === 'active' || st === 'paused';
            return st === filter;
        });
    }, [items, filter]);

    const updateShareRules = (shareId: string, updater: (prev: AgentShareModelRule[]) => AgentShareModelRule[]) => {
        setDraftRulesByShare((prev) => {
            const nextList = updater(prev[shareId] || []).map((r, idx) => ({ ...r, sort_order: idx }));
            return { ...prev, [shareId]: nextList };
        });
        dirtyByShareRef.current[shareId] = true;
    };

    const handleAddModelRule = (shareId: string) => {
        const firstProv = localProviders[0];
        updateShareRules(shareId, (prev) => [
            ...prev,
            {
                id: `draft_${Date.now()}_${prev.length}`,
                share_id: shareId,
                local_provider_id: firstProv?.id || '',
                local_model: firstProv?.model || '',
                exposed_model_id: firstProv?.model || '',
                is_default: prev.length === 0,
                limit_5h_tokens: 0,
                limit_daily_tokens: 0,
                limit_monthly_tokens: 0,
                enabled: true,
                sort_order: prev.length,
            },
        ]);
    };

    const moveRule = (shareId: string, fromIdx: number, toIdx: number) => {
        if (fromIdx === toIdx || toIdx < 0) return;
        updateShareRules(shareId, (prev) => {
            if (fromIdx < 0 || fromIdx >= prev.length || toIdx >= prev.length) return prev;
            const copy = [...prev];
            const [moved] = copy.splice(fromIdx, 1);
            copy.splice(toIdx, 0, moved);
            return copy;
        });
    };

    // Pointer-event drag reorder (per AGENTS.md: never use HTML5 DnD inside Wails WebView2).
    const beginRuleDrag = (shareId: string, index: number, e: React.PointerEvent<HTMLButtonElement>) => {
        if (e.button !== 0) return;
        e.preventDefault();
        dragRef.current = { shareId, fromIndex: index, startY: e.clientY, active: false };
        const onMove = (ev: PointerEvent) => {
            const cur = dragRef.current;
            if (!cur) return;
            if (!cur.active && Math.abs(ev.clientY - cur.startY) < 6) return;
            cur.active = true;
            const el = document.elementFromPoint(ev.clientX, ev.clientY) as HTMLElement | null;
            const row = el?.closest<HTMLElement>(`[data-agentshare-rule-share="${shareId}"]`);
            if (row) {
                const targetIdx = Number(row.dataset.agentshareRuleIndex);
                if (!Number.isNaN(targetIdx)) {
                    setDragOver({ shareId, index: targetIdx });
                }
            }
        };
        const cleanup = () => {
            window.removeEventListener('pointermove', onMove);
            window.removeEventListener('pointerup', onUp);
            window.removeEventListener('pointercancel', onCancel);
            window.removeEventListener('blur', onCancel);
            window.removeEventListener('keydown', onKey);
            setDragOver(null);
            dragRef.current = null;
        };
        const onUp = (ev: PointerEvent) => {
            const cur = dragRef.current;
            if (cur?.active) {
                const el = document.elementFromPoint(ev.clientX, ev.clientY) as HTMLElement | null;
                const row = el?.closest<HTMLElement>(`[data-agentshare-rule-share="${shareId}"]`);
                if (row) {
                    const targetIdx = Number(row.dataset.agentshareRuleIndex);
                    if (!Number.isNaN(targetIdx) && targetIdx !== cur.fromIndex) {
                        moveRule(shareId, cur.fromIndex, targetIdx);
                    }
                }
            }
            cleanup();
        };
        const onCancel = () => cleanup();
        const onKey = (ev: KeyboardEvent) => { if (ev.key === 'Escape') cleanup(); };
        window.addEventListener('pointermove', onMove);
        window.addEventListener('pointerup', onUp);
        window.addEventListener('pointercancel', onCancel);
        window.addEventListener('blur', onCancel);
        window.addEventListener('keydown', onKey);
    };

    const handleRespond = async (shareId: string, action: 'accept' | 'reject' | 'ignore') => {
        setBusyId(shareId);
        try {
            await respondAgentShareRequest(shareId, action);
            const msg = action === 'accept'
                ? t('Request accepted. Configure models below.', '已接受申请，请为该用户配置本地服务商和模型', '已接受申請，請為該用戶配置本地服務商與模型')
                : action === 'reject'
                    ? t('Request rejected.', '已拒绝该申请', '已拒絕該申請')
                    : t('Request ignored.', '已忽略该申请', '已忽略該申請');
            showToastMessage?.(msg, 3000);
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const handleSaveModels = async (shareId: string) => {
        setBusyId(shareId);
        try {
            const rules = (draftRulesByShare[shareId] || []).map((r, idx) => ({
                ...r,
                share_id: shareId,
                sort_order: idx,
                exposed_model_id: (r.exposed_model_id || r.local_model || '').trim(),
            }));
            await saveAgentShareGrantModels(shareId, rules);
            dirtyByShareRef.current[shareId] = false;
            showToastMessage?.(t('Agent Share models saved.', '模型与配额配置已保存并同步给对端', '模型與配額配置已儲存並同步給對端'), 3000);
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const handleTogglePause = async (shareId: string, currentlyPaused: boolean) => {
        setBusyId(shareId);
        try {
            if (currentlyPaused) {
                await resumeAgentShareGrant(shareId);
                showToastMessage?.(t('Agent Share resumed.', '已恢复分享，对端已同步为可用状态', '已恢復分享，對端已同步為可用狀態'), 3000);
            } else {
                await pauseAgentShareGrant(shareId);
                showToastMessage?.(t('Agent Share paused.', '已暂停分享，对端已同步显示暂停状态', '已暫停分享，對端已同步顯示暫停狀態'), 3000);
            }
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const handleDelete = async (item: AgentShareProviderItem) => {
        const peer = formatPeerLabel(item.relation.consumer_name, item.relation.consumer_contact);
        const ok = await showConfirm(
            t(
                `Delete Agent Share for ${peer}? The peer will be notified that Agent Share is disabled and the provider will be removed from their list.`,
                `确定删除对「${peer}」的 Agent Share 分享吗？删除后将通知对方 Agent Share 已停用，并从对方的服务商列表中同步删除。`,
                `確定刪除對「${peer}」的 Agent Share 分享嗎？刪除後將通知對方 Agent Share 已停用，並從對方的服務商列表中同步刪除。`,
            ),
            t('Delete Agent Share', '删除 Agent Share', '刪除 Agent Share'),
        );
        if (!ok) return;
        setBusyId(item.relation.id);
        try {
            await deleteAgentShareGrant(item.relation.id);
            showToastMessage?.(t('Agent Share deleted and peer notified.', '已删除分享并通知对端停用', '已刪除分享並通知對端停用'), 3000);
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const renderStatusBadge = (status: string) => {
        const map: Record<string, { label: string; bg: string; color: string }> = {
            pending: { label: t('Pending', '待处理', '待處理'), bg: 'rgba(245, 158, 11, 0.14)', color: '#d97706' },
            active: { label: t('Active', '运行中', '運行中'), bg: 'rgba(16, 185, 129, 0.14)', color: '#059669' },
            paused: { label: t('Paused', '已暂停', '已暫停'), bg: 'rgba(249, 115, 22, 0.14)', color: '#ea580c' },
            rejected: { label: t('Rejected', '已拒绝', '已拒絕'), bg: 'rgba(239, 68, 68, 0.12)', color: '#dc2626' },
            ignored: { label: t('Ignored', '已忽略', '已忽略'), bg: 'rgba(100, 116, 139, 0.14)', color: '#64748b' },
        };
        const cfg = map[status] || { label: status, bg: 'rgba(100, 116, 139, 0.14)', color: '#64748b' };
        return (
            <span style={{ fontSize: 11, fontWeight: 600, padding: '2px 8px', borderRadius: 999, background: cfg.bg, color: cfg.color }}>
                {cfg.label}
            </span>
        );
    };

    return (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                <div>
                    <h3 style={{ margin: 0, fontSize: 16 }}>Agent Share</h3>
                    <p style={{ margin: '4px 0 0', fontSize: 12, opacity: 0.72 }}>
                        {t(
                            'Manage incoming Agent Share requests, assign multiple local providers & models with independent 5h/day/month token limits, and order automatic failover. All traffic is forwarded as standard OpenAI protocol.',
                            '管理其他用户发起的 Agent Share 请求；可为同一用户配置多个本地服务商的多个模型、独立设置 5 小时/天/月 Token 上限（0 表示无限），并设置默认与优先级顺序（上一个配额用尽或不可用时自动切换下一个）。对外统一转发为 OpenAI 协议。',
                            '管理其他用戶發起的 Agent Share 請求；可為同一用戶配置多個本地服務商的多個模型、獨立設定 5 小時/天/月 Token 上限（0 表示無限），並設定預設與優先級順序（上一個配額用盡或不可用時自動切換下一個）。對外統一轉發為 OpenAI 協議。',
                        )}
                    </p>
                </div>
                <button type="button" className="btn-secondary" onClick={() => void loadAll()} disabled={loading}>
                    {t('Refresh', '刷新', '重新整理')}
                </button>
            </div>

            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                {([
                    { id: 'all', label: t('All Requests', '全部请求', '全部請求') },
                    { id: 'pending', label: `${t('Pending', '待处理', '待處理')}${pendingCount > 0 ? ` (${pendingCount})` : ''}` },
                    { id: 'accepted', label: t('Accepted Shares', '已接受的分享', '已接受的分享') },
                    { id: 'rejected', label: t('Rejected', '已拒绝', '已拒絕') },
                    { id: 'ignored', label: t('Ignored', '已忽略', '已忽略') },
                ] as { id: StatusFilter; label: string }[]).map((tab) => (
                    <button
                        key={tab.id}
                        type="button"
                        onClick={() => setFilter(tab.id)}
                        style={{
                            padding: '5px 12px',
                            borderRadius: 6,
                            fontSize: 12,
                            cursor: 'pointer',
                            border: '1px solid var(--theme-border, #e2e8f0)',
                            background: filter === tab.id ? 'var(--theme-primary, #2563eb)' : 'transparent',
                            color: filter === tab.id ? '#fff' : 'inherit',
                            fontWeight: filter === tab.id ? 600 : 400,
                        }}
                    >
                        {tab.label}
                    </button>
                ))}
            </div>

            {error && (
                <div style={{ padding: '10px 12px', borderRadius: 8, background: 'rgba(239, 68, 68, 0.1)', color: '#dc2626', fontSize: 12 }}>
                    {error}
                </div>
            )}

            {loading ? (
                <div style={{ fontSize: 13, opacity: 0.7 }}>{t('Loading...', '加载中...', '載入中...')}</div>
            ) : filteredItems.length === 0 ? (
                <div style={{ padding: 24, textAlign: 'center', borderRadius: 10, border: '1px dashed var(--theme-border, #cbd5e1)', fontSize: 13, opacity: 0.7 }}>
                    {t('No Agent Share requests or grants found.', '暂无符合条件的 Agent Share 请求或分享记录', '暫無符合條件的 Agent Share 請求或分享記錄')}
                </div>
            ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
                    {filteredItems.map((item) => {
                        const rel = item.relation;
                        const shareId = rel.id;
                        const rules = draftRulesByShare[shareId] || [];
                        const usageByRule = new Map<string, AgentShareUsageSnapshot>(
                            (item.usage || []).map((u) => [u.model_rule_id, u]),
                        );
                        const isAccepted = rel.status === 'active' || rel.status === 'paused';
                        const isBusy = busyId === shareId;

                        return (
                            <div
                                key={shareId}
                                style={{
                                    border: '1px solid var(--theme-border, #e2e8f0)',
                                    borderRadius: 10,
                                    padding: 14,
                                    display: 'flex',
                                    flexDirection: 'column',
                                    gap: 12,
                                }}
                            >
                                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                                        <strong style={{ fontSize: 14 }}>{formatPeerLabel(rel.consumer_name, rel.consumer_contact)}</strong>
                                        {renderStatusBadge(rel.status)}
                                        {rel.note && (
                                            <span style={{ fontSize: 12, opacity: 0.7 }}>
                                                {t('Note:', '备注：', '備註：')} {rel.note}
                                            </span>
                                        )}
                                    </div>
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                        {(rel.status === 'pending' || rel.status === 'ignored') && (
                                            <>
                                                <button type="button" className="btn-primary" disabled={isBusy} onClick={() => void handleRespond(shareId, 'accept')}>
                                                    {t('Accept', '接受', '接受')}
                                                </button>
                                                <button type="button" className="btn-secondary" disabled={isBusy} onClick={() => void handleRespond(shareId, 'reject')}>
                                                    {t('Reject', '拒绝', '拒絕')}
                                                </button>
                                                {rel.status === 'pending' && (
                                                    <button type="button" className="btn-secondary" disabled={isBusy} onClick={() => void handleRespond(shareId, 'ignore')}>
                                                        {t('Ignore', '忽略', '忽略')}
                                                    </button>
                                                )}
                                            </>
                                        )}
                                        {isAccepted && (
                                            <>
                                                <button
                                                    type="button"
                                                    className="btn-secondary"
                                                    disabled={isBusy}
                                                    onClick={() => void handleTogglePause(shareId, rel.status === 'paused')}
                                                >
                                                    {rel.status === 'paused' ? t('Resume', '恢复', '恢復') : t('Pause', '暂停', '暫停')}
                                                </button>
                                                <button
                                                    type="button"
                                                    className="btn-secondary"
                                                    style={{ color: '#dc2626' }}
                                                    disabled={isBusy}
                                                    onClick={() => void handleDelete(item)}
                                                >
                                                    {t('Delete', '删除', '刪除')}
                                                </button>
                                            </>
                                        )}
                                    </div>
                                </div>

                                {isAccepted && (
                                    <div style={{ display: 'flex', flexDirection: 'column', gap: 10, paddingTop: 8, borderTop: '1px solid var(--theme-border, #e2e8f0)' }}>
                                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                                            <span style={{ fontSize: 12, opacity: 0.78 }}>
                                                {t(
                                                    'Models below appear under one provider on the peer side. Ordered top-to-bottom: switches to the next only when the previous is out of quota or unavailable.',
                                                    '以下多服务商/模型在对端统一显示为同一个服务商。按从上到下顺序优先使用，仅当上一个配额用尽或不可用时自动切换下一个。',
                                                    '以下多服務商/模型在對端統一顯示為同一個服務商。按從上到下順序優先使用，僅當上一個配額用盡或不可用時自動切換下一個。',
                                                )}
                                            </span>
                                            <button type="button" className="btn-secondary" onClick={() => handleAddModelRule(shareId)} disabled={localProviders.length === 0}>
                                                + {t('Add Model', '添加模型', '新增模型')}
                                            </button>
                                        </div>

                                        {rules.length === 0 ? (
                                            <div style={{ fontSize: 12, opacity: 0.7, padding: '8px 0' }}>
                                                {t('No models configured yet. Click "+ Add Model" to share local providers.', '尚未配置任何模型，请点击「+ 添加模型」为该用户分配本地服务商与模型。', '尚未配置任何模型，請點擊「+ 新增模型」為該用戶分配本地服務商與模型。')}
                                            </div>
                                        ) : (
                                            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                                                {rules.map((rule, idx) => {
                                                    const prov = localProviders.find((p) => p.id === rule.local_provider_id);
                                                    const usage = usageByRule.get(rule.id);
                                                    const isDragTarget = dragOver?.shareId === shareId && dragOver?.index === idx;
                                                    return (
                                                        <div
                                                            key={rule.id || idx}
                                                            data-agentshare-rule-share={shareId}
                                                            data-agentshare-rule-index={idx}
                                                            data-drag-over={isDragTarget ? 'true' : undefined}
                                                            style={{
                                                                padding: 10,
                                                                borderRadius: 8,
                                                                border: isDragTarget ? '1px solid var(--theme-primary, #2563eb)' : '1px solid var(--theme-border, #e2e8f0)',
                                                                display: 'flex',
                                                                flexDirection: 'column',
                                                                gap: 8,
                                                            }}
                                                        >
                                                            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                                                                <button
                                                                    type="button"
                                                                    title={t('Drag to reorder (or use Arrow Up/Down)', '拖拽调整顺序（支持键盘上下方向键）', '拖曳調整順序（支援鍵盤上下方向鍵）')}
                                                                    onPointerDown={(e) => beginRuleDrag(shareId, idx, e)}
                                                                    onKeyDown={(e) => {
                                                                        if (e.key === 'ArrowUp' && idx > 0) {
                                                                            e.preventDefault();
                                                                            moveRule(shareId, idx, idx - 1);
                                                                        } else if (e.key === 'ArrowDown' && idx < rules.length - 1) {
                                                                            e.preventDefault();
                                                                            moveRule(shareId, idx, idx + 1);
                                                                        }
                                                                    }}
                                                                    style={{ cursor: 'grab', touchAction: 'none', padding: '2px 6px', borderRadius: 4, border: '1px solid var(--theme-border, #cbd5e1)', background: 'transparent', fontSize: 12 }}
                                                                >
                                                                    ⋮⋮ #{idx + 1}
                                                                </button>

                                                                <button
                                                                    type="button"
                                                                    onClick={() => updateShareRules(shareId, (prev) => prev.map((r, i) => ({ ...r, is_default: i === idx })))}
                                                                    style={{
                                                                        padding: '2px 8px',
                                                                        borderRadius: 999,
                                                                        fontSize: 11,
                                                                        cursor: 'pointer',
                                                                        border: '1px solid var(--theme-border, #cbd5e1)',
                                                                        background: rule.is_default ? 'var(--theme-primary, #2563eb)' : 'transparent',
                                                                        color: rule.is_default ? '#fff' : 'inherit',
                                                                    }}
                                                                >
                                                                    {rule.is_default ? t('Default', '默认', '預設') : t('Set Default', '设为默认', '設為預設')}
                                                                </button>

                                                                <select
                                                                    value={rule.local_provider_id}
                                                                    onChange={(e) => {
                                                                        const nextProv = localProviders.find((p) => p.id === e.target.value);
                                                                        updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : {
                                                                            ...r,
                                                                            local_provider_id: e.target.value,
                                                                            local_model: nextProv?.model || '',
                                                                            exposed_model_id: nextProv?.model || '',
                                                                        }));
                                                                    }}
                                                                    style={{
                                                                        padding: '4px 8px',
                                                                        borderRadius: 6,
                                                                        fontSize: 12,
                                                                        minWidth: 140,
                                                                        borderColor: !prov && rule.local_provider_id ? '#dc2626' : undefined,
                                                                    }}
                                                                >
                                                                    {!prov && rule.local_provider_id && (
                                                                        <option value={rule.local_provider_id}>
                                                                            {rule.local_provider_id} ({t('Provider removed', '关联服务商已失效', '關聯服務商已失效')})
                                                                        </option>
                                                                    )}
                                                                    {localProviders.map((p) => (
                                                                        <option key={p.id} value={p.id}>{p.name}</option>
                                                                    ))}
                                                                </select>
                                                                {!prov && rule.local_provider_id && (
                                                                    <span style={{ fontSize: 11, color: '#dc2626', fontWeight: 600 }}>
                                                                        {t('Provider unavailable', '关联的本地服务商已失效', '關聯的本地服務商已失效')}
                                                                    </span>
                                                                )}

                                                                <input
                                                                    type="text"
                                                                    list={`as-models-${shareId}-${idx}`}
                                                                    value={rule.local_model}
                                                                    placeholder={t('Local model', '本地模型', '本地模型')}
                                                                    onChange={(e) => {
                                                                        const val = e.target.value;
                                                                        updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : {
                                                                            ...r,
                                                                            local_model: val,
                                                                            exposed_model_id: r.exposed_model_id === r.local_model || !r.exposed_model_id ? val : r.exposed_model_id,
                                                                        }));
                                                                    }}
                                                                    style={{ padding: '4px 8px', borderRadius: 6, fontSize: 12, minWidth: 150 }}
                                                                />
                                                                <datalist id={`as-models-${shareId}-${idx}`}>
                                                                    {(prov?.models || []).map((m) => <option key={m} value={m} />)}
                                                                </datalist>

                                                                <input
                                                                    type="text"
                                                                    value={rule.exposed_model_id}
                                                                    placeholder={t('Exposed model name', '对端显示模型名', '對端顯示模型名')}
                                                                    onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, exposed_model_id: e.target.value }))}
                                                                    style={{ padding: '4px 8px', borderRadius: 6, fontSize: 12, minWidth: 140 }}
                                                                />

                                                                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 12 }}>
                                                                    <input
                                                                        type="checkbox"
                                                                        checked={rule.enabled}
                                                                        onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, enabled: e.target.checked }))}
                                                                    />
                                                                    {t('Enabled', '启用', '啟用')}
                                                                </label>

                                                                <button
                                                                    type="button"
                                                                    className="btn-secondary"
                                                                    style={{ marginLeft: 'auto', fontSize: 11, color: '#dc2626' }}
                                                                    onClick={() => updateShareRules(shareId, (prev) => {
                                                                        const next = prev.filter((_, i) => i !== idx);
                                                                        if (next.length > 0 && !next.some((r) => r.is_default)) {
                                                                            const firstEnabled = next.findIndex((r) => r.enabled);
                                                                            const promoteIdx = firstEnabled >= 0 ? firstEnabled : 0;
                                                                            next[promoteIdx] = { ...next[promoteIdx], is_default: true };
                                                                        }
                                                                        return next;
                                                                    })}
                                                                >
                                                                    {t('Remove', '移除', '移除')}
                                                                </button>
                                                            </div>

                                                            <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap', fontSize: 12 }}>
                                                                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                                                    <span>{t('5h Limit:', '5小时上限:', '5小時上限:')}</span>
                                                                    <input
                                                                        type="number"
                                                                        min={0}
                                                                        value={rule.limit_5h_tokens}
                                                                        onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, limit_5h_tokens: Math.max(0, Math.floor(Number(e.target.value) || 0)) }))}
                                                                        style={{ width: 96, padding: '3px 6px', borderRadius: 4, fontSize: 12 }}
                                                                    />
                                                                </label>
                                                                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                                                    <span>{t('Daily Limit:', '天上限:', '天上限:')}</span>
                                                                    <input
                                                                        type="number"
                                                                        min={0}
                                                                        value={rule.limit_daily_tokens}
                                                                        onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, limit_daily_tokens: Math.max(0, Math.floor(Number(e.target.value) || 0)) }))}
                                                                        style={{ width: 96, padding: '3px 6px', borderRadius: 4, fontSize: 12 }}
                                                                    />
                                                                </label>
                                                                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                                                    <span>{t('Monthly Limit:', '月上限:', '月上限:')}</span>
                                                                    <input
                                                                        type="number"
                                                                        min={0}
                                                                        value={rule.limit_monthly_tokens}
                                                                        onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, limit_monthly_tokens: Math.max(0, Math.floor(Number(e.target.value) || 0)) }))}
                                                                        style={{ width: 108, padding: '3px 6px', borderRadius: 4, fontSize: 12 }}
                                                                    />
                                                                </label>
                                                                <span style={{ opacity: 0.65 }}>
                                                                    ({t('0 = unlimited', '0 表示无限制', '0 表示無限制')})
                                                                </span>
                                                                {usage && (
                                                                    <span style={{ marginLeft: 'auto', fontSize: 11, opacity: 0.85, color: usage.quota_exhausted ? '#dc2626' : 'inherit' }}>
                                                                        {t('Used', '已用', '已用')}: 5h {formatTokens(usage.used_5h_tokens)} / {t('Day', '天', '天')} {formatTokens(usage.used_daily_tokens)} / {t('Month', '月', '月')} {formatTokens(usage.used_monthly_tokens)}
                                                                        {usage.quota_exhausted ? ` (${t('Quota Exhausted', '配额已满', '配額已滿')})` : ''}
                                                                    </span>
                                                                )}
                                                            </div>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        )}

                                        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
                                            <button
                                                type="button"
                                                className="btn-primary"
                                                disabled={isBusy}
                                                onClick={() => void handleSaveModels(shareId)}
                                            >
                                                {t('Save Models & Limits', '保存模型与配额', '儲存模型與配額')}
                                            </button>
                                        </div>
                                    </div>
                                )}
                            </div>
                        );
                    })}
                </div>
            )}
        </div>
    );
}
