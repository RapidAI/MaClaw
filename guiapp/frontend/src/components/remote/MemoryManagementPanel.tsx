import { useState, useEffect, useCallback, useRef } from "react";
import { localizeText, normalizeLang } from "../../i18n";
import { formatMemoryDate } from "./memoryDate";
import {
    ListMemories,
    SaveMemory,
    UpdateMemoryWithVersion,
    DeleteMemory,
    DeleteMemories,
    ListBotMemories,
    SaveBotMemory,
    UpdateBotMemoryWithVersion,
    DeleteBotMemory,
    DeleteBotMemories,
    ListDesktopBots,
    GetMemoryStatus, GetExperienceLearningSnapshot, GetExperienceGovernanceSummary,
} from "../../../wailsjs/go/main/App";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { colors, radius } from "./styles";
import { MemoryStatusStatCard, PIE_COLORS, PieChart } from "./MemoryStatusCharts";
import { ExperienceLearningPanel } from "./MemoryExperienceLearningPanel";
import { SessionHistoryTab } from "./MemorySessionHistoryTab";
import { TimeMachineTab } from "./MemoryTimeMachineTab";
import {
    EditIcon, SearchIcon, TrashIcon,
    buttonSpinnerStyle, cancelBtnStyle, dangerBtnStyle, primaryBtnStyle,
    ModalOverlay,
} from "./MemoryPanelShared";

interface MemoryEntry {
    id: string;
    content: string;
    category: string;
    tags: string[];
    status?: string;
    owner_id?: string;
    invalid_at?: string;
    created_at: string;
    updated_at: string;
    access_count: number;
}

const CATEGORIES = [
    { value: "", label: { zh: "全部", en: "All" } },
    { value: "self_identity", label: { zh: "自我认知", en: "Self Identity" } },
    { value: "user_fact", label: { zh: "用户事实", en: "User Fact" } },
    { value: "preference", label: { zh: "偏好设置", en: "Preference" } },
    { value: "project_knowledge", label: { zh: "项目知识", en: "Project" } },
    { value: "instruction", label: { zh: "指令", en: "Instruction" } },
    { value: "conversation_summary", label: { zh: "对话摘要", en: "Summary" } },
    { value: "session_checkpoint", label: { zh: "会话检查点", en: "Checkpoint" } },
    { value: "task_artifact", label: { zh: "任务产出物", en: "Task Artifact" } },
    { value: "profile", label: { zh: "用户画像", en: "Profile" } },
] as const;

const CATEGORY_COLORS: Record<string, string> = {
    self_identity: "var(--theme-primary-strong, #1e6bc5)",
    user_fact: "var(--theme-primary)",
    preference: "var(--theme-primary)",
    project_knowledge: "var(--theme-success)",
    instruction: "var(--theme-primary)",
    conversation_summary: "var(--theme-primary-strong, #1e6bc5)",
    session_checkpoint: "var(--theme-text-muted)",
    task_artifact: "var(--theme-text-muted)",
    profile: "var(--theme-success)",
};

/** Soft tinted category pill: hue from CATEGORY_COLORS, wash derived via color-mix. */
function categoryPillStyle(category: string): React.CSSProperties {
    const hue = CATEGORY_COLORS[category] || "var(--theme-text-muted)";
    return {
        color: hue,
        background: `color-mix(in srgb, ${hue} 10%, transparent)`,
        borderColor: `color-mix(in srgb, ${hue} 24%, transparent)`,
    };
}

type TraceFocus = { value?: string; seq?: number };
type Props = { lang: string; traceFocus?: TraceFocus };

const inputStyle: React.CSSProperties = {
    width: "100%", padding: "7px 10px", fontSize: "0.8rem",
    border: `1px solid ${colors.border}`, borderRadius: radius.md,
    background: colors.surface, color: colors.text, boxSizing: "border-box",
};
const labelStyle: React.CSSProperties = {
    fontSize: "0.76rem", color: colors.textSecondary, marginBottom: 4, display: "block",
};
/** Category value → display label. */
function catLabel(cat: string, lang: string): string {
    const found = CATEGORIES.find(c => c.value === cat);
    if (!found) return cat;
    if (lang === 'zh-Hans') return found.label.zh;
    if (lang === 'zh-Hant') return found.label.zh; // TODO: add zhHant to CATEGORIES
    if (normalizeLang(lang) === 'mn') {
        const mn: Record<string, string> = {
            All: 'Бүгд',
            'Self Identity': 'Өөрийг таних',
            'User Fact': 'Хэрэглэгчийн баримт',
            Preference: 'Тохиргоо',
            Project: 'Төсөл',
            Instruction: 'Заавар',
            Summary: 'Хураангуй',
            Checkpoint: 'Шалгах цэг',
            'Task Artifact': 'Даалгаврын үр дүн',
            Profile: 'Хэрэглэгчийн товч',
        };
        return mn[found.label.en] || found.label.en;
    }
    return found.label.en;
}

