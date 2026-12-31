import React, { useCallback, useEffect, useRef, useState } from "react";
import {
    botCollabDesktopTakeover,
    disconnectBotCollabDesktop,
    getBotCollabDesktopAudit,
    getBotCollabDesktopView,
    setBotCollabDesktopGrant,
    type CollabDesktopAccessLevel,
    type CollabDesktopAuditEntry,
    type CollabDesktopViewResult,
} from "./botCollabDesktop";
import type { BotCollabThread } from "./botCollabChat";

type Props = {
    thread: BotCollabThread;
    lang?: string;
    onGrantChanged?: (nextLevel: CollabDesktopAccessLevel) => void;
};

/**
 * 协作 Bot 右侧抽屉中的「电脑」视图与（被邀请方主人侧的）按 Bot 桌面授权配置组件。
 * - 邀请方（outgoing）：按 access_level 展示只读画面（T_view）或可申请接管（T_ctrl + 60s 心跳），
 *   切换/卸载/pagehide 时自动发送 action="end" 归还控制权。
 * - 被邀请方（incoming）：提供按 Bot 粒度的桌面权限下拉（关闭 / 仅观看 / 允许接管），
 *   非 isolated 置灰、宿主机 host_gui 开启接管弹二次风险确认，并可查看审计记录与一键断开。
 */
