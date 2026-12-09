// 任务记录行上的三个动作：重命名、暂停、删除。
//
// 动作落在真实的任务目录上，走的是侧边栏同一套后端能力 —— 板面不另造
// 一套「板面专属的删除」，用户在哪儿看到的那个任务，在哪儿改的都是它。

import {
    BubaoStopTask,
    CancelAIAssistantSessionForSession,
    DeleteTask,
    RenameTask,
} from "../../../wailsjs/go/main/App";
import { stewardSessionKey } from "./bubaoSteward";

/**
 * 重命名。空名字＝恢复自动名（后端就是这么定的：RenameTask 收到空串就把
 * 自定义名撤掉，名字回到目录自己那份）。
 */
export async function renameBubaoTask(projectPath: string, name: string): Promise<string> {
    const display = await RenameTask(projectPath, (name || "").trim());
    return display || "";
}

/**
 * 暂停：停掉这一件正在跑的事，任务和产出物都留着。
 *
 * 两处都要停 —— MCP 轮次（任务自己的那一轮）和助手会话那一轮（非 MCP 的
 * 任务只有后者）。任一处失败都不挡另一处：停不掉的那一半不该把「暂停」
 * 变成一个做不成的动作。
 */
export async function pauseBubaoTask(projectPath: string): Promise<void> {
    try {
        await BubaoStopTask(projectPath);
    } catch {
        // 不是 MCP 任务：注册表里没有它，只有助手会话那一轮可停。
    }
    const sessionKey = stewardSessionKey(projectPath);
    if (!sessionKey) return;
    try {
        await CancelAIAssistantSessionForSession(sessionKey);
    } catch {
        // 这一轮已经结束了：没有什么可停的。
    }
}

/**
 * 删除：任务目录和里面的产出物一起没了，撤不回来。
 *
 * 托管任务目录是整目录删的（后端 DeleteTask），所以调用方必须先问过用户。
 */
export async function deleteBubaoTask(projectPath: string): Promise<void> {
    await DeleteTask(projectPath);
}