export function MemoryManagementPanel({ lang, traceFocus }: Props) {
    const [tab, setTab] = useState<"edit" | "timemachine" | "history" | "status">(traceFocus?.seq ? "status" : "edit");
    const t = useCallback((en: string, zhHans: string, zhHant: string = zhHans) =>
        localizeText(lang, en, zhHans, zhHant), [lang]);
    // Revision counter — store mutations and TimeMachine operations refresh
    // the edit list and status without requiring a remount.
    const [revision, setRevision] = useState(0);
    const bumpRevision = useCallback(() => setRevision(r => r + 1), []);
    useEffect(() => {
        const handler = () => bumpRevision();
        const off = EventsOn("memory:changed", handler);
        return () => { if (typeof off === "function") off(); else EventsOff("memory:changed"); };
    }, [bumpRevision]);
    const [entryCount, setEntryCount] = useState(0);
    const [localTraceFocus, setLocalTraceFocus] = useState<TraceFocus>({ value: "", seq: 0 });
    const activeTraceFocus = (traceFocus?.seq || 0) >= (localTraceFocus.seq || 0) ? traceFocus : localTraceFocus;
    useEffect(() => { if (traceFocus?.seq) setTab("status"); }, [traceFocus?.seq]);
    const openLocalTraceFocus = useCallback((value: string) => {
        setLocalTraceFocus((prev) => ({ value, seq: Math.max(prev.seq || 0, traceFocus?.seq || 0) + 1 }));
        setTab("status");
    }, [traceFocus?.seq]);
    const createRef = useRef<(() => void) | null>(null);
    const memoryTabs = [
        { id: "edit" as const, label: t("Memory Edit", "记忆编辑"), desc: t("Create, filter, and edit entries", "新建、筛选与编辑条目") },
        { id: "status" as const, label: t("Memory Status", "记忆状态"), desc: t("Capacity, categories, and learning", "容量、分类与学习状态") },
        { id: "history" as const, label: t("Session History", "会话历史"), desc: t("Browse remembered sessions", "查看已沉淀会话") },
        { id: "timemachine" as const, label: t("Time Machine", "时光机"), desc: t("Backups and compression", "备份与压缩") },
    ];

    return (
        <div className="memory-management-panel">
            <div className="settings-subtab-row">
                <div className="settings-subtab-bar settings-subtab-bar--memory" role="tablist" aria-label={t("Memory sections", "记忆管理分区")}>
                    {memoryTabs.map(item => (
                        <button
                            key={item.id}
                            id={`memory-tab-${item.id}`}
                            className="settings-subtab-button"
                            data-active={tab === item.id ? "true" : undefined}
                            type="button"
                            role="tab"
                            aria-selected={tab === item.id}
                            aria-controls={`memory-panel-${item.id}`}
                            aria-label={item.label}
                            onClick={() => setTab(item.id)}
                        >
                            <span className="settings-subtab-button__label">{item.label}</span>
                            <span className="settings-subtab-button__desc">{item.desc}</span>
                        </button>
                    ))}
                </div>
                {tab === "edit" && (
                    <div className="settings-subtab-actions">
                        <span className="settings-subtab-count">{entryCount} {t("entries", "条记忆")}</span>
                        <button className="settings-subtab-primary" onClick={() => createRef.current?.()}>
                            + {t("New", "新建")}
                        </button>
                    </div>
                )}
            </div>
            {tab === "edit"
                ? <div role="tabpanel" id="memory-panel-edit" aria-labelledby="memory-tab-edit"><MemoryEditTab t={t} lang={lang} revision={revision} onCountChange={setEntryCount} createRef={createRef} /></div>
                : tab === "status"
                ? <div role="tabpanel" id="memory-panel-status" aria-labelledby="memory-tab-status"><MemoryStatusTab t={t} lang={lang} traceFocus={activeTraceFocus} revision={revision} /></div>
                : tab === "history"
                ? <div role="tabpanel" id="memory-panel-history" aria-labelledby="memory-tab-history"><SessionHistoryTab t={t} lang={lang} onOpenTrace={openLocalTraceFocus} /></div>
                : <div role="tabpanel" id="memory-panel-timemachine" aria-labelledby="memory-tab-timemachine"><TimeMachineTab t={t} lang={lang} onDataChanged={bumpRevision} /></div>}
        </div>
    );
}

