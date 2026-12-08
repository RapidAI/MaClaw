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

// --- 非页签会话面的让位通道 ---
//
// 远端机器任务和云端实例不开助手页签：它们发布在共享的远端面上，页签身份
// （activeTabKey）不变，所以工作台的「页签被激活就退场」那条规则不会触发。
// 用户在工作台开着的时候从任务列表点开一条云端行，会话就开在盖子底下，
// 看不见 —— 与当初远端盖子「点了没反应」是同一个坑。打开这类会话的手势在
// 动手前调用 dismissBubaoCover，让盖子走和页签切换同一条 requestClose
// 退场路径（宠物工作中状态照常收尾）。
let dismissCover: (() => void) | null = null;

/** 工作台挂载时绑定退场动作（走它自己的 requestClose）。 */
export function bindBubaoCoverDismiss(fn: (() => void) | null): void {
    dismissCover = fn;
}

/** 一个非页签会话面（云端实例、远端机器任务）正要打开：盖子开着就收起来。
 * 盖子没开时是空操作。 */
export function dismissBubaoCover(): void {
    dismissCover?.();
}

export function resetBubaoCoverForTests(): void {
    coverOpen = false;
    dismissCover = null;
    notify();
}
