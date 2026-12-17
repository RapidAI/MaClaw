import { useState, useEffect, useCallback, useRef } from "react";
import {
    CompressMemories,
    ListMemoryBackups,
    RestoreMemoryBackup,
    DeleteMemoryBackup,
    SetAutoCompress,
    GetAutoCompressStatus,
    IsMemoryCompressing,
    GetMemoryMaxBackups,
    SetMemoryMaxBackups,
} from "../../../wailsjs/go/main/App";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { colors, radius } from "./styles";
import { formatMemoryDate } from "./memoryDate";
import { RestoreIcon, TrashIcon, buttonSpinnerStyle, cancelBtnStyle, dangerBtnStyle, ModalOverlay } from "./MemoryPanelShared";

interface BackupInfo {
    name: string;
    created_at: string;
    size_bytes: number;
    entry_count: number;
}

interface CompressResult {
    dedup_count: number;
    archived_count?: number;
    merged_count: number;
    compressed_count: number;
    skipped_count: number;
    error_count: number;
    saved_chars: number;
}

interface AutoCompressStatus {
    running: boolean;
    enabled?: boolean;
    last_run?: string;
    last_error?: string;
}

/** Human-readable file size. */
function fmtSize(b: number): string {
    if (b < 1024) return `${b} B`;
    if (b < 1048576) return `${(b / 1024).toFixed(1)} KB`;
    return `${(b / 1048576).toFixed(1)} MB`;
}

type TimeMachineProps = {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    lang: string;
    /** Called after restore or compress so the edit tab can refresh. */
    onDataChanged: () => void;
};

