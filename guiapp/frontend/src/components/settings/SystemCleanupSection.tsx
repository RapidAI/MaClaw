import {
    CleanSystemCleanupCategories,
    CleanSystemCleanupNow,
    GetSystemCleanupStatus,
    GetTempDir,
    LoadConfig,
    OpenFileOrShowInFolder,
    PatchConfigFields,
} from '../../../wailsjs/go/main/App';
import { EventsOff, EventsOn } from '../../../wailsjs/runtime';
import { useEffect, useMemo, useRef, useState } from 'react';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';

type CleanupCategoryStatus = {
    id?: string;
    scope?: string;
    size_bytes?: number;
    item_count?: number;
    size_approximate?: boolean;
    selected?: boolean;
};

type CleanupStatus = {
    auto_enabled?: boolean;
    interval_days?: number;
    max_bytes?: number;
    last_cleanup_at?: string;
    total_bytes?: number;
    total_all_bytes?: number;
    data_dir_bytes?: number;
    data_dir_approximate?: boolean;
    os_temp_bytes?: number;
    os_temp_approximate?: boolean;
    managed_temp_dir?: string;
    total_approximate?: boolean;
    categories?: CleanupCategoryStatus[];
};

type CleanupResult = {
    freed_bytes?: number;
    removed_count?: number;
    skipped_recent?: number;
    skipped_busy?: number;
    skipped?: boolean;
    reason?: string;
    incomplete?: boolean;
    errors?: string[];
};

type CleanupProgress = {
    phase?: string;
    percent?: number;
    category_id?: string;
    freed_bytes?: number;
    index?: number;
    total?: number;
};

type SystemCleanupSectionProps = {
    config: corelib.AppConfig | null;
    setConfig: (c: corelib.AppConfig) => void;
    lang: string;
    showToastMessage: (message: string) => void;
};

type CatalogEntry = {
    id: string;
    group: 'data_dir' | 'system';
    label: string;
    hint: string;
};

const textForLang = localizeText;
const mb = 1024 * 1024;
const defaultMaxBytes = 1024 * mb;
const maxMaxMb = 1024 * 1024; // 1 TiB, matching corelib.MaxSystemCleanupMaxBytes