export const BotCollabDesktopPanel: React.FC<Props> = ({ thread, onGrantChanged }) => {
    const isOwner = thread.direction === "incoming";
    const [view, setView] = useState<CollabDesktopViewResult | null>(null);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [takingOver, setTakingOver] = useState(false);
    const [controlUrl, setControlUrl] = useState("");
    const [grantLevel, setGrantLevel] = useState<CollabDesktopAccessLevel>(
        (thread.desktopAccessLevel as CollabDesktopAccessLevel) || "none",
    );
    const [savingGrant, setSavingGrant] = useState(false);
    const [audits, setAudits] = useState<CollabDesktopAuditEntry[]>([]);
    const [showHostConfirm, setShowHostConfirm] = useState(false);
    const [notice, setNotice] = useState("");

    const takingOverRef = useRef(false);
    takingOverRef.current = takingOver;
    const viewReqRef = useRef(0);

    useEffect(() => {
        setGrantLevel((thread.desktopAccessLevel as CollabDesktopAccessLevel) || "none");
        setTakingOver(false);
        setControlUrl("");
        setError("");
    }, [thread.inviteId, thread.botId, thread.desktopAccessLevel]);

    const loadView = useCallback(async () => {
        if (isOwner) return;
        const seq = ++viewReqRef.current;
        setLoading(true);
        setError("");
        try {
            const res = await getBotCollabDesktopView(thread.inviteId, thread.botId);
            if (seq !== viewReqRef.current) return;
            setView(res);
            if (typeof res.takeover_holder_me === "boolean") {
                setTakingOver(res.takeover_holder_me);
            }
        } catch (err) {
            if (seq !== viewReqRef.current) return;
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            if (seq === viewReqRef.current) {
                setLoading(false);
            }
        }
    }, [isOwner, thread.inviteId, thread.botId]);

    useEffect(() => {
        if (!isOwner) {
            void loadView();
            return () => {
                viewReqRef.current++;
            };
        }
        let cancelled = false;
        void getBotCollabDesktopAudit(thread.inviteId, thread.botId, 20)
            .then(rows => {
                if (!cancelled) setAudits(rows);
            })
            .catch(() => {});
        return () => {
            cancelled = true;
        };
    }, [isOwner, loadView, thread.inviteId, thread.botId]);

    // 60s heartbeat while collaborator holds takeover.
    useEffect(() => {
        if (!takingOver || isOwner) return;
        const timer = window.setInterval(() => {
            void botCollabDesktopTakeover(thread.inviteId, thread.botId, "heartbeat").catch(() => {
                setTakingOver(false);
                setControlUrl("");
                setError("控制权已被收回或已超时，已切换回只读观看");
                void loadView();
            });
        }, 60_000);
        return () => window.clearInterval(timer);
    }, [takingOver, isOwner, thread.inviteId, thread.botId]);

    // Leave = hand back immediately (unmount / thread switch / pagehide).
    useEffect(() => {
        if (isOwner) return;
        const release = () => {
            if (!takingOverRef.current) return;
            takingOverRef.current = false;
            void botCollabDesktopTakeover(thread.inviteId, thread.botId, "end").catch(() => {});
        };
        window.addEventListener("pagehide", release);
        return () => {
            window.removeEventListener("pagehide", release);
            release();
        };
    }, [isOwner, thread.inviteId, thread.botId]);

    const handleBeginTakeover = async () => {
        setError("");
        try {
            const res = await botCollabDesktopTakeover(thread.inviteId, thread.botId, "begin");
            setTakingOver(res.active);
            if (res.novnc_url) {
                setControlUrl(res.novnc_url);
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        }
    };

    const handleEndTakeover = async () => {
        setError("");
        try {
            await botCollabDesktopTakeover(thread.inviteId, thread.botId, "end");
        } finally {
            setTakingOver(false);
            setControlUrl("");
            void loadView();
        }
    };

    const commitGrant = async (nextLevel: CollabDesktopAccessLevel, confirmHostRisk: boolean) => {
        setSavingGrant(true);
        setError("");
        try {
            await setBotCollabDesktopGrant(thread.inviteId, thread.botId, nextLevel, confirmHostRisk);
            setGrantLevel(nextLevel);
            setShowHostConfirm(false);
            onGrantChanged?.(nextLevel);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSavingGrant(false);
        }
    };

    const handleGrantSelect = (nextLevel: CollabDesktopAccessLevel) => {
        if (nextLevel === "takeover" && thread.desktopKind === "host_gui") {
            setShowHostConfirm(true);
            return;
        }
        void commitGrant(nextLevel, false);
    };

    if (isOwner) {
        const isIsolated = thread.desktopMode === "isolated";
        const disabledReason =
            thread.desktopMode === "none"
                ? "该 Bot 未配置桌面环境"
                : !isIsolated
                  ? "共享桌面模式不支持对外开放观看/接管，请切换为独立桌面"
                  : "";
        return (
            <div className="desktop-bot-collab-desktop-owner" data-testid="collab-desktop-owner-settings">
                <div className="desktop-bot-collab-detail__section">
                    <h3>桌面共享权限</h3>
                    <label style={{ display: "flex", flexDirection: "column", gap: 6, fontSize: 13 }}>
                        <span>允许协作方查看或接管此 Bot 桌面</span>
                        <select
                            data-testid="collab-desktop-grant-select"
                            value={grantLevel}
                            disabled={!isIsolated || savingGrant}
                            onChange={e => handleGrantSelect(e.target.value as CollabDesktopAccessLevel)}
                            style={{ padding: "6px 8px", borderRadius: 6, border: "1px solid var(--border, #d0d7de)" }}
                        >
                            <option value="none">关闭（默认）</option>
                            <option value="view">仅观看桌面（只读）</option>
                            <option value="takeover">允许接管操作</option>
                        </select>
                    </label>
                    {disabledReason ? <p style={{ fontSize: 12, color: "#9a6700", marginTop: 6 }}>{disabledReason}</p> : null}
                    {showHostConfirm ? (
                        <div
                            data-testid="collab-desktop-host-confirm"
                            style={{ marginTop: 8, padding: 10, borderRadius: 8, background: "#fff8c5", border: "1px solid #d4a72c", fontSize: 12 }}
                        >
                            <p style={{ margin: "0 0 8px" }}>
                                该 Bot 运行在你的个人宿主机桌面。开启接管后，协作方可在授权期间操作你的桌面；你本地移动鼠标可随时抢回控制权，且 3 分钟无操作自动释放。
                            </p>
                            <div style={{ display: "flex", gap: 8 }}>
                                <button type="button" onClick={() => void commitGrant("takeover", true)} disabled={savingGrant}>
                                    确认开启宿主机接管
                                </button>
                                <button type="button" onClick={() => setShowHostConfirm(false)}>
                                    取消
                                </button>
                            </div>
                        </div>
                    ) : null}
                    <div style={{ marginTop: 10 }}>
                        <button
                            type="button"
                            data-testid="collab-desktop-owner-disconnect"
                            onClick={() => {
                                setError("");
                                setNotice("");
                                void disconnectBotCollabDesktop(thread.inviteId, thread.botId)
                                    .then(() => {
                                        setNotice("已断开当前协作桌面连接");
                                        return getBotCollabDesktopAudit(thread.inviteId, thread.botId, 20).then(setAudits);
                                    })
                                    .catch(err => setError(err instanceof Error ? err.message : String(err)));
                            }}
                        >
                            立即断开当前协作桌面连接
                        </button>
                    </div>
                    {notice ? <p style={{ color: "#1a7f37", fontSize: 12, marginTop: 6 }}>{notice}</p> : null}
                    {error ? <p style={{ color: "#cf222e", fontSize: 12, marginTop: 6 }}>{error}</p> : null}
                </div>
                {audits.length > 0 ? (
                    <div className="desktop-bot-collab-detail__section" style={{ marginTop: 12 }}>
                        <h3>最近桌面访问审计</h3>
                        <ul style={{ listStyle: "none", padding: 0, margin: 0, fontSize: 12 }}>
                            {audits.slice(0, 10).map(a => (
                                <li key={a.id} style={{ padding: "4px 0", borderBottom: "1px solid rgba(0,0,0,.06)" }}>
                                    <strong>{a.action}</strong> · {a.result}
                                    {a.reason ? ` (${a.reason})` : ""}
                                </li>
                            ))}
                        </ul>
                    </div>
                ) : null}
            </div>
        );
    }

    const activeIframeUrl = takingOver && controlUrl ? controlUrl : view?.novnc_url || "";

    return (
        <div className="desktop-bot-collab-desktop-viewer" data-testid="collab-desktop-viewer" style={{ display: "flex", flexDirection: "column", gap: 10 }}>
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
                <span style={{ fontSize: 12, fontWeight: 500 }}>
                    {takingOver
                        ? "已取得控制权"
                        : view?.takeover_holder
                          ? `只读观看（当前由 ${view.takeover_holder} 接管中）`
                          : "只读观看模式"}
                </span>
                <div style={{ display: "flex", gap: 6 }}>
                    <button type="button" onClick={() => void loadView()} disabled={loading}>
                        刷新画面
                    </button>
                    {view?.can_takeover ? (
                        takingOver ? (
                            <button type="button" data-testid="collab-desktop-end-takeover" onClick={() => void handleEndTakeover()}>
                                交还控制权
                            </button>
                        ) : (
                            <button type="button" data-testid="collab-desktop-begin-takeover" onClick={() => void handleBeginTakeover()}>
                                取得控制权
                            </button>
                        )
                    ) : null}
                </div>
            </div>
            {error ? <p style={{ color: "#cf222e", fontSize: 12, margin: 0 }}>{error}</p> : null}
            {loading && !view ? <p style={{ fontSize: 12, color: "#656d76" }}>正在连接协作桌面…</p> : null}
            {view && view.status !== "ready" ? (
                <div
                    data-testid="collab-desktop-empty-state"
                    style={{ padding: 16, borderRadius: 8, background: "#f6f8fa", fontSize: 13, color: "#57606a", textAlign: "center" }}
                >
                    {view.reason || "该协作 Bot 的桌面当前未处于运行状态。"}
                </div>
            ) : null}
            {activeIframeUrl ? (
                <iframe
                    title="协作 Bot 桌面"
                    src={activeIframeUrl}
                    referrerPolicy="no-referrer"
                    style={{ width: "100%", height: 340, border: "1px solid rgba(0,0,0,.12)", borderRadius: 8, background: "#111" }}
                />
            ) : null}
        </div>
    );
};
