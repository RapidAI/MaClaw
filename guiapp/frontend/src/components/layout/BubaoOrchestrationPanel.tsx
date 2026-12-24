import React, { useEffect, useMemo, useState } from "react";
import "./BubaoOrchestrationPanel.css";
import { BubaoLineFeed, BubaoLines } from "../../../wailsjs/go/main/App";
import {
    groupRowsIntoKanban,
    pauseAllBubaoTasks,
    pauseBubaoTaskGraceful,
    reorderBubaoQueue,
    resumeBubaoTask,
    steerBubaoTaskWithMode,
    steerKindLabel,
    type BubaoKanbanColumn,
    type BubaoKanbanRow,
    type BubaoLineFeedItem,
    type BubaoSteerKind,
} from "./bubaoOrchestration";

export interface BubaoOrchestrationPanelProps {
    rows: readonly BubaoKanbanRow[];
    activeLineID?: string;
    lineFeed?: readonly BubaoLineFeedItem[];
    onSelectTask?: (projectPath: string) => void;
    onStopTask?: (projectPath: string) => void;
    onForwardTask?: (sourcePath: string, sourceName: string) => void;
    onRefresh?: () => void;
}

const KANBAN_COLUMNS: ReadonlyArray<{ key: BubaoKanbanColumn; label: string }> = [
    { key: "queued", label: "排队中" },
    { key: "running", label: "运行中" },
    { key: "waiting", label: "待我确认" },
    { key: "review", label: "待验收" },
    { key: "settled", label: "已结束" },
];