// ---------------------------------------------------------------------------
// Tab: Memory Status (pie chart + capacity gauge)
// ---------------------------------------------------------------------------

interface MemoryStatusData {
    total_entries: number;
    max_capacity: number;
    capacity_percent: number;
    recallable_entries?: number;
    task_management_entries?: number;
    dormant_entries?: number;
    superseded_entries?: number;
    invalid_entries?: number;
    archived_entries: number;
    stale_entries: number;
    pinned_entries: number;
    embedder_active: boolean;
    oldest_entry?: string;
    newest_entry?: string;
    categories: Array<{
        category: string;
        // Go's MemoryStatusCatRow has no label field; the UI derives one
        // from the category, so this stays optional.
        label?: string;
        count: number;
        percent: number;
    }>;
}

// Pie chart palette and the status charts live in MemoryStatusCharts.tsx.

function MemoryStatusTab({ t, lang, traceFocus, revision }: { t: (en: string, zhHans: string, zhHant?: string) => string; lang: string; traceFocus?: TraceFocus; revision: number }) {
    const [data, setData] = useState<MemoryStatusData | null>(null);
    const [loading, setLoading] = useState(true);
    const [statusError, setStatusError] = useState("");
    const [learning, setLearning] = useState<any>(null);
    const [learningError, setLearningError] = useState("");
    const requestRef = useRef(0);

    const fetchData = useCallback(async () => {
        const requestID = ++requestRef.current;
        setLoading(true);
        setStatusError("");
        try {
            const result = await GetMemoryStatus();
            if (requestID !== requestRef.current) return;
            setData(result);
            try {
                const snapshot = await GetExperienceLearningSnapshot();
                let governanceSummary;
                try {
                    governanceSummary = await GetExperienceGovernanceSummary({});
                } catch {
                    governanceSummary = undefined;
                }
                if (requestID !== requestRef.current) return;
                setLearning(governanceSummary === undefined ? snapshot : { ...(snapshot || {}), governance_summary: governanceSummary });
                setLearningError("");
            } catch (learningErr) {
                if (requestID !== requestRef.current) return;
                setLearning(null);
                setLearningError(String(learningErr));
            }
        } catch (e) {
            if (requestID === requestRef.current) setStatusError(String(e));
        } finally {
            if (requestID === requestRef.current) setLoading(false);
        }
    }, []);

    useEffect(() => { fetchData(); }, [fetchData, revision]);

    if (!data) {
        if (loading) return <div className="memory-status-loading">{t("Loading...", "加载中...")}</div>;
        return <div role="alert" className="memory-status-loading">
            <div>{statusError || t("Memory status is unavailable.", "记忆状态不可用。")}</div>
            <button type="button" onClick={fetchData} className="memory-status-refresh-btn">{t("Retry", "重试")}</button>
        </div>;
    }

    const cats = (data.categories || []).map((item) => ({
        ...item,
        count: Number.isFinite(item.count) ? Math.max(0, item.count) : 0,
        percent: Number.isFinite(item.percent) ? Math.max(0, item.percent) : 0,
        label: String(item.label || "").trim() || catLabel(item.category, lang) || item.category || t("Uncategorized", "未分类"),
    }));
    const totalEntries = Math.max(0, data.total_entries || 0);
    const recallableEntries = Math.max(0, data.recallable_entries || 0);
    const taskRecords = Math.max(0, data.task_management_entries || 0);
    const maxCap = data.max_capacity || 2000;
    const capPct = Math.max(0, data.capacity_percent || 0);
    const boundedEntries = Math.max(0, Math.min(totalEntries, maxCap));
    const boundedCapPct = Math.min(capPct, 100);

    return (
        <div className="memory-status-tab">
            {statusError && <p role="alert" className="settings-error">{statusError}</p>}
            <section className="memory-status-card memory-status-card--capacity" aria-labelledby="memory-capacity-title">
                <div className="memory-status-card__header">
                    <h3 id="memory-capacity-title" className="memory-status-card__title">{t("Capacity", "容量使用")}</h3>
                    <span className="memory-capacity-count">{totalEntries} / {maxCap}</span>
                </div>
                <div
                    className="memory-capacity-track"
                    role="meter"
                    aria-valuemin={0}
                    aria-valuemax={maxCap}
                    aria-valuenow={boundedEntries}
                    aria-valuetext={`${totalEntries} / ${maxCap}`}
                >
                    <div
                        className="memory-capacity-fill"
                        style={{
                            width: `${boundedCapPct}%`,
                            background: capPct >= 90 ? "var(--theme-danger)" : capPct >= 70 ? "var(--theme-primary)" : "var(--theme-success)",
                        }}
                    />
                </div>
                <p className="memory-status-hint">
                    {t(
                        `Hot-set occupancy. ${recallableEntries} entries are still recallable.`,
                        `热集占用。仍可召回 ${recallableEntries} 条。`,
                    )}
                    {taskRecords > 0
                        ? " " + t(
                            `${taskRecords} task records are kept for the task sidebar and excluded from category distribution.`,
                            `另有 ${taskRecords} 条任务记录仅用于侧栏任务列表，不计入分类占比。`,
                            `另有 ${taskRecords} 條任務記錄僅用於側欄任務列表，不計入分類佔比。`,
                        )
                        : ""}
                    {capPct >= 90
                        ? " " + t("Older memories may be evicted.", "旧记忆可能会被淘汰。")
                        : ""}
                </p>
            </section>

            <section className="memory-status-card" aria-labelledby="memory-category-title">
                <div className="memory-status-card__header">
                    <h3 id="memory-category-title" className="memory-status-card__title">{t("Category Distribution", "分类占比")}</h3>
                    <span className="memory-status-card__meta">{cats.length} {t("categories", "类")}</span>
                </div>
                {cats.length === 0 ? (
                    <div className="memory-status-empty">{t("No memory entries yet.", "暂无记忆数据。")}</div>
                ) : (
                    <div className="memory-category-layout">
                        <div className="memory-category-chart-wrap">
                            <PieChart
                                data={cats}
                                size={172}
                                centerLabel={t("entries", "条记忆")}
                                ariaLabel={t("Memory category distribution", "记忆分类占比")}
                            />
                        </div>
                        <div className="memory-category-legend" aria-label={t("Category legend", "分类图例")}>
                            {cats.map((c, i) => (
                                <div key={c.category || i} className="memory-category-legend__item">
                                    <span className="memory-category-legend__swatch" style={{ background: PIE_COLORS[i % PIE_COLORS.length] }} />
                                    <span className="memory-category-legend__label" title={c.label}>{c.label}</span>
                                    <span className="memory-category-legend__value">{c.count}{t(" entries", "条")} ({c.percent.toFixed(1)}%)</span>
                                </div>
                            ))}
                        </div>
                    </div>
                )}
            </section>

            <div className="memory-status-stat-grid">
                <MemoryStatusStatCard label={t("Recallable", "可召回")} value={recallableEntries} />
                {taskRecords > 0 && <MemoryStatusStatCard label={t("Task records", "任务记录")} value={taskRecords} />}
                <MemoryStatusStatCard label={t("Dormant", "休眠")} value={data.dormant_entries || 0} />
                <MemoryStatusStatCard label={t("Superseded", "已取代")} value={data.superseded_entries || 0} />
                <MemoryStatusStatCard label={t("Expired", "已失效")} value={data.invalid_entries || 0} />
                <MemoryStatusStatCard label={t("Archived", "已归档")} value={data.archived_entries} />
                <MemoryStatusStatCard label={t("Possibly stale", "可能过时")} value={data.stale_entries} />
                <MemoryStatusStatCard label={t("Pinned", "固定")} value={data.pinned_entries} />
                <MemoryStatusStatCard label={t("Embedder", "向量化")} value={data.embedder_active ? t("Active", "已启用") : t("Off", "未启用")} />
            </div>

            <ExperienceLearningPanel t={t} learning={learning} error={learningError} focusTrace={traceFocus} onReviewed={fetchData} />

            {(data.oldest_entry || data.newest_entry) && (
                <section className="memory-status-card memory-status-range" aria-label={t("Memory time range", "记忆时间范围")}>
                    {data.oldest_entry && <span>{t("Oldest", "最早")}: {formatMemoryDate(data.oldest_entry, lang)}</span>}
                    {data.newest_entry && <span>{t("Newest", "最新")}: {formatMemoryDate(data.newest_entry, lang)}</span>}
                </section>
            )}

            <div className="memory-status-refresh-row">
                <button type="button" onClick={fetchData} className="memory-status-refresh-btn">
                    {t("Refresh", "刷新")}
                </button>
            </div>
        </div>
    );
}