const cleanupCatalog = (lang: string): CatalogEntry[] => [
    {
        id: 'tool_packages',
        group: 'data_dir',
        label: textForLang(lang, 'Tool packages', '工具更新包', '工具更新包'),
        hint: textForLang(lang, 'Cached tool installer packages under data/cache', 'data/cache 下可重新下载的工具更新包与缓存', 'data/cache 下可重新下載的工具更新包與快取'),
    },
    {
        id: 'app_temp',
        group: 'data_dir',
        label: textForLang(lang, 'App temp files', '应用临时文件', '應用臨時檔案'),
        hint: textForLang(lang, 'Managed temp/ files, expired staged inputs, abandoned migration staging, and old diagnostic archives', 'temp/ 下的应用临时文件、过期暂存输入、中断的迁移暂存与旧诊断包', 'temp/ 下的應用臨時檔案、過期暫存輸入、中斷的遷移暫存與舊診斷包'),
    },
    {
        id: 'data_staging',
        group: 'data_dir',
        label: textForLang(lang, 'Data dir staging & leftovers', '数据目录暂存与残留', '資料目錄暫存與殘留'),
        hint: textForLang(lang, 'Interrupted .tmp/.part files, file-companion work/pull-staging, skills_staging, expired .prev backups, and market upload drafts', '数据目录内中断残留的 .tmp/.part 文件、伴读工作/拉取暂存、技能安装暂存与过期 .prev 备份', '資料目錄內中斷殘留的 .tmp/.part 檔案、伴讀工作/拉取暫存、技能安裝暫存與過期 .prev 備份'),
    },
    {
        id: 'tool_results',
        group: 'data_dir',
        label: textForLang(lang, 'Tool outputs & spill caches', '工具输出与结果缓存', '工具輸出與結果快取'),
        hint: textForLang(lang, 'Spilled tool_results handles, database_results query cursors, remote skill artifact cache, and PPT style preview thumbnails (encryption keys stay)', '溢出的工具输出句柄、数据库查询游标缓存、远端技能产物缓存和 PPT 风格缩略图（加密密钥始终保留）', '溢出的工具輸出句柄、資料庫查詢游標快取、遠端技能產物快取和 PPT 風格縮圖（加密金鑰始終保留）'),
    },
    {
        id: 'debug_dumps',
        group: 'data_dir',
        label: textForLang(lang, 'Audio & debug dumps', '音频与调试转储', '音訊與除錯轉儲'),
        hint: textForLang(lang, 'ASR/recording debug dumps (asr_dump, record_dump) and temporary screenshot/audio capture files', 'ASR/录音调试转储目录（asr_dump、record_dump）及临时截图/音频捕获文件', 'ASR/錄音除錯轉儲目錄（asr_dump、record_dump）及臨時截圖/音訊擷取檔案'),
    },
    {
        id: 'im_temp_files',
        group: 'data_dir',
        label: textForLang(lang, 'IM attachment cache', 'IM 接收附件缓存', 'IM 接收附件快取'),
        hint: textForLang(lang, 'Inbound IM attachments cached under im_files/ (auto cleanup keeps files from the last 24 hours)', 'im_files/ 下缓存的 IM 接收附件（自动清理保留最近 24 小时的文件）', 'im_files/ 下快取的 IM 接收附件（自動清理保留最近 24 小時的檔案）'),
    },
    {
        id: 'rebuildable_index',
        group: 'data_dir',
        label: textForLang(lang, 'Rebuildable indexes & cache', '可重建索引与缓存', '可重建索引與快取'),
        hint: textForLang(lang, 'Search indexes, tool embeddings, intent anchors, and cache/ entries that rebuild automatically', '搜索索引、工具向量、意图锚点与 cache/ 下可自动重建的缓存', '搜尋索引、工具向量、意圖錨點與 cache/ 下可自動重建的快取'),
    },
    {
        id: 'llm_partials',
        group: 'data_dir',
        label: textForLang(lang, 'Model response leftovers', '模型响应残留', '模型回應殘留'),
        hint: textForLang(lang, 'Incomplete .llm_resp_*.tmp files left by interrupted model responses', '模型响应中断残留的 .llm_resp_*.tmp 临时文件', '模型回應中斷殘留的 .llm_resp_*.tmp 臨時檔案'),
    },
    {
        id: 'skill_temp',
        group: 'system',
        label: textForLang(lang, 'Workspace skill temp', '工作区技能临时', '工作區技能臨時'),
        hint: textForLang(lang, 'Temporary files under workspace .maclaw-tmp/', '工作区 .maclaw-tmp/ 下的临时文件', '工作區 .maclaw-tmp/ 下的臨時檔案'),
    },
    {
        id: 'skill_staging',
        group: 'system',
        label: textForLang(lang, 'Skill & plugin staging', '技能与插件安装暂存', '技能與外掛安裝暫存'),
        hint: textForLang(lang, 'OS temp folders for skill/plugin downloads, security scans, sandboxes, and publish archives', '系统临时目录中的技能/插件下载、安全扫描、沙箱与打包暂存', '系統臨時目錄中的技能/外掛下載、安全掃描、沙箱與打包暫存'),
    },
    {
        id: 'doc_preview',
        group: 'system',
        label: textForLang(lang, 'Document & cloud preview', '文档与云端预览', '文件與雲端預覽'),
        hint: textForLang(lang, 'Temporary PDF/PPT/LaTeX/mobile/cloud preview files (local VS Code snapshots stay)', 'PDF/PPT/LaTeX/移动端与云端只读预览缓存（本地 VS Code 快照会保留）', 'PDF/PPT/LaTeX/行動端與雲端唯讀預覽快取（本機 VS Code 快照會保留）'),
    },
    {
        id: 'clipboard_paste',
        group: 'system',
        label: textForLang(lang, 'Clipboard paste', '粘贴暂存', '貼上暫存'),
        hint: textForLang(lang, 'Temporary clipboard images and text staged in OS temp', '系统临时目录中的剪贴板图片与文本暂存', '系統臨時目錄中的剪貼簿圖片與文字暫存'),
    },
    {
        id: 'preview_browser',
        group: 'system',
        label: textForLang(lang, 'Preview browser', '预览浏览器', '預覽瀏覽器'),
        hint: textForLang(lang, 'Ephemeral headless preview browser profiles', '临时无头预览浏览器配置目录', '臨時無頭預覽瀏覽器設定目錄'),
    },
    {
        id: 'spilled_scripts',
        group: 'system',
        label: textForLang(lang, 'Spilled scripts & bg logs', '溢出脚本与后台日志', '溢出指令碼與背景日誌'),
        hint: textForLang(lang, 'Temporary shell/Python scripts, background task logs, and merge scratch files', '临时脚本、后台任务日志与合并临时文件', '臨時指令碼、背景任務日誌與合併臨時檔案'),
    },
    {
        id: 'coding_verify',
        group: 'system',
        label: textForLang(lang, 'Coding verify & simulator', '编程校验与模拟器', '程式校驗與模擬器'),
        hint: textForLang(lang, 'Temporary build/verify output and simulator scratch directories', '编程构建校验输出与模拟器临时目录', '程式建置校驗輸出與模擬器臨時目錄'),
    },
    {
        id: 'intent_shadow',
        group: 'system',
        label: textForLang(lang, 'Intent shadow & sync temp', '意图影子与同步暂存', '意圖影子與同步暫存'),
        hint: textForLang(lang, 'Intent shadow and enterprise knowledge sync temporary files', '意图影子与知识同步临时文件', '意圖影子與知識同步臨時檔案'),
    },
    {
        id: 'demo_shots',
        group: 'system',
        label: textForLang(lang, 'Demo screenshots', '演示截图', '示範截圖'),
        hint: textForLang(lang, 'Temporary demo screenshot captures', '演示过程产生的临时截图', '示範過程產生的臨時截圖'),
    },
    {
        id: 'desktop_staging',
        group: 'system',
        label: textForLang(lang, 'Desktop service staging', '桌面服务暂存', '桌面服務暫存'),
        hint: textForLang(lang, 'Desktop service deploy and copy staging directories', '桌面服务部署与复制暂存目录', '桌面服務部署與複製暫存目錄'),
    },
    {
        id: 'webview_cache',
        group: 'system',
        label: textForLang(lang, 'Interface cache', '界面资源缓存', '介面資源快取'),
        hint: textForLang(lang, 'WebView2 static asset caches (cookies and preferences stay)', 'WebView2 静态资源缓存（登录态与偏好设置会保留）', 'WebView2 靜態資源快取（登入狀態與偏好設定會保留）'),
    },
    {
        id: 'audit_temp',
        group: 'system',
        label: textForLang(lang, 'Security audit & session temp', '安全审计与会话暂存', '安全稽核與會話暫存'),
        hint: textForLang(lang, 'Temporary security audit and session state files', '安全审计与临时会话状态文件', '安全稽核與臨時會話狀態檔案'),
    },
    {
        id: 'vrepo_auth',
        group: 'system',
        label: textForLang(lang, 'Repo auth temp', '仓库认证暂存', '倉庫認證暫存'),
        hint: textForLang(lang, 'Temporary virtual repository authentication staging', '虚拟仓库临时认证文件', '虛擬倉庫臨時認證檔案'),
    },
];

