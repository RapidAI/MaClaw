import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { FetchCodeGenModels, FetchProviderModels, GetMaclawLLMProviders } from '../../../wailsjs/go/main/App';
import { EventsOff, EventsOn } from '../../../wailsjs/runtime';
import { localizeText } from '../../i18n';
import { useDialog } from '../CustomDialog';
import { providerNameForModelFetch } from '../remote/providerLogos';
import {
    clearAgentShareUsageHistory,
    createSelfAgentShare,
    deleteAgentShareGrant,
    exportAgentShareUsageHistoryCSV,
    getAgentShareModelUsage,
    getAgentShareUsageByPeriod,
    getAgentShareUsageHistoryPage,
    listAgentShareProviderItems,
    pauseAgentShareGrant,
    requestAgentShare,
    respondAgentShareRequest,
    resumeAgentShareGrant,
    saveAgentShareGrantModels,
    type AgentShareModelRule,
    type AgentShareProviderItem,
    type AgentShareUsageGranularity,
    type AgentShareUsageLedgerEntry,
    type AgentShareUsagePeriodBucket,
    type AgentShareUsageSnapshot,
} from '../../utils/agentShareApi';
import './AgentShareSettingsPanel.css';

interface LocalProviderOption {
    id: string;
    name: string;
    model: string;
    models: string[];
    url: string;
    key: string;
    protocol: string;
    authType: string;
    agentType: string;
    isHubService: boolean;
}

interface Props {
    lang: string;
    showToastMessage?: (message: string, duration?: number) => void;
}

type StatusFilter = 'all' | 'pending' | 'accepted' | 'rejected' | 'ignored';
type QuotaFieldKey = 'limit_5h_tokens' | 'limit_daily_tokens' | 'limit_monthly_tokens';

const QUOTA_PRESETS: { label: string; value: number }[] = [
    { label: '∞', value: 0 },
    { label: '100K', value: 100_000 },
    { label: '500K', value: 500_000 },
    { label: '1M', value: 1_000_000 },
    { label: '5M', value: 5_000_000 },
    { label: '10M', value: 10_000_000 },
    { label: '50M', value: 50_000_000 },
];

const PROVIDER_MODELS_CACHE_TTL_MS = 5 * 60 * 1000;
const providerModelsCache = new Map<string, { models: string[]; fetchedAt: number }>();

function providerModelsCacheKey(prov: Pick<LocalProviderOption, 'id' | 'url' | 'protocol'>): string {
    return `${prov.id}|${prov.url}|${prov.protocol}`;
}

function getCachedProviderModels(cacheKey: string): string[] | null {
    const hit = providerModelsCache.get(cacheKey);
    if (!hit) return null;
    if (Date.now() - hit.fetchedAt > PROVIDER_MODELS_CACHE_TTL_MS) {
        providerModelsCache.delete(cacheKey);
        return null;
    }
    return hit.models;
}

function getInitialCachedProviderModelsMap(): Record<string, string[]> {
    const out: Record<string, string[]> = {};
    const now = Date.now();
    for (const [key, entry] of providerModelsCache.entries()) {
        if (now - entry.fetchedAt <= PROVIDER_MODELS_CACHE_TTL_MS) {
            const pid = key.split('|')[0];
            if (pid) out[pid] = entry.models;
        } else {
            providerModelsCache.delete(key);
        }
    }
    return out;
}

function formatTokens(n: number): string {
    if (!n || n <= 0) return '0';
    if (n >= 1_000_000) {
        const m = n / 1_000_000;
        return Number.isInteger(m) ? `${m}M` : `${m.toFixed(m >= 10 ? 1 : 2)}M`;
    }
    if (n >= 1_000) {
        const k = n / 1_000;
        return Number.isInteger(k) ? `${k}K` : `${k.toFixed(1)}K`;
    }
    return String(n);
}

function formatLimitUnit(n: number): string {
    if (!n || n <= 0) return '∞';
    return formatTokens(n);
}

function formatPeerLabel(name?: string, contact?: string): string {
    const n = (name || '').trim();
    const c = (contact || '').trim();
    if (n && c && n.toLowerCase() !== c.toLowerCase()) return `${n} (${c})`;
    return n || c || '-';
}

function isSelfAgentShareRelation(rel: { consumer_machine_id?: string; provider_machine_id?: string }): boolean {
    const c = (rel.consumer_machine_id || '').trim();
    const p = (rel.provider_machine_id || '').trim();
    return Boolean(c && p && c === p);
}

function formatPeerShortName(name?: string, contact?: string): string {
    const n = (name || '').trim();
    const c = (contact || '').trim();
    return n || c || '-';
}

function getPeerInitial(name?: string, contact?: string): string {
    const raw = (name || contact || '?').trim();
    return raw ? Array.from(raw)[0].toUpperCase() : '?';
}

function getQuotaLevel(used: number, limit: number): 'ok' | 'warn' | 'danger' {
    if (!limit || limit <= 0) return 'ok';
    const ratio = used / limit;
    if (ratio >= 1) return 'danger';
    if (ratio >= 0.8) return 'warn';
    return 'ok';
}

function getQuotaPercent(used: number, limit: number): number {
    if (!limit || limit <= 0) return 0;
    return Math.min(100, Math.max(0, (used / limit) * 100));
}

function ShareIcon() {
    return (
        <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="18" cy="5" r="3" />
            <circle cx="6" cy="12" r="3" />
            <circle cx="18" cy="19" r="3" />
            <line x1="8.59" y1="13.51" x2="15.42" y2="17.49" />
            <line x1="15.41" y1="6.51" x2="8.59" y2="10.49" />
        </svg>
    );
}

function RefreshIcon({ spinning }: { spinning?: boolean }) {
    return (
        <svg className={spinning ? 'as-spin' : undefined} width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" />
            <path d="M21 3v5h-5" />
        </svg>
    );
}

function SearchIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="11" cy="11" r="8" />
            <line x1="21" y1="21" x2="16.65" y2="16.65" />
        </svg>
    );
}

function CloseIcon() {
    return (
        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <line x1="18" y1="6" x2="6" y2="18" />
            <line x1="6" y1="6" x2="18" y2="18" />
        </svg>
    );
}

function PlusIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <line x1="12" y1="5" x2="12" y2="19" />
            <line x1="5" y1="12" x2="19" y2="12" />
        </svg>
    );
}

function GripIcon() {
    return (
        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="9" cy="6" r="1" fill="currentColor" />
            <circle cx="15" cy="6" r="1" fill="currentColor" />
            <circle cx="9" cy="12" r="1" fill="currentColor" />
            <circle cx="15" cy="12" r="1" fill="currentColor" />
            <circle cx="9" cy="18" r="1" fill="currentColor" />
            <circle cx="15" cy="18" r="1" fill="currentColor" />
        </svg>
    );
}

function ArrowUpIcon() {
    return (
        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polyline points="18 15 12 9 6 15" />
        </svg>
    );
}

function ArrowDownIcon() {
    return (
        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polyline points="6 9 12 15 18 9" />
        </svg>
    );
}

function StarIcon({ filled }: { filled?: boolean }) {
    return (
        <svg width="11" height="11" viewBox="0 0 24 24" fill={filled ? 'currentColor' : 'none'} stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2" />
        </svg>
    );
}

function AlertIcon() {
    return (
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
            <line x1="12" y1="9" x2="12" y2="13" />
            <line x1="12" y1="17" x2="12.01" y2="17" />
        </svg>
    );
}

function InboxEmptyIcon() {
    return (
        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polyline points="22 12 16 12 14 15 10 15 8 12 2 12" />
            <path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z" />
        </svg>
    );
}

function TrashIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polyline points="3 6 5 6 21 6" />
            <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
            <path d="M10 11v6" />
            <path d="M14 11v6" />
            <path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
        </svg>
    );
}

function DownloadIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
            <polyline points="7 10 12 15 17 10" />
            <line x1="12" y1="15" x2="12" y2="3" />
        </svg>
    );
}

function InfoIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="10" />
            <line x1="12" y1="16" x2="12" y2="12" />
            <line x1="12" y1="8" x2="12.01" y2="8" />
        </svg>
    );
}

function ChevronDownIcon({ open }: { open: boolean }) {
    return (
        <svg
            className={`as-chevron${open ? ' as-chevron--open' : ''}`}
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
        >
            <polyline points="6 9 12 15 18 9" />
        </svg>
    );
}

function ActivityIcon() {
    return (
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
        </svg>
    );
}

