// 布宝管理这台电脑上的一切数据：统一的前端入口。
//
// 后端有一整个面（BubaoDataCatalog / BubaoDataRead / BubaoDataWrite），
// 这里是对它的一层薄壳：
//
//   - 目录（catalog）：布宝知道自己能管什么。
//   - 读（read）：读某一件东西的现状。
//   - 写（write）：改某一件东西。
//
// 写入口只认目录里登记过的动作，要确认的动作（删除那些）没有确认就不做 ——
// 确认是**人**给的，布宝自己填不了。
//
// 这一层不做业务判断：判断在后端（布宝改的东西和用户在面板上改的是同一件事，
// 走的是同一段代码）。这里只把目录读成好用的形状、把写请求拼对。

import { BubaoDataCatalog, BubaoDataRead, BubaoDataWrite } from "../../../wailsjs/go/main/App";

/** 一件布宝能做的事。 */
export interface BubaoDataAction {
    id: string;
    domain: string;
    title: string;
    summary: string;
    /** 这一步要人点头（删除、密钥、部署、花钱）。 */
    requires_confirm: boolean;
    /** 这一步会毁掉东西（不可逆）。 */
    destructive: boolean;
}

/** 一域数据。 */
export interface BubaoDataDomain {
    id: string;
    title: string;
    summary: string;
    actions: BubaoDataAction[];
}

/** 布宝能管的一切。 */
export async function loadBubaoDataCatalog(): Promise<BubaoDataDomain[]> {
    const raw = await BubaoDataCatalog();
    return Array.isArray(raw) ? (raw as BubaoDataDomain[]) : [];
}

/** 读一件东西。 */
export async function readBubaoData(request: {
    action: string;
    id?: string;
    query?: string;
    category?: string;
    limit?: number;
}): Promise<Record<string, any>> {
    return (await BubaoDataRead(request)) as Record<string, any>;
}

/** 改一件东西。 */
export async function writeBubaoData(request: {
    action: string;
    id?: string;
    name?: string;
    description?: string;
    working_dir?: string;
    provider?: string;
    model?: string;
    ssh_host?: string;
    ssh_user?: string;
    ssh_port?: number;
    ssh_work_dir?: string;
    content?: string;
    tags?: string[];
    category?: string;
    fields?: Record<string, any>;
    entry?: Record<string, any>;
    kind?: string;
    confirm?: boolean;
}): Promise<{ action?: string; ok?: boolean; message?: string; changed?: Record<string, any> }> {
    return (await BubaoDataWrite(request)) as {
        action?: string;
        ok?: boolean;
        message?: string;
        changed?: Record<string, any>;
    };
}

/** 目录里的某个动作。读不到就是没登记。 */
export function findBubaoDataAction(
    domains: readonly BubaoDataDomain[],
    actionId: string,
): BubaoDataAction | null {
    const wanted = (actionId || "").trim();
    if (!wanted) return null;
    for (const domain of domains) {
        for (const action of domain.actions || []) {
            if (action.id === wanted) return action;
        }
    }
    return null;
}

/**
 * 这一步要不要人点头。
 *
 * 目录里标了 requires_confirm 的动作都要 —— 布宝替用户省掉的是盯着的功夫，
 * 不是安全门。目录读不到时按「要」算：宁可多问一趟，也不能替用户做主。
 */
export function bubaoDataActionNeedsConfirm(
    domains: readonly BubaoDataDomain[],
    actionId: string,
): boolean {
    const action = findBubaoDataAction(domains, actionId);
    if (!action) return true;
    return !!action.requires_confirm;
}

/** 改任务信息时，这几栏各是什么。 */
export interface BubaoTaskEditValues {
    name?: string;
    description?: string;
    working_dir?: string;
    provider?: string;
    model?: string;
    ssh_host?: string;
    ssh_user?: string;
    ssh_port?: number | string;
    ssh_work_dir?: string;
}

/**
 * 比出这一次真正要送出去的字段。
 *
 * 模型那对（服务商 + 模型）和远端目标那组（主机 + 用户 + 端口 + 远程目录）
 * 是**一起生效**的东西：改了任一头，整组都送 —— 只送一半，要么被后端当成
 * 「清掉」（空的那半就是清空这任务钉的模型），要么钉出一个不搭的组合。
 *
 * 其余各管各的：只有真的变了才送。没碰过的字段不送 —— 把读回来的原值原样
 * 写回去不是改，是白写一遍，还可能把没碰过的字段写空。
 */
export function bubaoTaskEditDiff(
    next: BubaoTaskEditValues,
    original: BubaoTaskEditValues,
): Record<string, any> {
    const trimmed = (value?: string) => (value || "").trim();
    const port = (value?: number | string) => {
        const parsed = typeof value === "number" ? value : Number(String(value ?? "").trim());
        return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
    };
    const fields: Record<string, any> = {};

    if (trimmed(next.name) !== trimmed(original.name)) fields.name = trimmed(next.name);
    if (trimmed(next.description) !== trimmed(original.description)) {
        fields.description = trimmed(next.description);
    }
    if (trimmed(next.working_dir) !== trimmed(original.working_dir)) {
        fields.working_dir = trimmed(next.working_dir);
    }

    // 模型那对：任一头变了，两头都送（模型得配得上它的服务商）。
    const provider = trimmed(next.provider);
    const model = trimmed(next.model);
    if (provider !== trimmed(original.provider) || model !== trimmed(original.model)) {
        if (provider || model) {
            fields.provider = provider;
            fields.model = model;
        }
    }

    // 远端目标那组：任一头变了，整组都送（主机、用户、端口、远程目录一起生效）。
    const host = trimmed(next.ssh_host);
    const user = trimmed(next.ssh_user);
    const workDir = trimmed(next.ssh_work_dir);
    const nextPort = port(next.ssh_port);
    if (
        host !== trimmed(original.ssh_host)
        || user !== trimmed(original.ssh_user)
        || nextPort !== port(original.ssh_port)
        || workDir !== trimmed(original.ssh_work_dir)
    ) {
        fields.ssh_host = host;
        fields.ssh_user = user;
        fields.ssh_port = nextPort;
        fields.ssh_work_dir = workDir;
    }
    return fields;
}

/** 有没有要改的东西。 */
export function bubaoTaskEditHasChanges(fields: Record<string, any>): boolean {
    return Object.keys(fields).length > 0;
}
