// 布宝工作台的授权档位（模块内存，会话级）。
//
// 与 agent 输入区的「全局持久」不同：布宝这边不落盘、不写全局
// subagent_full_access，重启应用后回到「跟随全局」——避免在布宝点了
// 「始终授权」后忘了关，影响整个应用的确认节奏。

export type BubaoPermissionChoice = "global" | "request" | "workspace" | "full";
export type BubaoEffectivePermission = "request" | "workspace" | "full";

let permissionChoice: BubaoPermissionChoice = "global";
const listeners = new Set<() => void>();

export function getBubaoPermissionChoice(): BubaoPermissionChoice {
    return permissionChoice;
}

export function subscribeBubaoPermission(listener: () => void): () => void {
    listeners.add(listener);
    return () => { listeners.delete(listener); };
}

export function setBubaoPermissionChoice(next: BubaoPermissionChoice): void {
    if (next !== "global" && next !== "request" && next !== "workspace" && next !== "full") return;
    if (permissionChoice === next) return;
    permissionChoice = next;
    listeners.forEach((listener) => listener());
}

/** 跟随全局与 agent 输入区非编程页签同一口径：全局完全访问开 = full，否则 request。 */
export function bubaoEffectivePermission(choice: BubaoPermissionChoice, globalFullAccess: boolean): BubaoEffectivePermission {
    if (choice === "global") return globalFullAccess ? "full" : "request";
    return choice;
}

export function resetBubaoPermissionForTests(): void {
    permissionChoice = "global";
    listeners.forEach((listener) => listener());
}