export function AgentShareSettingsPanel({ lang, showToastMessage }: Props) {
    const { showConfirm } = useDialog();
    const t = useCallback((en: string, zhHans: string, zhHant: string) => localizeText(lang, en, zhHans, zhHant), [lang]);

    const [filter, setFilter] = useState<StatusFilter>('all');
    const [searchQuery, setSearchQuery] = useState('');
    const [guideOpen, setGuideOpen] = useState(false);
    const [items, setItems] = useState<AgentShareProviderItem[]>([]);
    const [selectedShareId, setSelectedShareId] = useState<string | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [busyId, setBusyId] = useState<string | null>(null);
    const [localProviders, setLocalProviders] = useState<LocalProviderOption[]>([]);
    const [fetchedModelsByProv, setFetchedModelsByProv] = useState<Record<string, string[]>>(() => getInitialCachedProviderModelsMap());
    const [fetchingProvMap, setFetchingProvMap] = useState<Record<string, boolean>>({});
    const [customModelInputMap, setCustomModelInputMap] = useState<Record<string, boolean>>({});
    const [focusedQuota, setFocusedQuota] = useState<{ shareId: string; ruleIdx: number; field: QuotaFieldKey } | null>(null);

    // Outgoing Agent Share request modal state (allows requesting peer models right from this panel)
    const [requestModalOpen, setRequestModalOpen] = useState(false);
    const [requestTargetMode, setRequestTargetMode] = useState<'peer' | 'self'>('peer');
    const [requestContact, setRequestContact] = useState('');
    const [requestNote, setRequestNote] = useState('');
    const [requestSubmitting, setRequestSubmitting] = useState(false);

    const inFlightProvRef = useRef<Set<string>>(new Set());
    const mountedRef = useRef(true);
    const localProvidersById = useMemo(
        () => new Map(localProviders.map((p) => [p.id, p])),
        [localProviders],
    );
    const [draftRulesByShare, setDraftRulesByShare] = useState<Record<string, AgentShareModelRule[]>>({});
    const [dirtyMap, setDirtyMap] = useState<Record<string, boolean>>({});
    const dirtyByShareRef = useRef<Record<string, boolean>>({});
    const loadSeqRef = useRef(0);
    const detailSeqRef = useRef(0);
    const periodSeqRef = useRef(0);
    const eventReloadTimerRef = useRef<number | null>(null);
    const [dragSource, setDragSource] = useState<{ shareId: string; fromIndex: number } | null>(null);
    const [dragOver, setDragOver] = useState<{ shareId: string; index: number } | null>(null);
    const dragRef = useRef<{ shareId: string; fromIndex: number; startY: number; active: boolean } | null>(null);
    const dragCleanupRef = useRef<(() => void) | null>(null);

    const DETAIL_PAGE_SIZE = 50;
    const [detailItem, setDetailItem] = useState<AgentShareProviderItem | null>(null);
    const [detailUsage, setDetailUsage] = useState<AgentShareUsageSnapshot[]>([]);
    const [detailHistory, setDetailHistory] = useState<AgentShareUsageLedgerEntry[]>([]);
    const [detailPage, setDetailPage] = useState(1);
    const [detailTotal, setDetailTotal] = useState(0);
    const [detailLoading, setDetailLoading] = useState(false);
    const [detailExporting, setDetailExporting] = useState(false);
    const [detailClearing, setDetailClearing] = useState(false);
    const [detailPeriod, setDetailPeriod] = useState<AgentShareUsageGranularity>('day');
    const [detailPeriodBuckets, setDetailPeriodBuckets] = useState<AgentShareUsagePeriodBucket[]>([]);
    const [detailPeriodLoading, setDetailPeriodLoading] = useState(false);

    const activeDetailItem = useMemo(() => {
        if (!detailItem) return null;
        return items.find((i) => i.relation.id === detailItem.relation.id) ?? null;
    }, [detailItem, items]);

    useEffect(() => {
        if (detailItem && !loading && !activeDetailItem) {
            setDetailItem(null);
        }
    }, [detailItem, loading, activeDetailItem]);

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            dragCleanupRef.current?.();
        };
    }, []);

    const loadUsagePeriodStats = useCallback(async (shareId: string, granularity: AgentShareUsageGranularity) => {
        const seq = ++periodSeqRef.current;
        setDetailPeriod(granularity);
        setDetailPeriodLoading(true);
        try {
            const buckets = await getAgentShareUsageByPeriod(shareId, granularity, 0);
            if (seq !== periodSeqRef.current) return;
            setDetailPeriodBuckets(Array.isArray(buckets) ? buckets : []);
        } catch {
            if (seq !== periodSeqRef.current) return;
            setDetailPeriodBuckets([]);
        } finally {
            if (seq === periodSeqRef.current) {
                setDetailPeriodLoading(false);
            }
        }
    }, []);

    const openUsageDetail = useCallback(async (item: AgentShareProviderItem, page = 1) => {
        const seq = ++detailSeqRef.current;
        const targetPage = Math.max(1, page);
        setDetailItem(item);
        setDetailPage(targetPage);
        setDetailLoading(true);
        void loadUsagePeriodStats(item.relation.id, detailPeriod);
        try {
            const [usage, pageData] = await Promise.all([
                getAgentShareModelUsage(item.relation.id),
                getAgentShareUsageHistoryPage(item.relation.id, targetPage, DETAIL_PAGE_SIZE),
            ]);
            if (seq !== detailSeqRef.current) return;
            setDetailUsage(Array.isArray(usage) ? usage : []);
            setDetailHistory(Array.isArray(pageData?.items) ? pageData.items : []);
            setDetailTotal(typeof pageData?.total === 'number' ? pageData.total : 0);
            setDetailPage(typeof pageData?.page === 'number' && pageData.page > 0 ? pageData.page : targetPage);
        } catch (err: any) {
            if (seq !== detailSeqRef.current) return;
            showToastMessage?.(err?.message || String(err), 4000);
            setDetailUsage(item.usage || []);
            setDetailHistory([]);
            setDetailTotal(0);
        } finally {
            if (seq === detailSeqRef.current) {
                setDetailLoading(false);
            }
        }
    }, [detailPeriod, loadUsagePeriodStats, showToastMessage]);

    const handleExportDetailUsage = useCallback(async (item: AgentShareProviderItem) => {
        if (detailExporting) return;
        setDetailExporting(true);
        try {
            const savedPath = await exportAgentShareUsageHistoryCSV(item.relation.id);
            if (savedPath) {
                showToastMessage?.(
                    t(`Exported usage history to ${savedPath}`, `用量记录已导出至：${savedPath}`, `用量記錄已匯出至：${savedPath}`),
                    4000,
                );
            }
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setDetailExporting(false);
        }
    }, [detailExporting, showToastMessage, t]);

    const displayPeerLabel = useCallback(
        (rel: { consumer_name?: string; consumer_contact?: string; consumer_machine_id?: string; provider_machine_id?: string }) =>
            isSelfAgentShareRelation(rel)
                ? t('This Machine (Self)', '本机 (Self)', '本機 (Self)')
                : formatPeerLabel(rel.consumer_name, rel.consumer_contact),
        [t],
    );

    const handleClearDetailUsage = useCallback(async (item: AgentShareProviderItem) => {
        if (detailClearing) return;
        const peer = displayPeerLabel(item.relation);
        const ok = await showConfirm(
            t(
                `Clear all usage history records for ${peer}? This also resets their 5h/daily/monthly used token counters and cannot be undone.`,
                `确定清除「${peer}」的全部用量记录吗？清除后该用户的 5 小时/天/月已用 Token 统计也会同步归零，且不可恢复。`,
                `確定清除「${peer}」的全部用量記錄嗎？清除後該用戶的 5 小時/天/月已用 Token 統計也會同步歸零，且無法復原。`,
            ),
            t('Clear Usage History', '清除用量记录', '清除用量記錄'),
        );
        if (!ok) return;
        setDetailClearing(true);
        try {
            const deleted = await clearAgentShareUsageHistory(item.relation.id);
            showToastMessage?.(
                t(`Cleared ${deleted} usage record(s).`, `已清除 ${deleted} 条用量记录`, `已清除 ${deleted} 條用量記錄`),
                3000,
            );
            await openUsageDetail(item, 1);
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setDetailClearing(false);
        }
    }, [detailClearing, openUsageDetail, showConfirm, showToastMessage, t]);

    const closeRequestModal = useCallback(() => {
        setRequestModalOpen(false);
        setRequestTargetMode('peer');
    }, []);

    useEffect(() => {
        if (!detailItem && !requestModalOpen) return;
        const onKey = (ev: KeyboardEvent) => {
            if (ev.key === 'Escape') {
                if (requestModalOpen) closeRequestModal();
                else if (detailItem) setDetailItem(null);
            }
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [closeRequestModal, detailItem, requestModalOpen]);

    const loadAll = useCallback(async () => {
        if (eventReloadTimerRef.current !== null) {
            window.clearTimeout(eventReloadTimerRef.current);
            eventReloadTimerRef.current = null;
        }
        const seq = ++loadSeqRef.current;
        setLoading(true);
        setError('');
        try {
            const [shareItems, llmData] = await Promise.all([
                listAgentShareProviderItems('all'),
                GetMaclawLLMProviders(),
            ]);
            if (seq !== loadSeqRef.current) return;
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
                        url: String(p.url || ''),
                        key: String(p.key || ''),
                        protocol: String(p.protocol || 'openai'),
                        authType: String(p.auth_type || ''),
                        agentType: String(p.agent_type || ''),
                        isHubService: Boolean(p.is_hub_service),
                    };
                })
                .filter((p) => p.id !== '');
            setLocalProviders(provList);

            const normalized = Array.isArray(shareItems) ? shareItems : [];
            const liveIDs = new Set(normalized.map((item) => item.relation.id));
            let dirtyChanged = false;
            for (const sid of Object.keys(dirtyByShareRef.current)) {
                if (!liveIDs.has(sid)) {
                    delete dirtyByShareRef.current[sid];
                    dirtyChanged = true;
                }
            }
            if (dirtyChanged) {
                setDirtyMap((prev) => {
                    const next: Record<string, boolean> = {};
                    for (const sid of Object.keys(prev)) {
                        if (liveIDs.has(sid)) next[sid] = prev[sid];
                    }
                    return next;
                });
            }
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
            if (seq !== loadSeqRef.current) return;
            setError(err?.message || String(err));
        } finally {
            if (seq === loadSeqRef.current) {
                setLoading(false);
            }
        }
    }, []);

    useEffect(() => {
        void loadAll();
    }, [loadAll]);

    useEffect(() => {
        const handler = () => {
            if (eventReloadTimerRef.current !== null) {
                window.clearTimeout(eventReloadTimerRef.current);
            }
            eventReloadTimerRef.current = window.setTimeout(() => {
                eventReloadTimerRef.current = null;
                void loadAll();
            }, 150);
        };
        const cleanup = EventsOn('agentshare:updated', handler);
        return () => {
            if (eventReloadTimerRef.current !== null) {
                window.clearTimeout(eventReloadTimerRef.current);
                eventReloadTimerRef.current = null;
            }
            if (typeof cleanup === 'function') cleanup();
            else EventsOff('agentshare:updated');
        };
    }, [loadAll]);

    const stats = useMemo(() => {
        let all = 0;
        let pending = 0;
        let active = 0;
        let paused = 0;
        let rejected = 0;
        let ignored = 0;
        let totalModels = 0;
        let usedToday = 0;

        for (const item of items) {
            const st = item.relation.status;
            if (st === 'revoked') continue;
            all += 1;
            if (st === 'pending') pending += 1;
            else if (st === 'active') active += 1;
            else if (st === 'paused') paused += 1;
            else if (st === 'rejected') rejected += 1;
            else if (st === 'ignored') ignored += 1;

            if (st === 'active' || st === 'paused') {
                totalModels += (item.rules || []).length;
                for (const u of item.usage || []) {
                    usedToday += u.used_daily_tokens || 0;
                }
            }
        }

        return { all, pending, accepted: active + paused, active, paused, rejected, ignored, totalModels, usedToday };
    }, [items]);

    // Order list ergonomically: pending requests first, then active, paused, ignored, rejected.
    const filteredItems = useMemo(() => {
        const statusOrder: Record<string, number> = {
            pending: 0,
            active: 1,
            paused: 2,
            ignored: 3,
            rejected: 4,
        };
        const q = searchQuery.trim().toLowerCase();
        return items
            .filter((item) => {
                const st = item.relation.status;
                if (st === 'revoked') return false;
                if (filter === 'accepted' && st !== 'active' && st !== 'paused') return false;
                if (filter !== 'all' && filter !== 'accepted' && st !== filter) return false;
                if (!q) return true;
                const rules = draftRulesByShare[item.relation.id] || item.rules || [];
                const hay = [
                    item.relation.consumer_name,
                    item.relation.consumer_contact,
                    item.relation.note,
                    ...rules.map((r) => `${r.local_model} ${r.exposed_model_id}`),
                ]
                    .filter(Boolean)
                    .join(' ')
                    .toLowerCase();
                return hay.includes(q);
            })
            .sort((a, b) => {
                const oa = statusOrder[a.relation.status] ?? 9;
                const ob = statusOrder[b.relation.status] ?? 9;
                if (oa !== ob) return oa - ob;
                return (b.relation.updated_at || b.relation.created_at || 0) - (a.relation.updated_at || a.relation.created_at || 0);
            });
    }, [items, filter, searchQuery, draftRulesByShare]);

    const selectedItem = useMemo(() => {
        if (selectedShareId) {
            const hit = filteredItems.find((i) => i.relation.id === selectedShareId);
            if (hit) return hit;
        }
        return filteredItems[0] || null;
    }, [filteredItems, selectedShareId]);

    const markDirty = useCallback((shareId: string, dirty: boolean) => {
        dirtyByShareRef.current[shareId] = dirty;
        setDirtyMap((prev) => (prev[shareId] === dirty ? prev : { ...prev, [shareId]: dirty }));
    }, []);

    const updateShareRules = useCallback((shareId: string, updater: (prev: AgentShareModelRule[]) => AgentShareModelRule[]) => {
        setDraftRulesByShare((prev) => {
            const nextList = updater(prev[shareId] || []).map((r, idx) => ({ ...r, sort_order: idx }));
            return { ...prev, [shareId]: nextList };
        });
        markDirty(shareId, true);
    }, [markDirty]);

    const handleResetDraft = (item: AgentShareProviderItem) => {
        const sid = item.relation.id;
        setFocusedQuota(null);
        setDraftRulesByShare((prev) => ({ ...prev, [sid]: item.rules || [] }));
        markDirty(sid, false);
    };

    const fetchModelsForProvider = useCallback(async (prov: LocalProviderOption, force = false) => {
        if (!prov || !prov.id) return;
        const cacheKey = providerModelsCacheKey(prov);
        if (inFlightProvRef.current.has(prov.id)) return;
        if (!force) {
            const cached = getCachedProviderModels(cacheKey);
            if (cached) {
                setFetchedModelsByProv((prev) => (prev[prov.id] === cached ? prev : { ...prev, [prov.id]: cached }));
                return;
            }
        }
        const isCodeGen = prov.name.toLowerCase() === 'codegen' || prov.authType === 'sso';
        const isManagedAuth = prov.authType === 'oauth' || prov.authType === 'sso' || prov.isHubService;
        if (!isCodeGen && !prov.url) return;
        if (!isCodeGen && !isManagedAuth && !prov.key) return;

        inFlightProvRef.current.add(prov.id);
        setFetchingProvMap((prev) => ({ ...prev, [prov.id]: true }));
        try {
            const list = isCodeGen
                ? await FetchCodeGenModels()
                : await FetchProviderModels(
                    prov.url,
                    prov.key,
                    prov.protocol || 'openai',
                    prov.agentType || '',
                    providerNameForModelFetch(prov.name) || undefined,
                );
            if (!mountedRef.current) return;
            const ids = Array.from(
                new Set(
                    (list || [])
                        .map((m) => String(m?.id || m?.name || '').trim())
                        .filter(Boolean),
                ),
            );
            if (ids.length > 0) {
                providerModelsCache.set(cacheKey, { models: ids, fetchedAt: Date.now() });
                setFetchedModelsByProv((prev) => ({ ...prev, [prov.id]: ids }));
            } else {
                if (!force) {
                    providerModelsCache.set(cacheKey, { models: [], fetchedAt: Date.now() });
                } else {
                    showToastMessage?.(t('No models returned by this provider.', '该服务商未返回可用模型列表', '該服務商未返回可用模型列表'), 3000);
                }
            }
        } catch (err: any) {
            if (!mountedRef.current) return;
            if (force) {
                providerModelsCache.delete(cacheKey);
                showToastMessage?.(err?.message || String(err), 4000);
            } else {
                providerModelsCache.set(cacheKey, { models: [], fetchedAt: Date.now() });
            }
        } finally {
            inFlightProvRef.current.delete(prov.id);
            if (mountedRef.current) {
                setFetchingProvMap((prev) => ({ ...prev, [prov.id]: false }));
            }
        }
    }, [showToastMessage, t]);

    // Fetch full model lists lazily for providers referenced by the currently selected peer.
    useEffect(() => {
        if (localProvidersById.size === 0 || !selectedItem) return;
        const rules = draftRulesByShare[selectedItem.relation.id] || selectedItem.rules || [];
        const usedIds = new Set<string>();
        for (const r of rules) {
            if (r.local_provider_id) usedIds.add(r.local_provider_id);
        }
        for (const pid of usedIds) {
            const prov = localProvidersById.get(pid);
            if (!prov || inFlightProvRef.current.has(pid) || getCachedProviderModels(providerModelsCacheKey(prov)) !== null) continue;
            void fetchModelsForProvider(prov, false);
        }
    }, [localProvidersById, selectedItem, draftRulesByShare, fetchModelsForProvider]);

    const handleAddModelRule = (shareId: string) => {
        const firstProv = localProviders[0];
        if (firstProv) {
            void fetchModelsForProvider(firstProv, false);
        }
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

    const moveRule = useCallback((shareId: string, fromIdx: number, toIdx: number, refocusHandle = false) => {
        if (fromIdx === toIdx || toIdx < 0) return;
        setFocusedQuota(null);
        updateShareRules(shareId, (prev) => {
            if (fromIdx < 0 || fromIdx >= prev.length || toIdx >= prev.length) return prev;
            const copy = [...prev];
            const [moved] = copy.splice(fromIdx, 1);
            copy.splice(toIdx, 0, moved);
            return copy;
        });
        if (refocusHandle) {
            window.requestAnimationFrame(() => {
                const handles = document.querySelectorAll<HTMLButtonElement>('[data-agentshare-handle-share]');
                for (const btn of handles) {
                    if (btn.dataset.agentshareHandleShare === shareId && Number(btn.dataset.agentshareHandleIndex) === toIdx) {
                        btn.focus();
                        break;
                    }
                }
            });
        }
    }, [updateShareRules]);

    // Pointer-event drag reorder (per AGENTS.md: never use HTML5 DnD inside Wails WebView2).
    const beginRuleDrag = (shareId: string, index: number, e: React.PointerEvent<HTMLButtonElement>) => {
        if (e.button !== 0) return;
        e.preventDefault();
        dragRef.current = { shareId, fromIndex: index, startY: e.clientY, active: false };
        const findRuleRow = (clientX: number, clientY: number): HTMLElement | null => {
            const el = document.elementFromPoint(clientX, clientY) as HTMLElement | null;
            const row = el?.closest<HTMLElement>('[data-agentshare-rule-share]');
            return row && row.dataset.agentshareRuleShare === shareId ? row : null;
        };
        const onMove = (ev: PointerEvent) => {
            const cur = dragRef.current;
            if (!cur) return;
            if (!cur.active && Math.abs(ev.clientY - cur.startY) < 6) return;
            if (!cur.active) {
                cur.active = true;
                setDragSource({ shareId, fromIndex: index });
                document.body.classList.add('as-dragging');
            }
            const row = findRuleRow(ev.clientX, ev.clientY);
            if (row) {
                const targetIdx = Number(row.dataset.agentshareRuleIndex);
                if (!Number.isNaN(targetIdx)) {
                    setDragOver(targetIdx !== cur.fromIndex ? { shareId, index: targetIdx } : null);
                }
            }
        };
        const cleanup = () => {
            window.removeEventListener('pointermove', onMove);
            window.removeEventListener('pointerup', onUp);
            window.removeEventListener('pointercancel', onCancel);
            window.removeEventListener('blur', onCancel);
            window.removeEventListener('keydown', onKey);
            document.body.classList.remove('as-dragging');
            setDragSource(null);
            setDragOver(null);
            dragRef.current = null;
            dragCleanupRef.current = null;
        };
        dragCleanupRef.current = cleanup;
        const onUp = (ev: PointerEvent) => {
            const cur = dragRef.current;
            if (cur?.active) {
                const row = findRuleRow(ev.clientX, ev.clientY);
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

    const handleSubmitRequest = async (ev: React.FormEvent) => {
        ev.preventDefault();
        if (requestSubmitting) return;
        if (requestTargetMode === 'self') {
            setRequestSubmitting(true);
            try {
                const created = await createSelfAgentShare(requestNote.trim());
                setRequestModalOpen(false);
                setRequestContact('');
                setRequestNote('');
                setRequestTargetMode('peer');
                await loadAll();
                if (created?.id) {
                    setSelectedShareId(created.id);
                }
                showToastMessage?.(
                    created?.status === 'paused'
                        ? t(
                              'A self Agent Share already exists (currently paused). Resume it on the right.',
                              '已存在本机 Agent Share（当前已暂停），可在右侧点击恢复。',
                              '已存在本機 Agent Share（目前暫停中），可在右側點擊恢復。',
                          )
                        : t(
                              'Self Agent Share is active. Bind your intranet model on the right for Cloud Agent / MBot.',
                              '已直接生成并启用本机 Agent Share，请在右侧绑定内网模型供云端 Agent / MBot 使用。',
                              '已直接產生並啟用本機 Agent Share，請在右側綁定內網模型供雲端 Agent / MBot 使用。',
                          ),
                    4500,
                );
            } catch (err: any) {
                showToastMessage?.(err?.message || String(err), 4000);
            } finally {
                setRequestSubmitting(false);
            }
            return;
        }
        const contact = requestContact.trim();
        if (!contact) return;
        setRequestSubmitting(true);
        try {
            await requestAgentShare(contact, requestNote.trim());
            setRequestModalOpen(false);
            setRequestContact('');
            setRequestNote('');
            setRequestTargetMode('peer');
            showToastMessage?.(
                t(
                    'Agent Share request sent. Once approved, the peer will appear in LLM Config.',
                    '已发送 Agent Share 申请，对方接受后将自动出现在「大模型配置」的服务商列表中',
                    '已發送 Agent Share 申請，對方接受後將自動出現在「大模型配置」的服務商列表中',
                ),
                4000,
            );
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setRequestSubmitting(false);
        }
    };

    const handleRespond = async (shareId: string, action: 'accept' | 'reject' | 'ignore') => {
        setBusyId(shareId);
        try {
            await respondAgentShareRequest(shareId, action);
            const msg = action === 'accept'
                ? t('Request accepted. Configure models on the right.', '已接受申请，请为该用户配置本地服务商和模型', '已接受申請，請為該用戶配置本地服務商與模型')
                : action === 'reject'
                    ? t('Request rejected.', '已拒绝该申请', '已拒絕該申請')
                    : t('Request ignored.', '已忽略该申请', '已忽略該申請');
            showToastMessage?.(msg, 3000);
            if (action === 'accept') {
                if (filter === 'pending' || filter === 'ignored') {
                    setFilter('accepted');
                }
                setSelectedShareId(shareId);
            }
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const handleSaveModels = useCallback(async (shareId: string) => {
        const rawRules = draftRulesByShare[shareId] || [];
        for (let i = 0; i < rawRules.length; i += 1) {
            const r = rawRules[i];
            if (!String(r.local_provider_id || '').trim() || !String(r.local_model || '').trim()) {
                showToastMessage?.(
                    t(
                        `Rule #${i + 1} is missing a local provider or model name.`,
                        `第 #${i + 1} 条规则缺少本地服务商或本地模型名称`,
                        `第 #${i + 1} 條規則缺少本地服務商或本地模型名稱`,
                    ),
                    4000,
                );
                return;
            }
        }
        const normalizedRules = rawRules.map((r, idx) => ({
            ...r,
            share_id: shareId,
            sort_order: idx,
            local_model: r.local_model.trim(),
            exposed_model_id: (r.exposed_model_id || r.local_model || '').trim(),
        }));
        if (normalizedRules.length > 0 && !normalizedRules.some((r) => r.is_default)) {
            const firstEnabled = normalizedRules.findIndex((r) => r.enabled);
            const promoteIdx = firstEnabled >= 0 ? firstEnabled : 0;
            normalizedRules[promoteIdx] = { ...normalizedRules[promoteIdx], is_default: true };
        }
        setBusyId(shareId);
        try {
            await saveAgentShareGrantModels(shareId, normalizedRules);
            markDirty(shareId, false);
            showToastMessage?.(t('Agent Share models saved.', '模型与配额配置已保存并同步给对端', '模型與配額配置已儲存並同步給對端'), 3000);
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    }, [draftRulesByShare, loadAll, markDirty, showToastMessage, t]);

    // Ctrl+S / Cmd+S keyboard shortcut saves the currently selected peer's draft rules.
    useEffect(() => {
        const onKeyDown = (ev: KeyboardEvent) => {
            if (!(ev.ctrlKey || ev.metaKey) || ev.key.toLowerCase() !== 's') return;
            if (!selectedItem) return;
            const sid = selectedItem.relation.id;
            const st = selectedItem.relation.status;
            if ((st !== 'active' && st !== 'paused') || !dirtyByShareRef.current[sid] || busyId === sid) return;
            ev.preventDefault();
            void handleSaveModels(sid);
        };
        window.addEventListener('keydown', onKeyDown);
        return () => window.removeEventListener('keydown', onKeyDown);
    }, [selectedItem, busyId, handleSaveModels]);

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
        const peer = displayPeerLabel(item.relation);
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
            markDirty(item.relation.id, false);
            showToastMessage?.(t('Agent Share deleted and peer notified.', '已删除分享并通知对端停用', '已刪除分享並通知對端停用'), 3000);
            await loadAll();
        } catch (err: any) {
            showToastMessage?.(err?.message || String(err), 4000);
        } finally {
            setBusyId(null);
        }
    };

    const renderStatusBadge = (status: string) => {
        const map: Record<string, { label: string; cls: string }> = {
            pending: { label: t('Pending', '待处理', '待處理'), cls: 'as-badge--pending' },
            active: { label: t('Active', '运行中', '運行中'), cls: 'as-badge--active' },
            paused: { label: t('Paused', '已暂停', '已暫停'), cls: 'as-badge--paused' },
            rejected: { label: t('Rejected', '已拒绝', '已拒絕'), cls: 'as-badge--rejected' },
            ignored: { label: t('Ignored', '已忽略', '已忽略'), cls: 'as-badge--ignored' },
        };
        const cfg = map[status] || { label: status, cls: 'as-badge--ignored' };
        return (
            <span className={`as-badge ${cfg.cls}`}>
                <span className="as-badge__dot" aria-hidden="true" />
                {cfg.label}
            </span>
        );
    };

    const tabs: { id: StatusFilter; label: string; count: number; highlight?: boolean }[] = [
        { id: 'all', label: t('All', '全部', '全部'), count: stats.all },
        { id: 'pending', label: t('Pending', '待处理', '待處理'), count: stats.pending, highlight: stats.pending > 0 },
        { id: 'accepted', label: t('Accepted', '已接受', '已接受'), count: stats.accepted },
        { id: 'rejected', label: t('Rejected', '已拒绝', '已拒絕'), count: stats.rejected },
        { id: 'ignored', label: t('Ignored', '已忽略', '已忽略'), count: stats.ignored },
    ];

    const hasActiveFilterOrSearch = filter !== 'all' || searchQuery.trim() !== '';

    const quotaFieldLabel = (field: QuotaFieldKey) => {
        switch (field) {
            case 'limit_5h_tokens':
                return t('5h Limit', '5 小时上限', '5 小時上限');
            case 'limit_daily_tokens':
                return t('Daily Limit', '每日上限', '每日上限');
            case 'limit_monthly_tokens':
                return t('Monthly Limit', '每月上限', '每月上限');
        }
    };

    const renderRolesGuide = () => (
        <>
            <div className="as-roles" aria-label={t('How to use Agent Share', 'Agent Share 使用方法', 'Agent Share 使用方法')}>
                <div className="as-role-card">
                    <div className="as-role-card__head">
                        <h5 className="as-role-card__title">
                            {t('Use someone else\'s model', '使用他人的模型', '使用他人的模型')}
                        </h5>
                        <span className="as-role-card__tag">{t('Consumer', '使用方', '使用方')}</span>
                    </div>
                    <ol className="as-role-card__list">
                        <li>
                            {t('Click ', '点击上方 ', '點擊上方 ')}
                            <span className="as-inline-code">+ {t('Request Share', '发起申请', '發起申請')}</span>
                            {t(' (or in ', '（或在 ', '（或在 ')}
                            <strong>{t('LLM Config', '大模型配置', '大模型配置')}</strong>
                            {t(') and enter the peer\'s email or phone.', ' 中点击 + Agent Share），输入对方邮箱或手机号。', ' 中點擊 + Agent Share），輸入對方電子郵件或手機號碼。')}
                        </li>
                        <li>
                            {t(
                                'Once approved, the shared models appear automatically as one provider with no API Key needed.',
                                '对方接受并分配模型后，将自动出现在你的服务商列表中，无需填写 API Key 即可直接选用。',
                                '對方接受並分配模型後，將自動出現在你的服務商列表中，無需填寫 API Key 即可直接選用。',
                            )}
                        </li>
                    </ol>
                </div>

                <div className="as-role-card">
                    <div className="as-role-card__head">
                        <h5 className="as-role-card__title">
                            {t('Share my local models', '共享我的本地模型', '共享我的本地模型')}
                        </h5>
                        <span className="as-role-card__tag">{t('Provider', '提供方', '提供方')}</span>
                    </div>
                    <ol className="as-role-card__list">
                        <li>
                            {t('Select an incoming request in the left list and click ', '在左侧列表选中待处理请求并点击 ', '在左側列表選中待處理請求並點擊 ')}
                            <strong>{t('Accept', '接受', '接受')}</strong>
                            {t(', then add one or more local models with independent 5h/daily/monthly limits.', '，然后添加一个或多个本地模型并独立设置 5 小时 / 日 / 月 Token 上限。', '，然後新增一個或多個本地模型並獨立設定 5 小時 / 日 / 月 Token 上限。')}
                        </li>
                        <li>
                            {t(
                                'Drag or reorder rules to set failover priority: traffic shifts to the next rule only when the previous is out of quota or unavailable.',
                                '拖拽或上下微调优先级顺序：仅当上一个模型配额用尽或不可用时自动顺延至下一个。',
                                '拖曳或上下微調優先級順序：僅當上一個模型配額用盡或不可用時自動順延至下一個。',
                            )}
                        </li>
                    </ol>
                </div>
            </div>
            <p className="as-guide__note">
                {t(
                    'All Agent Share traffic is forwarded as standard OpenAI-compatible protocol. Your local API keys never leave this machine.',
                    '说明：所有共享流量均由本机统一按 OpenAI 兼容协议转发，你的本地 API Key 绝不外泄。',
                    '說明：所有共享流量均由本機統一按 OpenAI 相容協議轉發，你的本地 API Key 絕不外洩。',
                )}
            </p>
        </>
    );

    const renderSelectedDetail = (item: AgentShareProviderItem) => {
        const rel = item.relation;
        const shareId = rel.id;
        const rules = draftRulesByShare[shareId] || [];
        const usageByRule = new Map<string, AgentShareUsageSnapshot>(
            (item.usage || []).map((u) => [u.model_rule_id, u]),
        );
        const isAccepted = rel.status === 'active' || rel.status === 'paused';
        const isBusy = busyId === shareId;
        const isDirty = Boolean(dirtyMap[shareId]);
        const peerLabel = isSelfAgentShareRelation(rel)
            ? t('This Machine (Self)', '本机 (Self)', '本機 (Self)')
            : formatPeerLabel(rel.consumer_name, rel.consumer_contact);
        const peerTodayTokens = (item.usage || []).reduce((acc, u) => acc + (u.used_daily_tokens || 0), 0);
        const peer5hTokens = (item.usage || []).reduce((acc, u) => acc + (u.used_5h_tokens || 0), 0);

        return (
            <section className={`as-detail${isDirty ? ' as-detail--dirty' : ''}`} aria-label={peerLabel}>
                <div className="as-detail__header">
                    <div className="as-detail__identity">
                        <div className="as-avatar" aria-hidden="true">
                            {getPeerInitial(rel.consumer_name, rel.consumer_contact)}
                        </div>
                        <div className="as-detail__meta">
                            <div className="as-detail__title-row">
                                <span className="as-detail__peer">{peerLabel}</span>
                                {renderStatusBadge(rel.status)}
                                {isDirty && (
                                    <span className="as-badge as-badge--dirty">
                                        {t('Unsaved', '未保存', '未儲存')}
                                    </span>
                                )}
                            </div>
                            <div className="as-detail__sub">
                                {rel.created_at ? (
                                    <span>
                                        {t('Created', '创建于', '建立於')} {new Date(rel.created_at).toLocaleString()}
                                    </span>
                                ) : null}
                                {isAccepted && (
                                    <span>
                                        {t(`5h: ${formatTokens(peer5hTokens)}`, `近 5h: ${formatTokens(peer5hTokens)}`, `近 5h: ${formatTokens(peer5hTokens)}`)}
                                        {' · '}
                                        {t(`Today: ${formatTokens(peerTodayTokens)}`, `今日: ${formatTokens(peerTodayTokens)}`, `今日: ${formatTokens(peerTodayTokens)}`)}
                                    </span>
                                )}
                            </div>
                        </div>
                    </div>

                    {isAccepted && (
                        <div className="as-detail__actions">
                            <button
                                type="button"
                                className="as-btn as-btn--sm"
                                disabled={isBusy}
                                onClick={() => void openUsageDetail(item)}
                            >
                                <ActivityIcon />
                                {t('Usage', '用量详情', '用量詳情')}
                            </button>
                            <button
                                type="button"
                                className="as-btn as-btn--sm"
                                disabled={isBusy}
                                onClick={() => void handleTogglePause(shareId, rel.status === 'paused')}
                            >
                                {rel.status === 'paused' ? t('Resume', '恢复', '恢復') : t('Pause', '暂停', '暫停')}
                            </button>
                            <button
                                type="button"
                                className="as-btn as-btn--ghost-danger as-btn--sm"
                                disabled={isBusy}
                                onClick={() => void handleDelete(item)}
                            >
                                <TrashIcon />
                                {t('Delete', '删除', '刪除')}
                            </button>
                        </div>
                    )}
                </div>

                {rel.status === 'paused' && (
                    <div className="as-detail__banner as-detail__banner--paused">
                        <AlertIcon />
                        <span>
                            {t(
                                'Sharing is paused for this user. Their client currently shows "Paused" and new calls are blocked until resumed.',
                                '对该用户的分享已暂停，对端同步显示「已暂停」并拦截新调用，点击上方「恢复」可立即重新启用。',
                                '對該用戶的分享已暫停，對端同步顯示「已暫停」並攔截新呼叫，點擊上方「恢復」可立即重新啟用。',
                            )}
                        </span>
                    </div>
                )}

                {rel.note && (
                    <div className="as-detail__note-box">
                        <div className="as-detail__note-label">{t('Request Note', '申请备注', '申請備註')}</div>
                        <div>{rel.note}</div>
                    </div>
                )}

                {!isAccepted ? (
                    <div className="as-review-body">
                        <p className="as-review-desc">
                            {rel.status === 'pending'
                                ? t(
                                    'Accepting this request creates a shared provider on the peer\'s client. You control which local models are exposed, their failover priority, and per-model token limits — your API keys stay on this machine.',
                                    '接受申请后，对方服务商列表中将自动创建 Agent Share 实例。你可以在右侧为对方配置可用的本地模型、顺延优先级与独立 Token 上限，本地 API Key 绝不会发送给对方。',
                                    '接受申請後，對方服務商列表中將自動建立 Agent Share 實例。你可以在右側為對方配置可用的本地模型、順延優先級與獨立 Token 上限，本地 API Key 絕不會發送給對方。',
                                )
                                : rel.status === 'ignored'
                                    ? t(
                                        'This request was ignored. You can still accept or reject it at any time.',
                                        '该申请当前处于已忽略状态，你仍可随时重新接受或拒绝。',
                                        '該申請目前處於已忽略狀態，你仍可隨時重新接受或拒絕。',
                                    )
                                    : t(
                                        'This request has been rejected and archived.',
                                        '该申请已被拒绝并归档。',
                                        '該申請已被拒絕並歸檔。',
                                    )}
                        </p>
                        {(rel.status === 'pending' || rel.status === 'ignored') && (
                            <div className="as-review-actions">
                                <button
                                    type="button"
                                    className="as-btn as-btn--primary"
                                    disabled={isBusy}
                                    onClick={() => void handleRespond(shareId, 'accept')}
                                >
                                    {t('Accept & Configure Models', '接受并配置模型', '接受並配置模型')}
                                </button>
                                <button
                                    type="button"
                                    className="as-btn as-btn--danger"
                                    disabled={isBusy}
                                    onClick={() => void handleRespond(shareId, 'reject')}
                                >
                                    {t('Reject', '拒绝', '拒絕')}
                                </button>
                                {rel.status === 'pending' && (
                                    <button
                                        type="button"
                                        className="as-btn as-btn--ghost"
                                        disabled={isBusy}
                                        onClick={() => void handleRespond(shareId, 'ignore')}
                                    >
                                        {t('Ignore', '忽略', '忽略')}
                                    </button>
                                )}
                            </div>
                        )}
                    </div>
                ) : (
                    <div className="as-rules-body">
                        <div className="as-rules-bar">
                            <div className="as-rules-bar__left">
                                <span className="as-rules-bar__title">
                                    {t(`Model Routing & Quotas (${rules.length})`, `模型路由与配额（${rules.length}）`, `模型路由與配額（${rules.length}）`)}
                                </span>
                                <span className="as-rules-bar__hint">
                                    {t(
                                        'Presented as one provider to the peer. Fails over #1 → #N only when out of quota or unavailable.',
                                        '对端统一显示为单个服务商；按 #1 → #N 顺序调用，仅配额用尽或不可用时顺延切换。',
                                        '對端統一顯示為單個服務商；按 #1 → #N 順序呼叫，僅配額用盡或不可用時順延切換。',
                                    )}
                                </span>
                            </div>
                            <button
                                type="button"
                                className="as-btn as-btn--soft as-btn--sm"
                                onClick={() => handleAddModelRule(shareId)}
                                disabled={localProviders.length === 0}
                            >
                                <PlusIcon />
                                {t('Add Model', '添加模型', '新增模型')}
                            </button>
                        </div>

                        {rules.length === 0 ? (
                            <div className="as-rules-empty">
                                <span>
                                    {t(
                                        'No models configured yet. Add one or more local providers to start sharing.',
                                        '尚未配置可用模型，添加一个或多个本地服务商模型即可开始共享。',
                                        '尚未配置可用模型，新增一個或多個本地服務商模型即可開始共享。',
                                    )}
                                </span>
                                <button
                                    type="button"
                                    className="as-btn as-btn--primary as-btn--sm"
                                    onClick={() => handleAddModelRule(shareId)}
                                    disabled={localProviders.length === 0}
                                >
                                    <PlusIcon />
                                    {t('Add First Model', '添加第一个模型', '新增第一個模型')}
                                </button>
                            </div>
                        ) : (
                            <div className="as-rule-list">
                                {rules.map((rule, idx) => {
                                    const prov = localProvidersById.get(rule.local_provider_id);
                                    const usage = usageByRule.get(rule.id);
                                    const isDragSource = dragSource?.shareId === shareId && dragSource?.fromIndex === idx;
                                    const isDragTarget = dragOver?.shareId === shareId && dragOver?.index === idx;
                                    const used5h = usage?.used_5h_tokens || 0;
                                    const usedDay = usage?.used_daily_tokens || 0;
                                    const usedMonth = usage?.used_monthly_tokens || 0;
                                    const level5h = getQuotaLevel(used5h, rule.limit_5h_tokens);
                                    const levelDay = getQuotaLevel(usedDay, rule.limit_daily_tokens);
                                    const levelMonth = getQuotaLevel(usedMonth, rule.limit_monthly_tokens);

                                    const ruleKey = `${shareId}:${rule.id || idx}`;
                                    const mergedModels = Array.from(
                                        new Set([
                                            ...(prov ? (fetchedModelsByProv[prov.id] || []) : []),
                                            ...(prov?.models || []),
                                        ].filter(Boolean)),
                                    );
                                    const isFetchingModels = Boolean(prov && fetchingProvMap[prov.id]);
                                    const isCustom = Boolean(customModelInputMap[ruleKey]) || mergedModels.length === 0;
                                    const currentModel = rule.local_model || '';
                                    const selectModels = currentModel && !mergedModels.includes(currentModel)
                                        ? [currentModel, ...mergedModels]
                                        : mergedModels;
                                    const applyModel = (val: string) => {
                                        updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : {
                                            ...r,
                                            local_model: val,
                                            exposed_model_id: r.exposed_model_id === r.local_model || !r.exposed_model_id ? val : r.exposed_model_id,
                                        }));
                                    };

                                    const activePresetField =
                                        focusedQuota && focusedQuota.shareId === shareId && focusedQuota.ruleIdx === idx
                                            ? focusedQuota.field
                                            : null;

                                    const quotaCells: { key: QuotaFieldKey; title: string; used: number; limit: number; level: 'ok' | 'warn' | 'danger' }[] = [
                                        { key: 'limit_5h_tokens', title: t('5h Limit', '5 小时', '5 小時'), used: used5h, limit: rule.limit_5h_tokens, level: level5h },
                                        { key: 'limit_daily_tokens', title: t('Daily', '每日', '每日'), used: usedDay, limit: rule.limit_daily_tokens, level: levelDay },
                                        { key: 'limit_monthly_tokens', title: t('Monthly', '每月', '每月'), used: usedMonth, limit: rule.limit_monthly_tokens, level: levelMonth },
                                    ];

                                    return (
                                        <div
                                            key={rule.id || idx}
                                            data-agentshare-rule-share={shareId}
                                            data-agentshare-rule-index={idx}
                                            data-drag-over={isDragTarget ? 'true' : undefined}
                                            className={`as-rule${!rule.enabled ? ' as-rule--disabled' : ''}${isDragSource ? ' as-rule--dragging' : ''}${isDragTarget ? ' as-rule--drag-over' : ''}`}
                                        >
                                            <div className="as-rule__head">
                                                <div className="as-order-controls">
                                                    <button
                                                        type="button"
                                                        className="as-drag-handle"
                                                        data-agentshare-handle-share={shareId}
                                                        data-agentshare-handle-index={idx}
                                                        title={t('Drag to reorder (or use Arrow Up/Down)', '拖拽调整顺序（支持键盘上下方向键）', '拖曳調整順序（支援鍵盤上下方向鍵）')}
                                                        onPointerDown={(e) => beginRuleDrag(shareId, idx, e)}
                                                        onKeyDown={(e) => {
                                                            if (e.key === 'ArrowUp' && idx > 0) {
                                                                e.preventDefault();
                                                                moveRule(shareId, idx, idx - 1, true);
                                                            } else if (e.key === 'ArrowDown' && idx < rules.length - 1) {
                                                                e.preventDefault();
                                                                moveRule(shareId, idx, idx + 1, true);
                                                            }
                                                        }}
                                                    >
                                                        <GripIcon />
                                                        <span>#{idx + 1}</span>
                                                    </button>
                                                    {rules.length > 1 && (
                                                        <>
                                                            <button
                                                                type="button"
                                                                className="as-order-btn"
                                                                disabled={idx === 0}
                                                                onClick={() => moveRule(shareId, idx, idx - 1)}
                                                                title={t('Move up', '上移一位', '上移一位')}
                                                                aria-label={t('Move up', '上移一位', '上移一位')}
                                                            >
                                                                <ArrowUpIcon />
                                                            </button>
                                                            <button
                                                                type="button"
                                                                className="as-order-btn"
                                                                disabled={idx === rules.length - 1}
                                                                onClick={() => moveRule(shareId, idx, idx + 1)}
                                                                title={t('Move down', '下移一位', '下移一位')}
                                                                aria-label={t('Move down', '下移一位', '下移一位')}
                                                            >
                                                                <ArrowDownIcon />
                                                            </button>
                                                        </>
                                                    )}
                                                </div>

                                                <button
                                                    type="button"
                                                    className={`as-default-btn${rule.is_default ? ' as-default-btn--active' : ''}`}
                                                    onClick={() => updateShareRules(shareId, (prev) => prev.map((r, i) => ({
                                                        ...r,
                                                        is_default: i === idx,
                                                        enabled: i === idx ? true : r.enabled,
                                                    })))}
                                                >
                                                    <StarIcon filled={rule.is_default} />
                                                    {rule.is_default ? t('Default', '默认模型', '預設模型') : t('Set Default', '设为默认', '設為預設')}
                                                </button>

                                                <span className="as-rule__role-tag">
                                                    {idx === 0
                                                        ? t('Primary', '优先渠道', '優先渠道')
                                                        : t(`Failover #${idx}`, `顺延备选 #${idx}`, `順延備選 #${idx}`)}
                                                </span>

                                                {usage?.quota_exhausted && (
                                                    <span className="as-badge as-badge--rejected">
                                                        {t('Quota Exhausted', '配额已满', '配額已滿')}
                                                    </span>
                                                )}

                                                <div className="as-rule__head-right">
                                                    <span className="as-switch-wrap">
                                                        <span>{t('Enabled', '启用', '啟用')}</span>
                                                        <button
                                                            type="button"
                                                            role="switch"
                                                            aria-checked={rule.enabled}
                                                            aria-label={t(`Enable rule #${idx + 1}`, `启用第 #${idx + 1} 条规则`, `啟用第 #${idx + 1} 條規則`)}
                                                            className="as-switch"
                                                            onClick={() => updateShareRules(shareId, (prev) => {
                                                                const toggled = prev.map((r, i) => i !== idx ? r : { ...r, enabled: !r.enabled });
                                                                // If the default rule was just disabled, promote another enabled rule when available.
                                                                if (toggled[idx]?.is_default && !toggled[idx].enabled) {
                                                                    const replacementIdx = toggled.findIndex((r, i) => i !== idx && r.enabled);
                                                                    if (replacementIdx >= 0) {
                                                                        return toggled.map((r, i) => ({ ...r, is_default: i === replacementIdx }));
                                                                    }
                                                                }
                                                                return toggled;
                                                            })}
                                                        >
                                                            <span className="as-switch__thumb" />
                                                        </button>
                                                    </span>

                                                    <button
                                                        type="button"
                                                        className="as-btn as-btn--ghost-danger as-btn--icon"
                                                        title={t('Remove model', '移除模型', '移除模型')}
                                                        aria-label={t('Remove', '移除', '移除')}
                                                        onClick={() => {
                                                            setFocusedQuota(null);
                                                            updateShareRules(shareId, (prev) => {
                                                                const next = prev.filter((_, i) => i !== idx);
                                                                if (next.length > 0 && !next.some((r) => r.is_default)) {
                                                                    const firstEnabled = next.findIndex((r) => r.enabled);
                                                                    const promoteIdx = firstEnabled >= 0 ? firstEnabled : 0;
                                                                    next[promoteIdx] = { ...next[promoteIdx], is_default: true };
                                                                }
                                                                return next;
                                                            });
                                                        }}
                                                    >
                                                        <TrashIcon />
                                                    </button>
                                                </div>
                                            </div>

                                            <div className="as-rule__fields">
                                                <div className="as-field">
                                                    <span className="as-field__label">
                                                        <span>{t('Local Provider', '本地服务商', '本地服務商')}</span>
                                                        {!prov && rule.local_provider_id && (
                                                            <span className="as-field__error">{t('Unavailable', '已失效', '已失效')}</span>
                                                        )}
                                                    </span>
                                                    <select
                                                        className={`as-field__control${!prov && rule.local_provider_id ? ' as-field__control--error' : ''}`}
                                                        value={rule.local_provider_id}
                                                        aria-label={t('Local Provider', '本地服务商', '本地服務商')}
                                                        onChange={(e) => {
                                                            const nextProv = localProvidersById.get(e.target.value);
                                                            if (nextProv) {
                                                                void fetchModelsForProvider(nextProv, false);
                                                            }
                                                            const nextModels = nextProv
                                                                ? Array.from(new Set([...(fetchedModelsByProv[nextProv.id] || []), ...nextProv.models]))
                                                                : [];
                                                            const defaultModel = nextProv?.model || nextModels[0] || '';
                                                            updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : {
                                                                ...r,
                                                                local_provider_id: e.target.value,
                                                                local_model: defaultModel,
                                                                exposed_model_id: defaultModel,
                                                            }));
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
                                                </div>

                                                <div className="as-field">
                                                    <span className="as-field__label">
                                                        <span>{t('Local Model', '本地模型', '本地模型')}</span>
                                                        <span className="as-field__label-actions">
                                                            {prov && (
                                                                <button
                                                                    type="button"
                                                                    className="as-field__action-btn"
                                                                    disabled={isFetchingModels}
                                                                    onClick={() => void fetchModelsForProvider(prov, true)}
                                                                    title={t('Refresh provider models', '重新获取该服务商的全部模型', '重新取得該服務商的全部模型')}
                                                                >
                                                                    {isFetchingModels
                                                                        ? t('Loading...', '获取中...', '取得中...')
                                                                        : t('Fetch', '刷新', '重新整理')}
                                                                </button>
                                                            )}
                                                            {mergedModels.length > 0 && (
                                                                <button
                                                                    type="button"
                                                                    className="as-field__action-btn"
                                                                    onClick={() => setCustomModelInputMap((prev) => ({ ...prev, [ruleKey]: !prev[ruleKey] }))}
                                                                >
                                                                    {isCustom
                                                                        ? t('List', '列表', '列表')
                                                                        : t('Custom', '手填', '手填')}
                                                                </button>
                                                            )}
                                                        </span>
                                                    </span>
                                                    {isCustom ? (
                                                        <input
                                                            type="text"
                                                            className="as-field__control as-field__control--mono"
                                                            value={currentModel}
                                                            aria-label={t('Local Model', '本地模型', '本地模型')}
                                                            placeholder={t('e.g. gpt-4o / qwen-max', '例如 gpt-4o / qwen-max', '例如 gpt-4o / qwen-max')}
                                                            onChange={(e) => applyModel(e.target.value)}
                                                        />
                                                    ) : (
                                                        <select
                                                            className="as-field__control as-field__control--mono"
                                                            value={currentModel}
                                                            aria-label={t('Local Model', '本地模型', '本地模型')}
                                                            onChange={(e) => applyModel(e.target.value)}
                                                        >
                                                            {!currentModel && (
                                                                <option value="">{t('Select a model...', '请选择模型...', '請選擇模型...')}</option>
                                                            )}
                                                            {selectModels.map((m) => (
                                                                <option key={m} value={m}>{m}</option>
                                                            ))}
                                                        </select>
                                                    )}
                                                </div>

                                                <div className="as-field">
                                                    <span className="as-field__label">{t('Exposed Name', '对外显示名', '對外顯示名')}</span>
                                                    <input
                                                        type="text"
                                                        className="as-field__control as-field__control--mono"
                                                        value={rule.exposed_model_id}
                                                        aria-label={t('Exposed Model Name', '对端显示模型名', '對端顯示模型名')}
                                                        placeholder={t('Same as local model', '默认与本地模型一致', '預設與本地模型一致')}
                                                        onChange={(e) => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, exposed_model_id: e.target.value }))}
                                                    />
                                                </div>
                                            </div>

                                            <div className="as-quota-strip">
                                                <div className="as-quota-grid">
                                                    {quotaCells.map((qc) => (
                                                        <div key={qc.key} className="as-quota-cell">
                                                            <div className="as-quota-cell__top">
                                                                <span className="as-quota-cell__title">{qc.title}</span>
                                                                <span className={`as-quota-cell__used${qc.level !== 'ok' ? ` as-quota-cell__used--${qc.level}` : ''}`}>
                                                                    {formatTokens(qc.used)} / {formatLimitUnit(qc.limit)}
                                                                </span>
                                                            </div>
                                                            <div className="as-quota-input-wrap">
                                                                <input
                                                                    type="number"
                                                                    min={0}
                                                                    step={10000}
                                                                    className="as-quota-input"
                                                                    value={qc.limit === 0 ? '' : qc.limit}
                                                                    placeholder="0"
                                                                    aria-label={`${qc.title} token limit`}
                                                                    onFocus={() => setFocusedQuota({ shareId, ruleIdx: idx, field: qc.key })}
                                                                    onBlur={() => setFocusedQuota((cur) => (cur && cur.shareId === shareId && cur.ruleIdx === idx && cur.field === qc.key ? null : cur))}
                                                                    onChange={(e) => {
                                                                        const raw = e.target.value.trim();
                                                                        const val = raw === '' ? 0 : Math.max(0, Math.floor(Number(raw) || 0));
                                                                        updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, [qc.key]: val }));
                                                                    }}
                                                                />
                                                                <span className="as-quota-unit" aria-hidden="true">
                                                                    {formatLimitUnit(qc.limit)}
                                                                </span>
                                                            </div>
                                                            {qc.limit > 0 && (
                                                                <div className="as-quota-bar" aria-hidden="true">
                                                                    <div
                                                                        className={`as-quota-bar__fill as-quota-bar__fill--${qc.level}`}
                                                                        style={{ width: `${getQuotaPercent(qc.used, qc.limit)}%` }}
                                                                    />
                                                                </div>
                                                            )}
                                                        </div>
                                                    ))}
                                                </div>

                                                {activePresetField && (
                                                    <div className="as-quota-presets" role="group" aria-label={t('Quick quota presets', '快捷配额填入', '快捷配額填入')}>
                                                        <span className="as-quota-presets__label">
                                                            {quotaFieldLabel(activePresetField)}:
                                                        </span>
                                                        {QUOTA_PRESETS.map((preset) => {
                                                            const currentVal = rule[activePresetField];
                                                            const active = currentVal === preset.value;
                                                            return (
                                                                <button
                                                                    key={preset.label}
                                                                    type="button"
                                                                    className={`as-quota-preset-chip${active ? ' as-quota-preset-chip--active' : ''}`}
                                                                    onMouseDown={(e) => e.preventDefault()}
                                                                    onClick={() => updateShareRules(shareId, (prev) => prev.map((r, i) => i !== idx ? r : { ...r, [activePresetField]: preset.value }))}
                                                                >
                                                                    {preset.value === 0 ? t('Unlimited', '不限', '不限') : preset.label}
                                                                </button>
                                                            );
                                                        })}
                                                    </div>
                                                )}
                                            </div>
                                        </div>
                                    );
                                })}
                            </div>
                        )}

                        <div className={`as-rules-footer${isDirty ? ' as-rules-footer--dirty' : ''}`}>
                            <span className="as-rules-footer__hint">
                                {isDirty
                                    ? t('You have unsaved changes (Ctrl+S to save).', '有未保存的更改，保存后将立即同步给对端（支持 Ctrl+S）。', '有未儲存的變更，儲存後將立即同步給對端（支援 Ctrl+S）。')
                                    : t('0 = unlimited tokens. Click any quota field for quick presets.', '0 表示无限制；点击任意配额输入框可一键填入常用上限。', '0 表示無限制；點擊任意配額輸入框可一鍵填入常用上限。')}
                            </span>
                            <div className="as-rules-footer__actions">
                                {isDirty && (
                                    <button
                                        type="button"
                                        className="as-btn as-btn--sm"
                                        disabled={isBusy}
                                        onClick={() => handleResetDraft(item)}
                                    >
                                        {t('Discard', '还原', '還原')}
                                    </button>
                                )}
                                <button
                                    type="button"
                                    className={`as-btn as-btn--sm${isDirty ? ' as-btn--primary' : ' as-btn--soft'}`}
                                    disabled={isBusy}
                                    onClick={() => void handleSaveModels(shareId)}
                                >
                                    {t('Save & Sync', '保存并同步', '儲存並同步')}
                                </button>
                            </div>
                        </div>
                    </div>
                )}
            </section>
        );
    };

    return (
        <div className="as-panel">
            {/* Compact Header */}
            <header className="as-header">
                <div className="as-header__main">
                    <div className="as-header__icon">
                        <ShareIcon />
                    </div>
                    <div className="as-header__text">
                        <div className="as-header__title-row">
                            <h3 className="as-title">Agent Share</h3>
                            <span className="as-protocol-pill">OpenAI Compatible</span>
                        </div>
                        <p className="as-subtitle">
                            {t(
                                'Share local LLM providers without exposing API keys, with per-model token quotas and automatic failover.',
                                '无需暴露 API Key，向其他用户安全共享本地大模型，支持独立 Token 配额与故障自动顺延。',
                                '無需暴露 API Key，向其他用戶安全共享本地大模型，支援獨立 Token 配額與故障自動順延。',
                            )}
                        </p>
                    </div>
                </div>
                <div className="as-header__actions">
                    <button
                        type="button"
                        className="as-btn as-btn--primary"
                        onClick={() => setRequestModalOpen(true)}
                    >
                        <PlusIcon />
                        {t('Request Share', '发起申请', '發起申請')}
                    </button>
                    {stats.all > 0 && (
                        <button
                            type="button"
                            className={`as-btn${guideOpen ? ' as-btn--active-guide' : ''}`}
                            aria-expanded={guideOpen}
                            onClick={() => setGuideOpen((v) => !v)}
                        >
                            <InfoIcon />
                            {t('Guide', '指南', '指南')}
                            <ChevronDownIcon open={guideOpen} />
                        </button>
                    )}
                    <button
                        type="button"
                        className="as-btn"
                        onClick={() => void loadAll()}
                        disabled={loading}
                    >
                        <RefreshIcon spinning={loading} />
                        {t('Refresh', '刷新', '重新整理')}
                    </button>
                </div>
            </header>

            {/* Compact Single-Line Overview Strip */}
            {stats.all > 0 && (
                <div className="as-overview-bar" aria-label={t('Agent Share overview', 'Agent Share 概览', 'Agent Share 概覽')}>
                    <button
                        type="button"
                        aria-pressed={filter === 'pending'}
                        className={`as-metric-chip${stats.pending > 0 ? ' as-metric-chip--pending' : ''}${filter === 'pending' ? ' as-metric-chip--selected' : ''}`}
                        onClick={() => setFilter((cur) => (cur === 'pending' ? 'all' : 'pending'))}
                    >
                        <span>{t('Pending', '待处理', '待處理')}</span>
                        <span className="as-metric-chip__value">{stats.pending}</span>
                    </button>
                    <span className="as-overview-sep" aria-hidden="true" />
                    <button
                        type="button"
                        aria-pressed={filter === 'accepted'}
                        className={`as-metric-chip${stats.active > 0 ? ' as-metric-chip--active' : ''}${filter === 'accepted' ? ' as-metric-chip--selected' : ''}`}
                        onClick={() => setFilter((cur) => (cur === 'accepted' ? 'all' : 'accepted'))}
                    >
                        <span>{t('Active', '运行中', '運行中')}</span>
                        <span className="as-metric-chip__value">{stats.active}</span>
                        {stats.paused > 0 && (
                            <span className="as-metric-chip__sub">
                                ({t(`${stats.paused} paused`, `${stats.paused} 暂停`, `${stats.paused} 暫停`)})
                            </span>
                        )}
                    </button>
                    <span className="as-overview-sep" aria-hidden="true" />
                    <span className="as-metric-chip">
                        <span>{t('Models', '共享模型', '共享模型')}</span>
                        <span className="as-metric-chip__value">{stats.totalModels}</span>
                        <span className="as-metric-chip__sub">
                            / {t(`${localProviders.length} providers`, `${localProviders.length} 服务商`, `${localProviders.length} 服務商`)}
                        </span>
                    </span>
                    <span className="as-overview-sep" aria-hidden="true" />
                    <span className="as-metric-chip">
                        <span>{t('Today', '今日已用', '今日已用')}</span>
                        <span className="as-metric-chip__value">{formatTokens(stats.usedToday)}</span>
                        <span className="as-metric-chip__sub">tokens</span>
                    </span>
                </div>
            )}

            {/* Expandable Guide */}
            {stats.all > 0 && guideOpen && (
                <div className="as-guide">
                    <div className="as-guide__header">
                        <span className="as-guide__title">
                            <InfoIcon />
                            {t('How Agent Share works', '功能说明与使用方法', '功能說明與使用方法')}
                        </span>
                        <button
                            type="button"
                            className="as-btn as-btn--ghost as-btn--sm"
                            onClick={() => setGuideOpen(false)}
                        >
                            {t('Hide', '收起', '收起')}
                        </button>
                    </div>
                    {renderRolesGuide()}
                </div>
            )}

            {error && (
                <div className="as-alert as-alert--error" role="alert">
                    <span className="as-alert__icon"><AlertIcon /></span>
                    <span>{error}</span>
                </div>
            )}

            {!loading && localProviders.length === 0 && (
                <div className="as-alert as-alert--warning">
                    <span className="as-alert__icon"><AlertIcon /></span>
                    <span>
                        {t(
                            'No local LLM providers are available to share yet. Configure at least one provider in LLM Settings before assigning models.',
                            '当前暂无可用于分享的本地大模型服务商。请先在「大模型配置」中添加并启用至少一个服务商，然后再为对端分配模型。',
                            '目前暫無可用於分享的本地大模型服務商。請先在「大模型配置」中新增並啟用至少一個服務商，然後再為對端分配模型。',
                        )}
                    </span>
                </div>
            )}

            {/* Main Content */}
            {loading ? (
                <div className="as-skeleton-workspace" aria-busy="true" aria-label={t('Loading...', '加载中...', '載入中...')}>
                    <div className="as-skeleton-card">
                        <div className="as-skeleton-line" style={{ width: '100%', height: 28 }} />
                        <div className="as-skeleton-line" style={{ width: '78%' }} />
                        <div className="as-skeleton-line" style={{ width: '64%' }} />
                    </div>
                    <div className="as-skeleton-card">
                        <div className="as-skeleton-line" style={{ width: '36%', height: 18 }} />
                        <div className="as-skeleton-line" style={{ width: '100%', height: 52 }} />
                        <div className="as-skeleton-line" style={{ width: '92%', height: 52 }} />
                    </div>
                </div>
            ) : stats.all === 0 ? (
                <div className="as-empty">
                    <div className="as-empty__icon">
                        <InboxEmptyIcon />
                    </div>
                    <h4 className="as-empty__title">
                        {t('No Agent Share requests or grants yet', '暂无 Agent Share 请求或分享记录', '暫無 Agent Share 請求或分享記錄')}
                    </h4>
                    <p className="as-empty__desc">
                        {t(
                            'Share your local LLM capacity safely with peers without handing out API keys, or request access from a teammate.',
                            '无需传递 API Key，即可在 MaClaw 用户之间安全共享本地大模型能力；你也可以直接向他人发起使用申请。',
                            '無需傳遞 API Key，即可在 MaClaw 用戶之間安全共享本地大模型能力；你也可以直接向他人發起使用申請。',
                        )}
                    </p>
                    <div className="as-empty__actions">
                        <button
                            type="button"
                            className="as-btn as-btn--primary"
                            onClick={() => setRequestModalOpen(true)}
                        >
                            <PlusIcon />
                            {t('Request Access from Peer', '向他人发起 Agent Share 申请', '向他人發起 Agent Share 申請')}
                        </button>
                    </div>
                    <div className="as-empty__guide">
                        {renderRolesGuide()}
                    </div>
                </div>
            ) : (
                <div className="as-workspace">
                    {/* Left Peer Rail */}
                    <aside className="as-rail" aria-label={t('Agent Share peers', 'Agent Share 列表', 'Agent Share 列表')}>
                        <div className="as-rail__controls">
                            <div className="as-search">
                                <span className="as-search__icon"><SearchIcon /></span>
                                <input
                                    type="text"
                                    className="as-search__input"
                                    value={searchQuery}
                                    onChange={(e) => setSearchQuery(e.target.value)}
                                    placeholder={t('Search peer, note, model...', '搜索用户、备注或模型...', '搜尋用戶、備註或模型...')}
                                    aria-label={t('Search Agent Share records', '搜索 Agent Share 记录', '搜尋 Agent Share 記錄')}
                                />
                                {searchQuery && (
                                    <button
                                        type="button"
                                        className="as-search__clear"
                                        onClick={() => setSearchQuery('')}
                                        aria-label={t('Clear search', '清除搜索', '清除搜尋')}
                                    >
                                        <CloseIcon />
                                    </button>
                                )}
                            </div>

                            <div className="as-filter-pills" role="tablist" aria-label={t('Filter requests', '筛选请求', '篩選請求')}>
                                {tabs.map((tab) => {
                                    const active = filter === tab.id;
                                    return (
                                        <button
                                            key={tab.id}
                                            type="button"
                                            role="tab"
                                            aria-selected={active}
                                            className={`as-filter-pill${active ? ' as-filter-pill--active' : ''}`}
                                            onClick={() => setFilter(tab.id)}
                                        >
                                            <span>{tab.label}</span>
                                            <span className={`as-pill-count${tab.highlight && !active ? ' as-pill-count--pending' : ''}`}>
                                                {tab.count}
                                            </span>
                                        </button>
                                    );
                                })}
                            </div>
                        </div>

                        {filteredItems.length === 0 ? (
                            <div className="as-rail__empty">
                                <span>
                                    {searchQuery.trim()
                                        ? t(`No matches for "${searchQuery.trim()}"`, `未找到「${searchQuery.trim()}」相关记录`, `未找到「${searchQuery.trim()}」相關記錄`)
                                        : t('No records in this filter', '当前筛选下暂无记录', '目前篩選下暫無記錄')}
                                </span>
                                {hasActiveFilterOrSearch && (
                                    <button
                                        type="button"
                                        className="as-btn as-btn--sm"
                                        onClick={() => {
                                            setFilter('all');
                                            setSearchQuery('');
                                        }}
                                    >
                                        {t('Reset', '重置筛选', '重置篩選')}
                                    </button>
                                )}
                            </div>
                        ) : (
                            <div className="as-peer-list" role="listbox" aria-label={t('Peers', '用户列表', '用戶列表')}>
                                {filteredItems.map((item, peerIdx) => {
                                    const rel = item.relation;
                                    const sid = rel.id;
                                    const isSelected = selectedItem?.relation.id === sid;
                                    const isDirty = Boolean(dirtyMap[sid]);
                                    const rules = draftRulesByShare[sid] || item.rules || [];
                                    const isAccepted = rel.status === 'active' || rel.status === 'paused';
                                    const todayTokens = (item.usage || []).reduce((acc, u) => acc + (u.used_daily_tokens || 0), 0);
                                    const shortName = formatPeerShortName(rel.consumer_name, rel.consumer_contact);

                                    return (
                                        <button
                                            key={sid}
                                            type="button"
                                            role="option"
                                            aria-selected={isSelected}
                                            className={`as-peer-row${isSelected ? ' as-peer-row--selected' : ''}${rel.status === 'pending' ? ' as-peer-row--pending' : ''}`}
                                            onClick={() => {
                                                setFocusedQuota(null);
                                                setSelectedShareId(sid);
                                            }}
                                            onKeyDown={(ev) => {
                                                let nextIdx = -1;
                                                if (ev.key === 'ArrowDown') nextIdx = Math.min(filteredItems.length - 1, peerIdx + 1);
                                                else if (ev.key === 'ArrowUp') nextIdx = Math.max(0, peerIdx - 1);
                                                else if (ev.key === 'Home') nextIdx = 0;
                                                else if (ev.key === 'End') nextIdx = filteredItems.length - 1;
                                                if (nextIdx >= 0 && nextIdx !== peerIdx) {
                                                    ev.preventDefault();
                                                    const nextItem = filteredItems[nextIdx];
                                                    if (nextItem) {
                                                        setFocusedQuota(null);
                                                        setSelectedShareId(nextItem.relation.id);
                                                        const listEl = ev.currentTarget.parentElement;
                                                        const targetBtn = listEl?.querySelectorAll<HTMLButtonElement>('[role="option"]')[nextIdx];
                                                        targetBtn?.focus();
                                                    }
                                                }
                                            }}
                                        >
                                            <span className="as-peer-row__avatar" aria-hidden="true">
                                                {getPeerInitial(rel.consumer_name, rel.consumer_contact)}
                                            </span>
                                            <span className="as-peer-row__body">
                                                <span className="as-peer-row__top">
                                                    <span
                                                        className="as-peer-row__name"
                                                        title={
                                                            isSelfAgentShareRelation(rel)
                                                                ? t('This Machine (Self)', '本机 (Self)', '本機 (Self)')
                                                                : formatPeerLabel(rel.consumer_name, rel.consumer_contact)
                                                        }
                                                    >
                                                        {isSelfAgentShareRelation(rel)
                                                            ? t('This Machine (Self)', '本机 (Self)', '本機 (Self)')
                                                            : shortName}
                                                    </span>
                                                    <span className="as-peer-row__indicators">
                                                        {isDirty && <span className="as-dirty-dot" title={t('Unsaved changes', '有未保存更改', '有未儲存變更')} />}
                                                        {renderStatusBadge(rel.status)}
                                                    </span>
                                                </span>
                                                <span className="as-peer-row__sub">
                                                    {isAccepted ? (
                                                        <>
                                                            <span className={`as-peer-row__meta${rules.length === 0 ? ' as-peer-row__meta--warn' : ''}`}>
                                                                {rules.length === 0
                                                                    ? t('No models yet', '尚未配置模型', '尚未配置模型')
                                                                    : t(`${rules.length} model(s)`, `${rules.length} 个模型`, `${rules.length} 個模型`)}
                                                            </span>
                                                            <span className="as-peer-row__meta">
                                                                {formatTokens(todayTokens)}
                                                            </span>
                                                        </>
                                                    ) : (
                                                        <span className="as-peer-row__meta">
                                                            {rel.note || rel.consumer_contact || '-'}
                                                        </span>
                                                    )}
                                                </span>
                                            </span>
                                        </button>
                                    );
                                })}
                            </div>
                        )}
                    </aside>

                    {/* Right Detail Workspace */}
                    {selectedItem ? (
                        renderSelectedDetail(selectedItem)
                    ) : (
                        <div className="as-empty">
                            <div className="as-empty__icon"><InboxEmptyIcon /></div>
                            <h4 className="as-empty__title">{t('No matching records', '未找到匹配记录', '未找到符合的記錄')}</h4>
                            <p className="as-empty__desc">
                                {t('Try clearing your search or switching status filters.', '请尝试清除搜索关键词或切换左侧状态筛选。', '請嘗試清除搜尋關鍵字或切換左側狀態篩選。')}
                            </p>
                            {hasActiveFilterOrSearch && (
                                <button
                                    type="button"
                                    className="as-btn as-btn--sm"
                                    onClick={() => {
                                        setFilter('all');
                                        setSearchQuery('');
                                    }}
                                >
                                    {t('Reset filters', '重置筛选条件', '重置篩選條件')}
                                </button>
                            )}
                        </div>
                    )}
                </div>
            )}

            {/* Request Agent Share Modal */}
            {requestModalOpen && (
                <div
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="as-request-modal-title"
                    className="as-modal-backdrop"
                    onClick={() => !requestSubmitting && setRequestModalOpen(false)}
                >
                    <form
                        className="as-modal as-modal--sm"
                        onClick={(e) => e.stopPropagation()}
                        onSubmit={(e) => void handleSubmitRequest(e)}
                    >
                        <div className="as-modal__header">
                            <h4 id="as-request-modal-title" className="as-modal__title">
                                {t('Request Agent Share', '发起 Agent Share 申请', '發起 Agent Share 申請')}
                            </h4>
                            <button
                                type="button"
                                className="as-btn as-btn--ghost as-btn--icon"
                                disabled={requestSubmitting}
                                onClick={closeRequestModal}
                                aria-label={t('Close', '关闭', '關閉')}
                            >
                                <CloseIcon />
                            </button>
                        </div>
                        <div className="as-modal__body">
                            <div className="as-field">
                                <span className="as-field__label">
                                    {t('Target', '共享目标', '共享目標')}
                                </span>
                                <div className="as-segmented" role="radiogroup" aria-label={t('Target', '共享目标', '共享目標')}>
                                    <button
                                        type="button"
                                        role="radio"
                                        aria-checked={requestTargetMode === 'peer'}
                                        className={`as-segmented__btn${requestTargetMode === 'peer' ? ' as-segmented__btn--active' : ''}`}
                                        onClick={() => setRequestTargetMode('peer')}
                                    >
                                        {t('Other User', '其他用户', '其他使用者')}
                                    </button>
                                    <button
                                        type="button"
                                        role="radio"
                                        aria-checked={requestTargetMode === 'self'}
                                        className={`as-segmented__btn${requestTargetMode === 'self' ? ' as-segmented__btn--active' : ''}`}
                                        onClick={() => setRequestTargetMode('self')}
                                    >
                                        {t('This Machine (Self)', '本机（免审批）', '本機（免審批）')}
                                    </button>
                                </div>
                            </div>
                            {requestTargetMode === 'peer' ? (
                                <div className="as-field">
                                    <label htmlFor="as-req-contact" className="as-field__label">
                                        {t('Peer Email or Phone', '对方邮箱或手机号', '對方電子郵件或手機號碼')}
                                    </label>
                                    <input
                                        id="as-req-contact"
                                        type="text"
                                        className="as-field__control"
                                        autoFocus
                                        required
                                        value={requestContact}
                                        onChange={(e) => setRequestContact(e.target.value)}
                                        placeholder={t('e.g. alice@example.com or 13800138000', '例如 alice@example.com 或手机号', '例如 alice@example.com 或手機號碼')}
                                    />
                                </div>
                            ) : null}
                            <div className="as-field">
                                <label htmlFor="as-req-note" className="as-field__label">
                                    <span>{t('Note (Optional)', '申请备注（可选）', '申請備註（可選）')}</span>
                                    <span>{requestNote.length}/200</span>
                                </label>
                                <textarea
                                    id="as-req-note"
                                    className="as-form-textarea"
                                    maxLength={200}
                                    value={requestNote}
                                    onChange={(e) => setRequestNote(e.target.value)}
                                    placeholder={
                                        requestTargetMode === 'self'
                                            ? t('e.g. Bridge intranet API for Cloud Agent / MBot', '例如：将内网 API 桥接给云端 Agent / MBot 使用', '例如：將內網 API 橋接給雲端 Agent / MBot 使用')
                                            : t('Briefly introduce yourself or intended usage...', '简单说明用途，方便对方快速确认...', '簡單說明用途，方便對方快速確認...')
                                    }
                                />
                            </div>
                            <p className="as-form-help">
                                {requestTargetMode === 'self'
                                    ? t(
                                          'Creates an already-approved Agent Share on this machine without sending a request. Bind your intranet model on the right, then pick it in Cloud Agent or MBot model settings.',
                                          '无需审批或通知，直接在本机生成已批准的 Agent Share 项。创建后在右侧绑定内网模型，即可在「云端 Agent / MBot 模型设置」中选用。',
                                          '無需審批或通知，直接在本機產生已批准的 Agent Share 項。建立後在右側綁定內網模型，即可在「雲端 Agent / MBot 模型設定」中選用。',
                                      )
                                    : t(
                                          'The peer will receive an instant notification. Once accepted, their shared models will appear automatically under Settings → LLM Config.',
                                          '对方会收到实时通知；接受后，对方共享的模型将自动同步到你的「设置 → 大模型配置」中。',
                                          '對方會收到即時通知；接受後，對方共享的模型將自動同步到你的「設定 → 大模型配置」中。',
                                      )}
                            </p>
                        </div>
                        <div className="as-modal__footer">
                            <button
                                type="button"
                                className="as-btn"
                                disabled={requestSubmitting}
                                onClick={closeRequestModal}
                            >
                                {t('Cancel', '取消', '取消')}
                            </button>
                            <button
                                type="submit"
                                className="as-btn as-btn--primary"
                                disabled={requestSubmitting || (requestTargetMode === 'peer' && !requestContact.trim())}
                            >
                                {requestSubmitting
                                    ? t('Sending...', '处理中...', '處理中...')
                                    : requestTargetMode === 'self'
                                      ? t('Create Self Share', '创建本机共享', '建立本機共享')
                                      : t('Send Request', '发送申请', '發送申請')}
                            </button>
                        </div>
                    </form>
                </div>
            )}

            {/* Usage Detail Modal */}
            {activeDetailItem && (
                <div
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="as-detail-modal-title"
                    className="as-modal-backdrop"
                    onClick={() => setDetailItem(null)}
                >
                    <div className="as-modal" onClick={(e) => e.stopPropagation()}>
                        <div className="as-modal__header">
                            <div className="as-modal__title-group">
                                <h4 id="as-detail-modal-title" className="as-modal__title">
                                    {displayPeerLabel(activeDetailItem.relation)}
                                </h4>
                                {renderStatusBadge(activeDetailItem.relation.status)}
                            </div>
                            <div className="as-modal__actions">
                                <button
                                    type="button"
                                    className="as-btn as-btn--sm"
                                    disabled={detailLoading}
                                    onClick={() => void openUsageDetail(activeDetailItem, detailPage)}
                                >
                                    <RefreshIcon spinning={detailLoading} />
                                    {t('Refresh', '刷新', '重新整理')}
                                </button>
                                <button
                                    type="button"
                                    className="as-btn as-btn--sm"
                                    onClick={() => setDetailItem(null)}
                                >
                                    {t('Close', '关闭', '關閉')}
                                </button>
                            </div>
                        </div>

                        <div className="as-modal__body">
                            <div className="as-modal__meta">
                                <span>
                                    {t('Created:', '创建于:', '建立於:')}{' '}
                                    {activeDetailItem.relation.created_at ? new Date(activeDetailItem.relation.created_at).toLocaleString() : '-'}
                                </span>
                                {activeDetailItem.relation.note && (
                                    <span>{t('Note:', '申请备注:', '申請備註:')} {activeDetailItem.relation.note}</span>
                                )}
                            </div>

                            <section>
                                <h5 className="as-section-title">{t('Model Usage & Quotas', '模型配额与使用量', '模型配額與使用量')}</h5>
                                {detailUsage.length === 0 ? (
                                    <div className="as-rules-empty">{t('No models configured.', '暂无已配置模型', '暫無已配置模型')}</div>
                                ) : (
                                    <div className="as-usage-cards">
                                        {detailUsage.map((u) => {
                                            const rows = [
                                                { label: '5h', used: u.used_5h_tokens, limit: u.limit_5h_tokens },
                                                { label: t('Day', '天', '天'), used: u.used_daily_tokens, limit: u.limit_daily_tokens },
                                                { label: t('Month', '月', '月'), used: u.used_monthly_tokens, limit: u.limit_monthly_tokens },
                                            ];
                                            return (
                                                <div key={u.model_rule_id} className="as-usage-card">
                                                    <div className="as-usage-card__head">
                                                        <span className="as-usage-card__model">{u.exposed_model_id}</span>
                                                        {u.quota_exhausted && (
                                                            <span className="as-badge as-badge--rejected">
                                                                {t('Quota Exhausted', '配额已满', '配額已滿')}
                                                            </span>
                                                        )}
                                                    </div>
                                                    <div className="as-usage-rows">
                                                        {rows.map((r) => {
                                                            const level = getQuotaLevel(r.used, r.limit);
                                                            return (
                                                                <div key={r.label} className="as-usage-row">
                                                                    <div className="as-usage-row__meta">
                                                                        <span>{r.label}</span>
                                                                        <span>
                                                                            {formatTokens(r.used)} / {r.limit > 0 ? formatTokens(r.limit) : '∞'}
                                                                        </span>
                                                                    </div>
                                                                    {r.limit > 0 && (
                                                                        <div className="as-quota-bar" aria-hidden="true">
                                                                            <div
                                                                                className={`as-quota-bar__fill as-quota-bar__fill--${level}`}
                                                                                style={{ width: `${getQuotaPercent(r.used, r.limit)}%` }}
                                                                            />
                                                                        </div>
                                                                    )}
                                                                </div>
                                                            );
                                                        })}
                                                    </div>
                                                </div>
                                            );
                                        })}
                                    </div>
                                )}
                            </section>

                            <section>
                                <div className="as-section-head">
                                    <h5 className="as-section-title">
                                        {t('Usage Statistics', '周期使用量统计', '週期使用量統計')}
                                    </h5>
                                    <div className="as-period-tabs" role="tablist" aria-label={t('Usage period', '统计周期', '統計週期')}>
                                        {([
                                            { id: 'day', label: t('Day', '按日', '按日') },
                                            { id: 'week', label: t('Week', '按周', '按週') },
                                            { id: 'month', label: t('Month', '按月', '按月') },
                                            { id: 'year', label: t('Year', '按年', '按年') },
                                        ] as { id: AgentShareUsageGranularity; label: string }[]).map((pt) => (
                                            <button
                                                key={pt.id}
                                                type="button"
                                                role="tab"
                                                aria-selected={detailPeriod === pt.id}
                                                className={`as-period-tab${detailPeriod === pt.id ? ' as-period-tab--active' : ''}`}
                                                onClick={() => void loadUsagePeriodStats(activeDetailItem.relation.id, pt.id)}
                                            >
                                                {pt.label}
                                            </button>
                                        ))}
                                    </div>
                                </div>
                                {detailPeriodLoading ? (
                                    <div className="as-skeleton-card">
                                        <div className="as-skeleton-line" style={{ width: '100%' }} />
                                        <div className="as-skeleton-line" style={{ width: '76%' }} />
                                    </div>
                                ) : detailPeriodBuckets.length === 0 ? (
                                    <div className="as-rules-empty">{t('No usage data in this period.', '该周期内暂无使用量数据', '該週期內暫無使用量數據')}</div>
                                ) : (() => {
                                    const sumReq = detailPeriodBuckets.reduce((acc, b) => acc + b.requests, 0);
                                    const sumPrompt = detailPeriodBuckets.reduce((acc, b) => acc + b.prompt_tokens, 0);
                                    const sumComp = detailPeriodBuckets.reduce((acc, b) => acc + b.completion_tokens, 0);
                                    const sumTotal = detailPeriodBuckets.reduce((acc, b) => acc + b.total_tokens, 0);
                                    const maxTokens = Math.max(1, ...detailPeriodBuckets.map((b) => b.total_tokens));
                                    return (
                                        <>
                                            <div className="as-period-summary">
                                                <div className="as-period-summary__item">
                                                    <span className="as-period-summary__label">{t('Requests', '总请求数', '總請求數')}</span>
                                                    <span className="as-period-summary__value">{sumReq}</span>
                                                </div>
                                                <div className="as-period-summary__item">
                                                    <span className="as-period-summary__label">{t('Prompt Tokens', '输入 Token', '輸入 Token')}</span>
                                                    <span className="as-period-summary__value">{formatTokens(sumPrompt)}</span>
                                                </div>
                                                <div className="as-period-summary__item">
                                                    <span className="as-period-summary__label">{t('Completion Tokens', '输出 Token', '輸出 Token')}</span>
                                                    <span className="as-period-summary__value">{formatTokens(sumComp)}</span>
                                                </div>
                                                <div className="as-period-summary__item">
                                                    <span className="as-period-summary__label">{t('Total Tokens', '总 Token', '總 Token')}</span>
                                                    <span className="as-period-summary__value">{formatTokens(sumTotal)}</span>
                                                </div>
                                            </div>
                                            <div className="as-period-list">
                                                {detailPeriodBuckets.map((b) => (
                                                    <div key={b.bucket} className="as-period-row">
                                                        <span className="as-period-row__label">{b.bucket}</span>
                                                        <div className="as-period-row__bar" aria-hidden="true">
                                                            <div
                                                                className="as-period-row__fill"
                                                                style={{ width: `${Math.max(2, (b.total_tokens / maxTokens) * 100)}%` }}
                                                            />
                                                        </div>
                                                        <span className="as-period-row__req">
                                                            {t(`${b.requests} req`, `${b.requests} 次`, `${b.requests} 次`)}
                                                        </span>
                                                        <span className="as-period-row__tokens">{formatTokens(b.total_tokens)}</span>
                                                    </div>
                                                ))}
                                            </div>
                                        </>
                                    );
                                })()}
                            </section>

                            <section>
                                <div className="as-section-head">
                                    <h5 className="as-section-title">
                                        {t('Recent Requests', '最近请求记录', '最近請求記錄')}
                                        <span className="as-pill-count">{detailTotal}</span>
                                    </h5>
                                    <div className="as-section-actions">
                                        <button
                                            type="button"
                                            className="as-btn as-btn--sm"
                                            disabled={detailLoading || detailExporting || detailTotal === 0}
                                            onClick={() => void handleExportDetailUsage(activeDetailItem)}
                                        >
                                            <DownloadIcon />
                                            {detailExporting
                                                ? t('Exporting...', '导出中...', '匯出中...')
                                                : t('Export CSV', '导出 CSV', '匯出 CSV')}
                                        </button>
                                        <button
                                            type="button"
                                            className="as-btn as-btn--ghost-danger as-btn--sm"
                                            disabled={detailLoading || detailClearing || detailTotal === 0}
                                            onClick={() => void handleClearDetailUsage(activeDetailItem)}
                                        >
                                            <TrashIcon />
                                            {detailClearing
                                                ? t('Clearing...', '清除中...', '清除中...')
                                                : t('Clear', '清除记录', '清除記錄')}
                                        </button>
                                    </div>
                                </div>
                                {detailLoading ? (
                                    <div className="as-skeleton-card">
                                        <div className="as-skeleton-line" style={{ width: '100%' }} />
                                        <div className="as-skeleton-line" style={{ width: '85%' }} />
                                        <div className="as-skeleton-line" style={{ width: '92%' }} />
                                    </div>
                                ) : detailHistory.length === 0 ? (
                                    <div className="as-rules-empty">{t('No requests recorded yet.', '暂无请求记录', '暫無請求記錄')}</div>
                                ) : (
                                    <>
                                        <div className="as-table-wrap">
                                            <table className="as-table">
                                                <thead>
                                                    <tr>
                                                        <th>{t('Time', '时间', '時間')}</th>
                                                        <th>{t('Model', '模型', '模型')}</th>
                                                        <th className="as-table__num">Prompt</th>
                                                        <th className="as-table__num">Completion</th>
                                                        <th className="as-table__num">Total</th>
                                                        <th>{t('Status', '状态', '狀態')}</th>
                                                    </tr>
                                                </thead>
                                                <tbody>
                                                    {detailHistory.map((row) => (
                                                        <tr key={row.id}>
                                                            <td className="as-table__time">
                                                                {row.created_at ? new Date(row.created_at).toLocaleString() : '-'}
                                                            </td>
                                                            <td className="as-table__mono">{row.exposed_model_id}</td>
                                                            <td className="as-table__num">{formatTokens(row.prompt_tokens)}</td>
                                                            <td className="as-table__num">{formatTokens(row.completion_tokens)}</td>
                                                            <td className="as-table__num as-table__total">
                                                                {formatTokens(row.total_tokens)}
                                                                {row.estimated ? ` (${t('est', '估', '估')})` : ''}
                                                            </td>
                                                            <td className={row.status === 'ok' ? 'as-status-ok' : 'as-status-warn'}>
                                                                {row.status}
                                                            </td>
                                                        </tr>
                                                    ))}
                                                </tbody>
                                            </table>
                                        </div>
                                        {(() => {
                                            const totalPages = Math.max(1, Math.ceil(detailTotal / DETAIL_PAGE_SIZE));
                                            const startIdx = (detailPage - 1) * DETAIL_PAGE_SIZE + 1;
                                            const endIdx = Math.min(detailTotal, detailPage * DETAIL_PAGE_SIZE);
                                            return (
                                                <div className="as-pagination">
                                                    <span className="as-pagination__info">
                                                        {t(
                                                            `Showing ${startIdx}-${endIdx} of ${detailTotal} · Page ${detailPage} / ${totalPages}`,
                                                            `第 ${startIdx}-${endIdx} 条，共 ${detailTotal} 条 · 第 ${detailPage} / ${totalPages} 页`,
                                                            `第 ${startIdx}-${endIdx} 條，共 ${detailTotal} 條 · 第 ${detailPage} / ${totalPages} 頁`,
                                                        )}
                                                    </span>
                                                    {totalPages > 1 && (
                                                        <div className="as-pagination__controls">
                                                            <button
                                                                type="button"
                                                                className="as-btn as-btn--sm"
                                                                disabled={detailLoading || detailPage <= 1}
                                                                onClick={() => void openUsageDetail(activeDetailItem, 1)}
                                                            >
                                                                {t('First', '首页', '首頁')}
                                                            </button>
                                                            <button
                                                                type="button"
                                                                className="as-btn as-btn--sm"
                                                                disabled={detailLoading || detailPage <= 1}
                                                                onClick={() => void openUsageDetail(activeDetailItem, detailPage - 1)}
                                                            >
                                                                {t('Prev', '上一页', '上一頁')}
                                                            </button>
                                                            <button
                                                                type="button"
                                                                className="as-btn as-btn--sm"
                                                                disabled={detailLoading || detailPage >= totalPages}
                                                                onClick={() => void openUsageDetail(activeDetailItem, detailPage + 1)}
                                                            >
                                                                {t('Next', '下一页', '下一頁')}
                                                            </button>
                                                            <button
                                                                type="button"
                                                                className="as-btn as-btn--sm"
                                                                disabled={detailLoading || detailPage >= totalPages}
                                                                onClick={() => void openUsageDetail(activeDetailItem, totalPages)}
                                                            >
                                                                {t('Last', '末页', '末頁')}
                                                            </button>
                                                        </div>
                                                    )}
                                                </div>
                                            );
                                        })()}
                                    </>
                                )}
                            </section>
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
}
