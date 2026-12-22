import { memo, useSyncExternalStore, type CSSProperties, type MouseEvent } from "react";
import { getPetSkinOption } from "../petSkins";
import { getBubaoUnreadCount, subscribeBubaoUnread } from "../layout/bubaoUnread";
import { EVENT_OPEN_BUBAO_WORKBENCH } from "../../constants/events";
import { chromeText } from "../../i18n/chromeText";
import { getTitleBarToolButtonStyle, type Theme } from "./aiAssistantPanelTheme";

/** 布宝自己的彩色图标（和新建任务右侧那个是同一张）。
 *
 * 提上来放在模块里：这张图是死的，每次渲染去查一遍只是白费力气。
 * 标题条品牌区（盖子开着时）也用这一张，全窗口的布宝只有一个长相。 */
export const BUBAAO_ICON = getPetSkinOption("ragdoll").image;

const BUBAO_IMG_STYLE: CSSProperties = {
    display: "block",
    width: 20,
    height: 20,
    objectFit: "contain",
    pointerEvents: "none",
};

const BUBAO_BADGE_STYLE: CSSProperties = {
    position: "absolute",
    top: -3,
    right: -3,
    minWidth: 14,
    height: 14,
    padding: "0 3px",
    borderRadius: 8,
    boxSizing: "border-box",
    background: "var(--theme-danger, #b74a4a)",
    color: "#fff",
    fontSize: 9,
    fontWeight: 600,
    lineHeight: "14px",
    textAlign: "center",
    pointerEvents: "none",
};

function openBubaoWorkbench() {
    window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH));
}

// The title bar is a drag handle: the click must not start a window move.
function handleInlineMouseDown(event: MouseEvent) {
    event.preventDefault();
    event.stopPropagation();
    openBubaoWorkbench();
}

/** 找布宝：任何任务界面顶上都能把布宝叫过来。
 *
 * 按钮带的是布宝自己的彩色图标（和新建任务右侧那个是同一张），未读有几条
 * 角标说几条 —— 用户不用先猜布宝有没有话说。
 *
 * 点它只是把布宝的工作台叫到眼前：布宝说过的话、没说过的话、任务板上的
 * 那些行，都在那边等着。
 */
export const AssistantTitleBarBubao = memo(function AssistantTitleBarBubao({
    lang,
    theme: t,
    inline,
}: {
    lang: string;
    theme: Theme;
    inline?: boolean;
}) {
    const unread = useSyncExternalStore(subscribeBubaoUnread, getBubaoUnreadCount, getBubaoUnreadCount);
    const label = unread > 0
        ? chromeText(lang, "Bubao, " + unread + " unread", "布宝，" + unread + " 条未读", "布寶，" + unread + " 條未讀")
        : chromeText(lang, "Bubao", "布宝", "布寶");
    return (
        <button
            className="ai-titlebar-tool"
            data-testid="ai-titlebar-bubao"
            data-unread={unread > 0 ? "true" : "false"}
            aria-label={label}
            {...(inline ? { onMouseDown: handleInlineMouseDown } : { onClick: openBubaoWorkbench })}
            style={{ ...getTitleBarToolButtonStyle(t), position: "relative", padding: 0 }}
            title={label}
        >
            <img
                src={BUBAAO_ICON}
                alt=""
                style={BUBAO_IMG_STYLE}
            />
            {unread > 0 ? (
                <span aria-hidden="true" style={BUBAO_BADGE_STYLE}>
                    {unread > 9 ? "9+" : unread}
                </span>
            ) : null}
        </button>
    );
});