// ---------------------------------------------------------------------------
// Tab 1: Memory Edit
// ---------------------------------------------------------------------------
type EditTabProps = {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    lang: string;
    /** Incremented externally (e.g. after backup restore) to trigger re-fetch. */
    revision: number;
    onCountChange: (count: number) => void;
    createRef: React.MutableRefObject<(() => void) | null>;
};

function memoryOwnerLabel(owner?: string): string {
    const trimmed = (owner || "").trim();
    if (!trimmed || trimmed === "desktop-user") return "";
    const prefix = "desktop-user:";
    const rest = trimmed.startsWith(prefix) ? trimmed.slice(prefix.length) : trimmed;
    if (rest.length <= 28) return rest;
    return `…${rest.slice(-28)}`;
}

function memoryEntryStatusLabel(entry: MemoryEntry, t: (en: string, zhHans: string, zhHant?: string) => string): string {
    const invalidAt = Date.parse(entry.invalid_at || "");
    if (Number.isFinite(invalidAt) && invalidAt <= Date.now()) {
        return t("Expired", "已失效");
    }
    return memoryStatusLabel(entry.status, t);
}

function memoryStatusLabel(status: string | undefined, t: (en: string, zhHans: string, zhHant?: string) => string): string {
    switch ((status || "").trim()) {
        case "":
        case "active":
            return t("Active", "有效");
        case "dormant":
            return t("Dormant", "休眠");
        case "superseded":
            return t("Superseded", "已取代");
        default:
            return status || t("Active", "有效");
    }
}