export function TimeMachineTab({ t, lang, onDataChanged }: TimeMachineProps) {
    const [compressing, setCompressing] = useState(false);
    const [compressResult, setCompressResult] = useState<CompressResult | null>(null);
    const [backups, setBackups] = useState<BackupInfo[]>([]);
    const [backupsLoading, setBackupsLoading] = useState(false);
    const [error, setError] = useState("");
    const [restoreTarget, setRestoreTarget] = useState<string | null>(null);
    const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
    const [autoEnabled, setAutoEnabled] = useState(false);
    const [serviceStatus, setServiceStatus] = useState<AutoCompressStatus | null>(null);
    const [toggling, setToggling] = useState(false);
    const [maxBackups, setMaxBackupsLocal] = useState(20);
    const [savingMax, setSavingMax] = useState(false);
    const [backupActionPending, setBackupActionPending] = useState(false);
    const backupsRequestRef = useRef(0);
    const statusRequestRef = useRef(0);

    const loadBackups = useCallback(async () => {
        const requestID = ++backupsRequestRef.current;
        setBackupsLoading(true);
        try {
            const list = await ListMemoryBackups();
            if (requestID === backupsRequestRef.current) setBackups(Array.isArray(list) ? list : []);
        } catch (e) {
            if (requestID === backupsRequestRef.current) setError(String(e));
        } finally {
            if (requestID === backupsRequestRef.current) setBackupsLoading(false);
        }
    }, []);

    const loadStatus = useCallback(async () => {
        const requestID = ++statusRequestRef.current;
        try {
            const s = await GetAutoCompressStatus();
            if (requestID !== statusRequestRef.current) return;
            setServiceStatus(s as AutoCompressStatus);
            const status = s as AutoCompressStatus;
            setAutoEnabled(!!(status?.enabled ?? status?.running));
        } catch { /* ignore */ }
    }, []);

    const loadMaxBackups = useCallback(async () => {
        try {
            const n = await GetMemoryMaxBackups();
            if (n > 0) setMaxBackupsLocal(n);
        } catch { /* ignore */ }
    }, []);

    useEffect(() => { loadBackups(); loadStatus(); loadMaxBackups(); }, [loadBackups, loadStatus, loadMaxBackups]);

    // On mount, check if a compression is already in progress (e.g. after tab switch).
    useEffect(() => {
        IsMemoryCompressing().then(running => {
            if (running) setCompressing(true);
        }).catch(() => { /* ignore */ });
    }, []);

    // Manual and legacy-loop compression finish here; the production Pipeline
    // emits memory:pipeline_completed instead and has its own listener below.
    useEffect(() => {
        const handler = async (result: any) => {
            // A compression round finished, but another may still be in flight
            // (manual + auto overlap). Query the backend for the true state.
            try {
                const stillRunning = await IsMemoryCompressing();
                setCompressing(stillRunning);
            } catch {
                setCompressing(false);
            }
            if (result && typeof result === "object") {
                setCompressResult(result as CompressResult);
            }
            loadBackups();
            loadStatus();
            onDataChanged();
        };
        const unsub = EventsOn("memory:compressed", handler);
        return () => {
            if (typeof unsub === "function") unsub();
            else EventsOff("memory:compressed");
        };
    }, [loadBackups, loadStatus, onDataChanged]);

    useEffect(() => {
        const handler = () => {
            loadBackups();
            loadStatus();
            onDataChanged();
        };
        const unsub = EventsOn("memory:pipeline_completed", handler);
        return () => {
            if (typeof unsub === "function") unsub();
            else EventsOff("memory:pipeline_completed");
        };
    }, [loadBackups, loadStatus, onDataChanged]);

    // Clean up delayed refresh timer on unmount.
    const autoRefreshTimer = useRef<ReturnType<typeof setTimeout>>();
    useEffect(() => () => clearTimeout(autoRefreshTimer.current), []);

    const handleToggleAuto = async () => {
        setToggling(true); setError("");
        try {
            const next = !autoEnabled;
            await SetAutoCompress(next);
            await loadStatus();
            if (next) {
                clearTimeout(autoRefreshTimer.current);
                autoRefreshTimer.current = setTimeout(async () => { await loadBackups(); await loadStatus(); onDataChanged(); }, 2000);
            }
        } catch (e) {
            setError(String(e));
        } finally {
            setToggling(false);
        }
    };

    const handleCompress = async () => {
        setCompressing(true); setError(""); setCompressResult(null);
        try {
            // Post-completion UI update (setCompressing(false), setCompressResult,
            // loadBackups, etc.) is handled by the "memory:compressed" event handler.
            // Go-side has a 5-minute context timeout; no client-side timeout needed.
            await CompressMemories();
        } catch (e) {
            setError(String(e));
            setCompressing(false);
        }
    };

    const handleRestore = async (name: string) => {
        if (backupActionPending) return;
        setBackupActionPending(true);
        setError("");
        try {
            await RestoreMemoryBackup(name);
            setRestoreTarget(null);
            await loadBackups();
            onDataChanged();
        } catch (e) { setError(String(e)); }
        finally { setBackupActionPending(false); }
    };

    const handleDeleteBackup = async (name: string) => {
        if (backupActionPending) return;
        setBackupActionPending(true);
        setError("");
        try {
            await DeleteMemoryBackup(name);
            setDeleteTarget(null);
            await loadBackups();
        } catch (e) { setError(String(e)); }
        finally { setBackupActionPending(false); }
    };

    return (
        <>
            {/* Auto-compress + One-shot compress in one row */}
            <div className="memory-status-card">
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
                    <div style={{ display: "flex", alignItems: "center", gap: 6, fontSize: "0.76rem", color: colors.text, fontWeight: 600, minWidth: 0 }}>
                        {t("Auto-Compress", "自动压缩")}
                        <span style={{ fontSize: "0.68rem", color: colors.textMuted, fontWeight: 400 }}>
                            {t("Every 6h dedup+LLM", "每6h去重+LLM压缩")}
                        </span>
                        {serviceStatus?.last_run && (
                            <span style={{ fontSize: "0.66rem", color: colors.textMuted, fontWeight: 400 }}>
                                · {formatMemoryDate(serviceStatus.last_run, lang)}
                                {serviceStatus.last_error && <span style={{ color: colors.danger }}> · {serviceStatus.last_error}</span>}
                            </span>
                        )}
                    </div>
                    <div style={{ display: "flex", alignItems: "center", gap: 6, flexShrink: 0 }}>
                        <button onClick={handleToggleAuto} disabled={toggling} style={{
                            padding: "4px 14px", fontSize: "0.74rem", fontWeight: 600, border: `1px solid ${autoEnabled ? colors.success : colors.border}`, borderRadius: radius.md, cursor: toggling ? "wait" : "pointer",
                            background: autoEnabled ? colors.successBg : colors.surfaceMuted, color: autoEnabled ? colors.success : colors.textSecondary, whiteSpace: "nowrap",
                        }}>
                            {autoEnabled ? t("ON", "已开启") : t("OFF", "已关闭")}
                        </button>
                        <button onClick={handleCompress} disabled={compressing} aria-label={t("Compress Now", "立即压缩")} style={{
                            padding: "4px 14px", fontSize: "0.74rem", fontWeight: 600, border: `1px solid ${compressing ? colors.border : colors.primary}`, borderRadius: radius.md, cursor: compressing ? "wait" : "pointer",
                            background: compressing ? colors.surfaceMuted : colors.primaryLight, color: compressing ? colors.textMuted : colors.primaryDark, opacity: compressing ? 0.75 : 1, whiteSpace: "nowrap",
                            display: "inline-flex", alignItems: "center", justifyContent: "center", gap: 6,
                        }}>
                            {compressing && <span aria-hidden="true" style={buttonSpinnerStyle} />}
                            {compressing ? t("Compressing…", "压缩中…") : t("Compress", "立即压缩")}
                        </button>
                    </div>
                </div>
                {compressResult && (
                    <div role="status" style={{ fontSize: "0.72rem", color: colors.success, background: colors.successBg, borderRadius: radius.sm, padding: "5px 10px", marginTop: 6 }}>
                        {compressResult.dedup_count > 0 && <>{t("Dedup", "去重")}: {compressResult.dedup_count} {t("removed", "条移除")} · </>}
                        {(compressResult.archived_count ?? 0) > 0 && <>{t("Archived", "归档")}: {compressResult.archived_count} {t("archived", "条归档")} · </>}
                        {compressResult.merged_count > 0 && <>{t("Merged", "合并")}: {compressResult.merged_count} {t("merged", "条合并")} · </>}
                        {t("Compress", "压缩")}: {compressResult.compressed_count} {t("compressed", "条已压缩")}, {compressResult.skipped_count} {t("skipped", "条跳过")}, {compressResult.error_count} {t("errors", "条失败")}, {t("saved", "节省")} {compressResult.saved_chars} {t("chars", "字符")}
                    </div>
                )}
            </div>

            {error && <div role="alert" style={{ color: colors.danger, fontSize: "0.76rem", marginBottom: 8 }}>{error}</div>}

            {/* Backup list */}
            <div className="memory-list-header">
                <div style={{ fontSize: "0.8rem", color: colors.text, fontWeight: 600 }}>{t("Backup History", "历史备份")}</div>
                <div style={{ display: "flex", alignItems: "center", gap: 4, fontSize: "0.7rem", color: colors.textMuted }}>
                    {t("Keep", "保留")}
                    <input
                        type="number" min={8} max={100} value={maxBackups}
                        onChange={e => { const v = parseInt(e.target.value, 10); if (!isNaN(v)) setMaxBackupsLocal(v); }}
                        onBlur={async () => { const clamped = Math.min(100, Math.max(8, maxBackups)); setMaxBackupsLocal(clamped); setSavingMax(true); try { await SetMemoryMaxBackups(clamped); loadBackups(); } catch (e) { setError(String(e)); } setSavingMax(false); }}
                        onKeyDown={e => { if (e.key === "Enter") (e.target as HTMLInputElement).blur(); }}
                        disabled={savingMax}
                        style={{ width: 48, padding: "2px 4px", fontSize: "0.7rem", border: `1px solid ${colors.border}`, borderRadius: radius.md, textAlign: "center", background: colors.surface, color: colors.text }}
                        aria-label={t("Max backups", "最大备份数")}
                    />
                    {t("backups", "份")}
                </div>
            </div>
            {backupsLoading && <div style={{ fontSize: "0.76rem", color: colors.textMuted }}>{t("Loading…", "加载中…")}</div>}
            <div className="memory-entry-list memory-entry-list--tm">
                {backups.length === 0 && !backupsLoading && (
                    <div className="memory-empty">{t("No backups yet", "暂无备份")}</div>
                )}
                {backups.map(bk => (
                    <div key={bk.name} className="memory-entry-card">
                        <span className="memory-entry-card__backup-icon" aria-hidden="true"><RestoreIcon /></span>
                        <div className="memory-entry-card__body">
                            <div className="memory-entry-card__content" style={{ fontSize: "0.76rem", fontWeight: 500 }}>{bk.name}</div>
                            <div className="memory-entry-card__meta">
                                {formatMemoryDate(bk.created_at, lang)} · {bk.entry_count >= 0 ? `${bk.entry_count} ${t("entries", "条")}` : "?"} · {fmtSize(bk.size_bytes)}
                            </div>
                        </div>
                        <div className="memory-entry-card__actions">
                            <button type="button" className="memory-icon-btn memory-icon-btn--success" disabled={backupActionPending} onClick={() => setRestoreTarget(bk.name)} aria-label={`${t("Restore", "恢复")} ${bk.name}`} title={t("Restore", "恢复")}>
                                <RestoreIcon />
                            </button>
                            <button type="button" className="memory-icon-btn memory-icon-btn--danger" disabled={backupActionPending} onClick={() => setDeleteTarget(bk.name)} aria-label={`${t("Delete", "删除")} ${bk.name}`} title={t("Delete", "删除")}>
                                <TrashIcon />
                            </button>
                        </div>
                    </div>
                ))}
            </div>

            {/* Restore confirmation */}
            {restoreTarget && (
                <ModalOverlay onClose={() => { if (!backupActionPending) setRestoreTarget(null); }}>
                    <p style={{ fontSize: "0.82rem", marginBottom: 6 }}>{t("Restore this backup?", "确定恢复此备份？")}</p>
                    <p style={{ fontSize: "0.72rem", color: colors.textMuted, marginBottom: 16 }}>
                        {t("Current memory will be replaced by this backup immediately. A safety backup of the current state will be created first.", "当前记忆将被此备份覆盖并立即生效。覆盖前会自动保存一份当前记忆的备份。")}
                    </p>
                    <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                        <button disabled={backupActionPending} onClick={() => setRestoreTarget(null)} style={cancelBtnStyle}>{t("Cancel", "取消")}</button>
                        <button disabled={backupActionPending} onClick={() => handleRestore(restoreTarget)} style={{ ...cancelBtnStyle, background: colors.successBg, color: colors.success, border: `1px solid ${colors.success}`, fontWeight: 600 }}>{backupActionPending ? t("Restoring...", "恢复中...") : t("Confirm Restore", "确认恢复")}</button>
                    </div>
                </ModalOverlay>
            )}

            {/* Delete backup confirmation */}
            {deleteTarget && (
                <ModalOverlay onClose={() => { if (!backupActionPending) setDeleteTarget(null); }}>
                    <p style={{ fontSize: "0.82rem", marginBottom: 16 }}>{t("Delete this backup?", "确定删除此备份？")}</p>
                    <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                        <button disabled={backupActionPending} onClick={() => setDeleteTarget(null)} style={cancelBtnStyle}>{t("Cancel", "取消")}</button>
                        <button disabled={backupActionPending} onClick={() => handleDeleteBackup(deleteTarget)} style={dangerBtnStyle}>{backupActionPending ? t("Deleting...", "删除中...") : t("Delete", "删除")}</button>
                    </div>
                </ModalOverlay>
            )}
        </>
    );
}
