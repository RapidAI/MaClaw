// 侧边栏「布宝」按钮上的未读角标。
//
// 计数放在模块级，与 bubaoChat / bubaoSteward 同一个模式：工作台盖子关掉
// 或切走任务 tab 时整个卸载，组件本地的 useState 跟着一起丢，角标上的
// 数字也会跟着清零 —— 那是假的「都看过了」。
//
// 什么算一条未读：盖子关着的时候，布宝 watcher 送来一条汇报。盖子开着
// 的时候布宝在聊天里自己说，用户正看着，不算未读。

type Listener = () => void;

let unread = 0;
const listeners = new Set<Listener>();

function notify() {
    listeners.forEach((listener) => listener());
}

/** 侧边栏角标上的未读条数。 */
export function getBubaoUnreadCount(): number {
    return unread;
}

export function subscribeBubaoUnread(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 又来了一条没看见的布宝消息。 */
export function bumpBubaoUnread(): void {
    unread += 1;
    notify();
}

/** 用户打开了工作台：没说过的那几条这就在聊天里了，角标归零。 */
export function clearBubaoUnread(): void {
    if (unread === 0) return;
    unread = 0;
    notify();
}

export function resetBubaoUnreadForTests(): void {
    unread = 0;
    notify();
}