export const BubaoOrchestrationPanel: React.FC<BubaoOrchestrationPanelProps> = ({
    rows,
    activeLineID,
    lineFeed = [],
    onSelectTask,
    onStopTask,
    onForwardTask,
    onRefresh,
}) => {
    const [viewMode, setViewMode] = useState<"kanban" | "thread">("kanban");
    const [includeProcess, setIncludeProcess] = useState(false);
    const [steerKind, setSteerKind] = useState<BubaoSteerKind>("append");
    const [steerText, setSteerText] = useState("");
    const [steerTarget, setSteerTarget] = useState("");
    const [banner, setBanner] = useState("");
    const [busyPath, setBusyPath] = useState("");
    const [availableLines, setAvailableLines] = useState<Array<{ id: string; name: string }>>([]);
    const [selectedLineID, setSelectedLineID] = useState(activeLineID || "");
    const [loadedFeed, setLoadedFeed] = useState<BubaoLineFeedItem[]>([]);
    const [feedTick, setFeedTick] = useState(0);

    useEffect(() => {
        if (activeLineID) setSelectedLineID(activeLineID);
    }, [activeLineID]);

    useEffect(() => {
        if (viewMode !== "thread") return;
        let cancelled = false;
        (async () => {
            try {
                const lines = await BubaoLines();
                if (cancelled || !Array.isArray(lines)) return;
                const mapped = lines
                    .filter((l) => l && typeof l.id === "string" && l.id.trim())
                    .map((l) => ({ id: String(l.id), name: String(l.name || l.id) }));
                setAvailableLines(mapped);
                setSelectedLineID((prev) => prev || (mapped.length > 0 ? mapped[0].id : ""));
            } catch {
                // 离线预览环境可能无 Wails 绑定，静默降级为 props.lineFeed。
            }
        })();
        return () => { cancelled = true; };
    }, [viewMode]);

    useEffect(() => {
        if (viewMode !== "thread" || !selectedLineID) return;
        let cancelled = false;
        (async () => {
            try {
                const items = await BubaoLineFeed(selectedLineID, 80, includeProcess);
                if (!cancelled && Array.isArray(items)) {
                    setLoadedFeed(items);
                }
            } catch {
                // 忽略预览/无后端绑定错误。
            }
        })();
        return () => { cancelled = true; };
    }, [viewMode, selectedLineID, includeProcess, feedTick]);

    const effectiveFeed = lineFeed.length > 0 ? lineFeed : loadedFeed;
    const grouped = useMemo(() => groupRowsIntoKanban(rows), [rows]);
    const visibleFeed = useMemo(
        () => (includeProcess ? effectiveFeed : effectiveFeed.filter((item) => item.kind !== "process")),
        [includeProcess, effectiveFeed],
    );

    const runAction = async (path: string, action: () => Promise<void>) => {
        if (busyPath) return;
        setBusyPath(path);
        try {
            await action();
        } catch (err) {
            setBanner(err instanceof Error ? err.message : String(err));
        } finally {
            setBusyPath("");
        }
    };

    const handlePauseAll = async () => {
        await runAction("__all__", async () => {
            const res = await pauseAllBubaoTasks("工作台一键全部暂停");
            setBanner(res?.summary || "已请求暂停全部运行中任务");
            onRefresh?.();
        });
    };

    const handleSendSteer = async () => {
        const target = steerTarget.trim();
        const text = steerText.trim();
        if (!target || !text) return;
        await runAction(target, async () => {
            const res = await steerBubaoTaskWithMode(target, text, steerKind);
            setBanner(`${steerKindLabel(steerKind)}：${res?.note || (res?.accepted ? "已发送" : "未送达")}`);
            setSteerText("");
            setFeedTick((n) => n + 1);
            onRefresh?.();
        });
    };

    return (
        <section className="bubao-orchestration" aria-label="布宝多任务指挥舱">
            <header className="bubao-orchestration__header">
                <div className="bubao-orchestration__tabs" role="tablist">
                    <button
                        type="button"
                        role="tab"
                        aria-selected={viewMode === "kanban"}
                        className={viewMode === "kanban" ? "is-active" : ""}
                        onClick={() => setViewMode("kanban")}
                    >
                        看板视图
                    </button>
                    <button
                        type="button"
                        role="tab"
                        aria-selected={viewMode === "thread"}
                        className={viewMode === "thread" ? "is-active" : ""}
                        onClick={() => setViewMode("thread")}
                    >
                        工作线协作
                    </button>
                </div>
                <button
                    type="button"
                    className="bubao-orchestration__pause-all"
                    onClick={handlePauseAll}
                >
                    全部暂停
                </button>
            </header>

            {banner ? (
                <div className="bubao-orchestration__banner" role="status">
                    {banner}
                </div>
            ) : null}

            {viewMode === "kanban" ? (
                <div className="bubao-orchestration__kanban">
                    {KANBAN_COLUMNS.map((col) => {
                        const list = grouped[col.key];
                        return (
                            <div key={col.key} className="bubao-kanban-col" data-column={col.key}>
                                <div className="bubao-kanban-col__title">
                                    <span>{col.label}</span>
                                    <span className="bubao-kanban-col__count">{list.length}</span>
                                </div>
                                <div className="bubao-kanban-col__cards">
                                    {list.map((row) => {
                                        const ctrl = row.controls || {};
                                        return (
                                            <article key={row.id} className="bubao-kanban-card">
                                                <button
                                                    type="button"
                                                    className="bubao-kanban-card__name"
                                                    onClick={() => onSelectTask?.(row.projectPath)}
                                                >
                                                    {row.name}
                                                </button>
                                                <div className="bubao-kanban-card__actions">
                                                    {ctrl.pause ? (
                                                        <button
                                                            type="button"
                                                            disabled={busyPath === row.projectPath}
                                                            onClick={() => runAction(row.projectPath, async () => {
                                                                await pauseBubaoTaskGraceful(row.projectPath, "面板暂停");
                                                                setBanner(`已请求暂停「${row.name}」`);
                                                                onRefresh?.();
                                                            })}
                                                        >
                                                            暂停
                                                        </button>
                                                    ) : null}
                                                    {ctrl.resume ? (
                                                        <button
                                                            type="button"
                                                            disabled={busyPath === row.projectPath}
                                                            onClick={() => runAction(row.projectPath, async () => {
                                                                await resumeBubaoTask(row.projectPath);
                                                                setBanner(`已恢复「${row.name}」`);
                                                                onRefresh?.();
                                                            })}
                                                        >
                                                            恢复
                                                        </button>
                                                    ) : null}
                                                    {ctrl.queue_reorder ? (
                                                        <button
                                                            type="button"
                                                            disabled={busyPath === row.projectPath}
                                                            onClick={() => runAction(row.projectPath, async () => {
                                                                await reorderBubaoQueue(row.projectPath, 0);
                                                                setBanner(`已置顶排队任务「${row.name}」`);
                                                                onRefresh?.();
                                                            })}
                                                        >
                                                            置顶
                                                        </button>
                                                    ) : null}
                                                    {ctrl.stop ? (
                                                        <button
                                                            type="button"
                                                            onClick={() => onStopTask?.(row.projectPath)}
                                                        >
                                                            中止
                                                        </button>
                                                    ) : null}
                                                    {onForwardTask ? (
                                                        <button
                                                            type="button"
                                                            onClick={() => onForwardTask(row.projectPath, row.name)}
                                                        >
                                                            转发
                                                        </button>
                                                    ) : null}
                                                </div>
                                            </article>
                                        );
                                    })}
                                </div>
                            </div>
                        );
                    })}
                </div>
            ) : (
                <div className="bubao-orchestration__thread">
                    <div className="bubao-orchestration__thread-bar">
                        {availableLines.length > 0 ? (
                            <select
                                aria-label="选择工作线"
                                value={selectedLineID}
                                onChange={(e) => setSelectedLineID(e.target.value)}
                            >
                                {availableLines.map((l) => (
                                    <option key={l.id} value={l.id}>{l.name}</option>
                                ))}
                            </select>
                        ) : (
                            <span>{selectedLineID ? `工作线：${selectedLineID}` : "未选择工作线"}</span>
                        )}
                        <label>
                            <input
                                type="checkbox"
                                checked={includeProcess}
                                onChange={(e) => setIncludeProcess(e.target.checked)}
                            />
                            展开过程消息
                        </label>
                    </div>
                    <div className="bubao-orchestration__feed" role="log" aria-live="polite">
                        {visibleFeed.length === 0 ? (
                            <p className="bubao-orchestration__empty">暂无协作动态</p>
                        ) : (
                            visibleFeed.map((item, idx) => (
                                <div key={item.id || idx} className="bubao-feed-item" data-kind={item.kind || "report"}>
                                    <strong>{item.speaker === "human" ? "我" : item.speaker || item.task_name}</strong>
                                    <span>{item.text}</span>
                                </div>
                            ))
                        )}
                    </div>
                </div>
            )}

            <footer className="bubao-orchestration__steer-bar">
                <select
                    aria-label="目标任务"
                    value={steerTarget}
                    onChange={(e) => setSteerTarget(e.target.value)}
                >
                    <option value="">选择要插话的任务…</option>
                    {rows.map((r) => (
                        <option key={r.id} value={r.projectPath}>
                            {r.name}
                        </option>
                    ))}
                </select>
                <select
                    aria-label="插话模式"
                    value={steerKind}
                    onChange={(e) => setSteerKind(e.target.value as BubaoSteerKind)}
                >
                    <option value="append">追加需求</option>
                    <option value="redirect">方向纠偏</option>
                    <option value="preempt">紧急抢占</option>
                    <option value="next_round">下一轮排队</option>
                </select>
                <input
                    type="text"
                    value={steerText}
                    placeholder="输入插话或纠偏指令…"
                    onChange={(e) => setSteerText(e.target.value)}
                />
                <button
                    type="button"
                    disabled={!steerTarget.trim() || !steerText.trim() || Boolean(busyPath)}
                    onClick={handleSendSteer}
                >
                    发送
                </button>
            </footer>
        </section>
    );
};
