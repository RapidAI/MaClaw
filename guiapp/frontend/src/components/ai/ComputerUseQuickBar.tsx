/**
 * Compact Computer Use controls near the chat input (next to stop-generation UX).
 * Visible while a CU session is active or paused, or while interactive
 * acceptance is driving a program this turn just built. Hidden once stopped
 * or idle so the console does not linger after use. A new CU task re-opens
 * it — the backend lifts the stale stop on fresh activation.
 */
import { memo, useCallback, useEffect, useRef, useState, type CSSProperties } from "react";
import {
    ComputerUsePause,
    ComputerUseReset,
    ComputerUseResume,
    ComputerUseStop,
    GetComputerUseStatus,
} from "../../../wailsjs/go/main/App";
import { EventsOn } from "../../../wailsjs/runtime";
import { startVisibleInterval } from "../../utils/visibleInterval";
import {
    EVENT_COMPUTER_USE_ACTION,
    EVENT_COMPUTER_USE_CONTROL,
    EVENT_COMPUTER_USE_OBSERVE,
} from "../../constants/events";
import { localizeText } from "../../i18n";
import type { Theme } from "./aiAssistantPanelTheme";

type Props = {
    lang: string;
    theme: Theme;
    themeMode?: "light" | "dark";
};

type CUState = {
    visible: boolean;
    paused: boolean;
    steps: number;
    elements: number;
    label: string;
};

type Handoff = {
    reason: string;
    title: string;
};

function finishDesktopHandoff(done: boolean) {
    const bridge = (globalThis as { go?: { main?: { App?: { ComputerUseHandoffFinish?: (done: boolean) => Promise<unknown> } } } }).go;
    const fn = bridge?.main?.App?.ComputerUseHandoffFinish;
    if (typeof fn === "function") void fn(done);
}

const empty: CUState = {
    visible: false,
    paused: false,
    steps: 0,
    elements: 0,
    label: "",
};