function MemoryEditTab({ t, lang, revision, onCountChange, createRef }: EditTabProps) {
    const [entries, setEntries] = useState<MemoryEntry[]>([]);
    const [loading, setLoading] = useState(false);
    const [filterBot, setFilterBot] = useState("");
    const [bots, setBots] = useState<Array<{ id: string; title: string }>>([]);
    const [filterCat, setFilterCat] = useState("");
    const [keyword, setKeyword] = useState("");
    const [debouncedKeyword, setDebouncedKeyword] = useState("");
    const [error, setError] = useState("");
    const [dlgOpen, setDlgOpen] = useState(false);
    const [editEntry, setEditEntry] = useState<MemoryEntry | null>(null);
    const [formContent, setFormContent] = useState("");
    const [formCategory, setFormCategory] = useState("user_fact");
    const [formTags, setFormTags] = useState("");
    const [saving, setSaving] = useState(false);
    const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
    const [selectedIDs, setSelectedIDs] = useState<Set<string>>(() => new Set());
    const [batchDeleteConfirmOpen, setBatchDeleteConfirmOpen] = useState(false);
    const [deleting, setDeleting] = useState(false);
    const listRequestRef = useRef(0);
    const deleteInFlightRef = useRef(false);

    // Debounce keyword input — 300ms delay to avoid excessive API calls.
    const debounceRef = useRef<ReturnType<typeof setTimeout>>();
    useEffect(() => {
        debounceRef.current = setTimeout(() => setDebouncedKeyword(keyword), 300);
        return () => clearTimeout(debounceRef.current);
    }, [keyword]);

    useEffect(() => {
        let cancelled = false;
        (async () => {
            try {
                const list = await ListDesktopBots();
                if (!cancelled) {
                    setBots((Array.isArray(list) ? list : []).map((b: any) => ({ id: String(b.id || ""), title: String(b.title || b.id || "") })).filter((b) => b.id));
                }
            } catch {
                if (!cancelled) setBots([]);
            }
        })();
        return () => { cancelled = true; };
    }, []);

    const loadEntries = useCallback(async () => {
        const requestID = ++listRequestRef.current;
        setLoading(true); setError("");
        try {
            let list: MemoryEntry[] = [];
            if (filterBot) {
                const botList = await ListBotMemories(filterBot, filterCat, debouncedKeyword);
                list = (Array.isArray(botList) ? botList : []).map((item: any) => ({
                    id: String(item.id || ""),
                    content: String(item.content || ""),
                    category: String(item.category || ""),
                    tags: Array.isArray(item.tags) ? item.tags : [],
                    owner_id: `desktop-user:bot:${filterBot}`,
                    status: String(item.status || ""),
                    invalid_at: String(item.invalid_at || ""),
                    created_at: String(item.created_at || ""),
                    updated_at: String(item.updated_at || ""),
                    access_count: Number(item.access_count || 0),
                }));
            } else {
                list = await ListMemories(filterCat, debouncedKeyword);
            }
            if (requestID === listRequestRef.current) setEntries(Array.isArray(list) ? list : []);
        } catch (e) {
            if (requestID === listRequestRef.current) setError(String(e));
        } finally {
            if (requestID === listRequestRef.current) setLoading(false);
        }
    }, [filterBot, filterCat, debouncedKeyword]);

    // Re-fetch when filters change OR when external revision bumps.
    useEffect(() => { loadEntries(); }, [loadEntries, revision]);

    // A filter change must never leave hidden entries selected.
    useEffect(() => {
        const visibleIDs = new Set(entries.map((entry) => entry.id));
        setSelectedIDs((current) => {
            const next = new Set([...current].filter((id) => visibleIDs.has(id)));
            return next.size === current.size ? current : next;
        });
    }, [entries]);

    // Report entry count to parent for tab-bar display.
    useEffect(() => { onCountChange(entries.length); }, [entries.length, onCountChange]);

    const openCreate = useCallback(() => {
        setEditEntry(null); setFormContent(""); setFormCategory("user_fact"); setFormTags(""); setError(""); setDlgOpen(true);
    }, []);

    // Expose openCreate to parent via ref.
    useEffect(() => { createRef.current = openCreate; }, [createRef, openCreate]);
    const openEdit = (entry: MemoryEntry) => {
        setEditEntry(entry); setFormContent(entry.content); setFormCategory(entry.category);
        setFormTags((entry.tags || []).join(", ")); setError(""); setDlgOpen(true);
    };

    const handleSave = async () => {
        if (!formContent.trim()) return;
        setSaving(true); setError("");
        try {
            const tags = formTags.split(",").map(s => s.trim()).filter(Boolean);
            if (filterBot) {
                if (editEntry) { await UpdateBotMemoryWithVersion(filterBot, editEntry.id, formContent.trim(), formCategory, tags, editEntry.updated_at); }
                else { await SaveBotMemory(filterBot, formContent.trim(), formCategory, tags); }
            } else {
                if (editEntry) { await UpdateMemoryWithVersion(editEntry.id, formContent.trim(), formCategory, tags, editEntry.updated_at); }
                else { await SaveMemory(formContent.trim(), formCategory, tags); }
            }
            setDlgOpen(false); await loadEntries();
        } catch (e) { setError(String(e)); }
        setSaving(false);
    };

    const handleDelete = async (id: string) => {
        if (deleteInFlightRef.current) return;
        deleteInFlightRef.current = true;
        // Ignore a stale list response that was started before this delete.
        listRequestRef.current++;
        setDeleting(true); setError("");
        setEntries((current) => current.filter((entry) => entry.id !== id));
        setDeleteTarget(null);
        try {
            if (filterBot) { await DeleteBotMemory(filterBot, id); }
            else { await DeleteMemory(id); }
            await loadEntries();
        }
        catch (e) {
            // Reconcile from storage on failure too. Restoring a captured row
            // could otherwise overwrite a concurrent change or lose ordering.
            try {
                await loadEntries();
            } finally {
                setError(String(e));
            }
        }
        finally {
            deleteInFlightRef.current = false;
            setDeleting(false);
        }
    };

    const toggleSelected = (id: string) => {
        setSelectedIDs((current) => {
            const next = new Set(current);
            next.has(id) ? next.delete(id) : next.add(id);
            return next;
        });
    };

    const toggleSelectAll = () => {
        setSelectedIDs((current) => current.size === entries.length ? new Set() : new Set(entries.map((entry) => entry.id)));
    };

    const closeBatchDeleteConfirm = () => {
        if (!deleting) setBatchDeleteConfirmOpen(false);
    };

    const handleBatchDelete = async () => {
        const ids = [...selectedIDs];
        if (ids.length === 0 || deleteInFlightRef.current) return;
        deleteInFlightRef.current = true;
        // Ignore a stale list response that was started before this delete.
        listRequestRef.current++;
        setDeleting(true); setError("");
        // Remove the selected content from the visible result immediately.
        // loadEntries below reconciles the list if any individual delete fails.
        setEntries((current) => current.filter((entry) => !selectedIDs.has(entry.id)));
        setBatchDeleteConfirmOpen(false);
        setSelectedIDs(new Set());
        try {
            if (filterBot) {
                await DeleteBotMemories(filterBot, ids);
            } else {
                await DeleteMemories(ids);
            }
            await loadEntries();
        } catch (e) {
            // The batch is atomic: refresh restores the unchanged list, then
            // surface the original deletion error instead of clearing it.
            try {
                await loadEntries();
            } finally {
                setError(String(e));
            }
        } finally {
            deleteInFlightRef.current = false;
            setDeleting(false);
        }
    };

    return (
        <>
            {/* Filters */}
            <fieldset disabled={deleting} style={{ border: 0, padding: 0, margin: 0, minWidth: 0 }}>
            <div className="memory-edit-toolbar">
                <select value={filterBot} onChange={e => { setFilterBot(e.target.value); setSelectedIDs(new Set()); }} aria-label={t("Filter by MBot", "按 MBot 筛选")} data-testid="memory-bot-filter" className="memory-edit-toolbar__select">
                    <option value="">{t("Shared and projects", "共享与项目")}</option>
                    {bots.map(b => (<option key={b.id} value={b.id}>{b.title || b.id}</option>))}
                </select>
                <select value={filterCat} onChange={e => { setFilterCat(e.target.value); setSelectedIDs(new Set()); }} aria-label={t("Filter by category", "分类筛选")} className="memory-edit-toolbar__select">
                    {CATEGORIES.map(c => (<option key={c.value} value={c.value}>{catLabel(c.value, lang)}</option>))}
                </select>
                <div className="memory-search-field">
                    <span className="memory-search-field__icon"><SearchIcon /></span>
                    <input
                        placeholder={t("Search keyword…", "搜索关键词…")}
                        value={keyword}
                        onChange={e => { setKeyword(e.target.value); setSelectedIDs(new Set()); }}
                        aria-label={t("Search keyword", "搜索关键词")}
                        className="memory-search-field__input"
                    />
                </div>
            </div>
            </fieldset>

            <div className="memory-list-header">
                <label style={{ display: "inline-flex", alignItems: "center", gap: 6, fontSize: "0.74rem", color: colors.textSecondary, cursor: entries.length === 0 || deleting ? "default" : "pointer" }}>
                    <input
                        type="checkbox"
                        checked={entries.length > 0 && selectedIDs.size === entries.length}
                        disabled={entries.length === 0 || deleting}
                        onChange={toggleSelectAll}
                        aria-label={t("Select all filtered memories", "全选当前筛选结果")}
                    />
                    {selectedIDs.size === entries.length && entries.length > 0 ? t("Clear selection", "取消选择") : t("Select all", "全选")}
                </label>
                <button
                    type="button"
                    className="memory-batch-delete-btn"
                    disabled={selectedIDs.size === 0 || deleting}
                    onClick={() => setBatchDeleteConfirmOpen(true)}
                >
                    {deleting && <span style={{ ...buttonSpinnerStyle, marginRight: 6 }} />}
                    {t(`Delete selected (${selectedIDs.size})`, `批量删除 (${selectedIDs.size})`)}
                </button>
            </div>

            {error && <div role="alert" style={{ color: colors.danger, fontSize: "0.76rem", marginBottom: 8 }}>{error}</div>}
            {loading && <div style={{ fontSize: "0.76rem", color: colors.textMuted }}>{t("Loading…", "加载中…")}</div>}

            {/* Entry list */}
            <fieldset disabled={deleting} style={{ border: 0, padding: 0, margin: 0, minWidth: 0 }}>
            <div className="memory-entry-list">
                {entries.length === 0 && !loading && (
                    <div className="memory-empty">{t("No memory entries", "暂无记忆条目")}</div>
                )}
                {entries.map(entry => (
                    <div key={entry.id} className={selectedIDs.has(entry.id) ? "memory-entry-card memory-entry-card--selected" : "memory-entry-card"}>
                        <input
                            type="checkbox"
                            className="memory-entry-card__check"
                            checked={selectedIDs.has(entry.id)}
                            disabled={deleting}
                            onChange={() => toggleSelected(entry.id)}
                            aria-label={t(`Select memory: ${entry.content}`, `选择记忆：${entry.content}`)}
                        />
                        <div className="memory-entry-card__body">
                            <div className="memory-entry-card__pills">
                                <span className="memory-pill memory-pill--category" style={categoryPillStyle(entry.category)}>{catLabel(entry.category, lang)}</span>
                                <span className="memory-pill">{memoryEntryStatusLabel(entry, t)}</span>
                                {memoryOwnerLabel(entry.owner_id) && (
                                    <span className="memory-pill" title={entry.owner_id}>{memoryOwnerLabel(entry.owner_id)}</span>
                                )}
                                {(entry.tags || []).map(tag => (
                                    <span key={tag} className="memory-pill">#{tag}</span>
                                ))}
                            </div>
                            <div className="memory-entry-card__content">{entry.content}</div>
                            <div className="memory-entry-card__meta">{t("Updated", "更新")}: {formatMemoryDate(entry.updated_at, lang)} · {t("Access", "访问")}: {entry.access_count}</div>
                        </div>
                        <div className="memory-entry-card__actions">
                            <button type="button" className="memory-icon-btn" onClick={() => openEdit(entry)} aria-label={t("Edit", "编辑")} title={t("Edit", "编辑")}>
                                <EditIcon />
                            </button>
                            <button type="button" className="memory-icon-btn memory-icon-btn--danger" onClick={() => setDeleteTarget(entry.id)} aria-label={t("Delete", "删除")} title={t("Delete", "删除")}>
                                <TrashIcon />
                            </button>
                        </div>
                    </div>
                ))}
            </div>
            </fieldset>

            {/* Delete confirmation */}
            {deleteTarget && (
                <ModalOverlay onClose={() => setDeleteTarget(null)}>
                    <p style={{ fontSize: "0.82rem", marginBottom: 16 }}>{t("Delete this memory? This cannot be undone.", "确定删除这条记忆？此操作不可撤销。")}</p>
                    <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                        <button disabled={deleting} onClick={() => setDeleteTarget(null)} style={cancelBtnStyle}>{t("Cancel", "取消")}</button>
                        <button disabled={deleting} onClick={() => handleDelete(deleteTarget)} style={dangerBtnStyle}>{deleting && <span style={{ ...buttonSpinnerStyle, marginRight: 6 }} />}{t("Delete", "删除")}</button>
                    </div>
                </ModalOverlay>
            )}

            {batchDeleteConfirmOpen && (
                <ModalOverlay onClose={closeBatchDeleteConfirm}>
                    <p style={{ fontSize: "0.82rem", marginBottom: 16 }}>
                        {t(`Delete ${selectedIDs.size} selected memories? This cannot be undone.`, `确定删除选中的 ${selectedIDs.size} 条记忆？此操作不可撤销。`)}
                    </p>
                    <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                        <button disabled={deleting} onClick={() => setBatchDeleteConfirmOpen(false)} style={cancelBtnStyle}>{t("Cancel", "取消")}</button>
                        <button disabled={deleting} onClick={handleBatchDelete} style={dangerBtnStyle}>{deleting && <span style={{ ...buttonSpinnerStyle, marginRight: 6 }} />}{t("Delete selected", "批量删除")}</button>
                    </div>
                </ModalOverlay>
            )}

            {/* Create / Edit dialog */}
            {dlgOpen && (
                <ModalOverlay onClose={() => setDlgOpen(false)}>
                    <div style={{ width: 420, maxWidth: "90vw" }}>
                        <h4 style={{ fontSize: "0.82rem", margin: "0 0 14px", color: colors.text }}>{editEntry ? t("Edit Memory", "编辑记忆") : t("New Memory", "新建记忆")}</h4>
                        <div style={{ marginBottom: 10 }}>
                            <label style={labelStyle}>{t("Category", "分类")}</label>
                            <select value={formCategory} onChange={e => setFormCategory(e.target.value)} style={{ ...inputStyle, width: "auto" }}>
                                {CATEGORIES.filter(c => c.value).map(c => (<option key={c.value} value={c.value}>{catLabel(c.value, lang)}</option>))}
                            </select>
                        </div>
                        <div style={{ marginBottom: 10 }}>
                            <label style={labelStyle}>{t("Content", "内容")}</label>
                            <textarea value={formContent} onChange={e => setFormContent(e.target.value)} rows={4} style={{ ...inputStyle, resize: "vertical", fontFamily: "inherit" }} />
                        </div>
                        <div style={{ marginBottom: 14 }}>
                            <label style={labelStyle}>{t("Tags (comma separated)", "标签（逗号分隔）")}</label>
                            <input value={formTags} onChange={e => setFormTags(e.target.value)} placeholder="tag1, tag2" style={inputStyle} />
                        </div>
                        {error && <p role="alert" className="settings-error">{error}</p>}
                        <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                            <button onClick={() => setDlgOpen(false)} style={cancelBtnStyle}>{t("Cancel", "取消")}</button>
                            <button onClick={handleSave} disabled={saving || !formContent.trim()} style={{ ...primaryBtnStyle, opacity: saving || !formContent.trim() ? 0.5 : 1, cursor: saving || !formContent.trim() ? "default" : "pointer" }}>{saving ? t("Saving…", "保存中…") : t("Save", "保存")}</button>
                        </div>
                    </div>
                </ModalOverlay>
            )}
        </>
    );
}
