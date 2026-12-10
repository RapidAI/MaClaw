// 布宝工作台盖子开没开 —— 面板标题条靠它整条让位：盖子开着时，工作台
// 自己的标题条（布宝工作台）就是顶栏，面板标题条（新建任务导引页同款）
// 隐藏；盖子关了恢复。
//
// 和 bubaoUnread / bubaoReturn 同一个模式：盖子开闭的状态住在
// BubaoWorkbenchHost（组件树的 App 层），而标题条是 AssistantTitleBar
// （AIAssistantPanel 内部），两边没有共同的父组件能存它。状态放模块级，
// 盖子一开一关各通知一次，标题条订阅即可。
//
// 只有 AI 标签页有布宝盖子，其他页面的标题条不受这个值影响。

type Listener = () => void;

let coverOpen = false;
const listeners = new Set<Listener>();

function notify() {
    listeners.forEach((listener) => listener());
}

/** 布宝工作台盖子现在开着吗（默认关 —— 应用启动时宿主会在首帧前补上真值）。 */
export function getBubaoCoverOpen(): boolean {
    return coverOpen;
}

export function subscribeBubaoCoverOpen(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 盖子开/关由宿主宣布：BubaoWorkbenchHost 的 open 状态一变就发。 */
export function noteBubaoCoverOpen(open: boolean): void {
    if (coverOpen === open) return;
    coverOpen = open;
    notify();
}

// --- 用户手势的让位通道 ---
//
// 启动默认那一顶盖子不跟页签身份走（retireOnTabChange 为假）。远端机器任务
// 和云端实例又不开助手页签，activeTabKey 不变，页签退场规则同样不触发。
// 这两种情况下，用户点开的会话都会停在盖子底下，看起来就是没反应。
// 打开这类会话的手势在动手前调用 dismissBubaoCover：任务行、已经开着的
// 任务、数字员工、历史会话、专家、项目页签，以及云端/远端那条不换页签的
// 路，都走这里。退场与页签切换同一条 requestClose（宠物工作中状态照常收尾）。
// 没有可打开的身份时不要调；盖子没开、或还没绑上退场动作，调用本身是空操作。
let dismissCover: (() => void) | null = null;

/** 工作台挂载时绑定退场动作（走它自己的 requestClose）。 */
export function bindBubaoCoverDismiss(fn: (() => void) | null): void {
    dismissCover = fn;
}

/** 用户正要打开一块启动盖子不会自己让开的会话：盖子开着就收起来。
 * 盖子没开、或还没绑上退场动作时是空操作。 */
export function dismissBubaoCover(): void {
    dismissCover?.();
}

export function resetBubaoCoverForTests(): void {
    coverOpen = false;
    dismissCover = null;
    notify();
}