export const ComputerUseQuickBar = memo(function ComputerUseQuickBar({ lang, theme: t }: Props) {
    const tr = useCallback(
        (en: string, zh: string, zhHant: string = zh) => localizeText(lang, en, zh, zhHant),
        [lang]
    );
    const [st, setSt] = useState<CUState>(empty);
    const [handoff, setHandoff] = useState<Handoff | null>(null);
    const [busy, setBusy] = useState(false);
    const visibleRef = useRef(false);
    visibleRef.current = st.visible;

    const refresh = useCallback(async () => {
        try {
            const s: any = await GetComputerUseStatus();
            const driving = !!s?.acceptance_driving;
            // Acceptance can run while Computer Use itself is off. Read the
            // driving flag before the enabled short-circuit.
            if (!s || (s.enabled === false && !driving)) {
                setSt(empty);
                return;
            }
            const paused = !!s.paused && !s.stopped;
            // Hide once control is no longer in use: a stopped session, or stale
            // step counters after the sticky window expired, must not pin the bar.
            const active = !!s.session_active || paused || driving;
            if ((s.stopped && !driving) || !active) {
                setSt(empty);
                return;
            }
            let label = tr("Desktop control", "桌面操控", "桌面操控");
            if (driving) label = tr("Verifying the interface just built", "正在验证刚构建的界面", "正在驗證剛構建的界面");
            else if (paused) label = tr("Desktop control · paused", "桌面操控 · 已暂停", "桌面操控 · 已暫停");
            else label = tr("Desktop control · active", "桌面操控 · 活动中", "桌面操控 · 活動中");
            if (!driving) {
                const backend = typeof s.uia_sidecar_backend === "string" && s.uia_sidecar_backend
                    ? s.uia_sidecar_backend
                    : "";
                if (backend) label = `${label} · ${backend}`;
            }
            const next: CUState = {
                visible: true,
                paused,
                steps: s.step_count ?? 0,
                elements: s.element_count ?? 0,
                label,
            };
            setSt((prev) =>
                prev.visible === next.visible
                && prev.paused === next.paused
                && prev.steps === next.steps
                && prev.elements === next.elements
                && prev.label === next.label
                    ? prev
                    : next
            );
        } catch {
            /* ignore */
        }
    }, [tr]);

    useEffect(() => {
        let trailingTimer: number | null = null;
        let lastRefreshAt = 0;
        const runRefresh = () => {
            lastRefreshAt = Date.now();
            void refresh();
        };
        const refreshWhenVisible = () => {
            if (document.hidden) return;
            const elapsed = Date.now() - lastRefreshAt;
            if (elapsed >= 400) {
                if (trailingTimer !== null) {
                    window.clearTimeout(trailingTimer);
                    trailingTimer = null;
                }
                runRefresh();
                return;
            }
            // Observe/action bursts arrive per step. Coalesce them to at most
            // one status read per 400ms while keeping the final state fresh.
            if (trailingTimer === null) {
                trailingTimer = window.setTimeout(() => {
                    trailingTimer = null;
                    if (!document.hidden) runRefresh();
                }, 400 - elapsed);
            }
        };
        refreshWhenVisible();
        const stopPoll = startVisibleInterval(() => {
            if (visibleRef.current) runRefresh();
        }, 4000);
        const onControl = (data?: unknown) => {
            const payload = data && typeof data === "object" ? data as { action?: string; reason?: string; title?: string } : {};
            if (payload.action === "handoff") {
                setHandoff({ reason: payload.reason || "attention", title: payload.title || "" });
            } else if (payload.action === "resume" || payload.action === "stop" || payload.action === "reset" || payload.action === "done") {
                setHandoff(null);
            }
            refreshWhenVisible();
        };
        // Unsubscribe THIS component's callbacks only: EventsOff(name) is a
        // global removal and would also kill the readiness banner / operator
        // panel subscriptions to the same shared events.
        const offs = [
            EventsOn(EVENT_COMPUTER_USE_OBSERVE, refreshWhenVisible),
            EventsOn(EVENT_COMPUTER_USE_ACTION, refreshWhenVisible),
            EventsOn(EVENT_COMPUTER_USE_CONTROL, onControl),
        ];
        document.addEventListener("visibilitychange", refreshWhenVisible);
        return () => {
            stopPoll();
            if (trailingTimer !== null) window.clearTimeout(trailingTimer);
            offs.forEach((off) => off());
            document.removeEventListener("visibilitychange", refreshWhenVisible);
        };
    }, [refresh]);

    if (!st.visible && !handoff) return null;

    const handoffLine = handoff
        ? (handoff.reason === "checkout"
            ? tr("Click pay on the screen yourself. Do not send the payment password to chat.", "请在屏幕上自己点击支付。不要把支付密码发到对话。", "請在螢幕上自己點擊支付。不要把支付密碼發到對話。")
            : tr("Type the password or code on the screen. It stays out of chat.", "请在屏幕上自己填写密码或验证码。不会发到对话。", "請在螢幕上自己填寫密碼或驗證碼。不會發到對話。"))
        : "";

    const btn = (danger = false): CSSProperties => ({
        border: danger
            ? `1px solid color-mix(in srgb, ${t.errorText} 45%, transparent)`
            : `1px solid ${t.fieldBorder}`,
        background: danger ? (t.errorBg || "transparent") : "transparent",
        color: danger ? t.errorText : t.text,
        borderRadius: 6,
        padding: "2px 8px",
        fontSize: 11,
        cursor: busy ? "wait" : "pointer",
        lineHeight: 1.4,
    });

    const run = async (fn: () => Promise<void>) => {
        setBusy(true);
        try {
            await fn();
            await refresh();
        } catch {
            await refresh();
        } finally {
            setBusy(false);
        }
    };

    return (
        <div
            data-testid="computer-use-quick-bar"
            style={{
                display: "flex",
                alignItems: "center",
                gap: 8,
                flexWrap: "wrap",
                padding: "6px 10px",
                borderTop: `1px solid ${t.inputBarBorder || t.divider}`,
                background: t.inputBarBg || t.bg,
                color: t.textMuted || t.text,
                fontSize: 11,
            }}
        >
            <span style={{ fontWeight: 600, color: t.headingColor || t.text }}>
                {handoff ? tr("Waiting for you", "等待你操作", "等待你操作") : st.label}
                {!handoff && st.steps > 0 ? ` · ${st.steps}` : ""}
                {!handoff && st.elements > 0 ? ` · e${st.elements}` : ""}
            </span>
            {handoff && (
                <span data-testid="computer-use-handoff" style={{ flexBasis: "100%", color: "var(--theme-warning, #b54708)", fontWeight: 700 }}>
                    {handoff.title ? `${handoff.title} · ` : ""}
                    {handoffLine}
                </span>
            )}
            <span className="cuqb-spacer" />
            {handoff && (
                <>
                    <button
                        type="button"
                        data-testid="computer-use-handoff-cancel"
                        disabled={busy}
                        onClick={() => finishDesktopHandoff(false)}
                        style={btn()}
                    >
                        {tr("Cancel", "取消", "取消")}
                    </button>
                    <button
                        type="button"
                        data-testid="computer-use-handoff-done"
                        disabled={busy}
                        onClick={() => finishDesktopHandoff(true)}
                        style={{ ...btn(), background: t.sendBtnBg, color: t.sendBtnColor, borderColor: t.sendBtnBorder || t.sendBtnBg }}
                    >
                        {tr("I'm done", "我已完成", "我已完成")}
                    </button>
                </>
            )}
            {!handoff && (
                <>
                    <button
                        type="button"
                        disabled={busy || st.paused}
                        onClick={() => void run(() => ComputerUsePause())}
                        style={btn()}
                        title={tr("Pause desktop actions", "暂停桌面动作", "暫停桌面動作")}
                    >
                        {tr("Pause", "暂停", "暫停")}
                    </button>
                    <button
                        type="button"
                        disabled={busy || !st.paused}
                        onClick={() => void run(() => ComputerUseResume())}
                        style={btn()}
                        title={tr("Resume desktop actions", "继续桌面动作", "繼續桌面動作")}
                    >
                        {tr("Resume", "继续", "繼續")}
                    </button>
                </>
            )}
            <button
                type="button"
                disabled={busy}
                onClick={() => void run(() => ComputerUseStop())}
                style={btn(true)}
                title={tr("Stop desktop control and cancel generation", "停止桌面操控并取消生成", "停止桌面操控並取消生成")}
            >
                {tr("Stop CU", "停止操控", "停止操控")}
            </button>
            {!handoff && st.paused && (
                <button
                    type="button"
                    disabled={busy}
                    onClick={() => void run(() => ComputerUseReset())}
                    style={btn()}
                    title={tr("Reset control state", "复位控制状态", "復位控制狀態")}
                >
                    {tr("Reset", "复位", "復位")}
                </button>
            )}
        </div>
    );
});

export default ComputerUseQuickBar;
