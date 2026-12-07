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

export function resetBubaoCoverForTests(): void {
    coverOpen = false;
    notify();
}
