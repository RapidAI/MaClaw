// 任务记录行上的三个动作：重命名、暂停、删除。
//
// 动作落在真实的任务目录上，走的是侧边栏同一套后端能力 —— 板面不另造
// 一套「板面专属的删除」，用户在哪儿看到的那个任务，在哪儿改的都是它。

import {
    BubaoStopTask,
    CancelAIAssistantSessionForSession,
    DeleteTask,
    GetDataDir,
    RenameTask,
} from "../../../wailsjs/go/main/App";
import { agentModeFromTaskTags } from "../ai/codingTaskMode";
import { stewardSessionKey } from "./bubaoSteward";

/** 路径的比较键：斜杠统一、大小写不敏感（Windows 上目录名不分大小写）。 */
function pathKey(value: string): string {
    return String(value || "").trim().replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

/**
 * 重命名。空名字＝恢复自动名（后端就是这么定的：RenameTask 收到空串就把
 * 自定义名撤掉，名字回到目录自己那份）。
 */
export async function renameBubaoTask(projectPath: string, name: string): Promise<string> {
    const display = await RenameTask(projectPath, (name || "").trim());
    return display || "";
}

/** 暂停的结果：到底停掉了没有。 */
export interface BubaoPauseOutcome {
    /** 至少停掉了一轮（MCP 轮次或助手会话那一轮）。 */
    stopped: boolean;
    /** 没停掉时的原因：后端原话，直接给用户看。 */
    reason: string;
}

/** 把后端抛回来的东西收成一句能给人看的话。 */
function describeError(err: unknown): string {
    if (err instanceof Error) return err.message.trim();
    return String(err || "").trim();
}

/**
 * 暂停：停掉这一件正在跑的事，任务和产出物都留着。
 *
 * 两处都要停 —— MCP 轮次（任务自己的那一轮）和助手会话那一轮（非 MCP 的
 * 任务只有后者）。任一处失败都不挡另一处：停不掉的那一半不该把「暂停」
 * 变成一个做不成的动作。
 *
 * 停不掉就说停不掉：那一轮还在跑的时候，板面不能写「已暂停」。
 */
export async function pauseBubaoTask(projectPath: string): Promise<BubaoPauseOutcome> {
    const reasons: string[] = [];
    let stopped = false;
    try {
        await BubaoStopTask(projectPath);
        stopped = true;
    } catch (err) {
        // 不是 MCP 任务：注册表里没有它，只有助手会话那一轮可停。
        reasons.push(describeError(err));
    }
    const sessionKey = stewardSessionKey(projectPath);
    if (sessionKey) {
        try {
            await CancelAIAssistantSessionForSession(sessionKey);
            stopped = true;
        } catch (err) {
            // 这一轮已经结束了：没有什么可停的。
            reasons.push(describeError(err));
        }
    }
    if (stopped) return { stopped: true, reason: "" };
    return {
        stopped: false,
        reason: reasons.filter(Boolean).join(" / ") || "没有可停的轮次",
    };
}

/**
 * 删除：任务记录从清单里去掉，托管的任务目录连产出物一起删。
 *
 * 先停再删：还在跑的那一轮停下来，目录删了它也不会再落盘（后端启动时
 * 还会按 task.md 把目录里的那一件复活 —— 跑着的那一轮不能留着）。
 */
export async function deleteBubaoTask(projectPath: string): Promise<void> {
    try {
        await BubaoStopTask(projectPath);
    } catch {
        // 不是 MCP 任务：没有 MCP 轮次可停，删除照做。
    }
    await DeleteTask(projectPath);
}

/** 删除会连带删掉什么 —— 确认框得按这个说话。 */
export type BubaoDeleteScope = "managed" | "remote" | "external";

/** 数据目录读一次就够：删东西的口气不因一次读失败而变软。 */
let cachedDataDir = "";
let dataDirRead = false;

async function bubaoDataDir(): Promise<string> {
    if (dataDirRead) return cachedDataDir;
    dataDirRead = true;
    try {
        cachedDataDir = String((await GetDataDir()) || "").trim();
    } catch {
        cachedDataDir = "";
    }
    return cachedDataDir;
}

/** 这个目录是不是布宝自己管的那一份（<数据目录>/tasks 下面）。 */
export function bubaoManagedTaskPath(projectPath: string, dataDir: string): boolean {
    const path = pathKey(projectPath);
    const root = dataDir ? pathKey(pathKey(dataDir) + "/tasks") : "";
    if (!path || !root) return false;
    return path === root || path.startsWith(root + "/");
}

/**
 * 这一行的删除会删到什么。
 *
 * - managed：托管任务目录 —— 整目录删掉，里面的产出物一起没。
 * - remote：远端任务 —— 本地这一份目录删掉，远端机器上的产出物不动。
 * - external：别的目录（云端工作区的本地缓存、用户自己存下来的项目）——
 *   只摘清单上的这条记录和本地会话，目录不动。
 *
 * 读不到数据目录时按最坏的说（managed）：宁可把话说重，也不能让用户以为
 * 产出物还在。
 */
export async function bubaoDeleteScope(
    projectPath: string,
    tags: readonly string[] = [],
): Promise<BubaoDeleteScope> {
    if (agentModeFromTaskTags([...tags]) === "remote_coding_dev") return "remote";
    const dataDir = await bubaoDataDir();
    if (!dataDir) return "managed";
    return bubaoManagedTaskPath(projectPath, dataDir) ? "managed" : "external";
}
