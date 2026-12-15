import { localizeText } from "./aiAssistantI18n";

/**
 * Human-readable reason for a turn that was abandoned or cancelled.
 *
 * The backend records the loop cancellation source (a stable transport code)
 * and sends it as cancel_source. This maps the known causes to a localized
 * sentence and keeps an unknown source visible instead of hiding the reason.
 * Empty input returns empty: callers only render a reason when one exists.
 */
export function assistantCancelReasonText(source: string | undefined, lang: string): string {
    const raw = String(source || "").trim();
    if (!raw) return "";
    // Sources are compared case-insensitively (the backend mixes PascalCase
    // host names like CancelCurrentSession with dotted transport codes) but an
    // unknown source is shown verbatim so a mixed-case code stays readable.
    let key = raw.toLowerCase();
    if (key.endsWith("/slash-twin")) key = key.slice(0, -"/slash-twin".length);

    const t = (en: string, zhHans: string, zhHant: string) => localizeText(lang, en, zhHans, zhHant);

    if (key === "remote_control.stop_task") {
        return t("Stopped from remote control", "已从远程控制停止", "已從遠端控制停止");
    }
    if (key === "mcp_host.stop_task") {
        return t("Stopped by an MCP host tool", "已由 MCP 工具停止", "已由 MCP 工具停止");
    }
    if (key === "acp_host.session_cancel") {
        return t("Cancelled by the editor (ACP)", "已被编辑器（ACP）取消", "已被編輯器（ACP）取消");
    }
    if (key === "mcp_host.request_context_done") {
        return t("MCP host request ended", "MCP 宿主请求已结束，任务随之取消", "MCP 宿主請求已結束，任務隨之取消");
    }
    if (key === "acp.request_context_done") {
        return t("ACP request context ended", "ACP 请求上下文已结束，任务随之取消", "ACP 請求上下文已結束，任務隨之取消");
    }
    if (key === "goal_bar.stop" || key === "goal_bar.unpublished_turn_stop") {
        return t("Stopped from the goal bar", "已由目标栏停止", "已由目標欄停止");
    }
    if (key === "run_window.stop_session") {
        return t("Stopped by the run window", "已由运行窗口停止", "已由執行視窗停止");
    }
    if (key === "workflow.force_start") {
        return t("Replaced by a newly started workflow", "已被新启动的工作流替换", "已被新啟動的工作流替換");
    }
    if (key === "semantic_route_authority_lost") {
        return t("Task authority was revoked", "任务授权已失效", "任務授權已失效");
    }
    if (key === "app_shutdown" || key === "shutdown" || key === "runtime_shutdown") {
        return t("Interrupted while the app was closing", "应用正在关闭，任务被中断", "應用正在關閉，任務被中斷");
    }
    if (key === "session_reset") {
        return t("Conversation was reset", "会话已重置，任务被停止", "會話已重置，任務被停止");
    }
    if (key.startsWith("horizon.")) {
        if (key === "horizon.abandon") {
            return t("Long-horizon task was abandoned", "长程任务已被放弃", "長程任務已被放棄");
        }
        if (key === "horizon.replaced") {
            return t("Long-horizon task was replaced by a new task", "长程任务已被新任务替换", "長程任務已被新任務替換");
        }
        return t("Long-horizon task was cancelled", "长程任务已取消", "長程任務已取消");
    }
    if (key === "chat_task.cancelled") {
        return t("Background task was cancelled", "后台任务已取消", "後台任務已取消");
    }
    if (key === "parent-context") {
        return t("Run context ended", "运行上下文已结束，任务随之取消", "執行上下文已結束，任務隨之取消");
    }
    if (key === "pre_loop") {
        return t("Stopped before the model request started", "任务在开始请求模型前已被停止", "任務在開始請求模型前已被停止");
    }
    if (key === "slash.stop" || key === "slash.cancel" || key === "cancelcurrentsession") {
        return t("Stopped by you", "已由你手动停止", "已由你手動停止");
    }
    if (key === "cancelsessionforuser" || key === "requestcancelsessionforuser" || key === "requestcancelsessionforuserexcept") {
        return t("Stopped by you", "已由你手动停止", "已由你手動停止");
    }
    if (key.startsWith("wails.")) {
        if (key.includes("clearaiassistanthistory")) {
            return t("Conversation was cleared", "会话已清空，任务被停止", "會話已清空，任務被停止");
        }
        return t("Stopped by you", "已由你手动停止", "已由你手動停止");
    }
    if (key === "unspecified") {
        return t("Task was stopped", "任务已被停止", "任務已被停止");
    }
    const shown = raw.endsWith("/slash-twin") ? raw.slice(0, -"/slash-twin".length) : raw;
    return t("Task stopped: " + shown, "任务已停止（" + shown + "）", "任務已停止（" + shown + "）");
}