const defaultCleanup = {
    enabled: true,
    interval_days: 7,
    max_bytes: defaultMaxBytes,
    disabled_categories: [] as string[],
    last_cleanup_at: '',
};

const normalizeCleanup = (value: any = {}) => ({
    ...defaultCleanup,
    ...value,
    enabled: value.enabled ?? defaultCleanup.enabled,
    interval_days: value.interval_days || defaultCleanup.interval_days,
    max_bytes: value.max_bytes || defaultCleanup.max_bytes,
    disabled_categories: Array.isArray(value.disabled_categories) ? value.disabled_categories : [],
    last_cleanup_at: value.last_cleanup_at || '',
});

const formatBytes = (value: number) => {
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let size = Math.max(0, value || 0);
    let unit = 0;
    while (size >= 1024 && unit < units.length - 1) {
        size /= 1024;
        unit += 1;
    }
    const digits = unit === 0 || size >= 10 ? 0 : 1;
    return `${size.toFixed(digits)} ${units[unit]}`;
};

const formatStamp = (value: string) => {
    const parsed = new Date(value);
    if (Number.isNaN(parsed.getTime())) return value;
    return parsed.toLocaleString();
};

export const SystemCleanupSection = ({ config, setConfig, lang, showToastMessage }: SystemCleanupSectionProps) => {
    const [status, setStatus] = useState<CleanupStatus | null>(null);
    const [busy, setBusy] = useState(false);
    const [refreshing, setRefreshing] = useState(false);
    const [saving, setSaving] = useState(false);
    const [progress, setProgress] = useState<CleanupProgress | null>(null);
    const [maxMbDraft, setMaxMbDraft] = useState('');
    const [intervalDraft, setIntervalDraft] = useState('');
    const [disabledOverride, setDisabledOverride] = useState<string[] | null>(null);
    const pendingPatch = useRef<Record<string, any> | null>(null);
    const savingRef = useRef(false);
    const disabledOverrideRef = useRef<string[] | null>(null);
    const refreshSeqRef = useRef(0);
    const statusCleanupFallback = useMemo(() => {
        if (!status) return undefined;
        const disabledCategories = (status.categories || [])
            .filter((item) => item.id && item.selected === false)
            .map((item) => item.id as string);
        return {
            enabled: status.auto_enabled,
            interval_days: status.interval_days,
            max_bytes: status.max_bytes,
            last_cleanup_at: status.last_cleanup_at,
            disabled_categories: disabledCategories,
        };
    }, [status]);
    const cleanup = useMemo(
        () => normalizeCleanup((config as any)?.system_cleanup ?? statusCleanupFallback),
        [config, statusCleanupFallback],
    );
    const configuredDataDir = (config as any)?.data_dir || '';
    const catalog = useMemo(() => cleanupCatalog(lang), [lang]);
    const dataDirCatalog = useMemo(() => catalog.filter((item) => item.group === 'data_dir'), [catalog]);
    const systemCatalog = useMemo(() => catalog.filter((item) => item.group === 'system'), [catalog]);
    const labels = useMemo(() => new Map(catalog.map((item) => [item.id, item.label])), [catalog]);
    const sizes = useMemo(() => {
        const out = new Map<string, CleanupCategoryStatus>();
        for (const item of status?.categories || []) {
            if (item.id) out.set(item.id, item);
        }
        return out;
    }, [status]);
    const disabled = useMemo(
        () => new Set(disabledOverride ?? cleanup.disabled_categories ?? []),
        [disabledOverride, cleanup.disabled_categories],
    );
    const lastCleanupAt = status?.last_cleanup_at || cleanup.last_cleanup_at;

    const refreshStatus = async () => {
        const seq = ++refreshSeqRef.current;
        setRefreshing(true);
        try {
            const next = await GetSystemCleanupStatus();
            if (seq === refreshSeqRef.current) {
                setStatus(next);
            }
        } catch (err: any) {
            if (seq === refreshSeqRef.current) {
                showToastMessage(err?.message || String(err));
            }
        } finally {
            if (seq === refreshSeqRef.current) {
                setRefreshing(false);
            }
        }
    };

    useEffect(() => {
        void refreshStatus();
    }, [configuredDataDir]);

    useEffect(() => {
        const handler = (payload: CleanupProgress) => {
            setProgress(payload || null);
        };
        EventsOn('system-cleanup-progress', handler);
        return () => EventsOff('system-cleanup-progress');
    }, []);

    useEffect(() => {
        setMaxMbDraft(String(Math.round(cleanup.max_bytes / mb)));
        setIntervalDraft(String(cleanup.interval_days));
    }, [cleanup.max_bytes, cleanup.interval_days]);

    const flushCleanup = async () => {
        if (!config || savingRef.current) return;
        savingRef.current = true;
        setSaving(true);
        try {
            while (pendingPatch.current) {
                const next = pendingPatch.current;
                pendingPatch.current = null;
                try {
                    const saved = await PatchConfigFields({ system_cleanup: next });
                    setConfig(new corelib.AppConfig(saved));
                } catch (err: any) {
                    showToastMessage(err?.message || String(err));
                    break;
                }
            }
        } finally {
            savingRef.current = false;
            setSaving(false);
            if (pendingPatch.current) {
                void flushCleanup();
                return;
            }
            disabledOverrideRef.current = null;
            setDisabledOverride(null);
        }
    };

    const enqueueCleanup = (patch: Record<string, any>) => {
        if (!config) return;
        pendingPatch.current = { ...(pendingPatch.current ?? {}), ...patch };
        void flushCleanup();
    };

    const commitMaxBytes = () => {
        const parsed = Number(maxMbDraft || 1024);
        const nextMb = Math.min(maxMaxMb, Math.max(64, Number.isFinite(parsed) ? parsed : 1024));
        const normalized = Math.round(nextMb);
        setMaxMbDraft(String(normalized));
        if (normalized * mb !== cleanup.max_bytes) {
            enqueueCleanup({ max_bytes: normalized * mb });
        }
    };

    const commitInterval = () => {
        const parsed = Number(intervalDraft || 7);
        const nextDays = Math.min(365, Math.max(1, Number.isFinite(parsed) ? parsed : 7));
        const normalized = Math.round(nextDays);
        setIntervalDraft(String(normalized));
        if (normalized !== cleanup.interval_days) {
            enqueueCleanup({ interval_days: normalized });
        }
    };

    const toggleCategory = (id: string, checked: boolean) => {
        if (!config) return;
        const next = new Set<string>(disabledOverrideRef.current ?? cleanup.disabled_categories ?? []);
        if (checked) next.delete(id);
        else next.add(id);
        const list = [...next];
        disabledOverrideRef.current = list;
        setDisabledOverride(list);
        enqueueCleanup({ disabled_categories: list });
    };

    const setAllCategories = (selected: boolean) => {
        if (!config) return;
        const list = selected ? [] : catalog.map((item) => item.id);
        disabledOverrideRef.current = list;
        setDisabledOverride(list);
        enqueueCleanup({ disabled_categories: list });
    };

    const reportCleanupResult = (result: CleanupResult) => {
        if (result?.skipped && result.reason === 'busy') {
            showToastMessage(textForLang(lang, 'Cleanup is already running.', '清理已在进行。', '清理已在進行。'));
            return;
        }
        const freed = formatBytes(result?.freed_bytes || 0);
        if (result?.incomplete) {
            if ((result.removed_count || 0) === 0 && (result.freed_bytes || 0) === 0) {
                showToastMessage(textForLang(lang, 'Cleanup did not finish. Run it again to continue.', '清理未完成，可再次执行以继续。', '清理未完成，可再次執行以繼續。'));
                return;
            }
            showToastMessage(textForLang(
                lang,
                `Cleaned ${freed}. Some items remain. Run cleanup again to continue.`,
                `已清理 ${freed}。还有未完成的项，可再次清理。`,
                `已清理 ${freed}。還有未完成的項，可再次清理。`,
            ));
            return;
        }
        if ((result?.removed_count || 0) === 0 && (result?.skipped_busy || 0) === 0 && (result?.freed_bytes || 0) === 0) {
            showToastMessage(textForLang(lang, 'Nothing to clean.', '没有可清理的文件。', '沒有可清理的檔案。'));
            return;
        }
        if ((result?.skipped_busy || 0) > 0) {
            if ((result?.removed_count || 0) === 0 && (result?.freed_bytes || 0) === 0) {
                showToastMessage(textForLang(
                    lang,
                    `${result?.skipped_busy} item(s) were in use and kept.`,
                    `有 ${result?.skipped_busy} 项正在使用，已跳过。`,
                    `有 ${result?.skipped_busy} 項正在使用，已跳過。`,
                ));
                return;
            }
            showToastMessage(textForLang(
                lang,
                `Cleaned ${freed}. ${result?.skipped_busy} item(s) were in use and kept.`,
                `已清理 ${freed}。有 ${result?.skipped_busy} 项正在使用，已跳过。`,
                `已清理 ${freed}。有 ${result?.skipped_busy} 項正在使用，已跳過。`,
            ));
            return;
        }
        if ((result?.freed_bytes || 0) === 0 && (result?.removed_count || 0) > 0) {
            showToastMessage(textForLang(
                lang,
                `Cleaned ${result?.removed_count} item(s).`,
                `已清理 ${result?.removed_count} 项。`,
                `已清理 ${result?.removed_count} 項。`,
            ));
            return;
        }
        showToastMessage(textForLang(
            lang,
            `Cleaned, freed ${freed}.`,
            `已清理，释放 ${freed}。`,
            `已清理，釋放 ${freed}。`,
        ));
    };

    const cleanNow = async () => {
        if (busy) return;
        setBusy(true);
        setProgress({ phase: 'clean', percent: 1 });
        try {
            const result = await CleanSystemCleanupNow() as CleanupResult;
            const savedConfig = new corelib.AppConfig(await LoadConfig());
            setConfig(savedConfig);
            await refreshStatus();
            reportCleanupResult(result);
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setBusy(false);
            setProgress(null);
        }
    };

    const cleanSingleCategory = async (categoryID: string) => {
        if (busy) return;
        setBusy(true);
        setProgress({ phase: 'clean', percent: 1, category_id: categoryID });
        try {
            const result = await CleanSystemCleanupCategories([categoryID]) as CleanupResult;
            await refreshStatus();
            reportCleanupResult(result);
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        } finally {
            setBusy(false);
            setProgress(null);
        }
    };

    const openManagedTempFolder = async () => {
        try {
            const dir = (await GetTempDir()) || status?.managed_temp_dir || '';
            if (!dir) return;
            await OpenFileOrShowInFolder(dir);
        } catch (err: any) {
            showToastMessage(err?.message || String(err));
        }
    };

    const percent = Math.max(0, Math.min(100, progress?.percent || 0));
    const activeLabel = progress?.category_id ? labels.get(progress.category_id) || progress.category_id : '';
    const { selectedBytes, selectedApproximate } = useMemo(() => {
        if (!status) return { selectedBytes: 0, selectedApproximate: false };
        let sum = 0;
        let approx = false;
        for (const item of catalog) {
            if (!disabled.has(item.id)) {
                const entry = sizes.get(item.id);
                sum += entry?.size_bytes || 0;
                if (entry?.size_approximate) approx = true;
            }
        }
        return { selectedBytes: sum, selectedApproximate: approx };
    }, [status, catalog, disabled, sizes]);
    const allSelected = catalog.every((item) => !disabled.has(item.id));
    const noneSelected = catalog.every((item) => disabled.has(item.id));
    const formatStatSize = (bytes: number, approx: boolean) => {
        if (!status) return '…';
        if (approx && !bytes) return '…';
        return `${approx ? '≥ ' : ''}${formatBytes(bytes)}`;
    };

    const renderCategoryGroup = (title: string, items: CatalogEntry[]) => (
        <div className="system-cleanup-section__group">
            <div className="system-cleanup-section__group-title">{title}</div>
            <div className="system-cleanup-section__categories">
                {items.map((item) => {
                    const size = sizes.get(item.id);
                    const checked = !disabled.has(item.id);
                    const itemCount = size?.item_count || 0;
                    const sizeBytes = size?.size_bytes || 0;
                    const hasContent = itemCount > 0 || sizeBytes > 0;
                    const sizeText = !size || (size.size_approximate && !sizeBytes)
                        ? '…'
                        : `${size.size_approximate ? '≥ ' : ''}${formatBytes(sizeBytes)}${itemCount > 0 ? textForLang(lang, ` · ${itemCount} item(s)`, ` · ${itemCount} 项`, ` · ${itemCount} 項`) : ''}`;
                    return (
                        <div key={item.id} className="system-cleanup-section__category-row" title={item.hint}>
                            <label>
                                <input
                                    type="checkbox"
                                    checked={checked}
                                    disabled={!config || saving || busy}
                                    onChange={(e) => toggleCategory(item.id, e.target.checked)}
                                />
                                <span>
                                    {item.label}
                                    <small>{sizeText}</small>
                                </span>
                            </label>
                            {hasContent && (
                                <button
                                    type="button"
                                    className="system-cleanup-section__category-clean"
                                    disabled={busy || saving}
                                    onClick={() => void cleanSingleCategory(item.id)}
                                    title={textForLang(lang, `Clean ${item.label}`, `清理${item.label}`, `清理${item.label}`)}
                                >
                                    {textForLang(lang, 'Clean', '清理', '清理')}
                                </button>
                            )}
                        </div>
                    );
                })}
            </div>
        </div>
    );

    return (
        <section className="system-settings-card system-cleanup-section">
            <div className="system-cleanup-section__header">
                <div>
                    <h4>{textForLang(lang, 'System Cleanup', '系统清理', '系統清理')}</h4>
                    <p>
                        {textForLang(
                            lang,
                            'Manages all regenerable temporary files, staging leftovers, and caches across the data directory, workspace, and OS temp. Conversations, knowledge, settings, sign-in data, active worktrees, encryption keys, and live staged/report files stay.',
                            '统一管理数据目录、工作区和系统临时目录中的所有可重建临时文件、暂存残留与缓存。对话、知识库、设置、登录数据、活跃工作树、加密密钥和活跃中的暂存/问题报告包会保留。',
                            '統一管理資料目錄、工作區和系統臨時目錄中的所有可重建臨時檔案、暫存殘留與快取。對話、知識庫、設定、登入資料、活躍工作樹、加密金鑰和活躍中的暫存/問題報告包會保留。',
                        )}
                    </p>
                </div>
                <div className="system-cleanup-section__header-actions">
                    {status?.managed_temp_dir && (
                        <button type="button" className="btn-secondary" disabled={busy} onClick={() => void openManagedTempFolder()}>
                            {textForLang(lang, 'Temp Folder', '打开临时目录', '開啟臨時目錄')}
                        </button>
                    )}
                    <button type="button" className="btn-secondary" disabled={busy || refreshing} onClick={() => void refreshStatus()}>
                        {refreshing
                            ? textForLang(lang, 'Refreshing…', '刷新中…', '重新整理中…')
                            : textForLang(lang, 'Refresh', '刷新', '重新整理')}
                    </button>
                </div>
            </div>

            <div className="system-cleanup-section__stats-grid">
                <div className="system-cleanup-section__stats">
                    <strong>{formatStatSize(selectedBytes, selectedApproximate)}</strong>
                    <span>
                        {textForLang(lang, 'Selected temporary files', '已选临时文件', '已選臨時檔案')}
                    </span>
                </div>
                <div className="system-cleanup-section__stats">
                    <strong>{formatStatSize(status?.data_dir_bytes || 0, !!status?.data_dir_approximate)}</strong>
                    <span>
                        {textForLang(lang, 'Data directory temp & cache', '数据目录临时与缓存', '資料目錄臨時與快取')}
                    </span>
                </div>
                <div className="system-cleanup-section__stats">
                    <strong>{formatStatSize(status?.os_temp_bytes || 0, !!status?.os_temp_approximate)}</strong>
                    <span>
                        {textForLang(lang, 'Workspace & system temp', '工作区与系统临时', '工作區與系統臨時')}
                    </span>
                </div>
            </div>
            {status?.managed_temp_dir && (
                <div className="system-cleanup-section__path" title={status.managed_temp_dir}>
                    {textForLang(lang, 'Data temp dir: ', '数据临时目录：', '資料臨時目錄：')}
                    <code>{status.managed_temp_dir}</code>
                </div>
            )}

            <div className="system-cleanup-section__controls">
                <label>
                    <input
                        type="checkbox"
                        checked={cleanup.enabled}
                        disabled={!config || saving || busy}
                        onChange={(e) => enqueueCleanup({ enabled: e.target.checked })}
                    />
                    <span>{textForLang(lang, 'Automatic cleanup', '自动清理', '自動清理')}</span>
                </label>
                <label>
                    <span>{textForLang(lang, 'Interval (days)', '清理间隔（天）', '清理間隔（天）')}</span>
                    <input
                        type="number"
                        min={1}
                        max={365}
                        value={intervalDraft}
                        disabled={!config || !cleanup.enabled || saving || busy}
                        onChange={(e) => setIntervalDraft(e.target.value)}
                        onBlur={commitInterval}
                        onKeyDown={(e) => {
                            if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
                        }}
                    />
                </label>
                <label>
                    <span>{textForLang(lang, 'Size threshold (MB)', '容量阈值 (MB)', '容量閾值 (MB)')}</span>
                    <input
                        type="number"
                        min={64}
                        max={maxMaxMb}
                        step={64}
                        value={maxMbDraft}
                        disabled={!config || !cleanup.enabled || saving || busy}
                        onChange={(e) => setMaxMbDraft(e.target.value)}
                        onBlur={commitMaxBytes}
                        onKeyDown={(e) => {
                            if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
                        }}
                    />
                </label>
            </div>
            <p className="system-cleanup-section__hint">
                {textForLang(
                    lang,
                    'Automatic cleanup is on by default. The first run only starts the timer, unless the selected files already exceed the size threshold (default 1024 MB). Later runs follow the interval, and also run early while the size stays above the threshold. Automatic cleanup keeps files written in the last 15 minutes (and active staged uploads, tool output handles, and IM attachments from the last 24 hours). Clean now ignores the interval, the threshold, and that wait.',
                    '自动清理默认开启。第一次只开始计时，除非所选文件已经超过容量阈值（默认 1024 MB）。之后按间隔清理，容量仍超过阈值时也会提前清理。自动清理会保留最近 15 分钟写入的文件（以及最近 24 小时内的暂存输入、工具输出句柄与 IM 附件），过期的中断残留会被自动回收。立即清理不受间隔、阈值和等待时间限制。',
                    '自動清理預設開啟。第一次只開始計時，除非所選檔案已經超過容量閾值（預設 1024 MB）。之後按間隔清理，容量仍超過閾值時也會提前清理。自動清理會保留最近 15 分鐘寫入的檔案（以及最近 24 小時內的暫存輸入、工具輸出句柄與 IM 附件），過期的中斷殘留會被自動回收。立即清理不受間隔、閾值和等待時間限制。',
                )}
            </p>

            <div className="system-cleanup-section__select-bar">
                <span>
                    {textForLang(lang, 'Cleanup categories', '清理分类', '清理分類')}
                </span>
                <div className="system-cleanup-section__select-actions">
                    <button
                        type="button"
                        className="system-cleanup-section__link-btn"
                        disabled={!config || saving || busy || allSelected}
                        onClick={() => setAllCategories(true)}
                    >
                        {textForLang(lang, 'Select all', '全选', '全選')}
                    </button>
                    <button
                        type="button"
                        className="system-cleanup-section__link-btn"
                        disabled={!config || saving || busy || noneSelected}
                        onClick={() => setAllCategories(false)}
                    >
                        {textForLang(lang, 'Deselect all', '全不选', '全不選')}
                    </button>
                </div>
            </div>

            {renderCategoryGroup(
                textForLang(lang, 'Data directory temp & caches', '数据目录临时文件与缓存', '資料目錄臨時檔案與快取'),
                dataDirCatalog,
            )}
            {renderCategoryGroup(
                textForLang(lang, 'Workspace & system temp', '工作区与系统临时文件', '工作區與系統臨時檔案'),
                systemCatalog,
            )}

            {busy && (
                <div className="system-cleanup-section__progress">
                    <div
                        role="progressbar"
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={percent}
                    >
                        <div style={{ width: `${percent}%` }} />
                    </div>
                    <span>
                        {activeLabel
                            ? textForLang(lang, `Cleaning ${activeLabel}`, `正在清理${activeLabel}`, `正在清理${activeLabel}`)
                            : textForLang(lang, 'Cleaning…', '正在清理…', '正在清理…')}
                        {` ${percent}%`}
                    </span>
                </div>
            )}

            <div className="system-cleanup-section__actions">
                <button type="button" className="btn-primary" disabled={busy || saving || noneSelected} onClick={() => void cleanNow()}>
                    {busy
                        ? textForLang(lang, 'Cleaning…', '清理中…', '清理中…')
                        : textForLang(lang, 'Clean Now', '立即清理', '立即清理')}
                </button>
                <span>
                    {lastCleanupAt
                        ? textForLang(lang, `Last cleanup: ${formatStamp(lastCleanupAt)}`, `上次清理：${formatStamp(lastCleanupAt)}`, `上次清理：${formatStamp(lastCleanupAt)}`)
                        : textForLang(lang, 'No cleanup recorded yet', '尚无清理记录', '尚無清理記錄')}
                </span>
            </div>
        </section>
    );
};
