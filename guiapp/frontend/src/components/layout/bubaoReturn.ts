// 布宝归家：从布宝工作台点开看的那个任务，顶上留一条回去的路。
//
// 状态放在模块级，与 bubaoUnread / bubaoChat 同一个模式：工作台是个盖子，
// 点开任务它就整个卸载；agent 面板是另一个组件。两边没有一个共同的父组件
// 能存这条线索，而它要跨着它们活到用户回去为止。应用重启即清零 —— 与工作
// 台本身是会话级状态这件事一致。
//
// 记的是规范化后的项目路径，不记 tab id：用户从布宝那儿过来的是「这个任务」。
// 归一化复用标签页自己的路径整理（assistantSessionPath：折叠分隔符、去掉
// `.`/`..`、规范盘符），再做大小写折叠 —— 与 App.resumeTask 的列表匹配
// 同一套；两边各用一套折叠，带 `..` 或重复分隔符的路径就会对不上。

import { normalizeProjectSessionPath } from "../ai/assistantSessionPath";

type Listener = () => void;

let returnPath = "";
const listeners = new Set<Listener>();

function notify() {
    listeners.forEach((listener) => listener());
}

/** Same normalization as project-tab creation, plus the task-list case fold. */
export function normalizeBubaoReturnPath(path: string | null | undefined): string {
    const normalized = normalizeProjectSessionPath(path);
    // "." is that helper's answer for a relative empty path; not a task.
    return normalized === "." ? "" : normalized.toLowerCase();
}

/** 用户从布宝工作台点开了一个任务：把它记成「可以归家」的那一个。 */
export function noteBubaoReturnTask(projectPath: string | null | undefined): void {
    const next = normalizeBubaoReturnPath(projectPath);
    // 空路径不是一个任务：别把已经记下的来路抹掉。
    if (!next) return;
    if (next === returnPath) return;
    returnPath = next;
    notify();
}

/** 已经回到了工作台（或那条路不再成立）：把归家的路收起来。 */
export function clearBubaoReturnTask(): void {
    if (!returnPath) return;
    returnPath = "";
    notify();
}

export function getBubaoReturnTask(): string {
    return returnPath;
}

export function subscribeBubaoReturnTask(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

export function resetBubaoReturnTaskForTests(): void {
    returnPath = "";
    notify();
}
