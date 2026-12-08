// 布宝归家：从布宝工作台点开看的那个任务，顶上留一条回去的路。
//
// 状态放在模块级，与 bubaoUnread / bubaoChat 同一个模式：工作台是个盖子，
// 点开任务它就整个卸载；agent 面板是另一个组件。两边没有一个共同的父组件
// 能存这条线索，而它要跨着它们活到用户回去为止。应用重启即清零 —— 与工作
// 台本身是会话级状态这件事一致。
//
// 记的是规范化后的项目路径（本地任务）或云端 Agent 实例 id（云端任务），
// 不记 tab id：用户从布宝那儿过来的是「这个任务」。
// 本地归一化复用标签页自己的路径整理（assistantSessionPath：折叠分隔符、
// 去掉 `.`/`..`、规范盘符），再做大小写折叠 —— 与 App.resumeTask 的列表
// 匹配同一套；两边各用一套折叠，带 `..` 或重复分隔符的路径就会对不上。
// 云端会话的面板身份是 cloudAgentAssistant 发布的 `cloud-agent:<实例id>`
// （projectPath），归家登记的是它的实例段，与发布侧同样做大小写折叠。
// 本地与云端各只有一条来路：后跳过的把先跳过的换掉，归家按钮只认当前
// 正在看的那一个任务。

import { normalizeProjectSessionPath } from "../ai/assistantSessionPath";

type Listener = () => void;

let returnPath = "";
let returnCloudInstance = "";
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

/** 云端实例 id 的归一化：面板发布的是 `cloud-agent:<id>`，匹配只认实例段。 */
export function normalizeBubaoReturnCloudInstance(instanceId: string | null | undefined): string {
    return typeof instanceId === "string" ? instanceId.trim().toLowerCase() : "";
}

/** 面板发布的云端会话 projectPath 是 `cloud-agent:<实例id>`；取回实例段。 */
export function cloudAgentInstanceFromSessionPath(sessionPath: string | null | undefined): string {
    const prefix = "cloud-agent:";
    const path = typeof sessionPath === "string" ? sessionPath.trim() : "";
    return path.toLowerCase().startsWith(prefix) ? path.slice(prefix.length) : "";
}

/** 用户从布宝工作台点开了一个本地任务：把它记成「可以归家」的那一个。 */
export function noteBubaoReturnTask(projectPath: string | null | undefined): void {
    const next = normalizeBubaoReturnPath(projectPath);
    // 空路径不是一个任务：别把已经记下的来路抹掉。
    if (!next) return;
    if (next === returnPath) return;
    returnPath = next;
    // 本地来路顶掉云端来路：归家只认最新跳过去的那一个。
    returnCloudInstance = "";
    notify();
}

/** 用户从布宝工作台点开了一个云端 Agent：记它的实例 id（归一化后）。 */
export function noteBubaoReturnCloudTask(instanceId: string | null | undefined): void {
    const next = normalizeBubaoReturnCloudInstance(instanceId);
    // 空实例不是一个任务：别把已经记下的来路抹掉。
    if (!next) return;
    if (next === returnCloudInstance) return;
    returnCloudInstance = next;
    // 云端来路顶掉本地来路。
    returnPath = "";
    notify();
}

/** 已经回到了工作台（或那条路不再成立）：把归家的路收起来。 */
export function clearBubaoReturnTask(): void {
    if (!returnPath && !returnCloudInstance) return;
    returnPath = "";
    returnCloudInstance = "";
    notify();
}

export function getBubaoReturnTask(): string {
    return returnPath;
}

export function getBubaoReturnCloudTask(): string {
    return returnCloudInstance;
}

export function subscribeBubaoReturnTask(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

export function resetBubaoReturnTaskForTests(): void {
    returnPath = "";
    returnCloudInstance = "";
    notify();
}
