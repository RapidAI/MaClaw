import { useSyncExternalStore } from "react";
import { getPetSkinOption } from "../petSkins";
import {
    clearBubaoReturnTask,
    getBubaoReturnTask,
    normalizeBubaoReturnPath,
    subscribeBubaoReturnTask,
} from "../layout/bubaoReturn";
import { EVENT_OPEN_BUBAO_WORKBENCH } from "../../constants/events";
import { localizeText } from "./aiAssistantI18n";
import { TaskConfigIcon } from "./task-config/taskConfigIcons";

/** 布宝自己的彩色图标（与标题栏那个是同一张）。 */
const BUBAO_ICON = getPetSkinOption("ragdoll").image;

/**
 * 布宝归家：从布宝工作台转过来的任务，任务顶栏上给一条回去的路。
 *
 * 图标自己说话 —— 布宝头像 + 一间小屋；文案在 aria-label / title 里。
 * 只在「盖着的时候点开的那个任务」上出现：工作台重新打开、或用户点了这个
 * 按钮，归家的路就收起来了（见 bubaoReturn 的模块 store）。
 *
 * activeProjectPath 传当前任务的项目路径；与 store 里记的那条不一致时
 * 不渲染 —— 用户切去看别的任务，这个按钮不该跟着走。
 */
export function AssistantBubaoReturn({
    lang,
    activeProjectPath,
}: {
    lang?: string;
    activeProjectPath?: string;
}) {
    const returnPath = useSyncExternalStore(subscribeBubaoReturnTask, getBubaoReturnTask, getBubaoReturnTask);
    const activePath = normalizeBubaoReturnPath(activeProjectPath);
    if (!returnPath || !activePath || activePath !== returnPath) return null;
    const label = localizeText(
        lang,
        "Bubao goes home · Back to the Bubao workbench",
        "布宝归家 · 返回布宝工作台",
        "布寶歸家 · 返回布寶工作台",
    );
    const goHome = () => {
        clearBubaoReturnTask();
        window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH));
    };
    return (
        <button
            type="button"
            className="task-icon-btn task-bubao-return-btn"
            data-testid="bubao-return-btn"
            aria-label={label}
            title={label}
            onClick={goHome}
        >
            <img src={BUBAO_ICON} alt="" aria-hidden="true" />
            <TaskConfigIcon name="home" size={13} />
        </button>
    );
}
