import * as App from "../../../wailsjs/go/main/App";

export interface BubaoOpsStepResult {
    action?: string;
    mode?: string;
    ok?: boolean;
    message?: string;
    error?: string;
}

export interface BubaoOpsMentionedTask {
    id?: string;
    name?: string;
    project_path: string;
    status?: string;
    working_dir?: string;
}

export interface BubaoOpsTurnResult {
    handled?: boolean;
    status?: "done" | "needs_confirm" | "failed" | "not_handled" | string;
    reply?: string;
    steps?: BubaoOpsStepResult[];
    pending_token?: string;
    pending_actions?: Array<Record<string, unknown>>;
}

type BubaoOpsBindings = {
    BubaoOpsTurn?: (req: { text: string; lang?: string; mentioned_tasks?: BubaoOpsMentionedTask[]; file_paths?: string[] }) => Promise<BubaoOpsTurnResult>;
    BubaoOpsConfirm?: (token: string) => Promise<BubaoOpsTurnResult>;
};

function opsBindings(): BubaoOpsBindings {
    return App as unknown as BubaoOpsBindings;
}

/** 安全读一个绑定：老宿主没有这个导出，测试里的部分 mock 在访问缺失导出时
 * 还会直接抛错 —— 探测本身不能把界面带崩。 */
function readOpsBinding<K extends keyof BubaoOpsBindings>(name: K): BubaoOpsBindings[K] | undefined {
    try {
        return opsBindings()[name];
    } catch {
        return undefined;
    }
}

/** 布宝运维循环的两个绑定是否可用。
 *
 * 老版本宿主和测试里的模块替身未必导出这两个函数：不可用时调用方
 * 必须安全回退到原来的派活路径，而不是把异常抛到界面上。 */
export function bubaoOpsBindingAvailable(): boolean {
    return typeof readOpsBinding("BubaoOpsTurn") === "function" && typeof readOpsBinding("BubaoOpsConfirm") === "function";
}

/** 让后端运维循环处理这一轮；绑定缺失或调用失败返回 null（调用方回退）。 */
export async function bubaoOpsTurn(
    text: string,
    lang: string,
    mentionedTasks?: readonly BubaoOpsMentionedTask[],
    filePaths?: readonly string[],
): Promise<BubaoOpsTurnResult | null> {
    const turn = readOpsBinding("BubaoOpsTurn");
    if (typeof turn !== "function") return null;
    try {
        const req: { text: string; lang?: string; mentioned_tasks?: BubaoOpsMentionedTask[]; file_paths?: string[] } = { text, lang };
        if (mentionedTasks && mentionedTasks.length > 0) {
            req.mentioned_tasks = [...mentionedTasks];
        }
        if (filePaths && filePaths.length > 0) {
            req.file_paths = filePaths.map((p) => p.trim()).filter(Boolean);
        }
        return await turn(req);
    } catch (err) {
        console.warn("[bubao-ops] turn failed", err);
        return null;
    }
}

/** 执行用户在确认门上点过头的动作；绑定缺失或调用失败返回 null。 */
export async function bubaoOpsConfirm(token: string): Promise<BubaoOpsTurnResult | null> {
    const confirm = readOpsBinding("BubaoOpsConfirm");
    if (typeof confirm !== "function") return null;
    try {
        return await confirm(token);
    } catch (err) {
        console.warn("[bubao-ops] confirm failed", err);
        return null;
    }
}

/** 把运维回合的回复写成聊天里显示的那一句（空回复时回退到宿主原话）。 */
export function bubaoOpsDisplayReply(result: BubaoOpsTurnResult | null, fallback: string): string {
    const reply = (result?.reply || "").trim();
    return reply || fallback;
}